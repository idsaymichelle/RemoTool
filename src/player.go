package main

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	plMaxPanel = 30 * time.Minute
	plOpenWait = 7 * time.Second
	plNoWin    = "playback is available on Windows only"
)

func init() {
	extScreens["pl"] = func(string) (string, kbRows) { return plScreen() }
	extButtons["pl"] = plButton
}

func playerCleanup() {
	m, _ := filepath.Glob(filepath.Join(filesDir, "player-*"))
	for _, p := range m {
		os.Remove(p)
	}
	chCleanup()
	f1PhotoCleanup()
	runnerCleanup()
}

var plAudioExt = map[string]bool{".mp3": true, ".m4a": true, ".aac": true, ".wav": true, ".flac": true,
	".ogg": true, ".oga": true, ".opus": true, ".wma": true}

func plIsAudio(name string) bool { return plAudioExt[strings.ToLower(filepath.Ext(name))] }

func plIsOgg(name string) bool {
	e := strings.ToLower(filepath.Ext(name))
	return e == ".ogg" || e == ".oga" || e == ".opus"
}

func plTempName(name, kind string, seq int) string {
	ext := strings.ToLower(filepath.Ext(name))
	if !plAudioExt[ext] {
		ext = ".mp3"
		if kind == "voice" {
			ext = ".ogg"
		}
	}
	base := []rune(strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)))
	var b strings.Builder
	for _, r := range base {
		if b.Len() >= 40 {
			break
		}
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return "player-" + strconv.Itoa(seq) + "-" + b.String() + ext
}

func plEncode(verb string, n int) string {
	switch verb {
	case "seek":
		return fmt.Sprintf("seek %d\n", n)
	case "vol":
		return fmt.Sprintf("vol %d\n", min(100, max(0, n)))
	}
	return verb + "\n"
}

type plStatus struct {
	State string  `json:"state"`
	Pos   float64 `json:"pos"`
	Dur   float64 `json:"dur"`
	Vol   int     `json:"vol"`
	Err   string  `json:"err"`
}

func plParseStatus(line string) (plStatus, error) {
	var s plStatus
	err := json.Unmarshal([]byte(strings.TrimSpace(line)), &s)
	if err == nil && s.State == "" {
		err = fmt.Errorf("no state")
	}
	return s, err
}

func plBar(pos, dur float64, width int) string {
	width = min(max(width, 1), 20)
	n := 0
	if dur > 0 {
		n = int(pos / dur * float64(width))
	}
	n = min(max(n, 0), width)
	return strings.Repeat("█", n) + strings.Repeat("░", width-n)
}

func plClock(sec float64) string {
	s := int(max(sec, 0))
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s%3600/60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

type plTrack struct {
	id           int
	name, path   string
	fileID       string
	size         int64
	state        string
	st           plStatus
	msg          string
	send         func(string) error
	kill         func()
	cancel       context.CancelFunc
	began, touch time.Time
	dead         bool
	dur          float64
	kept         bool
	moved        bool
	played       float64
	tick         time.Time
	autoplay     bool
}

var (
	plMu     sync.Mutex
	plCur    *plTrack
	plSeq    int
	plOffers = map[string]plOffer{}
)

type plOffer struct {
	fileID, name, kind string
	size               int64
	dur                int
	local              string
	play               bool
	msg                int64
	seq                int
}

func plTrimOffers(m map[string]plOffer, max int) {
	for len(m) > max {
		oldK, oldS := "", int(^uint(0)>>1)
		for k, o := range m {
			if o.seq < oldS {
				oldK, oldS = k, o.seq
			}
		}
		delete(m, oldK)
	}
}

func plFailText(name, detail string) string {
	if plIsOgg(name) {
		return "Windows cannot play OGG/Opus (voice messages) by itself. Install ffmpeg once: 📺 Screen → \"📡 Channel\" → \"⬇ Install ffmpeg\" (it installs in the background); then voice messages play."
	}
	if detail == "" {
		detail = "format not supported?"
	}
	return "Could not play the file: " + detail
}

func playerOffer(chatID int64, fileID, name string, size int64, kind string, dur int) {
	if !plSupported {
		post(chatID, plNoWin, "")
		return
	}
	if size > 20<<20 && !mtReady() {
		post(chatID, fmt.Sprintf("\"%s\" is over 20 MB: Telegram does not serve such files to bots.", esc(name)), "")
		return
	}
	plMu.Lock()
	plSeq++
	tok := strconv.Itoa(plSeq)
	plOffers[tok] = plOffer{fileID: fileID, name: name, kind: kind, size: size, seq: plSeq, dur: dur}
	plTrimOffers(plOffers, 30)
	plMu.Unlock()
	kb := kbJSON(kbRows{{btn("🎧 Open player", "pl:go:"+tok), btn("💾 Save", "pl:sv:"+tok), btn("✖ Cancel", "pl:x:"+tok)}})
	safeGo(func() {
		id := sendHold(chatID, "🎧 <b>"+esc(name)+"</b>: play it on the PC?", kb)
		plMu.Lock()
		o, ok := plOffers[tok]
		if ok {
			o.msg = id
			plOffers[tok] = o
		}
		plMu.Unlock()
		if !ok && id != 0 {
			delMsg(chatID, id)
		}
	})
}

func plButton(chatID int64, rest string) string {
	op, arg, _ := strings.Cut(rest, ":")
	switch op {
	case "go", "sv", "x":
		plMu.Lock()
		o, ok := plOffers[arg]
		delete(plOffers, arg)
		plMu.Unlock()
		if !ok {
			return "this offer has expired"
		}
		if o.msg != 0 {
			delMsg(chatID, o.msg)
		}
		switch op {
		case "x":
			panelFollow(chatID)
			return "ok"
		case "sv":
			plSave(chatID, o.fileID, o.name, o.size)
			return ""
		}
		plPlay(chatID, o)
		return "downloading…"
	case "sv2":
		plMu.Lock()
		t := plCur
		plMu.Unlock()
		if t == nil {
			return "no file"
		}
		plSave(chatID, t.fileID, t.name, t.size)
		return ""
	}
	plMu.Lock()
	t := plCur
	if t != nil && t.dead && t.kept && fileExists(t.path) && op != "re" && op != "pp" {
		plMu.Unlock()
		return "Tap ▶️ Play to play it again"
	}
	if (op == "re" || op == "pp") && t != nil && t.dead && t.kept && fileExists(t.path) {
		o := plOffer{fileID: t.fileID, name: t.name, size: t.size, dur: int(t.dur), local: t.path, play: true}
		plMu.Unlock()
		plPlay(chatID, o)
		return ""
	}
	if t == nil || t.dead {
		plMu.Unlock()
		panelGo(chatID, "pl")
		return "Nothing is playing"
	}
	t.touch = time.Now()
	toastText := ""
	switch op {
	case "pp":
		switch t.state {
		case "playing":
			t.state = "paused"
			t.send(plEncode("pause", 0))
		case "paused":
			if !t.moved && t.st.Dur <= 0 {
				t.began = time.Now()
			}
			t.state = "playing"
			t.send(plEncode("play", 0))
		default:
			toastText = "not possible now"
		}
	case "sk":
		n, _ := strconv.Atoi(arg)
		if t.state == "playing" || t.state == "paused" {
			t.st.Pos = max(t.st.Pos+float64(n), 0)
			if t.st.Dur > 0 {
				t.st.Pos = min(t.st.Pos, t.st.Dur)
			}
			t.played = min(max(t.played+float64(n), 0), max(t.dur, 0))
			t.send(plEncode("seek", n))
		}
	case "v":
		n, _ := strconv.Atoi(arg)
		if t.state == "playing" || t.state == "paused" {
			t.st.Vol = min(max(t.st.Vol+n, 0), 100)
			t.send(plEncode("vol", t.st.Vol))
		}
	case "st":
		plStopLocked(t, "stopped")
		toastText = "stopped"
	}
	plMu.Unlock()
	panelGo(chatID, "pl")
	return toastText
}

func plSave(chatID int64, fileID, name string, size int64) {
	fileOffer(chatID, incoming{fileID: fileID, name: name, size: size}, cwd)
	fileOfferFlush(chatID)
}

func plStopLocked(t *plTrack, state string) {
	if t.dead {
		return
	}
	t.dead, t.state = true, state
	if t.cancel != nil {
		t.cancel()
	}
	if t.kill != nil {
		t.kept = state == "stopped" || state == "ended"
		t.kill()
		if t.kept {
			time.AfterFunc(plMaxPanel, func() {
				plMu.Lock()
				defer plMu.Unlock()
				if plCur == t && t.kept {
					t.kept = false
					os.Remove(t.path)
				}
			})
		}
	} else {
		os.Remove(t.path)
	}
}

func plPlay(chatID int64, o plOffer) {
	plMu.Lock()
	if old := plCur; old != nil {
		plStopLocked(old, "stopped")
		if old.path != o.local {
			old.kept = false
			os.Remove(old.path)
		}
	}
	plSeq++
	t := &plTrack{id: plSeq, name: o.name, fileID: o.fileID, size: o.size, state: "loading",
		began: time.Now(), touch: time.Now(), st: plStatus{Vol: 100}, dur: float64(o.dur), autoplay: o.play}
	t.path = filepath.Join(filesDir, plTempName(o.name, o.kind, t.id))
	if o.local != "" {
		t.path = o.local
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	plCur = t
	plMu.Unlock()
	mt := t.size > 20<<20 && mtReady()
	panelGo(chatID, "pl")
	safeGo(func() { defer cancel(); plRun(ctx, chatID, t, mt) })
}

func plRun(ctx context.Context, chatID int64, t *plTrack, mt bool) {
	os.MkdirAll(filesDir, 0o700)
	var err error
	if fileExists(t.path) {
	} else if mt {
		err = mtDownload(ctx, t.fileID, t.size, t.path, nil)
	} else {
		_, err = downloadToFile(ctx, t.fileID, t.path, nil)
	}
	plMu.Lock()
	if t.dead {
		plMu.Unlock()
		os.Remove(t.path)
		return
	}
	if err != nil {
		t.state, t.msg, t.dead = "error", "Could not download: "+err.Error(), true
		plMu.Unlock()
		os.Remove(t.path)
		plRefresh(chatID, t)
		return
	}
	if plIsOgg(t.path) || (plIsOgg(t.name) && !strings.EqualFold(filepath.Ext(t.path), ".wav")) {
		plMu.Unlock()
		wav := plToWav(ctx, t.path)
		plMu.Lock()
		if t.dead {
			plMu.Unlock()
			os.Remove(wav)
			os.Remove(t.path)
			return
		}
		if wav != "" {
			os.Remove(t.path)
			t.path = wav
		}
	}
	send, kill, err := plSpawn(t.path,
		func(line string) { plOnLine(chatID, t, line) },
		func() { plOnExit(chatID, t) })
	if err != nil {
		t.state, t.msg, t.dead = "error", plFailText(t.name, err.Error()), true
		plMu.Unlock()
		os.Remove(t.path)
		plRefresh(chatID, t)
		return
	}
	t.send, t.kill, t.state, t.began = send, kill, "paused", time.Now()
	if t.autoplay {
		t.state = "playing"
		t.send(plEncode("play", 0))
	}
	plMu.Unlock()
	plRefresh(chatID, t)
	plPoll(chatID, t)
}

func plPoll(chatID int64, t *plTrack) {
	for {
		time.Sleep(time.Second)
		plMu.Lock()
		if t.dead {
			plMu.Unlock()
			return
		}
		if t.state != "playing" && time.Since(t.touch) > plMaxPanel {
			plStopLocked(t, "stopped")
			plMu.Unlock()
			return
		}
		t.send(plEncode("status", 0))
		if t.st.Dur <= 0 && !t.moved && t.state == "playing" && time.Since(t.began) > plOpenWait {
			t.state, t.msg = "error", plFailText(t.name, "")
			plStopLocked(t, "error")
			plMu.Unlock()
			plRefresh(chatID, t)
			return
		}
		plMu.Unlock()
	}
}

func plOnLine(chatID int64, t *plTrack, line string) {
	s, err := plParseStatus(line)
	if err != nil {
		return
	}
	plMu.Lock()
	if t.dead {
		plMu.Unlock()
		return
	}
	if s.Pos > 0 {
		t.moved = true
	}
	if s.Dur <= 0 && t.dur > 0 && t.moved {
		now := time.Now()
		if t.state == "playing" && !t.tick.IsZero() {
			t.played += now.Sub(t.tick).Seconds()
		}
		t.tick = now
		s.Dur = t.dur
		if s.Pos <= 0 {
			s.Pos = min(max(t.played, 0), t.dur)
		}
		if t.state == "playing" && t.played > t.dur+1.5 && s.State != "paused" {
			s.State = "ended"
		}
	}
	t.st = s
	switch s.State {
	case "ended":
		plStopLocked(t, "ended")
	case "error":
		t.msg = plFailText(t.name, s.Err)
		plStopLocked(t, "error")
	default:
		if t.state == "playing" || t.state == "paused" {
			t.state = s.State
		}
	}
	live := t.state == "playing" && time.Since(t.touch) < plMaxPanel
	final := t.dead
	plMu.Unlock()
	if live || final {
		plRefresh(chatID, t)
	}
}

func plOnExit(chatID int64, t *plTrack) {
	plMu.Lock()
	if !t.kept {
		os.Remove(t.path)
	}
	crashed := !t.dead
	if crashed {
		t.dead, t.state, t.msg = true, "error", plFailText(t.name, "the player closed")
	}
	plMu.Unlock()
	if crashed {
		plRefresh(chatID, t)
	}
}

func plRefresh(chatID int64, t *plTrack) {
	handMu.Lock()
	defer handMu.Unlock()
	if panelMsg == 0 && panelPend && panelChat == chatID && panelScreen == "pl" {
		panelLate = "pl"
		return
	}
	if panelMsg == 0 || panelChat != chatID || panelScreen != "pl" {
		return
	}
	text, rows := plScreen()
	kb := kbJSON(rows)
	editLater(chatID, panelMsg, text, kb)
	panelHash = plHash(text + kb)
}

func plScreen() (string, kbRows) {
	plMu.Lock()
	defer plMu.Unlock()
	t := plCur
	if t == nil {
		return "🎧 <b>Player</b>\n\nNothing is playing.\n\n<b>How:</b> record a voice message or send an audio file to this chat, then tap \"🎧 Open player\" under it. The sound starts when you tap ▶️ Play.", kbRows{nav("pl")}
	}
	var b strings.Builder
	b.WriteString("🎧 <b>" + esc(t.name) + "</b>\n\n")
	rows := kbRows{}
	vol := func() {
		if t.st.Vol > 0 || t.state != "loading" {
			fmt.Fprintf(&b, "\n🔊 Volume %d%%", t.st.Vol)
		}
	}
	seekVol := []map[string]string{btn("⏪ 10 s", "pl:sk:-10"), btn("⏩ 10 s", "pl:sk:10")}
	volRow := []map[string]string{btn("🔉 −10", "pl:v:-10"), btn("🔊 +10", "pl:v:10")}
	switch t.state {
	case "loading":
		b.WriteString("⏳ Loading…")
	case "error":
		b.WriteString("⚠️ " + esc(t.msg))
		rows = append(rows, []map[string]string{btn("💾 Save to the PC", "pl:sv2")})
	case "ended", "stopped":
		b.WriteString("⏸ Paused")
		d := max(t.dur, t.st.Dur)
		fmt.Fprintf(&b, "\n<code>%s %s / %s</code>", plBar(0, d, 20), plClock(0), plClock(d))
		vol()
		if t.kept && fileExists(t.path) {
			rows = append(rows, []map[string]string{btnStyle("▶️ Play", "pl:pp", "success"), btn("💾 Save", "pl:sv2")}, seekVol, volRow)
		}
	default:
		playing := t.state == "playing"
		b.WriteString(map[bool]string{true: "▶️ Playing", false: "⏸ Paused"}[playing])
		fmt.Fprintf(&b, "\n<code>%s %s / %s</code>", plBar(t.st.Pos, t.st.Dur, 20), plClock(t.st.Pos), plClock(t.st.Dur))
		vol()
		pp := btnStyle("▶️ Play", "pl:pp", "success")
		if playing {
			pp = btn("⏸ Pause", "pl:pp")
		}
		rows = append(rows, []map[string]string{pp, btn("💾 Save", "pl:sv2")}, seekVol, volRow)
	}
	return b.String(), append(rows, nav("pl"))
}

func plHash(s string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(s))
	return h.Sum64()
}

func plToWav(ctx context.Context, path string) string {
	ff := stFFPath()
	if ff == "" {
		return ""
	}
	out := strings.TrimSuffix(path, filepath.Ext(path)) + ".wav"
	if strings.EqualFold(out, path) {
		return ""
	}
	c := exec.CommandContext(ctx, ff, "-hide_banner", "-loglevel", "error", "-y", "-i", path, out)
	hideCmd(c)
	if err := c.Run(); err != nil || !fileExists(out) {
		os.Remove(out)
		return ""
	}
	return out
}

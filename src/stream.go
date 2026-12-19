package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	streamURL string
	streamKey string
)

func init() {
	extScreens["st"] = func(arg string) (string, kbRows) {
		if src, ok := strings.CutPrefix(arg, "ok"); ok && roleOf(authUser) != roleViewer {
			return stConfirmScreen(src)
		}
		return stScreen()
	}
	extScreens["sk"] = stKeysScreen
	extButtons["st"] = stButton
}

func stValidURL(u string) bool {
	l := strings.ToLower(u)
	if len(u) > 300 || strings.ContainsAny(u, " \t\r\n\"'") {
		return false
	}
	for _, p := range []string{"rtmp://", "rtmps://"} {
		if strings.HasPrefix(l, p) && len(l) > len(p)+2 && !strings.HasPrefix(l[len(p):], "/") {
			return true
		}
	}
	return false
}

func stValidKey(k string) bool {
	if len(k) < 4 || len(k) > 200 || strings.HasPrefix(k, "-") {
		return false
	}
	for _, r := range k {
		if r <= ' ' || r == 0x7f || r == '"' || r == '\'' {
			return false
		}
	}
	return true
}

func stMask(k string) string {
	r := []rune(k)
	if len(r) <= 4 {
		return "…"
	}
	return "…" + string(r[len(r)-4:])
}

func stHost(u string) string {
	_, h, _ := strings.Cut(u, "://")
	h, _, _ = strings.Cut(h, "/")
	if i := strings.LastIndex(h, "@"); i >= 0 {
		h = h[i+1:]
	}
	return h
}

func stJoinURL(u, k string) string { return strings.TrimRight(u, "/") + "/" + strings.TrimLeft(k, "/") }

func stValidLink(l string) bool {
	return strings.HasPrefix(l, "https://t.me/") && len(l) > 14 && len(l) < 200 && !strings.ContainsAny(l, " \"'\r\n")
}

func stKeysOK() bool {
	var ok bool
	if stateGet("stream.ok", &ok) && ok {
		return true
	}
	c := cfgOpt()
	return c.StreamKey != "" && c.StreamKey == streamKey
}

func sndBtn(muted bool, data string) map[string]string {
	return btn(map[bool]string{true: "🔇 Sound off", false: "🔊 Sound on"}[muted], data)
}

func micBtn(on bool, data string) map[string]string {
	return btn(map[bool]string{true: "🎙 Mic on", false: "🎙 Mic off"}[on], data)
}

func stConfirmScreen(src string) (string, kbRows) {
	use := "st:use" + src
	t := "🔑 <b>Check the stream keys</b>\n\nThese keys were not entered on this PC: they came from your other PC or from the setup. Start only if they are the keys of your channel's live stream.\n\n" +
		"<pre>" + esc(fmt.Sprintf("server  %s\nkey     %s", trunc(stHost(streamURL), 24), stMask(streamKey))) + "</pre>\n" +
		"<b>Buttons</b>\n• ✅ Use them: " + map[bool]string{true: "run the test with these keys.", false: "start the stream with these keys."}[src == "test"]
	if roleOf(authUser) == roleOwner {
		t += "\n• 🔑 Other keys: enter the server URL and key from your channel.\n• 🗑 Revoke: forget the keys on all your PCs."
	}
	rows := kbRows{{btnStyle("✅ Use them", use, "success")}}
	if roleOf(authUser) == roleOwner {
		rows = append(rows, []map[string]string{btn("🔑 Other keys", "st:key"), btnStyle("🗑 Revoke", "st:del", "danger")})
	}
	return t, append(rows, nav("st:ok"+src))
}

func stKeysScreen(string) (string, kbRows) {
	t := "📡 <b>Stream keys</b>\n\nScreen stream and the camera channel send live video to your private Telegram channel. For that the bot needs the channel's <b>Server URL</b> and <b>Stream Key</b>.\n\n"
	if streamURL == "" || streamKey == "" {
		t += "<b>Now</b>\nNo keys yet.\n\n"
	} else {
		t += "<b>Now</b>\n<pre>" + esc(fmt.Sprintf("server  %s\nkey     %s", trunc(stHost(streamURL), 24), stMask(streamKey))) + "</pre>\n"
	}
	t += "<b>Where to get them</b>\n1. Open your channel's profile → \"Live Stream\" → \"Start With…\" → \"Start Streaming\".\n2. In the running stream open its settings (⚙) and copy the \"Server URL\" and the \"Stream Key\".\n\n" +
		"<b>Applies to</b>\n🌐 All your PCs, also ones added later. One set of keys works everywhere.\n\n" +
		"<b>Buttons</b>\n• 🔑 Enter keys: send the URL, then the key.\n• 🔗 Channel: a link for the \"Open channel\" button.\n• 🗑 Revoke: forget the keys on all your PCs. To make the old key useless, also revoke it in the stream settings in Telegram."
	if roleOf(panelActor()) != roleOwner {
		return t + "\n\nOnly the owner can change the keys.", kbRows{nav("sk")}
	}
	rows := kbRows{{btn("🔑 Enter keys", "st:key"), btn("🔗 Channel", "st:link")}}
	if streamKey != "" {
		rows = append(rows, []map[string]string{btnStyle("🗑 Revoke keys", "st:del", "danger")})
	}
	return t, append(rows, nav("sk"))
}

func stSave(chatID int64, u, k string) {
	streamURL, streamKey = u, k
	statePut("stream.ok", u != "")
	pcShareKeys("s")
	safeGo(func() {
		where := "on all your PCs"
		msg := "✅ Stream key saved " + where + "."
		if err := cfgPersist(); err != nil {
			msg = "⚠️ The key works until RemoTool restarts, but could not be saved: " + esc(err.Error())
		} else if u == "" {
			msg = "✅ Stream key removed " + where + "."
		}
		post(chatID, msg, "")
	})
}

type stFinder struct {
	Exe, Data, LocalApp string
	LookPath            func(string) (string, error)
}

func stFindIn(f stFinder) string {
	for _, d := range []string{f.Exe, f.Data} {
		if d != "" {
			if p := filepath.Join(d, "ffmpeg.exe"); fileExists(p) {
				return p
			}
		}
	}
	if f.LookPath != nil {
		if p, err := f.LookPath("ffmpeg"); err == nil && p != "" {
			return p
		}
	}
	if f.LocalApp == "" {
		return ""
	}
	wg := filepath.Join(f.LocalApp, "Microsoft", "WinGet")
	if p := filepath.Join(wg, "Links", "ffmpeg.exe"); fileExists(p) {
		return p
	}
	var best string
	var bt time.Time
	for _, pat := range []string{
		filepath.Join(wg, "Packages", "Gyan.FFmpeg*", "*", "bin", "ffmpeg.exe"),
		filepath.Join(wg, "Packages", "Gyan.FFmpeg*", "bin", "ffmpeg.exe"),
	} {
		ms, _ := filepath.Glob(pat)
		for _, m := range ms {
			if fi, err := os.Stat(m); err == nil && (best == "" || fi.ModTime().After(bt)) {
				best, bt = m, fi.ModTime()
			}
		}
	}
	return best
}

func stFindFFmpeg() string {
	return stFindIn(stFinder{Exe: exeDir(), Data: dataDir(), LocalApp: os.Getenv("LOCALAPPDATA"), LookPath: exec.LookPath})
}

type stPreset struct {
	Name         string
	W, H, FPS, K int
}

var stPresets = []stPreset{{"Economy", 1280, 720, 15, 1000}, {"Normal", 1280, 720, 30, 2000}, {"Sharp", 1920, 1080, 30, 3000}}
var stTimers = []int{30, 60, 120, 0}

const stAudioSrc = "anoisesrc=color=pink:amplitude=0.0003:sample_rate=44100,aformat=channel_layouts=stereo"

var stEncOrder = []string{"libx264", "h264_nvenc", "h264_qsv", "h264_amf", "h264_mf"}

type stOpts struct {
	Preset, Mon, Timer int
	Mute, Mic          bool
	stop               context.Context
}

func (o stOpts) sound() bool { return !o.Mute || o.Mic }

func stLoadOpts() stOpts {
	o := stOpts{Preset: 0, Mon: 1, Timer: 60}
	stateGet("stream.opts", &o)
	if o.Preset < 0 || o.Preset >= len(stPresets) {
		o.Preset = 0
	}
	if o.Mon < 1 {
		o.Mon = 1
	}
	return o
}

func stTimerLabel(m int) string {
	switch {
	case m == 0:
		return "∞"
	case m < 60:
		return strconv.Itoa(m) + " min"
	}
	return strconv.Itoa(m/60) + " h"
}

func stFit(mw, mh, w, h int) (int, int) {
	if mw <= 0 || mh <= 0 {
		return w, h
	}
	ow, oh := mw, mh
	if mw > w || mh > h {
		if mw*h > mh*w {
			ow, oh = w, mh*w/mw
		} else {
			ow, oh = mw*h/mh, h
		}
	}
	return max(ow&^1, 2), max(oh&^1, 2)
}

type stArgsIn struct {
	Enc, Cap string
	NoBlt    bool
	Zero     bool
	Preset   stPreset
	Mon      scrMon
	MonIdx   int
	URL, Key string
	Sound    bool
	Cam      string
}

func stArgs(a stArgsIn) []string {
	p := a.Preset
	w, h := stFit(a.Mon.W, a.Mon.H, p.W, p.H)
	if a.Mon.W <= 0 || a.Mon.H <= 0 {
		a.Mon.W, a.Mon.H = w, h
	}
	size, fps := fmt.Sprintf("%d:%d", w, h), strconv.Itoa(p.FPS)
	pix := "nv12"
	if a.Enc == "libx264" {
		pix = "yuv420p"
	}
	args := []string{"-hide_banner", "-loglevel", "warning", "-nostats", "-progress", "pipe:2"}
	if a.Sound {
		args = append(args, waArgs()...)
	} else {
		args = append(args, "-nostdin", "-f", "lavfi", "-i", stAudioSrc)
	}
	vmap := "1:v"
	if a.Cam == stMicStill {
		args = append(args, "-f", "lavfi", "-i", fmt.Sprintf("color=c=0x1e2a38:s=1280x720:r=%s", fps), "-vf", "format="+pix)
	} else if a.Cam != "" {
		args = append(append(append(args, "-f", "dshow"), ffInQueue("512")...), "-rtbufsize", "128M", "-i", "video="+a.Cam,
			"-vf", fmt.Sprintf("scale=-2:%d,format=%s", p.H, pix), "-r", fps)
	} else if a.Cap == "ddagrab" {
		src := fmt.Sprintf("ddagrab=output_idx=%d:framerate=%s", a.MonIdx, fps)
		if a.Zero {
			args = append(args, "-filter_complex", src+",scale_d3d11="+size+":format=nv12[v]")
		} else {
			args = append(args, "-filter_complex", src+",hwdownload,format=bgra,scale="+size+",format="+pix+"[v]")
		}
		vmap = "[v]"
	} else {
		args = append(append(append(args, "-f", "gdigrab"), ffInQueue("512")...), "-framerate", fps, "-draw_mouse", "1")
		if a.NoBlt {
			args = append(args, "-use_captureblt", "0")
		}
		args = append(args,
			"-offset_x", strconv.Itoa(a.Mon.X), "-offset_y", strconv.Itoa(a.Mon.Y),
			"-video_size", fmt.Sprintf("%dx%d", a.Mon.W, a.Mon.H), "-i", "desktop",
			"-vf", "scale="+size+",format="+pix)
	}
	args = append(args, "-map", vmap, "-map", "0:a", "-c:v", a.Enc)
	switch a.Enc {
	case "libx264":
		args = append(args, "-preset", "superfast", "-tune", "zerolatency", "-profile:v", "main", "-bf", "0",
			"-keyint_min", strconv.Itoa(2*p.FPS), "-sc_threshold", "0")
	case "h264_nvenc":
		args = append(args, "-preset", "p1", "-tune", "ll", "-rc", "cbr", "-bf", "0")
	case "h264_amf":
		args = append(args, "-usage", "lowlatency", "-rc", "cbr")
	case "h264_mf":
		args = append(args, "-rate_control", "cbr")
	}
	b := strconv.Itoa(p.K) + "k"
	args = append(args, "-b:v", b, "-maxrate", b, "-bufsize", strconv.Itoa(2*p.K)+"k", "-g", strconv.Itoa(2*p.FPS),
		"-c:a", "aac", "-b:a", "128k", "-ar", "44100", "-f", "flv", "-flvflags", "no_duration_filesize", stJoinURL(a.URL, a.Key))
	return args
}

type stCaps struct {
	Cap, Enc string
	NoBlt    bool
}

type stRunFn func(path string, args []string, timeout time.Duration) (string, error)

var ffWhoCache sync.Map

func ffWho(ff string) string {
	key := ff
	if fi, err := os.Stat(ff); err == nil {
		key += "|" + strconv.FormatInt(fi.Size(), 10) + "|" + fi.ModTime().String()
	}
	if v, ok := ffWhoCache.Load(key); ok {
		return v.(string)
	}
	out, _ := stExec(ff, []string{"-hide_banner", "-version"}, 10*time.Second)
	ver, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	ver = strings.TrimPrefix(strings.Fields(ver + " ? ? ?")[2], "n")
	w := ff + ", version " + ver
	if ver != "?" {
		ffWhoCache.Store(key, w)
	}
	return w
}

func ffInQueue(n string) []string {
	if ffInQueueOK(stFFPath()) {
		return []string{"-thread_queue_size", n}
	}
	return nil
}

var ffInQueueOK = func(ff string) bool {
	if ff == "" {
		return false
	}
	_, ver, _ := strings.Cut(ffWho(ff), ", version ")
	return ffVerBefore91(ver)
}

var ffZeroOK = func(ff string) bool {
	if ff == "" {
		return true
	}
	_, ver, _ := strings.Cut(ffWho(ff), ", version ")
	var maj int
	n, _ := fmt.Sscanf(ver, "%d", &maj)
	return n < 1 || maj >= 8
}

func ffVerBefore91(ver string) bool {
	var maj, min int
	if n, _ := fmt.Sscanf(ver, "%d.%d", &maj, &min); n < 1 {
		return false
	}
	return maj < 9 || (maj == 9 && min < 1)
}

func ffFail(ff, log string) string {
	return "<pre>" + esc(stErrTail(log, "")) + "</pre>\n<i>ffmpeg: " + esc(ffWho(ff)) + "</i>"
}

func stRecord(path string, args []string, timeout time.Duration, o stOpts) (string, error) {
	var out stRing
	p, err := stSpawn(path, args, &out, o)
	if err != nil {
		return err.Error(), err
	}
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case err = <-done:
	case <-time.After(timeout):
		p.Kill()
		err = <-done
		if err == nil {
			err = errors.New("ffmpeg did not finish in time")
		}
	}
	return out.take(), err
}

func stExec(path string, args []string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, path, args...)
	stPrep(c)
	c.Env = childEnv()
	out, err := c.CombinedOutput()
	return string(out), err
}

func stProbe(ff string, run stRunFn) stCaps {
	c := stCaps{Cap: "gdigrab"}
	if out, err := run(ff, []string{"-hide_banner", "-loglevel", "quiet", "-filter_complex",
		"ddagrab=framerate=5,hwdownload,format=bgra,scale=16:9,format=gray", "-frames:v", "1", "-f", "rawvideo", "-"}, 15*time.Second); err == nil && stLit(out) {
		c.Cap = "ddagrab"
	}
	if out, _ := run(ff, []string{"-hide_banner", "-h", "demuxer=gdigrab"}, 10*time.Second); strings.Contains(out, "use_captureblt") {
		c.NoBlt = true
	}
	for _, e := range stEncOrder {
		if _, err := run(ff, []string{"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=s=640x360:r=5",
			"-frames:v", "5", "-c:v", e, "-f", "null", "-"}, 10*time.Second); err == nil {
			c.Enc = e
			break
		}
	}
	return c
}

func stLit(frame string) bool {
	if len(frame) != 16*9 {
		return false
	}
	for i := 0; i < len(frame); i++ {
		if frame[i] > 12 {
			return true
		}
	}
	return false
}

type stCapsRec struct {
	Key  string
	Caps stCaps
}

func stCapsCached(ff string) stCaps {
	key := ff
	if fi, err := os.Stat(ff); err == nil {
		key = fmt.Sprintf("%s|%d|%d|v3", ff, fi.Size(), fi.ModTime().UnixNano())
	}
	var r stCapsRec
	if stateGet("stream.caps", &r) && r.Key == key && r.Caps.Enc != "" {
		return r.Caps
	}
	c := stProbe(ff, stExec)
	if c.Enc != "" && c.Cap == "ddagrab" {
		statePut("stream.caps", stCapsRec{key, c})
	}
	return c
}

const (
	stkOther = iota
	stkKey
	stkNet
	stkEnc
	stkInput
)

const (
	stMsgKey   = "Telegram closed the stream: the live stream in the channel was ended, or the key changed. Start it again in the channel and check the key with \"🔑 Change\""
	stMsgNet   = "no connection to Telegram"
	stMsgEnc   = "encoder not supported — switching"
	stMsgOther = "ffmpeg exited"
)

var stHTTPAuth = regexp.MustCompile(`\b40[13]\b`)

func stClassify(s string) int {
	s = strings.ToLower(s)
	has := func(l ...string) bool {
		for _, x := range l {
			if strings.Contains(s, x) {
				return true
			}
		}
		return false
	}
	switch {
	case has("error opening input", "error parsing options for input", "could not find codec parameters", "could not enumerate", "could not run graph", "error opening input file"):
		return stkInput
	case has("server error", "unauthorized", "forbidden", "badname", "access denied", "authentication failed", "netstream.publish") || stHTTPAuth.MatchString(s):
		return stkKey
	case has("unknown encoder", "encoder not found", "error while opening encoder", "could not open encoder", "openencodesessionex",
		"no capable devices", "cannot load nvcuda", "error initializing output stream", "error initializing filter",
		"device creation failed", "not supported", "function not implemented", "no such filter",
		"nothing was written into output", "terminating thread with error"):
		return stkEnc
	case has("connection refused", "timed out", "failed to resolve", "could not resolve", "name or service not known", "no route",
		"unreachable", "connection reset", "broken pipe", "input/output error", "error writing", "cannot open connection",
		"unable to connect", "host is down", "network"):
		return stkNet
	}
	return stkOther
}

func stMsgOf(kind int) string {
	switch kind {
	case stkKey:
		return stMsgKey
	case stkNet:
		return stMsgNet
	case stkEnc:
		return "encoder not supported"
	}
	return stMsgOther
}

var stBackoff = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}

type stPlan struct {
	Cap, Enc string
	Zero     bool
	NoBlt    bool
	restarts int
}

func stNewPlan(c stCaps) *stPlan {
	return &stPlan{Cap: c.Cap, Enc: c.Enc, NoBlt: c.NoBlt, Zero: c.Cap == "ddagrab" && (c.Enc == "h264_nvenc" || c.Enc == "h264_qsv" || c.Enc == "h264_amf") && ffZeroOK(stFFPath())}
}

func (p *stPlan) degrade() (notice string, ok bool) {
	switch {
	case p.Zero:
		p.Zero = false
	case p.Cap == "ddagrab":
		p.Cap = "gdigrab"
	case p.Enc != "libx264":
		p.Enc = "libx264"
		return stMsgEnc, true
	default:
		return "", false
	}
	return "", true
}

type stDecision struct {
	Restart bool
	Wait    time.Duration
	Notice  string
	Why     string
}

func (p *stPlan) onExit(ran time.Duration, stderr string) stDecision {
	kind := stClassify(stderr)
	if ran > time.Minute {
		p.restarts = 0
	}
	if kind == stkKey {
		return stDecision{Why: stMsgKey}
	}
	if kind == stkInput {
		return stDecision{Why: "ffmpeg could not open the screen, camera or sound"}
	}
	if kind == stkEnc || (kind == stkOther && ran < 5*time.Second) {
		if n, ok := p.degrade(); ok {
			return stDecision{Restart: true, Notice: n}
		}
	}
	p.restarts++
	if p.restarts > len(stBackoff) {
		if p.Cap == "ddagrab" {
			p.Zero, p.Cap, p.restarts = false, "gdigrab", 0
			return stDecision{Restart: true}
		}
		return stDecision{Why: stMsgOf(kind)}
	}
	return stDecision{Restart: true, Wait: stBackoff[p.restarts-1]}
}

type stRing struct {
	mu     sync.Mutex
	b      []byte
	part   []byte
	frames int64
	kbit   string
	at     time.Time
}

var stProgKeys = set("frame", "fps", "bitrate", "total_size", "out_time", "out_time_us", "out_time_ms", "speed",
	"progress", "dup_frames", "drop_frames", "stream_0_0_q", "stream_1_0_q")

func (r *stRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.part = append(r.part, p...)
	for {
		i := bytes.IndexByte(r.part, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSpace(string(r.part[:i]))
		r.part = r.part[i+1:]
		if k, v, ok := strings.Cut(line, "="); ok && stProgKeys[k] && !strings.Contains(k, " ") {
			switch k {
			case "frame":
				r.frames, _ = strconv.ParseInt(v, 10, 64)
				r.at = time.Now()
			case "bitrate":
				r.kbit = strings.TrimSuffix(v, "kbits/s")
			}
			continue
		}
		r.b = append(r.b, line+"\n"...)
	}
	if len(r.part) > 4096 {
		r.b, r.part = append(r.b, r.part...), nil
	}
	if len(r.b) > 4096 {
		r.b = append([]byte(nil), r.b[len(r.b)-4096:]...)
	}
	return len(p), nil
}

func (r *stRing) counters() (int64, string, time.Time) {
	if r == nil {
		return 0, "", time.Time{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.frames, r.kbit, r.at
}

func (r *stRing) take() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := string(r.b) + string(r.part)
	r.b, r.part = nil, nil
	return s
}

type stProc interface {
	Wait() error
	Kill()
	PID() int
}

type stExecProc struct {
	c     *exec.Cmd
	loose bool
}

func (p stExecProc) Wait() error {
	err := p.c.Wait()
	stLooseMu.Lock()
	delete(stLoose, p.c.Process.Pid)
	stLooseMu.Unlock()
	return err
}
func (p stExecProc) Kill()    { p.c.Process.Kill() }
func (p stExecProc) PID() int { return p.c.Process.Pid }

var (
	stLooseMu sync.Mutex
	stLoose   = map[int]*os.Process{}
)

func stShutdown() {
	stLooseMu.Lock()
	defer stLooseMu.Unlock()
	for _, p := range stLoose {
		p.Kill()
	}
}

type stDeadlineW struct{ c net.Conn }

func (w stDeadlineW) Write(p []byte) (int, error) {
	w.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return w.c.Write(p)
}

var stSpawn = func(path string, args []string, stderr io.Writer, o stOpts) (stProc, error) {
	var ln net.Listener
	if i := slices.Index(args, waIn); i >= 0 {
		var err error
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return nil, err
		}
		args = slices.Clone(args)
		args[i] = "tcp://" + ln.Addr().String()
	}
	c := exec.Command(path, args...)
	stPrep(c)
	c.Env = childEnv()
	c.Stderr = stderr
	if err := c.Start(); err != nil {
		if ln != nil {
			ln.Close()
		}
		return nil, err
	}
	if ln != nil {
		safeGo(func() {
			defer ln.Close()
			ln.(*net.TCPListener).SetDeadline(time.Now().Add(20 * time.Second))
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			ctx := o.stop
			if ctx == nil {
				ctx = context.Background()
			}
			if _, err := conn.Write(waHeader()); err == nil {
				waStream(ctx, stDeadlineW{conn}, !o.Mute, o.Mic, waMicID())
			}
		})
	}
	loose := !stAttach(c.Process.Pid)
	if loose {
		stLooseMu.Lock()
		stLoose[c.Process.Pid] = c.Process
		stLooseMu.Unlock()
	}
	return stExecProc{c, loose}, nil
}

var stAfter = time.After

type stSess struct {
	chat    int64
	ff      string
	url     string
	key     string
	opt     stOpts
	mon     scrMon
	monIdx  int
	plan    *stPlan
	started time.Time
	until   time.Time
	stopCh  chan struct{}
	once    sync.Once
	ring    *stRing
	cam     string

	mu     sync.Mutex
	reason string
	pid    int
	loose  bool
	cpuAt  time.Time
	cpuT   time.Duration
	cpuPct float64
}

var (
	stMu     sync.Mutex
	stCur    *stSess
	stBusy   string
	stCancel bool
)

func (s *stSess) stop(reason string) {
	s.once.Do(func() {
		s.mu.Lock()
		s.reason = reason
		s.mu.Unlock()
		close(s.stopCh)
	})
}

func stStopAll(reason string) {
	stMu.Lock()
	s := stCur
	if s == nil && stBusy == "probe" {
		stCancel = true
	}
	stMu.Unlock()
	if s != nil {
		s.stop(reason)
	}
}

func stStopChat(chatID int64) {
	stMu.Lock()
	s := stCur
	if s == nil && stBusy == "probe" {
		stCancel = true
	}
	stMu.Unlock()
	if s != nil && s.chat == chatID {
		s.stop("access revoked")
	}
}

func stBegin(what string) bool {
	stMu.Lock()
	defer stMu.Unlock()
	if stCur != nil || stBusy != "" {
		return false
	}
	stBusy, stCancel = what, false
	return true
}

func stEnd() {
	stMu.Lock()
	stBusy = ""
	stMu.Unlock()
}

func (s *stSess) args() []string {
	return stArgs(stArgsIn{Enc: s.plan.Enc, Cap: s.plan.Cap, Zero: s.plan.Zero, NoBlt: s.plan.NoBlt, Preset: stPresets[s.opt.Preset],
		Mon: s.mon, MonIdx: s.monIdx, URL: s.url, Key: s.key, Sound: s.opt.sound(), Cam: s.cam})
}

func (s *stSess) run() {
	defer s.finish()
	safeGo(func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-t.C:
				handMu.Lock()
				if panelChat == s.chat && (panelScreen == "st" || panelScreen == "cam:s" || panelScreen == "cam:sm") {
					showPanel(s.chat, panelScreen)
				}
				handMu.Unlock()
			}
		}
	})
	var dl <-chan time.Time
	if !s.until.IsZero() {
		dl = stAfter(time.Until(s.until))
	}
	for {
		select {
		case <-s.stopCh:
			return
		default:
		}
		p, err := stSpawn(s.ff, s.args(), s.ring, s.opt)
		if err != nil {
			s.stop("ffmpeg did not start")
			return
		}
		s.mu.Lock()
		s.pid, s.cpuAt, s.cpuT = p.PID(), time.Time{}, 0
		ep, ok := p.(stExecProc)
		s.loose = ok && ep.loose
		s.mu.Unlock()
		exited := make(chan error, 1)
		go func() { exited <- p.Wait() }()
		t0 := time.Now()
		select {
		case <-s.stopCh:
			p.Kill()
			<-exited
			return
		case <-dl:
			p.Kill()
			<-exited
			s.stop("the timer expired")
			return
		case <-exited:
		}
		errText := s.ring.take()
		s.mu.Lock()
		d := s.plan.onExit(time.Since(t0), errText)
		s.mu.Unlock()
		if !d.Restart {
			why := d.Why
			if t := stErrTail(errText, s.key); t != "" {
				why += "\nffmpeg said: " + t
			}
			s.stop(why)
			return
		}
		if d.Notice != "" {
			post(s.chat, "⚠️ "+d.Notice, "")
		}
		select {
		case <-s.stopCh:
			return
		case <-dl:
			s.stop("the timer expired")
			return
		case <-stAfter(d.Wait):
		}
	}
}

func (s *stSess) finish() {
	stMu.Lock()
	if stCur == s {
		stCur = nil
	}
	stMu.Unlock()
	s.mu.Lock()
	why := s.reason
	s.mu.Unlock()
	post(s.chat, "⏹ <b>Stream stopped</b>: "+esc(why)+".\nIf the broadcast in the channel is still open, press \"End live stream\" there.", "")
	stRefresh(s.chat)
}

func stErrTail(s, key string) string {
	var keep []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "frame=") {
			keep = append(keep, l)
		}
	}
	if len(keep) > 2 {
		keep = keep[len(keep)-2:]
	}
	t := strings.Join(keep, " | ")
	if key != "" {
		t = strings.ReplaceAll(t, key, "***")
	}
	return trunc(t, 300)
}

func stRefresh(chatID int64) {
	safeGo(func() {
		handMu.Lock()
		defer handMu.Unlock()
		if panelChat == chatID && ffScreen(panelScreen) {
			showPanel(chatID, panelScreen)
		}
	})
}

func ffScreen(s string) bool {
	id, _, _ := strings.Cut(s, ":")
	return id == "st" || id == "cam" || s == "lv:rec" || strings.HasPrefix(s, "lv:rec")
}

func ffInstallText() string {
	stMu.Lock()
	busy := stBusy
	stMu.Unlock()
	if busy == "install" {
		t := "⏬ <b>Installing ffmpeg</b> in the background (about 110 MB)."
		if l := stDlLine(); l != "" {
			t += "\n\n" + esc(l)
		}
		return t + "\n\n<i>This screen updates by itself. You can leave it: a message arrives when ffmpeg is ready.</i>\n<i>\"✖ Cancel\" stops the installation.</i>"
	}
	if stFFPath() == "" {
		return "<b>ffmpeg is needed</b>\nIt records and encodes video and sound. It installs with one button (about 110 MB), in the background, without windows on the PC."
	}
	return ""
}

func ffInstallRow() []map[string]string {
	stMu.Lock()
	busy := stBusy
	stMu.Unlock()
	if busy == "install" {
		return []map[string]string{btnStyle("✖ Cancel", "st:insx", "danger")}
	}
	if stFFPath() != "" {
		return nil
	}
	return []map[string]string{btn("⬇ Install ffmpeg", "st:ins")}
}

func (s *stSess) cpu() (float64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pid == 0 {
		return 0, false
	}
	t, ok := stCPUTime(s.pid)
	if !ok {
		return 0, false
	}
	now := time.Now()
	if !s.cpuAt.IsZero() && now.Sub(s.cpuAt) >= 2*time.Second {
		s.cpuPct = float64(t-s.cpuT) / float64(now.Sub(s.cpuAt)) / float64(runtime.NumCPU()) * 100
		s.cpuAt, s.cpuT = now, t
	} else if s.cpuAt.IsZero() {
		s.cpuAt, s.cpuT, s.cpuPct = now, t, -1
	}
	return s.cpuPct, s.cpuPct >= 0
}

func stDur(d time.Duration) string {
	d = d.Round(time.Second)
	return fmt.Sprintf("%02d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}

func stStatusPre(s *stSess) string {
	load := "…"
	if p, ok := s.cpu(); ok {
		load = fmt.Sprintf("%.0f%%", p)
	}
	p := stPresets[s.opt.Preset]
	_, h := stFit(s.mon.W, s.mon.H, p.W, p.H)
	left := "no limit"
	if !s.until.IsZero() {
		left = strconv.Itoa(int(time.Until(s.until).Minutes())+1) + " min"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	enc := s.plan.Enc
	src := "screen"
	switch {
	case s.cam == stMicStill:
		src, h = "microphone", 720
	case s.cam != "":
		src, h = "camera", p.H
	}
	out := fmt.Sprintf("source      %s\nrunning     %s\nencoder     %s\nffmpeg      %s CPU\nquality     %s %dp %d fps\nremaining   %s",
		src, stDur(time.Since(s.started)), enc, load, p.Name, h, p.FPS, left)
	if fr, kb, at := s.ring.counters(); !at.IsZero() {
		out += fmt.Sprintf("\nsent        %d frames", fr)
		if kb != "" && kb != "N/A" {
			out += ", " + kb + " kbit/s"
		}
	} else if time.Since(s.started) > 20*time.Second {
		out += "\nsent        nothing yet"
	}
	if s.loose {
		out += "\n⚠ ffmpeg is not bound to a Windows job: if the bot crashes, the broadcast may continue"
	}
	return out
}

var stFF string

func stFFPath() string {
	stMu.Lock()
	defer stMu.Unlock()
	if stFF != "" && fileExists(stFF) {
		return stFF
	}
	stFF = stFindFFmpeg()
	return stFF
}

func stLink() string {
	var l string
	stateGet("stream.link", &l)
	return l
}

func stScreen() (string, kbRows) { return stScreenFor("") }

const stMicStill = "mic:"

func stScreenFor(src string) (string, kbRows) {
	role := roleOf(authUser)
	ctl := role == roleOwner || role == roleOperator
	head := "📡 <b>Screen stream</b>\n\n"
	me := "st"
	switch src {
	case "cam":
		head, me = "📡 <b>Camera to a channel</b>\n\n", "cam:s"
	case "mic":
		head, me = "📡 <b>Listen live</b>\n\n", "cam:sm"
	}
	rows := kbRows{}
	if l := stLink(); ctl && stValidLink(l) {
		rows = append(rows, []map[string]string{{"text": "📺 Open channel", "url": l}})
	}
	stMu.Lock()
	cur, busy := stCur, stBusy
	stMu.Unlock()
	switch {
	case cur != nil:
		t := head + "🔴 <b>Running</b>\n<pre>" + esc(stStatusPre(cur)) + "</pre>\n" +
			"<b>Next</b>\n" +
			"1. In the channel, the live stream must be started: \"Live Stream\" → \"Start With…\" → \"Start Streaming\".\n" +
			"2. The picture appears in the channel after a short delay.\n" +
			"3. To finish: \"⏹ Stop\" here, then end the live stream in the channel.\n\n" +
			"<i>This screen updates by itself while it is open.</i>"
		if _, _, at := cur.ring.counters(); at.IsZero() && time.Since(cur.started) > 20*time.Second {
			t += "\n\n⚠️ ffmpeg has sent nothing yet: it cannot reach Telegram or cannot capture the screen. Check the server URL and the key."
		}
		if ctl {
			rows = append(rows, []map[string]string{btnStyle("⏹ Stop", "st:x", "danger"), btn("📸 Screenshot", "a:screen")},
				[]map[string]string{btn("⌨️ Input", "p:in"), btn("🪟 Windows", "p:win"), btn("🖱 Mouse", "p:in:m")})
			rows = append(rows, waGainRows(true, src == "")...)
			if src == "" {
				t += "\n\n<i>🎙 and 🔊 − / +: the microphone and PC sound levels, heard in the channel at once.</i>"
			} else {
				t += "\n\n<i>🎙 − / +: the microphone level, heard in the channel at once.</i>"
			}
		}
		return t, append(rows, nav(me))
	case busy == "install":
		if !ctl {
			return head + ffInstallText(), kbRows{nav(me)}
		}
		return head + ffInstallText(), kbRows{ffInstallRow(), nav(me)}
	case busy == "test":
		return head + "🧪 Testing… the results arrive in the chat as a new message.", kbRows{nav(me)}
	case busy != "":
		return head + "⏳ Preparing the encoder (checking the video card)…", kbRows{nav(me)}
	case streamURL == "" || streamKey == "":
		t := head + "Watch the PC screen with its sound from anywhere: the bot sends it as a live stream to your private Telegram channel.\n\n" +
			"<b>Set up once</b>\n" +
			"1. Create a private channel in Telegram.\n" +
			"2. Open the channel's profile → \"Live Stream\" → \"Start With…\", then \"Start Streaming\".\n" +
			"3. In the running stream, open its settings (⚙) and copy the \"Server URL\" and the \"Stream Key\" from there. Telegram may replace the key shown in \"Start With…\" once the stream starts.\n" +
			"4. Tap \"🔑 Enter URL and key\" here and send them one at a time.\n\n" +
			"<i>The key stays the same for later streams until you revoke it in the stream settings. The keys work on all your PCs: Settings → 📡 Stream keys.</i>"
		if role == roleOwner {
			rows = append(rows, []map[string]string{btn("🔑 Enter URL and key", "st:key")})
		} else {
			t += "\n\n<i>Only the owner enters the key.</i>"
		}
		return t, append(rows, nav(me))
	case stFFPath() == "":
		t := head + ffInstallText()
		if ctl {
			rows = append(rows, ffInstallRow())
		}
		return t, append(rows, nav(me))
	}
	if !ctl {
		return head + "Ready ✅\n\nNo stream is running now.", kbRows{nav(me)}
	}
	if src == "mic" {
		t := head + "Ready ✅\n<pre>" + esc(fmt.Sprintf("server  %s\nkey     %s\nmic     %s", trunc(stHost(streamURL), 24), stMask(streamKey), trunc(waMicName(), 22))) + "</pre>\n" +
			"<b>How to start</b>\n1. Tap \"▶ Start\": what the microphone hears goes to the channel right away, with a dark picture.\n2. In the channel: \"Live Stream\" → \"Start With…\" → \"Start Streaming\".\n3. The sound comes after a short delay.\n\n" +
			"<i>The server and the key are the same as in Screen stream. The microphone is chosen in 🎙 Microphone → ⚙️ Settings.</i>"
		if ctl {
			rows = append(rows, []map[string]string{btnStyle("▶ Start", "st:gomic", "success")})
			rows = append(rows, waGainRows(true, false)...)
		}
		return t, append(rows, nav(me))
	}
	if src == "cam" {
		video, _, known := camDevices(stFFPath())
		co := camLoadOpts()
		c := camPick(video, co.Cam)
		p := stPresets[stLoadOpts().Preset]
		snd := "microphone (" + trunc(waMicName(), 14) + ")"
		if co.ChSilent {
			snd = "off"
		}
		t := head + "Ready ✅\n<pre>" + esc(fmt.Sprintf("server  %s\nkey     %s\ncamera  %s\nquality %s %dp %d fps\nsound   %s", trunc(stHost(streamURL), 24), stMask(streamKey), trunc(c, 22), p.Name, p.H, p.FPS, snd)) + "</pre>\n" +
			"<b>How to start</b>\n1. Tap \"▶ Start\": the camera goes to the channel right away.\n2. In the channel: \"Live Stream\" → \"Start With…\" → \"Start Streaming\".\n3. The picture appears after a short delay.\n\n" +
			"<b>Buttons</b>\n• 🎙 Mic: with or without the microphone.\n• 🎞 quality.\n\n" +
			"<i>The server and the key are the same as in Screen stream. The camera and the microphone are chosen in 📷 Camera → ⚙️ Settings.</i>"
		switch {
		case !known:
			t = head + "⏳ Looking for the camera… this screen updates by itself."
		case c == "":
			t = head + "⚠️ No camera was found. Plug one in and tap 🔄."
		case ctl:
			rows = append(rows, []map[string]string{btnStyle("▶ Start", "st:gocam", "success")}, []map[string]string{micBtn(!co.ChSilent, "cm:chsnd"), btn("🎞 "+p.Name, "st:q")})
			rows = append(rows, waGainRows(true, false)...)
		}
		return t, append(rows, nav(me))
	}
	o := stLoadOpts()
	n := len(scrMonitors())
	o.Mon = min(o.Mon, max(n, 1))
	p := stPresets[o.Preset]
	onoff := map[bool]string{true: "on", false: "off"}
	t := head + "Ready to start ✅\n<pre>" + esc(fmt.Sprintf("server  %s\nkey     %s\nquality %s %dp %d fps\nPC sound %s\nmic     %s\nlimit   %s",
		trunc(stHost(streamURL), 24), stMask(streamKey), p.Name, p.H, p.FPS, onoff[!o.Mute], onoff[o.Mic], stTimerLabel(o.Timer))) + "</pre>\n" +
		"<b>How to start</b>\n" +
		"1. Tap \"▶ Start\": the bot starts sending the screen right away, with the server and key above.\n" +
		"2. In the channel: \"Live Stream\" → \"Start With…\" → \"Start Streaming\".\n" +
		"3. The picture appears after a short delay.\n\n" +
		"<b>Buttons</b>\n• 🧪 Test: 8 seconds of the stream as a video here, with the same sound settings, and a check of the server.\n• 🔊 Sound: what the PC plays. 🎙 Mic: the microphone. Each says whether it is on.\n• 🎙 and 🔊 − / +: how loud each is (also while the stream runs).\n• 🎞 quality, 🖥 screen, ⏱ time limit.\n• 🔑 Change, 🗑 Revoke: the keys.\n\n" +
		"<i>The stream runs in the background at low priority.</i>"
	if ctl {
		rows = append(rows, []map[string]string{btnStyle("▶ Start", "st:go", "success"), btn("🧪 Test", "st:test")},
			[]map[string]string{sndBtn(o.Mute, "st:snd"), micBtn(o.Mic, "st:mic")},
			[]map[string]string{btn("🎞 "+p.Name, "st:q"), btn(fmt.Sprintf("🖥 Screen %d", o.Mon), "st:m"), btn("⏱ "+stTimerLabel(o.Timer), "st:t")})
		rows = append(rows, waGainRows(true, true)...)
	}
	if role == roleOwner {
		rows = append(rows, []map[string]string{btn("🔑 Change", "st:key"), btn("🔗 Channel", "st:link"), btnStyle("🗑 Revoke", "st:del", "danger")})
	}
	return t, append(rows, nav(me))
}

func stButton(chatID int64, rest string) string {
	role := roleOf(authUser)
	owner := role == roleOwner
	if !owner && role != roleOperator {
		return "no access"
	}
	switch rest {
	case "x":
		stStopAll("stopped by button")
		return "stopping"
	case "use", "usecam", "usemic", "usetest":
		statePut("stream.ok", true)
		panelNav(chatID, "back")
		if rest == "usetest" {
			return stButton(chatID, "test")
		}
		return stButton(chatID, "go"+strings.TrimPrefix(rest, "use"))
	case "insx":
		stMu.Lock()
		c := stDlStop
		stMu.Unlock()
		if c == nil {
			showPanel(chatID, panelScreen)
			return "Nothing is being installed"
		}
		c()
		stDlSet("Cancelling…", "")
		showPanel(chatID, panelScreen)
		return "Cancelling"
	case "go", "gocam", "gomic", "ins":
		if rest == "ins" {
			if stFFPath() != "" {
				showPanel(chatID, panelScreen)
				return "ffmpeg is already installed"
			}
			if !stBegin("install") {
				showPanel(chatID, panelScreen)
				stMu.Lock()
				b := stBusy
				stMu.Unlock()
				if b == "install" {
					return "Already installing: the progress is on the screen"
				}
				return "Wait until the stream or test ends"
			}
			ictx, icancel := context.WithCancel(context.Background())
			stMu.Lock()
			stDlStop = icancel
			stMu.Unlock()
			safeGo(func() { stInstall(chatID, ictx, icancel) })
			showPanel(chatID, panelScreen)
			return "Installing ffmpeg"
		}
		ff := stFFPath()
		switch {
		case streamURL == "" || streamKey == "":
			if owner {
				return stButton(chatID, "key")
			}
			return "The owner must enter the stream keys first"
		case ff == "":
			return "ffmpeg is required"
		case !stKeysOK():
			panelGo(chatID, "st:ok"+strings.TrimPrefix(rest, "go"))
			return "Check the keys first"
		case !stBegin("probe"):
			return "already running"
		}
		u, k, o := streamURL, streamKey, stLoadOpts()
		cam := ""
		switch rest {
		case "gocam":
			if what, _, _ := camBusy(); what == "clip" {
				stEnd()
				return "The camera is busy: try again when it is done"
			}
			video, _, _ := camDevices(ff)
			if cam = camPick(video, camLoadOpts().Cam); cam == "" {
				stEnd()
				return "No camera found"
			}
			o.Mute, o.Mic = true, !camLoadOpts().ChSilent
		case "gomic":
			cam, o.Mute, o.Mic = stMicStill, true, true
		}
		safeGo(func() { stStart(chatID, ff, u, k, o, cam) })
		showPanel(chatID, panelScreen)
		return "starting"
	case "test":
		ff := stFFPath()
		switch {
		case streamURL == "" || streamKey == "":
			return "enter the key first"
		case ff == "":
			return "ffmpeg is required"
		case !stKeysOK():
			panelGo(chatID, "st:oktest")
			return "Check the keys first"
		case !stBegin("test"):
			return "busy: stop the stream first"
		}
		u, k, o := streamURL, streamKey, stLoadOpts()
		safeGo(func() { stTest(chatID, ff, u, k, o) })
		showPanel(chatID, "st")
		return "testing"
	case "q", "m", "t", "snd", "mic":
		o := stLoadOpts()
		switch rest {
		case "snd":
			o.Mute = !o.Mute
		case "mic":
			o.Mic = !o.Mic
		case "q":
			o.Preset = (o.Preset + 1) % len(stPresets)
		case "m":
			if len(scrMonitors()) < 2 {
				return "Only one screen is connected to this PC"
			}
			o.Mon = o.Mon%max(len(scrMonitors()), 1) + 1
		default:
			for i, m := range stTimers {
				if m == o.Timer {
					o.Timer = stTimers[(i+1)%len(stTimers)]
					break
				}
			}
		}
		statePut("stream.opts", o)
		showPanel(chatID, panelScreen)
		return ""
	}
	if !owner {
		return "owner only"
	}
	switch rest {
	case "key":
		askText(chatID, "Step 1 of 2. Send the <b>Server URL</b> from Telegram (channel → Live stream → Stream with…). It starts with <b>rtmps://</b>.", "rtmps://…", func(c int64, u string) {
			u = strings.Join(strings.Fields(u), "")
			if !stValidURL(u) {
				askRetry(c, "❌ That is not a server URL: it must start with rtmps:// or rtmp://.")
				return
			}
			askText(c, "Step 2 of 2. Send the <b>Stream key</b> from the same Telegram screen. Your message is deleted right after it is saved.", "", func(c int64, k string) {
				k = strings.Join(strings.Fields(k), "")
				if !stValidKey(k) {
					askRetry(c, "❌ That does not look like a stream key. Copy it again from Telegram (Live stream → Stream with…).")
					return
				}
				stStopAll("key changed")
				back := panelScreen
				if back == "" || strings.HasPrefix(back, "st:ok") {
					back = "st"
				}
				stSave(c, u, k)
				resetPanel(c)
				showPanel(c, back)
			})
		})
	case "del":
		back := panelScreen
		askConfirm(chatID, "revoke the stream keys on all your PCs? The stream stops. To make the old key useless, also revoke it in the stream settings in Telegram.", func() {
			stStopAll("keys revoked")
			stSave(chatID, "", "")
			if strings.HasPrefix(back, "st:ok") {
				back = "st"
			}
			showPanel(chatID, back)
		})
	case "link":
		askText(chatID, "Channel invite link (https://t.me/…) — for the \"Open channel\" button. Send \"-\" to remove:", "https://t.me/+…", func(c int64, l string) {
			switch {
			case l == "-":
				statePut("stream.link", "")
			case stValidLink(l):
				statePut("stream.link", l)
			default:
				askRetry(c, "❌ Send a link like https://t.me/…, or - to remove it.")
				return
			}
			showPanel(c, "sk")
		})
	}
	return ""
}

func stStart(chatID int64, ff, u, k string, o stOpts, cam string) {
	caps := stCapsCached(ff)
	if caps.Enc == "" {
		stEnd()
		post(chatID, "❌ This ffmpeg cannot encode H.264. Install another one: delete ffmpeg.exe and press \"Install\".", "")
		stRefresh(chatID)
		return
	}
	mons := scrMonitors()
	idx := min(o.Mon, max(len(mons), 1)) - 1
	var mon scrMon
	if idx < len(mons) {
		mon = mons[idx]
	}
	s := &stSess{chat: chatID, ff: ff, url: u, key: k, opt: o, mon: mon, monIdx: idx, plan: stNewPlan(caps),
		started: time.Now(), stopCh: make(chan struct{}), ring: &stRing{}, cam: cam}
	if o.Timer > 0 {
		s.until = s.started.Add(time.Duration(o.Timer) * time.Minute)
	}
	stMu.Lock()
	if stCancel {
		stBusy, stCancel = "", false
		stMu.Unlock()
		post(chatID, "⏹ Stream cancelled.", "")
		stRefresh(chatID)
		return
	}
	stCur, stBusy = s, ""
	stMu.Unlock()
	what := map[bool]string{true: "the camera", false: "the screen"}[cam != ""]
	if cam == stMicStill {
		what = "the microphone"
	}
	post(chatID, "📡 Sending "+what+" to the channel ("+esc(caps.Enc)+"). In the channel: \"Live Stream\" → \"Start With…\" → \"Start Streaming\".", "")
	stRefresh(chatID)
	s.run()
}

func stTest(chatID int64, ff, u, k string, o stOpts) {
	defer func() { stEnd(); stRefresh(chatID) }()
	caps := stCapsCached(ff)
	if caps.Enc == "" {
		post(chatID, "❌ This ffmpeg cannot encode H.264. Delete ffmpeg.exe and press \"Install\".", "")
		return
	}
	mons := scrMonitors()
	idx := min(o.Mon, max(len(mons), 1)) - 1
	var mon scrMon
	if idx < len(mons) {
		mon = mons[idx]
	}
	in := stArgsIn{Enc: caps.Enc, Cap: caps.Cap, NoBlt: caps.NoBlt, Preset: stPresets[o.Preset], Mon: mon, MonIdx: idx, URL: u, Key: k, Sound: o.sound()}
	full := stArgs(in)
	rec := append([]string(nil), full[:len(full)-5]...)
	out := filepath.Join(filesDir, "stream-test.mp4")
	os.MkdirAll(filesDir, 0o700)
	rec = append(rec, "-t", "8", "-movflags", "+faststart", "-y", out)
	post(chatID, "🧪 Step 1 of 2: recording 8 seconds with the stream settings…", "")
	if msg, err := stRecord(ff, rec, 60*time.Second, o); err != nil {
		post(chatID, "❌ <b>Capture or encoding fails</b>, so the stream has nothing to send.\n"+ffFail(ff, strings.ReplaceAll(msg, k, "•••")), "")
		os.Remove(out)
		return
	}
	sendFile("sendVideo", "video", chatID, out, "🧪 This is what the stream sends. If you see your screen here, capturing works.")
	os.Remove(out)
	post(chatID, "🧪 Step 2 of 2: sending a test picture to the channel for 12 seconds…", "")
	net := []string{"-hide_banner", "-nostdin", "-loglevel", "warning", "-re", "-f", "lavfi", "-i", "testsrc=size=1280x720:rate=30",
		"-f", "lavfi", "-i", stAudioSrc, "-map", "0:v", "-map", "1:a", "-t", "12",
		"-c:v", "libx264", "-preset", "veryfast", "-tune", "zerolatency", "-profile:v", "main", "-pix_fmt", "yuv420p", "-bf", "0", "-g", "60",
		"-b:v", "1500k", "-c:a", "aac", "-b:a", "128k", "-ar", "44100", "-f", "flv", stJoinURL(u, k)}
	msg, err := stExec(ff, net, 60*time.Second)
	if err != nil {
		post(chatID, "❌ <b>Telegram did not take the stream.</b> ffmpeg said:\n<pre>"+esc(stErrTail(msg, k))+"</pre>\n"+
			"Check the server URL and the key: open the channel → \"Live stream\" → \"Start with…\", copy both again and enter them with \"🔑 Change\".", "")
		return
	}
	post(chatID, "✅ <b>Telegram accepted the test stream</b> for 12 seconds.\n\n"+
		"If the channel still shows nothing during a real stream:\n"+
		"1. Tap \"▶ Start\" here first.\n"+
		"2. Then, in the channel's \"Start with…\" window, tap \"Start live stream\".\n"+
		"3. Wait a little: the picture appears with a short delay.", "")
}

func stInstall(chatID int64, ictx context.Context, icancel context.CancelFunc) {
	defer func() {
		stEnd()
		stRefresh(chatID)
	}()
	ready := "✅ <b>ffmpeg is installed on " + esc(pcSelfName()) + "</b>.\nScreen stream, Cam & mic and recordings work there now."
	found := func() bool {
		stMu.Lock()
		stFF = ""
		stMu.Unlock()
		return stFFPath() != ""
	}
	defer func() {
		icancel()
		stMu.Lock()
		stDlStop = nil
		stMu.Unlock()
	}()
	cancelled := func() bool {
		if ictx.Err() == nil {
			return false
		}
		post(chatID, "⏹ The ffmpeg installation on "+esc(pcSelfName())+" was cancelled.", "")
		return true
	}
	stop := make(chan struct{})
	safeGo(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(3 * time.Second):
				stRefresh(chatID)
			}
		}
	})
	err := stDownloadFF(ictx)
	close(stop)
	if err == nil {
		handMu.Lock()
		statePut("ffmpeg.ours", true)
		handMu.Unlock()
	}
	if err == nil && found() {
		post(chatID, ready, "")
		return
	}
	if cancelled() {
		return
	}
	last := "direct download: " + errText(err)
	stDlSet("Direct download failed ("+trunc(errText(err), 80)+"). Trying winget, the Windows package manager.", "Installing with winget (it shows no progress)")
	stRefresh(chatID)
	out, werr := apRunWingetCtx(ictx, 5*time.Minute, "install", "-e", "--id", "Gyan.FFmpeg.Essentials", "--silent", "--accept-package-agreements", "--accept-source-agreements", "--disable-interactivity")
	if werr == nil {
		handMu.Lock()
		statePut("ffmpeg.winget", true)
		handMu.Unlock()
	}
	if found() {
		post(chatID, ready, "")
		return
	}
	if cancelled() {
		return
	}
	last += "; winget: " + apWgFailText(werr, out)
	post(chatID, "❌ ffmpeg could not be installed on "+esc(pcSelfName())+": "+esc(trunc(last, 300))+"\nYou can put ffmpeg.exe next to RemoTool.exe by hand.", "")
}

func errText(err error) string {
	if err == nil {
		return "ffmpeg.exe was not found in the archive"
	}
	return err.Error()
}

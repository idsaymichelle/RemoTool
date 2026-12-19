package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

func parseDelay(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty delay")
	}
	mult := map[byte]int{'s': 1, 'm': 60, 'h': 3600, 'd': 86400}
	m, ok := mult[s[len(s)-1]]
	if ok {
		s = s[:len(s)-1]
	} else {
		m = 60
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || n > 366*86400/m {
		return 0, fmt.Errorf("invalid delay: e.g. 30s, 5m, 2h, 1d")
	}
	return n * m, nil
}

const schedEveryMax = 50

func addSched(args string, repeat bool) string {
	delay, cmd, _ := strings.Cut(strings.TrimSpace(args), " ")
	sec, err := parseDelay(delay)
	if err != nil || strings.TrimSpace(cmd) == "" {
		if repeat {
			return "format: /every 1h command (e.g. /every 1d /report)"
		}
		return "format: /at 5m command"
	}
	if repeat && sec < 60 {
		return "minimum repeat interval is 1m"
	}
	cmd = strings.TrimSpace(cmd)
	inner, innerArg, _ := strings.Cut(cmd, " ")
	if !strings.HasPrefix(inner, "/") {
		inner = "/cmd"
	}
	if !allowedArg(actor, inner, innerArg) {
		return roleDeniedText
	}
	if repeat {
		n := 0
		for _, o := range st.Sched {
			if o.Every > 0 && o.By == actor {
				n++
			}
		}
		if n >= schedEveryMax {
			return fmt.Sprintf("too many repeating jobs (maximum %d) — delete extras: /jobs, /unjob", schedEveryMax)
		}
	}
	var j schedJob
	stMut(func() {
		st.SchedSeq++
		j = schedJob{ID: st.SchedSeq, Next: time.Now().Unix() + int64(sec), Cmd: cmd, By: actor}
		if repeat {
			j.Every = int64(sec)
		}
		st.Sched = append(st.Sched, j)
	})
	saveState()
	schedKick()
	if repeat {
		return fmt.Sprintf("⏱ #%d every %s: %s (cancel with /unjob %d)", j.ID, delay, j.Cmd, j.ID)
	}
	return fmt.Sprintf("⏱ #%d in %s: %s (cancel with /unjob %d)", j.ID, delay, j.Cmd, j.ID)
}

func delSched(arg string) string {
	id, _ := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(arg), "#"))
	for i, j := range st.Sched {
		if j.ID == id {
			if actor != 0 && j.By != 0 && j.By != actor && roleOf(actor) != roleOwner {
				return "this job was created by another user — only that user or the owner can cancel it"
			}
			stMut(func() { st.Sched = append(st.Sched[:i], st.Sched[i+1:]...) })
			saveState()
			return fmt.Sprintf("job #%d cancelled", id)
		}
	}
	return "no such job — list: /jobs"
}

var schedWake = make(chan struct{}, 1)

func schedKick() {
	select {
	case schedWake <- struct{}{}:
	default:
	}
}

func schedLoop() {
	t := time.NewTimer(time.Hour)
	t.Stop()
	for {
		due, wait := schedCollect(time.Now().Unix())
		for _, j := range due {
			schedRun(j)
		}
		if len(due) > 0 {
			continue
		}
		t.Reset(wait)
		select {
		case <-t.C:
		case <-schedWake:
			t.Stop()
		}
	}
}

func schedRun(j schedJob) {
	defer func() {
		if r := recover(); r != nil {
			logf("scheduled \"%s\": panic %v", j.Cmd, r)
		}
	}()
	logf("scheduled: %s", j.Cmd)
	handMu.Lock()
	defer handMu.Unlock()
	who := j.By
	if who == 0 {
		who = owner
	}
	actor, authUser = who, who
	defer func() { actor, authUser = 0, 0 }()
	if j.By != 0 && roleOf(j.By) == "" {
		logf("scheduled \"%s\": the creator is no longer a user — skipping", j.Cmd)
		return
	}
	if schedStale(j, time.Now().Unix()) {
		logf("scheduled \"%s\": the PC was asleep — skipping", j.Cmd)
		notify("⏱ #" + strconv.Itoa(j.ID) + " " + esc(j.Cmd) + " — skipped: the PC was asleep")
		return
	}
	chat := owner
	if j.By != 0 {
		chat = j.By
	}
	handle(chat, 0, j.Cmd, nil)
}

func schedStale(j schedJob, now int64) bool {
	if now-j.Next <= 15*60 {
		return false
	}
	c, _, _ := strings.Cut(strings.TrimSpace(j.Cmd), " ")
	switch strings.ToLower(c) {
	case "/shutdown", "/reboot", "/sleep", "/hibernate", "/off", "/lock", "/logoff":
		return true
	}
	return false
}

func schedCollect(now int64) ([]schedJob, time.Duration) {
	handMu.Lock()
	defer handMu.Unlock()
	due, next := schedDue(now)
	return due, next
}

func schedDue(now int64) ([]schedJob, time.Duration) {
	var due []schedJob
	changed := false
	wait := 5 * 60 * int64(1)
	settingsMu.Lock()
	keep := st.Sched[:0]
	for _, j := range st.Sched {
		if j.Next > now {
			keep = append(keep, j)
			wait = min(wait, j.Next-now)
			continue
		}
		due, changed = append(due, j), true
		if j.Every > 0 {
			for j.Next <= now {
				j.Next += j.Every
			}
			keep = append(keep, j)
			wait = min(wait, j.Next-now)
		}
	}
	st.Sched = keep
	settingsMu.Unlock()
	if changed {
		saveState()
	}
	return due, time.Duration(max(wait, 1)) * time.Second
}

func evNotifyKey(ev string) string {
	group, _, _ := strings.Cut(ev, ".")
	switch group {
	case "session":
		return "notify.lock"
	case "usb":
		return "notify.usb"
	case "battery":
		return "notify.power"
	case "net", "wifi":
		return "notify.net"
	case "app", "update":
		return "notify.apps"
	case "power":
		if ev == "power.resume" {
			return "notify.lock"
		}
		return "notify.power"
	}
	return ""
}

func notify(text string) {
	enqueue(&outQ, "sendMessage", map[string]string{"chat_id": i64(owner), "text": text}, false)
}

type incoming struct {
	fileID, name string
	size         int64
}

func incomingFile(m *Message) *incoming {
	pick := func(f *FileObj, def string) *incoming {
		if f == nil || f.FileID == "" {
			return nil
		}
		n := f.FileName
		if n == "" {
			n = def
		}
		return &incoming{f.FileID, n, f.FileSize}
	}
	for _, c := range []struct {
		f   *FileObj
		def string
	}{{m.Document, "file"}, {m.Video, "video.mp4"}, {m.Animation, "animation.mp4"}, {m.Audio, "audio.mp3"},
		{m.Voice, "voice.ogg"}, {m.VideoNote, "video_note.mp4"}, {m.Sticker, "sticker.webp"}} {
		if in := pick(c.f, c.def); in != nil {
			return in
		}
	}
	if len(m.Photo) > 0 {
		return pick(&m.Photo[len(m.Photo)-1], "photo_"+time.Now().Format("150405")+".jpg")
	}
	return nil
}

var (
	runFiles = map[string]string{}
	runSeq   int
)

const runFilesMax = 200

func runFileAdd(path string) string {
	if len(runFiles) >= runFilesMax {
		for len(runFiles) >= runFilesMax {
			oldest, n := "", 1<<62
			for k := range runFiles {
				if v, _ := strconv.Atoi(k); v < n {
					oldest, n = k, v
				}
			}
			delete(runFiles, oldest)
		}
	}
	runSeq++
	id := strconv.Itoa(runSeq)
	runFiles[id] = path
	return id
}

func mtDownloadUI(chatID int64, f incoming, dst string) (int64, error) {
	msg := send(chatID, "⬇️ <code>"+esc(f.name)+"</code>\n0%", "")
	start, last := time.Now(), time.Time{}
	err := mtDownload(context.Background(), f.fileID, f.size, dst, func(done, total int64) {
		if done < total && time.Since(last) < 3*time.Second {
			return
		}
		last = time.Now()
		sp := float64(done) / max(time.Since(start).Seconds(), 0.001)
		editLater(chatID, msg, fmt.Sprintf("⬇️ <code>%s</code>\n%d%%: %d of %d MB, %s/s", esc(f.name), done*100/max(total, 1), done>>20, total>>20, human(sp)), "")
	})
	if err != nil {
		return 0, err
	}
	fi, e := os.Stat(dst)
	if e != nil {
		return 0, e
	}
	return fi.Size(), nil
}

func saveIncoming(chatID int64, f incoming, dir string) {
	if incomingPart(chatID, f.name, f.fileID, f.size, dir) {
		return
	}
	big := f.size > 20<<20
	if big && !mtReady() {
		post(chatID, fmt.Sprintf("\"%s\" — %s\n\nThe file is larger than 20 MB — Telegram does not let bots download such files. "+
			"Turn on big files: Settings → \"📦 Big files\" "+
			"(free, keys from my.telegram.org). Or send the file in parts of up to 20 MB (7-Zip → \"Split to volumes\") — the bot joins them itself.", esc(f.name), human(float64(f.size))), "")
		return
	}
	target, size, ok := fetchIncoming(chatID, f, dir)
	if !ok {
		return
	}
	text := fmt.Sprintf("✅ Saved: <code>%s</code> (%s)", esc(target), human(float64(size)))
	kb := ""
	if _, ok := langExt[strings.ToLower(filepath.Ext(target))]; ok {
		handMu.Lock()
		id := runFileAdd(target)
		handMu.Unlock()
		kb = kbJSON([][]map[string]string{{btn("▶ Run", "rf:"+id)}})
	}
	post(chatID, text, kb)
}

func fetchIncoming(chatID int64, f incoming, dir string) (target string, size int64, ok bool) {
	big := f.size > 20<<20
	name := safeFileName(f.name)
	for i := 0; ; i++ {
		target = filepath.Join(dir, name)
		if i > 0 {
			ext := filepath.Ext(name)
			target = filepath.Join(dir, strings.TrimSuffix(name, ext)+" ("+strconv.Itoa(i)+")"+ext)
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			f.Close()
			break
		}
		if !os.IsExist(err) || i > 999 {
			post(chatID, "error: "+esc(err.Error()), "")
			return "", 0, false
		}
	}
	var err error
	if big {
		size, err = mtDownloadUI(chatID, f, target)
	} else {
		size, err = downloadToFile(context.Background(), f.fileID, target, nil)
	}
	if err != nil {
		hint := ""
		if big {
			hint = "\nSend the file again — the download will resume."
		}
		os.Remove(target)
		post(chatID, "download failed: "+esc(err.Error())+hint, "")
		return "", 0, false
	}
	return target, size, true
}

func sha256File(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func inDir(p, dir string) bool {
	p, dir = strings.ToLower(filepath.Clean(p)), strings.ToLower(filepath.Clean(dir))
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

func featZip(src string) (string, error) {
	out, _, err := featZipSkip(context.Background(), src)
	return out, err
}

func featZipSkip(ctx context.Context, src string) (string, []string, error) {
	if _, err := os.Stat(src); err != nil {
		return "", nil, fmt.Errorf("not found: %s", src)
	}
	if real, err := filepath.EvalSymlinks(src); err == nil {
		src = real
	}
	limit := int64(4 << 30)
	if d, ok := fsDriveOf(filesDir); ok && d.Total > 0 {
		if int64(d.Free) <= 1<<30 {
			return "", nil, fmt.Errorf("not enough free disk space to build the archive: %s free, it needs more than 1 GB", human(float64(d.Free)))
		}
		limit = min(limit, int64(d.Free)-1<<30)
	}
	out := filepath.Join(filesDir, filepath.Base(src)+".zip")
	zf, err := os.Create(out)
	if err != nil {
		return "", nil, err
	}
	var skipped []string
	zw := zip.NewWriter(zf)
	base := filepath.Dir(src)
	var total int64
	werr := filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || fi.IsDir() || inDir(p, filesDir) {
			return nil
		}
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return nil
		}
		if total += fi.Size(); total > limit {
			return fmt.Errorf("the folder is too big: more than %s (the limit is 4 GB and the free space on the disk)", human(float64(max(limit, 0))))
		}
		rel, _ := filepath.Rel(base, p)
		f, err := os.Open(p)
		if err == nil {
			_, err = io.Copy(io.Discard, ctxReader{ctx, f})
			if err == nil {
				_, err = f.Seek(0, io.SeekStart)
			}
		}
		if err != nil {
			if f != nil {
				f.Close()
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if zipLocked(zw, rel, p) {
				return nil
			}
			skipped = append(skipped, rel)
			return nil
		}
		defer f.Close()
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		_, err = io.Copy(w, ctxReader{ctx, f})
		return err
	})
	if err := zw.Close(); werr == nil {
		werr = err
	}
	if err := zf.Close(); werr == nil {
		werr = err
	}
	if werr != nil {
		os.Remove(out)
		return "", nil, werr
	}
	return out, skipped, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

var (
	zipMu   sync.Mutex
	zipSeq  int
	zipJobs = map[int]context.CancelFunc{}
	zipBusy = map[string]bool{}
)

func zipCancel(id int) bool {
	zipMu.Lock()
	defer zipMu.Unlock()
	if c := zipJobs[id]; c != nil {
		c()
		return true
	}
	return false
}

func zipAndSend(chatID int64, src string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	key := strings.ToLower(filepath.Base(src))
	zipMu.Lock()
	if zipBusy[key] {
		zipMu.Unlock()
		post(chatID, "⏳ <code>"+esc(src)+"</code> is already being packed: wait for it.", "")
		return
	}
	zipBusy[key] = true
	zipSeq++
	id := zipSeq
	zipJobs[id] = cancel
	zipMu.Unlock()
	defer func() { zipMu.Lock(); delete(zipBusy, key); zipMu.Unlock() }()
	defer func() { zipMu.Lock(); delete(zipJobs, id); zipMu.Unlock() }()
	msg := send(chatID, "📦 Packing <code>"+esc(src)+"</code> into a zip…", kbJSON(kbRows{{btn("✖ Cancel", "fz:x:"+strconv.Itoa(id))}}))
	out, skipped, err := featZipSkip(ctx, src)
	if msg != 0 {
		delMsg(chatID, msg)
	}
	if ctx.Err() != nil {
		if out != "" {
			os.Remove(out)
		}
		post(chatID, "⏹ Packing cancelled: nothing was sent.", "")
		return
	}
	if err != nil {
		post(chatID, "zip: "+esc(err.Error()), "")
		return
	}
	if len(skipped) > 0 {
		list := strings.Join(skipped[:min(len(skipped), 10)], "\n")
		if len(skipped) > 10 {
			list += fmt.Sprintf("\n… and %d more", len(skipped)-10)
		}
		hint := "\n\nClose the program that uses them and download again."
		if !isElevated() {
			hint += " Or turn on Settings → \"🛡 Admin mode\": then RemoTool copies files in use through a shadow copy of the disk."
		}
		post(chatID, fmt.Sprintf("⚠️ %d %s left out: another program keeps them locked.\n<pre>%s</pre>%s",
			len(skipped), map[bool]string{true: "file was", false: "files were"}[len(skipped) == 1], esc(list), hint), "")
	}
	if err := sendFile("sendDocument", "document", chatID, out, ""); err == nil || errors.Is(err, context.Canceled) {
		os.Remove(out)
	}
}

func selfUpdate(chatID int64, f incoming) {
	data, err := downloadTelegramFile(f.fileID)
	if err != nil {
		post(chatID, "download failed: "+esc(err.Error()), "")
		return
	}
	if runtime.GOOS == "windows" && (len(data) < 1<<20 || string(data[:2]) != "MZ") {
		post(chatID, "this is not a Windows exe file — update cancelled", "")
		return
	}
	exe, err := os.Executable()
	if err != nil {
		post(chatID, "error: "+esc(err.Error()), "")
		return
	}
	sum := sha256.Sum256(data)
	if w := updateDowngradeWarning(f.name); w != "" {
		post(chatID, w, "")
	}
	post(chatID, "♻️ Updating and restarting…\nsha256: <code>"+hex.EncodeToString(sum[:8])+"…</code>", "")
	logf("self-update %s", hex.EncodeToString(sum[:]))
	flushOutbox()
	updatePendingMark(hex.EncodeToString(sum[:4]))
	err = swapExe(exe, data, func(exe string) bool {
		flushData()
		releaseInstance()
		c, err := tsStartDetached(exe, filepath.Dir(exe), os.Args[1:])
		if err != nil {
			logf("the new version did not start: %v", err)
			return false
		}
		exited := make(chan error, 1)
		go func() { exited <- c.Wait() }()
		select {
		case <-time.After(8 * time.Second):
			return true
		case err := <-exited:
			logf("the new version exited: %v", err)
			return false
		}
	})
	if err == nil {
		pcPlannedExit(false)
		stShutdown()
		os.Exit(0)
	}
	updateAbort()
	singleInstance()
	post(chatID, "⚠️ "+esc(err.Error()), "")
}

func swapExe(exe string, data []byte, start func(exe string) bool) error {
	cfgWriteMu.Lock()
	defer cfgWriteMu.Unlock()
	old := exe + ".old"
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("cannot replace the exe: %v", err)
	}
	if err := cfgWriteSynced(exe, cfgCarry(data)); err != nil {
		os.Remove(exe)
		os.Rename(old, exe)
		return fmt.Errorf("write error, rolled back: %v", err)
	}
	if start(exe) {
		return nil
	}
	os.Remove(exe)
	if err := os.Rename(old, exe); err != nil {
		return fmt.Errorf("the new version did not start and the rollback failed: %v — old file: %s", err, old)
	}
	return fmt.Errorf("the new version did not start — running the old one")
}

func setCommands() {
	handMu.Lock()
	type up struct {
		id  int64
		cmd string
	}
	var ups []up
	for _, u := range append(append([]int64(nil), users...), extraUsers...) {
		var cmds []map[string]string
		for _, c := range cmdMenuSorted() {
			if allowed(u, "/"+c.Name) {
				cmds = append(cmds, map[string]string{"command": c.Name, "description": c.Desc})
			}
		}
		b, _ := json.Marshal(cmds)
		ups = append(ups, up{u, string(b)})
	}
	handMu.Unlock()
	for _, u := range ups {
		scope, _ := json.Marshal(map[string]any{"type": "chat", "chat_id": u.id})
		apiCall("setMyCommands", map[string]string{"commands": u.cmd, "scope": string(scope)})
	}
	apiCall("setMyShortDescription", map[string]string{"short_description": "Personal remote control for this PC"})
}

const allowedUpdates = `["message","edited_message","callback_query"]`

var hbOnce sync.Once

func badToken() {
	logf("401: the token is invalid or revoked — next attempt in 30 minutes")
	wdHold(35 * time.Minute)
	time.Sleep(30 * time.Minute)
	pollTouch()
}

func loop() {
	r := apiCall("getMe", nil)
	if !r.OK {
		switch r.ErrorCode {
		case 401:
			badToken()
		case 0:
			logf("getMe: no connection to Telegram (%s) — will retry", r.Description)
		default:
			logf("getMe: %s — check the bot token", r.Description)
		}
		return
	}
	var me struct {
		Username string `json:"username"`
	}
	json.Unmarshal(r.Result, &me)
	botUsername = me.Username
	setCommands()
	pcInit()
	pcStart()
	logf("bot %s started, owner %d", version, owner)
	pcHello()
	if !restartNoteShow() {
		panelAdoptOnStart()
	}
	panelFollowOn.Store(true)
	pcRefreshOnce.Do(func() {
		safeGo(pcListRefresher)
		safeGo(func() {
			for {
				time.Sleep(time.Hour)
				cleanTemp(filesDir, 24*time.Hour)
			}
		})
	})
	startNotice()
	if n := updateTakeNotice(); n != "" {
		post(owner, esc(n), "")
	}
	if stateWarning != "" {
		post(owner, esc(stateWarning), "")
		stateWarning = ""
	}
	safeNotice()
	hbOnce.Do(func() { safeGo(pcHeartbeatLoop) })
	backoff := time.Second
	for first := true; ; first = false {
		pollTouch()
		offset, skip := pcAwaitActive(first)
		pollTouch()
		if skip {
			known := offset
			offset = 0
			for try := 0; ; try++ {
				r := apiCall("getUpdates", map[string]string{"offset": "-1", "timeout": "0", "allowed_updates": allowedUpdates})
				if r.OK {
					var ups []Update
					json.Unmarshal(r.Result, &ups)
					if len(ups) > 0 {
						offset = ups[len(ups)-1].UpdateID + 1
					}
					break
				}
				if r.ErrorCode == 409 {
					offset = max(known, 0)
					break
				}
				if r.ErrorCode == 401 {
					badToken()
				} else {
					time.Sleep(min(time.Second<<min(try, 5), 30*time.Second))
				}
				pollTouch()
			}
		}
		pcOffset.Store(offset)
	poll:
		for pcPolling() {
			pollTouch()
			r := apiCall("getUpdates", map[string]string{"offset": i64(offset), "timeout": "50", "allowed_updates": allowedUpdates})
			if !r.OK {
				switch r.ErrorCode {
				case -1:
					continue
				case 429:
					time.Sleep(time.Duration(max(r.Parameters.RetryAfter, 1)) * time.Second)
				case 401:
					badToken()
				default:
					if r.ErrorCode == 409 {
						logf("409: another copy of the bot is polling with this token")
						if !pcSolo.Load() {
							if pcOn409() {
								break poll
							}
							continue
						}
					}
					time.Sleep(backoff)
					backoff = min(backoff*2, time.Minute)
				}
				continue
			}
			backoff = time.Second
			pollOK()
			updateConfirm()
			var ups []Update
			json.Unmarshal(r.Result, &ups)
			for _, u := range ups {
				offset = u.UpdateID + 1
				pcOffset.Store(offset)
				handleUpdate(u)
			}
			pcOffset.Store(offset)
			if pcFinishSwitch(offset) {
				break poll
			}
		}
	}
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

func main() {
	hardenDLLSearch()
	initDPI()
	setup()
	if startedWith("--selftest") {
		os.Exit(runSelftest())
	}
	if token == "" || len(users) == 0 {
		if startedWith("--task") {
			return
		}
		runSetup()
		return
	}
	if instHandOver() {
		return
	}
	ok := false
	tries := 20
	if startedWith("--elevated") {
		tries = 120
	}
	if startedWith("--task") {
		tries = 1
	}
	for i := 0; i < tries && !ok; i++ {
		if ok = singleInstance(); !ok {
			time.Sleep(500 * time.Millisecond)
		}
	}
	if !ok {
		logf("another copy is already running — exiting")
		return
	}
	startCleanup()
	if updateRecoverOnStart() {
		return
	}
	updateCleanOld()
	instLegacyClean()
	if old, _ := filepath.Glob(filepath.Join(dataDir(), "runonce-*")); len(old) > 0 {
		for _, d := range old {
			os.RemoveAll(d)
		}
	}
	trSweepStages()
	zips, _ := filepath.Glob(filepath.Join(dataDir(), "ffmpeg-*.zip"))
	for _, f := range zips {
		os.Remove(f)
	}
	for _, n := range []string{"remotool.hist", "starts.json", "clipboard.json", "update.state", "mtproto.dat", "netoff.json", "remotool.pre-restore.json"} {
		os.Remove(filepath.Join(dataDir(), n+".bak"))
	}
	setLowPriority()
	migrateAutostart()
	tuneRuntime()
	loadState()
	cfgKeysLoad()
	if src := os.Getenv("REMOTOOL_SRC"); src != "" {
		var prev string
		if !stateGet("install.src", &prev) || !fileExists(prev) {
			statePut("install.src", src)
		}
	}
	usersLoad()
	termSessCleanup()
	firstRunAutostart()
	adminStartup()
	if tsHandOver() {
		return
	}
	noteStart()
	applySettings()
	cfgStarter()
	dvElevated = isElevated
	chDataDir, chIsSecret = dataDir, clipIsSecret
	chEnabled = func() bool { return settingBool("clip.history") }
	chLoad()
	initCommands()
	metricSources = append(metricSources, extMetrics)
	tickHooks = append(tickHooks,
		func(_ []Metric, now time.Time) { usageTick(now) })
	if !safeMode.Load() {
		safeGo(samplerLoop)
		watchdogStart()
		scenariosStart()
	}
	pcEvents := bus.Sub("pc", 64)
	safeGo(func() {
		for e := range pcEvents {
			if e.Data["event"] == "clipboard.change" {
				safeGo(chOnChange)
			}
			if ev, _ := e.Data["event"].(string); e.Text != "" && settingBool(evNotifyKey(ev)) {
				if pcCount() > 1 {
					notify(pcSelfName() + ": " + e.Text)
				} else {
					notify(e.Text)
				}
			}
		}
	})
	if !safeMode.Load() {
		alertsLoad()
	}
	powerTimerInit()
	netOffInit()
	startEvents()
	safeGo(schedLoop)
	coreWatchdogStart()
	for delay := time.Second; ; delay = min(delay*2, time.Minute) {
		func() {
			defer func() {
				if r := recover(); r != nil {
					logf("loop panic: %v", r)
				}
			}()
			loop()
		}()
		logf("the loop stopped, restarting in %v", delay)
		time.Sleep(delay)
	}
}

var startNoticeOnce sync.Once

func startNotice() {
	startNoticeOnce.Do(func() {
		handMu.Lock()
		var last int64
		stateGet("notify.start.at", &last)
		now := time.Now().Unix()
		statePut("notify.start.at", now)
		handMu.Unlock()
		if now-last < 180 && sysSnapshot().UptimeSec > 300 {
			return
		}
		if mem, self, _ := pcView(); len(mem.PCs) > 1 {
			if e := mem.find(self.ID); e != nil && !e.Q && e.Nf != 0 {
				if since, ok := pcSelfBack(); ok {
					pcNoteBelow(owner, send(owner, pcNoteTextAt(pcNoteEv{Name: e.Name, On: true, Since: since}, time.Now()), ""))
				}
				return
			}
		}
		pcNoteBelow(owner, send(owner, "🟢 "+esc(pcSelfName())+" is on and online", ""))
	})
}

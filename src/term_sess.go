package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	tssMaxSess   = 5
	tssMaxPast   = 10
	tssMaxHist   = 50
	tssMaxFrozen = 6
	tssCurMax    = 256 << 10
	tssPastOut   = 16 << 10
	tssMaxText   = 8000
)

var (
	tssGap     = 1500 * time.Millisecond
	tssRate    = 1 << 20
	tssIdleDef = 2 * time.Hour
	tssIdleT   time.Duration
)

const tssPyInit = `import sys, os, base64, traceback
sys.ps1 = sys.ps2 = ''
def __rt_run(b):
    s = base64.b64decode(b).decode('utf-8')
    try:
        try:
            c = compile(s + '\n', '<tg>', 'single')
        except SyntaxError:
            c = compile(s + '\n', '<tg>', 'exec')
        exec(c, globals())
    except SystemExit:
        raise
    except BaseException:
        t, v, tb = sys.exc_info()
        traceback.print_exception(t, v, tb.tb_next if tb else None)
        return 1
    return 0
`

var tssPyEnv = []string{"PYTHONIOENCODING=utf-8", "PYTHONUNBUFFERED=1", "PYTHONUTF8=1"}

var tssKindName = map[string]string{"cmd": "cmd", "ps": "PowerShell", "py": "Python", "sh": "shell"}
var tssShort = map[string]string{"cmd": "cmd", "ps": "PS", "py": "Python", "sh": "sh"}

func tssNormKind(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "cmd":
		k = "cmd"
	case "ps", "powershell", "pwsh":
		k = "ps"
	case "py", "python", "python3":
		k = "py"
	case "sh", "bash", "shell":
		k = "sh"
	default:
		return ""
	}
	for _, x := range tssKindList {
		if x == k {
			return k
		}
	}
	return ""
}

func tssCmdSwallows(l string) bool {
	if l == "rem" || strings.HasPrefix(l, "rem ") || strings.HasPrefix(l, "::") {
		return true
	}
	seg := l
	if i := strings.LastIndexAny(l, "&|"); i >= 0 {
		seg = strings.TrimSpace(l[i+1:])
		if seg == "" {
			return true
		}
	}
	return seg == "rem" || strings.HasPrefix(seg, "rem ") || strings.HasPrefix(seg, "::") || strings.Contains(l, "& rem ") || strings.Contains(l, "&rem ")
}

func tssWrap(kind, nonce, text string) string {
	switch kind {
	case "cmd":
		t := strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", tssNL)
		mk := "call echo __RT_" + nonce + " %^errorlevel% %^cd%"
		last := t[strings.LastIndex(t, tssNL)+1:]
		l := strings.ToLower(strings.TrimSpace(last))
		if tssCmdSwallows(l) || strings.Count(last, `"`)%2 == 1 {
			return t + tssNL + mk + tssNL
		}
		return t + " & " + mk + tssNL
	case "ps":
		b := base64.StdEncoding.EncodeToString([]byte(text))
		return "Invoke-Expression ([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + b + "'))); " +
			`Write-Output ("__RT_` + nonce + ` {0} {1}" -f [int](-not $?), (Get-Location).ProviderPath)` + tssNL
	case "py":
		b := base64.StdEncoding.EncodeToString([]byte(text))
		return `print("__RT_` + nonce + ` %d %s" % (__rt_run("` + b + `"), os.getcwd()))` + tssNL
	}
	return "eval '" + strings.ReplaceAll(text, "'", `'\''`) + "'; printf '__RT_" + nonce + " %s %s\\n' $? \"$PWD\"" + tssNL
}

func tssInitMarker(kind, nonce string) string {
	switch kind {
	case "cmd":
		return "echo __RT_" + nonce + " 0 %cd%" + tssNL
	case "ps":
		return `Write-Output ("__RT_` + nonce + ` 0 " + (Get-Location).ProviderPath)` + tssNL
	case "py":
		return `print("__RT_` + nonce + ` 0 " + os.getcwd())` + tssNL
	}
	return "printf '__RT_" + nonce + " 0 %s\\n' \"$PWD\"" + tssNL
}

type tssProc struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	inq    chan []byte
	quit   chan struct{}
	once   sync.Once
	killMu sync.Mutex
	jobH   uintptr
}

type tssRun struct {
	text      string
	start     time.Time
	dur       time.Duration
	status    string
	done      bool
	cur       []byte
	curOff    int
	winStart  time.Time
	winBytes  int
	throttled bool
	segBase   int
	msgID     int64
	nfrozen   int
	thrShown  bool
}

type termSess struct {
	id        int
	kind      string
	chat      int64
	startedMs int64
	nonce     string

	mu      sync.Mutex
	name    string
	cwd     string
	started time.Time
	last    time.Time
	p       *tssProc
	gen     int
	ready   bool
	closing bool
	run     *tssRun
	fin     []*tssRun
	all     outBuf
	hist    []string
	queue   []string
	idleT   *time.Timer

	wake, urgent chan struct{}
}

type tssPast struct {
	ID   int64    `json:"i"`
	Kind string   `json:"k"`
	Name string   `json:"n"`
	Cwd  string   `json:"c"`
	Cmds []string `json:"-"`
	At   int64    `json:"t"`
	Out  string   `json:"-"`
}

var (
	tssMu       sync.Mutex
	tssOpen     = map[int]*termSess{}
	tssAttached = map[int64]int{}
	tssSeq      int
	tssKindSeq  = map[string]int{}
	tssPasts    []tssPast
	tssLoaded   bool
	tssPending  bool
)

func init() {
	extScreens["ts"] = tssScreen
	extButtons["ts"] = tssButton
}

func tssRand() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func tssIdleDur() time.Duration {
	if tssIdleT > 0 {
		return tssIdleT
	}
	if d := settingDur("term.idle"); d > 0 {
		return d
	}
	return tssIdleDef
}

func (s *termSess) wakeR(urgent bool) {
	if urgent {
		select {
		case s.urgent <- struct{}{}:
		default:
		}
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (p *tssProc) release() {
	p.killMu.Lock()
	h := p.jobH
	p.jobH = 0
	p.killMu.Unlock()
	jobClose(h)
}

func (p *tssProc) kill() {
	p.once.Do(func() { close(p.quit) })
	p.killMu.Lock()
	h := p.jobH
	p.jobH = 0
	p.killMu.Unlock()
	if h != 0 {
		jobKill(h)
		jobClose(h)
	} else if p.cmd.Process != nil {
		killTree(p.cmd.Process.Pid)
	}
	if p.cmd.Process != nil {
		p.cmd.Process.Kill()
	}
	p.in.Close()
}

func (p *tssProc) writer() {
	for {
		select {
		case b := <-p.inq:
			if _, err := p.in.Write(b); err != nil {
				return
			}
		case <-p.quit:
			return
		}
	}
}

func (s *termSess) startProc(dir string) error {
	args, env, init, err := tssSpawn(s.kind)
	if err != nil {
		return err
	}
	if fi, e := os.Stat(dir); e != nil || !fi.IsDir() {
		dir = home()
	}
	c := exec.Command(args[0], args[1:]...)
	hideCmd(c)
	c.Dir = dir
	c.Env = append(childEnv(), env...)
	in, err := c.StdinPipe()
	if err != nil {
		return err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	c.Stdout, c.Stderr = pw, pw
	jh := jobNew()
	if err = c.Start(); err != nil {
		pr.Close()
		pw.Close()
		jobClose(jh)
		return err
	}
	pw.Close()
	p := &tssProc{cmd: c, in: in, inq: make(chan []byte, 64), quit: make(chan struct{})}
	if jh != 0 && jobAdd(jh, c.Process.Pid) {
		p.jobH = jh
	} else {
		jobClose(jh)
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		p.kill()
		pr.Close()
		safeGo(func() { c.Wait() })
		return errors.New("session closed")
	}
	s.gen++
	gen := s.gen
	s.p, s.ready, s.cwd = p, false, dir
	s.mu.Unlock()
	done := make(chan struct{})
	safeGo(func() { s.pump(gen, pr, done) })
	safeGo(p.writer)
	safeGo(func() {
		werr := c.Wait()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		p.release()
		s.procExited(gen, werr)
	})
	p.inq <- []byte(init + tssInitMarker(s.kind, s.nonce))
	return nil
}

func (s *termSess) pump(gen int, pr *os.File, done chan struct{}) {
	defer close(done)
	defer pr.Close()
	var buf []byte
	chunk := make([]byte, 16<<10)
	for {
		n, err := pr.Read(chunk)
		if n > 0 {
			var ok bool
			if buf, ok = s.feed(gen, append(buf, chunk[:n]...)); !ok {
				return
			}
		}
		if err != nil {
			s.mu.Lock()
			if s.gen == gen {
				s.emit(buf)
			}
			s.mu.Unlock()
			return
		}
	}
}

func holdLen(b, mk []byte) int {
	for k := min(len(mk)-1, len(b)); k > 0; k-- {
		if bytes.Equal(b[len(b)-k:], mk[:k]) {
			return k
		}
	}
	return 0
}

func (s *termSess) feed(gen int, buf []byte) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != gen {
		return nil, false
	}
	mk := []byte("__RT_" + s.nonce + " ")
	for {
		i := bytes.Index(buf, mk)
		if i < 0 {
			k := holdLen(buf, mk)
			s.emit(buf[:len(buf)-k])
			return append([]byte(nil), buf[len(buf)-k:]...), true
		}
		nl := bytes.IndexByte(buf[i:], '\n')
		if nl < 0 {
			s.emit(buf[:i])
			return append([]byte(nil), buf[i:]...), true
		}
		s.emit(buf[:i])
		s.onMarker(strings.TrimRight(string(buf[i+len(mk):i+nl]), "\r"))
		buf = buf[i+nl+1:]
	}
}

func (s *termSess) emit(b []byte) {
	if len(b) == 0 || !s.ready {
		return
	}
	s.all.write(b)
	r := s.run
	if r == nil {
		return
	}
	now := time.Now()
	if now.Sub(r.winStart) > time.Minute {
		r.winStart, r.winBytes = now, 0
	}
	if r.winBytes += len(b); r.winBytes > tssRate {
		r.throttled = true
	}
	r.cur = append(r.cur, b...)
	if over := len(r.cur) - tssCurMax; over > 0 {
		drop := over + tssCurMax/2
		r.cur, r.curOff = r.cur[drop:], r.curOff+drop
	}
	s.last = now
	s.wakeR(false)
}

func (s *termSess) onMarker(line string) {
	codeS, cwd, _ := strings.Cut(line, " ")
	code, err := strconv.Atoi(codeS)
	if err != nil {
		return
	}
	if cwd != "" {
		s.cwd = cwd
	}
	if !s.ready {
		s.ready = true
		s.startQueue()
		return
	}
	r := s.run
	if r == nil {
		return
	}
	r.done, r.dur = true, time.Since(r.start).Round(100*time.Millisecond)
	r.status = "✅ done"
	if code != 0 {
		r.status = fmt.Sprintf("❌ code %d", code)
	}
	s.fin, s.run = append(s.fin, r), nil
	s.last = time.Now()
	s.wakeR(true)
	tssPersistSoon()
	s.startQueue()
}

func (s *termSess) startQueue() {
	if len(s.queue) > 0 && s.run == nil && s.p != nil {
		t := s.queue[0]
		s.queue = s.queue[1:]
		s.startLocked(t)
	}
}

func (s *termSess) procExited(gen int, err error) {
	s.mu.Lock()
	gone := s.gen != gen || s.closing
	s.mu.Unlock()
	if gone {
		return
	}
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		code = -1
	}
	tssClose(s, "exit", code)
}

const (
	tssRan = iota
	tssInput
	tssFail
)

func (s *termSess) sendLine(text string) (int, string) {
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n\t ")
	if strings.TrimSpace(text) == "" {
		return tssFail, "empty"
	}
	if len(text) > tssMaxText {
		return tssFail, "too long (up to 8000 characters)"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.p == nil {
		return tssFail, "the shell is restarting or closed"
	}
	if s.run != nil {
		if !s.writeLocked(strings.ReplaceAll(text, "\n", tssNL) + tssNL) {
			return tssFail, "the input queue is full"
		}
		s.all.write([]byte("» " + text + "\n"))
		s.last = time.Now()
		return tssInput, ""
	}
	if !s.startLocked(text) {
		return tssFail, "the input queue is full"
	}
	return tssRan, ""
}

func (s *termSess) writeLocked(payload string) bool {
	select {
	case s.p.inq <- []byte(payload):
		return true
	default:
		return false
	}
}

func (s *termSess) startLocked(text string) bool {
	if !s.writeLocked(tssWrap(s.kind, s.nonce, text)) {
		return false
	}
	now := time.Now()
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	s.run = &tssRun{text: first, start: now, winStart: now}
	s.last = now
	for i, h := range s.hist {
		if h == text {
			s.hist = append(s.hist[:i], s.hist[i+1:]...)
			break
		}
	}
	if s.hist = append(s.hist, text); len(s.hist) > tssMaxHist {
		s.hist = s.hist[len(s.hist)-tssMaxHist:]
	}
	s.all.write([]byte("$ " + text + "\n"))
	s.wakeR(true)
	tssPersistSoon()
	return true
}

func (s *termSess) interrupt() string {
	s.mu.Lock()
	if s.closing || s.p == nil {
		s.mu.Unlock()
		return "session unavailable"
	}
	r := s.run
	if r == nil {
		s.mu.Unlock()
		return "nothing to interrupt"
	}
	r.done, r.dur, r.status = true, time.Since(r.start).Round(100*time.Millisecond), "⛔ interrupted"
	s.fin, s.run, s.queue = append(s.fin, r), nil, nil
	old, dir := s.p, s.cwd
	s.p = nil
	s.gen++
	s.mu.Unlock()
	old.kill()
	s.wakeR(true)
	if err := s.startProc(dir); err != nil {
		tssClose(s, "exit", -1)
		return "could not restart: " + err.Error()
	}
	return "interrupted, the shell was restarted"
}

func tssNew(chat int64, kind, dir, name string) (*termSess, error) {
	tssEnsure()
	tssMu.Lock()
	if len(tssOpen) >= tssMaxSess {
		tssMu.Unlock()
		return nil, fmt.Errorf("maximum %d sessions — close one", tssMaxSess)
	}
	tssSeq++
	id := tssSeq
	if name == "" {
		tssKindSeq[kind]++
		name = fmt.Sprintf("%s #%d", tssShort[kind], tssKindSeq[kind])
	}
	now := time.Now()
	s := &termSess{id: id, kind: kind, chat: chat, name: name, nonce: tssRand(), cwd: dir,
		started: now, last: now, startedMs: now.UnixMilli() + int64(id),
		wake: make(chan struct{}, 1), urgent: make(chan struct{}, 1)}
	tssOpen[id] = s
	tssMu.Unlock()
	if err := s.startProc(dir); err != nil {
		tssMu.Lock()
		delete(tssOpen, id)
		tssMu.Unlock()
		return nil, err
	}
	s.mu.Lock()
	s.idleT = time.AfterFunc(tssIdleDur(), s.idleFire)
	s.mu.Unlock()
	safeGo(s.renderLoop)
	tssPersistSoon()
	return s, nil
}

func (s *termSess) idleFire() {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return
	}
	d := tssIdleDur()
	rem := d - time.Since(s.last)
	if s.run != nil {
		rem = d
	}
	if rem > 0 {
		s.idleT.Reset(rem)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	tssClose(s, "idle", 0)
}

func (s *termSess) pastLocked(withOut bool) tssPast {
	p := tssPast{ID: s.startedMs, Kind: s.kind, Name: s.name, Cwd: s.cwd, Cmds: append([]string(nil), s.hist...), At: time.Now().Unix()}
	if withOut {
		p.Out = cleanOutput(string(utf8Trim(s.all.tailBytes(tssPastOut), false)))
	}
	return p
}

func tssClose(s *termSess, why string, code int) {
	tssMu.Lock()
	if tssOpen[s.id] != s {
		tssMu.Unlock()
		return
	}
	delete(tssOpen, s.id)
	for c, id := range tssAttached {
		if id == s.id {
			delete(tssAttached, c)
		}
	}
	tssMu.Unlock()
	s.mu.Lock()
	s.closing = true
	if r := s.run; r != nil {
		r.done, r.dur = true, time.Since(r.start).Round(100*time.Millisecond)
		r.status = map[string]string{"user": "⏹ session closed", "idle": "⏱ closed after idling", "exit": "🔚 the shell exited", "quit": "⏹ session closed", "user removed": "⏹ session closed", "lockdown": "⏹ session closed"}[why]
		s.fin, s.run = append(s.fin, r), nil
	}
	s.queue = nil
	p, chat, name := s.p, s.chat, s.name
	s.p = nil
	past := s.pastLocked(true)
	if s.idleT != nil {
		s.idleT.Stop()
	}
	s.mu.Unlock()
	if p != nil {
		p.kill()
	}
	tssMu.Lock()
	tssPasts = append([]tssPast{past}, tssPasts...)
	if len(tssPasts) > tssMaxPast {
		tssPasts = tssPasts[:tssMaxPast]
	}
	tssMu.Unlock()
	s.wakeR(true)
	tssPersistNow()
	rows := kbRows{{btn("↩ Reopen", "ts:r:"+strconv.FormatInt(past.ID, 10))}}
	switch why {
	case "idle":
		post(chat, "⏱ Session \""+esc(name)+"\" closed: no activity for "+tssAgo(tssIdleDur())+".", kbJSON(rows))
	case "exit":
		post(chat, fmt.Sprintf("🔚 Shell \"%s\" exited (code %d). The session is closed.", esc(name), code), kbJSON(rows))
	}
}

func tssBody(raw []byte) string {
	raw = utf8Trim(utf8Trim(raw, true), false)
	return phoneCompact(strings.TrimRight(cleanOutput(string(raw)), "\n"))
}

func tssCut(raw []byte) int {
	lo, hi := 1, len(raw)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if utf8.RuneCountInString(tssBody(raw[:mid])) <= maxPre {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if i := bytes.LastIndexByte(raw[:lo], '\n'); i > 0 {
		return i + 1
	}
	return lo
}

func (s *termSess) renderLoop() {
	var last time.Time
	for range s.wake {
		s.mu.Lock()
		fresh := s.run != nil && s.run.msgID == 0 || len(s.fin) > 0
		s.mu.Unlock()
		if wait := tssGap - time.Since(last); wait > 0 && !fresh {
			select {
			case <-time.After(wait):
			case <-s.urgent:
			}
		}
		s.mu.Lock()
		fin, live, closing := s.fin, s.run, s.closing
		s.fin = nil
		s.mu.Unlock()
		for _, r := range fin {
			s.renderRun(r)
		}
		if live != nil {
			s.renderRun(live)
		}
		last = time.Now()
		if closing {
			s.mu.Lock()
			more := len(s.fin) > 0
			s.mu.Unlock()
			if !more {
				return
			}
		}
	}
}

func (s *termSess) renderRun(r *tssRun) {
	s.mu.Lock()
	chat, name, cwd, sid := s.chat, s.name, s.cwd, s.id
	from := max(0, r.segBase-r.curOff)
	if r.segBase < r.curOff {
		r.segBase = r.curOff
	}
	raw := append([]byte(nil), r.cur[from:]...)
	done, status, dur, text, throttled := r.done, r.status, r.dur, r.text, r.throttled
	s.mu.Unlock()
	if throttled && !done && r.thrShown {
		return
	}
	if throttled {
		r.thrShown = true
	}
	for r.nfrozen < tssMaxFrozen && utf8.RuneCountInString(tssBody(raw)) > maxPre {
		cut := tssCut(raw)
		s.putMsg(chat, r, false, "… "+esc(name), text, tssBody(raw[:cut]), "", "")
		r.msgID, r.segBase, r.nfrozen = 0, r.segBase+cut, r.nfrozen+1
		raw = raw[cut:]
	}
	body, more := tail(tssBody(raw), maxPre)
	foot := ""
	switch {
	case throttled && !done:
		foot = "\n<i>⚠ A lot of output: live updating stopped.\nThe result will arrive at the end. Get everything as a 📄 file.</i>"
	case more || r.nfrozen >= tssMaxFrozen:
		foot = "\n<i>Showing the end of the output.\nFor everything, use 📄 in the \"Terminal\" panel.</i>"
	}
	var kb string
	head := "⏳ " + esc(name)
	if done {
		head = esc(status) + ", " + dur.String() + ", " + esc(name)
		if body == "" && r.nfrozen == 0 {
			foot += "\n<i>(no output)</i>"
		}
		foot += "\n📂 <code>" + esc(cwd) + "</code>"
		kb = kbJSON(kbRows{{btn("🖥 Sessions", "p:ts"), btn("🏠 Menu", "p:home")}})
	} else {
		kb = kbJSON(kbRows{{btnStyle("⛔ Interrupt", "ts:k:"+strconv.Itoa(sid), "danger")}})
	}
	s.putMsg(chat, r, !done, head, text, body, foot, kb)
}

func (s *termSess) putMsg(chat int64, r *tssRun, live bool, head, cmd, body, foot, kb string) {
	if chat == 0 {
		return
	}
	t := "<b>" + head + "</b>\n<code>" + esc(trunc(cmd, 60)) + "</code>"
	if body != "" {
		t += "\n<pre>" + esc(body) + "</pre>"
	}
	t += foot
	if r.msgID != 0 {
		if live {
			editLater(chat, r.msgID, t, kb)
			return
		}
		if edit(chat, r.msgID, t, kb) {
			return
		}
	}
	if id := send(chat, t, kb); id != 0 {
		r.msgID = id
	}
}

type tssStore struct {
	Past []tssPast `json:"past"`
}

func tssEnsure() {
	tssMu.Lock()
	if tssLoaded {
		tssMu.Unlock()
		return
	}
	tssLoaded = true
	tssMu.Unlock()
	var st tssStore
	if !stateGet("term", &st) {
		return
	}
	tssMu.Lock()
	tssPasts = append(tssPasts, st.Past...)
	if len(tssPasts) > tssMaxPast {
		tssPasts = tssPasts[:tssMaxPast]
	}
	tssMu.Unlock()
}

func tssPersistNow() {
	tssMu.Lock()
	open := make([]*termSess, 0, len(tssOpen))
	for _, s := range tssOpen {
		open = append(open, s)
	}
	past := append([]tssPast(nil), tssPasts...)
	tssMu.Unlock()
	var list []tssPast
	for _, s := range open {
		s.mu.Lock()
		list = append(list, s.pastLocked(false))
		s.mu.Unlock()
	}
	sort.Slice(list, func(a, b int) bool { return list[a].ID > list[b].ID })
	list = append(list, past...)
	if len(list) > tssMaxPast {
		list = list[:tssMaxPast]
	}
	statePut("term", tssStore{Past: list})
}

func tssPersistSoon() {
	tssMu.Lock()
	if tssPending {
		tssMu.Unlock()
		return
	}
	tssPending = true
	tssMu.Unlock()
	time.AfterFunc(5*time.Second, func() {
		tssMu.Lock()
		tssPending = false
		tssMu.Unlock()
		tssPersistNow()
	})
}

func tssPastByID(id int64) (tssPast, bool) {
	tssEnsure()
	tssMu.Lock()
	defer tssMu.Unlock()
	for _, p := range tssPasts {
		if p.ID == id {
			return p, true
		}
	}
	return tssPast{}, false
}

func termSessIntercept(chatID int64, text string) bool {
	tssMu.Lock()
	s := tssOpen[tssAttached[chatID]]
	tssMu.Unlock()
	if s == nil {
		return false
	}
	t := strings.TrimSpace(text)
	if t == "" || strings.HasPrefix(t, "/") {
		return false
	}
	if _, key := replyKeys[t]; key {
		return false
	}
	if askings[chatID] != nil {
		return false
	}
	if !allowed(chatID, "/term") {
		tssDetach(chatID)
		return false
	}
	switch mode, msg := s.sendLine(text); mode {
	case tssInput:
		post(chatID, "↪ into the program input: <code>"+esc(trunc(t, 80))+"</code>", "")
	case tssFail:
		post(chatID, "⚠ "+esc(msg), "")
	}
	return true
}

func termSessOpen(chatID int64, kind string) string {
	return tssOpenAt(chatID, kind, cwd, nil, false)
}

func tssOpenAt(chatID int64, kind, dir string, cmds []string, replay bool) string {
	if !allowed(chatID, "/term") {
		return "no access"
	}
	k := tssNormKind(kind)
	if k == "" {
		return "no such type here"
	}
	s, err := tssNew(chatID, k, dir, "")
	if err != nil {
		return err.Error()
	}
	s.mu.Lock()
	if !replay {
		s.hist = append([]string(nil), cmds...)
	} else {
		s.queue = append([]string(nil), cmds...)
		s.startQueue()
	}
	s.mu.Unlock()
	tssAttach(chatID, s)
	return "session \"" + s.name + "\" opened"
}

func tssAttach(chatID int64, s *termSess) {
	tssMu.Lock()
	for c, id := range tssAttached {
		if id == s.id && c != chatID {
			delete(tssAttached, c)
		}
	}
	tssAttached[chatID] = s.id
	tssMu.Unlock()
	s.mu.Lock()
	s.chat = chatID
	name, dir := s.name, s.cwd
	s.mu.Unlock()
	post(chatID, "🕹 <b>"+esc(name)+"</b>, <code>"+esc(dir)+"</code>\n\nPlain chat text goes to this session.\nTo leave, tap \"🔌 Detach\" in 💻 Terminal.", "")
}

func termSessAttached(chatID int64) bool {
	tssMu.Lock()
	defer tssMu.Unlock()
	_, ok := tssAttached[chatID]
	return ok
}

func termSessDropChat(chatID int64) {
	tssMu.Lock()
	delete(tssAttached, chatID)
	all := make([]*termSess, 0, len(tssOpen))
	for _, s := range tssOpen {
		all = append(all, s)
	}
	tssMu.Unlock()
	for _, s := range all {
		s.mu.Lock()
		mine := s.chat == chatID
		if mine {
			s.chat = 0
		}
		s.mu.Unlock()
		if mine {
			tssClose(s, "user removed", 0)
		}
	}
}

func tssDetach(chatID int64) {
	tssMu.Lock()
	id, had := tssAttached[chatID]
	delete(tssAttached, chatID)
	s := tssOpen[id]
	tssMu.Unlock()
	if had && s != nil {
		s.mu.Lock()
		if s.chat == chatID {
			s.chat = 0
		}
		s.mu.Unlock()
	}
}

func termSessCleanup() {
	tssEnsure()
	tssMu.Lock()
	var all []*termSess
	for _, s := range tssOpen {
		all = append(all, s)
	}
	tssMu.Unlock()
	for _, s := range all {
		tssClose(s, "quit", 0)
	}
	tssPersistNow()
}

func tssAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return strconv.Itoa(int(d/time.Second)) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	}
	return strconv.Itoa(int(d/time.Hour)) + "h"
}

func tssShortCwd(p string, n int) string {
	if i := strings.LastIndexAny(strings.TrimRight(p, `\/`), `\/`); i >= 0 {
		p = strings.TrimRight(p, `\/`)[i+1:]
	}
	if p == "" {
		p = "/"
	}
	return trunc(p, n)
}

func tssList() []*termSess {
	tssMu.Lock()
	defer tssMu.Unlock()
	out := make([]*termSess, 0, len(tssOpen))
	for _, s := range tssOpen {
		out = append(out, s)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].id < out[b].id })
	return out
}

func tssByID(arg string) *termSess {
	id, err := strconv.Atoi(arg)
	if err != nil {
		return nil
	}
	tssMu.Lock()
	defer tssMu.Unlock()
	return tssOpen[id]
}

type tssInfo struct {
	id, hist       int
	name, cwd      string
	idle           time.Duration
	running, ready bool
}

func (s *termSess) info() tssInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return tssInfo{id: s.id, hist: len(s.hist), name: s.name, cwd: s.cwd, idle: time.Since(s.last), running: s.run != nil, ready: s.ready}
}

func tssScreen(arg string) (string, kbRows) {
	kind, rest, _ := strings.Cut(arg, ":")
	switch kind {
	case "p":
		return tssPastScreen()
	case "v":
		return tssPastView(rest)
	case "h":
		return tssHistScreen(rest)
	case "c":
		if s := tssByID(rest); s != nil {
			return "✖ <b>Close \"" + esc(s.info().name) + "\"?</b>\n\nThe session's processes will end.\nThe command history stays in \"Past\".",
				kbRows{{btnStyle("✖ Close", "ts:X:"+rest, "danger"), btn("Cancel", "p:back")}}
		}
	}
	return tssMainScreen()
}

func tssMainScreen() (string, kbRows) {
	tssEnsure()
	var b strings.Builder
	b.WriteString("💻 <b>Terminal</b>\n\nA session keeps its folder and variables between commands.\nOpen one and type commands as plain text.\n\nA new session starts in the folder that is open in 📁 Files.\n🕹 marks the session your chat text goes to.\n")
	var kinds []map[string]string
	for _, k := range tssKindList {
		kinds = append(kinds, btn("➕ "+tssKindName[k], "ts:n:"+k))
	}
	rows := kbRows{kinds}
	list := tssList()
	tssMu.Lock()
	att := tssAttached[panelChat]
	npast := len(tssPasts)
	tssMu.Unlock()
	if len(list) == 0 {
		b.WriteString("\n<i>No sessions.</i>")
	}
	var cur *tssInfo
	for _, s := range list {
		in := s.info()
		mark := "▶ "
		if in.id == att {
			mark, cur = "🕹 ", &in
		}
		rows = append(rows, []map[string]string{btn(trunc(mark+in.name+", "+tssShortCwd(in.cwd, 12)+", "+tssAgo(in.idle), 30), "ts:a:"+strconv.Itoa(in.id))})
	}
	if cur != nil {
		st := "✅ waiting for a command"
		if cur.running {
			st = "⏳ running"
		} else if !cur.ready {
			st = "⏳ starting"
		}
		b.WriteString("\n🕹 <b>" + esc(cur.name) + "</b>, " + st + "\n📂 <code>" + esc(cur.cwd) + "</code>\nText from this chat goes to the session.")
		id := strconv.Itoa(cur.id)
		rows = append(rows,
			[]map[string]string{btnStyle("⛔ Interrupt", "ts:k:"+id, "danger"), btn("📜 History", "ts:h:"+id), btn("📄 As file", "ts:o:"+id)},
			[]map[string]string{btn("✏️ Name", "ts:i:"+id), btn("🔌 Detach", "ts:d:"+id), btn("✖ Close", "ts:x:"+id)})
	} else if len(list) > 0 {
		b.WriteString("\nTap a session — chat text will go to it.")
	}
	if npast > 0 {
		rows = append(rows, []map[string]string{btn("🕘 Past ("+strconv.Itoa(npast)+")", "ts:p")})
	}
	b.WriteString("\n\n<i>To stop a stuck command, tap \"⛔ Interrupt\".\nThe session restarts in the same folder.\n\nUp to 5 sessions.\nA session closes after " + tssAgo(tssIdleDur()) + " without use.</i>")
	return b.String(), append(rows, nav("ts"))
}

func tssPastScreen() (string, kbRows) {
	tssEnsure()
	tssMu.Lock()
	list := append([]tssPast(nil), tssPasts...)
	tssMu.Unlock()
	rows := kbRows{}
	for _, p := range list {
		rows = append(rows, []map[string]string{btn(trunc("↩ "+p.Name+", "+tssShortCwd(p.Cwd, 12), 30), "ts:v:"+strconv.FormatInt(p.ID, 10))})
	}
	t := "🕘 <b>Past sessions</b>\n\nThe last 10.\nOutput is kept in memory only. After a bot restart only the name and the folder remain."
	if len(list) == 0 {
		t += "\n<i>Empty so far.</i>"
	}
	return t, append(rows, nav("ts:p"))
}

func tssPastView(arg string) (string, kbRows) {
	id, _ := strconv.ParseInt(arg, 10, 64)
	p, ok := tssPastByID(id)
	if !ok {
		return "🕘 The session is outdated.", kbRows{nav("ts:p")}
	}
	t := "🕘 <b>" + esc(p.Name) + "</b>, " + tssKindName[p.Kind] + "\n📂 <code>" + esc(p.Cwd) + "</code>\nCommands: " + map[bool]string{true: "none in memory (commands are never saved to disk, so a restart clears them)", false: strconv.Itoa(len(p.Cmds))}[len(p.Cmds) == 0]
	body := p.Out
	if body == "" {
		for _, c := range p.Cmds[max(0, len(p.Cmds)-8):] {
			body += "$ " + c + "\n"
		}
	}
	if body = strings.TrimSpace(body); body != "" {
		tl, _ := tail(fitLines(body, 32), 1500)
		t += "\n<pre>" + esc(tl) + "</pre>"
	}
	sid := strconv.FormatInt(p.ID, 10)
	row := []map[string]string{btn("↩ Open", "ts:r:"+sid)}
	if len(p.Cmds) > 0 {
		row = append(row, btn("⏩ Repeat", "ts:R:"+sid))
	}
	return t, kbRows{row, nav("ts:v:" + arg)}
}

func tssHistScreen(arg string) (string, kbRows) {
	s := tssByID(arg)
	if s == nil {
		return "📜 The session is closed.", kbRows{nav("ts")}
	}
	s.mu.Lock()
	h := append([]string(nil), s.hist...)
	busy := s.run != nil
	s.mu.Unlock()
	rows := kbRows{}
	for i := len(h) - 1; i >= 0 && len(rows) < 8; i-- {
		rows = append(rows, []map[string]string{btn(trunc("↻ "+strings.ReplaceAll(h[i], "\n", " ⏎ "), 32), "ts:q:"+arg+":"+tssHash(h[i]))})
	}
	t := "📜 <b>History</b>, " + esc(s.info().name) + "\n\nTap to run a command again."
	if len(h) == 0 {
		t += "\n<i>No commands yet.</i>"
	} else if !busy {
		rows = append(rows, []map[string]string{btn("⏩ All ("+strconv.Itoa(len(h))+")", "ts:Q:"+arg)})
	}
	return t, append(rows, nav("ts:h:"+arg))
}

func tssButton(chatID int64, rest string) string {
	if !allowed(chatID, "/term") {
		return "no access"
	}
	kind, arg, _ := strings.Cut(rest, ":")
	switch kind {
	case "n":
		r := termSessOpen(chatID, arg)
		showPanel(chatID, "ts")
		return r
	case "a", "d", "k", "o", "i", "x", "X", "h", "Q":
		return tssSessButton(chatID, kind, arg)
	case "q":
		id, idx, _ := strings.Cut(arg, ":")
		s := tssByID(id)
		if s == nil {
			return "session closed"
		}
		if !tssMine(chatID, s) {
			return "this is someone else's session"
		}
		s.mu.Lock()
		var t string
		for _, h := range s.hist {
			if tssHash(h) == idx {
				t = h
			}
		}
		s.mu.Unlock()
		return tssRerun(s, []string{t})
	case "p":
		panelGo(chatID, "ts:p")
	case "v":
		panelGo(chatID, "ts:v:"+arg)
	case "r", "R":
		id, _ := strconv.ParseInt(arg, 10, 64)
		p, ok := tssPastByID(id)
		if !ok {
			return "session is outdated"
		}
		r := tssOpenAt(chatID, p.Kind, p.Cwd, p.Cmds, kind == "R")
		showPanel(chatID, "ts")
		return r
	}
	return ""
}

func tssHash(c string) string {
	h := fnv.New32a()
	h.Write([]byte(c))
	return fmt.Sprintf("%08x", h.Sum32())
}

func tssRerun(s *termSess, cmds []string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run != nil || s.p == nil {
		return "a command is still running"
	}
	if len(cmds) == 0 || cmds[0] == "" {
		return "no command"
	}
	s.queue = append(s.queue[:0], cmds...)
	s.startQueue()
	return "starting"
}

func tssMine(chatID int64, s *termSess) bool {
	s.mu.Lock()
	c := s.chat
	s.mu.Unlock()
	return c == 0 || c == chatID || roleOf(chatID) == roleOwner
}

func tssSessButton(chatID int64, kind, arg string) string {
	s := tssByID(arg)
	if s == nil {
		showPanel(chatID, "ts")
		return "session closed"
	}
	if !tssMine(chatID, s) {
		return "this is someone else's session"
	}
	switch kind {
	case "a":
		tssAttach(chatID, s)
		showPanel(chatID, "ts")
		return "attached"
	case "d":
		tssDetach(chatID)
		showPanel(chatID, "ts")
		return "detached"
	case "k":
		safeGo(func() { post(chatID, "⛔ "+esc(s.interrupt()), "") })
		return "interrupting"
	case "o":
		s.mu.Lock()
		hd, tl, dr := s.all.parts()
		s.mu.Unlock()
		safeGo(func() {
			os.MkdirAll(filesDir, 0o700)
			f, err := os.CreateTemp(filesDir, "term*.txt")
			if err != nil {
				post(chatID, "⚠ Could not create the file.", "")
				return
			}
			defer os.Remove(f.Name())
			_, werr := f.WriteString(exportOf(hd, tl, dr))
			if cerr := f.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				post(chatID, "⚠ Could not write the file: "+esc(werr.Error()), "")
				return
			}
			sendFile("sendDocument", "document", chatID, f.Name(), "session output")
		})
		return "sending the file"
	case "i":
		askText(chatID, "New session name (up to 20 characters)", "name", func(chatID int64, text string) {
			s.mu.Lock()
			s.name = trunc(strings.Join(strings.Fields(text), " "), 20)
			s.mu.Unlock()
			showPanel(chatID, "ts")
		})
		return ""
	case "x":
		panelGo(chatID, "ts:c:"+arg)
		return ""
	case "X":
		safeGo(func() {
			tssClose(s, "user", 0)
			handMu.Lock()
			defer handMu.Unlock()
			showPanel(chatID, "ts")
		})
		return "closing"
	case "h":
		panelGo(chatID, "ts:h:"+arg)
	case "Q":
		s.mu.Lock()
		h := append([]string(nil), s.hist...)
		s.mu.Unlock()
		return tssRerun(s, h)
	}
	return ""
}

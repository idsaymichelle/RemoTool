package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	headMax = 256 << 10
	tailMax = 256 << 10
	viewMax = 16 << 10

	maxParallelJobs = 6
)

type outBuf struct {
	head    []byte
	ring    []byte
	w, n    int
	dropped int64
	total   int64
}

func (b *outBuf) write(p []byte) {
	b.total += int64(len(p))
	if room := headMax - len(b.head); room > 0 {
		k := min(room, len(p))
		b.head = append(b.head, p[:k]...)
		p = p[k:]
	}
	if len(p) == 0 {
		return
	}
	if b.ring == nil {
		b.ring = make([]byte, tailMax)
	}
	if len(p) >= tailMax {
		b.dropped += int64(b.n + len(p) - tailMax)
		copy(b.ring, p[len(p)-tailMax:])
		b.w, b.n = 0, tailMax
		return
	}
	b.dropped += int64(max(0, b.n+len(p)-tailMax))
	k := copy(b.ring[b.w:], p)
	copy(b.ring, p[k:])
	b.w = (b.w + len(p)) % tailMax
	b.n = min(b.n+len(p), tailMax)
}

func (b *outBuf) tailBytes(n int) []byte {
	t := b.ringBytes()
	if len(t) < n && b.dropped == 0 {
		t = append(append([]byte(nil), b.head...), t...)
	}
	return append([]byte(nil), t[max(0, len(t)-n):]...)
}

func (b *outBuf) ringBytes() []byte {
	if b.n < tailMax {
		return b.ring[:b.n]
	}
	return append(append([]byte(nil), b.ring[b.w:]...), b.ring[:b.w]...)
}

func (b *outBuf) parts() (head, tail []byte, dropped int64) {
	head = append([]byte(nil), b.head...)
	if b.dropped == 0 {
		return append(head, b.ringBytes()...), nil, 0
	}
	return head, append([]byte(nil), b.ringBytes()...), b.dropped
}

func utf8Trim(b []byte, atEnd bool) []byte {
	if atEnd {
		for i := len(b) - 1; i >= 0 && i >= len(b)-4; i-- {
			if utf8.RuneStart(b[i]) {
				if !utf8.FullRune(b[i:]) {
					return b[:i]
				}
				break
			}
		}
		return b
	}
	for len(b) > 0 && !utf8.RuneStart(b[0]) {
		b = b[1:]
	}
	return b
}

func exportOf(head, tail []byte, dropped int64) string {
	if dropped == 0 {
		return cleanOutput(string(head))
	}
	return cleanOutput(string(utf8Trim(head, true))) + fmt.Sprintf("\n\n… %s skipped in the middle …\n\n", human(float64(dropped))) +
		cleanOutput(string(utf8Trim(tail, false)))
}

type job struct {
	id            int
	chatID        int64
	outMsg        int64
	lang, code    string
	file          string
	mu            sync.Mutex
	out           outBuf
	cmd           *exec.Cmd
	start         time.Time
	done, stopped bool
	timedOut      bool
	status        string
	killMu        sync.Mutex
	jobH          uintptr
	exited        bool
}

var (
	jobsMu  sync.Mutex
	jobs    = map[int]*job{}
	jobSeq  int
	srcJobs = map[srcKey]int{}
)

var langAlias = map[string]string{
	"": "shell", "shell": "shell", "sh": "sh", "bash": "sh", "zsh": "sh",
	"cmd": "cmd", "bat": "cmd", "batch": "cmd",
	"ps": "ps", "ps1": "ps", "powershell": "ps", "pwsh": "ps",
	"py": "py", "python": "py", "python3": "py",
	"js": "js", "javascript": "js", "node": "js",
	"go": "go", "golang": "go",
}

var langExt = map[string]string{".py": "py", ".ps1": "ps", ".bat": "cmd", ".cmd": "cmd", ".js": "js", ".go": "go", ".sh": "sh"}

func normLang(l string) (string, bool) {
	id, ok := langAlias[strings.ToLower(strings.TrimSpace(l))]
	if id == "shell" {
		id = "sh"
		if runtime.GOOS == "windows" {
			id = settingStr("run.shell")
		}
	}
	return id, ok
}

var langName = map[string]string{"cmd": "cmd", "ps": "PowerShell", "py": "Python", "js": "Node.js", "go": "Go", "sh": "shell"}

func runArgs(l, f string) ([]string, error) {
	need := func(names ...string) (string, error) {
		for _, n := range names {
			if _, err := exec.LookPath(n); err == nil {
				return n, nil
			}
		}
		return "", fmt.Errorf("%s not found on the system", names[0])
	}
	switch l {
	case "cmd":
		return []string{"cmd", "/d", "/c", f}, nil
	case "ps":
		ps, err := need("pwsh", "powershell")
		return []string{ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", f}, err
	case "py":
		py, err := need("python", "python3", "py")
		return []string{py, "-u", f}, err
	case "js":
		n, err := need("node")
		return []string{n, f}, err
	case "go":
		g, err := need("go")
		return []string{g, "run", f}, err
	default:
		sh, err := need("bash", "sh")
		return []string{sh, f}, err
	}
}

func scriptBody(l, code string) []byte {
	switch l {
	case "cmd":
		return []byte("@chcp 65001>nul\r\n" + strings.ReplaceAll(strings.ReplaceAll(code, "\r\n", "\n"), "\n", "\r\n"))
	case "ps":
		return append([]byte{0xEF, 0xBB, 0xBF}, "[Console]::OutputEncoding=[Text.Encoding]::UTF8;$ProgressPreference='SilentlyContinue'\n"+code...)
	}
	return []byte(code)
}

func utf16Slice(s string, off, n int) string {
	u := utf16.Encode([]rune(s))
	if off < 0 || off > len(u) {
		return ""
	}
	if off+n > len(u) {
		n = len(u) - off
	}
	return string(utf16.Decode(u[off : off+n]))
}

func extractCode(text string, ents []Entity) (lang, code string, ok bool) {
	for _, e := range ents {
		if e.Type == "pre" {
			return e.Language, utf16Slice(text, e.Offset, e.Length), true
		}
	}
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, "```") {
		body := strings.TrimSuffix(strings.TrimPrefix(t, "```"), "```")
		first, rest, nl := strings.Cut(body, "\n")
		first = strings.TrimSpace(first)
		if _, known := langAlias[strings.ToLower(first)]; known {
			if strings.TrimSpace(rest) == "" {
				return "", "", false
			}
			return first, rest, true
		}
		if nl && first != "" && !strings.ContainsAny(first, " \t") && strings.TrimSpace(rest) != "" {
			return first, rest, true
		}
		return "", body, true
	}
	return "", "", false
}

func startRun(chatID, srcMsg int64, lang, code, file string) {
	l, ok := normLang(lang)
	if !ok {
		post(chatID, "unknown language \""+esc(lang)+"\". Available: cmd, powershell, python, js, go, sh", "")
		return
	}
	jobsMu.Lock()
	var outMsg int64
	var stopOld *job
	if old, ok := jobs[srcJobs[srcKey{chatID, srcMsg}]]; ok && srcMsg != 0 {
		old.mu.Lock()
		outMsg, old.outMsg = old.outMsg, -1
		old.mu.Unlock()
		stopOld = old
	}
	running := 0
	for _, o := range jobs {
		o.mu.Lock()
		if !o.done && o != stopOld {
			running++
		}
		o.mu.Unlock()
	}
	if running >= maxParallelJobs {
		jobsMu.Unlock()
		if stopOld != nil {
			stopOld.mu.Lock()
			stopOld.outMsg = outMsg
			stopOld.mu.Unlock()
		}
		post(chatID, fmt.Sprintf("%d runs are already in progress: stop the extra ones with /jobs", running), "")
		return
	}
	jobSeq++
	j := &job{id: jobSeq, chatID: chatID, outMsg: outMsg, lang: l, code: code, file: file, start: time.Now()}
	jobs[j.id] = j
	if srcMsg != 0 {
		srcJobs[srcKey{chatID, srcMsg}] = j.id
	}
	pruneJobs()
	jobsMu.Unlock()
	if stopOld != nil {
		stopJob(stopOld)
	}
	cwdNow := cwd
	safeGo(func() { j.run(cwdNow) })
}

func pruneJobs() {
	if len(jobs) <= 20 {
		return
	}
	ids := make([]int, 0, len(jobs))
	for id := range jobs {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids[:len(ids)-20] {
		j := jobs[id]
		j.mu.Lock()
		done := j.done
		j.mu.Unlock()
		if done {
			delete(jobs, id)
		}
	}
	for src, id := range srcJobs {
		if jobs[id] == nil {
			delete(srcJobs, src)
		}
	}
}

func runnerCleanup() {
	for _, g := range []string{"output[0-9]*.txt", "output-[0-9]*.txt", "run[0-9]*.*", "rec-*.mp4", "cam-*", "term[0-9]*.txt", "PC-report-*.txt", "bundle-*", "remotool-reg-*"} {
		m, _ := filepath.Glob(filepath.Join(filesDir, g))
		for _, p := range m {
			if strings.HasPrefix(filepath.Base(p), "run") && !map[string]bool{".bat": true, ".ps1": true, ".py": true, ".js": true, ".go": true, ".sh": true}[filepath.Ext(p)] {
				continue
			}
			os.RemoveAll(p)
		}
	}
}

func (j *job) Write(p []byte) (int, error) {
	j.mu.Lock()
	j.out.write(p)
	j.mu.Unlock()
	return len(p), nil
}

func (j *job) run(dir string) {
	script := j.file
	if script == "" {
		ext := map[string]string{"cmd": ".bat", "ps": ".ps1", "py": ".py", "js": ".js", "go": ".go", "sh": ".sh"}[j.lang]
		script = filepath.Join(filesDir, "run"+strconv.Itoa(j.id)+ext)
		if err := os.WriteFile(script, scriptBody(j.lang, j.code), 0o700); err != nil {
			j.finish("❌ " + err.Error())
			return
		}
		defer os.Remove(script)
	}
	args, err := runArgs(j.lang, script)
	if err != nil {
		j.finish("❌ " + err.Error())
		return
	}
	c := exec.Command(args[0], args[1:]...)
	hideCmd(c)
	c.Dir = dir
	c.Env = append(childEnv(), "PYTHONIOENCODING=utf-8", "PYTHONUTF8=1")
	c.Stdout, c.Stderr = j, j
	c.WaitDelay = 3 * time.Second
	j.render()
	j.mu.Lock()
	if j.stopped {
		j.mu.Unlock()
		j.finish("⏹ stopped")
		return
	}
	jh := jobNew()
	err = c.Start()
	if err == nil {
		j.cmd = c
	}
	j.mu.Unlock()
	if err != nil {
		jobClose(jh)
		j.finish("❌ " + err.Error())
		return
	}
	j.killMu.Lock()
	if jh != 0 && jobAdd(jh, c.Process.Pid) {
		j.jobH = jh
	} else {
		jobClose(jh)
	}
	j.killMu.Unlock()
	j.mu.Lock()
	late := j.stopped
	j.mu.Unlock()
	if late {
		killJob(j, c)
	}
	timer := time.AfterFunc(settingDur("run.timeout"), func() { stopJobWhy(j, true) })
	waitErr := make(chan error, 1)
	go func() { waitErr <- c.Wait() }()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	shown := -1
	for {
		select {
		case err := <-waitErr:
			timer.Stop()
			j.mu.Lock()
			stopped, timedOut := j.stopped, j.timedOut
			j.mu.Unlock()
			j.killMu.Lock()
			jobClose(j.jobH)
			j.jobH, j.exited = 0, true
			j.killMu.Unlock()
			el := time.Since(j.start).Round(100 * time.Millisecond)
			switch {
			case stopped && timedOut:
				j.finish(fmt.Sprintf("⏱ time limit, %v", el))
			case stopped:
				j.finish(fmt.Sprintf("⏹ stopped, %v", el))
			case errors.Is(err, exec.ErrWaitDelay):
				j.finish(fmt.Sprintf("✅ done, %v", el))
			case err != nil:
				code := -1
				if ee, ok := err.(*exec.ExitError); ok {
					code = ee.ExitCode()
				}
				j.finish(fmt.Sprintf("❌ code %d, %v", code, el))
			default:
				j.finish(fmt.Sprintf("✅ done, %v", el))
			}
			return
		case <-tick.C:
			j.mu.Lock()
			n := int(j.out.total)
			j.mu.Unlock()
			if n != shown {
				shown = n
				j.render()
			}
		}
	}
}

func (j *job) finish(status string) {
	j.mu.Lock()
	j.done, j.status = true, status
	j.mu.Unlock()
	j.render()
}

func phoneCompact(s string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		if utf8.RuneCountInString(ln) > 34 {
			body := strings.TrimLeft(ln, " \t")
			lines[i] = ln[:len(ln)-len(body)] + strings.Join(strings.Fields(body), " ")
		}
	}
	return strings.Join(lines, "\n")
}

func stopJob(j *job) { stopJobWhy(j, false) }

func stopJobWhy(j *job, timeout bool) {
	j.mu.Lock()
	if j.done {
		j.mu.Unlock()
		return
	}
	if !j.stopped {
		j.stopped, j.timedOut = true, timeout
	}
	c := j.cmd
	j.mu.Unlock()
	if c == nil || c.Process == nil {
		return
	}
	safeGo(func() { killJob(j, c) })
}

func killJob(j *job, c *exec.Cmd) {
	j.killMu.Lock()
	h, exited := j.jobH, j.exited
	if h != 0 {
		jobKill(h)
	}
	j.killMu.Unlock()
	if exited {
		return
	}
	if h == 0 {
		killTree(c.Process.Pid)
	}
	c.Process.Kill()
}

func cleanOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			k := i + 2
			for k < len(s) && (s[k] >= '0' && s[k] <= '9' || s[k] == ';' || s[k] == '?') {
				k++
			}
			i = k
			continue
		}
		b.WriteByte(s[i])
	}
	lines := strings.Split(b.String(), "\n")
	for i, ln := range lines {
		if k := strings.LastIndexByte(strings.TrimRight(ln, "\r"), '\r'); k >= 0 {
			lines[i] = ln[k+1:]
		}
	}
	return strings.Join(lines, "\n")
}

func tail(s string, n int) (string, bool) {
	r := []rune(s)
	if len(r) <= n {
		return s, false
	}
	return string(r[len(r)-n:]), true
}

func (j *job) render() {
	j.mu.Lock()
	raw := j.out.tailBytes(viewMax)
	total, dropped := j.out.total, j.out.dropped
	done, status, outMsg := j.done, j.status, j.outMsg
	j.mu.Unlock()
	out := cleanOutput(string(utf8Trim(raw, false)))
	if outMsg < 0 {
		return
	}
	head := "⏳ " + langName[j.lang] + ", " + time.Since(j.start).Round(time.Second).String()
	var kb [][]map[string]string
	if done {
		head = status + ", " + langName[j.lang]
		row := []map[string]string{btn("🔁 Run again", "x:r:"+strconv.Itoa(j.id))}
		if total > 0 {
			row = append(row, btn("📄 As file", "x:o:"+strconv.Itoa(j.id)))
		}
		kb = [][]map[string]string{row}
	} else {
		kb = [][]map[string]string{{btnStyle("⏹ Stop", "x:s:"+strconv.Itoa(j.id), "danger")}}
	}
	body, more := tail(phoneCompact(strings.TrimRight(out, "\n")), maxPre)
	text := "<b>" + esc(head) + "</b>"
	if body != "" {
		text += "\n<pre>" + esc(body) + "</pre>"
	} else if done {
		text += "\n<i>(no output)</i>"
	}
	if dropped > 0 {
		text += "\n<i>showing the end; skipped in the middle: " + human(float64(dropped)) + "; 📄 gives the start and the end</i>"
	} else if more {
		text += "\n<i>showing the end of the output; the full output: 📄</i>"
	}
	if outMsg != 0 && !done {
		editLater(j.chatID, outMsg, text, kbJSON(kb))
		return
	}
	if outMsg != 0 && edit(j.chatID, outMsg, text, kbJSON(kb)) {
		return
	}
	id := send(j.chatID, text, kbJSON(kb))
	j.mu.Lock()
	if j.outMsg >= 0 {
		j.outMsg = id
	}
	j.mu.Unlock()
}

type srcKey struct{ chat, msg int64 }

func jobAction(chatID int64, act string, id int) string {
	jobsMu.Lock()
	j := jobs[id]
	jobsMu.Unlock()
	if j == nil {
		return "this run is outdated"
	}
	if j.chatID != chatID && roleOf(chatID) != roleOwner {
		return "this is someone else's run"
	}
	switch act {
	case "s":
		stopJob(j)
		return "stopping"
	case "r":
		startRun(chatID, 0, j.lang, j.code, j.file)
		return "running again"
	case "o":
		j.mu.Lock()
		hd, tl, dr := j.out.parts()
		j.mu.Unlock()
		out := exportOf(hd, tl, dr)
		p := filepath.Join(filesDir, "output"+strconv.Itoa(id)+".txt")
		if err := atomicWrite(p, []byte(out), 0o600); err != nil {
			return "could not write the file: " + err.Error()
		}
		safeGo(func() {
			sendFile("sendDocument", "document", chatID, p, "full output")
			os.Remove(p)
		})
		return "sending the file"
	}
	return ""
}

func runningJobs() []*job {
	jobsMu.Lock()
	defer jobsMu.Unlock()
	var r []*job
	for _, j := range jobs {
		j.mu.Lock()
		d := j.done
		j.mu.Unlock()
		if !d {
			r = append(r, j)
		}
	}
	sort.Slice(r, func(a, b int) bool { return r[a].id < r[b].id })
	return r
}

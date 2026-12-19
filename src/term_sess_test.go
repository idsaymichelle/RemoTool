package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func init() { tssGap = 20 * time.Millisecond }

func tssWait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timeout: " + what)
}

func tssSetup(t *testing.T) *fakeTG {
	f := fake(t)
	tssMu.Lock()
	tssLoaded, tssPasts = true, nil
	tssMu.Unlock()
	t.Cleanup(func() {
		termSessCleanup()
		tssIdleT = 0
	})
	return f
}

func tssOpenT(t *testing.T, kind string) *termSess {
	t.Helper()
	s, err := tssNew(42, kind, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	tssWait(t, "ready", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.ready })
	return s
}

func tssRunT(t *testing.T, s *termSess, text string) string {
	t.Helper()
	if m, e := s.sendLine(text); m != tssRan {
		t.Fatal(m, e)
	}
	tssWait(t, "done: "+text, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.run == nil })
	return tssOut(s)
}

func tssOut(s *termSess) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.all.tailBytes(1 << 20))
}

func tssTexts(f *fakeTG) string {
	_, calls := f.snapshot()
	var b strings.Builder
	for _, c := range calls {
		b.WriteString(c.Get("text") + "\n")
	}
	return b.String()
}

func TestTermSessRunCwdAndExitCode(t *testing.T) {
	f := tssSetup(t)
	s := tssOpenT(t, "sh")
	dir := t.TempDir()
	if out := tssRunT(t, s, "echo hi; echo \"it's\""); !strings.Contains(out, "hi\n") || !strings.Contains(out, "it's\n") || strings.Contains(out, "__RT_") {
		t.Fatalf("%q", out)
	}
	tssRunT(t, s, "cd '"+dir+"'")
	if out := tssRunT(t, s, "pwd"); !strings.Contains(out, dir+"\n") {
		t.Fatalf("cwd not kept: %q", out)
	}
	if s.info().cwd != dir {
		t.Fatal(s.info().cwd)
	}
	tssRunT(t, s, "false")
	tssWait(t, "final edit", func() bool { return strings.Contains(tssTexts(f), "❌ code 1") })
	if !strings.Contains(tssTexts(f), "✅ done") {
		t.Fatal(tssTexts(f))
	}
	if out := tssRunT(t, s, "printf abc"); !strings.HasSuffix(out, "abc") || strings.Contains(out, "__RT_") {
		t.Fatalf("%q", out)
	}
}

func TestTermSessStdinWhileRunning(t *testing.T) {
	tssSetup(t)
	s := tssOpenT(t, "sh")
	if m, _ := s.sendLine("read x; echo got:$x"); m != tssRan {
		t.Fatal(m)
	}
	if m, _ := s.sendLine("42"); m != tssInput {
		t.Fatal("text while running must go to stdin")
	}
	tssWait(t, "done", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.run == nil })
	if !strings.Contains(tssOut(s), "got:42") {
		t.Fatal(tssOut(s))
	}
}

func TestTermSessInterruptKeepsCwd(t *testing.T) {
	tssSetup(t)
	s := tssOpenT(t, "sh")
	dir := t.TempDir()
	tssRunT(t, s, "cd '"+dir+"'")
	s.sendLine("sleep 30")
	tssWait(t, "running", func() bool { return s.info().running })
	if r := s.interrupt(); !strings.Contains(r, "interrupted") {
		t.Fatal(r)
	}
	tssWait(t, "ready again", func() bool { return s.info().ready })
	if out := tssRunT(t, s, "pwd"); !strings.HasSuffix(out, dir+"\n") {
		t.Fatalf("cwd lost after interrupt: %q", out)
	}
}

func TestTermSessFeedSplitMarker(t *testing.T) {
	s := &termSess{nonce: "abc", ready: true, run: &tssRun{start: time.Now()}, wake: make(chan struct{}, 1), urgent: make(chan struct{}, 1), cwd: "/old"}
	var rest []byte
	for _, ch := range []string{"out1\n__RT_", "ab", "c 3 /x y\nrest", " more"} {
		var ok bool
		if rest, ok = s.feed(0, append(rest, ch...)); !ok {
			t.Fatal("stale")
		}
	}
	if s.run != nil || len(s.fin) != 1 || s.fin[0].status != "❌ code 3" || s.cwd != "/x y" {
		t.Fatalf("%+v %q", s.fin, s.cwd)
	}
	if got := string(s.fin[0].cur); got != "out1\n" {
		t.Fatalf("%q", got)
	}
	if string(rest) != "" || !strings.HasSuffix(string(s.all.tailBytes(100)), "rest more") {
		t.Fatalf("rest %q all %q", rest, s.all.tailBytes(100))
	}
	if _, ok := s.feed(5, []byte("x")); ok {
		t.Fatal("stale gen accepted")
	}
	s.run = &tssRun{}
	s.feed(0, []byte("__RT_abc %errorlevel% %cd%\n"))
	if s.run == nil {
		t.Fatal("echoed marker ended the command")
	}
}

func TestTermSessThrottleAndCap(t *testing.T) {
	s := &termSess{nonce: "abc", ready: true, run: &tssRun{start: time.Now(), winStart: time.Now()}, wake: make(chan struct{}, 1), urgent: make(chan struct{}, 1)}
	old := tssRate
	tssRate = 1000
	defer func() { tssRate = old }()
	blk := []byte(strings.Repeat("x", 600))
	s.emit(blk)
	if s.run.throttled {
		t.Fatal("too early")
	}
	s.emit(blk)
	if !s.run.throttled {
		t.Fatal("runaway output not throttled")
	}
	for i := 0; i < 20; i++ {
		s.emit([]byte(strings.Repeat("y", 100<<10)))
	}
	if len(s.run.cur) > tssCurMax || s.run.curOff == 0 {
		t.Fatal(len(s.run.cur), s.run.curOff)
	}
	if s.all.dropped == 0 {
		t.Fatal("session ring did not cap")
	}
}

func TestTermSessAttachRouting(t *testing.T) {
	tssSetup(t)
	s := tssOpenT(t, "sh")
	if termSessIntercept(42, "echo no") {
		t.Fatal("not attached yet")
	}
	tssAttach(42, s)
	if !termSessIntercept(42, "echo routed") {
		t.Fatal("attached text not consumed")
	}
	tssWait(t, "routed", func() bool { return strings.Contains(tssOut(s), "routed\n") })
	for _, no := range []string{"/ping", "🏠 Menu", "  "} {
		if termSessIntercept(42, no) {
			t.Fatalf("%q must not be consumed", no)
		}
	}
	handMu.Lock()
	askings[42] = &askState{f: func(int64, string) {}, at: time.Now(), role: roleOf(42)}
	consumed := termSessIntercept(42, "answer")
	delete(askings, 42)
	handMu.Unlock()
	if consumed {
		t.Fatal("answer to askText must reach askConsume")
	}
	if termSessIntercept(7, "echo other") {
		t.Fatal("other chat consumed")
	}
	tssDetach(42)
	if termSessIntercept(42, "echo no") {
		t.Fatal("detached chat consumed")
	}
	extraUsers, userRoles[9] = append(extraUsers, 9), roleViewer
	defer func() { extraUsers = extraUsers[:len(extraUsers)-1]; delete(userRoles, 9) }()
	tssAttach(9, s)
	if termSessIntercept(9, "echo v") {
		t.Fatal("viewer routed")
	}
	if r := termSessOpen(9, "sh"); r != "no access" {
		t.Fatal(r)
	}
}

func TestTermSessClosePastAndReopen(t *testing.T) {
	tssSetup(t)
	s := tssOpenT(t, "sh")
	tssAttach(42, s)
	dir := s.info().cwd
	tssRunT(t, s, "echo one")
	tssRunT(t, s, "echo two")
	tssClose(s, "user", 0)
	tssMu.Lock()
	n, att, pasts := len(tssOpen), len(tssAttached), append([]tssPast(nil), tssPasts...)
	tssMu.Unlock()
	if n != 0 || att != 0 || len(pasts) != 1 {
		t.Fatal(n, att, pasts)
	}
	p := pasts[0]
	if p.Cwd != dir || len(p.Cmds) != 2 || !strings.Contains(p.Out, "one") {
		t.Fatalf("%+v", p)
	}
	if m, _ := s.sendLine("echo x"); m != tssFail {
		t.Fatal("closed session accepted input")
	}
	var st tssStore
	if !stateGet("term", &st) || len(st.Past) == 0 || len(st.Past[0].Cmds) != 0 || st.Past[0].Kind != "sh" {
		t.Fatalf("%+v", st)
	}
	if b, _ := json.Marshal(st); strings.Contains(string(b), "one\\n") || strings.Contains(string(b), `"Out"`) {
		t.Fatal("output persisted: " + string(b))
	}
	if txt, _ := tssPastView(strconv64(p.ID)); !strings.Contains(txt, "one") {
		t.Fatal(txt)
	}
	handMu.Lock()
	r := tssButton(42, "R:"+strconv64(p.ID))
	handMu.Unlock()
	if !strings.Contains(r, "opened") {
		t.Fatal(r)
	}
	tssWait(t, "replayed", func() bool {
		l := tssList()
		return len(l) == 1 && strings.Contains(tssOut(l[0]), "two\n") && !l[0].info().running
	})
}

func strconv64(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestTermSessShellExitClosesSession(t *testing.T) {
	f := tssSetup(t)
	s := tssOpenT(t, "sh")
	tssAttach(42, s)
	s.sendLine("exit 3")
	tssWait(t, "closed", func() bool { tssMu.Lock(); defer tssMu.Unlock(); return len(tssOpen) == 0 })
	tssWait(t, "notice", func() bool { return strings.Contains(tssTexts(f), "exited (code 3)") })
	if termSessIntercept(42, "echo x") {
		t.Fatal("chat still attached to a dead session")
	}
}

func TestTermSessLimitAndIdle(t *testing.T) {
	f := tssSetup(t)
	for i := 0; i < tssMaxSess; i++ {
		if r := termSessOpen(42, "sh"); !strings.Contains(r, "opened") {
			t.Fatal(i, r)
		}
	}
	if r := termSessOpen(42, "sh"); !strings.Contains(r, "maximum") {
		t.Fatal(r)
	}
	if r := termSessOpen(42, "cmd"); strings.Contains(r, "opened") {
		t.Fatal("cmd must not exist off Windows: " + r)
	}
	termSessCleanup()
	tssIdleT = 300 * time.Millisecond
	termSessOpen(42, "sh")
	tssWait(t, "idle close", func() bool { tssMu.Lock(); defer tssMu.Unlock(); return len(tssOpen) == 0 })
	tssWait(t, "idle notice", func() bool { return strings.Contains(tssTexts(f), "no activity") })
}

func TestTermSessPython(t *testing.T) {
	tssSetup(t)
	if _, _, _, err := tssSpawn("py"); err != nil {
		t.Skip("no python")
	}
	s := tssOpenT(t, "py")
	if out := tssRunT(t, s, "1+1"); !strings.Contains(out, "2\n") {
		t.Fatalf("%q", out)
	}
	tssRunT(t, s, "x = 5")
	if out := tssRunT(t, s, "print(x*2)"); !strings.Contains(out, "10\n") {
		t.Fatalf("%q", out)
	}
	if out := tssRunT(t, s, "def f():\n    return 'мир'\nprint(f())"); !strings.Contains(out, "мир\n") {
		t.Fatalf("%q", out)
	}
	if out := tssRunT(t, s, "1/0"); !strings.Contains(out, "ZeroDivisionError") || strings.Contains(out, "__rt_run") {
		t.Fatalf("%q", out)
	}
}

func TestTermSessScreens(t *testing.T) {
	tssSetup(t)
	handMu.Lock()
	panelChat = 42
	handMu.Unlock()
	defer func() { handMu.Lock(); panelChat = 0; handMu.Unlock() }()
	a, b := tssOpenT(t, "sh"), tssOpenT(t, "py")
	tssAttach(42, a)
	long := strings.Repeat("очень-длинная-команда ", 10)
	tssRunT(t, a, "echo "+long)
	tssClose(b, "user", 0)
	tssMu.Lock()
	tssPasts = append(tssPasts, tssPast{ID: 1733300000000, Kind: "sh", Name: "sh #9", Cwd: `C:\Users\очень\длинный\путь\к\папке`, Cmds: []string{long, "ls"}})
	tssMu.Unlock()
	id := strconv64(a.startedMs)
	screens := []string{"", "p", "v:" + strconv64(1733300000000), "v:" + strconv64(tssPasts[0].ID), "h:" + strconv.Itoa(a.id), "c:" + strconv.Itoa(a.id)}
	for _, arg := range screens {
		txt, rows := tssScreen(arg)
		if txt == "" || utf8.RuneCountInString(txt) > 4000 {
			t.Fatalf("%q: %d runes", arg, utf8.RuneCountInString(txt))
		}
		for _, row := range rows {
			for _, bt := range row {
				if len(bt["callback_data"]) > 64 {
					t.Fatalf("%q: callback %q is %d bytes", arg, bt["callback_data"], len(bt["callback_data"]))
				}
				if len(row) > 1 && utf8.RuneCountInString(bt["text"]) > 12 {
					t.Fatalf("%q: label %q too wide for a shared row", arg, bt["text"])
				}
				if utf8.RuneCountInString(bt["text"]) > 32 {
					t.Fatalf("%q: label %q > 32", arg, bt["text"])
				}
			}
		}
	}
	_ = id
	txt, rows := tssScreen("")
	if !strings.Contains(txt, "🕹") || len(rows) < 4 {
		t.Fatal(txt, rows)
	}
	if r := tssButton(42, "h:"+strconv.Itoa(a.id)); r != "" {
		t.Fatal(r)
	}
	if r := tssButton(42, "q:"+strconv.Itoa(a.id)+":"+tssHash(a.hist[0])); r != "starting" {
		t.Fatal(r)
	}
	tssWait(t, "rerun done", func() bool { return !a.info().running })
}

func TestTermSessStartWhileClosing(t *testing.T) {
	tssSetup(t)
	s := tssOpenT(t, "sh")
	s.mu.Lock()
	s.closing = true
	old := s.p
	s.p = nil
	s.mu.Unlock()
	old.kill()
	if err := s.startProc(t.TempDir()); err == nil {
		t.Fatal("startProc on a closing session must refuse")
	}
	s.mu.Lock()
	p := s.p
	s.mu.Unlock()
	if p != nil {
		p.kill()
		t.Fatal("a new shell stayed in a closed session")
	}
}

func TestTssPastPersistsNoCommands(t *testing.T) {
	j, _ := json.Marshal(tssPast{ID: 1, Kind: "ps", Name: "n", Cwd: "C:\\", Cmds: []string{"net user bob hunter2 /add"}, Out: "x"})
	if strings.Contains(string(j), "hunter2") || strings.Contains(string(j), `"x"`) {
		t.Fatalf("command text or output reached the state file: %s", j)
	}
}

func TestTssWrapCmdMarkerOwnLine(t *testing.T) {
	got := tssWrap("cmd", "n1", "dir\nrem done")
	ls := strings.Split(strings.TrimSuffix(got, tssNL), tssNL)
	if len(ls) != 3 || ls[1] != "rem done" || !strings.HasPrefix(ls[2], "call echo __RT_n1 ") {
		t.Fatalf("marker not on its own line: %q", got)
	}
}

func TestTssWrapCmdMarkerSameLine(t *testing.T) {
	got := tssWrap("cmd", "n1", "pause")
	if strings.Count(got, tssNL) != 1 || !strings.HasPrefix(got, "pause & call echo __RT_n1 ") {
		t.Fatalf("marker not on the same line: %q", got)
	}
}

func TestTssCmdSwallows(t *testing.T) {
	for l, want := range map[string]bool{"rem done": true, ":: note": true, "dir & rem note": true, "dir &": true, "dir |": true,
		"dir": false, "pause": false, "set /p x=name? ": false, "echo remember": false} {
		if got := tssCmdSwallows(l); got != want {
			t.Errorf("%q: %v", l, got)
		}
	}
}

func TestTssCmdSwallowsWholeLineComment(t *testing.T) {
	for _, l := range []string{"rem a & b", ":: x & y"} {
		if !tssCmdSwallows(l) {
			t.Error(l)
		}
	}
}

package main

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func chkLint(t *testing.T, name, text string, rows kbRows) {
	t.Helper()
	for _, r := range rows {
		for _, b := range r {
			if d := b["callback_data"]; len(d) > 50 || d == "" {
				t.Errorf("%s: callback %q (%d bytes)", name, d, len(d))
			}
			if len(r) > 1 && utf8.RuneCountInString(b["text"]) > 12 {
				t.Errorf("%s: label %q in a shared row", name, b["text"])
			}
		}
	}
	for _, seg := range strings.Split(text, "<pre>")[1:] {
		for _, l := range strings.Split(strings.SplitN(seg, "</pre>", 2)[0], "\n") {
			if utf8.RuneCountInString(l) > 32 {
				t.Errorf("%s: pre line %q too long", name, l)
			}
		}
	}
	if utf8.RuneCountInString(text) > 3500 {
		t.Errorf("%s: text too long", name)
	}
}

func chkUISetup(t *testing.T) {
	chkSetup(t)
	handMu.Lock()
	*ckWz() = ckWizard{}
	handMu.Unlock()
	ckMetricsFn = func() []Metric {
		return []Metric{{Key: "disk.C.free", Value: 50 << 30}, {Key: "disk.C.total", Value: 100 << 30}, {Key: "disk.D.free", Value: 5 << 30}, {Key: "disk.D.total", Value: 100 << 30}, {Key: "cpu", Value: 10}}
	}
	var svcs []tkSvc
	for i := 0; i < 12; i++ {
		svcs = append(svcs, tkSvc{Name: fmt.Sprintf("Svc%02d", i), Display: fmt.Sprintf("Service number %02d", i), State: 4})
	}
	ckSvcsFn = func() []tkSvc { return svcs }
	ckProcsFn = func() []ProcInfo {
		return []ProcInfo{{PID: 1, Name: "chrome.exe"}, {PID: 2, Name: "chrome.exe"}, {PID: 3, Name: "notepad.exe"}}
	}
}

func TestChkScreensLint(t *testing.T) {
	chkUISetup(t)
	for _, k := range []string{"cpu", "svc", "disk", "http", "reboot"} {
		c := ckDefault(k)
		c.Target = "Spooler"
		ckAdd(c)
	}
	ckMu.Lock()
	for i := range ck.Checks {
		ck.Checks[i].Fails = 1
	}
	ckMu.Unlock()
	chkFeed("c100", 0, ckCrit, "CPU load at 99%")
	chkFeed("c101", 0, 0, "")
	for i := 0; i < 60; i++ {
		chkFeed("c101", i, 0, "")
	}
	for _, arg := range []string{"", "l:0", "l:5", "c:c100", "c:c101", "c:nope", "e:c100", "e:c101", "o:c100:sev", "o:c100:int", "o:c100:fails", "o:c100:rem",
		"o:c100:thr", "o:c100:crit", "o:c100:act", "o:c102:act", "o:c102:thr", "n", "w", "w:s", "g"} {
		text, rows := ckScreen(arg)
		if text == "" || len(rows) == 0 {
			t.Fatalf("empty screen %q", arg)
		}
		chkLint(t, "ck:"+arg, text, rows)
	}
	text, _ := ckScreen("c:c101")
	if !strings.Contains(text, "24h ") || !strings.Contains(text, "Uptime: 24h 100%") || !strings.Contains(text, "🟢🟢") {
		t.Fatal(text)
	}
	list, rows := ckScreen("")
	if i, j := strings.Index(list, "🔴"), strings.Index(list, "🟢"); i < 0 || j < 0 {
		t.Fatal(list)
	}
	if !strings.Contains(rows[1][0]["text"], "🔴") {
		t.Fatalf("the critical check must be first: %v", rows[1])
	}
	if card, _ := ckScreen("c:c100"); !strings.Contains(card, "CPU load") {
		t.Fatal(card)
	}
}

func TestChkListPaginationAndPause(t *testing.T) {
	chkUISetup(t)
	for i := 0; i < 8; i++ {
		c := ckDefault("reboot")
		ckAdd(c)
	}
	_, rows := ckList(0)
	pager := false
	for _, r := range rows {
		if len(r) == 3 && r[1]["text"] == "1/2" {
			pager = true
		}
	}
	if !pager {
		t.Fatal("8 checks need 2 pages")
	}
	if toast, _, _ := ckAct("gp"); !strings.Contains(toast, "paused") {
		t.Fatal(toast)
	}
	if txt, _ := ckList(0); !strings.Contains(txt, "paused") {
		t.Fatal("global pause banner")
	}
	ckAct("gp")
	if toast, next, _ := ckAct("pa:c100"); toast != "paused" || next != "ck:c:c100" {
		t.Fatal(toast, next)
	}
	if ckIcon(ck.Checks[0], ckRTOf("c100")) != "⏸" {
		t.Fatal("paused icon")
	}
	if toast, _, _ := ckAct("pa:zzz"); toast != "check deleted" {
		t.Fatal(toast)
	}
}

func chkWalk(t *testing.T, tpl string, typed map[int]string) Check {
	t.Helper()
	*ckWz() = ckWizard{}
	if _, next, _ := ckAct("wt:" + tpl); next != "ck:w" {
		t.Fatal(tpl)
	}
	for guard := 0; guard < 8; guard++ {
		steps := ckSteps(tpl)
		if ckWz().step >= len(steps) {
			break
		}
		text, rows := ckWizScreen("")
		chkLint(t, tpl, text, rows)
		pos, total := ckWizTotal()
		if !strings.Contains(text, fmt.Sprintf("Step %d of %d", pos, total)) || total < 1 || total > 5 {
			t.Fatalf("%s step header: %q", tpl, text)
		}
		step := ckWz().step
		if v, ok := typed[step]; ok {
			if m := ckWizApply(v); m != "" {
				t.Fatalf("%s step %d typed %q: %s", tpl, step, v, m)
			}
			continue
		}
		var data string
		for _, r := range rows {
			for _, b := range r {
				if strings.HasPrefix(b["callback_data"], "ck:wv:") && data == "" {
					data = b["callback_data"]
				}
				if strings.HasPrefix(b["callback_data"], "ck:wp:") && data == "" {
					data = b["callback_data"]
				}
			}
		}
		if data == "" {
			t.Fatalf("%s step %d has no preset button: %v", tpl, step, rows)
		}
		if toast, _, _ := ckAct(strings.TrimPrefix(data, "ck:")); toast != "" {
			t.Fatalf("%s step %d: %s", tpl, step, toast)
		}
	}
	text, rows := ckWizScreen("s")
	chkLint(t, tpl+" summary", text, rows)
	if len(rows) != 2 || rows[0][0]["callback_data"] != "ck:ws" || !strings.Contains(text, "What:") {
		t.Fatalf("%s summary: %s %v", tpl, text, rows)
	}
	return ckWz().draft
}

func TestChkWizardEveryTemplate(t *testing.T) {
	chkUISetup(t)
	for _, tpl := range ckTpls {
		typed := map[string]map[int]string{
			"site": {0: "example.com"}, "script": {1: "echo hi"}, "file": {0: "/tmp/x"},
		}[tpl.code]
		d := chkWalk(t, tpl.code, typed)
		if err := ckValidate(d); err != nil {
			t.Fatalf("%s: %v (%+v)", tpl.code, err, d)
		}
		if d.Kind != ckTplKind(tpl.code) && tpl.code != "ping" && tpl.code != "load" {
			t.Fatalf("%s kind %s", tpl.code, d.Kind)
		}
	}
	before := len(ck.Checks)
	toast, next, pop := ckAct("ws")
	if !strings.Contains(toast, "created") || next != "builder" || !pop || len(ck.Checks) != before+1 || ck.Checks[before].ID == "" {
		t.Fatalf("create: %q %q %v", toast, next, pop)
	}
	if ckWz().tpl != "" {
		t.Fatal("wizard must close")
	}
}

func TestChkWizardSteps(t *testing.T) {
	chkUISetup(t)
	ckAct("wt:disk")
	text, rows := ckWizScreen("")
	if !strings.Contains(text, "Step 1 of 3") || rows[0][0]["text"] != "C:" || rows[0][1]["text"] != "D:" {
		t.Fatalf("%s %v", text, rows)
	}
	ckAct("wv:D")
	ckAct("wv:20GB")
	if d := ckWz().draft; d.Target != "D" || d.Thr != 20 || d.Unit != "GB" {
		t.Fatalf("%+v", d)
	}
	if m := ckWizApply("abc"); m == "" {
		t.Fatal("bad severity must be refused")
	}
	ckAct("wb")
	if ckWz().step != 1 {
		t.Fatal(ckWz().step)
	}
	ckAct("wb")
	if _, next, pop := ckAct("wb"); next != "ck:n" || !pop {
		t.Fatal(next)
	}
	ckAct("wt:svc")
	text, rows = ckWizScreen("")
	if !strings.Contains(text, "Step 1 of 3") || len(ckWz().pick) != 12 || rows[0][0]["callback_data"] != "ck:wp:0" {
		t.Fatalf("%s %d", text, len(ckWz().pick))
	}
	chkLint(t, "picker", text, rows)
	ckAct("wpg:2")
	if _, rows = ckWizScreen(""); rows[0][0]["callback_data"] != "ck:wp:10" {
		t.Fatalf("page 3 starts at 10: %v", rows[0])
	}
	ckWz().filter, ckWz().pick, ckWz().page = "number 07", nil, 0
	if _, rows = ckWizScreen(""); len(ckWz().pick) != 1 {
		t.Fatalf("search: %d", len(ckWz().pick))
	}
	ckAct("wp:0")
	if ckWz().draft.Target != "Svc07" || ckWz().step != 1 {
		t.Fatalf("%+v step %d", ckWz().draft, ckWz().step)
	}
	if toast, _, _ := ckAct("wp:99"); !strings.Contains(toast, "the list changed") {
		t.Fatal(toast)
	}
	ckAct("wt:script")
	steps := ckSteps("script")
	if steps[2].need("bad") == "" || steps[2].need("code") != "" {
		t.Fatal("need")
	}
	if m := steps[2].set(&ckWz().draft, "bad|ERROR"); m != "" || ckWz().draft.Mode != "bad" || ckWz().draft.Text != "ERROR" {
		t.Fatalf("%s %+v", m, ckWz().draft)
	}
	ckAct("wt:ping")
	ckWizApply("192.168.1.1")
	if m := ckWizApply("3389"); m != "" || ckWz().draft.Kind != "tcp" || ckWz().draft.Num != 3389 {
		t.Fatalf("%s %+v", m, ckWz().draft)
	}
	if m := ckWizApply("999999"); m == "" {
		t.Fatal("port range")
	}
	ckAct("wt:site")
	if m := ckWizApply("not a url"); m == "" {
		t.Fatal("address must be validated")
	}
	ckAct("wt:file")
	ckWizApply("/tmp/x")
	if m := ckWizApply("size|abc"); m == "" {
		t.Fatal("size must be a number")
	}
	if m := ckWizApply("stale|24"); m != "" || ckWz().draft.Win != 24*60 || ckWz().draft.Mode != "stale" {
		t.Fatalf("%s %+v", m, ckWz().draft)
	}
	ckAct("wx")
	if ckWz().tpl != "" {
		t.Fatal("cancel clears the draft")
	}
}

func TestChkEditAndSetField(t *testing.T) {
	chkUISetup(t)
	c := ckDefault("cpu")
	id := ckAdd(c)
	for _, tc := range []struct{ f, v string }{{"sev", "3"}, {"int", "5m"}, {"int", "2"}, {"fails", "4"}, {"rem", "2h"}, {"rem", "0"}, {"thr", "80"}, {"crit", "95"}, {"name", "My CPU"}} {
		if toast, next, _ := ckAct("set:" + id + ":" + tc.f + ":" + tc.v); next == "" {
			t.Fatalf("%s=%s: %s", tc.f, tc.v, toast)
		}
	}
	got, _ := ckCopy(id)
	if got.Sev != 3 || got.Interval != 120 || got.Fails != 4 || got.Remind != 0 || got.Thr != 80 || got.Crit == nil || *got.Crit != 95 || got.Name != "My CPU" {
		t.Fatalf("%+v", got)
	}
	for _, bad := range []struct{ f, v string }{{"sev", "9"}, {"int", "1s"}, {"int", "48h"}, {"fails", "0"}, {"rem", "1m"}, {"thr", "500"}, {"crit", "70"}, {"cauto", "1"}} {
		if toast, next, _ := ckAct("set:" + id + ":" + bad.f + ":" + bad.v); next != "" || toast == "" {
			t.Fatalf("%s=%s must be refused", bad.f, bad.v)
		}
	}
	if toast, _, _ := ckAct("set:c999:sev:1"); toast != "check deleted" {
		t.Fatal(toast)
	}
	if _, next, pop := ckAct("set:" + id + ":shot:t"); next != "ck:o:"+id+":act" || pop {
		t.Fatal(next)
	}
	if g, _ := ckCopy(id); !g.Shot {
		t.Fatal("shot")
	}
	d := ckDefault("disk")
	if m := ckSetField(&d, "thr", "30 GB"); m != "" || d.Unit != "GB" || d.Thr != 30 {
		t.Fatalf("%s %+v", m, d)
	}
	if m := ckSetField(&d, "crit", "5%"); m == "" {
		t.Fatal("crit in other units")
	}
	if m := ckSetField(&d, "crit", "5GB"); m != "" {
		t.Fatal(m)
	}
	if !ckDelete(id) || ckDelete(id) {
		t.Fatal("delete once")
	}
	if text, _ := ckScreen("c:" + id); !strings.Contains(text, "Checks") {
		t.Fatal("a deleted card falls back to the list")
	}
}

func TestChkSnoozeButtonsAndRoles(t *testing.T) {
	chkUISetup(t)
	id := ckAdd(chkSvc())
	ckMu.Lock()
	ckFind(id).Fails = 1
	ckMu.Unlock()
	chkFeed(id, 0, ckWarn, "w")
	if toast, _, _ := ckAct("sn:" + id + ":m"); !strings.Contains(toast, "09:00") {
		t.Fatal(toast)
	}
	if len(alEdits) != 1 || !strings.Contains(alEdits[0], "🔕 quiet until 09:00") {
		t.Fatalf("%v", alEdits)
	}
	ckAct("ack:" + id)
	if !strings.Contains(alEdits[len(alEdits)-1], "✋ acknowledged") {
		t.Fatal(alEdits)
	}
	extraUsers = []int64{77, 78}
	userRoles[77], userRoles[78] = roleOperator, roleViewer
	defer func() { extraUsers = nil; delete(userRoles, 77); delete(userRoles, 78) }()
	for _, d := range []string{"ck:run:c1", "ck:set:c1:sev:3", "ck:del:c1", "ck:wt:disk", "ck:gp", "ck:fix:c1", "ck:reb:c1"} {
		if allowedButton(78, d) {
			t.Errorf("viewer must not press %s", d)
		}
		if !allowedButton(77, d) {
			t.Errorf("operator must press %s", d)
		}
	}
	for _, d := range []string{"p:ck", "p:ck:c:c1", "p:ck:l:1", "p:alerts"} {
		if !allowedButton(78, d) {
			t.Errorf("viewer may look: %s", d)
		}
	}
}

func TestChkRunNowPostsResult(t *testing.T) {
	chkUISetup(t)
	c := ckDefault("reboot")
	id := ckAdd(c)
	ckRebootFn = func() []string { return nil }
	defer func() { ckRebootFn = invPendingReboot }()
	got := make(chan string, 4)
	alSend = func(_ int64, h, _ string, _ bool, _ int64) int64 { got <- h; return 1 }
	if !ckRunNow(id, 5) {
		t.Fatal("must start")
	}
	select {
	case h := <-got:
		if !strings.Contains(h, "all OK") {
			t.Fatal(h)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no result message")
	}
	for i := 0; i < 300; i++ {
		ckMu.Lock()
		run := ckRTOf(id).running
		ckMu.Unlock()
		if !run {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCkSaveNoStaleOverwrite(t *testing.T) {
	chkSetup(t)
	var mu sync.Mutex
	var got []int
	entered, release := make(chan struct{}), make(chan struct{})
	first := true
	old := ckPut
	ckPut = func(k string, v any) {
		s, ok := v.(ckStore)
		if !ok {
			return
		}
		mu.Lock()
		f := first
		first = false
		mu.Unlock()
		if f {
			close(entered)
			<-release
		}
		mu.Lock()
		got = append(got, len(s.Checks))
		mu.Unlock()
	}
	t.Cleanup(func() { ckPut = old })
	done := make(chan struct{})
	go func() { ckSave(); close(done) }()
	<-entered
	added := make(chan struct{})
	go func() { ckAdd(ckDefault("cpu")); close(added) }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	<-done
	<-added
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[1] != 1 {
		t.Fatalf("order of entries: %v", got)
	}
}

func TestCkDropBy(t *testing.T) {
	chkUISetup(t)
	roleFixture(t)
	oldU := authUser
	t.Cleanup(func() { authUser = oldU })
	authUser = 11
	d := ckDefault("script")
	d.Target = "echo hi"
	ckWz().tpl, ckWz().draft = "script", d
	if toast, _, _ := ckAct("ws"); !strings.Contains(toast, "created") {
		t.Fatal(toast)
	}
	authUser = 1
	own := ckDefault("cpu")
	ownID := ckAdd(own)
	ckMu.Lock()
	opID := ck.Checks[0].ID
	by := ck.Checks[0].By
	ckMu.Unlock()
	if by != 11 {
		t.Fatalf("By=%d", by)
	}
	authUser = 11
	ckSetOn(ownID, "cmd", "calc")
	if n := ckDropBy(11); n != 2 {
		t.Fatalf("paused %d", n)
	}
	ckMu.Lock()
	p1, p2 := ckFind(opID).Paused, ckFind(ownID).Paused
	ckMu.Unlock()
	if !p1 || !p2 {
		t.Fatal("not paused")
	}
}

func TestCkWizardPerUserAndViewer(t *testing.T) {
	chkUISetup(t)
	roleFixture(t)
	oldU := authUser
	t.Cleanup(func() { authUser = oldU })
	authUser = 1
	ckAct("wt:disk")
	c := ckDefault("script")
	c.Target, c.Cmd = "secret-tool --x", "del-everything"
	id := ckAdd(c)
	authUser = 10
	if text, _ := ckScreen("w"); strings.Contains(text, "Step") {
		t.Fatalf("a guest sees the owner draft: %s", text)
	}
	for _, scr := range []string{"o:" + id + ":act", "c:" + id, "l", "e:" + id} {
		text, rows := ckScreen(scr)
		all := text + fmt.Sprint(rows)
		if strings.Contains(all, "del-everything") || strings.Contains(all, "secret-tool") {
			t.Errorf("%s: %s", scr, all)
		}
	}
	authUser = 1
	if text, _ := ckScreen("w"); !strings.Contains(text, "Step") {
		t.Fatalf("the owner draft is gone: %s", text)
	}
	if text, rows := ckScreen("o:" + id + ":act"); !strings.Contains(text+fmt.Sprint(rows), "del-everyt") {
		t.Fatal("the owner must see the command")
	}
}

func TestChkWizardEvlogAndSiteReset(t *testing.T) {
	ev := ckSteps("evlog")[1]
	c := Check{}
	if ev.set(&c, "lvl:2") != "" || c.Lvl != 2 || c.Num != 0 {
		t.Fatalf("preset is a level: %+v", c)
	}
	if ev.set(&c, "2") != "" || c.Num != 2 || c.Lvl != 3 {
		t.Fatalf("typed digits are an Event ID: %+v", c)
	}
	if ev.set(&c, "0") == "" || ev.set(&c, "x") == "" {
		t.Fatal("bad Event ID accepted")
	}
	site := ckSteps("site")[1]
	c = Check{TLS: 14, Ms: 3000, Text: "x"}
	if site.set(&c, "up") != "" || c.TLS != 0 || c.Ms != 0 || c.Text != "" {
		t.Fatalf("a new answer keeps old extras: %+v", c)
	}
}

func TestCkNumRejectsNaN(t *testing.T) {
	for _, v := range []string{"NaN", "nan", "Inf", "-inf", "+Inf"} {
		if _, ok := ckNum(v); ok {
			t.Fatalf("%q accepted", v)
		}
	}
	if f, ok := ckNum("80,5"); !ok || f != 80.5 {
		t.Fatal(f, ok)
	}
}

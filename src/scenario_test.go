package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func scReset(t *testing.T, list ...Scenario) {
	t.Helper()
	sc.mu.Lock()
	sc.list, sc.runs = nil, nil
	sc.st, sc.hold = map[string]*scState{}, map[string]*scHold{}
	sc.mu.Unlock()
	for _, s := range list {
		if err := scValidate(&s); err != nil {
			t.Fatal(err)
		}
		s.Approved = scHash(s)
		sc.mu.Lock()
		sc.list = append(sc.list, &s)
		sc.mu.Unlock()
	}
}

func scMk(id, mode string, steps ...Step) Scenario {
	return Scenario{ID: id, Name: id, Enabled: true, Mode: mode, Steps: steps}
}

func scDelay(d string) Step { return scStep("delay", "for", d) }

func scRunCount() int {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return len(sc.runs)
}

func scWait(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if scRunCount() >= n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected %d runs, got %d", n, scRunCount())
}

func scStopAll() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for _, ss := range sc.st {
		for _, o := range ss.run {
			o.cancel()
		}
	}
}

func scAsync(id string) chan error {
	ch := make(chan error, 1)
	go func() { ch <- scenarioRun(id, OriginUser, nil) }()
	time.Sleep(100 * time.Millisecond)
	return ch
}

func scCapture(t *testing.T) *[]string {
	var mu sync.Mutex
	var got []string
	old := scNotify
	scNotify = func(s string) { mu.Lock(); got = append(got, s); mu.Unlock() }
	t.Cleanup(func() { scNotify = old })
	return &got
}

func TestScModes(t *testing.T) {
	fake(t)
	scReset(t, scMk("s", "single", scDelay("400ms")), scMk("r", "restart", scDelay("5s")), scMk("q", "queued", scDelay("250ms")))
	ch := scAsync("s")
	if err := scenarioRun("s", OriginUser, nil); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatal("single: the second run must be ignored:", err)
	}
	if err := <-ch; err != nil {
		t.Fatal(err)
	}

	ch = scAsync("r")
	go scenarioRun("r", OriginUser, nil)
	select {
	case err := <-ch:
		if err == nil {
			t.Fatal("restart: the old run must be cancelled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("restart: the old run was not cancelled")
	}
	time.Sleep(100 * time.Millisecond)
	scStopAll()
	time.Sleep(100 * time.Millisecond)
	if !strings.Contains(scenarioRuns(10), "cancelled") {
		t.Fatal(scenarioRuns(10))
	}

	start := time.Now()
	ch = scAsync("q")
	if err := scenarioRun("q", OriginUser, nil); err != nil {
		t.Fatal(err)
	}
	<-ch
	if time.Since(start) < 450*time.Millisecond {
		t.Fatal("queued: runs went in parallel", time.Since(start))
	}
}

func TestScStormTimeoutApproved(t *testing.T) {
	fake(t)
	got := scCapture(t)
	scReset(t, scMk("a", "restart", scDelay("5s")), func() Scenario { s := scMk("t", "single", scDelay("5s")); s.Timeout = "200ms"; return s }(), scMk("h", "single", scDelay("1ms")))

	ch := scAsync("a")
	for i := 0; i < 7; i++ {
		scenarioRun("a", OriginEvent, nil)
	}
	if sc.list[0].Enabled {
		t.Fatal("the storm did not turn the scenario off")
	}
	if len(*got) == 0 || !strings.Contains((*got)[len(*got)-1], "turned off") {
		t.Fatal(*got)
	}
	scStopAll()
	<-ch

	if err := scenarioRun("t", OriginUser, nil); err == nil || !strings.Contains(scenarioRuns(5), "timeout") {
		t.Fatal("timeout did not fire", err)
	}

	sc.mu.Lock()
	sc.list[2].Name = "tampered"
	sc.mu.Unlock()
	if err := scenarioRun("h", OriginUser, nil); err == nil || !strings.Contains((*got)[len(*got)-1], "changed") {
		t.Fatal("a changed scenario was started", err, *got)
	}
}

func TestScDepth(t *testing.T) {
	fake(t)
	call := func(id string) Step { return scStep("scenario", "id", id) }
	scReset(t, scMk("a", "single", call("b")), scMk("b", "single", call("c")), scMk("c", "single", call("d")), scMk("d", "single", call("e")), scMk("e", "single", scDelay("1ms")))
	if err := scenarioRun("c", OriginUser, nil); err != nil {
		t.Fatal("c→d→e (2 levels) must work:", err)
	}
	if err := scenarioRun("a", OriginUser, nil); err == nil || !strings.Contains(err.Error(), "nesting") {
		t.Fatal("a→b→c→d (3 levels) must be refused:", err)
	}
}

func TestScMetricAndEventTriggers(t *testing.T) {
	f := fake(t)
	scenariosStart()
	m := scMk("m", "single", scDelay("1ms"))
	m.Triggers = []Trigger{{Type: "metric", Metric: "cpu", Op: ">", Value: 90, For: "1m"}}
	e := scMk("e", "single", scStep("notify", "text", "usb={{event.exe}}"))
	e.Triggers = []Trigger{{Type: "event", Event: "usb.add", Match: map[string]string{"exe": "X"}}}
	scReset(t, m)
	t0 := time.Now()
	pub := func(dt time.Duration, v float64) {
		bus.Pub(Event{Topic: "metrics", At: t0.Add(dt), Data: map[string]any{"metrics": []Metric{{Key: "cpu", Value: v}}}})
		time.Sleep(30 * time.Millisecond)
	}
	pub(0, 95)
	pub(30*time.Second, 95)
	if scRunCount() != 0 {
		t.Fatal("fired before the hold time")
	}
	pub(61*time.Second, 95)
	scWait(t, 1)
	pub(90*time.Second, 95)
	pub(95*time.Second, 10)
	pub(100*time.Second, 95)
	pub(200*time.Second, 95)
	scWait(t, 2)
	time.Sleep(100 * time.Millisecond)
	if scRunCount() != 2 {
		t.Fatal("expected 2 runs, got", scRunCount())
	}

	scReset(t, e)
	for _, d := range []map[string]any{{"event": "usb.remove", "exe": "X"}, {"event": "usb.add", "exe": "Y"}, {"event": "usb.add", "exe": "X"}} {
		bus.Pub(Event{Topic: "pc", Data: d})
	}
	scWait(t, 1)
	time.Sleep(100 * time.Millisecond)
	if scRunCount() != 1 {
		t.Fatal("event: expected 1 run, got", scRunCount())
	}
	_, calls := f.snapshot()
	ok := false
	for _, c := range calls {
		ok = ok || strings.Contains(c.Get("text"), "usb=X")
	}
	if !ok {
		t.Fatal("the {{event.exe}} substitution did not work", calls)
	}
}

func TestScTick(t *testing.T) {
	fake(t)
	s := scMk("c", "single", scDelay("1ms"))
	s.Triggers = []Trigger{{Type: "schedule", Cron: "*/15 * * * *"}}
	scReset(t, s)
	base := time.Date(2025, 1, 1, 10, 7, 0, 0, time.Local)
	sc.last = base
	scTick(base.Add(5 * time.Minute))
	time.Sleep(50 * time.Millisecond)
	if scRunCount() != 0 {
		t.Fatal("too early")
	}
	scTick(base.Add(9 * time.Minute))
	scWait(t, 1)
}

func TestCond(t *testing.T) {
	vars := map[string]string{"event.exe": "Game.exe", "metric.cpu": "95"}
	scSetNow(func() time.Time { return time.Date(2025, 1, 1, 12, 0, 0, 0, time.Local) })
	defer scSetNow(time.Now)
	for _, k := range []struct {
		c    Cond
		want bool
	}{
		{Cond{L: "{{metric.cpu}}", Op: ">", R: "90"}, true},
		{Cond{L: "{{event.exe}}", Op: "contains", R: "game"}, true},
		{Cond{L: "{{time}}", Op: "between", R: "09:00-18:00"}, true},
		{Cond{L: "{{time}}", Op: "between", R: "22:00-06:00"}, false},
		{Cond{L: "{{event.exe}}", Op: "==", R: "other"}, false},
	} {
		if scEval(&k.c, vars) != k.want {
			t.Fatalf("%+v", k.c)
		}
	}
	n := Cond{L: "1", Op: "==", R: "2"}
	if !scEval(&Cond{Not: &n}, nil) || scEval(&Cond{Any: []Cond{n, n}}, nil) || !scEval(&Cond{All: []Cond{{L: "1", Op: "<", R: "2"}}}, nil) {
		t.Fatal("not/any/all")
	}
}

func TestCronNext(t *testing.T) {
	tm := func(s string) time.Time {
		x, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	for _, c := range []struct{ spec, after, want string }{
		{"*/15 * * * *", "2025-01-01 10:07", "2025-01-01 10:15"},
		{"*/15 * * * *", "2025-01-01 10:15", "2025-01-01 10:30"},
		{"0 9 * * 1-5", "2025-01-03 10:00", "2025-01-06 09:00"},
		{"0 12 * * 7", "2025-01-01 00:00", "2025-01-05 12:00"},
		{"0 0 29 2 *", "2025-01-01 00:00", "2028-02-29 00:00"},
		{"0 9-18/2 * * *", "2025-01-01 18:30", "2025-01-02 09:00"},
		{"30 8 1,15 * *", "2025-01-02 00:00", "2025-01-15 08:30"},
	} {
		s, err := cronParse(c.spec)
		if err != nil {
			t.Fatal(c.spec, err)
		}
		if got := s.Next(tm(c.after)); !got.Equal(tm(c.want)) {
			t.Fatal(c.spec, got, "want", c.want)
		}
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "*/0 * * * *", "a * * * *", "5-1 * * * *"} {
		if _, err := cronParse(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	if s, _ := cronParse("0 0 31 2 *"); !s.Next(tm("2025-01-01 00:00")).IsZero() {
		t.Fatal("impossible date")
	}
}

func TestCronDST(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tzdata")
	}
	s, _ := cronParse("30 2 * * *")
	got := s.Next(time.Date(2024, 3, 30, 12, 0, 0, 0, loc))
	if got.Day() != 31 || got.Hour() < 3 || got.Hour() > 4 || !got.After(time.Date(2024, 3, 31, 1, 0, 0, 0, loc)) {
		t.Fatal("spring:", got)
	}
	first := s.Next(time.Date(2024, 10, 26, 12, 0, 0, 0, loc))
	second := s.Next(first)
	if first.Day() != 27 || second.Day() != 28 {
		t.Fatal("autumn:", first, second)
	}
}

func TestHumanToCron(t *testing.T) {
	for in, want := range map[string]string{
		"9:00 по пн-пт":          "0 9 * * 1-5",
		"каждые 15м":             "*/15 * * * *",
		"каждые 2ч с 9 до 18":    "0 9-18/2 * * *",
		"каждый день в 23:30":    "30 23 * * *",
		"по сб,вс в 10:00":       "0 10 * * 6,0",
		"в 7:05 по сб-вс":        "5 7 * * 6-7",
		"every 30m from 9 to 17": "*/30 9-16 * * *",
		"5 4 * * *":              "5 4 * * *",
		"в 8 по будни":           "0 8 * * 1-5",
	} {
		if got, err := humanToCron(in); err != nil || got != want {
			t.Fatalf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "по пн", "каждые 90с", "в 25:00", "привет", "с 9 по 18"} {
		if _, err := humanToCron(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestDSL(t *testing.T) {
	s, err := parseDSL(`когда cpu>90 5м → уведомить "жарко"`)
	if err != nil || s.Triggers[0].Metric != "cpu" || s.Triggers[0].Op != ">" || s.Triggers[0].Value != 90 || s.Triggers[0].For != "5м" || s.Steps[0].Do != "notify" || s.Steps[0].Args["text"] != "жарко" {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = parseDSL(`когда событие usb.add -> notify text="USB"; screenshot`)
	if err != nil || s.Triggers[0].Event != "usb.add" || len(s.Steps) != 2 {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = parseDSL(`в 9:00 по пн-пт → volume 30; open https://example.org`)
	if err != nil || s.Triggers[0].Cron != "0 9 * * 1-5" || s.Steps[1].Args["target"] != "https://example.org" {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = parseDSL(`каждые 2ч с 9 до 18 → command /report`)
	if err != nil || s.Triggers[0].Cron != "0 9-18/2 * * *" || s.Steps[0].Args["text"] != "/report" {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = parseDSL(`когда батарея<20 если не зарядка → notify "заряди"`)
	if err != nil || s.Triggers[0].Metric != "battery" || s.If == nil || s.If.Not == nil || s.If.Not.L != "{{metric.battery.charging}}" {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = parseDSL(`when event net.down if (время 09:00-18:00 или cpu > 50) and not charging do пауза 5с`)
	if err != nil || s.Steps[0].Do != "delay" || len(s.If.All) != 2 || len(s.If.All[0].Any) != 2 {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"", "привет", "когда", "когда cpu 90 → notify x", "когда cpu>abc → notify x", "когда cpu>90", "когда cpu>90 →", `когда cpu>90 → notify "x`,
		"когда cpu>90 → нетакого 1", "в 25:00 → lock", "когда cpu>90 если → lock", "когда cpu>90 если (cpu>1 → lock", "когда cpu>90 xx → lock", "когда cpu>90 5м 6м → lock"} {
		if _, err := parseDSL(bad); err == nil || !strings.Contains(err.Error(), "position") && !strings.Contains(err.Error(), "no action") {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func FuzzParseDSL(f *testing.F) {
	for _, s := range []string{`когда cpu>90 5м → уведомить "жарко"`, `в 9:00 по пн-пт → volume 30; open https://x`, `каждые 2ч с 9 до 18 → command /r`,
		`когда батарея<20 если не зарядка → notify "z"`, `when event usb.add if (a or b) and not c do lock`, "→", "((", `"`, "каждые 99999999999999999999ч"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		parseDSL(s)
		humanToCron(s)
		if c, err := cronParse(s); err == nil {
			c.Next(time.Now())
		}
	})
}

func TestImportExport(t *testing.T) {
	fake(t)
	oldA := actor
	actor = 0
	t.Cleanup(func() { actor = oldA })
	a, b := scMk("a", "single", scDelay("1s")), scMk("b", "queued", scStep("notify", "text", "x"))
	b.Triggers = []Trigger{{Type: "schedule", Cron: "0 9 * * *"}}
	b.If = &Cond{L: "{{time}}", Op: "between", R: "09:00-18:00"}
	scReset(t, a, b)
	data, err := scenarioExport()
	if err != nil {
		t.Fatal(err)
	}
	scReset(t)
	if n, err := scenarioImport(data); err != nil || n != 2 || len(sc.list) != 2 {
		t.Fatal(n, err)
	}
	for _, s := range sc.list {
		if s.Approved != "" {
			t.Fatal("an imported scenario must wait for the owner's approval")
		}
	}
	for _, s := range sc.list {
		if s.Enabled {
			t.Fatal("an imported scenario must be turned off")
		}
	}
	d2, _ := scenarioExport()
	data = []byte(strings.ReplaceAll(string(data), `"enabled": true`, `"enabled": false`))
	if string(d2) != string(data) {
		t.Fatal("a round trip changed the data")
	}
	bad := strings.Replace(string(data), `"enabled"`, `"hacked": 1, "enabled"`, 1)
	if _, err := scenarioImport([]byte(bad)); err == nil {
		t.Fatal("an unknown field was accepted")
	}
	if _, err := scenarioImport([]byte(`[{"id":"z","steps":[{"do":"nope"}]}]`)); err == nil {
		t.Fatal("an unknown action was accepted")
	}
	if _, err := scenarioImport([]byte(strings.Repeat(" ", 1<<20+1))); err == nil {
		t.Fatal("a large file was accepted")
	}
}

func TestTemplatesAndCmd(t *testing.T) {
	f := fake(t)
	tpl := scTemplates()
	if len(tpl) != 10 {
		t.Fatal(len(tpl))
	}
	seen := map[string]bool{}
	for _, s := range tpl {
		if seen[s.ID] {
			t.Fatal("duplicate", s.ID)
		}
		seen[s.ID] = true
		if err := scValidate(&s); err != nil {
			t.Fatal(s.ID, err)
		}
	}
	scReset(t)
	handMu.Lock()
	scenarioCmd(42, `add когда событие usb.add → notify text="USB"`)
	scenarioCmd(42, "use game")
	scenarioCmd(42, "list")
	scenarioCmd(42, "off s1")
	handMu.Unlock()
	if len(sc.list) != 2 || sc.list[0].Enabled || sc.list[0].Approved != scHash(*sc.list[0]) {
		t.Fatalf("%d", len(sc.list))
	}
	_, calls := f.snapshot()
	found := false
	for _, c := range calls {
		found = found || strings.Contains(c.Get("reply_markup"), "sc:run:s1") && strings.Contains(c.Get("reply_markup"), "sc:del:game")
	}
	if !found {
		t.Fatal("no buttons in list", calls)
	}
}

func TestScExpandStrayBraces(t *testing.T) {
	if got := scExpand("}} {{time}} }} {{x}}", map[string]string{"time": "T", "x": "X"}); got != "}} T }} X" {
		t.Fatal(got)
	}
	if !scUsesEventVars("}} {{text}}") {
		t.Fatal("a stray }} must not hide {{text}}")
	}
	if _, err := parseHumanDuration("3650d2562047h"); err == nil {
		t.Fatal("overflow must be rejected")
	}
}

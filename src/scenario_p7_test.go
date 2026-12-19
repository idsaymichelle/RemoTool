package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func scCapAction(t *testing.T, id string, danger bool) *[]map[string]string {
	var got []map[string]string
	var n atomic.Int32
	actions[id] = &Action{ID: id, Danger: danger, Params: []Param{{Name: "x", Type: "string", Title: "x"}},
		Run: func(_ context.Context, _ int64, a map[string]string) (string, error) {
			got = append(got, a)
			n.Add(1)
			return "", nil
		}}
	t.Cleanup(func() { delete(actions, id) })
	return &got
}

func TestScImportDisabledAndTemplates(t *testing.T) {
	fake(t)
	scReset(t)
	data := `[{"id":"i1","name":"x","enabled":true,"trusted":true,"steps":[{"do":"lock"}]}]`
	handMu.Lock()
	n, err := scenarioImport([]byte(data))
	handMu.Unlock()
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	s := sc.list[0]
	if s.Enabled || s.Trusted || s.Approved != "" {
		t.Fatalf("import: %+v", s)
	}
	if err := scRun(context.Background(), "i1", OriginButton, nil, 0); err == nil {
		t.Fatal("an imported scenario must not run before the owner turns it on")
	}
	if err := scSetEnabled("i1", true); err != nil || !sc.list[0].Enabled {
		t.Fatal(err)
	}
	for _, tpl := range scTemplates() {
		if tpl.Enabled {
			t.Fatal("template is enabled by default:", tpl.ID)
		}
	}
}

func TestScNoEventTextInDangerSteps(t *testing.T) {
	fake(t)
	got := scCapAction(t, "t_d", true)
	ok := scCapAction(t, "t_ok", false)
	s := Scenario{ID: "d", Name: "d", Mode: "single", Steps: []Step{{Do: "open", Args: map[string]string{"target": "{{event.title}}"}}}}
	if err := scValidate(&s); err == nil {
		t.Fatal("{{event.*}} in a dangerous step must be rejected on save")
	}
	confirmFn = func(int64, string, time.Duration) bool { return true }
	defer func() { confirmFn = confirmWait }()
	run := Scenario{Schema: 1, ID: "r", Name: "r", Enabled: true, Mode: "single", Trusted: true, Timeout: "1m",
		Steps: []Step{{Do: "t_d", Args: map[string]string{"x": "a{{text}}b{{event.title}}c{{metric}}"}}, {Do: "t_ok", Args: map[string]string{"x": "{{text}}"}}}}
	run.Approved = scHash(run)
	scReset(t)
	sc.mu.Lock()
	sc.list = append(sc.list, &run)
	sc.mu.Unlock()
	vars := map[string]string{"text": "EVIL", "event.title": "EVIL", "metric": "7"}
	if err := scenarioRun("r", OriginEvent, vars); err != nil {
		t.Fatal(err)
	}
	if (*got)[0]["x"] != "abc7" || (*ok)[0]["x"] != "EVIL" {
		t.Fatalf("danger=%v safe=%v", *got, *ok)
	}
}

func TestCommandStepAllowlist(t *testing.T) {
	for _, c := range []string{"/fav run x", "/again 0", "/sc run x", "/rm a", "/set x", "/admin", "/kill 1", "print(1)", "report", "/cd C:\\", "/FAV run a", "/fav@bot run a"} {
		if commandStepAllowed(c) == nil {
			t.Fatal("allowed:", c)
		}
	}
	for _, c := range []string{"/report", "/status", "/screen", "/vol 30", "/report@MyBot", "/REPORT"} {
		if err := commandStepAllowed(c); err != nil {
			t.Fatal(c, err)
		}
	}
	handMu.Lock()
	if inStepCmd {
		t.Fatal("the step flag got stuck")
	}
	handMu.Unlock()
}

func TestScEventExactAndMatch(t *testing.T) {
	for _, ev := range []string{"", "usb", "nope.x"} {
		s := Scenario{ID: "e", Mode: "single", Steps: []Step{scStep("lock")}, Triggers: []Trigger{{Type: "event", Event: ev}}}
		if scValidate(&s) == nil {
			t.Fatalf("event %q accepted", ev)
		}
	}
	fake(t)
	e := scMk("e", "single", scDelay("1ms"))
	e.Triggers = []Trigger{{Type: "event", Event: "usb.add"}}
	w := scMk("w", "single", scDelay("1ms"))
	w.Triggers = []Trigger{{Type: "event", Event: "window.focus", Match: map[string]string{"title~": "youtube"}}}
	scReset(t, e, w)
	for _, d := range []map[string]any{{"event": "usb.remove"}, {"event": "window.focus", "title": "Docs"},
		{"event": "window.focus", "title": "Cats - YouTube"}} {
		scOnEvent(Event{Topic: "pc", Text: "usb.add", Data: d})
	}
	time.Sleep(200 * time.Millisecond)
	if scRunCount() != 1 {
		t.Fatal("expected 1 run (window only), got", scRunCount())
	}
	if !scMatchVal("dir", map[string]string{"event.dir": `C:\Dl\`}, `c:\dl`) {
		t.Fatal("folders: a trailing slash must not matter")
	}
}

func TestScCatchupAndClock(t *testing.T) {
	c, _ := cronParse("30 23 * * *")
	loc := time.UTC
	last := time.Date(2025, 1, 1, 23, 0, 0, 0, loc)
	morning := time.Date(2025, 1, 2, 8, 0, 0, 0, loc)
	for _, k := range []struct {
		catch string
		now   time.Time
		want  bool
	}{
		{"", time.Date(2025, 1, 1, 23, 31, 0, 0, loc), true},
		{"", time.Date(2025, 1, 1, 23, 40, 0, 0, loc), true},
		{"", morning, false},
		{"run", morning, true},
		{"skip", morning, false},
		{"skip", time.Date(2025, 1, 1, 23, 30, 30, 0, loc), true},
		{"9h", morning, true},
		{"", time.Date(2025, 1, 1, 23, 10, 0, 0, loc), false},
	} {
		if got := scDue(c, Trigger{Type: "schedule", Cron: "30 23 * * *", Catchup: k.catch}, last, k.now); got != k.want {
			t.Fatalf("%q %v: %v", k.catch, k.now, got)
		}
	}
	if !scDue(c, Trigger{Type: "schedule"}, last, time.Date(2025, 1, 3, 23, 35, 0, 0, loc)) {
		t.Fatal("the last miss must decide")
	}
	if _, _, err := scCatchup("bogus"); err == nil {
		t.Fatal("a bad value was accepted")
	}

	fake(t)
	s := scMk("c", "single", scDelay("1ms"))
	s.Triggers = []Trigger{{Type: "schedule", Cron: "*/15 * * * *"}}
	scReset(t, s)
	base := time.Date(2025, 1, 1, 10, 0, 0, 0, time.Local)
	sc.last = base
	scTick(base.Add(-3 * time.Hour))
	time.Sleep(50 * time.Millisecond)
	if scRunCount() != 0 || !sc.last.Equal(base.Add(-3*time.Hour)) {
		t.Fatal("clock rollback:", scRunCount(), sc.last)
	}
	scTick(base.Add(-3*time.Hour + 20*time.Minute))
	scWait(t, 1)
}

func scCountDue(spec string, from, to time.Time) int {
	c, _ := cronParse(spec)
	n := 0
	for last := from; last.Before(to); last = last.Add(time.Minute) {
		if scDue(c, Trigger{Type: "schedule", Catchup: "skip"}, last, last.Add(time.Minute)) {
			n++
		}
	}
	return n
}

func TestScDST(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tzdata")
	}
	at := func(m time.Month, d, h int) time.Time { return time.Date(2024, m, d, h, 0, 0, 0, loc) }
	if n := scCountDue("30 2 * * *", at(3, 31, 0), at(4, 1, 0)); n != 1 {
		t.Fatal("spring 02:30:", n)
	}
	if n := scCountDue("30 2 * * *", at(10, 27, 0), at(10, 28, 0)); n != 1 {
		t.Fatal("autumn 02:30:", n)
	}
	if n := scCountDue("0 * * * *", at(10, 27, 0), at(10, 28, 0)); n < 24 || n > 25 {
		t.Fatal("autumn every hour:", n)
	}
	if n := scCountDue("0 9 * * *", at(3, 30, 0), at(4, 2, 0)); n != 3 {
		t.Fatal("09:00 across a clock change:", n)
	}
}

func TestScTimerDelay(t *testing.T) {
	scReset(t)
	now := time.Date(2025, 1, 1, 10, 7, 30, 0, time.Local)
	if d := scNextDelay(now); d != scIdleCap {
		t.Fatal("no schedules: only the ceiling:", d)
	}
	off := scMk("o", "single", scDelay("1ms"))
	off.Enabled = false
	off.Triggers = []Trigger{{Type: "schedule", Cron: "*/15 * * * *"}}
	scReset(t, off)
	if d := scNextDelay(now); d != scIdleCap {
		t.Fatal("a turned-off scenario must not wake:", d)
	}
	on := scMk("n", "single", scDelay("1ms"))
	on.Triggers = off.Triggers
	scReset(t, on)
	if d := scNextDelay(now); d < 7*time.Minute || d > 8*time.Minute {
		t.Fatal("until 10:15:", d)
	}
	far := scMk("f", "single", scDelay("1ms"))
	far.Triggers = []Trigger{{Type: "schedule", Cron: "0 4 1 1 *"}}
	scReset(t, far)
	if d := scNextDelay(now); d != scIdleCap {
		t.Fatal("ceiling:", d)
	}
}

func TestScOffDelCancelsAndCleans(t *testing.T) {
	fake(t)
	s := scMk("a", "single", scDelay("30s"))
	s.Triggers = []Trigger{{Type: "metric", Metric: "cpu", Op: ">", Value: 1}}
	scReset(t, s)
	ch := scAsync("a")
	sc.hold["a#0"] = &scHold{fired: true}
	if err := scSetEnabled("a", false); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ch:
		if err == nil {
			t.Fatal("cancellation expected")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("/sc off did not stop the run")
	}
	if len(sc.hold) != 0 {
		t.Fatal("hold not reset")
	}
	sc.hold["a#0"] = &scHold{fired: true}
	scSetEnabled("a", true)
	if len(sc.hold) != 0 {
		t.Fatal("hold not reset on enable")
	}
	ch = scAsync("a")
	if err := scDel("a"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("/sc del did not stop the run")
	}
	if sc.st["a"] != nil || len(sc.list) != 0 {
		t.Fatal("state not cleared")
	}
}

func TestScIfFalseRecordedAndLimited(t *testing.T) {
	fake(t)
	s := scMk("i", "single", scDelay("1ms"))
	s.If = &Cond{L: "1", Op: "==", R: "2"}
	scReset(t, s)
	if err := scenarioRun("i", OriginUser, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scenarioRuns(5), "skipped") {
		t.Fatal("If=false not recorded:", scenarioRuns(5))
	}
	for i := 0; i < scRunsKeep+10; i++ {
		scRecord(scRunRec{ID: "x", Status: "ok", Log: make([]string, 20)})
	}
	if scRunCount() != scRunsKeep {
		t.Fatal("history not limited:", scRunCount())
	}
}

func TestScDryRun(t *testing.T) {
	fake(t)
	got := scCapAction(t, "t_d", true)
	scCapAction(t, "t_ok", false)
	s := scMk("d", "single", Step{Do: "t_d", Args: map[string]string{"x": "m={{metric.cpu}}"}}, Step{Do: "t_ok", Args: map[string]string{"x": "{{text}}"}})
	s.If = &Cond{L: "1", Op: "==", R: "1"}
	scReset(t, s)
	out := scDryRun("d")
	if len(*got) != 0 || scRunCount() != 0 {
		t.Fatal("a dry run starts nothing")
	}
	for _, w := range []string{"nothing is started", "met", "1.", "2.", "waits for your"} {
		if !strings.Contains(out, w) {
			t.Fatalf("no %q in %q", w, out)
		}
	}
	if !strings.Contains(out, "&lt;text&gt;") {
		t.Fatal("a safe step must show a substitution example:", out)
	}
	if scDryRun("zz") != "no such scenario" {
		t.Fatal()
	}
}

func TestScDepthRaceFree(t *testing.T) {
	fake(t)
	scReset(t, scMk("a", "parallel", scStep("scenario", "id", "b")), scMk("b", "parallel", scDelay("1ms")))
	done := make(chan error, 8)
	for i := 0; i < 3; i++ {
		go func() { done <- scenarioRun("a", OriginUser, nil) }()
	}
	for i := 0; i < 3; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestScNestedInheritsOrigin(t *testing.T) {
	fake(t)
	b := scMk("b", "parallel", scDelay("1ms"))
	b.Enabled = false
	scReset(t, scMk("a", "parallel", scStep("scenario", "id", "b")), b)
	if err := scenarioRun("a", OriginUser, nil); err != nil {
		t.Fatal("manual run of a with b turned off:", err)
	}
	if err := scenarioRun("a", OriginSchedule, nil); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatal("by schedule, a turned-off b must not run:", err)
	}
	sc.mu.Lock()
	sc.list[1].Enabled = true
	sc.list[1].Approved = scHash(*sc.list[1])
	sc.mu.Unlock()
	ctx := context.WithValue(context.Background(), scAutoKey{}, true)
	for i := 0; i < 8; i++ {
		if err := scRun(ctx, "b", OriginScenario, nil, 1); err != nil {
			t.Fatal(i, err)
		}
	}
	sc.mu.Lock()
	on := sc.list[1].Enabled
	sc.mu.Unlock()
	if !on {
		t.Fatal("nested calls were counted by the storm guard")
	}
}

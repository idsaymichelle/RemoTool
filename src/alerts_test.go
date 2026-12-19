package main

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type alSent struct {
	text, kb string
	silent   bool
	reply    int64
}

var (
	alSents []alSent
	alEdits []string
)

func TestAlertParseAdd(t *testing.T) {
	r, err := alParseAdd(strings.Fields("cpu > 85 crit 95 for 5m recover 70 repeat 30m quiet onrecover"))
	if err != nil || *r.Warn != 85 || *r.Crit != 95 || *r.Recover != 70 || r.For != "5m" || r.Repeat != "30m" {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err = alParseAdd(strings.Fields("battery < 20 crit 10")); err != nil || *r.Crit != 10 {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "cpu > x", "cpu = 5", "a*b*c > 1", "cpu > 85 crit 80", "cpu < 20 crit 30", "cpu > 85 recover 90", "cpu > 85 for", "cpu > 85 for 0", "cpu > 85 foo"} {
		if _, err := alParseAdd(strings.Fields(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestAlertRulesAllBecomeChecks(t *testing.T) {
	rs := append(oldAlertDefaults(),
		AlertRule{ID: "g", Metric: "gpu.temp", Op: ">", Warn: alF(80), Enabled: true},
		AlertRule{ID: "lo", Metric: "cpu", Op: "<", Warn: alF(5), Enabled: true},
		AlertRule{ID: "s", Metric: "cpu", Op: ">", Crit: alF(99), Enabled: true, Steps: []Step{{Do: "say"}}},
		AlertRule{ID: "x", Metric: "cpu", Op: ">", Enabled: true})
	cs, left := ckMigrate(rs)
	if len(cs) != 7 || len(left) != 1 || left[0].ID != "x" {
		t.Fatalf("%d checks, left %+v", len(cs), left)
	}
	if cs[0].Kind != "cpu" || cs[0].Recover == nil || *cs[0].Recover != 75 || ckBand(cs[0]) != 10 {
		t.Fatalf("default cpu keeps its kind and recovery band: %+v", cs[0])
	}
	g, lo, s := cs[4], cs[5], cs[6]
	if g.Kind != "metric" || g.Target != "gpu.temp" || g.Mode != ">" || lo.Kind != "metric" || lo.Mode != "<" {
		t.Fatalf("custom: %+v / %+v", g, lo)
	}
	if s.Kind != "metric" || len(s.Steps) != 1 || s.Sev != ckCrit {
		t.Fatalf("steps: %+v", s)
	}
	for _, c := range cs {
		if ckValidate(c) != nil {
			t.Fatalf("invalid %+v: %v", c, ckValidate(c))
		}
	}
}

func TestCkMetricKindWorstMatch(t *testing.T) {
	c := ckDefault("metric")
	c.Target, c.Mode, c.Thr = "disk.*.used%", ">", 90
	ms := []Metric{{"disk.C.used%", "%", 50}, {"disk.D.used%", "%", 95}, {"cpu", "%", 99}}
	old := ckMetricsFn
	defer func() { ckMetricsFn = old }()
	ckMetricsFn = func() []Metric { return ms }
	if r := ckEval(c, 0); r.Lvl == 0 || !strings.Contains(r.Why, "disk.D.used%") {
		t.Fatalf("worst disk: %+v", r)
	}
	c.Mode, c.Thr = "<", 60
	if r := ckEval(c, 0); r.Lvl == 0 || !strings.Contains(r.Why, "disk.C.used%") {
		t.Fatalf("lowest disk: %+v", r)
	}
	c.Target = "gpu.temp"
	if r := ckEval(c, 0); r.Lvl != -1 {
		t.Fatalf("missing metric must be unknown: %+v", r)
	}
}

func TestCkStepsOnCritOnce(t *testing.T) {
	c := ckDefault("metric")
	c.ID, c.Target, c.Mode, c.Thr, c.Sev, c.Fails, c.Steps = "c1", "cpu", ">", 90, ckCrit, 1, []Step{{Do: "say"}}
	chkSetup(t, c)
	var runs atomic.Int32
	old := ckRunStepsFn
	ckRunStepsFn = func([]Step) { runs.Add(1) }
	defer func() { ckRunStepsFn = old }()
	waitFor := func(t *testing.T, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if ok() {
				return
			}
		}
		t.Fatalf("steps ran %d times", runs.Load())
	}
	chkFeed("c1", 0, ckCrit, "CPU: 99%")
	waitFor(t, func() bool { return runs.Load() == 1 })
	for m := 1; m <= 30; m++ {
		chkFeed("c1", m, ckCrit, "CPU: 99%")
	}
	time.Sleep(50 * time.Millisecond)
	if runs.Load() != 1 {
		t.Fatalf("steps reran while staying critical: %d", runs.Load())
	}
	chkFeed("c1", 2, 0, "")
	chkFeed("c1", 3, 0, "")
	chkFeed("c1", 4, ckCrit, "CPU: 99%")
	time.Sleep(50 * time.Millisecond)
	if runs.Load() != 1 {
		t.Fatalf("steps ran %d times", runs.Load())
	}
	chkFeed("c1", 5, 0, "")
	chkFeed("c1", 6, 0, "")
	chkFeed("c1", 12, ckCrit, "CPU: 99%")
	waitFor(t, func() bool { return runs.Load() == 2 })
}

func TestAlertCmdAddMakesCheck(t *testing.T) {
	fake(t)
	chkSetup(t)
	alertCmd(1, "add gpu.temp > 80 crit 90")
	alertCmd(1, "add cpu > 85")
	ckMu.Lock()
	defer ckMu.Unlock()
	if len(ck.Checks) != 2 || ck.Checks[0].Kind != "metric" || ck.Checks[1].Kind != "cpu" {
		t.Fatalf("%+v", ck.Checks)
	}
}

func TestExportImportChecks(t *testing.T) {
	c1 := ckDefault("cpu")
	c1.ID = "c1"
	c2 := ckDefault("script")
	c2.ID, c2.Target, c2.Cmd, c2.CmdAuto = "c2", "echo hi", "shutdown /s", true
	data, _ := json.Marshal(rtExport{RemoTool: 1, Checks: []Check{c1, c2}})
	e, err := parseImport(data)
	if err != nil || len(e.Checks) != 2 {
		t.Fatal(err)
	}
	bad, _ := json.Marshal(rtExport{RemoTool: 1, Checks: []Check{{Kind: "nope"}}})
	if _, err := parseImport(bad); err == nil {
		t.Fatal("an unknown check kind was accepted")
	}
}

func TestCkUndeliveredAlertRetried(t *testing.T) {
	c := chkSvc()
	chkSetup(t, c)
	tries := 0
	alSend = func(_ int64, h, kb string, silent bool, reply int64) int64 {
		tries++
		if tries == 1 {
			return 0
		}
		alSents = append(alSents, alSent{h, kb, silent, reply})
		return 200
	}
	chkFeed("c1", 0, ckWarn, "down")
	chkFeed("c1", 1, ckWarn, "down")
	chkFeed("c1", 2, ckWarn, "down")
	if tries != 2 || len(alSents) != 1 {
		t.Fatalf("tries %d, delivered %d", tries, len(alSents))
	}
}

func TestCkMetricThresholdEdit(t *testing.T) {
	c := ckDefault("metric")
	c.Target, c.Mode, c.Thr = "gpu.temp", ">", 80
	if msg := ckSetThr(&c, "85"); msg != "" || c.Thr != 85 {
		t.Fatalf("thr: %q %v", msg, c.Thr)
	}
	low := ckDefault("metric")
	low.Target, low.Mode, low.Thr = "battery", "<", 20
	if msg := ckSetThr(&low, "abc"); msg == "" {
		t.Fatal("not a number accepted")
	}
}

func TestImportDedupeAndSanitize(t *testing.T) {
	chkSetup(t)
	a := ckDefault("cpu")
	if !ckAddNew(a) || ckAddNew(a) {
		t.Fatal("the same check was added twice")
	}
	s := ckDefault("script")
	s.Target, s.Cmd, s.CmdAuto = "x", "y", true
	ckSanitize(&s)
	if !s.Paused || s.CmdAuto {
		t.Fatalf("code check not paused: %+v", s)
	}
	raw, _ := json.Marshal(alStore{Rules: []AlertRule{{ID: "a", Metric: "cpu", Op: ">", Warn: alF(9), Enabled: true, Steps: []Step{{Do: "say"}}}, {ID: "b", Metric: "cpu", Op: ">", Warn: alF(9), Enabled: true}}})
	var out alStore
	json.Unmarshal(alDisableSteps(raw), &out)
	if out.Rules[0].Enabled || !out.Rules[1].Enabled {
		t.Fatalf("%+v", out.Rules)
	}
}

func TestCkThrEditDropsRecover(t *testing.T) {
	cs, _ := ckMigrate(alertDefaults()[:1])
	c := cs[0]
	if msg := ckSetThr(&c, "30"); msg != "" || c.Recover != nil || ckBand(c) != 5 {
		t.Fatalf("%q recover=%v band=%v", msg, c.Recover, ckBand(c))
	}
	if ckLevel(c, 10, true, ckWarn) != 0 {
		t.Fatal("10% CPU still holds a 30% alert")
	}
}

func TestAlParseAddRejectsNaNInf(t *testing.T) {
	for _, s := range []string{"cpu > nan", "cpu < inf", "cpu > 80 crit inf", "cpu > 80 recover NaN"} {
		if _, err := alParseAdd(strings.Fields(s)); err == nil {
			t.Fatal(s)
		}
	}
}

package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var chkClock = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func chkSetup(t *testing.T, cs ...Check) {
	t.Helper()
	oSend, oEdit, oMet, oSvcs, oProcs, oShell, oPing, oEvl, oReb, oAct, oShot, oTop := alSend, alEdit, ckMetricsFn, ckSvcsFn, ckProcsFn, ckShellFn, ckPingFn, ckEvlFn, ckRebootFn, ckSvcActFn, ckShotFn, ckTopFn
	ckMu.Lock()
	ck, ckRTs, ckHists, ckHistDirty, ckCfgDirty = ckStore{Next: 100, Checks: cs}, map[string]*chkRT{}, map[string]*ckHist{}, false, false
	ckDigestAt = time.Time{}
	ckMu.Unlock()
	alSents, alEdits = nil, nil
	oGo := alGo
	alGo = func(f func()) { f() }
	ckShotFn = func(int64) {}
	chkClock = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	alNow = func() time.Time { return chkClock }
	alSend = func(_ int64, h, kb string, silent bool, reply int64) int64 {
		alSents = append(alSents, alSent{h, kb, silent, reply})
		return int64(100 + len(alSents))
	}
	alEdit = func(_, _ int64, h, _ string) bool { alEdits = append(alEdits, h); return true }
	t.Cleanup(func() {
		alSend, alEdit, alNow, alGo = oSend, oEdit, time.Now, oGo
		ckMetricsFn, ckSvcsFn, ckProcsFn, ckShellFn, ckPingFn, ckEvlFn, ckRebootFn, ckSvcActFn, ckShotFn, ckTopFn = oMet, oSvcs, oProcs, oShell, oPing, oEvl, oReb, oAct, oShot, oTop
	})
}

func chkFeed(id string, min int, lvl int, why string) {
	chkClock = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Add(time.Duration(min) * time.Minute)
	ckMu.Lock()
	fx := ckApply(ckFind(id), ckRTOf(id), chkRes{Lvl: lvl, Val: "v", Why: why}, chkClock)
	ckMu.Unlock()
	for _, f := range fx {
		f()
	}
}

func chkSvc() Check { c := ckDefault("svc"); c.ID, c.Target = "c1", "Spooler"; return c }

func TestChkFailRecover(t *testing.T) {
	chkSetup(t, chkSvc())
	chkFeed("c1", 0, ckWarn, "Service Spooler stopped")
	if len(alSents) != 0 {
		t.Fatal("one failure must not alert (Fails=2)")
	}
	chkFeed("c1", 1, ckWarn, "Service Spooler stopped")
	if len(alSents) != 1 || !strings.Contains(alSents[0].text, "Spooler stopped (2 checks in a row)") || !alSents[0].silent {
		t.Fatalf("alert: %+v", alSents)
	}
	for _, want := range []string{"ck:sn:c1:60", "ck:sn:c1:480", "ck:sn:c1:m", "ck:ack:c1", "ck:shot:c1", "p:ck:c:c1", "ck:fix:c1"} {
		if !strings.Contains(alSents[0].kb, want) {
			t.Fatalf("no button %s in %s", want, alSents[0].kb)
		}
	}
	chkFeed("c1", 2, 0, "")
	if len(alSents) != 1 {
		t.Fatal("recovery needs 2 OK results")
	}
	chkFeed("c1", 3, 0, "")
	if len(alSents) != 2 || !strings.Contains(alSents[1].text, "✅ Recovered") || !alSents[1].silent || len(alEdits) != 1 {
		t.Fatalf("recovery: %+v %v", alSents, alEdits)
	}
	chkFeed("c1", 4, ckWarn, "x")
	chkFeed("c1", 5, ckWarn, "x")
	chkFeed("c1", 6, 0, "")
	chkFeed("c1", 7, ckWarn, "x")
	chkFeed("c1", 8, 0, "")
	if ckRTOf("c1").firing == false {
		t.Fatal("OK, fail, OK must not recover")
	}
}

func TestChkCritHasSoundInfoIsSilentInList(t *testing.T) {
	c := chkSvc()
	c.Fails, c.Sev = 1, ckCrit
	chkSetup(t, c)
	chkFeed("c1", 0, ckCrit, "boom")
	if len(alSents) != 1 || alSents[0].silent {
		t.Fatalf("critical must have sound: %+v", alSents)
	}
	i := chkSvc()
	i.ID, i.Fails, i.Sev = "c2", 1, ckInfo
	ckMu.Lock()
	ck.Checks = append(ck.Checks, i)
	ckMu.Unlock()
	chkFeed("c2", 1, ckInfo, "note")
	if len(alSents) != 1 || !ckRTOf("c2").firing {
		t.Fatal("info stays in the list, no message")
	}
}

func TestChkHysteresis(t *testing.T) {
	c := ckDefault("cpu")
	chkSetup(t, c)
	ckMetricsFn = func() []Metric { return []Metric{{Key: "cpu", Value: 91}} }
	defer func() { ckMetricsFn = func() []Metric { return nil } }()
	if r := ckEval(c, 0); r.Lvl != ckWarn {
		t.Fatalf("91 > 90: %+v", r)
	}
	ckMetricsFn = func() []Metric { return []Metric{{Key: "cpu", Value: 87}} }
	if r := ckEval(c, 0); r.Lvl != 0 {
		t.Fatal("87 is fine when not alerting")
	}
	if r := ckEval(c, ckWarn); r.Lvl != ckWarn {
		t.Fatal("87 is inside the 5-point band while alerting")
	}
	ckMetricsFn = func() []Metric { return []Metric{{Key: "cpu", Value: 84}} }
	if r := ckEval(c, ckWarn); r.Lvl != 0 {
		t.Fatal("84 recovers")
	}
	c.Crit = alF(98)
	ckMetricsFn = func() []Metric { return []Metric{{Key: "cpu", Value: 99}} }
	if r := ckEval(c, 0); r.Lvl != ckCrit {
		t.Fatal("crit threshold")
	}
}

func TestChkEscalationReminderAckSnooze(t *testing.T) {
	c := chkSvc()
	c.Fails, c.Remind = 1, 60
	chkSetup(t, c)
	chkFeed("c1", 0, ckWarn, "w")
	chkFeed("c1", 30, ckWarn, "w")
	if len(alSents) != 1 {
		t.Fatal("no reminder before the interval")
	}
	chkFeed("c1", 61, ckWarn, "w")
	if len(alSents) != 2 || !strings.Contains(alSents[1].text, "⏰ Still failing") || alSents[1].reply != 101 {
		t.Fatalf("reminder: %+v", alSents)
	}
	chkFeed("c1", 62, ckCrit, "worse")
	if len(alEdits) != 1 || len(alSents) != 3 || alSents[2].silent {
		t.Fatalf("escalation edits the message and rings: %+v %v", alSents, alEdits)
	}
	if got := ckSnooze("c1", "sn", "60"); !strings.Contains(got, "quiet until 14:02") {
		t.Fatal(got)
	}
	n := len(alSents)
	chkFeed("c1", 100, ckCrit, "worse")
	if len(alSents) != n {
		t.Fatal("snoozed")
	}
	chkFeed("c1", 123, ckCrit, "worse")
	if len(alSents) != n+1 {
		t.Fatalf("snooze expiry must remind: %+v", alSents)
	}
	ckSnooze("c1", "ack", "")
	chkFeed("c1", 400, ckCrit, "worse")
	if len(alSents) != n+1 {
		t.Fatal("acked")
	}
	if ckSnooze("zz", "ack", "") != "the problem is already resolved" {
		t.Fatal("unknown id")
	}
}

func TestChkMorning(t *testing.T) {
	if m := ckMorning(time.Date(2026, 1, 1, 23, 0, 0, 0, time.UTC)); m.Day() != 2 || m.Hour() != 9 {
		t.Fatal(m)
	}
	if m := ckMorning(time.Date(2026, 1, 1, 7, 0, 0, 0, time.UTC)); m.Day() != 1 || m.Hour() != 9 {
		t.Fatal(m)
	}
}

func TestChkFlapping(t *testing.T) {
	c := chkSvc()
	c.Fails = 1
	chkSetup(t, c)
	min := 0
	step := func(lvl int) { chkFeed("c1", min, lvl, "w"); min++ }
	step(ckWarn)
	step(0)
	step(0)
	step(ckWarn)
	step(0)
	step(0)
	if rt := ckRTOf("c1"); !rt.flap {
		t.Fatal("4 changes in 30 min = flapping")
	}
	flaps := 0
	for _, s := range alSents {
		if strings.Contains(s.text, "is unstable") {
			flaps++
		}
	}
	if flaps != 1 {
		t.Fatalf("one flap message, got %d: %+v", flaps, alSents)
	}
	n := len(alSents)
	step(ckWarn)
	step(0)
	step(0)
	if len(alSents) != n {
		t.Fatalf("messages are hidden while flapping: %+v", alSents[n:])
	}
	min += 40
	step(ckWarn)
	if ckRTOf("c1").flap {
		t.Fatal("flapping must end")
	}
	if len(alSents) != n+1 {
		t.Fatal("a stable failure alerts again")
	}
}

func TestChkAutoRestart(t *testing.T) {
	c := chkSvc()
	c.Fails, c.Auto = 1, true
	chkSetup(t, c)
	var acted []string
	ckSvcActFn = func(n, a string) string { acted = append(acted, n+a); return "✅ started" }
	ckSvcsFn = func() []tkSvc {
		return []tkSvc{{Name: "Spooler", Display: "Print Spooler", State: 1}}
	}
	defer func() { ckSvcActFn, ckSvcsFn = tkSvcAct, func() []tkSvc { return tkSvcs() } }()
	chkFeed("c1", 0, ckWarn, "w")
	if len(acted) != 1 || acted[0] != "Spoolers" {
		t.Fatalf("auto start: %v", acted)
	}
	found := false
	for _, s := range alSents {
		found = found || strings.Contains(s.text, "started")
	}
	if !found {
		t.Fatal("the result of the action must be reported")
	}
}

func TestChkHistoryUptimeSpark(t *testing.T) {
	chkSetup(t, chkSvc())
	ckMu.Lock()
	for i := 0; i < 60; i++ {
		ckRecord("c1", chkClock.Add(time.Duration(i)*time.Minute), map[bool]int{true: 2, false: 0}[i >= 30 && i < 45])
	}
	h := ckHists["c1"]
	ckMu.Unlock()
	if len(h.R) != 50 {
		t.Fatalf("last 50 results, got %d", len(h.R))
	}
	now := chkClock.Add(59 * time.Minute)
	if u := ckUptime(h, now, 24); u < 70 || u > 80 {
		t.Fatalf("uptime %v", u)
	}
	sp := []rune(ckSpark(h, now))
	if len(sp) != 24 || sp[23] == ' ' {
		t.Fatalf("spark %q", string(sp))
	}
	if ckUptime(nil, now, 24) != -1 {
		t.Fatal("no data")
	}
}

func TestChkEvaluators(t *testing.T) {
	ckMetricsFn = func() []Metric {
		return []Metric{{Key: "disk.C.free", Value: 5 << 30}, {Key: "disk.C.total", Value: 100 << 30}, {Key: "disk.D.free", Value: 80 << 30}, {Key: "disk.D.total", Value: 100 << 30}}
	}
	defer func() { ckMetricsFn = func() []Metric { return nil } }()
	d := ckDefault("disk")
	if r := ckEval(d, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "C:") {
		t.Fatalf("disk: %+v", r)
	}
	d.Target = "D:"
	if r := ckEval(d, 0); r.Lvl != 0 {
		t.Fatalf("disk D: %+v", r)
	}
	d.Target, d.Unit, d.Thr = "C", "GB", 10
	if r := ckEval(d, 0); r.Lvl != ckWarn {
		t.Fatalf("5 GB < 10 GB: %+v", r)
	}
	d.Target = "Z"
	if r := ckEval(d, 0); r.Lvl != -1 {
		t.Fatal("missing drive is unknown")
	}
	ckMetricsFn = func() []Metric { return []Metric{{Key: "battery", Value: 5}, {Key: "battery.charging", Value: 1}} }
	b := ckDefault("bat")
	if r := ckEval(b, 0); r.Lvl != 0 {
		t.Fatal("charging")
	}
	ckMetricsFn = func() []Metric { return []Metric{{Key: "battery", Value: 5}} }
	if r := ckEval(b, 0); r.Lvl != ckWarn {
		t.Fatal("low battery")
	}
	ckSvcsFn = func() []tkSvc {
		return []tkSvc{{Name: "Spooler", Display: "Print", State: 1}, {Name: "W32Time", Display: "Time", State: 4}}
	}
	ckProcsFn = func() []ProcInfo { return []ProcInfo{{PID: 5, Name: "chrome.exe"}, {PID: 6, Name: "chrome.exe"}} }
	defer func() {
		ckSvcsFn, ckProcsFn = func() []tkSvc { return tkSvcs() }, func() []ProcInfo { return prProcs() }
	}()
	s := chkSvc()
	if r := ckEval(s, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "has stopped") {
		t.Fatalf("svc: %+v", r)
	}
	s.Target = "w32time"
	if r := ckEval(s, 0); r.Lvl != 0 {
		t.Fatal("running service")
	}
	s.Mode = "stop"
	if r := ckEval(s, 0); r.Lvl != ckWarn {
		t.Fatal("must be stopped")
	}
	s.Target = "nope"
	if r := ckEval(s, 0); r.Lvl != -1 {
		t.Fatal("unknown service")
	}
	p := ckDefault("proc")
	p.Target = "chrome"
	if r := ckEval(p, 0); r.Lvl != 0 {
		t.Fatal("chrome runs")
	}
	p.Mode = "stop"
	if r := ckEval(p, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "(2)") {
		t.Fatalf("%+v", r)
	}
	p.Mode, p.Target = "run", "notepad"
	if r := ckEval(p, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "is not running") {
		t.Fatalf("%+v", r)
	}
	ckRebootFn = func() []string { return []string{"Windows Update"} }
	if r := ckEval(ckDefault("reboot"), 0); r.Lvl != ckInfo || !strings.Contains(r.Why, "waiting for a restart") {
		t.Fatalf("%+v", r)
	}
	ckRebootFn = invPendingReboot
	e := ckDefault("evlog")
	ckEvlFn = func(Check) (int, string, error) { return 2, "Disk, ID 7", nil }
	if r := ckEval(e, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "2 events") {
		t.Fatalf("%+v", r)
	}
	ckEvlFn = func(Check) (int, string, error) { return 0, "", errors.New("none") }
	if r := ckEval(e, 0); r.Lvl != -1 {
		t.Fatal("event log error is unknown, not a failure")
	}
	ckEvlFn = ckEvlQuery
	pg := ckDefault("ping")
	pg.Target = "10.0.0.1"
	ckPingFn = func(string, time.Duration) (int, bool) { return 0, false }
	if r := ckEval(pg, 0); r.Lvl != ckWarn {
		t.Fatal("ping down")
	}
	ckPingFn = func(string, time.Duration) (int, bool) { return 12, true }
	if r := ckEval(pg, 0); r.Lvl != 0 || r.Val != "12 ms" {
		t.Fatalf("%+v", r)
	}
	ckPingFn = ckPing
	if _, ok := ckPing("-f", time.Second); ok {
		t.Fatal("option injection")
	}
}

func TestChkTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	c := ckDefault("ping")
	c.Kind, c.Target, c.Num = "tcp", "127.0.0.1", port
	if r := ckEval(c, 0); r.Lvl != 0 {
		t.Fatalf("%+v", r)
	}
	ln.Close()
	if r := ckEval(c, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "not responding") {
		t.Fatalf("%+v", r)
	}
}

func TestChkHTTP(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("hello world")) })
	mux.HandleFunc("/bad", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) { time.Sleep(60 * time.Millisecond); w.Write([]byte("x")) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	tls := httptest.NewTLSServer(mux)
	defer tls.Close()
	ckHTTP = tls.Client()
	defer func() { ckHTTP = nil }()
	c := ckDefault("http")
	chk := func(path string, mut func(*Check), base string) chkRes {
		d := c
		d.Target = base + path
		if mut != nil {
			mut(&d)
		}
		return ckEval(d, 0)
	}
	if r := chk("/ok", nil, srv.URL); r.Lvl != 0 || !strings.Contains(r.Val, "code 200") {
		t.Fatalf("%+v", r)
	}
	if r := chk("/bad", nil, srv.URL); r.Lvl != ckWarn || !strings.Contains(r.Why, "503") {
		t.Fatalf("%+v", r)
	}
	if r := chk("/bad", func(d *Check) { d.Num = 503 }, srv.URL); r.Lvl != 0 {
		t.Fatal("expected status 503")
	}
	if r := chk("/ok", func(d *Check) { d.Text = "WORLD" }, srv.URL); r.Lvl != 0 {
		t.Fatal("keyword is found case-insensitively")
	}
	if r := chk("/ok", func(d *Check) { d.Text = "absent" }, srv.URL); r.Lvl != ckWarn || !strings.Contains(r.Why, "does not contain") {
		t.Fatalf("%+v", r)
	}
	if r := chk("/slow", func(d *Check) { d.Ms = 20 }, srv.URL); r.Lvl != ckWarn || !strings.Contains(r.Why, "slow") {
		t.Fatalf("%+v", r)
	}
	if r := chk("/ok", func(d *Check) { d.TLS = 14 }, tls.URL); r.Lvl != 0 || !strings.Contains(r.Val, "certificate") {
		t.Fatalf("%+v", r)
	}
	if r := chk("/ok", func(d *Check) { d.TLS = 100000 }, tls.URL); r.Lvl != ckWarn || !strings.Contains(r.Why, "Certificate") {
		t.Fatalf("%+v", r)
	}
	url := srv.URL
	srv.Close()
	if r := chk("/ok", nil, url); r.Lvl != ckWarn || !strings.Contains(r.Why, "unreachable") {
		t.Fatalf("%+v", r)
	}
}

func TestChkFile(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.bin")
	os.WriteFile(f, make([]byte, 2<<20), 0o644)
	c := ckDefault("file")
	c.Target = f
	if r := ckEval(c, 0); r.Lvl != 0 {
		t.Fatal("exists")
	}
	c.Mode = "missing"
	if r := ckEval(c, 0); r.Lvl != ckWarn {
		t.Fatal("must not exist")
	}
	c.Mode, c.Thr = "size", 1
	if r := ckEval(c, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "grew") {
		t.Fatalf("%+v", r)
	}
	c.Target = dir
	if r := ckEval(c, 0); r.Lvl != ckWarn {
		t.Fatal("folder size")
	}
	c.Thr = 5
	if r := ckEval(c, 0); r.Lvl != 0 {
		t.Fatal("2 MB ≤ 5")
	}
	c.Target, c.Mode, c.Win = f, "stale", 60
	old := time.Now().Add(-3 * time.Hour)
	os.Chtimes(f, old, old)
	if r := ckEval(c, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "has not changed") {
		t.Fatalf("%+v", r)
	}
	c.Mode = "new"
	if r := ckEval(c, 0); r.Lvl != 0 {
		t.Fatal("old file is not recently changed")
	}
	now := time.Now()
	os.Chtimes(f, now, now)
	if r := ckEval(c, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "changed") {
		t.Fatalf("%+v", r)
	}
	c.Target, c.Mode = filepath.Join(dir, "nope"), "exists"
	if r := ckEval(c, 0); r.Lvl != ckWarn {
		t.Fatal("missing file")
	}
}

func TestChkScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	c := ckDefault("script")
	c.Timeout = 5
	c.Target = "echo hi; exit 3"
	if r := ckEval(c, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "code 3") || r.Val != "hi" {
		t.Fatalf("%+v", r)
	}
	c.Target = "echo fine"
	if r := ckEval(c, 0); r.Lvl != 0 {
		t.Fatalf("%+v", r)
	}
	c.Mode, c.Text = "bad", "ERROR"
	c.Target = "echo some error here"
	if r := ckEval(c, 0); r.Lvl != ckWarn {
		t.Fatalf("output contains: %+v", r)
	}
	c.Mode, c.Text = "good", "ready"
	if r := ckEval(c, 0); r.Lvl != ckWarn {
		t.Fatalf("output lacks: %+v", r)
	}
	c.Target = "echo READY"
	if r := ckEval(c, 0); r.Lvl != 0 {
		t.Fatalf("%+v", r)
	}
	c.Mode, c.Target = "code", "sleep 30"
	old := ckShellFn
	ckShellFn = func(sh, code string, _ time.Duration) (string, int, error) {
		return old(sh, code, 300*time.Millisecond)
	}
	defer func() { ckShellFn = old }()
	t0 := time.Now()
	if r := ckEval(c, 0); r.Lvl != ckWarn || !strings.Contains(r.Why, "did not finish") {
		t.Fatalf("%+v", r)
	}
	if time.Since(t0) > 5*time.Second {
		t.Fatal("timeout did not kill the script")
	}
	_ = context.Canceled
}

func TestChkMigrate(t *testing.T) {
	rs := append(oldAlertDefaults(), AlertRule{ID: "g", Metric: "gpu.util", Op: ">", Warn: alF(90), Enabled: true},
		AlertRule{ID: "s", Metric: "cpu", Op: ">", Warn: alF(50), Enabled: true, Steps: []Step{{Do: "say"}}})
	rs[0].Repeat = "30m"
	rs[1].Enabled = false
	cs, left := ckMigrate(rs)
	if len(cs) != 6 || len(left) != 0 || cs[4].Kind != "metric" || cs[5].Kind != "metric" || len(cs[5].Steps) != 1 {
		t.Fatalf("%d checks, left %+v", len(cs), left)
	}
	cpu, mem, disk, bat := cs[0], cs[1], cs[2], cs[3]
	if cpu.Kind != "cpu" || cpu.Thr != 85 || cpu.Crit == nil || *cpu.Crit != 95 || cpu.Fails != 5 || cpu.Remind != 30 || cpu.Sev != ckWarn {
		t.Fatalf("cpu %+v", cpu)
	}
	if !mem.Paused {
		t.Fatal("disabled rule becomes paused")
	}
	if disk.Kind != "disk" || disk.Thr != 10 || *disk.Crit != 3 || disk.Unit != "%" || disk.Fails != 1 || disk.Target != "" {
		t.Fatalf("disk used 90/97 = free 10/3: %+v", disk)
	}
	if bat.Kind != "bat" || bat.Thr != 15 || *bat.Crit != 8 {
		t.Fatalf("bat %+v", bat)
	}
	for _, c := range cs {
		if c.ID == "" || ckValidate(c) != nil {
			t.Fatalf("invalid migrated check %+v", c)
		}
	}
}

func TestChkLoadMigratesOnce(t *testing.T) {
	statePut("checks", nil)
	settingsMu.Lock()
	delete(st.Modules, "checks")
	settingsMu.Unlock()
	alMu.Lock()
	alRules = append(oldAlertDefaults(), AlertRule{ID: "g", Metric: "gpu.util", Op: ">", Warn: alF(90), Enabled: true})
	alMu.Unlock()
	ckLoad()
	ckMu.Lock()
	n := len(ck.Checks)
	ckMu.Unlock()
	alMu.Lock()
	left := len(alRules)
	alMu.Unlock()
	if n != 5 || left != 0 {
		t.Fatalf("checks %d, legacy rules %d", n, left)
	}
	ckLoad()
	ckMu.Lock()
	n2 := len(ck.Checks)
	ckMu.Unlock()
	if n2 != 5 {
		t.Fatal("migrated twice")
	}
}

func TestChkSchedule(t *testing.T) {
	c := ckDefault("reboot")
	c.ID = "c1"
	chkSetup(t, c)
	ckRebootFn = func() []string { return nil }
	defer func() { ckRebootFn = invPendingReboot }()
	ckMu.Lock()
	ckRTOf("c1").next = chkClock.Add(30 * time.Second)
	ckMu.Unlock()
	if d := ckSchedule(chkClock); d != 30*time.Second {
		t.Fatalf("sleep until the next check, got %v", d)
	}
	ckMu.Lock()
	ckRTOf("c1").next = chkClock
	ckMu.Unlock()
	d := ckSchedule(chkClock)
	if d != time.Hour {
		t.Fatalf("after starting it the next is one interval away: %v", d)
	}
	for i := 0; i < 200; i++ {
		ckMu.Lock()
		done := !ckRTOf("c1").running && ckRTOf("c1").known
		ckMu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ckRTOf("c1").known {
		t.Fatal("the due check did not run")
	}
	ckMu.Lock()
	ck.Off = true
	ckRTOf("c1").next = chkClock
	ckMu.Unlock()
	if d := ckSchedule(chkClock.Add(time.Hour)); d != time.Hour || ckRTOf("c1").running {
		t.Fatal("paused: nothing runs, no busy loop")
	}
}

func TestChkDigest(t *testing.T) {
	chkSetup(t, chkSvc())
	ckMu.Lock()
	ck.Digest = "20:00"
	ckSetDigest(chkClock)
	at := ckDigestAt
	ckMu.Unlock()
	if at.Hour() != 20 || at.Day() != 1 {
		t.Fatal(at)
	}
	ckMu.Lock()
	txt := ckDigestText(chkClock)
	ckMu.Unlock()
	if !strings.Contains(txt, "summary") {
		t.Fatal(txt)
	}
}

func TestChkActiveAndTitles(t *testing.T) {
	c := chkSvc()
	c.Fails = 1
	chkSetup(t, c)
	chkFeed("c1", 0, ckCrit, "Service broke")
	if a := ckActive(); len(a) != 1 || !strings.Contains(a[0], "broke") {
		t.Fatal(a)
	}
	if !strings.Contains(alertsActive(), "broke") {
		t.Fatal("status screen must include live checks")
	}
	for _, k := range []string{"cpu", "mem", "disk", "bat", "svc", "proc", "script", "evlog", "ping", "tcp", "http", "file", "reboot"} {
		d := ckDefault(k)
		d.Target = "x"
		if ckTitle(d) == "" || ckCond(d) == "" {
			t.Fatal(k)
		}
	}
}

func oldAlertDefaults() []AlertRule {
	return []AlertRule{
		{ID: "cpu", Metric: "cpu", Op: ">", Warn: alF(85), Crit: alF(95), For: "5m", Recover: alF(75), Enabled: true},
		{ID: "mem", Metric: "mem.used%", Op: ">", Warn: alF(85), Crit: alF(95), For: "5m", Enabled: true},
		{ID: "disk", Metric: "disk.*.used%", Op: ">", Warn: alF(90), Crit: alF(97), Enabled: true},
		{ID: "bat", Metric: "battery", Op: "<", Warn: alF(15), Crit: alF(8), Enabled: true},
	}
}

func TestDefaultChecksStartPaused(t *testing.T) {
	cs, left := ckMigrate(alertDefaults())
	if len(cs) != 2 || len(left) != 0 || !cs[0].Paused || !cs[1].Paused {
		t.Fatal(cs, left)
	}
	if findSetting("notify.presence").Default != false {
		t.Fatal("Online and offline must be off by default")
	}
}

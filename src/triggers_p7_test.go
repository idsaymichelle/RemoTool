package main

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTrgTrailKeepsLast(t *testing.T) {
	var d trgTrail
	var got atomic.Value
	for _, v := range []string{"a", "b", "c"} {
		d.Kick(50*time.Millisecond, time.Second, func() { got.Store(v) })
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	if got.Load() != "c" {
		t.Fatal("trailing: expected the last window, got", got.Load())
	}
	var fired atomic.Int32
	end := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(end) {
		d.Kick(100*time.Millisecond, 200*time.Millisecond, func() { fired.Add(1) })
		time.Sleep(20 * time.Millisecond)
	}
	if fired.Load() == 0 {
		t.Fatal("the event stream never reported")
	}
}

func TestTrgAnyUp(t *testing.T) {
	addrs := []string{"a", "b", "c"}
	if !trgAnyUp(addrs, func(a string) bool { return a == "c" }) {
		t.Fatal("one reachable host = internet is up")
	}
	if trgAnyUp(addrs, func(string) bool { return false }) {
		t.Fatal("all unreachable = no internet")
	}
}

func TestTrgGate(t *testing.T) {
	g := newTrgGate()
	done := make(chan bool, 1)
	go func() { done <- g.Wait(time.Millisecond) }()
	select {
	case <-done:
		t.Fatal("a closed gate must not let events through")
	case <-time.After(100 * time.Millisecond):
	}
	g.Set(true)
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("gate is open")
		}
	case <-time.After(time.Second):
		t.Fatal("gate did not open")
	}
	trgWantNet(false)
	if trgNetEvery() != 5*time.Minute {
		t.Fatal(trgNetEvery())
	}
	trgWantNet(true)
	if trgNetEvery() != time.Minute {
		t.Fatal(trgNetEvery())
	}
	trgWantNet(false)
}

func TestScSyncSourcesGatesPollers(t *testing.T) {
	s := Scenario{ID: "i", Enabled: true, Triggers: []Trigger{{Type: "event", Event: "idle"}}}
	scSyncSources([]Scenario{s})
	if !trgIdleGate.on.Load() || trgNetGate.on.Load() {
		t.Fatal("idle is enabled, network is not")
	}
	s.Enabled = false
	scSyncSources([]Scenario{s})
	if trgIdleGate.on.Load() {
		t.Fatal("a turned-off scenario keeps the polling alive")
	}
}

func TestWatchEventsToScenarios(t *testing.T) {
	ch := bus.Sub("pc", 8)
	watchNote(`C:\Dl`, `C:\Dl\a.zip`, 1, true)
	e := <-ch
	if e.Data["event"] != "file.new" || e.Data["name"] != "a.zip" || e.Data["dir"] != `C:\Dl` || e.Text != "" {
		t.Fatalf("%+v", e)
	}
	watchNote(`C:\Dl`, `C:\Dl\a.zip`, 3, true)
	if e = <-ch; e.Data["event"] != "file.change" {
		t.Fatalf("%+v", e)
	}
	watchNote(`C:\Dl`, `C:\Dl\a.zip`, 2, true)
	select {
	case e = <-ch:
		t.Fatalf("a deletion must not be an event: %+v", e)
	case <-time.After(100 * time.Millisecond):
	}
	if watchEvent(5) != "file.new" || watchEvent(4) != "" {
		t.Fatal("rename")
	}
	s := Scenario{ID: "f", Enabled: true, Triggers: []Trigger{{Type: "event", Event: "file.new", Match: map[string]string{"dir": `C:\Dl`}}}}
	if err := scValidate(&Scenario{ID: "f", Mode: "single", Steps: []Step{scStep("lock")}, Triggers: s.Triggers}); err != nil {
		t.Fatal(err)
	}
}

func TestWatchScenarioManyFolders(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	var notes []string
	old := watchNotify
	watchNotify = func(s string) { notes = append(notes, s) }
	t.Cleanup(func() { watchNotify = old; watchWant(nil); featWatch("off") })
	trig := func(d string) Scenario {
		return Scenario{Enabled: true, Triggers: []Trigger{{Type: "event", Event: "file.new", Match: map[string]string{"dir": d}}}}
	}
	scSyncSources([]Scenario{trig(a), trig(b)})
	watchMu.Lock()
	n := len(watchScen)
	watchMu.Unlock()
	if n != 2 {
		t.Fatalf("watches: %d", n)
	}
	featWatch(a)
	watchMu.Lock()
	_, dupA := watchScen[watchKey(a)]
	n = len(watchScen)
	watchMu.Unlock()
	if dupA || n != 1 {
		t.Fatalf("/watch on a: dup=%v n=%d", dupA, n)
	}
	featWatch("off")
	watchMu.Lock()
	n = len(watchScen)
	watchMu.Unlock()
	if n != 2 {
		t.Fatalf("after /watch off: %d", n)
	}
	watchWant([]string{a + "/missing"})
	if len(notes) != 1 || !strings.Contains(notes[0], "missing") {
		t.Fatalf("notice: %q", notes)
	}
	if err := scValidate(&Scenario{Steps: []Step{scStep("lock")}, Triggers: []Trigger{{Type: "event", Event: "file.new"}}}); err == nil {
		t.Fatal("a file without a folder was accepted")
	}
}

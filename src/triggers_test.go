package main

import (
	"reflect"
	"testing"
	"time"
)

func TestTrgDebouncer(t *testing.T) {
	var d trgDebouncer
	t0 := time.Now()
	if !d.Allow("a", t0, time.Second) || d.Allow("a", t0.Add(500*time.Millisecond), time.Second) {
		t.Fatal("repeat inside gap must be dropped")
	}
	if !d.Allow("b", t0.Add(time.Millisecond), time.Second) || !d.Allow("a", t0.Add(1100*time.Millisecond), time.Second) {
		t.Fatal("other key / after gap must pass")
	}
}

func TestTrgIdleStep(t *testing.T) {
	was, ev := trgIdleStep(false, 100, 300)
	if was || ev != "" {
		t.Fatal("below thr")
	}
	was, ev = trgIdleStep(was, 300, 300)
	if !was || ev != "idle" {
		t.Fatal("idle")
	}
	if w, e := trgIdleStep(true, 900, 300); !w || e != "" {
		t.Fatal("idle fires once")
	}
	if w, e := trgIdleStep(true, -1, 300); !w || e != "" {
		t.Fatal("unknown keeps state")
	}
	if w, e := trgIdleStep(true, 2, 300); w || e != "user.back" {
		t.Fatal("back")
	}
}

func TestTrgBatteryStep(t *testing.T) {
	cases := []struct {
		prev, cur int
		want      bool
	}{{50, 14, true}, {15, 14, true}, {14, 13, false}, {50, 15, false}, {-1, 10, true}, {-1, 80, false}, {20, 255, false}}
	for _, c := range cases {
		if got := trgBatteryStep(c.prev, c.cur, 15); got != c.want {
			t.Errorf("%d->%d got %v", c.prev, c.cur, got)
		}
	}
}

func TestTrgNetStep(t *testing.T) {
	n, ev := trgNetStep(0, true)
	if n != 1 || ev != "" {
		t.Fatal("first is silent")
	}
	if n, ev = trgNetStep(n, true); ev != "" {
		t.Fatal("same")
	}
	if n, ev = trgNetStep(n, false); n != 2 || ev != "net.down" {
		t.Fatal("down")
	}
	if _, ev = trgNetStep(n, true); ev != "net.up" {
		t.Fatal("up")
	}
}

func TestTrgChanged(t *testing.T) {
	p := -1
	if trgChanged(&p, 0) || !trgChanged(&p, 1) || trgChanged(&p, 1) {
		t.Fatal("first silent, change fires, repeat silent")
	}
}

func TestTrgProcDelta(t *testing.T) {
	prev := trgProcMap([]ProcInfo{{PID: 1, Name: "a"}, {PID: 2, Name: "b"}, {PID: 3, Name: "c"}})
	cur := trgProcMap([]ProcInfo{{PID: 1, Name: "a"}, {PID: 3, Name: "x"}, {PID: 4, Name: "d"}})
	st, sp := trgProcDelta(prev, cur)
	if !reflect.DeepEqual(st, []ProcInfo{{PID: 3, Name: "x"}, {PID: 4, Name: "d"}}) ||
		!reflect.DeepEqual(sp, []ProcInfo{{PID: 2, Name: "b"}, {PID: 3, Name: "c"}}) {
		t.Fatalf("started=%v stopped=%v", st, sp)
	}
}

func TestTrgDiffSet(t *testing.T) {
	a, r := trgDiffSet(map[string]string{"1": "A", "2": "B"}, map[string]string{"2": "B", "3": "C"})
	if !reflect.DeepEqual(a, []string{"C"}) || !reflect.DeepEqual(r, []string{"A"}) {
		t.Fatal(a, r)
	}
}

func TestPcEmitAndCatalog(t *testing.T) {
	ch := bus.Sub("pc", 4)
	trgEmit("session.lock", "x", map[string]any{"k": 1})
	if !screenLock.Load() {
		t.Fatal("lock must set the flag at once")
	}
	e := <-ch
	if e.Data["event"] != "session.lock" || e.Data["k"] != 1 {
		t.Fatalf("%+v", e)
	}
	trgEmit("session.unlock", "y", nil)
	if screenLock.Load() {
		t.Fatal("unlock must clear flag")
	}
	<-ch
	seen := map[string]bool{}
	for _, c := range pcEventCatalog() {
		if c.Name == "" || c.Title == "" || seen[c.Name] {
			t.Fatalf("bad catalog entry %+v", c)
		}
		seen[c.Name] = true
	}
}

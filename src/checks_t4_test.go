package main

import (
	"strings"
	"testing"
	"time"
)

func TestCkShellRace(t *testing.T) {
	for i := 0; i < 20; i++ {
		out, code, err := ckShell("", `for i in 1 2 3 4 5 6 7 8 9 10; do echo out$i; echo err$i >&2; done; printf '\377\376x'`, 5*time.Second)
		if err != nil || code != 0 || !strings.Contains(out, "x") {
			t.Fatal(out, code, err)
		}
	}
}

func TestCkIntervalChangeResetsNext(t *testing.T) {
	c := chkSvc()
	c.Interval = 86400
	chkSetup(t, c)
	ckMu.Lock()
	ckRTOf("c1").next = chkClock.Add(24 * time.Hour)
	ckMu.Unlock()
	if m, ok := ckSetOn("c1", "int", "10s"); !ok {
		t.Fatal(m)
	}
	ckMu.Lock()
	n := ckRTOf("c1").next
	ckMu.Unlock()
	if n.Sub(chkClock) > time.Minute {
		t.Fatalf("next still %v away after interval 24h->10s", n.Sub(chkClock))
	}
}

func TestCkDigestPrompt(t *testing.T) {
	chkUISetup(t)
	fk := fake(t)
	ckButton(42, "gdc")
	handMu.Lock()
	ok := askConsumeReply(42, "09:30", nil)
	handMu.Unlock()
	if !ok {
		t.Fatal("no ask")
	}
	names, calls := fk.snapshot()
	_ = names
	for _, c := range calls {
		if strings.Contains(c.Get("text"), "❌") {
			t.Fatalf("valid digest time reported as error: %q", c.Get("text"))
		}
	}
}

func TestCkCritHysteresis(t *testing.T) {
	c := ckDefault("cpu")
	c.Thr, c.Sev = 80, ckWarn
	cr := 95.0
	c.Crit = &cr
	prev := ckCrit
	for _, v := range []float64{94.9, 95.1, 94.9, 95.1} {
		if l := ckLevel(c, v, true, prev); l != ckCrit {
			t.Fatalf("v=%v level %d, want crit held", v, l)
		}
	}
	if l := ckLevel(c, 89, true, ckCrit); l != ckWarn {
		t.Fatalf("band passed: %d", l)
	}
}

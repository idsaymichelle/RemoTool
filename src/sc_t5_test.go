package main

import (
	"testing"
	"time"
)

func TestT5QueuedSelfRecursion(t *testing.T) {
	fake(t)
	s := scMk("q", "queued", scStep("scenario", "id", "q"))
	s.Timeout = "3s"
	scReset(t, s)
	t0 := time.Now()
	err := scenarioRun("q", OriginUser, nil)
	el := time.Since(t0)
	t.Logf("err=%v after %v", err, el)
	if el > time.Second {
		t.Fatalf("self-recursion in queued mode blocks until timeout (%v)", el)
	}
}

func TestT5RestartSelfRecursion(t *testing.T) {
	fake(t)
	s := scMk("r", "restart", scStep("scenario", "id", "r"))
	scReset(t, s)
	err := scenarioRun("r", OriginUser, nil)
	t.Logf("err=%v", err)
}

func TestT5StormCountsRejected(t *testing.T) {
	fake(t)
	scReset(t, scMk("s", "single", scDelay("3s")))
	scAsync("s")
	for i := 0; i < 8; i++ {
		scRun2 := scenarioRun("s", OriginEvent, nil)
		_ = scRun2
	}
	sc.mu.Lock()
	en := scFind("s").Enabled
	sc.mu.Unlock()
	scStopAll()
	if !en {
		t.Fatal("scenario disabled by storm guard although only 1 run actually happened")
	}
}

package main

import (
	"testing"
	"time"
)

func TestT5ScDueLongSleepMinutely(t *testing.T) {
	c, _ := cronParse("* * * * *")
	now := time.Date(2026, 3, 9, 8, 0, 20, 0, time.UTC)
	last := now.Add(-40 * time.Hour)
	if !scDue(c, Trigger{Type: "schedule", Cron: "* * * * *"}, last, now) {
		t.Fatal("minutely schedule: most recent due time is 20s ago but PC-wake after >16h skips it (1000-step cap in scDue)")
	}
}

func TestT5EveryUneven(t *testing.T) {
	for _, in := range []string{"каждые 45м", "каждые 7ч"} {
		if s, err := humanToCron(in); err == nil {
			t.Fatalf("%q accepted as %q", in, s)
		}
	}
	if s, err := humanToCron("каждые 30м"); err != nil || s != "*/30 * * * 0" && s != "*/30 * * * *" {
		t.Fatal(s, err)
	}
	if _, err := humanToCron("каждые 8ч"); err != nil {
		t.Fatal(err)
	}
}

func TestT5HourlyFallBack(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Berlin")
	c, _ := cronParse("0 * * * *")
	t0 := time.Date(2026, 10, 25, 0, 30, 0, 0, loc)
	var got []time.Time
	for i := 0; i < 6; i++ {
		t0 = c.Next(t0)
		got = append(got, t0)
	}
	for _, g := range got {
		t.Log(g)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Sub(got[i-1]) != time.Hour {
			t.Errorf("gap %v between %v and %v", got[i].Sub(got[i-1]), got[i-1], got[i])
		}
	}
}

func TestT5Midnight(t *testing.T) {
	c, _ := cronParse("59 23 * * *")
	c2, _ := cronParse("0 0 * * *")
	t0 := time.Date(2026, 12, 31, 23, 59, 30, 0, time.UTC)
	t.Log(c.Next(t0), c2.Next(t0))
	if !c2.Next(t0).Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatal("mid")
	}
}

func TestCronMinuteStepRangeEnds(t *testing.T) {
	spec, err := humanToCron("каждые 15м с 9 до 18")
	if err != nil || spec != "*/15 9-17 * * *" {
		t.Fatal(spec, err)
	}
	c, _ := cronParse(spec)
	at := time.Date(2026, 1, 1, 17, 45, 0, 0, time.Local)
	if n := c.Next(at); n.Hour() != 9 || n.Day() != 2 {
		t.Fatalf("after 17:45: %v", n)
	}
	if _, err := humanToCron("каждые 15м с 9 до 9"); err == nil {
		t.Fatal("an empty range was accepted")
	}
}

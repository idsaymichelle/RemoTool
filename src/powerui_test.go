package main

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func uiCheck(t *testing.T, name string, rows kbRows) {
	t.Helper()
	if len(rows) == 0 {
		t.Fatalf("%s: no buttons", name)
	}
	for _, r := range rows {
		if len(r) > 3 || len(r) == 0 {
			t.Errorf("%s: %d buttons in a row", name, len(r))
		}
		for _, b := range r {
			if n := utf8.RuneCountInString(b["text"]); n > 12 {
				t.Errorf("%s: label %q longer than 12 (%d)", name, b["text"], n)
			}
			if len(b["callback_data"]) > 64 || b["callback_data"] == "" {
				t.Errorf("%s: callback %q", name, b["callback_data"])
			}
		}
	}
	if last := rows[len(rows)-1]; (len(last) != 3 && len(last) != 2) || last[0]["callback_data"] != "p:back" {
		t.Errorf("%s: last row is not nav", name)
	}
}

func TestPowerScreens(t *testing.T) {
	for _, withTimer := range []bool{false, true} {
		handMu.Lock()
		if withTimer {
			pwSetFor("shutdown", time.Hour, 0)
		} else {
			pwCancel()
		}
		handMu.Unlock()
		for _, id := range []string{"power", "pw:off", "pw:reb"} {
			text, rows := renderScreen(id)
			uiCheck(t, id, rows)
			if !strings.Contains(text, "<b>") {
				t.Errorf("%s: no title", id)
			}
		}
		text, rows := pwScreen()
		if withTimer != strings.Contains(text, "⏳ Shutdown ") {
			t.Errorf("timer line: %v\n%s", withTimer, text)
		}
		has := false
		for _, r := range rows {
			for _, b := range r {
				has = has || b["callback_data"] == "pw:abort"
			}
		}
		if has != withTimer {
			t.Errorf("cancel button: %v", has)
		}
	}
	handMu.Lock()
	pwCancel()
	handMu.Unlock()
}

func TestPowerTimerRoundTrip(t *testing.T) {
	fired := make(chan string, 1)
	oldFire, oldNow := pwFire, pwNow
	pwFire = func(k string) string { fired <- k; return "ok" }
	defer func() { pwFire, pwNow = oldFire, oldNow }()

	handMu.Lock()
	statePut("power.timer", pwTimerState{At: pwNow().Add(2 * time.Second).Unix(), Kind: "reboot"})
	handMu.Unlock()
	pwTimerMu.Lock()
	pwT, pwCur = nil, pwTimerState{}
	pwTimerMu.Unlock()
	powerTimerInit()
	if _, ok := pwTimerGet(); !ok {
		t.Fatal("timer not armed")
	}
	select {
	case k := <-fired:
		if k != "reboot" {
			t.Fatal(k)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not fire")
	}
	var s pwTimerState
	handMu.Lock()
	stateGet("power.timer", &s)
	handMu.Unlock()
	if s.Kind != "" {
		t.Fatal("state not cleared after firing")
	}

	handMu.Lock()
	statePut("power.timer", pwTimerState{At: pwNow().Add(-time.Minute).Unix(), Kind: "shutdown"})
	handMu.Unlock()
	powerTimerInit()
	if _, ok := pwTimerGet(); ok {
		t.Fatal("expired timer was armed")
	}
	handMu.Lock()
	stateGet("power.timer", &s)
	handMu.Unlock()
	if s.Kind != "" {
		t.Fatal("expired state not cleared")
	}

	handMu.Lock()
	pwSetFor("shutdown", 200*time.Millisecond, 0)
	if !pwCancel() {
		t.Error("cancel: there was no timer")
	}
	handMu.Unlock()
	select {
	case k := <-fired:
		t.Fatal("fired after cancel: " + k)
	case <-time.After(500 * time.Millisecond):
	}
}

func TestPowerParse(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 1, 10, 22, 0, 0, 0, loc)
	for in, want := range map[string]time.Time{
		"23:40": time.Date(2026, 1, 10, 23, 40, 0, 0, loc),
		"21:05": time.Date(2026, 1, 11, 21, 5, 0, 0, loc),
		"22:00": time.Date(2026, 1, 11, 22, 0, 0, 0, loc),
		"7.30":  time.Date(2026, 1, 11, 7, 30, 0, 0, loc),
	} {
		got, err := pwParseClock(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "25:00", "12:60", "abc", "12"} {
		if _, err := pwParseClock(bad, now); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for in, want := range map[string]time.Duration{
		"90": 90 * time.Minute, "1ч30м": 90 * time.Minute, "1h30m": 90 * time.Minute, "2h": 2 * time.Hour,
		"45 мин": 45 * time.Minute, "45 min": 45 * time.Minute, "15м": 15 * time.Minute, "1d": 24 * time.Hour,
	} {
		if got, err := pwParseDur(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "0", "-5", "abc", "100h", "30s"} {
		if _, err := pwParseDur(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPwExpireKeepsNewer(t *testing.T) {
	fired := make(chan string, 1)
	oldFire := pwFire
	pwFire = func(k string) string { fired <- k; return "ok" }
	defer func() { pwFire = oldFire }()
	old := pwTimerState{At: pwNow().Unix(), Kind: "shutdown"}
	pwTimerMu.Lock()
	pwT, pwCur = nil, old
	pwTimerMu.Unlock()
	handMu.Lock()
	go pwExpire(old)
	for i := 0; ; i++ {
		if c, _ := pwTimerGet(); c == (pwTimerState{}) {
			break
		}
		if i > 500 {
			t.Fatal("pwExpire did not start")
		}
		time.Sleep(time.Millisecond)
	}
	pwSetFor("reboot", time.Hour, 0)
	handMu.Unlock()
	<-fired
	var s pwTimerState
	handMu.Lock()
	stateGet("power.timer", &s)
	pwCancel()
	handMu.Unlock()
	if s.Kind != "reboot" {
		t.Fatalf("new timer erased: %+v", s)
	}
}

func TestPwExpireSkipsAfterSleep(t *testing.T) {
	fake(t)
	fired := false
	oldFire := pwFire
	pwFire = func(string) string { fired = true; return "ok" }
	defer func() { pwFire = oldFire }()
	late := pwTimerState{At: pwNow().Add(-time.Hour).Unix(), Kind: "shutdown"}
	pwTimerMu.Lock()
	pwT, pwCur = nil, late
	pwTimerMu.Unlock()
	pwExpire(late)
	if fired {
		t.Fatal("an overdue power timer fired after wake")
	}
}

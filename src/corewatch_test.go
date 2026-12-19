package main

import (
	"strings"
	"testing"
	"time"
)

func TestLateNeedsAsk(t *testing.T) {
	cases := []struct {
		text string
		age  time.Duration
		want bool
	}{
		{"/status", time.Minute, false},
		{"/status", 20 * time.Minute, false},
		{"/status", 31 * time.Minute, true},
		{"/shutdown", 3 * time.Minute, true},
		{"/shutdown", time.Minute, false},
		{"/kill@bot chrome", 3 * time.Minute, true},
		{"/py print(1)", 3 * time.Minute, true},
		{"dir c:\\", 3 * time.Minute, true},
		{"cd ..", 3 * time.Minute, false},
		{"🏠 Menu", 3 * time.Minute, false},
	}
	for _, c := range cases {
		if got := lateNeedsAsk(c.text, c.age); got != c.want {
			t.Errorf("%q %v: got %v", c.text, c.age, got)
		}
	}
}

func TestSchedDue(t *testing.T) {
	old := st.Sched
	defer stMut(func() { st.Sched = old })
	stMut(func() {
		st.Sched = []schedJob{{ID: 1, Next: 100, Cmd: "a"}, {ID: 2, Next: 100, Every: 60, Cmd: "b"}, {ID: 3, Next: 5000, Cmd: "c"}}
	})
	due, wait := schedDue(1000)
	if len(due) != 2 || len(st.Sched) != 2 {
		t.Fatalf("due=%v left=%v", due, st.Sched)
	}
	if wait != 60*time.Second {
		t.Errorf("wait %v", wait)
	}
}

func TestRecentStartsAndJump(t *testing.T) {
	s := recentStarts([]int64{1, 900, 950}, 1000)
	if len(s) != 3 || !crashLoop(s) {
		t.Errorf("%v", s)
	}
	if crashLoop(recentStarts([]int64{1}, 1000)) {
		t.Error("one start is not a crash loop")
	}
	now := time.Now()
	if jumped(now, now.Add(time.Minute+time.Second), time.Minute) || !jumped(now, now.Add(10*time.Minute), time.Minute) {
		t.Error("jump rule")
	}
	if !stalled(now.Add(-11*time.Minute), now) || stalled(now.Add(-time.Minute), now) {
		t.Error("stall rule")
	}
}

func TestCmdTable(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range cmdTable {
		if seen[c.Name] {
			t.Errorf("duplicate /%s", c.Name)
		}
		seen[c.Name] = true
		if c.Owner != ownerCmds["/"+c.Name] {
			t.Errorf("/%s: owner flag differs from roles.go", c.Name)
		}
	}
	initCommands()
	for k := range commands {
		if !seen[strings.TrimPrefix(k, "/")] {
			t.Errorf("%s is missing in cmdTable", k)
		}
	}
	for k := range codeCmds {
		if !seen[strings.TrimPrefix(k, "/")] {
			t.Errorf("%s is missing in cmdTable", k)
		}
	}
	for k := range ownerCmds {
		if !seen[strings.TrimPrefix(k, "/")] {
			t.Errorf("owner command %s is missing in cmdTable", k)
		}
	}
}

func TestCoalFlush(t *testing.T) {
	startOutbox()
	coalMu.Lock()
	coalPend[coalKey{1, 9001}] = outJob{method: ""}
	coalLast[coalKey{1, 9001}] = time.Now()
	coalMu.Unlock()
	wait, more := coalFlush(time.Now())
	if !more || wait <= 0 || wait > editGap {
		t.Errorf("wait %v more %v", wait, more)
	}
	if _, more := coalFlush(time.Now().Add(3 * time.Second)); more {
		t.Error("edit not flushed after the gap")
	}
}

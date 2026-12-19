package main

import (
	"os"
	"strings"
	"testing"
)

func TestUpdateDecide(t *testing.T) {
	now := int64(100000)
	if n, rb := updDecide(updState{}, now, true); rb || n != (updState{}) {
		t.Fatal("nothing pending")
	}
	s := updState{Pending: "abc", At: now - 60}
	for i, wantStarts := range []int{1, 2} {
		var rb bool
		if s, rb = updDecide(s, now, true); rb || s.Starts != wantStarts {
			t.Fatal(i, s, rb)
		}
	}
	n, rb := updDecide(s, now, true)
	if !rb || n.Pending != "" || !strings.Contains(n.Notice, "abc") {
		t.Fatal("third start must roll back", n, rb)
	}
	if n, rb := updDecide(s, now, false); rb || n.Starts != 3 {
		t.Fatal(n, rb)
	}
	if n, rb := updDecide(updState{Pending: "x", Starts: 5, At: now - updExpire - 1}, now, true); rb || n.Pending != "" {
		t.Fatal("an old mark expires", n, rb)
	}
}

func TestUpdateStateFile(t *testing.T) {
	defer updSave(updState{})
	updatePendingMark("deadbeef")
	if s := updLoad(); s.Pending != "deadbeef" || s.Starts != 0 || s.At == 0 {
		t.Fatal(s)
	}
	updSave(updState{Notice: "hi"})
	if n := updateTakeNotice(); n != "hi" || updateTakeNotice() != "" {
		t.Fatal("notice must show once")
	}
	if _, err := os.Stat(updStatePath()); err == nil {
		t.Fatal("empty state must remove the file")
	}
	updatePendingMark("x")
	updateAbort()
	if updLoad().Pending != "" {
		t.Fatal("abort")
	}
}

func TestUpdateVerCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"5.2.1", "5.2.1", 0}, {"v5.2", "5.2.0", 0}, {"RemoTool-5.1.exe", "5.2", -1}, {"6.0", "5.9.9", 1},
		{"2.10", "2.9", 1}, {"dev", "5.2", 2}, {"5.2", "", 2}, {"RemoTool.exe", "1.0", 2}, {"1.0-beta", "1.0", 0},
		{"RemoTool-x64-4.1.exe", "5.2.1", -1},
		{"RemoTool2.exe", "5.2.1", -1},
		{"RemoTool-x86_64-6.0.exe", "5.2.1", 1},
		{"RemoTool-win10-x64-6.0.exe", "5.2.1", 1},
	} {
		if got := verCompare(c.a, c.b); got != c.want {
			t.Errorf("%q vs %q: %d, want %d", c.a, c.b, got, c.want)
		}
	}
	old := version
	defer func() { version = old }()
	version = "5.2"
	if updateDowngradeWarning("RemoTool-5.1.exe") == "" || updateDowngradeWarning("RemoTool-5.3.exe") != "" || updateDowngradeWarning("RemoTool.exe") != "" {
		t.Fatal("downgrade warning")
	}
}

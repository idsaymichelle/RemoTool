package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func prFake(t *testing.T) {
	var ps []ProcInfo
	for i := 0; i < 20; i++ {
		ps = append(ps, ProcInfo{PID: 100 + i, Name: fmt.Sprintf("app%d.exe", i%7), MemBytes: uint64(i+1) << 20})
	}
	ps = append(ps, ProcInfo{PID: 4, Name: "System", MemBytes: 1 << 20}, ProcInfo{PID: 500, Name: "SVCHOST.exe", MemBytes: 1 << 20})
	op, oc, od := prProcs, prCPUSnap, prDetail
	prProcs = func() []ProcInfo { return append([]ProcInfo(nil), ps...) }
	prCPUSnap = func() map[int]float64 { return nil }
	prDetail = func(int) (string, string) { return `C:\x\app0.exe`, "01.01 10:00" }
	prCPUReset()
	prFilter = ""
	t.Cleanup(func() { prProcs, prCPUSnap, prDetail, prFilter = op, oc, od, ""; prCPUReset() })
}

func prCPUReset() {
	for {
		prCPUMu.Lock()
		if !prCPUBusy {
			prCPUMap, prCPUAt = nil, time.Time{}
			prCPUMu.Unlock()
			return
		}
		prCPUMu.Unlock()
		time.Sleep(time.Millisecond)
	}
}

func TestProcPages(t *testing.T) {
	for _, c := range [][4]int{{0, 0, 1, 0}, {8, 0, 1, 0}, {9, 5, 2, 1}, {136, -3, 17, 0}, {136, 99, 17, 16}} {
		p, cur := prPages(c[0], c[1])
		if p != c[2] || cur != c[3] {
			t.Errorf("%v: got %d,%d", c, p, cur)
		}
	}
}

func TestProcGroupSort(t *testing.T) {
	prFake(t)
	g := prGroups(prProcs(), nil, "", true)
	if len(g) != 9 {
		t.Fatalf("groups %d", len(g))
	}
	if len(prGroups(prProcs(), nil, "", false)) != 22 {
		t.Fatal("ungrouped")
	}
	if n := len(prGroups(prProcs(), nil, "APP1", true)); n != 1 {
		t.Fatalf("filter %d", n)
	}
	prSort(g, "r")
	for i := 1; i < len(g); i++ {
		if g[i].Mem > g[i-1].Mem {
			t.Fatal("ram order")
		}
	}
	prSort(g, "n")
	if strings.ToLower(g[0].Name) > strings.ToLower(g[1].Name) {
		t.Fatal("name order")
	}
	cp := map[int]float64{101: 50}
	g = prGroups(prProcs(), cp, "", true)
	prSort(g, "c")
	if g[0].Name != "app1.exe" {
		t.Fatal("cpu order", g[0].Name)
	}
}

func TestProcProtected(t *testing.T) {
	for _, n := range []string{"csrss.exe", "WinLogon.exe", "System", "lsass.exe", "svchost.exe", "services.exe", "wininit.exe", "smss.exe", "Registry", "dwm.exe", "SIHOST.exe", "fontdrvhost.exe"} {
		if !prProtected(n, 999999) {
			t.Errorf("%s not protected", n)
		}
	}
	if !prProtected("x", prSelfPID()) || prProtected("notepad.exe", 999999) {
		t.Fatal("self/normal")
	}
}

func TestProcScreensFit(t *testing.T) {
	prFake(t)
	prFilter = strings.Repeat("я", 40)
	worst := fmt.Sprintf("p:pr:l:%d:c:0", 99999)
	if len(worst) > 64 {
		t.Fatal(worst)
	}
	for _, arg := range []string{"", "l:1:r:1", "l:2:c:0", "l:99:n:1", "c:100:1", "c:4:1", "c:500:1", "c:77777:1"} {
		text, rows := prScreen(arg)
		if text == "" || len(rows) == 0 {
			t.Fatal(arg)
		}
		for _, r := range rows {
			for _, b := range r {
				if len(b["callback_data"]) > 64 {
					t.Errorf("%s: callback %q", arg, b["callback_data"])
				}
				lim := 12
				if len(r) == 2 {
					lim = 16
				}
				if len(r) > 1 && utf8.RuneCountInString(b["text"]) > lim {
					t.Errorf("%s: label %q", arg, b["text"])
				}
			}
		}
		if len(rows[0]) == 1 && utf8.RuneCountInString(rows[0][0]["text"]) > 40 {
			t.Error("process label too long")
		}
	}
	prFilter = ""
	_, rows := prScreen("l:0:r:1")
	if n := len(rows); n != prPerPage+4 {
		t.Fatalf("rows %d", n)
	}
	text, rows := prScreen("c:4:1")
	if strings.Contains(kbJSON(rows), "pr:k:") || !strings.Contains(text, "cannot") {
		t.Fatal("system card must refuse")
	}
	_, rows = prScreen("c:100:1")
	if !strings.Contains(kbJSON(rows), "pr:ka:") {
		t.Fatal("no kill-all for group")
	}
}

func TestProcKillRecheck(t *testing.T) {
	prFake(t)
	var killed []string
	ok := prKill
	prKill = func(pid int) bool { killed = append(killed, fmt.Sprint(pid)); return true }
	defer func() { prKill = ok }()
	kill := func(pid int, name string, all bool) {
		handMu.Lock()
		defer handMu.Unlock()
		prKillConfirmed(0, pid, name, all)
	}
	kill(100, "other.exe", false)
	if len(killed) != 0 {
		t.Fatal("killed wrong process")
	}
	kill(100, "app0.exe", true)
	if len(killed) != 3 {
		t.Fatalf("killed %v", killed)
	}
	killed = nil
	kill(4, "System", false)
	if len(killed) != 0 {
		t.Fatal("killed System")
	}
}

func TestProcCPUBackground(t *testing.T) {
	prFake(t)
	release := make(chan struct{})
	prCPUSnap = func() map[int]float64 { <-release; return map[int]float64{101: 7} }
	start := time.Now()
	if prCPU() != nil || time.Since(start) > 200*time.Millisecond {
		t.Fatal("first call must return at once with no data")
	}
	prCPU()
	close(release)
	for i := 0; i < 500 && prCPU() == nil; i++ {
		time.Sleep(2 * time.Millisecond)
	}
	if m := prCPU(); m[101] != 7 {
		t.Fatal("sample not cached", m)
	}
}

func TestProcMatch(t *testing.T) {
	ps := []ProcInfo{{PID: 10, Name: "chrome.exe"}, {PID: 11, Name: "Chrome.EXE"}, {PID: 12, Name: "svchost.exe"}, {PID: 4, Name: "System"}, {PID: 13, Name: "chrome2.exe"}}
	m, r := prMatch(ps, "chrome")
	if len(m) != 2 || len(r) != 0 {
		t.Fatal(m, r)
	}
	if m, r = prMatch(ps, "svchost.exe"); len(m) != 0 || len(r) != 1 {
		t.Fatal("svchost must be refused", m, r)
	}
	if m, r = prMatch(ps, "4"); len(m) != 0 || len(r) != 1 {
		t.Fatal("pid 4", m, r)
	}
	if m, _ = prMatch(ps, "13"); len(m) != 1 || m[0].Name != "chrome2.exe" {
		t.Fatal("by pid", m)
	}
}

func TestKillAskRecheck(t *testing.T) {
	prFake(t)
	var killed []int
	ok := prKill
	prKill = func(pid int) bool { killed = append(killed, pid); return true }
	defer func() { prKill = ok }()
	was, _ := prMatch(prProcs(), "app0")
	prProcs = func() []ProcInfo { return []ProcInfo{{PID: 100, Name: "app0.exe"}, {PID: 107, Name: "other.exe"}} }
	killConfirmed(0, "app0", was)
	if len(killed) != 1 || killed[0] != 100 {
		t.Fatalf("killed %v", killed)
	}
}

func TestProcPrioLevels(t *testing.T) {
	for i, l := range prLevels {
		if prLevelOf(l.Class) != i {
			t.Fatal(l.Name)
		}
	}
	if prLevelOf(0x100) != -1 || prLevelOf(0) != -1 {
		t.Fatal("unknown classes")
	}
}

func TestProcActRefusesProtected(t *testing.T) {
	prFake(t)
	called := false
	os, osp := prSetPrio, prSuspend
	prSetPrio = func(int, uint32) bool { called = true; return true }
	prSuspend = func([]int, bool) int { called = true; return 1 }
	defer func() { prSetPrio, prSuspend = os, osp }()
	handMu.Lock()
	defer handMu.Unlock()
	for _, a := range []struct{ act, arg string }{{"pp", "4:2:1"}, {"sp", "500:1"}, {"rs", "500:1"}} {
		if msg := prProcAct(0, a.act, a.arg); !strings.Contains(msg, "not allowed") {
			t.Errorf("%v: %q", a, msg)
		}
	}
	if called {
		t.Fatal("protected process touched")
	}
	if msg := prProcAct(0, "pp", "100:4:1"); !strings.Contains(msg, "High") || !called {
		t.Fatal(msg)
	}
}

func TestProcWinScreenFits(t *testing.T) {
	prFake(t)
	ow := prWindows
	prWindows = func() []procWin {
		var l []procWin
		for i := 0; i < 20; i++ {
			l = append(l, procWin{PID: 100 + i, Title: strings.Repeat("Окно", 30)})
		}
		return append(l, procWin{PID: 500, Title: "svchost"}, procWin{PID: 5, Title: "ghost"})
	}
	defer func() { prWindows = ow }()
	for _, a := range []string{"w", "w:0", "w:1", "w:99"} {
		text, rows := prScreen(a)
		if text == "" || len(rows) == 0 {
			t.Fatal(a)
		}
		for _, r := range rows {
			for _, b := range r {
				if len(b["callback_data"]) > 64 || len(r) > 1 && utf8.RuneCountInString(b["text"]) > 12 || len(r) == 1 && utf8.RuneCountInString(b["text"]) > 40 {
					t.Errorf("%s: %q", a, b)
				}
			}
		}
		if strings.Contains(kbJSON(rows), "pr:kw:500") {
			t.Fatal("protected window listed")
		}
	}
	for _, a := range []string{"p:100:1", "p:4:1", "p:99999:0"} {
		if text, rows := prScreen(a); text == "" || len(rows) == 0 {
			t.Fatal(a)
		}
	}
}

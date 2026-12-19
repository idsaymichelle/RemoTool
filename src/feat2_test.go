package main

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func TestF2Port(t *testing.T) {
	if f2Port(0x5000) != 80 || f2Port(0xBB01) != 443 || f2Port(0xFFFF0050) != 20480 {
		t.Fatal(f2Port(0x5000), f2Port(0xBB01))
	}
	if f2IPv4(0x0100007F) != "127.0.0.1" {
		t.Fatal(f2IPv4(0x0100007F))
	}
}

func TestF2Conns(t *testing.T) {
	b := make([]byte, 4+48)
	binary.LittleEndian.PutUint32(b, 2)
	row := func(i int, f ...uint32) {
		for j, v := range f {
			binary.LittleEndian.PutUint32(b[4+i*24+j*4:], v)
		}
	}
	row(0, 2, 0, 0x5000, 0, 0, 4)
	row(1, 5, 0x0100007F, 0xBB01, 0x0101A8C0, 0x5000, 10)
	rows := f2ParseTcpTable(b)
	if len(rows) != 2 || rows[1].PID != 10 {
		t.Fatal(rows)
	}
	names := map[int]string{4: "System", 10: "chrome.exe"}
	if s := f2FormatConns(rows, names, "listen"); !strings.Contains(s, "LISTEN") || strings.Contains(s, "chrome") {
		t.Fatal(s)
	}
	if s := f2FormatConns(rows, names, "est"); !strings.Contains(s, "127.0.0.1:443") || !strings.Contains(s, "192.168.1.1:80") {
		t.Fatal(s)
	}
	if s := f2FormatConns(rows, names, "CHR"); strings.Contains(s, "System") {
		t.Fatal(s)
	}
	if f2FormatConns(rows, names, "zzz") != "No connections" {
		t.Fatal("empty")
	}
	var many []f2TcpRow
	for i := 0; i < 50; i++ {
		many = append(many, f2TcpRow{State: 2, LPort: uint32(i)})
	}
	if s := f2FormatConns(many, nil, ""); strings.Count(s, "\n") != 41 || !strings.Contains(s, "10 more") {
		t.Fatal(strings.Count(s, "\n"))
	}
}

func TestF2Apps(t *testing.T) {
	in := []f2App{{Name: "zip"}, {Name: "Alpha", Pub: "x"}, {Name: "ALPHA", Ver: "2"}, {Name: ""}, {Name: "beta"}}
	got := f2PrepApps(in, "")
	if len(got) != 3 || got[0].Name != "Alpha" || got[0].Ver != "2" || got[2].Name != "zip" {
		t.Fatal(got)
	}
	if g := f2PrepApps(in, "ET"); len(g) != 1 || g[0].Name != "beta" {
		t.Fatal(g)
	}
	if s := f2FormatApps([]f2App{{"A", "1", "P", "20240131"}}); !strings.Contains(s, "A 1 — P (2024-01-31)") {
		t.Fatal(s)
	}
}

func TestF2WatchDecide(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	h, st, p := f2WatchDecide(nil, t0)
	if !st || p {
		t.Fatal("first start")
	}
	h = append(h, t0)
	if _, st, _ := f2WatchDecide(h, t0.Add(4*time.Second)); st {
		t.Fatal("backoff 5s")
	}
	h, st, _ = f2WatchDecide(h, t0.Add(5*time.Second))
	if !st {
		t.Fatal("after 5s")
	}
	h = append(h, t0.Add(5*time.Second))
	if _, st, _ := f2WatchDecide(h, t0.Add(14*time.Second)); st {
		t.Fatal("backoff 10s")
	}
	if f2Backoff(1) != 5*time.Second || f2Backoff(2) != 10*time.Second || f2Backoff(20) != 5*time.Minute {
		t.Fatal("backoff values")
	}
	full := []time.Time{t0, t0.Add(time.Minute), t0.Add(2 * time.Minute), t0.Add(3 * time.Minute), t0.Add(4 * time.Minute)}
	if _, st, p := f2WatchDecide(full, t0.Add(9*time.Minute)); st || !p {
		t.Fatal("limit")
	}
	if pr, st, p := f2WatchDecide(full, t0.Add(10*time.Minute+time.Second)); len(pr) != 4 || p || !st {
		t.Fatal("window slides", len(pr), p, st)
	}
}

func TestF2Split(t *testing.T) {
	e, r := f2Tok(`"C:\Program Files\a.exe" -x "b c"`)
	if e != `C:\Program Files\a.exe` || r != `-x "b c"` {
		t.Fatal(e, r)
	}
	if s := f2Split(r); len(s) != 2 || s[1] != "b c" {
		t.Fatal(s)
	}
	if f2Base(`C:\x\y.exe`) != "y.exe" || f2Dir(`C:\x\y.exe`) != `C:\x` || f2Dir("y.exe") != "" {
		t.Fatal("base/dir")
	}
}

func TestF2Usage(t *testing.T) {
	var u f2Usage
	t0 := time.Date(2026, 3, 10, 23, 59, 0, 0, time.Local)
	f2UsageAdd(&u, time.Time{}, t0, "a.exe")
	if len(u.Days) != 0 {
		t.Fatal("zero last")
	}
	f2UsageAdd(&u, t0, t0.Add(2*time.Second), "a.exe")
	f2UsageAdd(&u, t0, t0.Add(10*time.Minute), "b.exe")
	if u.Days["2026-03-10"]["a.exe"] != 2000 || u.Days["2026-03-11"]["b.exe"] != 240000 {
		t.Fatal(u.Days)
	}
	for i := 0; i < 12; i++ {
		f2UsageAdd(&u, t0, t0.Add(time.Duration(i+1)*time.Second), "app"+string(rune('a'+i)))
	}
	rep := f2FormatUsage(u, t0, 3)
	if !strings.Contains(rep, "Today: 1m") || strings.Count(rep, "  app") != 9 && strings.Count(rep, "  ") < 10 {
		t.Fatal(rep)
	}
	if strings.Count(strings.SplitN(rep, "\n\n", 2)[0], "\n") != 10 {
		t.Fatal(rep)
	}
	if !strings.Contains(rep, "█") || !strings.Contains(rep, "03-08") {
		t.Fatal(rep)
	}
	old := f2Usage{Days: map[string]map[string]int64{"2026-01-01": {"x": 1}, "2026-03-10": {"x": 1}}}
	f2UsagePrune(&old, t0)
	if len(old.Days) != 1 {
		t.Fatal(old.Days)
	}
	if f2Dur(3725000) != "1h 02m" || f2Dur(90000) != "1m" || f2Dur(5000) != "5s" {
		t.Fatal("dur")
	}
}

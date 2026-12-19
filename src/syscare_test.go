package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"
)

func TestSyRBInfoLayout(t *testing.T) {
	var i syRBInfo
	if unsafe.Sizeof(i) != 24 || unsafe.Offsetof(i.Size) != 8 || unsafe.Offsetof(i.Items) != 16 {
		t.Fatal("SHQUERYRBINFO layout", unsafe.Sizeof(i))
	}
}

func TestSyAVState(t *testing.T) {
	for _, c := range []struct {
		s         uint32
		on, fresh bool
	}{{266240, true, true}, {266256, true, false}, {393472, false, true}, {262144, false, true}} {
		if on, f := syAVState(c.s); on != c.on || f != c.fresh {
			t.Errorf("%d: got %v %v", c.s, on, f)
		}
	}
}

func TestSyUAC(t *testing.T) {
	for _, c := range []struct {
		lua, con uint32
		ok       bool
		mark     string
	}{{1, 5, true, syOK}, {1, 2, true, syOK}, {1, 0, true, syWarn}, {0, 5, true, syWarn}, {1, 4, true, syOK}, {1, 1, true, syOK}} {
		if m, _ := syUAC(c.lua, true, c.con, c.ok); m != c.mark {
			t.Errorf("%+v: %s", c, m)
		}
	}
	if m, _ := syUAC(0, false, 0, false); m != syUnk {
		t.Error("unreadable")
	}
	if m, _ := syUAC(1, true, 0, false); m != syOK {
		t.Error("missing consent = default")
	}
}

func syX(prov string, id int, ts, extra string) string {
	return "<Event><System><Provider Name='" + prov + "' Guid='{x}'/><EventID>" + strconv.Itoa(id) + "</EventID><TimeCreated SystemTime='" + ts + "'/>" +
		"<Security UserID='S-1-5-18'/></System>" + extra + "</Event>"
}

func TestSyTimeline(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, loc)
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	evs := []syEvt{
		{at(3, 9, 0), "login", "averyveryveryverylongusername_exceeding"},
		{at(2, 23, 5), "stop", ""}, {at(2, 23, 5), "stop", ""},
		{at(3, 8, 0), "start", ""},
	}
	days := syTimeline(evs, now)
	if len(days) != 2 || !strings.HasPrefix(days[0].Title, "today") || !strings.HasPrefix(days[1].Title, "yesterday") {
		t.Fatalf("%+v", days)
	}
	if len(days[1].Lines) != 1 || !strings.HasPrefix(days[0].Lines[0], "08:00") {
		t.Fatalf("%+v", days)
	}
	for _, d := range days {
		for _, l := range d.Lines {
			if utf8.RuneCountInString(l) > 32 {
				t.Errorf("line too wide: %q", l)
			}
		}
	}
}

func TestSyWalk(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	old := time.Now().Add(-48 * time.Hour)
	mk := func(p string, mt time.Time, size int) {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, mt, mt)
	}
	mk(filepath.Join(root, "old.tmp"), old, 100)
	mk(filepath.Join(root, "new.tmp"), time.Now(), 10)
	mk(filepath.Join(root, "sub", "deep.tmp"), old, 50)
	mk(filepath.Join(root, "keep", "x"), old, 1)
	mk(filepath.Join(outside, "secret"), old, 1000)
	if os.Symlink(outside, filepath.Join(root, "link")) != nil {
		t.Skip("no symlinks")
	}
	os.Chtimes(filepath.Join(root, "sub"), old, old)
	skip := func(p string) bool { return filepath.Base(p) == "keep" }
	r := syWalk(root, syOpt{Age: 24 * time.Hour, Skip: skip})
	if r.Files != 2 || r.Bytes != 150 {
		t.Fatalf("scan %+v", r)
	}
	r = syWalk(root, syOpt{Age: 24 * time.Hour, Del: true, Skip: skip})
	if r.Files != 2 || r.Skipped != 0 {
		t.Fatalf("del %+v", r)
	}
	for p, want := range map[string]bool{"old.tmp": false, "new.tmp": true, "keep/x": true, "link": true} {
		if _, err := os.Lstat(filepath.Join(root, p)); (err == nil) != want {
			t.Errorf("%s exists=%v want %v", p, err == nil, want)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "secret")); err != nil {
		t.Fatal("walk left the root through a symlink")
	}
	if _, err := os.Stat(filepath.Join(root, "sub")); err == nil {
		t.Error("empty old dir should go")
	}
}

func TestSyScreens(t *testing.T) {
	filesDir = t.TempDir()
	for _, sc := range []string{"sy", "sy:cl", "sy:tr", "sy:sec", "sy:ev:0", "sy:ev:5"} {
		handMu.Lock()
		text, rows := renderScreen(sc)
		handMu.Unlock()
		if text == "" || len(rows) == 0 {
			t.Fatalf("%s empty", sc)
		}
		for _, r := range rows {
			for _, b := range r {
				if len(b["callback_data"]) > 64 {
					t.Errorf("%s: callback %q", sc, b["callback_data"])
				}
				if len(r) > 1 && utf8.RuneCountInString(b["text"]) > 12 {
					t.Errorf("%s: label %q", sc, b["text"])
				}
			}
		}
		if !strings.Contains(kbJSON(rows[len(rows)-1:]), "p:home") {
			t.Errorf("%s: no way home", sc)
		}
	}
}

func TestSySecLines(t *testing.T) {
	now := time.Now()
	for _, l := range syRegLines(now) {
		if l.Mark == "" || l.Text == "" {
			t.Errorf("%+v", l)
		}
	}
	v := syAVInfo{}
	v.AV = append(v.AV, struct {
		Name  string `json:"displayName"`
		State uint32 `json:"productState"`
	}{"Windows Defender", 266240})
	if l := syAVLines(v, now); len(l) != 2 || l[0].Mark != syOK || l[1].Text != syNeed {
		t.Errorf("%+v", l)
	}
	if !strings.Contains(syScanReport(2, "x", false), "Admin rights") || !strings.HasPrefix(syScanReport(0, "", true), syOK) {
		t.Error("scan report")
	}
}

package main

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func bnReset(t *testing.T) {
	bnUser, bnLoaded = nil, true
	bnSel = map[string][]bool{}
	bnInst.rows, bnInst.at, bnInst.err, bnInst.nowg = nil, time.Now(), "", false
	bnMu.Lock()
	bnJobPtr = nil
	bnMu.Unlock()
	handMu.Lock()
	oldA, oldPC := actor, panelChat
	actor, panelChat = 0, 0
	handMu.Unlock()
	t.Cleanup(func() {
		panelDrain()
		bnUser, bnLoaded = nil, false
		bnInst.at = time.Time{}
		handMu.Lock()
		actor, panelChat = oldA, oldPC
		handMu.Unlock()
	})
}

func bnCheckRows(t *testing.T, sc string, rows kbRows) {
	t.Helper()
	for _, r := range rows {
		for _, b := range r {
			if len(b["callback_data"]) > 64 {
				t.Errorf("%s: callback %q", sc, b["callback_data"])
			}
			if len(r) > 1 && utf8.RuneCountInString(b["text"]) > 12 {
				t.Errorf("%s: label %q (%d runes)", sc, b["text"], utf8.RuneCountInString(b["text"]))
			}
		}
	}
}

func TestBnBuiltinIDs(t *testing.T) {
	for _, b := range bnBuiltin {
		for _, a := range b.Apps {
			if !bnValidID(a.ID) || a.Name == "" {
				t.Errorf("%s: %+v", b.Name, a)
			}
		}
	}
}

func TestBnExportImportRoundTrip(t *testing.T) {
	b := bnBundle{Name: "X"}
	for _, id := range []string{"Google.Chrome", "7zip.7zip", "9NBLGGH4NNS1", "bad id", "-rf", "Google.Chrome"} {
		b.add(bnApp{ID: id})
	}
	if len(b.Apps) != 3 {
		t.Fatalf("apps %+v", b.Apps)
	}
	data := bnExport(b)
	if !strings.Contains(string(data), `"PackageIdentifier": "Google.Chrome"`) || !strings.Contains(string(data), `"$schema"`) || !strings.Contains(string(data), "msstore") {
		t.Fatalf("schema: %s", data)
	}
	got, err := bnParseImport(append([]byte("\xef\xbb\xbf"), data...))
	if err != nil || len(got) != 3 || got[2].ID != "9NBLGGH4NNS1" || got[0].Name != "Chrome" {
		t.Fatalf("%v %+v", err, got)
	}
	for _, bad := range []string{"", "{", `{"a":1}`, `{"Sources":[{"Packages":[{"PackageIdentifier":"a b"}]}]}`} {
		if _, err := bnParseImport([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if len(bnExport(bnBundle{})) == 0 {
		t.Error("empty export")
	}
}

func TestBnClassify(t *testing.T) {
	e := errors.New("x")
	for _, tc := range []struct {
		code   uint32
		st     int
		short  string
		reboot bool
	}{{bnAlready, bnOK, "already installed", false}, {bnRebootA, bnOK, "restart", true}, {bnRebootB, bnOK, "restart", true},
		{wgNoInstaller, bnFail, "no installer", false}, {bnNoElevate, bnFail, "not as admin", false},
		{bnInUseA, bnFail, "app in use", false}, {bnInUseB, bnFail, "app in use", false}, {bnInProgress, bnFail, "other install", false}} {
		st, short, _, rb := bnClassify(tc.code, true, e, "")
		if st != tc.st || short != tc.short || rb != tc.reboot {
			t.Errorf("%X: %d %q %v", tc.code, st, short, rb)
		}
	}
	if st, _, _, _ := bnClassify(0, false, nil, ""); st != bnOK {
		t.Error("nil err")
	}
	if st, _, why, _ := bnClassify(0, false, errNoWinget, ""); st != bnFail || why != apNoWingetText {
		t.Error("no winget")
	}
	if st, short, _, _ := bnClassify(0x1234ABCD, true, e, ""); st != bnFail || short == "" {
		t.Error("unknown code")
	}
}

func TestBnArgs(t *testing.T) {
	j := func(a bnApp) string { return strings.Join(bnArgs(a), " ") }
	if g := j(bnApp{ID: "Git.Git"}); !strings.Contains(g, "-e") || !strings.Contains(g, "--silent") || strings.Contains(g, "--scope") {
		t.Error(g)
	}
	if g := j(bnApp{ID: "9NBLGGH4NNS1"}); !strings.Contains(g, "-s msstore") || strings.Contains(g, " -e") {
		t.Error(g)
	}
}

func TestBnInstalledParseCyrillic(t *testing.T) {
	out := "Имя                 Идентификатор            Версия\r\n" +
		"----------------------------------------------------\r\n" +
		"Google Chrome       Google.Chrome            120.0.1\r\n" +
		"Блокнот++ (редактор) Notepad++.Notepad++     8.6\r\n" +
		"Python 3.12.1       Python.Python.3.12       3.12.1\r\n" +
		"Длинная программа   Very.Long.PackageNam…    1.0\r\n"
	rows := apParseWinget(out, false)
	if len(rows) != 4 {
		t.Fatalf("%+v", rows)
	}
	for id, want := range map[string]bool{"Google.Chrome": true, "google.chrome": true, "Notepad++.Notepad++": true, "Very.Long.PackageName": true, "Git.Git": false} {
		if bnHas(rows, id) != want {
			t.Errorf("%s: want %v", id, want)
		}
	}
}

func TestBnProgressWidth(t *testing.T) {
	j := &bnJob{title: "Очень длинное название набора программ", start: time.Now()}
	for _, n := range []string{"Windows Terminal", "Эпически длинное имя программы", "Git"} {
		j.items = append(j.items, bnItem{App: bnApp{ID: "A.B", Name: n}})
	}
	j.items[0].St, j.items[0].Note = bnOK, "restart"
	j.items[1].St, j.items[1].Note = bnFail, "other install"
	j.items[2].St = bnRun
	for _, it := range j.items {
		if n := utf8.RuneCountInString(bnLine(it)); n > 30 {
			t.Errorf("%q: %d runes", bnLine(it), n)
		}
	}
	text, rows := bnRender(j)
	if !strings.Contains(text, "2 of 3") || !strings.Contains(kbJSON(rows), "bn:x") {
		t.Errorf("%s", text)
	}
	bnCheckRows(t, "run", rows)
	j.done, j.reboot, j.items[2].St = true, true, bnSkip
	text, rows = bnRender(j)
	js := kbJSON(rows)
	if !strings.Contains(js, "bn:rt") || !strings.Contains(js, "bn:rb") || !strings.Contains(text, "errors: 1") {
		t.Errorf("%s %s", text, js)
	}
	bnCheckRows(t, "done", rows)
}

func TestBnScreens(t *testing.T) {
	fake(t)
	bnReset(t)
	bnInst.rows = []wgRow{{Name: "Chrome", ID: "Google.Chrome"}, {Name: "Édit", ID: "Some.Edit"}, {Name: "Zed", ID: "Zed.Zed"}}
	long := bnBundle{Name: "Очень длинное имя набора для проверки", Apps: nil}
	for i := 0; i < 20; i++ {
		long.add(bnApp{ID: fmt.Sprintf("Pub.App%d", i), Name: fmt.Sprintf("Программа с длинным именем %d", i)})
	}
	bnUser = []bnBundle{long, {Name: "Пустой"}}
	bnFound = []wgRow{{Name: "Очень длинное название найденной программы", ID: "Vendor.VeryLongPackageIdentifierName"}}
	for _, sc := range []string{"", "c:b0", "c:b1:0", "c:u0", "c:u0:2", "c:u0:99", "c:u1", "c:zz", "c:x", "e:u0", "e:u1", "e:b0", "i:u0:0", "i:u1:0", "s:u0:0", "s:b0:0"} {
		text, rows := lockedScreen(bnScreen, sc)
		if text == "" || len(rows) == 0 {
			t.Fatalf("%q empty", sc)
		}
		bnCheckRows(t, sc, rows)
		if !strings.Contains(kbJSON(rows[len(rows)-1:]), "p:home") {
			t.Errorf("%q: no home", sc)
		}
	}
	text, rows := lockedScreen(bnScreen, "c:b0")
	if !strings.Contains(kbJSON(rows), "🟢 installed") || !strings.Contains(kbJSON(rows), "Install selected (2)") {
		t.Errorf("%s %s", text, kbJSON(rows))
	}
}

func TestBnToggleAndLimits(t *testing.T) {
	fake(t)
	bnReset(t)
	handMu.Lock()
	defer handMu.Unlock()
	bnInst.rows = []wgRow{{Name: "7zip", ID: "7zip.7zip"}}
	b0, _, _ := bnLookup("b0")
	bnSelFor("b0", b0)
	g := fmt.Sprintf(":%d", bnGen)
	if r := bnButton(1, "t:b0:2"+g); r != "" {
		t.Fatal(r)
	}
	if r := bnButton(1, "t:b0:2"); r == "" {
		t.Error("stale button accepted")
	}
	before := bnSel["b0"][1]
	bnButton(1, "t:b0:1"+g)
	if bnSel["b0"][1] == before {
		t.Error("not toggled")
	}
	if r := bnButton(1, "t:b0:99"); r == "" {
		t.Error("out of range accepted")
	}
	if r := bnButton(1, "go:zz"); r == "" {
		t.Error("bad key")
	}
	bnButton(1, "all:b0:0")
	if r := bnButton(1, "go:b0"); r != "Nothing selected" {
		t.Errorf("%q", r)
	}
}

func TestBnRunStop(t *testing.T) {
	fake(t)
	bnReset(t)
	old := apWGRun
	defer func() { apWGRun = old }()
	var calls atomic.Int32
	j := &bnJob{chat: 1, title: "T", start: time.Now(), who: 0}
	for _, id := range []string{"A.A", "B.B", "C.C"} {
		j.items = append(j.items, bnItem{App: bnApp{ID: id, Name: id}})
	}
	apWGRun = func(_ time.Duration, args ...string) (string, error) {
		if calls.Add(1) == 1 {
			bnMu.Lock()
			j.stop = true
			bnMu.Unlock()
		}
		return "", nil
	}
	bnJobPtr = j
	bnRunJob(j)
	if calls.Load() != 1 || j.items[0].St != bnOK || j.items[1].St != bnSkip || j.items[2].St != bnSkip || !j.done {
		t.Fatalf("calls %d items %+v", calls.Load(), j.items)
	}
	if bnCurrent() != nil {
		t.Error("job still current")
	}
}

func TestBnRunRetryAndFail(t *testing.T) {
	fake(t)
	bnReset(t)
	old := apWGRun
	defer func() { apWGRun = old }()
	var scoped, plain atomic.Int32
	apWGRun = func(_ time.Duration, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "--scope") {
			scoped.Add(1)
			return "No applicable installer found", errors.New("x")
		}
		plain.Add(1)
		return "ok", nil
	}
	st, _, _, _ := bnInstallOne(bnApp{ID: "A.A"})
	if st != bnOK || scoped.Load() != 1 || plain.Load() != 1 {
		t.Errorf("%d %d %d", st, scoped.Load(), plain.Load())
	}
}

func TestBnStaleListButtons(t *testing.T) {
	fake(t)
	bnReset(t)
	handMu.Lock()
	defer handMu.Unlock()
	bnUser = []bnBundle{{Name: "Мой", Apps: []bnApp{{"A.A", "A"}, {"B.B", "B"}, {"C.C", "C"}}}}
	g := fmt.Sprintf(":%d", bnGen)
	if r := bnButton(1, "rm:u0:0"+g); r != "" {
		t.Fatal(r)
	}
	if r := bnButton(1, "rm:u0:0"+g); r != bnStale || len(bnUser[0].Apps) != 2 {
		t.Fatalf("%q %v", r, bnUser[0].Apps)
	}
	bnFound = []wgRow{{Name: "Old", ID: "Old.Old"}}
	g = fmt.Sprintf(":%d", bnGen)
	bnFound = []wgRow{{Name: "New", ID: "New.New"}}
	bnGen++
	if r := bnButton(1, "sa:u0:0"+g); r != bnStale || bnUser[0].has("New.New") {
		t.Fatalf("old search added from the new one: %q", r)
	}
	bnInst.rows = []wgRow{{Name: "P", ID: "P.P"}, {Name: "Q", ID: "Q.Q"}}
	bnPick = map[string]bool{}
	g = fmt.Sprintf(":%d", bnGen)
	if r := bnButton(1, "pt:u0:1"+g); r != "" || !bnPick["Q.Q"] {
		t.Fatalf("%q %v", r, bnPick)
	}
	bnGen++
	if r := bnButton(1, "pt:u0:0"+g); r != bnStale || bnPick["P.P"] {
		t.Fatalf("%q %v", r, bnPick)
	}
	if r := bnButton(1, "pd:u0:0"+g); r != bnStale {
		t.Fatalf("%q", r)
	}
	if r := bnButton(1, fmt.Sprintf("pd:u0:0:%d", bnGen)); r != "Added: 1" || !bnUser[0].has("Q.Q") || bnUser[0].has("P.P") {
		t.Fatalf("%q %v", r, bnUser[0].Apps)
	}
}

func TestBnDeleteAfterShift(t *testing.T) {
	fake(t)
	bnReset(t)
	bnUser = []bnBundle{{Name: "A"}, {Name: "B"}, {Name: "C"}}
	handMu.Lock()
	defer handMu.Unlock()
	for k := range pending {
		delete(pending, k)
	}
	ask := func(key string) func() {
		bnButton(42, "del:"+key)
		for k, c := range pending {
			delete(pending, k)
			return c.f
		}
		t.Fatal("no question")
		return nil
	}
	delB := ask("u1")
	delA := ask("u0")
	delA()
	delB()
	if len(bnUser) != 2 || bnUser[0].Name != "B" || bnUser[1].Name != "C" {
		t.Fatalf("%v", bnUser)
	}
}

func TestBnRedrawAsViewer(t *testing.T) {
	fake(t)
	bnReset(t)
	handMu.Lock()
	oe, or, pc := extraUsers, userRoles, panelChat
	extraUsers, userRoles = []int64{77}, map[int64]string{77: roleViewer}
	panelChat, actor = 77, 0
	text, _ := renderScreen("bn")
	extraUsers, userRoles, panelChat = oe, or, pc
	handMu.Unlock()
	if !strings.Contains(text, "viewer") {
		t.Fatalf("viewer got owner screen: %s", text)
	}
}

func TestBnFileNameReserved(t *testing.T) {
	for in, want := range map[string]string{"con": "_con", "Com1.x": "_Com1.x", "console": "console", "a/b": "a_b"} {
		if got := bnFileName(in); got != want {
			t.Fatalf("%q: %q", in, got)
		}
	}
}

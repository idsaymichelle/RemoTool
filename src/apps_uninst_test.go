package main

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAppProgFromValues(t *testing.T) {
	ok := map[string]string{"DisplayName": " 7-Zip 23.01 ", "DisplayVersion": "23.01", "Publisher": "Igor Pavlov", "UninstallString": `"C:\Program Files\7-Zip\Uninstall.exe"`}
	p, good := apProgFromValues(`M\7-Zip`, ok, 5600)
	if !good || p.Name != "7-Zip 23.01" || p.SizeKB != 5600 || p.Publisher != "Igor Pavlov" {
		t.Fatalf("%+v %v", p, good)
	}
	bad := []map[string]string{
		{"UninstallString": "x.exe"},
		{"DisplayName": "A"},
		{"DisplayName": "A", "UninstallString": "x.exe", "SystemComponent": "1"},
		{"DisplayName": "A", "UninstallString": "x.exe", "ParentKeyName": "OperatingSystem"},
		{"DisplayName": "A", "UninstallString": "x.exe", "ReleaseType": "Security Update"},
	}
	for i, v := range bad {
		if _, good := apProgFromValues("k", v, 1); good {
			t.Errorf("case %d accepted", i)
		}
	}
}

func TestAppSplitCmd(t *testing.T) {
	cases := []struct {
		in, exe, rest string
		ok            bool
	}{
		{`"C:\Program Files\X\unins000.exe" /SILENT`, `C:\Program Files\X\unins000.exe`, "/SILENT", true},
		{`C:\Program Files\X\uninst.exe /S`, `C:\Program Files\X\uninst.exe`, "/S", true},
		{`C:\X\uninst.exe`, `C:\X\uninst.exe`, "", true},
		{`C:\Dir.exeish\u.exe -q`, `C:\Dir.exeish\u.exe`, "-q", true},
		{`"C:\X\u.exe`, "", "", false},
		{`rundll32 shell32.dll,Foo`, "", "", false},
		{"", "", "", false},
	}
	for _, c := range cases {
		e, r, ok := apSplitCmd(c.in)
		if e != c.exe || r != c.rest || ok != c.ok {
			t.Errorf("%q -> %q %q %v", c.in, e, r, ok)
		}
	}
}

func TestAppUninstPlan(t *testing.T) {
	e, a, ok := apUninstPlan(apProg{Quiet: `"C:\A\unins.exe" /VERYSILENT`, Uninst: `"C:\A\unins.exe"`})
	if !ok || e != `C:\A\unins.exe` || a != "/VERYSILENT" {
		t.Errorf("quiet %q %q %v", e, a, ok)
	}
	for _, u := range []string{`MsiExec.exe /I{12345678-ABCD-4321-9876-0123456789AB}`, `msiexec.exe /x {12345678-ABCD-4321-9876-0123456789AB} /qn`} {
		e, a, ok = apUninstPlan(apProg{Uninst: u})
		if !ok || !strings.HasSuffix(strings.ToLower(e), "msiexec.exe") && e != "msiexec" || !strings.HasPrefix(a, "/x {12345678-ABCD-4321-9876-0123456789AB}") || !strings.Contains(a, "/qn") {
			t.Errorf("msi %q -> %q %q %v", u, e, a, ok)
		}
	}
	if _, _, ok = apUninstPlan(apProg{Uninst: "garbage"}); ok {
		t.Error("garbage accepted")
	}
	if e, a, ok = apUninstPlan(apProg{Quiet: "bad", Uninst: `C:\B\unins000.exe`}); !ok || e != `C:\B\unins000.exe` || !strings.Contains(a, "/VERYSILENT") {
		t.Errorf("fallback %q %q %v", e, a, ok)
	}
	if e, a, ok = apUninstPlan(apProg{Uninst: `"C:\B\uninstall.exe"`}); !ok || a != "/S" {
		t.Errorf("nsis %q %q %v", e, a, ok)
	}
	if _, _, ok = apUninstPlan(apProg{Uninst: `C:\B\u.exe`}); ok {
		t.Error("unknown uninstaller would open a window")
	}
}

func TestAppSortSizeAndKey(t *testing.T) {
	l := apSortProgs([]apProg{{Name: "B", SizeKB: 10}, {Name: "A"}, {Name: "C", SizeKB: 2 << 20}, {Name: "b", SizeKB: 10}, {Name: "D", SizeKB: 10}})
	var names []string
	for _, p := range l {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "C,B,D,A" {
		t.Errorf("%v", names)
	}
	for kb, want := range map[uint32]string{0: "—", 512: "512 KB", 5600: "5 MB", 3 << 20: "3.0 GB"} {
		if apSize(kb) != want {
			t.Errorf("apSize(%d)=%s", kb, apSize(kb))
		}
	}
	if (apProg{Key: "M\\a"}).id() == (apProg{Key: "W\\a"}).id() {
		t.Error("ids collide")
	}
}

func TestAppWingetCodes(t *testing.T) {
	if wgNoInstaller != 0x8A150010 || wgNoApps != 0x8A150014 || wgMultiple != 0x8A150016 || wgNeedsAdmin != 0x8A150019 {
		t.Error("code constants")
	}
	for _, c := range []uint32{wgNoInstaller, wgNoApps, wgMultiple, wgNeedsAdmin, wgDownload, wgHash} {
		if wgReasons[c] == "" {
			t.Errorf("no text for %X", c)
		}
	}
	if !apNoInstaller(errors.New("x"), "No applicable installer found; see logs") || !apNoInstaller(errors.New("x"), "Не найден подходящий установщик") {
		t.Error("text detection")
	}
	if apNoInstaller(nil, "No applicable installer") || apNoInstaller(errors.New("x"), "Installer failed with exit code 1603") {
		t.Error("retry on other errors")
	}
	if apWgFailText(nil, "x") != "" || apWgFailText(errNoWinget, "") != apNoWingetText {
		t.Error("fail text")
	}
	err := exec.Command("sh", "-c", "exit 3").Run()
	if got := apWgFailText(err, "boom\nreason line"); !strings.Contains(got, "0x3") || !strings.Contains(got, "reason line") {
		t.Errorf("%q", got)
	}
}

func TestAppTruncMatches(t *testing.T) {
	rows := []wgRow{{Name: "A", ID: "Microsoft.VisualStudio.2022.Commu…"}, {Name: "B", ID: "Microsoft.VisualStudio.2022.Comm"},
		{Name: "C", ID: "Mozilla.Firefox"}}
	if m := apTruncMatches(rows, "Microsoft.VisualStudio.2022.Commu…"); len(m) != 1 {
		t.Errorf("%v", m)
	}
	if m := apTruncMatches(rows, "Microsoft.VisualStudio.2022.Com…"); len(m) != 2 {
		t.Errorf("ambiguous %v", m)
	}
}

func TestAppDecode(t *testing.T) {
	if got := apDecode([]byte("\xef\xbb\xbfПривет")); got != "Привет" {
		t.Errorf("%q", got)
	}
	if got := apDecode([]byte{0x8f, 0xe0}); strings.ContainsRune(got, 0xfffd) && got == "" {
		t.Error("oem")
	}
}

func TestAppWingetPathFallback(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	if _, err := apWingetPathCtx(context.Background()); !errors.Is(err, errNoWinget) {
		t.Errorf("%v", err)
	}
}

func TestAppWgDoRetriesOnlyWithoutInstaller(t *testing.T) {
	fake(t)
	old := apWGRun
	defer func() { apWGRun = old }()
	var calls atomic.Int32
	var lastArgs atomic.Value
	for _, tc := range []struct {
		out   string
		err   error
		calls int32
	}{{"No applicable installer found", errors.New("x"), 2}, {"Installer failed with exit code 1603", errors.New("x"), 1}, {"ok", nil, 1}} {
		calls.Store(0)
		apWGRun = func(_ time.Duration, args ...string) (string, error) {
			calls.Add(1)
			lastArgs.Store(strings.Join(args, " "))
			return tc.out, tc.err
		}
		apWgDo(1, "Installing", []string{"install", "--id", "X"}, true)
		deadline := time.Now().Add(3 * time.Second)
		for calls.Load() < tc.calls && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		if calls.Load() != tc.calls {
			t.Errorf("%q: %d runs, want %d", tc.out, calls.Load(), tc.calls)
		}
		if tc.calls == 2 && strings.Contains(lastArgs.Load().(string), "--scope") {
			t.Error("retry kept --scope")
		}
	}
}

func TestAppProgScreens(t *testing.T) {
	apFake(t, "A")
	oldFn := apProgsFn
	apProgsFn = func() []apProg {
		return []apProg{{Key: `M\a`, Name: "Big", SizeKB: 4 << 20, Uninst: `"C:\a\u.exe"`}, {Key: `M\b`, Name: "Small", SizeKB: 100, Uninst: `"C:\b\u.exe"`}}
	}
	t.Cleanup(func() { apProgsFn = oldFn; apMu.Lock(); apProgs, apProgsAt = nil, time.Time{}; apMu.Unlock() })
	apMu.Lock()
	apProgs, apProgsAt = nil, time.Time{}
	apMu.Unlock()
	text, rows := lockedScreen(apScreen, "pg:0")
	if !strings.Contains(text, "⏳") {
		t.Fatalf("not loading first: %q", text)
	}
	apCheckRows(t, "pg", rows)
	deadline := time.Now().Add(3 * time.Second)
	for {
		apMu.Lock()
		n := len(apProgs)
		apMu.Unlock()
		if n == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	text, rows = lockedScreen(apScreen, "pg:0")
	if !strings.Contains(text, "2") || strings.Index(kbJSON(rows), "Big") > strings.Index(kbJSON(rows), "Small") || !strings.Contains(kbJSON(rows), "4.0 GB") {
		t.Errorf("list %q %s", text, kbJSON(rows))
	}
	apCheckRows(t, "pg", rows)
	id := apProgs[0].id()
	text, rows = lockedScreen(apScreen, "pc:"+id)
	if !strings.Contains(text, "Big") || !strings.Contains(kbJSON(rows), "ap:pu:"+id) {
		t.Errorf("card %q", text)
	}
	apCheckRows(t, "pc", rows)
	if _, rows = lockedScreen(apScreen, "pc:nope"); len(rows) == 0 {
		t.Error("missing program")
	}
	if _, rows = lockedScreen(apScreen, ""); !strings.Contains(kbJSON(rows), "p:ap:pg:0") {
		t.Error("no entry on the home screen")
	}
}

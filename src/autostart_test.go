package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAutostartLevels(t *testing.T) {
	if asLevelOf(asRun) != 1 || asLevelOf(asRun|asTask) != 2 || asLevelOf(asAll) != 3 {
		t.Fatal("levels")
	}
	if asLevelOf(asFolder) != 0 || asLevelOf(asRun|asFolder) != 0 || asLevelOf(0) != 0 {
		t.Fatal("custom set must match no level")
	}
	if asNormalize(asRun|asUnlock) != asRun || asNormalize(asAll) != asAll {
		t.Fatal("unlock needs the task")
	}
	if asMaskOf([4]asStat{asOn, asBlocked, asOff, asOff}) != asRun|asTask {
		t.Fatal("mask")
	}
}

func TestAutostartApproved(t *testing.T) {
	for d, want := range map[string]bool{"\x02\x00\x00\x00": true, "\x06\x00": true, "\x03\x00": false, "\x07": false, "\x01": false, "": true} {
		if asApprovedOn([]byte(d)) != want {
			t.Errorf("%x", d)
		}
	}
	e := asApprovedEnable()
	if len(e) != 12 || e[0] != 2 || !asApprovedOn(e) {
		t.Fatal(e)
	}
	for _, b := range e[4:] {
		if b != 0 {
			t.Fatal("FILETIME must be zero")
		}
	}
}

func TestAutostartScreen(t *testing.T) {
	oldD, oldA := asDetectFn, asApplyFn
	defer func() { asDetectFn, asApplyFn = oldD, oldA }()
	var applied []asMask
	asApplyFn = func(m asMask) string { applied = append(applied, m); return "" }
	for _, st := range [][4]asStat{{}, {asOn, asOn, asOff, asOff}, {asOn, asOn, asBlocked, asOn}} {
		asDetectFn = func() [4]asStat { return st }
		text, rows := asScreen()
		if !strings.Contains(text, "antivirus") || !strings.Contains(text, "Windows service") {
			t.Fatal("notes missing")
		}
		for _, r := range rows[:len(rows)-1] {
			for _, b := range r {
				n := utf8.RuneCountInString(b["text"])
				if (len(r) > 1 && n > 12) || n > 32 || len(r) > 3 {
					t.Errorf("label %q (%d) in a row of %d", b["text"], n, len(r))
				}
			}
		}
		for _, r := range rows {
			for _, b := range r {
				if cd := b["callback_data"]; cd == "" || len(cd) > 64 {
					t.Errorf("callback %q", cd)
				}
			}
		}
		if last := rows[len(rows)-1]; last[0]["callback_data"] != "p:back" {
			t.Error("no nav row")
		}
	}
	asDetectFn = func() [4]asStat { return [4]asStat{asOn, asOn, asOff, asOff} }
	_, rows := asScreen()
	if !strings.HasPrefix(rows[0][0]["text"], "✅ ") || !strings.HasPrefix(rows[0][1]["text"], "✅ ") || strings.HasPrefix(rows[1][0]["text"], "✅") {
		t.Fatalf("check mark on the current level: %v", rows[0])
	}
	handMu.Lock()
	defer handMu.Unlock()
	tap := func(d string) {
		extButtons["as"](1, d)
		handMu.Unlock()
		for i := 0; i < 500 && !asIdle(); i++ {
			time.Sleep(10 * time.Millisecond)
		}
		handMu.Lock()
	}
	tap("l:3")
	tap("l:1")
	tap("m:folder")
	tap("m:unlock")
	asDetectFn = func() [4]asStat { return [4]asStat{asOff, asOff, asOff, asOff} }
	tap("m:unlock")
	tap("l:9")
	want := []asMask{asAll, asRun, asRun | asTask | asFolder, asRun | asTask | asUnlock, asTask | asUnlock}
	if len(applied) != len(want) {
		t.Fatalf("%v", applied)
	}
	for i := range want {
		if applied[i] != want[i] {
			t.Errorf("%d: %v != %v", i, applied[i], want[i])
		}
	}
	if !strings.HasPrefix(autostartAll(), "✅") || applied[len(applied)-1] != asAll {
		t.Fatal("autostartAll")
	}
	asApplyFn = func(asMask) string { return "boom" }
	if autostartAll() != "❌ boom" {
		t.Fatal("error report")
	}
}

func TestAutostartSamePath(t *testing.T) {
	for cmd, want := range map[string]bool{
		`"C:\Apps\RemoTool.exe"`:    true,
		`"c:\apps\remotool.EXE"`:    true,
		`C:\Apps\RemoTool.exe`:      true,
		`"C:\Old\RemoTool.exe"`:     false,
		`"C:\Apps\RemoTool.exe" -x`: true,
		``:                          false,
	} {
		if got := asSamePath(cmd, `C:\Apps\RemoTool.exe`); got != want {
			t.Errorf("%q: %v", cmd, got)
		}
	}
}

func TestTsCache(t *testing.T) {
	tsCacheDrop()
	if _, _, ok := tsCacheGet(); ok {
		t.Fatal("empty cache")
	}
	tsCachePut(true, false)
	if e, u, ok := tsCacheGet(); !ok || !e || u {
		t.Fatal(e, u, ok)
	}
	tsCacheDrop()
	if _, _, ok := tsCacheGet(); ok {
		t.Fatal("dropped cache")
	}
}

func TestAsFolderDataDirsIn(t *testing.T) {
	st, dst, old := t.TempDir(), t.TempDir(), t.TempDir()
	mk := func(p string) { os.MkdirAll(filepath.Dir(p), 0o755); os.WriteFile(p, []byte("x"), 0o600) }
	mk(filepath.Join(st, "data-6", "remotool.json"))
	os.MkdirAll(filepath.Join(st, "data-7"), 0o755)
	mk(filepath.Join(st, "data-x", "photo.jpg"))
	mk(filepath.Join(st, "remotool.hist"))
	dataMoveIn(st, dst, "", func(inst string) string { return filepath.Join(old, inst) })
	for _, gone := range []string{"data-6", "data-7", "remotool.hist"} {
		if fileExists(filepath.Join(st, gone)) {
			t.Errorf("%s left in Startup", gone)
		}
	}
	if !fileExists(filepath.Join(st, "data-x", "photo.jpg")) {
		t.Error("a foreign folder was touched")
	}
	if !fileExists(filepath.Join(old, "-6", "remotool.json")) || !fileExists(filepath.Join(dst, "remotool.hist")) {
		t.Error("files were not moved to their data folders")
	}
}

func TestDataMovePortable(t *testing.T) {
	exe, dst := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(exe, "remotool.json"), []byte("live"), 0o600)
	os.MkdirAll(filepath.Join(exe, "data-b", "regbak"), 0o755)
	os.WriteFile(filepath.Join(exe, "data-b", "remotool.json"), []byte("b"), 0o600)
	os.WriteFile(filepath.Join(exe, "data-b", "update.state.tmp"), []byte("t"), 0o600)
	os.WriteFile(filepath.Join(dst, "remotool.json"), []byte("stale"), 0o600)
	other := t.TempDir()
	dataMove(exe, dst, "", func(inst string) string { return filepath.Join(other, inst) }, true)
	if b, _ := os.ReadFile(filepath.Join(dst, "remotool.json")); string(b) != "live" {
		t.Fatalf("portable data lost: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(other, "-b", "remotool.json")); string(b) != "b" || !dirExistsT(filepath.Join(other, "-b", "regbak")) || fileExists(filepath.Join(exe, "data-b")) {
		t.Fatal("instance folder not moved whole")
	}
	dataMove(exe, "", "", func(string) string { return "" }, true)
}

func dirExistsT(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

func TestAsTapMaskBurst(t *testing.T) {
	m := asTapMask(asRun|asTask, "m", "folder")
	m = asTapMask(m, "m", "unlock")
	if m&asFolder == 0 || m&asUnlock == 0 || m&asTask == 0 {
		t.Fatalf("the folder tap was lost: %v", m)
	}
}

func asIdle() bool {
	asJobsMu.Lock()
	defer asJobsMu.Unlock()
	return !asBusy
}

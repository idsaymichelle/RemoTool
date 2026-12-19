package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestT5MvFallbackDropsSymlinks(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("a"), 0o644)
	os.Symlink("a.txt", filepath.Join(src, "lnk"))
	old := mvRename
	mvRename = func(a, b string) error { return os.ErrPermission }
	defer func() { mvRename = old }()
	r := featMv(src, filepath.Join(d, "dst"), false)
	t.Log(r)
	if _, err := os.Lstat(filepath.Join(d, "dst", "lnk")); err != nil {
		if _, e2 := os.Lstat(src); e2 != nil {
			t.Fatal("symlink lost: removed from source, never copied")
		}
	}
}

func TestT5CpSymlinkToDirCopiesNothing(t *testing.T) {
	d := t.TempDir()
	real := filepath.Join(d, "real")
	os.MkdirAll(real, 0o755)
	os.WriteFile(filepath.Join(real, "a.txt"), []byte("a"), 0o644)
	os.Symlink(real, filepath.Join(d, "ln"))
	r := featMv(filepath.Join(d, "ln"), filepath.Join(d, "out"), true)
	_, err := os.Stat(filepath.Join(d, "out"))
	if strings.HasPrefix(r, "copied") && err != nil {
		t.Fatalf("reported %q but %v", r, err)
	}
}

func TestT5SafeNames(t *testing.T) {
	for _, n := range []string{"CON .txt", "LPT¹", "CONIN$", "con.", "aux.tar.gz"} {
		if got := safeFileName(n); !strings.HasPrefix(got, "_") {
			t.Errorf("%q -> %q", n, got)
		}
	}
	long := safeFileName(strings.Repeat("я", 300) + ".txt")
	if len(long) > 255 || !strings.HasSuffix(long, ".txt") || !utf8.ValidString(long) {
		t.Errorf("long: %d bytes %q", len(long), long)
	}
}

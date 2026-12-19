package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeFileName(t *testing.T) {
	for in, want := range map[string]string{
		"../../x.txt": "x.txt", `C:\a\b.doc`: "b.doc", "file.txt:stream": "file.txt_stream",
		"CON": "_CON", "nul.txt": "_nul.txt", "name. . ": "name", "": "file", "..": "file", "a<b>?.png": "a_b__.png",
		"отчёт.pdf": "отчёт.pdf",
	} {
		if got := safeFileName(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestAtomicWriteBackup(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	if err := atomicWriteBak(p, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := atomicWriteBak(p, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	q := filepath.Join(filepath.Dir(p), "other.bin")
	atomicWrite(q, []byte("a"), 0o600)
	atomicWrite(q, []byte("b"), 0o600)
	if fileExists(q + ".bak") {
		t.Fatal("a .bak for an ordinary file")
	}
	if b, _ := os.ReadFile(p + ".bak"); string(b) != "v1" {
		t.Fatalf("bak=%q", b)
	}
	os.WriteFile(p, nil, 0o600)
	if b, _ := readWithBackup(p); string(b) != "v1" {
		t.Fatalf("fallback=%q", b)
	}
}

func TestZipSkipsUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	src := filepath.Join(t.TempDir(), "dir")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "ok.txt"), []byte("hi"), 0o644)
	bad := filepath.Join(src, "locked.db")
	os.WriteFile(bad, []byte("x"), 0o000)
	old := filesDir
	filesDir = t.TempDir()
	t.Cleanup(func() { filesDir = old })
	out, skipped, err := featZipSkip(context.Background(), src)
	if err != nil || len(skipped) != 1 || !strings.HasSuffix(skipped[0], "locked.db") {
		t.Fatal(out, skipped, err)
	}
}

func TestZipCancelled(t *testing.T) {
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("x"), 0o600)
	old := filesDir
	filesDir = t.TempDir()
	defer func() { filesDir = old }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out, _, err := featZipSkip(ctx, src); err == nil || fileExists(out) {
		t.Fatalf("cancelled packing went on: %q %v", out, err)
	}
}

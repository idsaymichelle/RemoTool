package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func wf(t *testing.T, p, c string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
		t.Fatal(err)
	}
}

func rf(p string) string { b, _ := os.ReadFile(p); return string(b) }

func TestFilesMvCpNeverOverwrite(t *testing.T) {
	d := t.TempDir()
	wf(t, d+"/a.txt", "A")
	wf(t, d+"/b.txt", "B")
	if r := featMv(d+"/a.txt", d+"/b.txt", true); !strings.Contains(r, "b (1).txt") {
		t.Fatal(r)
	}
	if rf(d+"/b.txt") != "B" || rf(d+"/b (1).txt") != "A" {
		t.Fatal("cp overwrote or lost data")
	}
	os.Mkdir(d+"/sub", 0o755)
	wf(t, d+"/sub/b.txt", "OLD")
	if r := featMv(d+"/b.txt", d+"/sub", false); !strings.HasPrefix(r, "moved") {
		t.Fatal(r)
	}
	if rf(d+"/sub/b.txt") != "OLD" || rf(d+"/sub/b (1).txt") != "B" || fileExists(d+"/b.txt") {
		t.Fatal("mv overwrote or left the source")
	}
	if r := featMv(d+"/a.txt", d, false); !strings.HasPrefix(r, "already here") {
		t.Fatal(r)
	}
	if r := featMv(d+"/nope", d+"/x", false); !strings.HasPrefix(r, "no such") {
		t.Fatal(r)
	}
}

func TestFilesCpIntoItselfRefused(t *testing.T) {
	d := t.TempDir()
	wf(t, d+"/tree/f.txt", "F")
	os.Mkdir(d+"/tree/in", 0o755)
	for _, cp := range []bool{true, false} {
		if r := featMv(d+"/tree", d+"/tree/in", cp); !strings.HasPrefix(r, "refused") {
			t.Fatalf("cp=%v: %s", cp, r)
		}
	}
	if r := featMv(d+"/tree", d+"/tree/new", true); !strings.HasPrefix(r, "refused") {
		t.Fatal(r)
	}
	os.Symlink(d+"/tree", d+"/tree/link")
	if r := featMv(d+"/tree", d+"/copy", true); !strings.HasPrefix(r, "copied") {
		t.Fatal(r)
	}
	if rf(d+"/copy/f.txt") != "F" || func() bool { fi, e := os.Lstat(d + "/copy/link"); return e != nil || fi.Mode()&os.ModeSymlink == 0 }() {
		t.Fatal("tree copy wrong")
	}
}

func TestFilesMvAcrossVolumes(t *testing.T) {
	d := t.TempDir()
	wf(t, d+"/dir/x/f.txt", "F")
	wf(t, d+"/one.txt", "1")
	old := mvRename
	mvRename = func(string, string) error {
		return errors.New("The system cannot move the file to a different disk drive")
	}
	defer func() { mvRename = old }()
	if r := featMv(d+"/dir", d+"/moved", false); !strings.HasPrefix(r, "moved") {
		t.Fatal(r)
	}
	if rf(d+"/moved/x/f.txt") != "F" || fileExists(d+"/dir") {
		t.Fatal("dir not moved by copy+delete")
	}
	if r := featMv(d+"/one.txt", d+"/two.txt", false); !strings.HasPrefix(r, "moved") || rf(d+"/two.txt") != "1" || fileExists(d+"/one.txt") {
		t.Fatal(r)
	}
}

func TestFilesRmGuard(t *testing.T) {
	for _, p := range []string{"", "/", home(), strings.ToUpper(home()), filepath.Dir(home())} {
		if r := featRm(p); !strings.HasPrefix(r, "refused") {
			t.Fatalf("%q allowed: %s", p, r)
		}
	}
}

func TestFilesCatBinaryAndEncodings(t *testing.T) {
	d := t.TempDir()
	wf(t, d+"/bin", "MZ\x00\x01\x02binary")
	if r := featCat(d + "/bin"); !strings.HasPrefix(r, "binary") {
		t.Fatal(r)
	}
	wf(t, d+"/t.txt", "привет\nмир\n")
	if r := featCat(d + "/t.txt"); r != "привет\nмир" {
		t.Fatal(r)
	}
	wf(t, d+"/empty", "")
	if r := featCat(d + "/empty"); r != "(empty)" {
		t.Fatal(r)
	}
	if r := featCat(d); !strings.HasPrefix(r, "not a file") {
		t.Fatal(r)
	}
	if s, ok := headText([]byte{0xCF, 0xF0, 0xE8, 0xE2, 0xE5, 0xF2}); !ok || s != "Привет" {
		t.Fatal(s, ok)
	}
	u := utf16.Encode([]rune("Ёж"))
	b := []byte{0xFF, 0xFE}
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	if s, ok := headText(b); !ok || s != "Ёж" {
		t.Fatal(s, ok)
	}
	if s, ok := headText([]byte("ab\xd0")); !ok || s != "ab" {
		t.Fatal(s, ok)
	}
}

func TestFilesPreview(t *testing.T) {
	d := t.TempDir()
	var sb strings.Builder
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&sb, "line %d %s\n", i, strings.Repeat("я", 50))
	}
	wf(t, d+"/long.txt", sb.String())
	pv := filePreview(d + "/long.txt")
	lines := strings.Split(pv, "\n")
	if len(lines) != 9 || lines[8] != "…" {
		t.Fatalf("%d lines: %q", len(lines), pv)
	}
	for _, l := range lines {
		if len([]rune(l)) > 32 {
			t.Fatalf("line too wide: %q", l)
		}
	}
	wf(t, d+"/short.txt", "one\r\ntwo")
	if pv := filePreview(d + "/short.txt"); pv != "one\ntwo" {
		t.Fatalf("%q", pv)
	}
	wf(t, d+"/b.bin", "\x00\x01\x02")
	wf(t, d+"/e.txt", "")
	if filePreview(d+"/b.bin") != "" || filePreview(d+"/e.txt") != "" || filePreview(d+"/missing") != "" {
		t.Fatal("binary/empty/missing must give no preview")
	}
}

func TestFilesFindLimits(t *testing.T) {
	d := t.TempDir()
	for i := 0; i < 300; i++ {
		wf(t, fmt.Sprintf("%s/s%d/f%03d.txt", d, i%7, i), "x")
	}
	got, why := findFiles(d, "*.TXT", time.Now().Add(time.Minute), 1000, 100000)
	if len(got) != 300 || why != "" {
		t.Fatal(len(got), why)
	}
	if got, why := findFiles(d, "*.txt", time.Now().Add(-time.Second), 1000, 100000); why == "" || len(got) >= 300 {
		t.Fatalf("expired deadline ignored: %d %q", len(got), why)
	}
	if got, why := findFiles(d, "*.txt", time.Now().Add(time.Minute), 5, 100000); len(got) != 5 || !strings.Contains(why, "too many") {
		t.Fatal(len(got), why)
	}
	old := findLimit
	findLimit = time.Minute
	defer func() { findLimit = old }()
	if r := featFind(d, "f00?.txt"); !strings.HasPrefix(r, "found 10") || strings.Contains(r, "truncated") {
		t.Fatal(r)
	}
	if r := featFind(d, "nothing*"); r != "nothing found" {
		t.Fatal(r)
	}
	if r := featFind(d, "[x"); !strings.HasPrefix(r, "invalid pattern") {
		t.Fatal(r)
	}
}

func TestDiskUsageTree(t *testing.T) {
	d := t.TempDir()
	wf(t, d+"/big/huge.bin", strings.Repeat("x", 5000))
	wf(t, d+"/big/deep/er/x.bin", strings.Repeat("x", 700))
	wf(t, d+"/small.txt", strings.Repeat("y", 10))
	os.Mkdir(d+"/many", 0o755)
	for i := 0; i < 12; i++ {
		wf(t, fmt.Sprintf("%s/many/f%02d", d, i), strings.Repeat("z", 100+i))
	}
	os.Symlink(d+"/big", d+"/link")
	p := &duProg{}
	n := duScan(t.Context(), d, 0, 2, p)
	want := int64(5000 + 700 + 10)
	for i := 0; i < 12; i++ {
		want += int64(100 + i)
	}
	if n.size != want || n.files != 15 || p.files.Load() != 15 {
		t.Fatalf("size %d (want %d) files %d/%d", n.size, want, n.files, p.files.Load())
	}
	if n.kids[0].name != "big" || n.kids[0].size != 5700 {
		t.Fatalf("not sorted by size: %+v", n.kids[0])
	}
	var many *duNode
	for _, k := range n.kids {
		if k.name == "many" {
			many = k
		}
	}
	if many == nil || len(many.kids) != duTop(1) || many.otherN != 12-duTop(1) {
		t.Fatalf("top-N folding: %+v", many)
	}
	out := duRender(n)
	for _, l := range strings.Split(out, "\n") {
		if len([]rune(l)) > 32 {
			t.Fatalf("line wider than 32: %q", l)
		}
	}
	if !strings.Contains(out, "big/") || !strings.Contains(out, "more: ") || strings.Contains(out, "link") {
		t.Fatal(out)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if c := duScan(ctx, d, 0, 2, &duProg{}); c.size != 0 {
		t.Fatalf("cancelled scan kept going: %d", c.size)
	}
}

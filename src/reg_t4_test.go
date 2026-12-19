package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRgBakSameSecond(t *testing.T) {
	dir := t.TempDir()
	p := rgPath{Root: "HKLM", Sub: `SOFTWARE\Foo`, W32: true}
	tm := time.Date(2026, 12, 4, 15, 30, 0, 0, time.Local)
	n := rgBakName(tm, p)
	n2 := rgBakName(tm, p, 2)
	os.WriteFile(filepath.Join(dir, n), nil, 0o600)
	os.WriteFile(filepath.Join(dir, n2), nil, 0o600)
	l := rgBakList(dir)
	if len(l) != 2 {
		t.Fatal(len(l))
	}
	for _, b := range l {
		if !b.W32 {
			t.Errorf("%s lost W32 flag (label %q)", filepath.Base(b.File), b.Label)
		}
	}
	sid := rgPath{Root: "HKU", Sub: `S-1-5-21-1001`}
	os.WriteFile(filepath.Join(dir, rgBakName(tm.Add(time.Second), sid)), nil, 0o600)
	for _, b := range rgBakList(dir) {
		if strings.Contains(b.File, "S-1-5") && (b.Seq != 1 || !strings.HasSuffix(b.Label, "S-1-5-21-1001")) {
			t.Errorf("SID name read as counter: label %q seq %d", b.Label, b.Seq)
		}
	}
	os.Remove(filepath.Join(dir, rgBakName(tm.Add(time.Second), sid)))
	rgRotate(dir, 1)
	if _, err := os.Stat(filepath.Join(dir, n2)); err != nil {
		t.Errorf("rotate(keep=1) deleted the NEWER same-second backup %s", n2)
	}
}

func TestRgExportAllTypes(t *testing.T) {
	f := rgFake{}
	f.install(t)
	odd := []byte{0x00, 0xd8, 0, 0}
	f.key(`HKCU\Zz`,
		"", uint32(rgSZ), rgU16(""),
		"empty", uint32(rgSZ), rgU16(""),
		"nodata", uint32(rgSZ), []byte{},
		`q"uo\te`, uint32(rgSZ), rgU16(`a"b\c`),
		"multi", uint32(rgMulti), rgMultiBytes([]string{"a", "b"}),
		"multiempty", uint32(rgMulti), []byte{0, 0},
		"multimid", uint32(rgMulti), []byte{'a', 0, 0, 0, 0, 0, 'b', 0, 0, 0, 0, 0},
		"bin0", uint32(rgBin), []byte{0, 0, 0},
		"binempty", uint32(rgBin), []byte{},
		"dw", uint32(rgDword), []byte{1, 0, 0, 0},
		"qw", uint32(rgQword), []byte{1, 2, 3, 4, 5, 6, 7, 8},
		"exp", uint32(rgExpand), rgU16("%PATH%"),
		"surr", uint32(rgSZ), odd,
		"nl", uint32(rgSZ), rgU16("a\r\nb"),
		"none", uint32(0), []byte{1},
	)
	txt, n, _, err := rgExportText(rgPath{Root: "HKCU", Sub: "Zz"}, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("n=%d\n%s", n, txt)
	hs, nv, err := rgRegHeaders(txt)
	if err != nil || len(hs) != 1 {
		t.Fatal(err, hs)
	}
	t.Log("counted vals", nv, "of", n)
	if nv != n {
		t.Errorf("import counts %d value lines, export wrote %d", nv, n)
	}
	for _, in := range [][]byte{rgRegEncode(txt), append([]byte("\xef\xbb\xbf"), txt...), []byte(txt), []byte("REGEDIT4\r\n\r\n[HKEY_CURRENT_USER\\X]\r\n")} {
		if _, _, err := rgRegHeaders(rgRegDecode(in)); err != nil {
			t.Errorf("%q: %v", in[:6], err)
		}
	}
}

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

type rgFakeKey struct {
	vals  map[string]rgValue
	order []string
	name  string
}

type rgFake map[string]*rgFakeKey

func rgFkey(p rgPath) string { return strings.ToLower(p.String()) }

func (f rgFake) key(path string, vals ...any) {
	p, _ := rgParsePath(path)
	k := &rgFakeKey{vals: map[string]rgValue{}, name: p.String()}
	for i := 0; i+2 < len(vals)+1 && i+2 <= len(vals); i += 3 {
		name, typ, data := vals[i].(string), vals[i+1].(uint32), vals[i+2].([]byte)
		k.vals[name] = rgValue{Type: typ, Data: data, Size: len(data)}
		k.order = append(k.order, name)
	}
	f[rgFkey(p)] = k
	for q := p.Parent(); q.Sub != ""; q = q.Parent() {
		if f[rgFkey(q)] == nil {
			f[rgFkey(q)] = &rgFakeKey{vals: map[string]rgValue{}, name: q.String()}
		}
	}
}

func (f rgFake) install(t *testing.T) {
	old, oldRole, oldBak, oldFav := rgBE, rgRole, rgBakDir, rgFavFile
	rgBE = rgBackend{
		List: func(p rgPath) (rgKeyInfo, error) {
			k := f[rgFkey(p)]
			if k == nil {
				return rgKeyInfo{}, rgErrno(2)
			}
			info := rgKeyInfo{Last: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
			for _, n := range k.order {
				info.Vals = append(info.Vals, rgValHdr{n, k.vals[n].Type})
			}
			pre := rgFkey(p) + `\`
			for key := range f {
				if rest, ok := strings.CutPrefix(key, pre); ok && !strings.Contains(rest, `\`) {
					info.Subs = append(info.Subs, f[key].name[len(pre):])
				}
			}
			return info, nil
		},
		Get: func(p rgPath, name string) (rgValue, error) {
			if k := f[rgFkey(p)]; k != nil {
				if v, ok := k.vals[name]; ok {
					return v, nil
				}
			}
			return rgValue{}, rgErrno(2)
		},
		Set: func(p rgPath, name string, typ uint32, data []byte) error {
			k := f[rgFkey(p)]
			if k == nil {
				return rgErrno(2)
			}
			if _, ok := k.vals[name]; !ok {
				k.order = append(k.order, name)
			}
			k.vals[name] = rgValue{Type: typ, Data: data, Size: len(data)}
			return nil
		},
	}
	t.Cleanup(func() { rgBE, rgRole, rgBakDir, rgFavFile, rgSt = old, oldRole, oldBak, oldFav, map[int64]*rgState{} })
	rgRole = func() string { return roleOwner }
	rgSt = map[int64]*rgState{}
	bak := filepath.Join(t.TempDir(), "regbak")
	rgBakDir = func() string { return bak }
	dir := t.TempDir()
	rgFavFile = func() string { return filepath.Join(dir, "fav.json") }
}

func rgP(t *testing.T, s string) rgPath {
	t.Helper()
	p, err := rgParsePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRegParsePath(t *testing.T) {
	for in, want := range map[string]string{
		`HKLM\SOFTWARE\Foo`:                          `HKLM\SOFTWARE\Foo`,
		`HKEY_LOCAL_MACHINE\SOFTWARE\Foo`:            `HKLM\SOFTWARE\Foo`,
		`Computer\HKEY_CURRENT_USER\Software`:        `HKCU\Software`,
		`Компьютер\HKEY_CLASSES_ROOT\.txt`:           `HKCR\.txt`,
		`"HKLM\SOFTWARE\Foo\"`:                       `HKLM\SOFTWARE\Foo`,
		`  hkcu/Software/Microsoft  `:                `HKCU\Software\Microsoft`,
		`HKLM:\SOFTWARE`:                             `HKLM\SOFTWARE`,
		`HKU\\.DEFAULT\\Control Panel`:               `HKU\.DEFAULT\Control Panel`,
		`HKEY_CURRENT_CONFIG`:                        `HKCC`,
		`HKLM\SOFTWARE\Classes\MIME\application/x-a`: `HKLM\SOFTWARE\Classes\MIME\application/x-a`,
		`HKEY_USERS\S-1-5-18`:                        `HKU\S-1-5-18`,
		`‘HKCU\x’`:                                   ``,
	} {
		p, err := rgParsePath(in)
		if want == "" {
			if err == nil {
				t.Errorf("%q: expected an error", in)
			}
			continue
		}
		if err != nil || p.String() != want {
			t.Errorf("%q → %v %v, want %q", in, p, err, want)
		}
	}
	for _, bad := range []string{"", "   ", `C:\Windows`, `HKPD\x`, `SOFTWARE\Foo`} {
		if _, err := rgParsePath(bad); err == nil {
			t.Errorf("%q must give an error", bad)
		}
	}
}

func TestRegPathOps(t *testing.T) {
	p := rgP(t, `HKLM\SOFTWARE\A\B`)
	if p.Leaf() != "B" || p.Parent().String() != `HKLM\SOFTWARE\A` || p.Depth() != 3 || p.Child("C").String() != `HKLM\SOFTWARE\A\B\C` {
		t.Fatal("path ops")
	}
	if rgP(t, "HKLM").Parent().String() != "HKLM" || rgP(t, "HKLM").Leaf() != "" {
		t.Fatal("root ops")
	}
	if !rgP(t, `HKLM\software\a\b\c`).under(rgP(t, `HKLM\SOFTWARE\A`)) || rgP(t, `HKLM\SOFTWARE\AB`).under(rgP(t, `HKLM\SOFTWARE\A`)) {
		t.Fatal("under")
	}
	if got := (rgPath{"HKLM", `SOFTWARE\Foo`, true}).Full(); got != `HKEY_LOCAL_MACHINE\SOFTWARE\WOW6432Node\Foo` {
		t.Fatal(got)
	}
	if got := (rgPath{"HKLM", `SOFTWARE\Foo`, false}).Full(); got != `HKEY_LOCAL_MACHINE\SOFTWARE\Foo` {
		t.Fatal(got)
	}
	if got := (rgPath{"HKCU", `Software`, true}).Full(); got != `HKEY_CURRENT_USER\Software` {
		t.Fatal(got)
	}
}

func TestRegRules(t *testing.T) {
	for _, s := range []string{`HKLM\SAM`, `HKLM\sam\SAM\Domains`, `HKLM\SECURITY\Policy`, `HKLM\BCD00000000\Objects`} {
		if rgWriteBlocked(rgP(t, s)) == "" {
			t.Errorf("%s must be blocked", s)
		}
		if rgWriteDenied(roleOwner, rgP(t, s)) == "" {
			t.Errorf("%s: not allowed for the owner either", s)
		}
	}
	if rgWriteBlocked(rgP(t, `HKCU\SAM`)) != "" || rgWriteBlocked(rgP(t, `HKLM\SOFTWARE\SAM`)) != "" {
		t.Error("only top-level HKLM\\SAM is blocked")
	}
	for _, s := range []string{"HKLM", "HKCU", "HKCR", "HKU", "HKCC", `HKLM\SOFTWARE`, `HKLM\SYSTEM`, `HKU\.DEFAULT`, `HKCU\Software`} {
		if rgDeleteBlocked(rgP(t, s)) == "" {
			t.Errorf("deleting %s is not allowed", s)
		}
	}
	for _, s := range []string{`HKLM\SOFTWARE\Foo`, `HKCU\Software\Foo`, `HKCR\.txt`, `HKU\.DEFAULT\X`} {
		if rgDeleteBlocked(rgP(t, s)) != "" {
			t.Errorf("deleting %s is allowed", s)
		}
	}
	for s, want := range map[string]bool{`HKLM\SYSTEM\CurrentControlSet\Services`: true, `HKLM\system\controlset001\x`: true,
		`HKLM\SYSTEM\Setup`: false, `HKCU\SYSTEM\CurrentControlSet`: false, `HKLM\SOFTWARE\CurrentControlSet`: false} {
		if rgSystemKey(rgP(t, s)) != want {
			t.Errorf("system %s: expected %v", s, want)
		}
	}
	if rgWriteDenied(roleViewer, rgP(t, `HKCU\Software`)) == "" || rgWriteDenied("", rgP(t, `HKCU\Software`)) == "" {
		t.Error("viewer writes")
	}
	if rgWriteDenied(roleOperator, rgP(t, `HKCU\Software`)) != "" || rgWriteDenied(roleOperator, rgP(t, `HKLM\SOFTWARE`)) == "" {
		t.Error("operator: HKCU only")
	}
	if rgWriteDenied(roleOwner, rgP(t, `HKLM\SOFTWARE\x`)) != "" {
		t.Error("owner writes to HKLM")
	}
	if !rgView32Matters(rgP(t, `HKLM\software\x`)) || rgView32Matters(rgP(t, `HKCU\Software`)) || rgView32Matters(rgP(t, `HKLM\SYSTEM`)) {
		t.Error("the 32-bit view is only for HKLM\\SOFTWARE")
	}
}

func rgW(s string) []byte { return rgU16(s) }

func TestRegRegValueExact(t *testing.T) {
	long := make([]byte, 30)
	line1 := `"Foo"=hex:` + strings.Repeat("00,", 22) + "\\\r\n  "
	line2 := strings.Repeat("00,", 7) + "00"
	cases := []struct {
		name string
		typ  uint32
		data []byte
		want string
	}{
		{"a", rgSZ, rgW("hi"), `"a"="hi"`},
		{"", rgSZ, rgW("def"), `@="def"`},
		{`q"x\y`, rgSZ, rgW(`C:\a "b"`), `"q\"x\\y"="C:\\a \"b\""`},
		{"e", rgSZ, rgW(""), `"e"=""`},
		{"n", rgSZ, []byte{'a', 0}, `"n"=hex(1):61,00`},
		{"d", rgDword, []byte{0x2a, 0, 0, 0}, `"d"=dword:0000002a`},
		{"d2", rgDword, []byte{0xff, 0xff, 0xff, 0xff}, `"d2"=dword:ffffffff`},
		{"db", rgDword, []byte{1, 2}, `"db"=hex(4):01,02`},
		{"b", rgBin, []byte{1, 0xab, 0xff}, `"b"=hex:01,ab,ff`},
		{"be", rgBin, nil, `"be"=hex:`},
		{"x", rgExpand, rgW("%A%"), `"x"=hex(2):25,00,41,00,25,00,00,00`},
		{"m", rgMulti, rgMultiBytes([]string{"a", "b"}), `"m"=hex(7):61,00,00,00,62,00,00,00,00,00`},
		{"q", rgQword, []byte{1, 2, 3, 4, 5, 6, 7, 8}, `"q"=hex(b):01,02,03,04,05,06,07,08`},
		{"r", 8, []byte{9}, `"r"=hex(8):09`},
		{"z", 0, []byte{1}, `"z"=hex(0):01`},
		{"Foo", rgBin, long, line1 + line2},
	}
	for _, c := range cases {
		if got := rgRegValue(c.name, c.typ, c.data); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	got := rgRegValue("LongNameForValue", rgBin, make([]byte, 200))
	for i, l := range strings.Split(got, "\r\n") {
		if len(l) > 78 || (i > 0 && !strings.HasPrefix(l, "  ")) {
			t.Errorf("line %d: %q", i, l)
		}
	}
	if lines := strings.Split(got, "\r\n"); len(lines[1]) != 2+25*3+1 {
		t.Errorf("continuation: %d characters", len(lines[1]))
	}
	if strings.HasSuffix(got, ",") || strings.HasSuffix(got, `\`) {
		t.Error("the tail must not end with a comma or a backslash")
	}
}

func TestRegRegEncodeBOM(t *testing.T) {
	b := rgRegEncode("A\r\nя😀")
	want := []byte{0xFF, 0xFE, 'A', 0, '\r', 0, '\n', 0, 0x4f, 0x04, 0x3d, 0xd8, 0x00, 0xde}
	if string(b) != string(want) {
		t.Fatalf("%x", b)
	}
	if rgRegDecode(b) != "A\r\nя😀" {
		t.Fatal("roundtrip")
	}
	if rgRegDecode([]byte("REGEDIT4\r\n")) != "REGEDIT4\r\n" || rgRegDecode([]byte("\xef\xbb\xbfx")) != "x" {
		t.Fatal("ansi/utf8 bom")
	}
}

func TestRegExportHeadersRoundtrip(t *testing.T) {
	f := rgFake{}
	f.install(t)
	f.key(`HKCU\Software\App`, "", uint32(rgSZ), rgW("d"), "n", uint32(rgDword), []byte{5, 0, 0, 0})
	f.key(`HKCU\Software\App\Sub`)
	f.key(`HKCU\Software\App\Sub\Deep`, "b", uint32(rgBin), []byte{1, 2})
	text, n, _, err := rgExportText(rgP(t, `HKCU\Software\App`), time.Now().Add(time.Minute))
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
	want := rgRegHead +
		"[HKEY_CURRENT_USER\\Software\\App]\r\n@=\"d\"\r\n\"n\"=dword:00000005\r\n\r\n" +
		"[HKEY_CURRENT_USER\\Software\\App\\Sub]\r\n\r\n" +
		"[HKEY_CURRENT_USER\\Software\\App\\Sub\\Deep]\r\n\"b\"=hex:01,02\r\n\r\n"
	if text != want {
		t.Fatalf("got %q", text)
	}
	hs, nv, err := rgRegHeaders(rgRegDecode(rgRegEncode(text)))
	if err != nil || len(hs) != 3 || nv != 3 || hs[2].P.String() != `HKCU\Software\App\Sub\Deep` {
		t.Fatal(hs, nv, err)
	}
	if tops := rgTopKeys(hs); len(tops) != 1 || tops[0].String() != `HKCU\Software\App` {
		t.Fatal(tops)
	}
	f.key(`HKLM\SOFTWARE\X`)
	p := rgP(t, `HKLM\SOFTWARE\X`)
	p.W32 = true
	f[rgFkey(p)] = f[rgFkey(rgP(t, `HKLM\SOFTWARE\X`))]
	text, _, _, _ = rgExportText(p, time.Now().Add(time.Minute))
	if !strings.Contains(text, `[HKEY_LOCAL_MACHINE\SOFTWARE\WOW6432Node\X]`) {
		t.Fatal(text)
	}
}

func TestRegExportCaps(t *testing.T) {
	f := rgFake{}
	f.install(t)
	k := &rgFakeKey{vals: map[string]rgValue{}}
	for i := 0; i < 5001; i++ {
		n := "v" + strconv.Itoa(i)
		k.vals[n] = rgValue{Type: rgDword, Data: []byte{1, 0, 0, 0}, Size: 4}
		k.order = append(k.order, n)
	}
	k.name = `HKCU\Big`
	f[rgFkey(rgP(t, `HKCU\Big`))] = k
	if _, _, _, err := rgExportText(rgP(t, `HKCU\Big`), time.Now().Add(time.Minute)); !errors.Is(err, errRgBig) {
		t.Fatalf("5000 values: %v", err)
	}
	f.key(`HKCU\Fat`)
	fk := f[rgFkey(rgP(t, `HKCU\Fat`))]
	for i := 0; i < 5; i++ {
		n := "b" + strconv.Itoa(i)
		fk.vals[n] = rgValue{Type: rgBin, Data: make([]byte, 200000), Size: 200000}
		fk.order = append(fk.order, n)
	}
	if _, _, _, err := rgExportText(rgP(t, `HKCU\Fat`), time.Now().Add(time.Minute)); !errors.Is(err, errRgBig) {
		t.Fatalf("2 MB: %v", err)
	}
	if _, _, _, err := rgExportText(rgP(t, `HKCU\Nope`), time.Now().Add(time.Minute)); err == nil {
		t.Fatal("no key")
	}
}

func TestRegRegHeadersErrors(t *testing.T) {
	for _, bad := range []string{"", "hello\n[HKCU\\x]", rgRegHead, "Windows Registry Editor Version 5.00\r\n\r\n[Foo\\x]\r\n"} {
		if _, _, err := rgRegHeaders(bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
	hs, _, err := rgRegHeaders("REGEDIT4\r\n\r\n[-HKEY_CURRENT_USER\\Software\\Gone]\r\n")
	if err != nil || len(hs) != 1 || !hs[0].Del || hs[0].P.String() != `HKCU\Software\Gone` {
		t.Fatal(hs, err)
	}
}

func TestRegEncodeInput(t *testing.T) {
	ok := func(typ uint32, in string, want []byte) {
		t.Helper()
		got, err := rgEncode(typ, in)
		if err != nil || string(got) != string(want) {
			t.Errorf("type %d %q → %x %v, want %x", typ, in, got, err, want)
		}
	}
	bad := func(typ uint32, in, frag string) {
		t.Helper()
		_, err := rgEncode(typ, in)
		if err == nil || !strings.Contains(err.Error(), frag) {
			t.Errorf("type %d %q → %v, want error with %q", typ, in, err, frag)
		}
	}
	ok(rgSZ, "привет", rgU16("привет"))
	ok(rgSZ, `""`, []byte{0, 0})
	ok(rgExpand, "%A%", rgU16("%A%"))
	ok(rgDword, "42", []byte{42, 0, 0, 0})
	ok(rgDword, " 0xFF ", []byte{255, 0, 0, 0})
	ok(rgDword, "4294967295", []byte{255, 255, 255, 255})
	bad(rgDword, "4294967296", "0 to 4294967295")
	bad(rgDword, "-1", "integer")
	bad(rgDword, "abc", "integer")
	bad(rgDword, "0x", "integer")
	ok(rgQword, "0x0102030405060708", []byte{8, 7, 6, 5, 4, 3, 2, 1})
	ok(rgQword, "18446744073709551615", []byte{255, 255, 255, 255, 255, 255, 255, 255})
	bad(rgQword, "18446744073709551616", "0 to 18446744073709551615")
	ok(rgMulti, "a\r\n\nb\n", rgMultiBytes([]string{"a", "b"}))
	ok(rgBin, "0A ff 10", []byte{0x0a, 0xff, 0x10})
	ok(rgBin, "hex:01,02,0x03", []byte{1, 2, 3})
	ok(rgBin, "0a0b", []byte{0x0a, 0x0b})
	ok(rgBin, "-", []byte{})
	bad(rgBin, "0A F", "odd")
	bad(rgBin, "0A GG", "not a hex digit")
	if rgEditable(8) || rgEditable(6) || rgEditable(5) || !rgEditable(rgQword) || !rgEditable(0) {
		t.Error("editable")
	}
	if got := rgMultiItems(rgMultiBytes([]string{"x", "yy"})); len(got) != 2 || got[1] != "yy" {
		t.Error(got)
	}
	if len(rgMultiItems(rgMultiBytes(nil))) != 0 {
		t.Error("empty multi")
	}
}

func TestRegHexDumpAndCard(t *testing.T) {
	d := make([]byte, 20)
	for i := range d {
		d[i] = byte(i)
	}
	want := "0000: 00 01 02 03 04 05 06 07\n0008: 08 09 0a 0b 0c 0d 0e 0f\n0010: 10 11 12 13"
	if got := rgHexDump(d, 0); got != want {
		t.Fatalf("%q", got)
	}
	if got := rgHexDump(d, 1); got != "0000: 00 01 02 03 04 05 06 07\n… 12 B more" {
		t.Fatalf("%q", got)
	}
	body, long := rgCardBody(rgValue{Type: rgDword, Data: []byte{0x2a, 0, 0, 0}})
	if body != "dec: 42\nhex: 0x0000002a" || long {
		t.Fatal(body)
	}
	body, _ = rgCardBody(rgValue{Type: rgQword, Data: []byte{1, 0, 0, 0, 0, 0, 0, 0}})
	if body != "dec: 1\nhex: 0x0000000000000001" {
		t.Fatal(body)
	}
	body, long = rgCardBody(rgValue{Type: rgSZ, Data: rgU16(strings.Repeat("я", 100))})
	if long || len(strings.Split(body, "\n")) != 4 {
		t.Fatal(body)
	}
	body, long = rgCardBody(rgValue{Type: rgSZ, Data: rgU16(strings.Repeat("w", 32*30))})
	if !long || !strings.HasSuffix(body, "…") {
		t.Fatal("long string")
	}
	for _, l := range strings.Split(body, "\n") {
		if utf8.RuneCountInString(l) > 32 {
			t.Fatal(l)
		}
	}
	_, long = rgCardBody(rgValue{Type: rgBin, Data: make([]byte, 500)})
	if !long {
		t.Fatal("long binary")
	}
	for _, l := range strings.Split(rgHexDump(make([]byte, 1<<20), 0), "\n")[:3] {
		if len(l) > 32 {
			t.Fatal(l)
		}
	}
	if rgPreview(rgValue{Type: rgBin, Data: nil}) != " (0 B)" || rgPreview(rgValue{Type: rgDword, Data: []byte{9, 0, 0, 0}}) != "9" ||
		rgPreview(rgValue{Type: rgSZ, Data: rgU16("a\nb")}) != "a b" {
		t.Fatal("preview")
	}
	if rgFiletime(132539328000000000).UTC().Format("2006-01-02") != "2021-01-01" || !rgFiletime(0).IsZero() {
		t.Fatal("filetime")
	}
}

func TestRegScreens(t *testing.T) {
	f := rgFake{}
	f.install(t)
	long := strings.Repeat("ДлинноеИмя", 30)
	var vals []any
	for i := 0; i < 20; i++ {
		vals = append(vals, long+strconv.Itoa(i), uint32(rgSZ), rgU16(strings.Repeat("значение ", 40)))
	}
	vals = append(vals, "", uint32(rgDword), []byte{1, 0, 0, 0}, "bin", uint32(rgBin), make([]byte, 500), "ro", uint32(8), []byte{1})
	f.key(`HKLM\SOFTWARE\Test`, vals...)
	for i := 0; i < 25; i++ {
		f.key(`HKLM\SOFTWARE\Test\` + long + strconv.Itoa(i))
	}
	st := rgStOf(1)
	rgChat = 1
	oldPC, oldAU := panelChat, authUser
	panelChat, authUser = 1, 1
	defer func() { panelChat, authUser = oldPC, oldAU }()
	checks := func(name string) {
		t.Helper()
		text, rows := rgScreen("")
		checkScreen(t, name, text, rows)
	}
	text, rows := rgScreen("0")
	checkScreen(t, "rg:0", text, rows)
	if !strings.Contains(kbJSON(rows), "rg:r:4") || !strings.Contains(kbJSON(rows), "rg:f:10") {
		t.Fatal("start without roots/favorites")
	}
	st.cur = rgP(t, `HKLM\SOFTWARE\Test`)
	for pg := 0; pg < 3; pg++ {
		st.pg = pg
		checks("key")
	}
	st.pg = 0
	_, rows = rgScreen("")
	if n := strings.Count(kbJSON(rows), `"rg:k:`); n != 10 {
		t.Fatalf("subkeys on the page %d", n)
	}
	if n := strings.Count(kbJSON(rows), `"rg:v:`); n != 8 {
		t.Fatalf("values on the page %d", n)
	}
	if !strings.Contains(kbJSON(rows), "32-bit") {
		t.Error("the 32-bit toggle is needed in HKLM\\SOFTWARE")
	}
	if r := rgButton(1, "k:99"); r == "" {
		t.Error("a stale index must give a toast")
	}
	rgButton(1, "v:0")
	if st.mode != "val" || st.vname != "" {
		t.Fatal(st.mode, st.vname)
	}
	checks("val default")
	for _, n := range []string{"bin", "ro", long + "0"} {
		st.mode, st.vname = "val", n
		checks("val " + n[:min(3, len(n))])
	}
	st.mode = "nt"
	checks("nt")
	st.mode = ""
	st.cur = rgP(t, `HKLM`)
	checks("hklm")
	st.cur = rgP(t, `HKCU\Missing`)
	checks("err")
	st.cur = rgP(t, `HKLM\SOFTWARE\Test`)
	rgRole = func() string { return roleViewer }
	_, rows = rgScreen("")
	if j := kbJSON(rows); strings.Contains(j, "rg:nv") || strings.Contains(j, "rg:dk") {
		t.Error("viewer sees write buttons")
	}
	st.mode, st.vname = "val", ""
	_, rows = rgScreen("")
	if j := kbJSON(rows); strings.Contains(j, "rg:ve") || strings.Contains(j, "rg:vd") {
		t.Error("viewer sees value buttons")
	}
	if rgButton(1, "nv") == "" || rgButton(1, "dk") == "" || rgButton(1, "bk") == "" {
		t.Error("viewer: writing and backups must be refused")
	}
	rgRole = func() string { return roleOwner }
	st.mode = ""
	if !strings.Contains(rgButton(1, "star"), "added") || !rgIsFav(st.cur) {
		t.Fatal("star add")
	}
	text, rows = rgScreen("0")
	checkScreen(t, "rg:0 fav", text, rows)
	if !strings.Contains(kbJSON(rows), "rg:u:0") {
		t.Fatal("favorites are not shown")
	}
	st.cur, st.mode = rgP(t, `HKLM\SOFTWARE\Test`), ""
	if !strings.Contains(rgButton(1, "star"), "removed") || rgIsFav(st.cur) {
		t.Fatal("star remove")
	}
	rgGoPath(1, `Computer\HKEY_LOCAL_MACHINE\SOFTWARE\Test`)
	if st.cur.String() != `HKLM\SOFTWARE\Test` {
		t.Fatal(st.cur)
	}
	st.sr = []rgHit{{rgP(t, `HKLM\SOFTWARE\Test`), long, true}, {rgP(t, `HKLM\SOFTWARE\Test\`+long+"1"), "", false}}
	for i := 0; i < 12; i++ {
		st.sr = append(st.sr, st.sr[1])
	}
	st.mode, st.srQ = "sr", long
	checks("search")
	st.srPg = 1
	checks("search p2")
	st.mode = "busy"
	checks("busy")
}

func TestRegSearch(t *testing.T) {
	f := rgFake{}
	f.install(t)
	f.key(`HKCU\S`, "alpha", uint32(rgSZ), rgW("nothing"), "num", uint32(rgDword), []byte{0x2a, 0, 0, 0})
	f.key(`HKCU\S\Foo`, "x", uint32(rgSZ), rgW("Contains NEEDLE here"))
	f.key(`HKCU\S\Foo\needle-key`)
	f.key(`HKCU\S\a\b\c\d\e\f\g`, "needle", uint32(rgBin), []byte{1})
	f.key(`HKCU\S\a\b\c\d\e\f`, "needle2", uint32(rgBin), []byte{1})
	hits, to := rgSearch(rgP(t, `HKCU\S`), "needle", time.Now().Add(time.Minute))
	if to || len(hits) != 3 {
		t.Fatalf("%v %v", hits, to)
	}
	hits, _ = rgSearch(rgP(t, `HKCU\S`), "42", time.Now().Add(time.Minute))
	if len(hits) != 1 || hits[0].Val != "num" {
		t.Fatal("search by number", hits)
	}
	if _, to := rgSearch(rgP(t, `HKCU\S`), "needle", time.Now().Add(-time.Second)); !to {
		t.Fatal("timeout")
	}
	for i := 0; i < 80; i++ {
		f.key(`HKCU\S\many\k`+strconv.Itoa(i), "needle", uint32(rgSZ), rgW("x"))
	}
	if hits, _ := rgSearch(rgP(t, `HKCU\S\many`), "needle", time.Now().Add(time.Minute)); len(hits) != 50 {
		t.Fatalf("limit 50, got %d", len(hits))
	}
}

func TestRegBackupRotateAndName(t *testing.T) {
	dir := t.TempDir()
	tm := time.Date(2026, 12, 4, 15, 30, 0, 0, time.Local)
	for i := 0; i < 60; i++ {
		name := rgBakName(tm.Add(time.Duration(i)*time.Second), rgP(t, `HKLM\SOFTWARE\Foo`))
		os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600)
	}
	os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o600)
	rgRotate(dir, 50)
	l := rgBakList(dir)
	if len(l) != 50 {
		t.Fatalf("%d", len(l))
	}
	if !l[0].Time.Equal(tm.Add(59*time.Second)) || !l[49].Time.Equal(tm.Add(10*time.Second)) {
		t.Fatal("the oldest were not the ones deleted")
	}
	if l[0].Label != "HKLM_SOFTWARE_Foo" || l[0].W32 {
		t.Fatal(l[0].Label)
	}
	p := rgP(t, `HKLM\SOFTWARE\Foo`)
	p.W32 = true
	n := rgBakName(tm, p)
	if n != "20261204-153000_HKLM_SOFTWARE_Foo~32.reg" {
		t.Fatal(n)
	}
	os.WriteFile(filepath.Join(dir, n), nil, 0o600)
	if b := rgBakList(dir); !b[len(b)-1].W32 && !b[0].W32 {
		found := false
		for _, x := range b {
			found = found || x.W32
		}
		if !found {
			t.Fatal("w32 not recognized")
		}
	}
	if long := rgBakName(tm, rgP(t, `HKCU\`+strings.Repeat("Ж", 300))); utf8.RuneCountInString(long) > 130 || strings.ContainsAny(long, `\/:*?"<>|`) {
		t.Fatal("long name", long)
	}
}

func TestRegBackupRun(t *testing.T) {
	f := rgFake{}
	f.install(t)
	f.key(`HKCU\B`, "a", uint32(rgSZ), rgW("1"))
	oldRun := rgRunReg
	defer func() { rgRunReg = oldRun }()
	var calls [][]string
	rgRunReg = func(args ...string) error {
		calls = append(calls, args)
		return os.WriteFile(args[2], []byte("x"), 0o600)
	}
	p, err := rgBackup(rgP(t, `HKCU\B`))
	if err != nil || !strings.HasSuffix(p, ".reg") || len(calls) != 1 {
		t.Fatal(p, err)
	}
	if c := calls[0]; c[0] != "export" || c[1] != `HKCU\B` || c[3] != "/y" || c[4] != "/reg:64" {
		t.Fatal(c)
	}
	w := rgP(t, `HKLM\SOFTWARE\B`)
	w.W32 = true
	f[rgFkey(w)] = &rgFakeKey{vals: map[string]rgValue{}, name: w.String()}
	if _, err := rgBackup(w); err != nil || calls[1][4] != "/reg:32" {
		t.Fatal(err, calls)
	}
	if p2, _ := rgBackup(rgP(t, `HKCU\B`)); p2 == p {
		t.Fatal("backup names collided")
	}
	if p, err := rgBackup(rgP(t, `HKCU\Missing`)); p != "" || err != nil {
		t.Fatal(p, err)
	}
	rgRunReg = func(args ...string) error { return &rgRegErr{1, "boom"} }
	if _, err := rgBackup(rgP(t, `HKCU\B`)); err == nil {
		t.Fatal("the error must propagate")
	}
}

func TestRegFavorites(t *testing.T) {
	oldFav := rgFavFile
	defer func() { rgFavFile = oldFav }()
	favDir := t.TempDir()
	rgFavFile = func() string { return filepath.Join(favDir, "d", "fav.json") }
	p := rgP(t, `HKLM\SOFTWARE\X`)
	w := p
	w.W32 = true
	if a, err := rgFavToggle(p); !a || err != nil {
		t.Fatal(a, err)
	}
	if a, _ := rgFavToggle(w); !a {
		t.Fatal("32-bit is a separate entry")
	}
	l := rgFavLoad()
	if len(l) != 2 || l[1] != `32|HKLM\SOFTWARE\X` {
		t.Fatal(l)
	}
	if q, ok := rgFavPath(l[1]); !ok || !q.W32 || q.String() != p.String() {
		t.Fatal(q)
	}
	if a, _ := rgFavToggle(p); a || len(rgFavLoad()) != 1 || !rgIsFav(w) || rgIsFav(p) {
		t.Fatal("toggle off")
	}
	for i := 0; i < rgFavMax+3; i++ {
		rgFavToggle(rgP(t, `HKCU\F`+strconv.Itoa(i)))
	}
	if len(rgFavLoad()) != rgFavMax {
		t.Fatal(len(rgFavLoad()))
	}
}

func TestRegCallbackAndLabelBounds(t *testing.T) {
	for _, r := range rgNewTypes {
		if utf8.RuneCountInString(r.Label) > 40 {
			t.Error(r.Label)
		}
	}
	for _, b := range rgBuiltin {
		if utf8.RuneCountInString(b.Label) > 12 {
			t.Errorf("%q longer than 12 for a shared row", b.Label)
		}
		if b.P.Root == "" || rgWriteBlocked(b.P) != "" {
			t.Error(b)
		}
	}
	for _, d := range []string{"rg:sg:49", "rg:b:49", "rg:bp:99", "rg:sp:99", "rg:u:29", "rg:k:19999", "rg:v:19999", "rg:p:99999"} {
		if len(d) > 64 {
			t.Error(d)
		}
	}
	if got := rgShort(`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, 20); utf8.RuneCountInString(got) != 20 || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, `\Advanced`) {
		t.Error(got)
	}
}

func TestRegErrnoFriendly(t *testing.T) {
	if !strings.Contains(rgFriendly(rgErrno(5)), "administrator") || !strings.Contains(rgFriendly(rgErrno(2)), "not found") {
		t.Fatal("messages")
	}
	if rgFriendly(errors.New("x")) != "x" {
		t.Fatal("generic")
	}
}

func TestRegMutateAndUndo(t *testing.T) {
	f := rgFake{}
	f.install(t)
	f.key(`HKCU\M`, "a", uint32(rgSZ), rgW("old"))
	oldRun := rgRunReg
	defer func() { rgRunReg = oldRun }()
	var calls [][]string
	rgRunReg = func(args ...string) error {
		calls = append(calls, args)
		if args[0] == "export" {
			return os.WriteFile(args[2], []byte("x"), 0o600)
		}
		return nil
	}
	p := rgP(t, `HKCU\M`)
	wait := func(cond func() bool) {
		t.Helper()
		for i := 0; i < 400; i++ {
			handMu.Lock()
			ok := cond()
			handMu.Unlock()
			if ok {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting")
	}
	handMu.Lock()
	rgSetJob(1, p, "a", rgSZ, rgW("new"), false, "value changed")
	handMu.Unlock()
	wait(func() bool { return rgStOf(1).undo != nil })
	u := rgStOf(1).undo
	if u.HasVal || u.Backup == "" || len(calls) != 0 {
		t.Fatalf("%+v %v", u, calls)
	}
	if raw, err := os.ReadFile(u.Backup); err != nil || len(raw) < 4 || raw[0] != 0xFF || raw[1] != 0xFE {
		t.Fatal("the backup must be a UTF-16 .reg", err)
	}
	handMu.Lock()
	rgUndoRun(1, *u)
	handMu.Unlock()
	wait(func() bool { return rgStOf(1).undo != u })
	if len(calls) != 1 || calls[0][0] != "import" || calls[0][1] != u.Backup || calls[0][2] != "/reg:64" {
		t.Fatal(calls)
	}
	rgBE.DelValue = func(q rgPath, n string) error { delete(f[rgFkey(q)].vals, n); return nil }
	handMu.Lock()
	rgSetJob(1, p, "new", rgSZ, rgW("v"), true, "value created")
	handMu.Unlock()
	wait(func() bool { return rgStOf(1).undo != nil && rgStOf(1).undo.HasVal })
	handMu.Lock()
	cu := rgStOf(1).undo
	rgUndoRun(1, *cu)
	handMu.Unlock()
	wait(func() bool { return rgStOf(1).undo != cu })
	if _, err := rgBE.Get(p, "new"); err == nil {
		t.Fatal("the value must be deleted")
	}
	oldGet := rgBE.Get
	var fail atomic.Bool
	rgBE.Get = func(q rgPath, n string) (rgValue, error) {
		if fail.Load() {
			return rgValue{}, errors.New("x")
		}
		return oldGet(q, n)
	}
	fail.Store(true)
	handMu.Lock()
	rgSetJob(1, p, "other", rgSZ, rgW("v"), true, "x")
	handMu.Unlock()
	time.Sleep(150 * time.Millisecond)
	fail.Store(false)
	if _, err := rgBE.Get(p, "other"); err == nil {
		t.Fatal("writing without a backup is not allowed")
	}
	rgRole = func() string { return roleViewer }
	handMu.Lock()
	rgSetJob(1, p, "v2", rgSZ, rgW("v"), true, "x")
	handMu.Unlock()
	time.Sleep(100 * time.Millisecond)
	if _, err := rgBE.Get(p, "v2"); err == nil {
		t.Fatal("viewer wrote")
	}
}

func TestRegTopKeysSweep(t *testing.T) {
	var hs []rgHdr
	for _, s := range []string{`HKCU\a\b`, `HKCU\a-b`, `HKCU\a`, `HKCU\a\b\c`, `HKCU\A`, `HKCU\z`, `HKLM\a`} {
		hs = append(hs, rgHdr{P: rgP(t, s)})
	}
	var got []string
	for _, p := range rgTopKeys(hs) {
		got = append(got, p.String())
	}
	if want := `HKCU\a|HKCU\a-b|HKCU\z|HKLM\a`; strings.Join(got, "|") != want {
		t.Fatal(got)
	}
	big := make([]rgHdr, 0, 50000)
	for i := 0; i < 50000; i++ {
		big = append(big, rgHdr{P: rgPath{Root: "HKCU", Sub: `A\` + strconv.Itoa(i)}})
	}
	start := time.Now()
	if n := len(rgTopKeys(big)); n != 50000 || time.Since(start) > 2*time.Second {
		t.Fatal(n, time.Since(start))
	}
}

func TestRegHeadersHiddenHKLM(t *testing.T) {
	h := "Windows Registry Editor Version 5.00\r\n\r\n[HKEY_CURRENT_USER\\Software\\Ok]\r\n"
	for _, bad := range []string{
		h + "[HKEY_LOCAL_MACHINE\\SOFTWARE\\X] ;c\r\n",
		h + "[HKEY_LOCAL_MACHINE\\SOFTWARE\\X\x00]\r\n",
		h + "\ufeff[HKEY_LOCAL_MACHINE\\SOFTWARE\\X\r\n",
	} {
		if _, _, err := rgRegHeaders(bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
	hs, _, err := rgRegHeaders(h + "\"a\"=\"1\"\r[HKEY_LOCAL_MACHINE\\SOFTWARE\\X]\r\"b\"=\"2\"\r\n")
	if err != nil || len(hs) != 2 {
		t.Fatal(hs, err)
	}
	denied := false
	for _, x := range hs {
		denied = denied || rgWriteDenied(roleOperator, x.P) != ""
	}
	if !denied {
		t.Fatal("operator got into HKLM through a lone CR")
	}
	if hs, _, err := rgRegHeaders(h + "[HKEY_CURRENT_USER\\Software\\a]b]\r\n"); err != nil || hs[1].P.Root != "HKCU" {
		t.Fatal("\"]\" in a key name is legal (regedit takes the last one)", err)
	}
}

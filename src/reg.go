package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

type rgPath struct {
	Root string
	Sub  string
	W32  bool
}

type rgValHdr struct {
	Name string
	Type uint32
}

type rgValue struct {
	Type uint32
	Data []byte
	Size int
	Big  bool
}

type rgKeyInfo struct {
	Subs []string
	Vals []rgValHdr
	Last time.Time
	Cut  bool
}

type rgBackend struct {
	List      func(p rgPath) (rgKeyInfo, error)
	Get       func(p rgPath, name string) (rgValue, error)
	Set       func(p rgPath, name string, typ uint32, data []byte) error
	CreateKey func(p rgPath) error
	DelValue  func(p rgPath, name string) error
	DelKey    func(p rgPath, tree bool) error
}

var rgBE rgBackend

type rgErrno uint32

func (e rgErrno) Error() string {
	switch e {
	case 5:
		return "administrator rights are required (turn on admin mode)"
	case 2, 3:
		return "key or value not found"
	case 1314:
		return "not enough privileges"
	case 87:
		return "invalid parameter"
	}
	return "registry error " + strconv.Itoa(int(e))
}

var errRgOther = errors.New("the registry exists only on Windows")

var errRgBig = errors.New("the key is too large (over 5000 values or 2 MB): export a subkey")

const (
	rgSZ, rgExpand, rgBin, rgDword, rgDwordBE, rgMulti, rgQword = 1, 2, 3, 4, 5, 7, 11
	rgCap                                                       = 1 << 20
	rgPageSub, rgPageVal                                        = 10, 8
	rgKeepBak                                                   = 50
	rgKeepAll                                                   = 500
	rgFavMax                                                    = 30
)

var rgRoots = []string{"HKCU", "HKLM", "HKCR", "HKU", "HKCC"}

var rgRootFull = map[string]string{"HKCU": "HKEY_CURRENT_USER", "HKLM": "HKEY_LOCAL_MACHINE",
	"HKCR": "HKEY_CLASSES_ROOT", "HKU": "HKEY_USERS", "HKCC": "HKEY_CURRENT_CONFIG"}

var rgRootH = map[string]uintptr{"HKCR": 0x80000000, "HKCU": 0x80000001, "HKLM": 0x80000002, "HKU": 0x80000003, "HKCC": 0x80000005}

func rgFiletime(ft uint64) time.Time {
	if ft < 116444736000000000 {
		return time.Time{}
	}
	return time.Unix(0, int64(ft-116444736000000000)*100)
}

func (p rgPath) String() string {
	if p.Sub == "" {
		return p.Root
	}
	return p.Root + `\` + p.Sub
}

func (p rgPath) segs() []string {
	if p.Sub == "" {
		return nil
	}
	return strings.Split(p.Sub, `\`)
}

func (p rgPath) Depth() int { return len(p.segs()) }

func (p rgPath) Leaf() string {
	s := p.segs()
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

func (p rgPath) Parent() rgPath {
	s := p.segs()
	if len(s) > 0 {
		s = s[:len(s)-1]
	}
	p.Sub = strings.Join(s, `\`)
	return p
}

func (p rgPath) Child(name string) rgPath {
	if p.Sub == "" {
		p.Sub = name
	} else {
		p.Sub += `\` + name
	}
	return p
}

func (p rgPath) Full() string {
	if p.W32 && p.Root == "HKLM" {
		if s := p.segs(); len(s) > 0 && strings.EqualFold(s[0], "SOFTWARE") && (len(s) < 2 || !strings.EqualFold(s[1], "Wow6432Node")) {
			q := append([]string{s[0], "WOW6432Node"}, s[1:]...)
			p.Sub = strings.Join(q, `\`)
		}
	}
	if p.Sub == "" {
		return rgRootFull[p.Root]
	}
	return rgRootFull[p.Root] + `\` + p.Sub
}

func (p rgPath) under(q rgPath) bool {
	if p.Root != q.Root {
		return false
	}
	a, b := strings.ToLower(p.Sub), strings.ToLower(q.Sub)
	return b == "" || a == b || strings.HasPrefix(a, b+`\`)
}

func rgParsePath(s string) (rgPath, error) {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'`«»“”")
	s = strings.TrimSpace(s)
	if !strings.Contains(s, `\`) {
		s = strings.ReplaceAll(s, "/", `\`)
	}
	for strings.Contains(s, `\\`) {
		s = strings.ReplaceAll(s, `\\`, `\`)
	}
	s = strings.Trim(s, `\`)
	for _, pre := range []string{`computer\`, `компьютер\`} {
		if len(s) >= len(pre) && strings.EqualFold(s[:len(pre)], pre) {
			s = s[len(pre):]
			break
		}
	}
	first, rest, _ := strings.Cut(s, `\`)
	first = strings.ToUpper(strings.TrimSuffix(first, ":"))
	for short, full := range rgRootFull {
		if first == short || first == full {
			return rgPath{Root: short, Sub: strings.TrimSpace(rest)}, nil
		}
	}
	if s == "" {
		return rgPath{}, errors.New("empty path")
	}
	return rgPath{}, errors.New("the path must start with HKLM, HKCU, HKCR, HKU or HKCC (HKEY_LOCAL_MACHINE\\… also works)")
}

func rgFirstSeg(p rgPath) string {
	if s := p.segs(); len(s) > 0 {
		return strings.ToUpper(s[0])
	}
	return ""
}

func rgWriteBlocked(p rgPath) string {
	if p.Root == "HKLM" {
		switch rgFirstSeg(p) {
		case "SAM", "SECURITY", "BCD00000000":
			return "this key is protected: the bot never touches SAM, SECURITY or BCD00000000"
		}
	}
	return ""
}

func rgDeleteBlocked(p rgPath) string {
	if p.Sub == "" {
		return "the registry root cannot be deleted"
	}
	if p.Depth() == 1 && p.Root != "HKCR" {
		return "first-level keys (" + p.String() + ") cannot be deleted: Windows or the profile would break"
	}
	return ""
}

func rgSystemKey(p rgPath) bool {
	if p.Root != "HKLM" {
		return false
	}
	s := p.segs()
	if len(s) < 2 || !strings.EqualFold(s[0], "SYSTEM") {
		return false
	}
	c := strings.ToLower(s[1])
	return c == "currentcontrolset" || strings.HasPrefix(c, "controlset")
}

func rgWriteDenied(role string, p rgPath) string {
	switch {
	case role == roleViewer || role == "":
		return "the registry cannot be changed in viewer mode"
	case rgWriteBlocked(p) != "":
		return rgWriteBlocked(p)
	case role != roleOwner && p.Root != "HKCU":
		return "only the owner can change anything except HKCU"
	}
	return ""
}

var rgRole = func() string {
	if actor == 0 {
		return roleOwner
	}
	if r := roleOf(actor); r != "" {
		return r
	}
	return roleViewer
}

func rgView32Matters(p rgPath) bool {
	return p.Root == "HKLM" && rgFirstSeg(p) == "SOFTWARE"
}

var rgTypeNames = map[uint32]string{0: "REG_NONE", 1: "REG_SZ", 2: "REG_EXPAND_SZ", 3: "REG_BINARY", 4: "REG_DWORD",
	5: "REG_DWORD_BIG_ENDIAN", 6: "REG_LINK", 7: "REG_MULTI_SZ", 8: "REG_RESOURCE_LIST", 9: "REG_FULL_RESOURCE_DESCRIPTOR",
	10: "REG_RESOURCE_REQUIREMENTS_LIST", 11: "REG_QWORD"}

func rgTypeName(t uint32) string {
	if n, ok := rgTypeNames[t]; ok {
		return n
	}
	return "type " + strconv.Itoa(int(t))
}

func rgIcon(t uint32) string {
	switch t {
	case rgSZ, rgExpand, rgMulti:
		return "🔤"
	case rgDword, rgQword, rgDwordBE:
		return "🔢"
	}
	return "🧱"
}

func rgEditable(t uint32) bool {
	switch t {
	case 0, rgSZ, rgExpand, rgBin, rgDword, rgMulti, rgQword:
		return true
	}
	return false
}

func rgU16(s string) []byte {
	w := utf16.Encode([]rune(s))
	b := make([]byte, 0, len(w)*2+2)
	for _, c := range w {
		b = append(b, byte(c), byte(c>>8))
	}
	return append(b, 0, 0)
}

func rgWords(b []byte) []uint16 {
	w := make([]uint16, len(b)/2)
	for i := range w {
		w[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	return w
}

func rgFromU16(b []byte) string {
	w := rgWords(b)
	for i, c := range w {
		if c == 0 {
			w = w[:i]
			break
		}
	}
	return string(utf16.Decode(w))
}

func rgMultiItems(b []byte) []string {
	var out []string
	var cur []uint16
	for _, c := range rgWords(b) {
		if c != 0 {
			cur = append(cur, c)
			continue
		}
		if len(cur) == 0 {
			break
		}
		out = append(out, string(utf16.Decode(cur)))
		cur = nil
	}
	if len(cur) > 0 {
		out = append(out, string(utf16.Decode(cur)))
	}
	return out
}

func rgMultiBytes(items []string) []byte {
	var b []byte
	for _, s := range items {
		b = append(b, rgU16(s)...)
	}
	if len(items) == 0 {
		b = append(b, 0, 0)
	}
	return append(b, 0, 0)
}

func rgLE(b []byte) uint64 {
	var v uint64
	for i := len(b) - 1; i >= 0; i-- {
		v = v<<8 | uint64(b[i])
	}
	return v
}

func rgParseUint(in string, bits int) (uint64, error) {
	s := strings.TrimSpace(in)
	base := 10
	if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") {
		s, base = s[2:], 16
	}
	v, err := strconv.ParseUint(s, base, bits)
	if err != nil {
		max := "4294967295"
		if bits == 64 {
			max = "18446744073709551615"
		}
		return 0, fmt.Errorf("an integer from 0 to %s is required (hexadecimal also works: 0x1F)", max)
	}
	return v, nil
}

func rgParseHex(in string) ([]byte, error) {
	s := strings.ToLower(strings.TrimSpace(in))
	s = strings.TrimPrefix(s, "hex:")
	if s == "" || s == "-" {
		return []byte{}, nil
	}
	fields := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(" \t\r\n,;:", r) })
	var hx strings.Builder
	for _, f := range fields {
		hx.WriteString(strings.TrimPrefix(f, "0x"))
	}
	h := hx.String()
	for _, r := range h {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return nil, fmt.Errorf("\"%c\" is not a hex digit. Write pairs of digits 0-9 and A-F, for example: 0A FF 10", r)
		}
	}
	if len(h)%2 != 0 {
		return nil, fmt.Errorf("odd number of hex digits (%d): bytes are written in pairs, for example 0A FF 10", len(h))
	}
	if len(h)/2 > rgCap {
		return nil, errors.New("too much data (over 1 MB)")
	}
	b := make([]byte, len(h)/2)
	for i := range b {
		v, _ := strconv.ParseUint(h[2*i:2*i+2], 16, 8)
		b[i] = byte(v)
	}
	return b, nil
}

func rgEncode(typ uint32, in string) ([]byte, error) {
	switch typ {
	case rgSZ, rgExpand:
		if in == `""` {
			in = ""
		}
		if strings.ContainsRune(in, 0) {
			return nil, errors.New("the string must not contain null characters")
		}
		return rgU16(in), nil
	case rgDword, rgQword:
		bits, n := 32, 4
		if typ == rgQword {
			bits, n = 64, 8
		}
		v, err := rgParseUint(in, bits)
		if err != nil {
			return nil, err
		}
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(v >> (8 * i))
		}
		return b, nil
	case rgMulti:
		var items []string
		for _, l := range strings.Split(strings.ReplaceAll(in, "\r", ""), "\n") {
			if l != "" {
				items = append(items, l)
			}
		}
		return rgMultiBytes(items), nil
	}
	return rgParseHex(in)
}

func rgHexDump(data []byte, maxLines int) string {
	var b strings.Builder
	for i := 0; i < len(data); i += 8 {
		if maxLines > 0 && i/8 >= maxLines {
			fmt.Fprintf(&b, "… %d B more\n", len(data)-i)
			break
		}
		fmt.Fprintf(&b, "%04x:", i)
		for _, c := range data[i:min(i+8, len(data))] {
			fmt.Fprintf(&b, " %02x", c)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func rgWrap(s string, w int) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		r := []rune(l)
		if len(r) == 0 {
			out = append(out, "")
		}
		for len(r) > 0 {
			n := min(w, len(r))
			out = append(out, string(r[:n]))
			r = r[n:]
		}
	}
	return out
}

func rgClean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

func rgPreview(v rgValue) string {
	if v.Big {
		return "(" + human(float64(v.Size)) + ")"
	}
	switch v.Type {
	case rgSZ, rgExpand:
		return rgClean(rgFromU16(v.Data))
	case rgMulti:
		return rgClean(strings.Join(rgMultiItems(v.Data), " | "))
	case rgDword:
		if len(v.Data) == 4 {
			return strconv.FormatUint(rgLE(v.Data), 10)
		}
	case rgQword:
		if len(v.Data) == 8 {
			return strconv.FormatUint(rgLE(v.Data), 10)
		}
	}
	h := rgHexFlat(v.Data[:min(len(v.Data), 6)])
	if len(v.Data) > 6 {
		h += "…"
	}
	return h + " (" + strconv.Itoa(len(v.Data)) + " B)"
}

func rgHexFlat(b []byte) string {
	parts := make([]string, len(b))
	for i, c := range b {
		parts[i] = fmt.Sprintf("%02x", c)
	}
	return strings.Join(parts, " ")
}

func rgValName(n string) string {
	if n == "" {
		return "(Default)"
	}
	return n
}

func rgCardBody(v rgValue) (string, bool) {
	const maxLines = 14
	var lines []string
	switch v.Type {
	case rgSZ, rgExpand:
		lines = rgWrap(rgFromU16(v.Data), 32)
	case rgMulti:
		lines = rgWrap(strings.Join(rgMultiItems(v.Data), "\n"), 32)
	case rgDword:
		if len(v.Data) == 4 {
			x := rgLE(v.Data)
			return fmt.Sprintf("dec: %d\nhex: 0x%08x", x, x), false
		}
	case rgQword:
		if len(v.Data) == 8 {
			x := rgLE(v.Data)
			return fmt.Sprintf("dec: %d\nhex: 0x%016x", x, x), false
		}
	}
	if lines == nil {
		d := rgHexDump(v.Data, maxLines)
		return d, len(v.Data) > maxLines*8
	}
	if len(lines) > maxLines {
		return strings.Join(lines[:maxLines], "\n") + "\n…", true
	}
	return strings.Join(lines, "\n"), false
}

func rgFullText(v rgValue) string {
	switch v.Type {
	case rgSZ, rgExpand:
		return rgFromU16(v.Data)
	case rgMulti:
		return strings.Join(rgMultiItems(v.Data), "\r\n")
	case rgDword, rgQword:
		b, _ := rgCardBody(v)
		return b
	}
	return rgHexDump(v.Data, 0)
}

func rgRegEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

func rgHexLine(prefix string, data []byte) string {
	var b strings.Builder
	line := len(prefix)
	b.WriteString(prefix)
	for i, c := range data {
		tok := fmt.Sprintf("%02x", c)
		if i < len(data)-1 {
			tok += ","
		}
		b.WriteString(tok)
		line += len(tok)
		if i < len(data)-1 && line >= 76 {
			b.WriteString("\\\r\n  ")
			line = 2
		}
	}
	return b.String()
}

func rgRegValue(name string, typ uint32, data []byte) string {
	n := "@"
	if name != "" {
		n = `"` + rgRegEscape(name) + `"`
	}
	n += "="
	switch typ {
	case rgSZ:
		w := rgWords(data)
		if len(data)%2 == 0 && len(w) > 0 && w[len(w)-1] == 0 {
			plain := true
			body := w[:len(w)-1]
			for _, c := range body {
				if c < 0x20 {
					plain = false
				}
			}
			str := string(utf16.Decode(body))
			if plain && slices.Equal(utf16.Encode([]rune(str)), body) {
				return n + `"` + rgRegEscape(str) + `"`
			}
		}
	case rgDword:
		if len(data) == 4 {
			return n + fmt.Sprintf("dword:%08x", rgLE(data))
		}
	}
	prefix := "hex:"
	if typ != rgBin {
		prefix = fmt.Sprintf("hex(%x):", typ)
	}
	return rgHexLine(n+prefix, data)
}

func rgRegEncode(text string) []byte {
	w := utf16.Encode([]rune(text))
	b := make([]byte, 2, 2+len(w)*2)
	b[0], b[1] = 0xFF, 0xFE
	for _, c := range w {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

func rgRegDecode(b []byte) string {
	switch {
	case len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE:
		return string(utf16.Decode(rgWords(b[2:])))
	case len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF:
		return string(b[3:])
	}
	return string(b)
}

const rgRegHead = "Windows Registry Editor Version 5.00\r\n\r\n"

func rgExportText(root rgPath, deadline time.Time) (string, int, int, error) {
	var b strings.Builder
	b.WriteString(rgRegHead)
	nVals, skipped := 0, 0
	var walk func(p rgPath) error
	walk = func(p rgPath) error {
		if time.Now().After(deadline) {
			return errors.New("the export takes too long")
		}
		info, err := rgBE.List(p)
		if err != nil {
			if p == root {
				return err
			}
			skipped++
			return nil
		}
		fmt.Fprintf(&b, "[%s]\r\n", p.Full())
		unread := false
		for _, h := range info.Vals {
			nVals++
			if nVals > 5000 {
				return errRgBig
			}
			v, err := rgBE.Get(p, h.Name)
			if err != nil {
				if p == root {
					return err
				}
				unread = true
				continue
			}
			if v.Big {
				return errors.New("value \"" + rgValName(h.Name) + "\" is larger than 1 MB and is not put into the .reg")
			}
			b.WriteString(rgRegValue(h.Name, v.Type, v.Data) + "\r\n")
		}
		if unread {
			skipped++
		}
		b.WriteString("\r\n")
		if b.Len() > 1<<20 {
			return errRgBig
		}
		for _, s := range info.Subs {
			if err := walk(p.Child(s)); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return "", nVals, skipped, err
	}
	return b.String(), nVals, skipped, nil
}

type rgHdr struct {
	P   rgPath
	Del bool
}

func rgRegHeaders(text string) (hs []rgHdr, nVals int, err error) {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
	first := ""
	for _, l := range lines {
		if first = strings.TrimSpace(strings.TrimPrefix(l, "\ufeff")); first != "" {
			break
		}
	}
	if !strings.HasPrefix(first, "Windows Registry Editor Version 5.00") && !strings.HasPrefix(first, "REGEDIT4") {
		return nil, 0, errors.New("this is not a .reg file: the line \"Windows Registry Editor Version 5.00\" is missing")
	}
	for _, l := range lines {
		t := strings.TrimFunc(l, func(r rune) bool { return r == '\ufeff' || r == 0 || unicode.IsSpace(r) })
		switch {
		case strings.HasPrefix(t, "["):
			in := strings.TrimSuffix(t[1:], "]")
			if !strings.HasSuffix(t, "]") || strings.IndexFunc(in, unicode.IsControl) >= 0 {
				return nil, 0, fmt.Errorf("malformed key header (text after \"]\", no \"]\" or control characters): %q; the file is not applied", trunc(t, 60))
			}
			del := strings.HasPrefix(in, "-")
			p, perr := rgParsePath(strings.TrimPrefix(in, "-"))
			if perr != nil || p.Root == "" {
				return nil, 0, fmt.Errorf("unrecognized key in the file: %s", trunc(t, 60))
			}
			hs = append(hs, rgHdr{p, del})
		case strings.HasPrefix(t, "@=") || strings.HasPrefix(t, `"`):
			nVals++
		}
	}
	if len(hs) == 0 {
		return nil, 0, errors.New("the file contains no keys")
	}
	return hs, nVals, nil
}

func rgTopKeys(hs []rgHdr) []rgPath {
	type kp struct {
		k string
		p rgPath
	}
	seen := map[string]bool{}
	var all []kp
	for _, h := range hs {
		k := strings.ReplaceAll(strings.ToLower(h.P.String()), `\`, "\x00")
		if !seen[k] {
			seen[k] = true
			all = append(all, kp{k, h.P})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].k < all[j].k })
	var out []rgPath
	for _, x := range all {
		if len(out) == 0 || !x.p.under(out[len(out)-1]) {
			out = append(out, x.p)
		}
	}
	return out
}

var rgBakDir = func() string { return filepath.Join(dataDir(), "regbak") }

func rgBakName(t time.Time, p rgPath, seq ...int) string {
	k := safeFileName(strings.ReplaceAll(p.String(), `\`, "_"))
	k = strings.TrimSuffix(trunc(k, 100), "…")
	if len(seq) > 0 && seq[0] > 1 {
		k += "#" + strconv.Itoa(seq[0])
	}
	if p.W32 {
		k += "~32"
	}
	return t.Format("20060102-150405") + "_" + k + ".reg"
}

type rgBak struct {
	File  string
	Time  time.Time
	Label string
	W32   bool
	Seq   int
}

func rgBakList(dir string) []rgBak {
	ents, _ := os.ReadDir(dir)
	var out []rgBak
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".reg") || len(n) < 17 {
			continue
		}
		t, err := time.ParseInLocation("20060102-150405", n[:15], time.Local)
		if err != nil {
			continue
		}
		lbl := strings.TrimSuffix(strings.TrimPrefix(n[15:], "_"), ".reg")
		w32 := strings.HasSuffix(lbl, "~32")
		lbl = strings.TrimSuffix(lbl, "~32")
		seq := 1
		if m := rgSeqRe.FindStringSubmatch(lbl); m != nil {
			seq, _ = strconv.Atoi(m[1])
			lbl = strings.TrimSuffix(lbl, m[0])
			if !w32 && strings.HasSuffix(lbl, "~32") {
				w32, lbl = true, strings.TrimSuffix(lbl, "~32")
			}
		}
		out = append(out, rgBak{filepath.Join(dir, n), t, lbl, w32, seq})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.After(out[j].Time)
		}
		if out[i].Seq != out[j].Seq {
			return out[i].Seq > out[j].Seq
		}
		return out[i].File > out[j].File
	})
	return out
}

var rgSeqRe = regexp.MustCompile(`#(\d{1,4})$`)

func rgRotate(dir string, keep int) {
	per := map[string]int{}
	kept := 0
	for _, b := range rgBakList(dir) {
		k := b.Label
		if b.W32 {
			k += "~32"
		}
		per[k]++
		if per[k] > keep || kept >= rgKeepAll {
			os.Remove(b.File)
			continue
		}
		kept++
	}
}

type rgRegErr struct {
	Code int
	Out  string
}

func (e *rgRegErr) Error() string {
	s := fmt.Sprintf("reg.exe returned an error (code %d)", e.Code)
	if e.Out != "" {
		s += ": " + e.Out
	}
	return s
}

var rgRunReg = func(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, sys32("reg"), args...)
	hideCmd(c)
	c.Env = childEnv()
	out, err := c.CombinedOutput()
	if err == nil {
		return nil
	}
	code := -1
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if ctx.Err() != nil {
		return errors.New("reg.exe hung for more than 90 seconds")
	} else {
		return err
	}
	asc := strings.Map(func(r rune) rune {
		if r >= 32 && r < 127 {
			return r
		}
		return -1
	}, string(bytes.TrimSpace(out)))
	return &rgRegErr{code, trunc(asc, 120)}
}

func rgViewFlag(w32 bool) string {
	if w32 {
		return "/reg:32"
	}
	return "/reg:64"
}

func rgBakPath(p rgPath) (dir, path string, err error) {
	dir = rgBakDir()
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	now := time.Now()
	path = filepath.Join(dir, rgBakName(now, p))
	for i := 2; fileExists(path); i++ {
		path = filepath.Join(dir, rgBakName(now, p, i))
	}
	return
}

func rgBackupValue(p rgPath, name string) (string, error) {
	v, err := rgBE.Get(p, name)
	if err != nil {
		var en rgErrno
		if errors.As(err, &en) && (en == 2 || en == 3) {
			return "", nil
		}
		return "", err
	}
	if v.Big {
		return rgBackup(p)
	}
	dir, path, err := rgBakPath(p)
	if err != nil {
		return "", err
	}
	text := rgRegHead + "[" + p.Full() + "]\r\n" + rgRegValue(name, v.Type, v.Data) + "\r\n"
	if err := os.WriteFile(path, rgRegEncode(text), 0o600); err != nil {
		os.Remove(path)
		return "", err
	}
	rgRotate(dir, rgKeepBak)
	return path, nil
}

func rgBackup(p rgPath) (string, error) {
	if _, err := rgBE.List(p); err != nil {
		var en rgErrno
		if errors.As(err, &en) && (en == 2 || en == 3) {
			return "", nil
		}
		return "", err
	}
	dir, path, err := rgBakPath(p)
	if err != nil {
		return "", err
	}
	if err := rgRunReg("export", p.String(), path, "/y", rgViewFlag(p.W32)); err != nil {
		os.Remove(path)
		return "", err
	}
	if !fileExists(path) {
		return "", errors.New("reg.exe did not create the backup file")
	}
	rgRotate(dir, rgKeepBak)
	return path, nil
}

type rgHit struct {
	P     rgPath
	Val   string
	IsVal bool
}

func rgSearch(root rgPath, q string, deadline time.Time) (hits []rgHit, timedOut bool) {
	q = strings.ToLower(q)
	type item struct {
		p rgPath
		d int
	}
	queue := []item{{root, 0}}
	for len(queue) > 0 && len(hits) < 50 {
		if time.Now().After(deadline) {
			return hits, true
		}
		it := queue[0]
		queue = queue[1:]
		info, err := rgBE.List(it.p)
		if err != nil {
			continue
		}
		for _, h := range info.Vals {
			hit := strings.Contains(strings.ToLower(h.Name), q)
			if !hit && (h.Type == rgSZ || h.Type == rgExpand || h.Type == rgMulti || h.Type == rgDword || h.Type == rgQword) {
				if v, err := rgBE.Get(it.p, h.Name); err == nil && !v.Big {
					hit = strings.Contains(strings.ToLower(rgPreview(v)), q)
				}
			}
			if hit && len(hits) < 50 {
				hits = append(hits, rgHit{it.p, h.Name, true})
			}
		}
		if it.d >= 6 {
			continue
		}
		for _, s := range info.Subs {
			if strings.Contains(strings.ToLower(s), q) && len(hits) < 50 {
				hits = append(hits, rgHit{it.p.Child(s), "", false})
			}
			queue = append(queue, item{it.p.Child(s), it.d + 1})
		}
	}
	return hits, false
}

var rgFavFile = func() string { return filepath.Join(dataDir(), "regfav.json") }

func rgFavLoad() []string {
	b, err := readWithBackup(rgFavFile())
	if err != nil {
		return nil
	}
	var l []string
	json.Unmarshal(b, &l)
	return l
}

func rgFavKey(p rgPath) string {
	if p.W32 {
		return "32|" + p.String()
	}
	return p.String()
}

func rgFavPath(s string) (rgPath, bool) {
	w32 := strings.HasPrefix(s, "32|")
	p, err := rgParsePath(strings.TrimPrefix(s, "32|"))
	p.W32 = w32
	return p, err == nil
}

func rgFavToggle(p rgPath) (added bool, err error) {
	l := rgFavLoad()
	k := rgFavKey(p)
	var out []string
	for _, s := range l {
		if !strings.EqualFold(s, k) {
			out = append(out, s)
		}
	}
	if len(out) == len(l) {
		if len(l) >= rgFavMax {
			return false, fmt.Errorf("favorites already hold %d keys: remove some", rgFavMax)
		}
		out, added = append(out, k), true
	}
	b, _ := json.Marshal(out)
	os.MkdirAll(filepath.Dir(rgFavFile()), 0o700)
	return added, atomicWrite(rgFavFile(), b, 0o600)
}

func rgIsFav(p rgPath) bool {
	for _, s := range rgFavLoad() {
		if strings.EqualFold(s, rgFavKey(p)) {
			return true
		}
	}
	return false
}

var rgBuiltin = []struct {
	Label string
	P     rgPath
}{
	{"🚀 Run HKCU", rgPath{"HKCU", `Software\Microsoft\Windows\CurrentVersion\Run`, false}},
	{"🚀 Run HKLM", rgPath{"HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`, false}},
	{"🔂 Once HKCU", rgPath{"HKCU", `Software\Microsoft\Windows\CurrentVersion\RunOnce`, false}},
	{"🔂 Once HKLM", rgPath{"HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\RunOnce`, false}},
	{"📦 Uninstall", rgPath{"HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, false}},
	{"📦 Uninst 32", rgPath{"HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, true}},
	{"🪟 Explorer", rgPath{"HKCU", `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, false}},
	{"🛡 Policies", rgPath{"HKLM", `SOFTWARE\Policies`, false}},
	{"🌿 Env HKCU", rgPath{"HKCU", `Environment`, false}},
	{"🌿 Env HKLM", rgPath{"HKLM", `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, false}},
	{"⚙️ Services", rgPath{"HKLM", `SYSTEM\CurrentControlSet\Services`, false}},
}

type rgUndo struct {
	Key    rgPath
	Backup string
	NewVal string
	HasVal bool
	NewKey bool
	Up     int
	ByVal  bool
	Desc   string
}

type rgState struct {
	cur    rgPath
	mode   string
	pg     int
	subs   []string
	vals   []rgValHdr
	vname  string
	sr     []rgHit
	srPg   int
	srQ    string
	srNote string
	bks    []rgBak
	bkSel  string
	undo   *rgUndo
}

var (
	rgSt   = map[int64]*rgState{}
	rgChat int64
)

func rgStOf(chatID int64) *rgState {
	if rgSt[chatID] == nil {
		rgSt[chatID] = &rgState{}
	}
	return rgSt[chatID]
}

func init() {
	extScreens["rg"] = rgScreen
	extButtons["rg"] = rgButton
}

func rgShort(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n+1:])
}

func rgNav() []map[string]string {
	return []map[string]string{btn("◀ Back", "rg:back"), btn("🔄", "rg:rf"), btn("🏠 Menu", "p:home")}
}

func rgPages(n, per int) int { return max(1, (n+per-1)/per) }

func rgFriendly(err error) string {
	var en rgErrno
	if errors.As(err, &en) {
		return en.Error()
	}
	return err.Error()
}

func rgScreen(arg string) (string, kbRows) {
	if arg == "0" {
		if authUser != 0 {
			rgChat = authUser
		} else {
			rgChat = panelChat
		}
	}
	st := rgStOf(rgChat)
	if arg == "0" {
		*st = rgState{undo: st.undo}
	}
	switch st.mode {
	case "bk":
		return rgBakScreen(st)
	case "bc":
		return rgBakCard(st)
	case "sr":
		return rgSearchScreen(st)
	case "busy":
		return "🔍 <b>Search</b>\n\n⏳ Searching for \"" + esc(st.srQ) + "\", up to 15 seconds…", kbRows{rgNav()}
	}
	if st.cur.Root == "" {
		return rgStart(st)
	}
	switch st.mode {
	case "val":
		return rgValScreen(st)
	case "nt":
		return rgTypeScreen(st)
	}
	return rgKeyScreen(st)
}

func rgUndoRow(st *rgState) []map[string]string {
	if st.undo == nil {
		return nil
	}
	return []map[string]string{btn("↩️ Undo last", "rg:z")}
}

func rgStart(st *rgState) (string, kbRows) {
	text := "🗂 <b>Registry</b>\n\nPick a key or a favorite below, or send a path.\n\n" +
		"<b>Favorites</b>\n" +
		"• <b>Run</b> and <b>Once</b>: programs that start with Windows.\n" +
		"• <b>Uninstall</b>: installed programs (64 and 32-bit).\n" +
		"• <b>Env</b>: environment variables.\n\n" +
		"<i>Every change first saves a backup of the key.\n\"↩️\" rolls it back.</i>"
	var rows kbRows
	var r []map[string]string
	for i, name := range rgRoots {
		r = append(r, btn(name, "rg:r:"+strconv.Itoa(i)))
		if len(r) == 3 || i == len(rgRoots)-1 {
			rows, r = append(rows, r), nil
		}
	}
	rows[len(rows)-1] = append(rows[len(rows)-1], btn("🔎 Go to", "rg:go"))
	for i := 0; i < len(rgBuiltin); i += 2 {
		row := []map[string]string{btn(rgBuiltin[i].Label, "rg:f:"+strconv.Itoa(i))}
		if i+1 < len(rgBuiltin) {
			row = append(row, btn(rgBuiltin[i+1].Label, "rg:f:"+strconv.Itoa(i+1)))
		}
		rows = append(rows, row)
	}
	if favs := rgFavLoad(); len(favs) > 0 {
		text += "\n\n⭐ <b>Your keys</b>"
		for i, s := range favs {
			if p, ok := rgFavPath(s); ok {
				rows = append(rows, []map[string]string{btn("⭐ "+rgShort(p.String(), 38), "rg:u:"+strconv.Itoa(i))})
			}
		}
	}
	rows = append(rows, []map[string]string{btn("🔍 Search", "rg:q"), btn("🗄 Backups", "rg:bk")})
	if u := rgUndoRow(st); u != nil {
		rows = append(rows, u)
	}
	return text, append(rows, rgNav())
}

func rgSortedInfo(info *rgKeyInfo) {
	sort.Slice(info.Subs, func(i, j int) bool { return strings.ToLower(info.Subs[i]) < strings.ToLower(info.Subs[j]) })
	sort.SliceStable(info.Vals, func(i, j int) bool {
		a, b := info.Vals[i].Name, info.Vals[j].Name
		if (a == "") != (b == "") {
			return a == ""
		}
		return strings.ToLower(a) < strings.ToLower(b)
	})
}

func rgKeyScreen(st *rgState) (string, kbRows) {
	p := st.cur
	up := []map[string]string{btn("⬆ Up", "rg:up")}
	info, err := rgBE.List(p)
	if err != nil {
		st.subs, st.vals = nil, nil
		return "🗂 <b>Registry</b>\n<code>" + esc(rgShort(p.String(), 44)) + "</code>\n\n⚠️ " + esc(rgFriendly(err)),
			kbRows{append(up, btn("🗂 Start", "rg:st")), rgNav()}
	}
	rgSortedInfo(&info)
	st.subs, st.vals = info.Subs, info.Vals
	pages := max(rgPages(len(info.Subs), rgPageSub), rgPages(len(info.Vals), rgPageVal))
	st.pg = min(max(st.pg, 0), pages-1)

	head := "🗂 <b>Registry</b>"
	if p.W32 {
		head += " (32-bit view)"
	}
	text := head + "\n<code>" + esc(rgShort(p.String(), 44)) + "</code>\n📁 " + strconv.Itoa(len(info.Subs)) + ", 🔤 " + strconv.Itoa(len(info.Vals))
	if !info.Last.IsZero() {
		text += "   🕒 " + info.Last.Local().Format("02.01.2006 15:04")
	}
	if info.Cut {
		text += "\n⚠️ Not all keys are shown: there are too many.\nUse \"🔍 Search\"."
	}
	if len(info.Subs)+len(info.Vals) == 0 {
		text += "\n\nEmpty."
	} else if pages > 1 {
		text += fmt.Sprintf("\npage %d/%d", st.pg+1, pages)
	}
	var rows kbRows
	for i := st.pg * rgPageSub; i < min((st.pg+1)*rgPageSub, len(info.Subs)); i++ {
		rows = append(rows, []map[string]string{btn("📁 "+trunc(info.Subs[i], 40), "rg:k:"+strconv.Itoa(i))})
	}
	for i := st.pg * rgPageVal; i < min((st.pg+1)*rgPageVal, len(info.Vals)); i++ {
		h := info.Vals[i]
		pv := "⚠️"
		if v, err := rgBE.Get(p, h.Name); err == nil {
			pv = rgPreview(v)
		}
		name := trunc(rgValName(h.Name), 18)
		rows = append(rows, []map[string]string{btn(trunc(rgIcon(h.Type)+" "+name+" = "+pv, 44), "rg:v:"+strconv.Itoa(i))})
	}
	star := "☆"
	if rgIsFav(p) {
		star = "★"
	}
	rows = append(rows, []map[string]string{btn("⬆ Up", "rg:up"), btn("◀", "rg:p:"+strconv.Itoa(max(st.pg-1, 0))),
		btn(fmt.Sprintf("%d/%d", st.pg+1, pages), "rg:n"), btn("▶", "rg:p:"+strconv.Itoa(min(st.pg+1, pages-1))), btn(star, "rg:star")})
	canWrite := rgWriteDenied(rgRole(), p) == ""
	if canWrite {
		rows = append(rows, []map[string]string{btn("➕ Value", "rg:nv"), btn("➕ Key", "rg:nk")})
		rows = append(rows, []map[string]string{btn("📤 Export", "rg:ex"), btnStyle("🗑 Key", "rg:dk", "danger")})
	} else {
		rows = append(rows, []map[string]string{btn("📤 Export", "rg:ex")})
	}
	rows = append(rows, []map[string]string{btn("🔎 Go to", "rg:go"), btn("🔍 Search", "rg:q"), btn("📋 Path", "rg:cp")})
	if rgView32Matters(p) {
		l := "🧭 32-bit view: off"
		if p.W32 {
			l = "🧭 32-bit view: on"
		}
		rows = append(rows, []map[string]string{btn(l, "rg:w32")})
	}
	if u := rgUndoRow(st); u != nil {
		rows = append(rows, u)
	}
	rows = append(rows, []map[string]string{btn("🗄 Backups", "rg:bk"), btn("🗂 Start", "rg:st")})
	return text, append(rows, rgNav())
}

func rgValScreen(st *rgState) (string, kbRows) {
	back := []map[string]string{btn("◀ To key", "rg:kb")}
	v, err := rgBE.Get(st.cur, st.vname)
	if err != nil {
		return "🗂 <b>Value</b>\n\n⚠️ " + esc(rgFriendly(err)), kbRows{back, rgNav()}
	}
	body, long := rgCardBody(v)
	text := rgIcon(v.Type) + " <b>" + esc(trunc(rgValName(st.vname), 80)) + "</b>\n<code>" + esc(rgShort(st.cur.String(), 44)) + "</code>\n" +
		rgTypeName(v.Type) + ", " + human(float64(v.Size))
	if v.Big {
		text += "\n\n⚠️ The value is larger than 1 MB and cannot be shown."
		long = false
	} else {
		if body == "" {
			body = "(empty)"
		}
		text += "\n<pre>" + esc(body) + "</pre>"
	}
	if !rgEditable(v.Type) {
		text += "\nThis type is view-only."
	}
	var rows kbRows
	if rgWriteDenied(rgRole(), st.cur) == "" {
		row := []map[string]string{}
		if rgEditable(v.Type) && !v.Big {
			row = append(row, btn("✏️ Edit", "rg:ve"))
		}
		rows = append(rows, append(row, btnStyle("🗑 Delete", "rg:vd", "danger")))
	}
	row := []map[string]string{btn("📋 Copy", "rg:vc")}
	if long {
		row = append(row, btn("📄 As file", "rg:vf"))
	}
	rows = append(rows, row)
	if u := rgUndoRow(st); u != nil {
		rows = append(rows, u)
	}
	return text, append(rows, back, rgNav())
}

var rgNewTypes = []struct {
	Label string
	Type  uint32
	Hint  string
}{
	{"🔤 String", rgSZ, "text"},
	{"🔢 DWORD number", rgDword, "a number 0…4294967295 or 0x-hex"},
	{"🔢 QWORD number", rgQword, "a large number or 0x-hex"},
	{"🔤 Multi-string", rgMulti, "each list item on a new line"},
	{"🔤 Expandable", rgExpand, "text, may contain %PATH% variables"},
	{"🧱 Binary", rgBin, "bytes in hex separated by spaces: 0A FF 10"},
}

func rgTypeScreen(st *rgState) (string, kbRows) {
	var rows kbRows
	for i, t := range rgNewTypes {
		rows = append(rows, []map[string]string{btn(t.Label, "rg:t:"+strconv.Itoa(i))})
	}
	rows = append(rows, []map[string]string{btn("◀ To key", "rg:kb")})
	return "➕ <b>New value</b>\n<code>" + esc(rgShort(st.cur.String(), 44)) + "</code>\n\nWhich type?", append(rows, rgNav())
}

func rgSearchScreen(st *rgState) (string, kbRows) {
	pages := rgPages(len(st.sr), rgPageSub)
	st.srPg = min(max(st.srPg, 0), pages-1)
	text := "🔍 <b>Search \"" + esc(trunc(st.srQ, 40)) + "\"</b>\n" + esc(st.srNote)
	if len(st.sr) == 0 {
		text += "\n\nNothing found.\nSearch checks key and value names, and the text and numbers inside, up to 6 levels deep."
	} else if pages > 1 {
		text += fmt.Sprintf("\npage %d/%d", st.srPg+1, pages)
	}
	var rows kbRows
	for i := st.srPg * rgPageSub; i < min((st.srPg+1)*rgPageSub, len(st.sr)); i++ {
		h := st.sr[i]
		l := "📁 " + rgShort(h.P.String(), 38)
		if h.IsVal {
			l = "🔤 " + trunc(rgValName(h.Val), 16) + ", " + rgShort(h.P.String(), 22)
		}
		rows = append(rows, []map[string]string{btn(trunc(l, 44), "rg:sg:"+strconv.Itoa(i))})
	}
	if pages > 1 {
		rows = append(rows, []map[string]string{btn("◀", "rg:sp:"+strconv.Itoa(max(st.srPg-1, 0))),
			btn(fmt.Sprintf("%d/%d", st.srPg+1, pages), "rg:n"), btn("▶", "rg:sp:"+strconv.Itoa(min(st.srPg+1, pages-1)))})
	}
	rows = append(rows, []map[string]string{btn("🔍 Again", "rg:q"), btn("🗂 Start", "rg:st")})
	return text, append(rows, rgNav())
}

func rgBakScreen(st *rgState) (string, kbRows) {
	pages := rgPages(len(st.bks), rgPageVal)
	st.pg = min(max(st.pg, 0), pages-1)
	text := "🗄 <b>Backups</b>\n\nA backup is made before every change.\nThe latest " + strconv.Itoa(rgKeepBak) + " are kept per key (no more than " + strconv.Itoa(rgKeepAll) + " in total)."
	if len(st.bks) == 0 {
		text += "\n\nNothing here yet."
	}
	var rows kbRows
	for i := st.pg * rgPageVal; i < min((st.pg+1)*rgPageVal, len(st.bks)); i++ {
		b := st.bks[i]
		rows = append(rows, []map[string]string{btn(trunc("🗄 "+b.Time.Format("02.01 15:04")+" "+b.Label, 44), "rg:b:"+strconv.Itoa(i))})
	}
	if pages > 1 {
		rows = append(rows, []map[string]string{btn("◀", "rg:bp:"+strconv.Itoa(max(st.pg-1, 0))),
			btn(fmt.Sprintf("%d/%d", st.pg+1, pages), "rg:n"), btn("▶", "rg:bp:"+strconv.Itoa(min(st.pg+1, pages-1)))})
	}
	rows = append(rows, []map[string]string{btn("🗂 Start", "rg:st")})
	return text, append(rows, rgNav())
}

func rgBakCard(st *rgState) (string, kbRows) {
	back := []map[string]string{btn("◀ To backups", "rg:bk")}
	b, ok := rgBakFind(st)
	if !ok {
		return "🗄 Backup not found (deleted?).", kbRows{back, rgNav()}
	}
	text := "🗄 <b>Backup of " + b.Time.Format("02.01.2006 15:04:05") + "</b>\n"
	if fi, err := os.Stat(b.File); err == nil {
		text += "Size " + human(float64(fi.Size())) + "\n"
	}
	if f, err := os.Open(b.File); err == nil {
		head := make([]byte, 4096)
		n, _ := f.Read(head)
		f.Close()
		txt := rgRegDecode(head[:n&^1])
		if n == len(head) {
			txt = txt[:strings.LastIndex(txt, "\n")+1]
		}
		if hs, _, err := rgRegHeaders(txt); err == nil {
			text += "<code>" + esc(rgShort(hs[0].P.String(), 44)) + "</code>\n"
		}
	}
	rows := kbRows{{btn("📤 Send", "rg:bs"), btn("↩️ Restore", "rg:br"), btnStyle("🗑 Delete", "rg:bd", "danger")}}
	return text, append(rows, back, rgNav())
}

func rgBakFind(st *rgState) (rgBak, bool) {
	for _, b := range rgBakList(rgBakDir()) {
		if filepath.Base(b.File) == st.bkSel {
			return b, true
		}
	}
	return rgBak{}, false
}

func rgShow(chatID int64) { showPanel(chatID, "rg") }

func rgOpen(chatID int64, st *rgState, p rgPath) {
	st.cur, st.mode, st.pg, st.vname = p, "", 0, ""
	rgShow(chatID)
}

func rgIdx(arg string, n int) (int, bool) {
	i, err := strconv.Atoi(arg)
	return i, err == nil && i >= 0 && i < n
}

const rgStale = "the list has changed: tap 🔄"

func rgButton(chatID int64, rest string) string {
	rgChat = chatID
	st := rgStOf(chatID)
	verb, arg, _ := strings.Cut(rest, ":")
	role := rgRole()
	writeOK := func() string {
		if st.cur.Root == "" {
			return "open a key first"
		}
		return rgWriteDenied(role, st.cur)
	}
	switch verb {
	case "rf", "n":
		if verb == "rf" {
			panelHash = 0
			rgShow(chatID)
		}
	case "st":
		st.cur, st.mode, st.pg = rgPath{}, "", 0
		rgShow(chatID)
	case "r":
		if i, ok := rgIdx(arg, len(rgRoots)); ok {
			rgOpen(chatID, st, rgPath{Root: rgRoots[i]})
		}
	case "f":
		if i, ok := rgIdx(arg, len(rgBuiltin)); ok {
			rgOpen(chatID, st, rgBuiltin[i].P)
		}
	case "u":
		favs := rgFavLoad()
		if i, ok := rgIdx(arg, len(favs)); ok {
			if p, ok := rgFavPath(favs[i]); ok {
				rgOpen(chatID, st, p)
			}
		}
	case "k":
		i, ok := rgIdx(arg, len(st.subs))
		if !ok || st.mode != "" {
			return rgStale
		}
		rgOpen(chatID, st, st.cur.Child(st.subs[i]))
	case "v":
		i, ok := rgIdx(arg, len(st.vals))
		if !ok || st.mode != "" {
			return rgStale
		}
		st.vname, st.mode = st.vals[i].Name, "val"
		rgShow(chatID)
	case "kb":
		st.mode = ""
		rgShow(chatID)
	case "back":
		switch {
		case st.mode != "":
			st.mode = ""
		case st.cur.Root != "" && st.cur.Sub != "":
			st.cur = st.cur.Parent()
		case st.cur.Root != "":
			st.cur = rgPath{}
		default:
			return panelNav(chatID, "back")
		}
		st.pg = 0
		rgShow(chatID)
	case "up":
		if st.cur.Sub == "" {
			st.cur = rgPath{}
		} else {
			st.cur = st.cur.Parent()
		}
		st.mode, st.pg = "", 0
		rgShow(chatID)
	case "p":
		st.pg, _ = strconv.Atoi(arg)
		rgShow(chatID)
	case "star":
		if st.cur.Root == "" || role == roleViewer {
			return ""
		}
		added, err := rgFavToggle(st.cur)
		if err != nil {
			return "not saved: " + err.Error()
		}
		rgShow(chatID)
		return map[bool]string{true: "★ added to favorites", false: "☆ removed from favorites"}[added]
	case "w32":
		if rgView32Matters(st.cur) {
			st.cur.W32 = !st.cur.W32
			st.pg = 0
			rgShow(chatID)
		}
	case "cp":
		if st.cur.Root != "" {
			post(chatID, "<code>"+esc(st.cur.String())+"</code>", "")
		}
	case "go":
		askText(chatID, "Send a registry path, for example <code>HKLM\\SOFTWARE\\Microsoft</code>. \"Computer\\HKEY_…\" also works.", `HKCU\Software`, func(c int64, txt string) {
			rgGoPath(c, txt)
		})
	case "ex":
		if st.cur.Root == "" {
			return "open a key first"
		}
		rgExport(chatID, st.cur)
		return "⏳ preparing the .reg…"
	case "q":
		base := st.cur
		if base.Root == "" {
			base = rgPath{Root: "HKCU", Sub: "Software"}
		}
		askText(chatID, "What to search for under <code>"+esc(rgShort(base.String(), 40))+"</code>?\nI check key and value names, as well as the text and numbers inside.", "part of a word", func(c int64, txt string) {
			rgSearchStart(c, base, txt)
		})
	case "sg":
		i, ok := rgIdx(arg, len(st.sr))
		if !ok {
			return rgStale
		}
		h := st.sr[i]
		st.cur, st.pg, st.mode, st.vname = h.P, 0, "", ""
		if h.IsVal {
			st.mode, st.vname = "val", h.Val
		}
		rgShow(chatID)
	case "sp":
		st.srPg, _ = strconv.Atoi(arg)
		rgShow(chatID)
	case "sh":
		st.mode = "sr"
		rgShow(chatID)
	case "nv":
		if why := writeOK(); why != "" {
			return why
		}
		st.mode = "nt"
		rgShow(chatID)
	case "t":
		if why := writeOK(); why != "" {
			return why
		}
		if i, ok := rgIdx(arg, len(rgNewTypes)); ok {
			rgNewValue(chatID, st.cur, rgNewTypes[i].Type, rgNewTypes[i].Hint)
		}
	case "nk":
		if why := writeOK(); why != "" {
			return why
		}
		rgNewKey(chatID, st.cur)
	case "dk":
		if why := writeOK(); why != "" {
			return why
		}
		rgDeleteKey(chatID, st.cur)
	case "ve":
		if why := writeOK(); why != "" {
			return why
		}
		return rgEditValue(chatID, st.cur, st.vname)
	case "vd":
		if why := writeOK(); why != "" {
			return why
		}
		rgDeleteValue(chatID, st.cur, st.vname)
	case "vc":
		m := "<code>" + esc(rgValName(st.vname)) + "</code>\n<code>" + esc(st.cur.String()) + "</code>"
		post(chatID, m, "")
	case "vf":
		rgSendValueFile(chatID, st.cur, st.vname)
		return "⏳ preparing the file…"
	case "z":
		if st.undo == nil {
			return "nothing to undo"
		}
		u := *st.undo
		if why := rgWriteDenied(role, u.Key); why != "" {
			return why
		}
		askConfirm(chatID, "undo: "+u.Desc+"?\nA backup is saved before the rollback, and it can be undone too.", func() { rgUndoRun(chatID, u) })
	case "bk":
		if role == roleViewer {
			return "backups are available to the operator and the owner"
		}
		st.bks, st.mode, st.pg = rgBakList(rgBakDir()), "bk", 0
		rgShow(chatID)
	case "bp":
		st.pg, _ = strconv.Atoi(arg)
		rgShow(chatID)
	case "b":
		i, ok := rgIdx(arg, len(st.bks))
		if role == roleViewer || !ok {
			return rgStale
		}
		st.bkSel, st.mode = filepath.Base(st.bks[i].File), "bc"
		rgShow(chatID)
	case "bs":
		if b, ok := rgBakFind(st); ok && role != roleViewer {
			safeGo(func() {
				sendFile("sendDocument", "document", chatID, b.File, "Registry backup of "+b.Time.Format("02.01.2006 15:04"))
			})
			return "⏳ sending…"
		}
		return "backup not found"
	case "br":
		b, ok := rgBakFind(st)
		if !ok || role == roleViewer {
			return "backup not found"
		}
		safeGo(func() {
			data, err := os.ReadFile(b.File)
			if err != nil {
				post(chatID, "❌ The backup could not be read: "+esc(err.Error()), "")
				return
			}
			handMu.Lock()
			defer handMu.Unlock()
			rgImportFlow(chatID, role, data, b.File, "backup of "+b.Time.Format("02.01 15:04"), b.W32)
		})
		return "⏳ reading the backup…"
	case "bd":
		b, ok := rgBakFind(st)
		if !ok || role == roleViewer {
			return "backup not found"
		}
		askConfirm(chatID, "delete the backup of "+b.Time.Format("02.01.2006 15:04")+" permanently?", func() {
			os.Remove(b.File)
			st.bks, st.mode, st.pg = rgBakList(rgBakDir()), "bk", 0
			rgShow(chatID)
		})
	}
	return ""
}

func rgGoPath(chatID int64, txt string) {
	p, err := rgParsePath(txt)
	if err != nil {
		post(chatID, "❌ "+esc(err.Error())+"\n\nTap \"🔎 Go to\" and try again.", "")
		return
	}
	rgChat = chatID
	rgOpen(chatID, rgStOf(chatID), p)
}

func rgCmd(chatID int64, arg string) {
	rgChat = chatID
	arg = strings.TrimSpace(arg)
	switch {
	case arg == "":
		resetPanel(chatID)
		showPanel(chatID, "rg:0")
	case strings.EqualFold(arg, "import"):
		post(chatID, "Send a .reg file with the caption <code>/reg import</code>.\n\nI will show what is in it, save backups of the affected keys, and only then apply it.", "")
	default:
		p, err := rgParsePath(arg)
		if err != nil {
			post(chatID, "❌ "+esc(err.Error()), "")
			return
		}
		resetPanel(chatID)
		st := rgStOf(chatID)
		st.cur, st.mode, st.pg = p, "", 0
		showPanel(chatID, "rg")
	}
}

func rgGate(chatID int64, p rgPath, f func()) {
	if why := rgWriteDenied(rgRole(), p); why != "" {
		post(chatID, "⛔ "+esc(why), "")
		return
	}
	if rgSystemKey(p) {
		askConfirm(chatID, "⚠️ system key ("+p.String()+"): a mistake here can stop Windows from booting. Continue anyway?", f)
		return
	}
	f()
}

func rgMutate(chatID int64, key rgPath, desc string, backup bool, op func() error, u rgUndo, after func(st *rgState)) {
	safeGo(func() {
		bak := ""
		if backup {
			var err error
			if u.ByVal {
				bak, err = rgBackupValue(key, u.NewVal)
			} else {
				bak, err = rgBackup(key)
			}
			if err != nil {
				post(chatID, "⚠️ Could not save a backup of the key, so nothing was changed: "+esc(rgFriendly(err)), "")
				return
			}
		}
		if err := op(); err != nil {
			post(chatID, "❌ Failed: "+esc(rgFriendly(err)), "")
			return
		}
		u.Key, u.Backup, u.Desc = key, bak, desc
		handMu.Lock()
		defer handMu.Unlock()
		st := rgStOf(chatID)
		st.undo = nil
		if u.Backup != "" || u.HasVal || u.NewKey {
			st.undo = &u
		}
		if after != nil {
			after(st)
		}
		rgChat = chatID
		post(chatID, "✅ "+esc(desc), kbJSON(kbRows{{btn("↩️ Undo last", "rg:z")}}))
		rgShow(chatID)
	})
}

func rgUndoRun(chatID int64, u rgUndo) {
	if why := rgWriteDenied(rgRole(), u.Key); why != "" {
		post(chatID, "⛔ "+esc(why), "")
		return
	}
	op := func() error {
		if u.HasVal {
			if err := rgBE.DelValue(u.Key, u.NewVal); err != nil {
				var en rgErrno
				if !errors.As(err, &en) || (en != 2 && en != 3) {
					return err
				}
			}
		}
		if u.NewKey {
			if err := rgBE.DelKey(u.Key, false); err != nil {
				return err
			}
			for k, i := u.Key.Parent(), 0; i < u.Up && rgBE.DelKey(k, false) == nil; k, i = k.Parent(), i+1 {
			}
		}
		if u.Backup != "" {
			return rgRunReg("import", u.Backup, rgViewFlag(u.Key.W32))
		}
		return nil
	}
	rgMutate(chatID, u.Key, "rollback: "+trunc(u.Desc, 40), true, op, rgUndo{NewVal: u.NewVal, ByVal: u.ByVal}, func(st *rgState) {
		if u.NewKey && st.mode == "" && st.cur.under(u.Key) {
			k := u.Key.Parent()
			for i := 0; i < u.Up && k.Sub != ""; i++ {
				if _, err := rgBE.List(k); err == nil {
					break
				}
				k = k.Parent()
			}
			st.cur = k
		}
	})
}

func rgSetJob(chatID int64, p rgPath, name string, typ uint32, data []byte, isNew bool, desc string) {
	u := rgUndo{NewVal: name, HasVal: isNew, ByVal: true}
	rgGate(chatID, p, func() {
		rgMutate(chatID, p, desc, true, func() error { return rgBE.Set(p, name, typ, data) }, u, func(st *rgState) {
			if st.mode == "nt" {
				st.mode = ""
			}
		})
	})
}

func rgEditValue(chatID int64, p rgPath, name string) string {
	v, err := rgBE.Get(p, name)
	if err != nil {
		return rgFriendly(err)
	}
	if !rgEditable(v.Type) || v.Big {
		return "this value is view-only"
	}
	prompt := map[uint32]string{
		rgSZ:     "New value text. An empty string is two quotes <code>\"\"</code>.",
		rgExpand: "New value text (may contain <code>%SystemRoot%</code>). An empty string is <code>\"\"</code>.",
		rgDword:  "New number: decimal or <code>0x…</code>. From 0 to 4294967295.",
		rgQword:  "New number: decimal or <code>0x…</code>.",
		rgMulti:  "A list: each item on a new line (in one message).",
		rgBin:    "Bytes in hex separated by spaces, for example <code>0A FF 10</code>. Empty: \"-\".",
		0:        "Bytes in hex separated by spaces, for example <code>0A FF 10</code>. Empty: \"-\".",
	}[v.Type]
	ph := trunc(rgPreview(v), 60)
	if v.Type == rgBin || v.Type == 0 {
		ph = trunc(rgHexFlat(v.Data[:min(len(v.Data), 20)]), 60)
	}
	askText(chatID, "<b>"+esc(trunc(rgValName(name), 60))+"</b>\n"+prompt, ph, func(c int64, txt string) {
		data, err := rgEncode(v.Type, txt)
		if err != nil {
			askRetry(c, "❌ "+esc(err.Error()))
			return
		}
		body, _ := rgCardBody(rgValue{Type: v.Type, Data: data, Size: len(data)})
		q := "change the value \"" + trunc(rgValName(name), 40) + "\" (" + rgTypeName(v.Type) + ") in " + rgShort(p.String(), 50) + " to:\n" + trunc(strings.ReplaceAll(body, "\n", " ⏎ "), 150) + "\n\nA backup of the value is saved."
		askConfirm(c, q, func() {
			rgSetJob(c, p, name, v.Type, data, false, "value \""+trunc(rgValName(name), 40)+"\" changed")
		})
	})
	return ""
}

func rgDeleteValue(chatID int64, p rgPath, name string) {
	rgGate(chatID, p, func() {
		askConfirm(chatID, "delete the value \""+trunc(rgValName(name), 40)+"\" from "+rgShort(p.String(), 50)+"?\nA backup of the value is saved, and it can be restored with the \"↩️\" button.", func() {
			rgMutate(chatID, p, "value \""+trunc(rgValName(name), 40)+"\" deleted", true,
				func() error { return rgBE.DelValue(p, name) }, rgUndo{NewVal: name, ByVal: true}, func(st *rgState) { st.mode = "" })
		})
	})
}

func rgNewValue(chatID int64, p rgPath, typ uint32, hint string) {
	askText(chatID, "Name of the new value. For \"(Default)\" send <code>@</code>.", "Name", func(c int64, name string) {
		if name == "@" {
			name = ""
		}
		if utf8.RuneCountInString(name) > 16383 || strings.ContainsRune(name, 0) {
			askRetry(c, "❌ The name is too long (up to 16383 characters).")
			return
		}
		askText(c, "Data: "+esc(hint)+".", rgTypeName(typ), func(c int64, txt string) {
			data, err := rgEncode(typ, txt)
			if err != nil {
				askRetry(c, "❌ "+esc(err.Error()))
				return
			}
			isNew := true
			note := ""
			if _, err := rgBE.Get(p, name); err == nil {
				isNew, note = false, "\n\n⚠️ Such a value already exists and will be replaced (a backup is saved)."
			}
			v := rgValue{Type: typ, Data: data, Size: len(data)}
			body, _ := rgCardBody(v)
			q := "create the value \"" + trunc(rgValName(name), 40) + "\" (" + rgTypeName(typ) + ") in " + rgShort(p.String(), 50) + ":\n" + trunc(strings.ReplaceAll(body, "\n", " ⏎ "), 150) + note
			rgGate(c, p, func() {
				askConfirm(c, q, func() {
					rgSetJob(c, p, name, typ, data, isNew, "value \""+trunc(rgValName(name), 40)+"\" saved")
				})
			})
		})
	})
}

func rgNewKey(chatID int64, p rgPath) {
	askText(chatID, "Name of the new key in <code>"+esc(rgShort(p.String(), 40))+"</code>:", "Name", func(c int64, name string) {
		name = strings.Trim(strings.TrimSpace(name), `\`)
		if name == "" || strings.ContainsAny(name, "/\x00") || utf8.RuneCountInString(name) > 255 {
			askRetry(c, "❌ Key name: up to 255 characters, without \"/\". Use a backslash for nested keys.")
			return
		}
		child := p
		child.Sub = strings.Trim(p.Sub+`\`+name, `\`)
		if _, err := rgBE.List(child); err == nil {
			post(c, "ℹ️ Such a key already exists.", "")
			return
		}
		up := 0
		for k := child.Parent(); k.Sub != p.Sub; k = k.Parent() {
			if _, err := rgBE.List(k); err == nil {
				break
			}
			up++
		}
		rgGate(c, child, func() {
			rgMutate(c, child, "key \""+trunc(name, 40)+"\" created", false,
				func() error { return rgBE.CreateKey(child) }, rgUndo{NewKey: true, Up: up}, nil)
		})
	})
}

func rgDeleteKey(chatID int64, p rgPath) {
	if why := rgDeleteBlocked(p); why != "" {
		post(chatID, "⛔ "+esc(why), "")
		return
	}
	info, err := rgBE.List(p)
	if err != nil {
		post(chatID, "❌ "+esc(rgFriendly(err)), "")
		return
	}
	del := func() {
		rgMutate(chatID, p, "key \""+trunc(p.Leaf(), 40)+"\" deleted", true,
			func() error { return rgBE.DelKey(p, len(info.Subs) > 0) }, rgUndo{}, func(st *rgState) {
				if st.cur.under(p) {
					st.cur, st.mode, st.pg = p.Parent(), "", 0
				}
			})
	}
	rgGate(chatID, p, func() {
		q := fmt.Sprintf("delete the key %s?\nSubkeys inside: %d, values: %d.\nA backup is saved.", rgShort(p.String(), 50), len(info.Subs), len(info.Vals))
		askConfirm(chatID, q, func() {
			if len(info.Subs) > 0 {
				askConfirm(chatID, fmt.Sprintf("are you sure? All %d subkeys and everything in them will be deleted along with the key.", len(info.Subs)), del)
				return
			}
			del()
		})
	})
}

func rgSendTemp(chatID int64, name string, data []byte, caption string) {
	os.MkdirAll(filesDir, 0o700)
	dir, err := os.MkdirTemp(filesDir, "remotool-reg-")
	if err != nil {
		post(chatID, "❌ "+esc(err.Error()), "")
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		post(chatID, "❌ "+esc(err.Error()), "")
		return
	}
	sendFile("sendDocument", "document", chatID, path, caption)
}

func rgExport(chatID int64, p rgPath) {
	safeGo(func() {
		text, n, skipped, err := rgExportText(p, time.Now().Add(40*time.Second))
		if err != nil {
			post(chatID, "❌ Export failed: "+esc(rgFriendly(err)), "")
			return
		}
		name := safeFileName(strings.ReplaceAll(p.String(), `\`, "_")) + ".reg"
		note := ""
		if skipped > 0 {
			note = fmt.Sprintf("\nNot readable: %d keys (left out).", skipped)
		}
		rgSendTemp(chatID, name, rgRegEncode(text), fmt.Sprintf("%s: %d values.%s\nTo restore into the registry, send the file with the caption /reg import", esc(p.String()), n, note))
	})
}

func rgSendValueFile(chatID int64, p rgPath, name string) {
	v, err := rgBE.Get(p, name)
	if err != nil || v.Big {
		post(chatID, "❌ The value could not be read.", "")
		return
	}
	txt := rgFullText(v)
	n := safeFileName(strings.TrimSuffix(trunc(rgValName(name), 40), "…")) + ".txt"
	safeGo(func() { rgSendTemp(chatID, n, []byte(txt), esc(p.String())) })
}

func rgImportFile(chatID int64, f incoming, role string) {
	if f.size > 5<<20 {
		post(chatID, "❌ The file is larger than 5 MB, so it does not look like a .reg for import.", "")
		return
	}
	data, err := downloadTelegramFile(f.fileID)
	if err != nil {
		post(chatID, "❌ Download failed: "+esc(err.Error()), "")
		return
	}
	handMu.Lock()
	defer handMu.Unlock()
	rgImportFlow(chatID, role, data, "", f.name, false)
}

func rgImportFlow(chatID int64, role string, data []byte, file, label string, w32 bool) {
	hs, nVals, err := rgRegHeaders(rgRegDecode(data))
	if err != nil {
		post(chatID, "❌ "+esc(err.Error()), "")
		return
	}
	dels := 0
	for i := range hs {
		hs[i].P.W32 = w32
	}
	if file != "" {
		data = nil
	}
	for _, h := range hs {
		if why := rgWriteDenied(role, h.P); why != "" {
			post(chatID, "⛔ Will not apply: "+esc(h.P.String())+" — "+esc(why), "")
			return
		}
		if h.Del {
			dels++
			if why := rgDeleteBlocked(h.P); why != "" {
				post(chatID, "⛔ Will not apply: the file deletes "+esc(h.P.String())+" — "+esc(why), "")
				return
			}
		}
	}
	tops := rgTopKeys(hs)
	if len(tops) > 30 {
		post(chatID, fmt.Sprintf("❌ The file contains %d unrelated keys, which is too many for a safe import. Split the file.", len(tops)), "")
		return
	}
	q := fmt.Sprintf("apply %s: %d keys, ≈%d values.", trunc(label, 40), len(hs), nVals)
	for i, k := range tops {
		if i == 5 {
			q += "\n…"
			break
		}
		q += "\n• " + rgShort(k.String(), 50)
	}
	if dels > 0 {
		q += fmt.Sprintf("\n⚠️ The file DELETES keys: %d.", dels)
	}
	for _, h := range hs {
		if rgSystemKey(h.P) {
			q += "\n⚠️ Affects a system key."
			break
		}
	}
	q += "\n\nBackups are saved first.\nA rollback restores the previous values, but does not remove what the import added."
	askConfirm(chatID, q, func() {
		safeGo(func() {
			var baks []string
			for _, k := range tops {
				b, err := rgBackup(k)
				if err != nil {
					post(chatID, "⚠️ Could not save a backup of "+esc(k.String())+": "+esc(rgFriendly(err))+". Nothing was applied.", "")
					return
				}
				if b != "" {
					baks = append(baks, b)
				}
			}
			path := file
			if path == "" {
				os.MkdirAll(filesDir, 0o700)
				dir, err := os.MkdirTemp(filesDir, "remotool-reg-")
				if err != nil {
					post(chatID, "❌ "+esc(err.Error()), "")
					return
				}
				defer os.RemoveAll(dir)
				path = filepath.Join(dir, "import.reg")
				if err := os.WriteFile(path, data, 0o600); err != nil {
					post(chatID, "❌ "+esc(err.Error()), "")
					return
				}
			}
			if err := rgRunReg("import", path, rgViewFlag(w32)); err != nil {
				post(chatID, "❌ Import failed: "+esc(err.Error())+"\n\nIf the key is under HKLM, turn on admin mode.\nBackups are in \"🗄 Backups\".", "")
				return
			}
			handMu.Lock()
			defer handMu.Unlock()
			st := rgStOf(chatID)
			msg := fmt.Sprintf("✅ Imported: %d keys.", len(hs))
			if len(tops) == 1 && len(baks) == 1 {
				st.undo = &rgUndo{Key: tops[0], Backup: baks[0], Desc: "import " + trunc(label, 30)}
				msg += "\n\n\"↩️\" restores the previous values from the backup.\nValues and keys added by the import stay."
			} else {
				msg += "\n\nBackups of the previous state are in \"🗄 Backups\"."
			}
			post(chatID, msg, "")
			if st.cur.Root != "" || st.mode != "" {
				rgChat = chatID
				rgShow(chatID)
			}
		})
	})
}

func rgSearchStart(chatID int64, base rgPath, q string) {
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	st := rgStOf(chatID)
	st.srQ, st.mode = q, "busy"
	rgChat = chatID
	rgShow(chatID)
	safeGo(func() {
		hits, timedOut := rgSearch(base, q, time.Now().Add(15*time.Second))
		handMu.Lock()
		defer handMu.Unlock()
		note := "under " + rgShort(base.String(), 40)
		if timedOut {
			note += " (timed out, showing what was found)"
		} else if len(hits) >= 50 {
			note += " (first 50)"
		}
		st.sr, st.srPg, st.srNote = hits, 0, note
		rgChat = chatID
		if st.mode == "busy" {
			st.mode = "sr"
			rgShow(chatID)
			return
		}
		post(chatID, fmt.Sprintf("🔍 Search \"%s\" is done: %d", esc(trunc(q, 30)), len(hits)), kbJSON(kbRows{{btn("Show", "rg:sh")}}))
	})
}

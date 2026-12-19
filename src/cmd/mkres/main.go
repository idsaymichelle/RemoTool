package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"
)

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="RemoTool" version="%s"/>
  <description>RemoTool: control this PC from your own Telegram bot</description>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security><requestedPrivileges><requestedExecutionLevel level="asInvoker" uiAccess="false"/></requestedPrivileges></security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application>
  </compatibility>
</assembly>
`

func main() {
	ver := flag.String("version", "1.0.0", "file and product version, a.b.c")
	flag.Parse()
	v := parts(*ver)
	four := fmt.Sprintf("%d.%d.%d.%d", v[0], v[1], v[2], v[3])
	info := versionInfo(v, map[string]string{
		"CompanyName":      "RemoTool",
		"FileDescription":  "RemoTool-Bot",
		"FileVersion":      four,
		"InternalName":     "RemoTool-Bot",
		"LegalCopyright":   "RemoTool",
		"OriginalFilename": "RemoTool-Bot.exe",
		"ProductName":      "RemoTool",
		"ProductVersion":   four,
	})
	man := []byte(fmt.Sprintf(manifest, four))
	for _, m := range []struct {
		file    string
		machine uint16
		reloc   uint16
	}{
		{"rsrc_windows_amd64.syso", 0x8664, 3},
		{"rsrc_windows_arm64.syso", 0xAA64, 2},
	} {
		if err := os.WriteFile(m.file, coff(m.machine, m.reloc, info, man), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("wrote", m.file)
	}
}

func parts(s string) [4]uint16 {
	var v [4]uint16
	for i, p := range strings.SplitN(s, ".", 4) {
		n, _ := strconv.Atoi(p)
		v[i] = uint16(n)
	}
	return v
}

func u16z(s string) []byte {
	var b bytes.Buffer
	for _, c := range utf16.Encode([]rune(s)) {
		binary.Write(&b, binary.LittleEndian, c)
	}
	b.Write([]byte{0, 0})
	return b.Bytes()
}

func pad4(b *bytes.Buffer) {
	for b.Len()%4 != 0 {
		b.WriteByte(0)
	}
}

func block(key string, value []byte, valueLen uint16, text bool, children ...[]byte) []byte {
	var b bytes.Buffer
	b.Write([]byte{0, 0})
	binary.Write(&b, binary.LittleEndian, valueLen)
	binary.Write(&b, binary.LittleEndian, map[bool]uint16{true: 1, false: 0}[text])
	b.Write(u16z(key))
	pad4(&b)
	b.Write(value)
	for _, c := range children {
		pad4(&b)
		b.Write(c)
	}
	out := b.Bytes()
	binary.LittleEndian.PutUint16(out, uint16(len(out)))
	return out
}

func versionInfo(v [4]uint16, strs map[string]string) []byte {
	ms, ls := uint32(v[0])<<16|uint32(v[1]), uint32(v[2])<<16|uint32(v[3])
	var fixed bytes.Buffer
	for _, x := range []uint32{0xFEEF04BD, 0x00010000, ms, ls, ms, ls, 0x3F, 0, 0x00040004, 1, 0, 0, 0} {
		binary.Write(&fixed, binary.LittleEndian, x)
	}
	keys := []string{"CompanyName", "FileDescription", "FileVersion", "InternalName", "LegalCopyright", "OriginalFilename", "ProductName", "ProductVersion"}
	var strings [][]byte
	for _, k := range keys {
		val := u16z(strs[k])
		strings = append(strings, block(k, val, uint16(len(val)/2), true))
	}
	table := block("040904B0", nil, 0, true, strings...)
	sfi := block("StringFileInfo", nil, 0, true, table)
	tr := []byte{0x09, 0x04, 0xB0, 0x04}
	vfi := block("VarFileInfo", nil, 0, true, block("Translation", tr, 4, false))
	return block("VS_VERSION_INFO", fixed.Bytes(), uint16(fixed.Len()), false, sfi, vfi)
}

func coff(machine, relocType uint16, info, man []byte) []byte {
	le := binary.LittleEndian
	type res struct {
		typ  uint32
		lang uint32
		data []byte
	}
	rs := []res{{16, 0x0409, info}, {24, 0x0409, man}}
	var sec bytes.Buffer
	dir := func(n int) {
		sec.Write(make([]byte, 12))
		binary.Write(&sec, le, uint16(0))
		binary.Write(&sec, le, uint16(n))
	}
	entry := func(id, off uint32) {
		binary.Write(&sec, le, id)
		binary.Write(&sec, le, off)
	}
	const sub = 0x80000000
	dir(2)
	entry(rs[0].typ, sub|32)
	entry(rs[1].typ, sub|56)
	for i := range rs {
		dir(1)
		entry(1, sub|uint32(80+24*i))
	}
	for i, r := range rs {
		dir(1)
		entry(r.lang, uint32(128+16*i))
	}
	dataAt := []uint32{160, 0}
	dataAt[1] = (dataAt[0] + uint32(len(info)) + 7) &^ 7
	var relocs []uint32
	for i, r := range rs {
		relocs = append(relocs, uint32(sec.Len()))
		binary.Write(&sec, le, dataAt[i])
		binary.Write(&sec, le, uint32(len(r.data)))
		binary.Write(&sec, le, uint32(0))
		binary.Write(&sec, le, uint32(0))
	}
	sec.Write(info)
	for uint32(sec.Len()) < dataAt[1] {
		sec.WriteByte(0)
	}
	sec.Write(man)
	for sec.Len()%8 != 0 {
		sec.WriteByte(0)
	}

	const hdr, shdr = 20, 40
	rawAt := uint32(hdr + shdr)
	relAt := rawAt + uint32(sec.Len())
	symAt := relAt + uint32(10*len(relocs))
	var f bytes.Buffer
	binary.Write(&f, le, machine)
	binary.Write(&f, le, uint16(1))
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, symAt)
	binary.Write(&f, le, uint32(1))
	binary.Write(&f, le, uint16(0))
	binary.Write(&f, le, uint16(0))
	f.WriteString(".rsrc\x00\x00\x00")
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, uint32(sec.Len()))
	binary.Write(&f, le, rawAt)
	binary.Write(&f, le, relAt)
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, uint16(len(relocs)))
	binary.Write(&f, le, uint16(0))
	binary.Write(&f, le, uint32(0x40000040))
	f.Write(sec.Bytes())
	for _, r := range relocs {
		binary.Write(&f, le, r)
		binary.Write(&f, le, uint32(0))
		binary.Write(&f, le, relocType)
	}
	f.WriteString(".rsrc\x00\x00\x00")
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, int16(1))
	binary.Write(&f, le, uint16(0))
	f.WriteByte(3)
	f.WriteByte(0)
	binary.Write(&f, le, uint32(4))
	return f.Bytes()
}

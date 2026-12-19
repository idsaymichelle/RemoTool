//go:build windows

package main

import (
	"strings"
	"unicode/utf16"
	"unsafe"
)

var (
	sxGetOEMCP = kernel32.NewProc("GetOEMCP")
	sxMBToWC   = kernel32.NewProc("MultiByteToWideChar")
)

func oemDecode(b []byte) string {
	ascii := true
	for _, c := range b {
		if c >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii || len(b) == 0 {
		return string(b)
	}
	cp, _, _ := sxGetOEMCP.Call()
	n, _, _ := sxMBToWC.Call(cp, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0, 0)
	if n == 0 {
		return strings.ToValidUTF8(string(b), "?")
	}
	w := make([]uint16, n)
	sxMBToWC.Call(cp, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&w[0])), n)
	return string(utf16.Decode(w))
}

//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

func hardenDLLSearch() {
	k := syscall.NewLazyDLL("kernel32.dll")
	if p := k.NewProc("SetDefaultDllDirectories"); p.Find() == nil {
		p.Call(0x800)
	}
	if p := k.NewProc("LoadLibraryExW"); p.Find() == nil {
		for _, n := range []string{"wlanapi.dll", "shlwapi.dll"} {
			if s, err := syscall.UTF16PtrFromString(n); err == nil {
				p.Call(uintptr(unsafe.Pointer(s)), 0, 0x800)
			}
		}
	}
}

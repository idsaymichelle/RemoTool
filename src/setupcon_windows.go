//go:build windows

package main

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

var (
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32.NewProc("SetConsoleMode")
)

const (
	enableEchoInput   = 0x0004
	enableVTProcessed = 0x0004
)

func consoleVT(out io.Writer) bool {
	f, ok := out.(*os.File)
	if !ok {
		return false
	}
	var m uint32
	if r, _, _ := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&m))); r == 0 {
		return false
	}
	r, _, _ := procSetConsoleMode.Call(f.Fd(), uintptr(m|enableVTProcessed))
	return r != 0
}

func consoleHostRich() bool {
	if _, _, build, st := sftVer(); st == 0 && build >= 22000 {
		return true
	}
	h, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	if h == 0 {
		return false
	}
	var buf [64]uint16
	n, _, _ := sftUser32.NewProc("GetClassNameW").Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return n > 0 && syscall.UTF16ToString(buf[:n]) != "ConsoleWindowClass"
}

func consoleRaw(in io.Reader) (restore func(), ok bool) {
	f, isFile := in.(*os.File)
	if !isFile {
		return func() {}, false
	}
	var m uint32
	if r, _, _ := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&m))); r == 0 {
		return func() {}, false
	}
	const lineInput = 0x0002
	if r, _, _ := procSetConsoleMode.Call(f.Fd(), uintptr(m&^(enableEchoInput|lineInput))); r == 0 {
		return func() {}, false
	}
	return func() { procSetConsoleMode.Call(f.Fd(), uintptr(m)) }, true
}

func setupConsole() (io.Reader, io.Writer, func()) {
	kernel32.NewProc("AllocConsole").Call()
	kernel32.NewProc("SetConsoleOutputCP").Call(65001)
	kernel32.NewProc("SetConsoleCP").Call(65001)
	in, err1 := os.OpenFile("CONIN$", os.O_RDWR, 0)
	out, err2 := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err1 != nil || err2 != nil {
		return os.Stdin, os.Stdout, func() {}
	}
	return in, out, func() {
		kernel32.NewProc("FreeConsole").Call()
	}
}

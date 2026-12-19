//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

var (
	elOpenToken   = advapi32.NewProc("OpenProcessToken")
	elGetTokenInf = advapi32.NewProc("GetTokenInformation")
	elShellExec   = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")
	elSecur32     = syscall.NewLazyDLL("secur32.dll")
	elUserNameEx  = elSecur32.NewProc("GetUserNameExW")
	elWtsapi      = syscall.NewLazyDLL("wtsapi32.dll")
	elWtsQuery    = elWtsapi.NewProc("WTSQuerySessionInformationW")
	elWtsFree     = elWtsapi.NewProc("WTSFreeMemory")
	elSessionID   = kernel32.NewProc("ProcessIdToSessionId")
	elSelfOnce    sync.Once
	elSelf        bool
)

const (
	elLockedWin = "🔒 This window runs as administrator (for example, Task Manager). Windows does not let programs without administrator rights control it. Turn on \"Admin mode\" in Settings."
	elLockedFg  = "🔒 The window in front runs as administrator (for example, Task Manager). Windows does not let RemoTool type, click or move the mouse over it without administrator rights. Turn on 🛡 Admin mode in Settings."
)

func elTokenElevated(proc uintptr) bool {
	var tok uintptr
	if r, _, _ := elOpenToken.Call(proc, 0x8, uintptr(unsafe.Pointer(&tok))); r == 0 {
		return false
	}
	defer procCloseHandle.Call(tok)
	var e, n uint32
	r, _, _ := elGetTokenInf.Call(tok, 20, uintptr(unsafe.Pointer(&e)), 4, uintptr(unsafe.Pointer(&n)))
	return r != 0 && e != 0
}

func isElevated() bool {
	elSelfOnce.Do(func() {
		p, _, _ := procGetCurrentProcess.Call()
		elSelf = elTokenElevated(p)
	})
	return elSelf
}

func pidElevated(pid uint32) bool {
	if pid == 0 {
		return false
	}
	p, _, err := procOpenProcess.Call(0x1000, 0, uintptr(pid))
	if p == 0 {
		return err == syscall.ERROR_ACCESS_DENIED
	}
	defer procCloseHandle.Call(p)
	return elTokenElevated(p)
}

func hwndElevated(h uintptr) bool {
	if h == 0 {
		return false
	}
	var pid uint32
	wmGetTid.Call(h, uintptr(unsafe.Pointer(&pid)))
	return pidElevated(pid)
}

func inBlocked(what string) string {
	if fgElevated() {
		return elLockedFg
	}
	return "error: " + what + " failed. The PC may be locked or showing a Windows security prompt."
}

func fgElevated() bool {
	if isElevated() {
		return false
	}
	fg, _, _ := wmGetFg.Call()
	return hwndElevated(fg)
}

func relaunchAsAdmin() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	args, _ := syscall.UTF16PtrFromString("--elevated")
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(exe))
	r, _, e := elShellExec.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(args)), uintptr(unsafe.Pointer(dir)), 0)
	if r > 32 {
		return nil
	}
	if e == syscall.Errno(1223) {
		return fmt.Errorf("the UAC prompt was declined: running as administrator was cancelled")
	}
	return fmt.Errorf("ShellExecute returned %d (%v)", r, e)
}

func wtsString(class uintptr) string {
	var sid uint32
	pid := syscall.Getpid()
	if r, _, _ := elSessionID.Call(uintptr(pid), uintptr(unsafe.Pointer(&sid))); r == 0 {
		return ""
	}
	var p *uint16
	var n uint32
	if r, _, _ := elWtsQuery.Call(0, uintptr(sid), class, uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&n))); r == 0 || p == nil {
		return ""
	}
	defer elWtsFree.Call(uintptr(unsafe.Pointer(p)))
	return syscall.UTF16ToString(unsafe.Slice(p, n/2))
}

func sessionUser() string {
	const wtsUserName, wtsDomainName = 5, 7
	if u := wtsString(wtsUserName); u != "" {
		return tsJoinUser(wtsString(wtsDomainName), u)
	}
	buf := make([]uint16, 256)
	n := uint32(len(buf))
	if r, _, _ := elUserNameEx.Call(2, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r != 0 {
		return syscall.UTF16ToString(buf)
	}
	return ""
}

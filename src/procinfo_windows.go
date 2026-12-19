//go:build windows

package main

import (
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	piOpenProcess  = kernel32.NewProc("OpenProcess")
	piQueryImage   = kernel32.NewProc("QueryFullProcessImageNameW")
	piProcessTimes = kernel32.NewProc("GetProcessTimes")
	piCloseHandle  = kernel32.NewProc("CloseHandle")
)

func procDetail(pid int) (string, time.Time) {
	h, _, _ := piOpenProcess.Call(0x1000, 0, uintptr(pid))
	if h == 0 {
		return "", time.Time{}
	}
	defer piCloseHandle.Call(h)
	var path string
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if r, _, _ := piQueryImage.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r != 0 {
		path = syscall.UTF16ToString(buf[:n])
	}
	var c, e, k, u syscall.Filetime
	var start time.Time
	if r, _, _ := piProcessTimes.Call(h, uintptr(unsafe.Pointer(&c)), uintptr(unsafe.Pointer(&e)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u))); r != 0 {
		start = time.Unix(0, c.Nanoseconds())
	}
	return path, start
}

var (
	piGetPrio   = kernel32.NewProc("GetPriorityClass")
	piSetPrio   = kernel32.NewProc("SetPriorityClass")
	piOpenThr   = kernel32.NewProc("OpenThread")
	piSuspend   = kernel32.NewProc("SuspendThread")
	piResume    = kernel32.NewProc("ResumeThread")
	piThrFirst  = kernel32.NewProc("Thread32First")
	piThrNext   = kernel32.NewProc("Thread32Next")
	piUser      = syscall.NewLazyDLL("user32.dll")
	piEnumWin   = piUser.NewProc("EnumWindows")
	piIsVisible = piUser.NewProc("IsWindowVisible")
	piWinTextW  = piUser.NewProc("GetWindowTextW")
	piWinPID    = piUser.NewProc("GetWindowThreadProcessId")
	piGetWindow = piUser.NewProc("GetWindow")
	piWinLong   = piUser.NewProc("GetWindowLongW")
	piDwmAttr   = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
)

func killPID(pid int) bool {
	for _, p := range snapshotProcesses() {
		if p.PID == pid {
			return !prProtected(p.Name, pid) && terminatePID(uint32(pid))
		}
	}
	return false
}

func procGetPrio(pid int) uint32 {
	h, _, _ := piOpenProcess.Call(0x1000, 0, uintptr(pid))
	if h == 0 {
		return 0
	}
	defer piCloseHandle.Call(h)
	c, _, _ := piGetPrio.Call(h)
	return uint32(c)
}

func procSetPrio(pid int, class uint32) bool {
	h, _, _ := piOpenProcess.Call(0x0200, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer piCloseHandle.Call(h)
	r, _, _ := piSetPrio.Call(h, uintptr(class))
	return r != 0
}

func procSuspend(pids []int, on bool) int {
	want := map[uint32]bool{}
	for _, p := range pids {
		want[uint32(p)] = true
	}
	snap, _, _ := procCreateToolhelp32Snapshot.Call(0x4, 0)
	if snap == 0 || snap == invalidHandle {
		return 0
	}
	defer piCloseHandle.Call(snap)
	var te struct {
		Size, Usage, TID, PID uint32
		BasePri, DeltaPri     int32
		Flags                 uint32
	}
	te.Size = uint32(unsafe.Sizeof(te))
	n := 0
	for r, _, _ := piThrFirst.Call(snap, uintptr(unsafe.Pointer(&te))); r != 0; r, _, _ = piThrNext.Call(snap, uintptr(unsafe.Pointer(&te))) {
		if !want[te.PID] {
			continue
		}
		h, _, _ := piOpenThr.Call(0x2, 0, uintptr(te.TID))
		if h == 0 {
			continue
		}
		if on {
			if p, _, _ := piSuspend.Call(h); uint32(p) != 0xFFFFFFFF {
				n++
			}
		} else {
			prev, _, _ := piResume.Call(h)
			for i := 0; i < 64 && uint32(prev) > 1 && uint32(prev) != 0xFFFFFFFF; i++ {
				prev, _, _ = piResume.Call(h)
			}
			if uint32(prev) != 0xFFFFFFFF && prev != 0 {
				n++
			}
		}
		piCloseHandle.Call(h)
	}
	return n
}

var (
	pwMu  sync.Mutex
	pwOut []procWin
	pwCB  = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if v, _, _ := piIsVisible.Call(hwnd); v == 0 {
			return 1
		}
		if o, _, _ := piGetWindow.Call(hwnd, 4); o != 0 {
			return 1
		}
		if ex, _, _ := piWinLong.Call(hwnd, ^uintptr(19)); uint32(ex)&0x80 != 0 {
			return 1
		}
		var cloaked uint32
		if r, _, _ := piDwmAttr.Call(hwnd, 14, uintptr(unsafe.Pointer(&cloaked)), 4); r == 0 && cloaked != 0 {
			return 1
		}
		buf := make([]uint16, 256)
		n, _, _ := piWinTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 {
			return 1
		}
		var pid uint32
		piWinPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		pwOut = append(pwOut, procWin{PID: int(pid), Title: syscall.UTF16ToString(buf[:n])})
		return 1
	})
)

func procWindows() []procWin {
	pwMu.Lock()
	defer pwMu.Unlock()
	pwOut = nil
	piEnumWin.Call(pwCB, 0)
	return pwOut
}

//go:build windows

package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

var (
	pwPowrprof    = syscall.NewLazyDLL("powrprof.dll")
	pwSetSuspend  = pwPowrprof.NewProc("SetSuspendState")
	pwNtPowerInfo = pwPowrprof.NewProc("CallNtPowerInformation")
	pwLookupPriv  = advapi32.NewProc("LookupPrivilegeValueW")
	pwAdjustPriv  = advapi32.NewProc("AdjustTokenPrivileges")
	pwOpenToken   = advapi32.NewProc("OpenProcessToken")
	pwPostMessage = user32.NewProc("PostMessageW")
	pwExecState   = kernel32.NewProc("SetThreadExecutionState")
)

type pwCapsT struct {
	_                [5]byte
	S3, S4           bool
	_                bool
	HiberFilePresent bool
	_                [11]byte
	AoAc             bool
	_                [55]byte
}

const (
	_ = uint(unsafe.Sizeof(pwCapsT{}) - 76)
	_ = uint(76 - unsafe.Sizeof(pwCapsT{}))
	_ = uint(unsafe.Offsetof(pwCapsT{}.HiberFilePresent) - 8)
	_ = uint(8 - unsafe.Offsetof(pwCapsT{}.HiberFilePresent))
	_ = uint(unsafe.Offsetof(pwCapsT{}.AoAc) - 20)
	_ = uint(20 - unsafe.Offsetof(pwCapsT{}.AoAc))
)

func pwReadCaps() (c pwCapsT, ok bool) {
	r, _, _ := pwNtPowerInfo.Call(4, 0, 0, uintptr(unsafe.Pointer(&c)), unsafe.Sizeof(c))
	return c, r == 0
}

func pwCaps() (sleep, hibernate, modernStandby bool) {
	c, ok := pwReadCaps()
	if !ok {
		return false, false, false
	}
	return c.S3, c.S4 && c.HiberFilePresent, c.AoAc
}

func pwPrivilege() error {
	p, _, _ := procGetCurrentProcess.Call()
	var tok uintptr
	if r, _, e := pwOpenToken.Call(p, 0x28, uintptr(unsafe.Pointer(&tok))); r == 0 {
		return e
	}
	defer procCloseHandle.Call(tok)
	name, _ := syscall.UTF16PtrFromString("SeShutdownPrivilege")
	var tp struct {
		Count uint32
		Luid  [8]byte
		Attr  uint32
	}
	tp.Count, tp.Attr = 1, 2
	if r, _, e := pwLookupPriv.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&tp.Luid))); r == 0 {
		return e
	}
	r, _, e := pwAdjustPriv.Call(tok, 0, uintptr(unsafe.Pointer(&tp)), 0, 0, 0)
	if r == 0 {
		return e
	}
	if e == syscall.Errno(1300) {
		return e
	}
	return nil
}

func pwSuspend(hib uintptr) string {
	if err := pwPrivilege(); err != nil {
		return "error: no shutdown privilege: " + err.Error()
	}
	if r, _, e := pwSetSuspend.Call(hib, 0, 0); r == 0 {
		return fmt.Sprintf("error: SetSuspendState: %v", e)
	}
	return "done"
}

func pwSleep() string {
	if _, _, ms := pwCaps(); ms {
		pwMonitor(false)
		return "This PC has no classic sleep (Modern Standby). Turn the screen off and the PC will enter standby on its own"
	}
	return pwSuspend(0)
}

func pwHibernate() string {
	if _, h, _ := pwCaps(); !h {
		return "Hibernation is off. Turn it on with: powercfg /hibernate on (as administrator)"
	}
	return pwSuspend(1)
}

func pwMonitor(on bool) string {
	if !on {
		pwPostMessage.Call(0xFFFF, 0x0112, 0xF170, 2)
		return "monitor turned off"
	}
	var res uintptr
	wmSendTimeout.Call(0xFFFF, 0x0112, 0xF170, ^uintptr(0), 0x0002, 3000, uintptr(unsafe.Pointer(&res)))
	pwExecState.Call(0x00000002 | 0x00000001)
	time.Sleep(300 * time.Millisecond)
	inSend([]inInput{inMouseIn(1, 0, 0, 0x0001), inMouseIn(-1, 0, 0, 0x0001)})
	return "monitor turned on"
}

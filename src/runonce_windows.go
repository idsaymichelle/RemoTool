//go:build windows

package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var roShellExecEx = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteExW")

type roShellInfo struct {
	cbSize    uint32
	fMask     uint32
	hwnd      uintptr
	verb      *uint16
	file      *uint16
	params    *uint16
	dir       *uint16
	show      int32
	instApp   uintptr
	idList    uintptr
	class     *uint16
	keyClass  uintptr
	hotKey    uint32
	iconOrMon uintptr
	process   uintptr
}

func roStart(path, dir string) (wait func(), err error) {
	file, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	for _, k := range secretEnv {
		os.Unsetenv(k)
	}
	d, _ := syscall.UTF16PtrFromString(dir)
	verb, _ := syscall.UTF16PtrFromString("open")
	si := roShellInfo{fMask: 0x40 | 0x100 | 0x400, verb: verb, file: file, dir: d, show: 1}
	si.cbSize = uint32(unsafe.Sizeof(si))
	if r, _, e := roShellExecEx.Call(uintptr(unsafe.Pointer(&si))); r == 0 {
		if e == syscall.Errno(1223) {
			return nil, fmt.Errorf("the UAC prompt on the PC was declined")
		}
		return nil, fmt.Errorf("Windows could not start it (%v)", e)
	}
	return func() {
		if si.process != 0 {
			trgWaitOne.Call(si.process, 0xFFFFFFFF)
			procCloseHandle.Call(si.process)
		}
	}, nil
}

//go:build windows

package main

import (
	"os/exec"
	"strconv"
	"syscall"
)

func hideCmd(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func fileHide(path string) {
	if p, err := syscall.UTF16PtrFromString(path); err == nil {
		if a, err := syscall.GetFileAttributes(p); err == nil {
			syscall.SetFileAttributes(p, a|syscall.FILE_ATTRIBUTE_HIDDEN)
		}
	}
}

func killTree(pid int) { run("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)) }

var (
	hjCreate = kernel32.NewProc("CreateJobObjectW")
	hjAssign = kernel32.NewProc("AssignProcessToJobObject")
	hjTerm   = kernel32.NewProc("TerminateJobObject")
)

func jobNew() uintptr {
	h, _, _ := hjCreate.Call(0, 0)
	return h
}

func jobAdd(h uintptr, pid int) bool {
	p, _, _ := procOpenProcess.Call(0x0100|0x0001, 0, uintptr(pid))
	if p == 0 {
		return false
	}
	defer procCloseHandle.Call(p)
	r, _, _ := hjAssign.Call(h, p)
	return r != 0
}

func jobKill(h uintptr) { hjTerm.Call(h, 1) }

func jobClose(h uintptr) {
	if h != 0 {
		procCloseHandle.Call(h)
	}
}

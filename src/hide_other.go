//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func hideCmd(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killTree(pid int) { syscall.Kill(-pid, syscall.SIGKILL) }

func jobNew() uintptr          { return 0 }
func jobAdd(uintptr, int) bool { return false }
func jobKill(uintptr)          {}
func jobClose(uintptr)         {}

func fileHide(string) {}

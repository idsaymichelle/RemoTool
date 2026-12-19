//go:build !windows

package main

import (
	"os"
	"time"
)

func procDetail(pid int) (string, time.Time) { return "", time.Time{} }

func procGetPrio(int) uint32       { return 0 }
func procSetPrio(int, uint32) bool { return false }
func procSuspend([]int, bool) int  { return 0 }
func procWindows() []procWin       { return nil }

func killPID(pid int) bool {
	if prProtected("", pid) {
		return false
	}
	p, err := os.FindProcess(pid)
	return err == nil && p.Kill() == nil
}

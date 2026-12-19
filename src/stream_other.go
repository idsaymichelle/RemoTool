//go:build !windows

package main

import (
	"os/exec"
	"time"
)

func stPrep(c *exec.Cmd) { hideCmd(c) }

func stAttach(int) bool { return true }

func stCPUTime(pid int) (time.Duration, bool) { return 0, false }

//go:build !windows

package main

import (
	"os/exec"
)

const tsOnlyWindows = "Task Scheduler is available on Windows only"

func autostartTaskEnable() string      { return tsOnlyWindows }
func autostartTaskDisable() string     { return tsOnlyWindows }
func autostartTaskStatus() bool        { return false }
func uninstallRun(bool) (string, bool) { return "uninstall is available on Windows only", false }

func tsHandOver() bool { return false }

func tsStartDetached(exe, dir string, args []string, env ...string) (*exec.Cmd, error) {
	c := exec.Command(exe, args...)
	c.Dir = dir
	c.Env = append(childEnv(), env...)
	return c, c.Start()
}

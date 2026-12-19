//go:build !windows

package main

import "runtime"

func pwUnsupported() string { return "not supported on " + runtime.GOOS }

func pwPmset(arg string) string {
	if runtime.GOOS != "darwin" {
		return pwUnsupported()
	}
	run("pmset", arg)
	return "done"
}

func pwSleep() string     { return pwPmset("sleepnow") }
func pwHibernate() string { return pwUnsupported() }
func pwCaps() (sleep, hibernate, modernStandby bool) {
	return runtime.GOOS == "darwin", false, false
}
func pwMonitor(on bool) string {
	if on {
		return pwUnsupported()
	}
	return pwPmset("displaysleepnow")
}

//go:build !windows

package main

import "runtime"

func inUnsupported() string { return "not supported on " + runtime.GOOS }

func sysType(text string) string   { return inUnsupported() }
func sysKey(combo string) string   { return inUnsupported() }
func sysReleaseKeys() string       { return inUnsupported() }
func sysMouse(arg string) string   { return inUnsupported() }
func sysMedia(arg string) string   { return inUnsupported() }
func sysMonitor(arg string) string { return inUnsupported() }
func sysIdle() int                 { return -1 }

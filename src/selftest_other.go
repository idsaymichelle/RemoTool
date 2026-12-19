//go:build !windows

package main

import "runtime"

func sftPlatformChecks() []sftCheck { return nil }

func sftOSInfo() string { return runtime.GOOS + "/" + runtime.GOARCH }

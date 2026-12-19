//go:build windows

package main

import "os"

func startUnelevated() {
	if exe, err := os.Executable(); err == nil {
		spawn("explorer.exe", exe)
	}
}

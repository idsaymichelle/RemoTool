//go:build !windows

package main

import (
	"errors"
	"runtime"
	"strconv"
	"time"
)

func ckShellArgs(_, code string) []string { return []string{"sh", "-c", code} }

func ckPingArgs(host string, timeout time.Duration) []string {
	w := strconv.Itoa(max(int(timeout.Seconds()), 1))
	if runtime.GOOS == "darwin" {
		w = strconv.Itoa(int(timeout.Milliseconds()))
	}
	return []string{"ping", "-c", "1", "-W", w, "--", host}
}

func ckEvlQuery(Check) (int, string, error) {
	return 0, "", errors.New("the event log is only available on Windows")
}

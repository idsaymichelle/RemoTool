//go:build !windows

package main

import (
	"fmt"
	"runtime"
)

func featWin(arg string) string { return "not supported on " + runtime.GOOS }

func wmUnsupported() error {
	return fmt.Errorf("not supported on %s", runtime.GOOS)
}

func captureWindowH(h uintptr, path string) error { return wmUnsupported() }

func wmResolve(c wmCmd) (uintptr, error) { return 0, wmUnsupported() }

func wmHwnd(n int) (uintptr, error) { return 0, wmUnsupported() }

func wmListInfo() []wmInfo { return nil }

func wmDescribe(h uintptr) (title, exe string, ok bool) { return "", "", false }

func wmAct(h uintptr, verb string, arg int) string { return wmUnsupported().Error() }

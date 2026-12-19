//go:build !windows

package main

import "errors"

func isElevated() bool          { return false }
func pidElevated(uint32) bool   { return false }
func hwndElevated(uintptr) bool { return false }
func fgElevated() bool          { return false }
func relaunchAsAdmin() error    { return errors.New("Windows only") }

//go:build !windows

package main

import (
	"errors"
	"time"
)

func apShellOpen(string) error { return errors.New("Windows only") }
func apStartRoots() []string   { return nil }
func apOpenStore(string) error { return errors.New("Windows only") }
func apStoreApps() []apApp     { return nil }

func apReadPrograms() []apProg { return nil }
func apRunRaw(string, string, time.Duration) (int, error) {
	return 0, errors.New("Windows only")
}

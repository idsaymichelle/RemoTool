//go:build !windows

package main

import "archive/zip"

func zipLocked(*zip.Writer, string, string) bool { return false }

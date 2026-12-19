//go:build !windows

package main

import (
	"io"
	"os"
)

func setupConsole() (io.Reader, io.Writer, func()) { return os.Stdin, os.Stdout, func() {} }

func consoleVT(io.Writer) bool            { return false }
func consoleRaw(io.Reader) (func(), bool) { return func() {}, false }
func consoleHostRich() bool               { return false }

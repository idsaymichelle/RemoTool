package main

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	d, _ := os.MkdirTemp("", "remotool-test")
	os.Setenv("REMOTOOL_DATA", d)
	code := m.Run()
	os.RemoveAll(d)
	os.Exit(code)
}

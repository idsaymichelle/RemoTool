//go:build !windows

package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

func oemDecode(b []byte) string { return strings.ToValidUTF8(string(b), "?") }

func netRates() (rxBps, txBps float64, ok bool) { return 0, 0, false }

func topCPU(n int) []struct {
	PID  int
	Name string
	CPU  float64
} {
	type row = struct {
		PID  int
		Name string
		CPU  float64
	}
	b, err := exec.Command("ps", "-Ao", "pid=,pcpu=,comm=").Output()
	if err != nil {
		return nil
	}
	var out []row
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		cpu, e2 := strconv.ParseFloat(f[1], 64)
		if e1 != nil || e2 != nil {
			continue
		}
		out = append(out, row{pid, filepath.Base(strings.Join(f[2:], " ")), cpu / float64(runtime.NumCPU())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CPU > out[j].CPU })
	if n >= 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

func recycle(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("osascript", "-e", `on run argv
tell application "Finder" to delete POSIX file (item 1 of argv)
end run`, abs).Run()
	case "linux":
		return exec.Command("gio", "trash", abs).Run()
	}
	return errors.New("Recycle Bin is unavailable")
}

//go:build !windows

package main

import (
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

func readSnapshot() SysSnapshot {
	s := SysSnapshot{BatPercent: -1}
	if runtime.GOOS == "darwin" {
		s.MemTotal = uint64(atof(strings.TrimSpace(run("sysctl", "-n", "hw.memsize"))))
	}
	if out := run("df", "-k", "/"); out != "" {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) >= 2 {
			f := strings.Fields(lines[1])
			if len(f) >= 4 {
				total := atof(f[1]) * 1024
				avail := atof(f[3]) * 1024
				s.DiskTotal = uint64(total)
				s.DiskUsed = uint64(total - avail)
			}
		}
	}
	return s
}

func snapshotProcesses() []ProcInfo { return listProcs() }

func listProcs() []ProcInfo {
	out := run("ps", "-A", "-o", "pid=,rss=,comm=")
	var procs []ProcInfo
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		rss, _ := strconv.ParseFloat(f[1], 64)
		procs = append(procs, ProcInfo{PID: pid, Name: strings.Join(f[2:], " "), MemBytes: uint64(rss) * 1024})
	}
	sort.Slice(procs, func(a, b int) bool { return procs[a].MemBytes > procs[b].MemBytes })
	return procs
}

func killProc(arg string) string {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "specify a PID or process name"
	}
	self := os.Getpid()
	if _, err := strconv.Atoi(arg); err == nil {
		if arg == strconv.Itoa(self) {
			return "not ending myself"
		}
		if err := exec.Command("kill", "-9", arg).Run(); err != nil {
			return "failed: " + err.Error()
		}
		return "ended PID " + arg
	}
	if err := exec.Command("pkill", "-9", "-f", arg).Run(); err != nil {
		return "process not found: " + arg
	}
	return "signal sent: " + arg
}

func atof(s string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return f
}

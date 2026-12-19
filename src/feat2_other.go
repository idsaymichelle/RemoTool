//go:build !windows

package main

import (
	"os"
	"runtime"
	"strings"
)

func wifiInfo() string {
	s := "no data"
	if runtime.GOOS == "darwin" {
		s = strings.TrimSpace(run("networksetup", "-getairportnetwork", "en0"))
	}
	return s + "\n" + f2LocalIPs()
}

func netConns(filter string) string { return run("sh", "-c", "netstat -an | head -40") }

func installedApps(filter string) string {
	if runtime.GOOS != "darwin" {
		return "no data"
	}
	es, _ := os.ReadDir("/Applications")
	var apps []f2App
	for _, e := range es {
		apps = append(apps, f2App{Name: strings.TrimSuffix(e.Name(), ".app")})
	}
	return f2FormatApps(f2PrepApps(apps, filter))
}

func f2ForegroundExe() string { return "unknown" }

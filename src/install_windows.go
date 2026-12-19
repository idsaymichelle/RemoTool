//go:build windows

package main

import (
	"os"
	"path/filepath"
	"time"
)

func uninstallExtras() {
	var wg bool
	if stateGet("ffmpeg.winget", &wg) && wg {
		apRunWinget(3*time.Minute, "uninstall", "-e", "--id", "Gyan.FFmpeg.Essentials", "--silent", "--accept-source-agreements", "--disable-interactivity")
	}
}

func instLegacyClean() {
	c := cfgOpt()
	if c.Name != "" {
		return
	}
	old := instLegacyPath(c, cfgPrograms())
	exe, _ := os.Executable()
	if samePath(old, exe) || !fileExists(old) {
		return
	}
	if oc := cfgFromPath(old); oc != nil && oc.Instance == c.Instance && len(oc.Users) > 0 && oc.Users[0] == owner {
		if os.Remove(old) == nil {
			os.Remove(filepath.Dir(old))
		}
	}
}

func instRemoveSource() {
	var p string
	stateGet("install.src", &p)
	exe, _ := os.Executable()
	if p == "" || samePath(p, exe) {
		return
	}
	if c := cfgFromPath(p); c != nil && c.Instance == cfgOpt().Instance && len(c.Users) > 0 && c.Users[0] == owner {
		os.Remove(p)
	}
}

func instHandOver() bool {
	if startedWith("--elevated") || os.Getenv("REMOTOOL_DATA") != "" || os.Getenv("REMOTOOL_INSTALLED") != "" ||
		cfgFromExe() == nil {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	dst := instPath(exe, cfgOpt(), cfgPrograms())
	if samePath(exe, dst) {
		return false
	}
	if !singleInstance() {
		return false
	}
	releaseInstance()
	src, e1 := os.Stat(exe)
	cur, e2 := os.Stat(dst)
	if e2 != nil || (e1 == nil && !src.ModTime().Before(cur.ModTime())) {
		if err := asCopyExe(dst); err != nil {
			logf("install: %v — running from %s", err, exe)
			return false
		}
	}
	var args []string
	for _, a := range os.Args[1:] {
		if a != "--task" {
			args = append(args, a)
		}
	}
	if _, err := tsStartDetached(dst, filepath.Dir(dst), args, "REMOTOOL_INSTALLED=1", "REMOTOOL_SRC="+exe); err != nil {
		logf("install: could not start %s: %v", dst, err)
		return false
	}
	return true
}

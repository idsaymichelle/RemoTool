//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func tsSchtasks(args ...string) (string, int) {
	if len(args) > 0 && args[0] != "/Query" {
		tsCacheDrop()
	}
	c := exec.Command(sys32("schtasks"), args...)
	hideCmd(c)
	c.Env = childEnv()
	out, err := c.CombinedOutput()
	code := 0
	if err != nil {
		code = -1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
	}
	return string(out), code
}

func tsErr(out string) string {
	out = strings.TrimSpace(out)
	if r := []rune(out); len(r) > 300 {
		out = string(r[:300])
	}
	return "❌ Task Scheduler returned an error:\n" + out + "\nTry: /autostart run"
}

func tsUser() string {
	if u := sessionUser(); u != "" {
		return u
	}
	return tsJoinUser(os.Getenv("USERDOMAIN"), os.Getenv("USERNAME"))
}

func autostartTaskEnable() string {
	exists, unlock := asTaskState()
	return tsEnable(unlock || !exists)
}

const tsNoUnlock = "Windows did not accept start on unlock; it is turned off"

func tsEnable(unlock bool) string {
	exe, err := os.Executable()
	if err != nil {
		return "could not determine the program path: " + err.Error()
	}
	f := filepath.Join(filesDir, "remotool_task.xml")
	defer os.Remove(f)
	create := func(unlock bool) (string, bool) {
		if err := os.WriteFile(f, tsTaskXML(tsUser(), exe, filepath.Dir(exe), time.Now(), isElevated() && adminMode(), unlock), 0o600); err != nil {
			return "could not write the task XML: " + err.Error(), false
		}
		out, code := tsSchtasks("/Create", "/TN", tsTaskName, "/XML", f, "/F")
		return out, code == 0
	}
	out, ok := create(unlock)
	if !ok && unlock {
		if _, ok = create(false); ok {
			return "✅ " + tsNoUnlock
		}
	}
	if !ok {
		return tsErr(out)
	}
	return "✅ Autostart is on: RemoTool starts with Windows and, if the program closes, restarts itself within a minute."
}

func autostartTaskDisable() string {
	if out, code := tsSchtasks("/Delete", "/TN", tsTaskName, "/F"); code != 0 {
		if !autostartTaskStatus() {
			return "the Task Scheduler job was already removed"
		}
		return tsErr(out)
	}
	return "✅ Task Scheduler job removed"
}

func autostartTaskStatus() bool {
	exists, _ := asTaskState()
	return exists
}

func tsTasks() []string {
	out, code := tsSchtasks("/Query", "/FO", "CSV", "/NH")
	if code != 0 {
		return nil
	}
	var names []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(strings.ToLower(l), strings.ToLower(`"`+filepath.Dir(tsTaskName)+`\`)) {
			if n, _, ok := strings.Cut(l[1:], `"`); ok {
				names = append(names, n)
			}
		}
	}
	return names
}

func uninstallRun(keepEnv bool) (string, bool) {
	var b strings.Builder
	tsCacheDrop()
	pre, _ := asTaskState()
	names := tsTasks()
	mayRemain := false
	for _, t := range append(append([]string(nil), names...), tsTaskName) {
		if _, code := tsSchtasks("/Delete", "/TN", t, "/F"); code != 0 && t == tsTaskName && !pre && adminMode() && !isElevated() {
			mayRemain = true
		}
	}
	autostartDisable()
	asFolderDisable()
	tasks := tsTasks()
	if exists, _ := asTaskState(); exists {
		tasks = append(tasks, tsTaskName)
	} else if mayRemain {
		tasks = append(tasks, tsTaskName+" (possibly created with administrator rights)")
	}
	left := uninstallLeft(tasks, autostartExists(), asFolderOn())
	if left == "" {
		b.WriteString("• autostart (registry, Startup folder shortcut) and Task Scheduler jobs removed\n\n")
	} else {
		b.WriteString(left + "\n\n")
	}
	exe, err := os.Executable()
	if err != nil {
		return b.String() + "could not determine the program path, files not removed", false
	}
	dir, data := filepath.Dir(exe), dataDir()
	if ours := false; data == dir && stateGet("ffmpeg.ours", &ours) && ours {
		os.Remove(filepath.Join(data, "ffmpeg.exe"))
	}
	pid := strconv.Itoa(os.Getpid())
	script := tsUninstallBat(pid, keepEnv, isElevated(), data != dir,
		os.Getenv("REMOTOOL_DATA") == "" && filepath.Base(data) == "RemoTool")
	bat := filepath.Join(os.TempDir(), "remotool-uninstall-"+pid+".bat")
	if err := os.WriteFile(bat, []byte(script), 0o600); err != nil {
		return b.String() + "could not write the uninstall script: " + err.Error(), false
	}
	if err := tsSpawnDetached(bat, "RT_EXE="+exe, "RT_DIR="+dir, "RT_DATA="+data, "RT_FILES="+filesDir); err != nil {
		return b.String() + "could not start self-removal: " + err.Error(), false
	}
	b.WriteString("• the program, settings and temporary files will be removed right after this message\n")
	if keepEnv {
		b.WriteString("• the .env file was kept\n")
	}
	return "🗑 <b>" + esc(pcSelfName()) + "</b>: RemoTool " + map[bool]string{true: "is removed from this PC", false: "is not fully removed"}[left == ""] + "\n\n" + esc(b.String()), true
}

func tsHandOver() bool {
	for _, a := range os.Args[1:] {
		if a == "--task" {
			return false
		}
	}
	if !autostartTaskStatus() {
		return false
	}
	if adminMode() && !isElevated() || !strings.HasPrefix(autostartTaskEnable(), "✅") {
		return false
	}
	releaseInstance()
	if _, code := tsSchtasks("/Run", "/TN", tsTaskName); code != 0 {
		singleInstance()
		return false
	}
	for i := 0; i < 20; i++ {
		time.Sleep(500 * time.Millisecond)
		if !singleInstance() {
			return true
		}
		if i < 19 {
			releaseInstance()
		}
	}
	return false
}

func tsStartDetached(exe, dir string, args []string, env ...string) (*exec.Cmd, error) {
	mk := func(breakaway bool) *exec.Cmd {
		c := exec.Command(exe, args...)
		hideCmd(c)
		c.Dir = dir
		c.Env = append(childEnv(), env...)
		if breakaway {
			c.SysProcAttr.CreationFlags |= 0x01000000 | 0x00000200
		}
		return c
	}
	c := mk(true)
	if c.Start() == nil {
		return c, nil
	}
	c = mk(false)
	return c, c.Start()
}

func tsSpawnDetached(bat string, env ...string) error {
	_, err := tsStartDetached(sys32("cmd"), "", []string{"/c", bat}, env...)
	return err
}

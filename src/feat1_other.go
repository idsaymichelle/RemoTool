//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func findPC(sec int) string {
	if runtime.GOOS != "darwin" {
		return "not supported on this OS"
	}
	if sec <= 0 {
		sec = 15
	}
	go func() {
		end := time.Now().Add(time.Duration(sec) * time.Second)
		for time.Now().Before(end) {
			exec.Command("afplay", "/System/Library/Sounds/Glass.aiff").Run()
		}
	}()
	return fmt.Sprintf("🔔 ringing for %d s", sec)
}

func clipGet() (string, error) {
	var c *exec.Cmd
	if runtime.GOOS == "darwin" {
		c = exec.Command("pbpaste")
	} else {
		c = exec.Command("xclip", "-selection", "clipboard", "-o")
	}
	b, err := c.Output()
	return string(b), err
}

func clipSet(text string) error {
	var c *exec.Cmd
	if runtime.GOOS == "darwin" {
		c = exec.Command("pbcopy")
	} else {
		c = exec.Command("xclip", "-selection", "clipboard")
	}
	c.Stdin = strings.NewReader(text)
	return c.Run()
}

func clipImage(path string) (bool, error) {
	if runtime.GOOS == "darwin" {
		return false, errors.New("not supported on macOS")
	}
	b, err := exec.Command("xclip", "-selection", "clipboard", "-t", "image/png", "-o").Output()
	if err != nil || len(b) == 0 {
		return false, nil
	}
	return true, os.WriteFile(path, b, 0o600)
}

func clipSetImage(pngPath string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("osascript", "-e", fmt.Sprintf(`set the clipboard to (read (POSIX file %q) as «class PNGf»)`, pngPath)).Run()
	}
	return exec.Command("xclip", "-selection", "clipboard", "-t", "image/png", "-i", pngPath).Run()
}

func balloon(title, text string) error {
	if runtime.GOOS == "darwin" {
		esc := func(s string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) }
		return exec.Command("osascript", "-e", fmt.Sprintf(`display notification "%s" with title "%s"`, esc(text), esc(title))).Run()
	}
	return exec.Command("notify-send", title, text).Run()
}

func powerPlans() ([]f1Plan, error) {
	return nil, errors.New("available on Windows only")
}

func powerPlanSet(string) error { return errors.New("available on Windows only") }

func clipIsSecret() bool { return false }

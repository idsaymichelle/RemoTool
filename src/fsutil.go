package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

func atomicWrite(path string, data []byte, perm os.FileMode) error {
	return atomicWriteOpt(path, data, perm, false)
}

func atomicWriteBak(path string, data []byte, perm os.FileMode) error {
	return atomicWriteOpt(path, data, perm, true)
}

func atomicWriteOpt(path string, data []byte, perm os.FileMode, bak bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	f.Chmod(perm)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if _, err := os.Stat(path); err == nil && bak {
		os.Remove(path + ".bak")
		os.Link(path, path+".bak")
	}
	return os.Rename(tmp, path)
}

func readWithBackup(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err == nil && len(b) > 0 {
		return b, nil
	}
	if bb, berr := os.ReadFile(path + ".bak"); berr == nil && len(bb) > 0 {
		return bb, nil
	}
	return b, err
}

var winReserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true, "CONIN$": true, "CONOUT$": true}

func safeFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(name, ". ")
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.NewReplacer("¹", "1", "²", "2", "³", "3").Replace(strings.TrimRight(stem, " ."))
	if winReserved[strings.ToUpper(stem)] {
		name = "_" + name
	}
	if len(name) > 255 {
		ext := filepath.Ext(name)
		if len(ext) > 32 {
			ext = ""
		}
		base := name[:len(name)-len(ext)]
		cut := 255 - len(ext)
		for cut > 0 && !utf8.RuneStart(base[cut]) {
			cut--
		}
		name = strings.TrimRight(base[:cut], ". ") + ext
	}
	if name == "" || name == "." || name == ".." {
		name = "file"
	}
	return name
}

func sys32(exe string) string {
	if runtime.GOOS != "windows" {
		return exe
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	if strings.EqualFold(exe, "powershell") || strings.EqualFold(exe, "powershell.exe") {
		return filepath.Join(root, `System32\WindowsPowerShell\v1.0\powershell.exe`)
	}
	if !strings.HasSuffix(strings.ToLower(exe), ".exe") {
		exe += ".exe"
	}
	return filepath.Join(root, "System32", exe)
}

func psCmd(script string, env map[string]string) *exec.Cmd {
	c := exec.Command(sys32("powershell"), "-NoProfile", "-NonInteractive", "-NoLogo",
		"-ExecutionPolicy", "Bypass", "-Command", script)
	hideCmd(c)
	c.Env = childEnv()
	for k, v := range env {
		c.Env = append(c.Env, k+"="+v)
	}
	return c
}

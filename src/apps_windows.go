//go:build windows

package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var apShellProc = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")

func apShellOpen(target string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	file, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r, _, e := apShellProc.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), 0, 0, 1)
	if r > 32 {
		return nil
	}
	return fmt.Errorf("Windows could not open it (code %d, %v)", r, e)
}

func apStartRoots() []string {
	var out []string
	for _, e := range []string{"ProgramData", "AppData"} {
		if v := os.Getenv(e); v != "" {
			out = append(out, filepath.Join(v, `Microsoft\Windows\Start Menu\Programs`))
		}
	}
	return out
}

func apOpenStore(aumid string) error {
	if !strings.Contains(aumid, "!") || strings.ContainsAny(aumid, " \"&|<>^%\r\n") {
		return fmt.Errorf("invalid application identifier")
	}
	return spawn("explorer.exe", `shell:AppsFolder\`+aumid)
}

func apStoreApps() []apApp {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, sys32("powershell"), "-NoProfile", "-NonInteractive", "-NoLogo", "-ExecutionPolicy", "Bypass",
		"-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8;Get-StartApps|ConvertTo-Csv -NoTypeInformation")
	hideCmd(c)
	c.Env = childEnv()
	c.WaitDelay = 2 * time.Second
	out, _ := c.Output()
	if ctx.Err() != nil {
		return nil
	}
	recs, _ := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(out), "\ufeff"))).ReadAll()
	var res []apApp
	for i, r := range recs {
		if i > 0 && len(r) >= 2 && strings.Contains(r[1], "!") && strings.TrimSpace(r[0]) != "" {
			res = append(res, apApp{Name: strings.TrimSpace(r[0]), Path: r[1], Store: true})
		}
	}
	return res
}

func apRegString(h syscall.Handle, name string) (string, bool) {
	p, _ := syscall.UTF16PtrFromString(name)
	var typ, n uint32
	if syscall.RegQueryValueEx(h, p, nil, &typ, nil, &n) != nil || n == 0 || n > 1<<16 {
		return "", false
	}
	buf := make([]byte, n)
	if syscall.RegQueryValueEx(h, p, nil, &typ, &buf[0], &n) != nil {
		return "", false
	}
	switch typ {
	case 1, 2:
		u := make([]uint16, n/2)
		for i := range u {
			u[i] = uint16(buf[2*i]) | uint16(buf[2*i+1])<<8
		}
		return syscall.UTF16ToString(u), true
	case 4:
		if n >= 4 {
			return fmt.Sprint(uint32(buf[0]) | uint32(buf[1])<<8 | uint32(buf[2])<<16 | uint32(buf[3])<<24), true
		}
	}
	return "", false
}

func apReadPrograms() []apProg {
	const base = `Software\Microsoft\Windows\CurrentVersion\Uninstall`
	hives := []struct {
		root syscall.Handle
		path string
		tag  string
	}{
		{syscall.HKEY_LOCAL_MACHINE, base, "M"},
		{syscall.HKEY_LOCAL_MACHINE, `Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`, "W"},
		{syscall.HKEY_CURRENT_USER, base, "U"},
	}
	var out []apProg
	for _, hv := range hives {
		var root syscall.Handle
		bp, _ := syscall.UTF16PtrFromString(hv.path)
		if syscall.RegOpenKeyEx(hv.root, bp, 0, 0x20019, &root) != nil {
			continue
		}
		for i := uint32(0); ; i++ {
			name := make([]uint16, 256)
			n := uint32(len(name))
			if syscall.RegEnumKeyEx(root, i, &name[0], &n, nil, nil, nil, nil) != nil {
				break
			}
			sub := syscall.UTF16ToString(name[:n])
			var h syscall.Handle
			sp, _ := syscall.UTF16PtrFromString(sub)
			if syscall.RegOpenKeyEx(root, sp, 0, 0x20019, &h) != nil {
				continue
			}
			vals := map[string]string{}
			for _, k := range []string{"DisplayName", "DisplayVersion", "Publisher", "QuietUninstallString", "UninstallString",
				"SystemComponent", "ParentKeyName", "ReleaseType"} {
				if v, ok := apRegString(h, k); ok {
					vals[k] = v
				}
			}
			var size uint32
			if v, ok := apRegString(h, "EstimatedSize"); ok {
				fmt.Sscan(v, &size)
			}
			syscall.RegCloseKey(h)
			if p, ok := apProgFromValues(hv.tag+`\`+sub, vals, size); ok {
				out = append(out, p)
			}
		}
		syscall.RegCloseKey(root)
	}
	return out
}

func apRunRaw(exe, args string, timeout time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, exe)
	hideCmd(c)
	c.SysProcAttr.CmdLine = `"` + exe + `" ` + args
	c.Env = childEnv()
	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return 0, err
}

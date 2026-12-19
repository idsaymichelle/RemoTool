//go:build windows

package main

import (
	"context"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	sftNtdll    = syscall.NewLazyDLL("ntdll.dll")
	sftUser32   = syscall.NewLazyDLL("user32.dll")
	sftRtlVer   = sftNtdll.NewProc("RtlGetVersion")
	sftGetFg    = sftUser32.NewProc("GetForegroundWindow")
	sftWinText  = sftUser32.NewProc("GetWindowTextW")
	sftSendProc = sftUser32.NewProc("SendInput")
)

func sftPlatformChecks() []sftCheck {
	return []sftCheck{
		{name: "windows version", fn: sftOSVersion},
		{name: "screenshot", hint: "/screen will not work: needs an unlocked interactive session (not a service or RDP-disconnected)", fn: sftScreenshot},
		{name: "window list", hint: "/win and window screenshots will not work", fn: func() (sftStatus, string) {
			n := len(wmListInfo())
			if n == 0 {
				return sftf(sftWarn, "0 windows (locked screen or no desktop?)")
			}
			return sftf(sftOK, "%d top-level windows", n)
		}},
		{name: "foreground title", fn: func() (sftStatus, string) {
			h, _, _ := sftGetFg.Call()
			if h == 0 {
				return sftf(sftWarn, "no foreground window (locked screen?)")
			}
			buf := make([]uint16, 256)
			n, _, _ := sftWinText.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
			return sftf(sftOK, "title readable, %d chars", n)
		}},
		{name: "clipboard read", hint: "clipboard commands will not work (another app holds the clipboard?)", fn: func() (sftStatus, string) {
			if clipIsSecret() {
				return sftf(sftOK, "content flagged secret, not read")
			}
			s, err := clipGet()
			if err != nil {
				return sftf(sftFail, "%v", err)
			}
			if s == "" {
				return sftf(sftOK, "no text on the clipboard")
			}
			return sftf(sftOK, "text, %d chars", len([]rune(s)))
		}},
		{name: "volume (Core Audio)", hint: "/vol falls back to media keys; no audio device or audio service stopped", fn: func() (sftStatus, string) {
			s := sysVol("")
			if strings.Contains(s, "COM") || strings.Contains(strings.ToLower(s), "error") {
				return sftf(sftFail, "%s", s)
			}
			return sftf(sftOK, "%s", s)
		}},
		{name: "processes", fn: func() (sftStatus, string) {
			ps := listProcs()
			if len(ps) == 0 {
				return sftf(sftFail, "empty process list")
			}
			path, start := procDetail(os.Getpid())
			if path == "" {
				return sftf(sftWarn, "%d processes; own path not readable", len(ps))
			}
			return sftf(sftOK, "%d processes; self started %s", len(ps), start.Format("15:04:05"))
		}},
		{name: "services", hint: "service list unavailable: Service Control Manager access denied?", fn: func() (sftStatus, string) {
			sv := tkSvcList()
			run := 0
			for _, s := range sv {
				if s.State == 4 {
					run++
				}
			}
			if len(sv) == 0 {
				return sftf(sftFail, "empty service list")
			}
			return sftf(sftOK, "%d services, %d running", len(sv), run)
		}},
		{name: "startup entries", fn: func() (sftStatus, string) {
			st := asDetect()
			var on []string
			for i, s := range st {
				if s != asOff && i < len(asMethods) {
					on = append(on, asMethods[i].key)
				}
			}
			return sftf(sftOK, "enabled: %s", strings.Join(append(on, ""), " "))
		}},
		{name: "registry Run key", fn: func() (sftStatus, string) {
			if !syRegKeyOS(`SOFTWARE\Microsoft\Windows\CurrentVersion\Run`) {
				return sftf(sftFail, "cannot open HKLM Run key")
			}
			return sftf(sftOK, "HKLM Run key readable")
		}},
		{name: "tcp table", fn: func() (sftStatus, string) {
			tcp, udp := tkNetTables()
			if len(tcp)+len(udp) == 0 {
				return sftf(sftWarn, "no connections returned")
			}
			return sftf(sftOK, "%d tcp, %d udp endpoints", len(tcp), len(udp))
		}},
		{name: "devices (SetupAPI)", hint: "Device Manager panel will be empty or partial", fn: func() (sftStatus, string) {
			ds := dmEnumerate(false)
			if len(ds) == 0 {
				return sftf(sftFail, "no devices enumerated")
			}
			var bad []string
			for _, d := range ds {
				if d.Problem != 0 && d.Problem != dmProbDisabled {
					bad = append(bad, d.Name)
				}
			}
			if len(bad) > 0 {
				return sftf(sftWarn, "%d devices, %d with problems: %s", len(ds), len(bad), strings.Join(bad[:min(3, len(bad))], ", "))
			}
			return sftf(sftOK, "%d devices, 0 with problems", len(ds))
		}},
		{name: "event log (24 h)", hint: "uptime/crash history will be empty; Event Log service stopped or access denied", fn: func() (sftStatus, string) {
			ev, err := syEvQuery("System", "*[System[TimeCreated[timediff(@SystemTime) <= 86400000]]]", 100)
			if err != nil {
				return sftf(sftFail, "%v", err)
			}
			if len(ev) == 0 {
				return sftf(sftWarn, "no System events in the last 24 h")
			}
			return sftf(sftOK, "%d System events (capped at 100)", len(ev))
		}},
		{name: "powershell", hint: "PowerShell-based features (events, Defender, shortcuts) will fail", fn: func() (sftStatus, string) {
			t0 := time.Now()
			out, err := syRunPS("$PSVersionTable.PSVersion.ToString()", 15*time.Second)
			if err != nil {
				return sftf(sftFail, "%v", err)
			}
			d := time.Since(t0)
			if d > 5*time.Second {
				return sftf(sftWarn, "v%s but slow start: %s", strings.TrimSpace(out), sftDur(d))
			}
			return sftf(sftOK, "v%s, start %s", strings.TrimSpace(out), sftDur(d))
		}},
		{name: "winget", fn: func() (sftStatus, string) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			c := exec.CommandContext(ctx, "winget", "--version")
			hideCmd(c)
			c.Env = childEnv()
			out, err := c.Output()
			if err != nil {
				return sftf(sftWarn, "not available (%v); /apps winget features off", err)
			}
			return sftf(sftOK, "%s", strings.TrimSpace(string(out)))
		}},
		{name: "SendInput present", fn: func() (sftStatus, string) {
			if err := sftSendProc.Find(); err != nil {
				return sftf(sftFail, "%v", err)
			}
			return sftf(sftOK, "available (no keys sent)")
		}},
		{name: "task scheduler XML", hint: "autostart via Task Scheduler will not work: the task XML is rejected, send this text to the developer", full: true, fn: sftSchedTask},
		{name: "startup copy", hint: "Copying the exe for the Startup folder failed; send this text to the developer", full: true, fn: sftLnk},
	}
}

func sftVer() (major, minor, build uint32, status uintptr) {
	var v struct {
		Size, Major, Minor, Build, Platform uint32
		CSD                                 [128]uint16
	}
	v.Size = uint32(unsafe.Sizeof(v))
	r, _, _ := sftRtlVer.Call(uintptr(unsafe.Pointer(&v)))
	return v.Major, v.Minor, v.Build, r
}

func sftOSVersion() (sftStatus, string) {
	major, minor, build, r := sftVer()
	if r != 0 {
		return sftf(sftFail, "RtlGetVersion status 0x%X", uint32(r))
	}
	name := "Windows 10"
	if build >= 22000 {
		name = "Windows 11"
	}
	adm := "not elevated"
	if isElevated() {
		adm = "elevated"
	}
	return sftf(sftOK, "%s %d.%d build %d, %s, %s", name, major, minor, build, runtimeArch(), adm)
}

func sftOSInfo() string { _, d := sftOSVersion(); return d }

func runtimeArch() string { return os.Getenv("PROCESSOR_ARCHITECTURE") }

func sftScreenshot() (sftStatus, string) {
	p := filepath.Join(os.TempDir(), fmt.Sprintf("remotool-st-%d.png", os.Getpid()))
	defer os.Remove(p)
	if err := captureScreen(p); err != nil {
		return sftf(sftFail, "%v", err)
	}
	f, err := os.Open(p)
	if err != nil {
		return sftf(sftFail, "%v", err)
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return sftf(sftFail, "capture is not a valid image: %v", err)
	}
	fi, _ := f.Stat()
	return sftf(sftOK, "%dx%d, %d KB png", cfg.Width, cfg.Height, fi.Size()/1024)
}

func sftSchedTask() (sftStatus, string) {
	exe, err := os.Executable()
	if err != nil {
		return sftf(sftFail, "%v", err)
	}
	name := fmt.Sprintf(`%s\selftest-%d`, filepath.Dir(tsTaskName), os.Getpid())
	xmlName := fmt.Sprintf("RemoTool-selftest-%d", os.Getpid())
	xmlPath := filepath.Join(os.TempDir(), xmlName+".xml")
	defer os.Remove(xmlPath)
	defer tsSchtasks("/Delete", "/TN", name, "/F")
	create := func(unlock bool) (string, bool) {
		if err := os.WriteFile(xmlPath, tsTaskXML(tsUser(), exe, filepath.Dir(exe), time.Now(), false, unlock), 0o600); err != nil {
			return err.Error(), false
		}
		out, code := tsSchtasks("/Create", "/TN", name, "/XML", xmlPath, "/F")
		return strings.TrimSpace(out), code == 0
	}
	if out, ok := create(false); !ok {
		return sftf(sftFail, "schtasks /Create: %s", out)
	}
	if out, code := tsSchtasks("/Query", "/TN", name); code != 0 {
		return sftf(sftFail, "created, but /Query failed: %s", strings.TrimSpace(out))
	}
	if out, ok := create(true); !ok {
		return sftf(sftWarn, "base XML ok; with unlock trigger rejected (app falls back): %s", out)
	}
	return sftf(sftOK, "created, queried and deleted (with and without unlock trigger)")
}

func sftLnk() (sftStatus, string) {
	dst := filepath.Join(os.TempDir(), fmt.Sprintf("remotool-st-%d", os.Getpid()), folderExe)
	defer os.RemoveAll(filepath.Dir(dst))
	if err := asCopyExe(dst); err != nil {
		return sftf(sftFail, "copy failed: %v", err)
	}
	if !asSameFile(dst) {
		return sftf(sftFail, "copy differs from the exe")
	}
	return sftf(sftOK, "exe copy works (Startup folder method)")
}

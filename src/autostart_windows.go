//go:build windows

package main

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var procRegCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")

const (
	regBinary    = 3
	approvedBase = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\`
	legacyLnk    = "RemoTool.lnk"
)

var (
	folderExe       = folderExeName()
	legacyFolderExe = "RemoTool" + cfgInst() + ".exe"
)

func folderExeName() string {
	if exe, err := os.Executable(); err == nil {
		if b := filepath.Base(exe); strings.HasSuffix(strings.ToLower(b), ".exe") && !strings.HasSuffix(strings.ToLower(b), ".exe.old") {
			return b
		}
	}
	return "RemoTool" + cfgInst() + ".exe"
}

func asRegGet(sub, value string) ([]byte, bool) {
	p, _ := syscall.UTF16PtrFromString(sub)
	var h uintptr
	if r, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(p)), 0, keyQueryValue, uintptr(unsafe.Pointer(&h))); r != 0 {
		return nil, false
	}
	defer procRegCloseKey.Call(h)
	n, _ := syscall.UTF16PtrFromString(value)
	var typ, size uint32
	if r, _, _ := procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(n)), 0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size))); r != 0 {
		return nil, false
	}
	buf := make([]byte, size+1)
	if size > 0 {
		if r, _, _ := procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(n)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
			return nil, false
		}
	}
	return buf[:size], true
}

func asRegSetBin(sub, value string, data []byte) bool {
	p, _ := syscall.UTF16PtrFromString(sub)
	var h uintptr
	if r, _, _ := procRegCreateKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(p)), 0, 0, 0, keySetValue, 0, uintptr(unsafe.Pointer(&h)), 0); r != 0 {
		return false
	}
	defer procRegCloseKey.Call(h)
	n, _ := syscall.UTF16PtrFromString(value)
	r, _, _ := procRegSetValueExW.Call(h, uintptr(unsafe.Pointer(n)), 0, regBinary, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	return r == 0
}

func asRegDelete(sub, value string) {
	p, _ := syscall.UTF16PtrFromString(sub)
	var h uintptr
	if r, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(p)), 0, keySetValue, uintptr(unsafe.Pointer(&h))); r != 0 {
		return
	}
	defer procRegCloseKey.Call(h)
	regDelete(h, value)
}

func asBlockedIn(sub, value string) bool {
	d, ok := asRegGet(approvedBase+sub, value)
	return ok && !asApprovedOn(d)
}

func asStartupDir() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs\Startup`)
}

func asFolderPath() string { return filepath.Join(asStartupDir(), folderExe) }

func asFolderOn() bool {
	_, err := os.Stat(asFolderPath())
	return err == nil
}

func asCopyExe(dst string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if strings.EqualFold(filepath.Clean(exe), filepath.Clean(dst)) {
		return nil
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	os.MkdirAll(filepath.Dir(dst), 0o755)
	f, err := os.CreateTemp(filepath.Dir(dst), "RemoTool.*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func asSameFile(dst string) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	a, e1 := os.ReadFile(exe)
	b, e2 := os.ReadFile(dst)
	return e1 == nil && e2 == nil && len(a) == len(b) && sha256.Sum256(a) == sha256.Sum256(b)
}

func asFolderEnable() string {
	os.Remove(filepath.Join(asStartupDir(), legacyLnk))
	if err := asCopyExe(asFolderPath()); err != nil {
		return "could not copy RemoTool to the Startup folder: " + err.Error()
	}
	return ""
}

func asFolderDisable() string {
	p := asFolderPath()
	os.Remove(p + ".old")
	msg := ""
	if err := os.Remove(p); err != nil && fileExists(p) {
		if os.Rename(p, p+".old") != nil {
			msg = "could not remove RemoTool from the Startup folder: " + err.Error()
		}
	}
	asRegDelete(approvedBase+"StartupFolder", folderExe)
	for _, o := range asFolderOrphans() {
		os.Remove(o)
	}
	if legacyFolderExe != folderExe {
		os.Remove(filepath.Join(asStartupDir(), legacyFolderExe))
	}
	os.Remove(filepath.Join(asStartupDir(), legacyLnk))
	return msg
}

func asFolderOrphans() []string {
	m, _ := filepath.Glob(filepath.Join(asStartupDir(), "*.exe"))
	var out []string
	for _, p := range m {
		c := cfgFromPath(p)
		if samePath(p, asFolderPath()) || c == nil || c.Instance != cfgOpt().Instance || len(c.Users) == 0 || c.Users[0] != owner {
			continue
		}
		out = append(out, p)
	}
	return out
}

func asFolderDataDirs() {
	dataMoveIn(asStartupDir(), dataDir(), cfgInst(), func(inst string) string {
		d, err := os.UserCacheDir()
		if err != nil {
			return ""
		}
		return filepath.Join(d, "RemoTool"+inst)
	})
}

func asFolderRefresh() {
	asFolderDataDirs()
	if orph := asFolderOrphans(); len(orph) > 0 {
		gone := true
		for _, p := range orph {
			if os.Remove(p) != nil {
				gone = false
			}
		}
		if !gone {
			return
		}
		if err := asCopyExe(asFolderPath()); err != nil {
			logf("autostart: copy not created: %v", err)
		}
	}
	if old := filepath.Join(asStartupDir(), legacyFolderExe); legacyFolderExe != folderExe && fileExists(old) {
		os.Remove(old)
		if err := asCopyExe(asFolderPath()); err != nil {
			logf("autostart: copy not created: %v", err)
		}
		return
	}
	if old := filepath.Join(asStartupDir(), legacyLnk); fileExists(old) {
		os.Remove(old)
		if err := asCopyExe(asFolderPath()); err != nil {
			logf("autostart: copy not created: %v", err)
		}
		return
	}
	if !asFolderOn() || asSameFile(asFolderPath()) {
		return
	}
	if err := asCopyExe(asFolderPath()); err != nil {
		logf("autostart: copy not updated: %v", err)
	}
}

func asTaskState() (exists, unlock bool) {
	if e, u, ok := tsCacheGet(); ok {
		return e, u
	}
	out, code := tsSchtasks("/Query", "/TN", tsTaskName, "/XML")
	exists, unlock = code == 0, code == 0 && strings.Contains(out, "SessionUnlock")
	tsCachePut(exists, unlock)
	return
}

func asDetect() (st [4]asStat) {
	on := func(i int, present, blocked bool) {
		switch {
		case !present:
		case blocked:
			st[i] = asBlocked
		default:
			st[i] = asOn
		}
	}
	on(0, autostartStatus(), asBlockedIn("Run", runValueName))
	task, unlock := asTaskState()
	on(1, task, false)
	on(2, asFolderOn(), asBlockedIn("StartupFolder", folderExe))
	on(3, unlock, false)
	return st
}

func asApply(m asMask) string {
	m = asNormalize(m)
	var errs []string
	fail := func(s string) {
		if s != "" {
			errs = append(errs, s)
		}
	}
	if m&asRun != 0 {
		if r := autostartEnable(); !strings.HasPrefix(r, "✅") {
			fail(r)
		}
	} else if autostartExists() {
		if r := autostartDisable(); !strings.HasPrefix(r, "✅") {
			fail(r)
		}
	}
	if m&asTask != 0 {
		if r := tsEnable(m&asUnlock != 0); !strings.HasPrefix(r, "✅") || strings.Contains(r, tsNoUnlock) {
			fail(strings.TrimPrefix(r, "✅ "))
		}
	} else if exists, _ := asTaskState(); exists {
		if r := autostartTaskDisable(); !strings.HasPrefix(r, "✅") {
			fail(r)
		}
	}
	if m&asFolder != 0 {
		fail(asFolderEnable())
	} else {
		fail(asFolderDisable())
	}
	return strings.Join(errs, "\n")
}

func asApprove() {
	if asBlockedIn("Run", runValueName) {
		asRegSetBin(approvedBase+"Run", runValueName, asApprovedEnable())
	}
	if asBlockedIn("StartupFolder", folderExe) {
		asRegSetBin(approvedBase+"StartupFolder", folderExe, asApprovedEnable())
	}
}

//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	procGetCurrentProcess = kernel32.NewProc("GetCurrentProcess")
	procSetPriorityClass  = kernel32.NewProc("SetPriorityClass")
	procCreateMutexW      = kernel32.NewProc("CreateMutexW")

	procRegOpenKeyExW   = advapi32.NewProc("RegOpenKeyExW")
	procRegSetValueExW  = advapi32.NewProc("RegSetValueExW")
	procRegQueryValueEx = advapi32.NewProc("RegQueryValueExW")
	procRegDeleteValueW = advapi32.NewProc("RegDeleteValueW")
	procRegCloseKey     = advapi32.NewProc("RegCloseKey")
)

const (
	processModeBackgroundBegin = 0x00100000
	errorAlreadyExists         = 183

	hkeyCurrentUser = 0x80000001
	keyQueryValue   = 0x0001
	keySetValue     = 0x0002
	regSz           = 1
	runKeyPath      = `Software\Microsoft\Windows\CurrentVersion\Run`
	legacyRunValue  = "tgremote"
)

var runValueName = "RemoTool" + cfgInst()

var mutexHandles []uintptr

func mutexTry(name string) (h uintptr, held, exists bool) {
	n, _ := syscall.UTF16PtrFromString(name)
	h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(n)))
	errno, _ := callErr.(syscall.Errno)
	if h == 0 {
		return 0, false, errno == syscall.ERROR_ACCESS_DENIED
	}
	if uintptr(errno) == errorAlreadyExists {
		procCloseHandle.Call(h)
		return 0, false, true
	}
	return h, true, false
}

func singleInstance() bool {
	id := pcMachineID()
	var got []uintptr
	for _, name := range []string{"Global\\remotool_" + i64(owner) + cfgInst() + "_" + id, "Local\\remotool_" + i64(owner) + cfgInst()} {
		h, held, exists := mutexTry(name)
		if exists {
			for _, g := range got {
				procCloseHandle.Call(g)
			}
			return false
		}
		if held {
			got = append(got, h)
		}
	}
	mutexHandles = got
	return true
}

func machineGUID() string {
	sub, _ := syscall.UTF16PtrFromString(`SOFTWARE\Microsoft\Cryptography`)
	var h uintptr
	if r, _, _ := procRegOpenKeyExW.Call(0x80000002, uintptr(unsafe.Pointer(sub)), 0, keyQueryValue|0x100, uintptr(unsafe.Pointer(&h))); r != 0 {
		return ""
	}
	defer procRegCloseKey.Call(h)
	name, _ := syscall.UTF16PtrFromString("MachineGuid")
	buf := make([]uint16, 128)
	size := uint32(len(buf) * 2)
	var typ uint32
	if r, _, _ := procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func setLowPriority() {
	cur, _, _ := procGetCurrentProcess.Call()
	procSetPriorityClass.Call(cur, processModeBackgroundBegin)
}

func regOpenRun(access uintptr) (uintptr, bool) {
	sub, _ := syscall.UTF16PtrFromString(runKeyPath)
	var h uintptr
	r, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(sub)), 0, access, uintptr(unsafe.Pointer(&h)))
	return h, r == 0
}

func autostartEnable() string {
	exe, err := os.Executable()
	if err != nil {
		return "could not determine the program path: " + err.Error()
	}
	h, ok := regOpenRun(keySetValue)
	if !ok {
		return "could not open the autostart key"
	}
	defer procRegCloseKey.Call(h)
	name, _ := syscall.UTF16PtrFromString(runValueName)
	val := syscall.StringToUTF16(`"` + exe + `"`)
	r, _, _ := procRegSetValueExW.Call(h, uintptr(unsafe.Pointer(name)), 0, regSz,
		uintptr(unsafe.Pointer(&val[0])), uintptr(len(val)*2))
	if r != 0 {
		return "could not write the autostart entry"
	}
	regDelete(h, legacyRunValue)
	return "✅ autostart is on\nthe program will start when you sign in to Windows:\n" + exe
}

func autostartDisable() string {
	h, ok := regOpenRun(keySetValue)
	if !ok {
		return "could not open the autostart key"
	}
	defer procRegCloseKey.Call(h)
	legacy := regDelete(h, legacyRunValue)
	cur := regDelete(h, runValueName)
	if autostartExists() {
		return "could not remove the autostart entry"
	}
	if !cur && !legacy {
		return "autostart was already off"
	}
	return "✅ autostart is off"
}

func autostartRunValue() (string, bool) {
	h, ok := regOpenRun(keyQueryValue)
	if !ok {
		return "", false
	}
	defer procRegCloseKey.Call(h)
	for _, n := range []string{runValueName, legacyRunValue} {
		name, _ := syscall.UTF16PtrFromString(n)
		buf := make([]uint16, 2048)
		size := uint32(len(buf) * 2)
		var typ uint32
		if r, _, _ := procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(name)), 0,
			uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
			return syscall.UTF16ToString(buf), true
		}
	}
	return "", false
}

func autostartExists() bool { _, ok := autostartRunValue(); return ok }

func autostartOn() bool {
	for _, s := range asDetectFn() {
		if s == asOn {
			return true
		}
	}
	return false
}

func autostartStatus() bool {
	v, ok := autostartRunValue()
	exe, err := os.Executable()
	return ok && err == nil && asSamePath(v, exe)
}

func asRunRefresh() {
	if v, ok := autostartRunValue(); ok {
		if exe, err := os.Executable(); err == nil && !asSamePath(v, exe) {
			autostartEnable()
		}
	}
}

func regDelete(h uintptr, value string) bool {
	name, _ := syscall.UTF16PtrFromString(value)
	r, _, _ := procRegDeleteValueW.Call(h, uintptr(unsafe.Pointer(name)))
	return r == 0
}

func releaseInstance() {
	for _, h := range mutexHandles {
		procCloseHandle.Call(h)
	}
	mutexHandles = nil
}

var procSetProcessInformation = kernel32.NewProc("SetProcessInformation")

func setEco(on bool) {
	if procSetProcessInformation.Find() != nil {
		return
	}
	state := struct{ Version, ControlMask, StateMask uint32 }{1, 0, 0}
	if on {
		state.ControlMask, state.StateMask = 1, 1
	}
	cur, _, _ := procGetCurrentProcess.Call()
	procSetProcessInformation.Call(cur, 4, uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state))
}

func migrateAutostart() {
	h, ok := regOpenRun(keyQueryValue)
	if !ok {
		return
	}
	name, _ := syscall.UTF16PtrFromString(legacyRunValue)
	buf := make([]uint16, 1024)
	size := uint32(len(buf) * 2)
	var typ uint32
	r, _, _ := procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(name)), 0,
		uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	procRegCloseKey.Call(h)
	if r != 0 {
		return
	}
	old := strings.Trim(syscall.UTF16ToString(buf), `" `)
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if strings.EqualFold(filepath.Clean(old), filepath.Clean(exe)) {
		logf("autostart moved to the new name: %s", autostartEnable())
		return
	}
	logf("⚠️ found an old tgremote autostart entry → %s. If it is a previous copy of the bot, delete it: /autostart on rewrites the autostart entry to RemoTool", old)
}

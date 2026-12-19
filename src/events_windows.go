//go:build windows

package main

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	evWtsapi32 = syscall.NewLazyDLL("wtsapi32.dll")

	evWTSRegister      = evWtsapi32.NewProc("WTSRegisterSessionNotification")
	evRegisterClassEx  = user32.NewProc("RegisterClassExW")
	evCreateWindowEx   = user32.NewProc("CreateWindowExW")
	evDefWindowProc    = user32.NewProc("DefWindowProcW")
	evGetMessage       = user32.NewProc("GetMessageW")
	evTranslateMsg     = user32.NewProc("TranslateMessage")
	evDispatchMsg      = user32.NewProc("DispatchMessageW")
	evRegDevNotify     = user32.NewProc("RegisterDeviceNotificationW")
	evRegSuspendResume = user32.NewProc("RegisterSuspendResumeNotification")
	evGetModuleHandle  = kernel32.NewProc("GetModuleHandleW")

	evRegPowerSetting = user32.NewProc("RegisterPowerSettingNotification")
	evAddClipListener = user32.NewProc("AddClipboardFormatListener")
	evSetWinEventHook = user32.NewProc("SetWinEventHook")
	evGetWindowText   = user32.NewProc("GetWindowTextW")
	evGetWinThreadPid = user32.NewProc("GetWindowThreadProcessId")
	evQueryImage      = kernel32.NewProc("QueryFullProcessImageNameW")

	evLastUSB [2]time.Time
	evUSBGuid = evGUID{0xA5DCBF10, 0x6530, 0x11D2, [8]byte{0x90, 0x1F, 0x00, 0xC0, 0x4F, 0xB9, 0x51, 0xED}}
)

const (
	evWMDeviceChange  = 0x219
	evWMPowerBcast    = 0x218
	evWMWTSSession    = 0x2B1
	evHwndMessage     = ^uintptr(2)
	evDBTArrival      = 0x8000
	evDBTRemoveDone   = 0x8004
	evPBTResumeAuto   = 0x12
	evDevTypInterface = 5
	evUSBDebounce     = 3 * time.Second
	evWMClipboard     = 0x31D
	evPBTPowerSetting = 0x8013
	evEventForeground = 3
)

var (
	evAC, evDisp, evBatPct = -1, -1, -1
	evFocusTrail           trgTrail
	evClipDeb              trgDebouncer

	evGuidAC      = evGUID{0x5d3e9a59, 0xe9d5, 0x4b00, [8]byte{0xa6, 0xbd, 0xff, 0x34, 0xff, 0x51, 0x65, 0x48}}
	evGuidDisplay = evGUID{0x6fe69556, 0x704a, 0x47a0, [8]byte{0x8f, 0x24, 0xc2, 0x8d, 0x93, 0x6f, 0xda, 0x47}}
	evGuidBattery = evGUID{0xa7ad8041, 0xb45a, 0x4cae, [8]byte{0x87, 0xa3, 0xee, 0xcb, 0xb4, 0x68, 0xa9, 0xe1}}
)

type evPowerSetting struct {
	Setting    evGUID
	DataLength uint32
	Data       [1]byte
}

func evPtr(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

type evGUID struct {
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

type evWndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type evMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      [2]int32
}

type evDevBroadcast struct {
	Size       uint32
	DeviceType uint32
	Reserved   uint32
	ClassGuid  evGUID
	Name       uint16
}

var (
	_ = [1]struct{}{}[unsafe.Sizeof(evWndClassEx{})-80]
	_ = [1]struct{}{}[unsafe.Sizeof(evMsg{})-48]
	_ = [1]struct{}{}[unsafe.Sizeof(evDevBroadcast{})-32]
	_ = [1]struct{}{}[unsafe.Sizeof(evPowerSetting{})-24]
)

func evUSB(kind int, name, text string) {
	if time.Since(evLastUSB[kind]) < evUSBDebounce {
		return
	}
	evLastUSB[kind] = time.Now()
	trgEmit(name, text, nil)
}

func evPowerChange(lp uintptr) {
	ps := (*evPowerSetting)(evPtr(lp))
	n := min(int(ps.DataLength), 4)
	if n < 1 {
		return
	}
	var v int
	for i, b := range unsafe.Slice((*byte)(unsafe.Add(unsafe.Pointer(ps), 20)), n) {
		v |= int(b) << (8 * i)
	}
	switch ps.Setting {
	case evGuidAC:
		if trgChanged(&evAC, v) {
			switch v {
			case 0:
				trgEmit("power.ac", "⚡ on AC power", nil)
			case 1:
				trgEmit("power.battery", "🔋 on battery power", nil)
			}
		}
	case evGuidDisplay:
		if v <= 1 && trgChanged(&evDisp, v) {
			if v == 0 {
				trgEmit("display.off", "", nil)
			} else {
				trgEmit("display.on", "", nil)
			}
		}
	case evGuidBattery:
		if v > 100 {
			return
		}
		prev := evBatPct
		evBatPct = v
		trgEmit("battery.level", "", map[string]any{"pct": v})
		if trgBatteryStep(prev, v, trgBatteryLow) {
			trgEmit("battery.low", fmt.Sprintf("🪫 low battery: %d%%", v), map[string]any{"pct": v})
		}
	}
}

func evFocusCb(hook, event, hwnd, idObject, idChild, thread, ts uintptr) uintptr {
	if hwnd == 0 || uint32(idObject) != 0 {
		return 0
	}
	evFocusTrail.Kick(500*time.Millisecond, 3*time.Second, func() {
		trgGo(func() {
			var buf [256]uint16
			n, _, _ := evGetWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 256)
			var pid uint32
			evGetWinThreadPid.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			path := evImagePath(pid)
			exe := path
			if i := strings.LastIndexAny(path, `\/`); i >= 0 {
				exe = path[i+1:]
			}
			pcEmit("window.focus", "", map[string]any{"title": syscall.UTF16ToString(buf[:min(int(n), 256)]), "exe": exe, "path": path, "pid": int(pid)})
		})
	})
	return 0
}

func evImagePath(pid uint32) string {
	h, _, _ := procOpenProcess.Call(0x1000, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	var buf [1024]uint16
	size := uint32(len(buf))
	if r, _, _ := evQueryImage.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:min(int(size), len(buf))])
}

func evWndProc(hwnd, msg, wp, lp uintptr) uintptr {
	defer func() {
		if r := recover(); r != nil {
			logf("events: panic in WndProc: %v", r)
		}
	}()
	switch msg {
	case evWMWTSSession:
		switch wp {
		case 7:
			trgEmit("session.lock", "🔒 screen locked", nil)
		case 8:
			trgEmit("session.unlock", "🔓 screen unlocked", nil)
		case 5:
			trgEmit("session.logon", "👤 signed in", nil)
		}
		return 0
	case evWMDeviceChange:
		switch wp {
		case evDBTArrival:
			evUSB(0, "usb.add", "🔌 USB connected")
		case evDBTRemoveDone:
			evUSB(1, "usb.remove", "USB disconnected")
		}
		return 1
	case evWMPowerBcast:
		switch wp {
		case evPBTResumeAuto:
			trgEmit("power.resume", "⏰ the PC woke up", nil)
		case evPBTPowerSetting:
			evPowerChange(lp)
		}
		return 1
	case evWMClipboard:
		if evClipDeb.Allow("clip", time.Now(), 500*time.Millisecond) {
			trgEmit("clipboard.change", "", nil)
		}
		return 0
	}
	r, _, _ := evDefWindowProc.Call(hwnd, msg, wp, lp)
	return r
}

func evRun() {
	inst, _, _ := evGetModuleHandle.Call(0)
	cls, _ := syscall.UTF16PtrFromString("RemoToolEvents")
	wc := evWndClassEx{WndProc: syscall.NewCallback(evWndProc), Instance: inst, ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := evRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		logf("events: RegisterClassEx: %v", err)
		return
	}
	hwnd, _, err := evCreateWindowEx.Call(0, uintptr(unsafe.Pointer(cls)), 0, 0, 0, 0, 0, 0, evHwndMessage, 0, inst, 0)
	if hwnd == 0 {
		logf("events: CreateWindowEx: %v", err)
		return
	}
	if r, _, err := evWTSRegister.Call(hwnd, 0); r == 0 {
		logf("events: WTSRegisterSessionNotification: %v", err)
	}
	f := evDevBroadcast{DeviceType: evDevTypInterface, ClassGuid: evUSBGuid}
	f.Size = uint32(unsafe.Sizeof(f))
	if r, _, err := evRegDevNotify.Call(hwnd, uintptr(unsafe.Pointer(&f)), 0); r == 0 {
		logf("events: RegisterDeviceNotification: %v", err)
	}
	if r, _, err := evRegSuspendResume.Call(hwnd, 0); r == 0 {
		logf("events: RegisterSuspendResumeNotification: %v", err)
	}
	for _, g := range []*evGUID{&evGuidAC, &evGuidDisplay, &evGuidBattery} {
		if r, _, err := evRegPowerSetting.Call(hwnd, uintptr(unsafe.Pointer(g)), 0); r == 0 {
			logf("events: RegisterPowerSettingNotification: %v", err)
		}
	}
	if r, _, err := evAddClipListener.Call(hwnd); r == 0 {
		logf("events: AddClipboardFormatListener: %v", err)
	}
	cb := syscall.NewCallback(evFocusCb)
	if r, _, err := evSetWinEventHook.Call(evEventForeground, evEventForeground, 0, cb, 0, 0, 0); r == 0 {
		logf("events: SetWinEventHook: %v", err)
	}
	var m evMsg
	for {
		r, _, _ := evGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		evTranslateMsg.Call(uintptr(unsafe.Pointer(&m)))
		evDispatchMsg.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func startEvents() {
	startTriggers()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logf("events: panic: %v", r)
			}
		}()
		runtime.LockOSThread()
		evRun()
	}()
}

//go:build windows

package main

import (
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

var (
	user32      = syscall.NewLazyDLL("user32.dll")
	volOle32    = syscall.NewLazyDLL("ole32.dll")
	volCoInit   = volOle32.NewProc("CoInitializeEx")
	volCoUninit = volOle32.NewProc("CoUninitialize")
	volCoCreate = volOle32.NewProc("CoCreateInstance")
)

const (
	vkVolumeMute = 0xAD
	vkVolumeDown = 0xAE
	vkVolumeUp   = 0xAF
)

type volGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	volCLSIDEnum = volGUID{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	volIIDEnum   = volGUID{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	volIIDEP     = volGUID{0x5CDF2C82, 0x841E, 0x4546, [8]byte{0x97, 0x22, 0x0C, 0xF7, 0x40, 0x78, 0x22, 0x9A}}
)

func tapKey(vk byte) error {
	return inSend([]inInput{inVk(uint16(vk), false), inVk(uint16(vk), true)})
}

//go:uintptrescapes
func volCall(obj uintptr, idx int, args ...uintptr) error {
	objp := *(*unsafe.Pointer)(unsafe.Pointer(&obj))
	vt := *(**[64]uintptr)(objp)
	fn := vt[idx]
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	if int32(r) < 0 {
		return fmt.Errorf("COM method %d: 0x%08X", idx, uint32(r))
	}
	return nil
}

func volRelease(obj uintptr) { volCall(obj, 2) }

func volEndpoint() (ep uintptr, done func(), err error) {
	runtime.LockOSThread()
	hr, _, _ := volCoInit.Call(0, 0x2)
	inited := int32(hr) >= 0
	var enum, dev uintptr
	cleanup := func() {
		if dev != 0 {
			volRelease(dev)
		}
		if enum != 0 {
			volRelease(enum)
		}
		if inited {
			volCoUninit.Call()
		}
		runtime.UnlockOSThread()
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	if hr, _, _ = volCoCreate.Call(uintptr(unsafe.Pointer(&volCLSIDEnum)), 0, 0x17,
		uintptr(unsafe.Pointer(&volIIDEnum)), uintptr(unsafe.Pointer(&enum))); int32(hr) < 0 {
		err = fmt.Errorf("CoCreateInstance: 0x%08X", uint32(hr))
		return 0, nil, err
	}
	if err = volCall(enum, 4, 0, 0, uintptr(unsafe.Pointer(&dev))); err != nil {
		return 0, nil, err
	}
	if err = volCall(dev, 3, uintptr(unsafe.Pointer(&volIIDEP)), 0x17, 0, uintptr(unsafe.Pointer(&ep))); err != nil {
		return 0, nil, err
	}
	return ep, func() { volRelease(ep); cleanup() }, nil
}

func volCOM(arg string) (string, error) {
	ep, done, err := volEndpoint()
	if err != nil {
		return "", err
	}
	defer done()
	var cur float32
	var muted int32
	if err := volCall(ep, 9, uintptr(unsafe.Pointer(&cur))); err != nil {
		return "", err
	}
	if err := volCall(ep, 15, uintptr(unsafe.Pointer(&muted))); err != nil {
		return "", err
	}
	target, mute, _, perr := volParseArg(arg, cur)
	if perr != nil {
		return perr.Error(), nil
	}
	if target >= 0 {
		if err := volCall(ep, 7, uintptr(math.Float32bits(target)), 0); err != nil {
			return "", err
		}
		cur = target
	}
	if mute != volMuteNone {
		m := int32(0)
		if mute == volMuteOn || (mute == volMuteToggle && muted == 0) {
			m = 1
		}
		if err := volCall(ep, 14, uintptr(m), 0); err != nil {
			return "", err
		}
		muted = m
	}
	s := fmt.Sprintf("🔊 volume: %d%%", int(math.Round(float64(cur)*100)))
	if muted != 0 {
		s = "🔇 " + strings.TrimPrefix(s, "🔊 ") + " (mute)"
	}
	return s, nil
}

func volState() (level float32, muted bool, err error) {
	ep, done, err := volEndpoint()
	if err != nil {
		return 0, false, err
	}
	defer done()
	var m int32
	if err := volCall(ep, 9, uintptr(unsafe.Pointer(&level))); err != nil {
		return 0, false, err
	}
	if err := volCall(ep, 15, uintptr(unsafe.Pointer(&m))); err != nil {
		return 0, false, err
	}
	return level, m != 0, nil
}

func volSetLevel(level float32) error {
	ep, done, err := volEndpoint()
	if err != nil {
		return err
	}
	defer done()
	level = min(max(level, 0), 1)
	return volCall(ep, 7, uintptr(math.Float32bits(level)), 0)
}

func volSetMute(mute bool) error {
	ep, done, err := volEndpoint()
	if err != nil {
		return err
	}
	defer done()
	m := uintptr(0)
	if mute {
		m = 1
	}
	return volCall(ep, 14, m, 0)
}

func tapN(vk byte, n int, ok string) string {
	for i := 0; i < n; i++ {
		if err := tapKey(vk); err != nil {
			return inBlocked("the key")
		}
	}
	return ok
}

func sysVol(arg string) string {
	s, err := volCOM(arg)
	if err == nil {
		return s
	}
	_, mute, _, perr := volParseArg(arg, 0)
	if perr != nil {
		return perr.Error()
	}
	switch {
	case mute == volMuteOn || mute == volMuteOff:
		return "error: COM unavailable: " + err.Error()
	case mute == volMuteToggle:
		if kerr := tapKey(vkVolumeMute); kerr != nil {
			return "error: " + kerr.Error()
		}
		return "🔇 mute toggled (COM unavailable: " + err.Error() + ")"
	case arg == "down" || arg == "-":
		return tapN(vkVolumeDown, 5, "🔉 quieter")
	case arg == "up" || arg == "+":
		return tapN(vkVolumeUp, 5, "🔊 louder")
	}
	if a := strings.TrimSpace(arg); a != "" && (a[0] == '+' || a[0] == '-') {
		if n, e := strconv.Atoi(a); e == nil && n != 0 {
			if n < 0 {
				return tapN(vkVolumeDown, max(-n/2, 1), "🔉 quieter")
			}
			return tapN(vkVolumeUp, max(n/2, 1), "🔊 louder")
		}
	}
	return "COM unavailable: " + err.Error()
}

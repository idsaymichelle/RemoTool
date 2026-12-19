//go:build windows

package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	f1Shell    = syscall.NewLazyDLL("shell32.dll")
	f1Winmm    = syscall.NewLazyDLL("winmm.dll")
	f1Powrprof = syscall.NewLazyDLL("powrprof.dll")

	f1OpenClip   = user32.NewProc("OpenClipboard")
	f1CloseClip  = user32.NewProc("CloseClipboard")
	f1EmptyClip  = user32.NewProc("EmptyClipboard")
	f1GetClip    = user32.NewProc("GetClipboardData")
	f1SetClip    = user32.NewProc("SetClipboardData")
	f1ClipAvail  = user32.NewProc("IsClipboardFormatAvailable")
	f1RegFormat  = user32.NewProc("RegisterClipboardFormatW")
	f1DragQuery  = f1Shell.NewProc("DragQueryFileW")
	f1CreateWnd  = user32.NewProc("CreateWindowExW")
	f1DestroyWnd = user32.NewProc("DestroyWindow")
	f1LoadIcon   = user32.NewProc("LoadIconW")

	f1GAlloc  = kernel32.NewProc("GlobalAlloc")
	f1GLock   = kernel32.NewProc("GlobalLock")
	f1GUnlock = kernel32.NewProc("GlobalUnlock")
	f1GSize   = kernel32.NewProc("GlobalSize")
	f1GFree   = kernel32.NewProc("GlobalFree")
	f1LFree   = kernel32.NewProc("LocalFree")

	f1NotifyIcon = f1Shell.NewProc("Shell_NotifyIconW")
	f1PlaySound  = f1Winmm.NewProc("PlaySoundW")

	f1PwrActive  = f1Powrprof.NewProc("PowerGetActiveScheme")
	f1PwrEnum    = f1Powrprof.NewProc("PowerEnumerate")
	f1PwrName    = f1Powrprof.NewProc("PowerReadFriendlyName")
	f1PwrSet     = f1Powrprof.NewProc("PowerSetActiveScheme")
	f1FindActive atomic.Bool
	f1BalloonUID atomic.Uint32
)

type f1NID struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

const f1NIDWant = 956 + 20*uintptr(^uintptr(0)>>63)

var _ [unsafe.Sizeof(f1NID{}) - f1NIDWant]byte
var _ [f1NIDWant - unsafe.Sizeof(f1NID{})]byte
var _ [unsafe.Sizeof(f1GUID{}) - 16]byte
var _ [16 - unsafe.Sizeof(f1GUID{})]byte

var f1ClipMu sync.Mutex

func f1OpenClipboard() error {
	for i := 0; i < 10; i++ {
		if r, _, _ := f1OpenClip.Call(0); r != 0 {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("the clipboard is busy: another program holds it")
}

func f1WithClip(fn func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	f1ClipMu.Lock()
	defer f1ClipMu.Unlock()
	if err := f1OpenClipboard(); err != nil {
		return err
	}
	defer f1CloseClip.Call()
	fn()
	return nil
}

func f1ClipBytes(format uintptr) ([]byte, bool) {
	h, _, _ := f1GetClip.Call(format)
	if h == 0 {
		return nil, false
	}
	n, _, _ := f1GSize.Call(h)
	p, _, _ := f1GLock.Call(h)
	if p == 0 || n == 0 {
		return nil, false
	}
	defer f1GUnlock.Call(h)
	return append([]byte(nil), unsafe.Slice((*byte)(evPtr(p)), int(n))...), true
}

func f1PutClip(format uintptr, data []byte) error {
	h, _, e := f1GAlloc.Call(2, uintptr(len(data)))
	if h == 0 {
		return e
	}
	p, _, e := f1GLock.Call(h)
	if p == 0 {
		f1GFree.Call(h)
		return e
	}
	copy(unsafe.Slice((*byte)(evPtr(p)), len(data)), data)
	f1GUnlock.Call(h)
	var serr error
	if err := f1WithClip(func() {
		f1EmptyClip.Call()
		if r, _, e := f1SetClip.Call(format, h); r == 0 {
			serr = e
		}
	}); err != nil {
		serr = err
	}
	if serr != nil {
		f1GFree.Call(h)
	}
	return serr
}

func clipGet() (string, error) {
	var b []byte
	var ok bool
	if err := f1WithClip(func() { b, ok = f1ClipBytes(13) }); err != nil {
		return "", err
	}
	if !ok || len(b) < 2 {
		return "", nil
	}
	u := unsafe.Slice((*uint16)(unsafe.Pointer(unsafe.SliceData(b))), len(b)/2)
	return syscall.UTF16ToString(u), nil
}

func clipSet(text string) error {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
	u, err := syscall.UTF16FromString(text)
	if err != nil {
		return err
	}
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[i*2], b[i*2+1] = byte(c), byte(c>>8)
	}
	return f1PutClip(13, b)
}

func clipImage(path string) (bool, error) {
	var pngData, dib []byte
	var file string
	if err := f1WithClip(func() {
		if name, _ := syscall.UTF16PtrFromString("PNG"); name != nil {
			if f, _, _ := f1RegFormat.Call(uintptr(unsafe.Pointer(name))); f != 0 {
				if a, _, _ := f1ClipAvail.Call(f); a != 0 {
					pngData, _ = f1ClipBytes(f)
				}
			}
		}
		for _, f := range []uintptr{17, 8} {
			if pngData != nil || dib != nil {
				break
			}
			if a, _, _ := f1ClipAvail.Call(f); a != 0 {
				dib, _ = f1ClipBytes(f)
			}
		}
		if pngData == nil && dib == nil {
			if a, _, _ := f1ClipAvail.Call(15); a != 0 {
				if h, _, _ := f1GetClip.Call(15); h != 0 {
					buf := make([]uint16, 1024)
					if n, _, _ := f1DragQuery.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); n > 0 {
						file = syscall.UTF16ToString(buf[:n])
					}
				}
			}
		}
	}); err != nil {
		return false, err
	}
	switch {
	case pngData != nil:
		if _, err := png.DecodeConfig(bytes.NewReader(pngData)); err == nil {
			return true, os.WriteFile(path, pngData, 0o600)
		}
	case dib != nil:
		img, err := f1DIBToRGBA(dib)
		if err != nil {
			return false, err
		}
		return true, f1SavePNG(path, img)
	case file != "":
		f, err := os.Open(file)
		if err != nil {
			return false, err
		}
		img, err := f1DecodeImage(f)
		f.Close()
		if err != nil {
			return false, nil
		}
		return true, f1SavePNG(path, img)
	}
	return false, nil
}

func f1SavePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func clipSetImage(pngPath string) error {
	f, err := os.Open(pngPath)
	if err != nil {
		return err
	}
	defer f.Close()
	img, err := f1DecodeImage(f)
	if err != nil {
		return err
	}
	return f1PutClip(8, f1DIBFromImage(img))
}

func findPC(sec int) string {
	if sec <= 0 {
		sec = 15
	}
	if !f1FindActive.CompareAndSwap(false, true) {
		return "already ringing"
	}
	prev, wasMuted, perr := volState()
	go func() {
		defer f1FindActive.Store(false)
		volSetMute(false)
		if volSetLevel(0.8) != nil {
			sysVol("80")
		}
		name, _ := syscall.UTF16PtrFromString("SystemExclamation")
		f1PlaySound.Call(uintptr(unsafe.Pointer(name)), 0, 0x10000|0x1|0x8)
		time.Sleep(time.Duration(sec) * time.Second)
		f1PlaySound.Call(0, 0, 0)
		if perr == nil {
			volSetLevel(prev)
			volSetMute(wasMuted)
		}
	}()
	note := ""
	if perr != nil {
		note = " (the previous volume could not be read, so it is not restored)"
	}
	return fmt.Sprintf("🔔 ringing for %d s, volume 80%%%s", sec, note)
}

func f1CopyU16(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	n := min(len(u), len(dst))
	copy(dst, u[:n])
	dst[len(dst)-1] = 0
	if n < len(dst) {
		dst[n] = 0
	}
}

func balloon(title, text string) error {
	res := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		cls, _ := syscall.UTF16PtrFromString("STATIC")
		hwnd, _, e := f1CreateWnd.Call(0, uintptr(unsafe.Pointer(cls)), 0, 0, 0, 0, 0, 0, ^uintptr(2), 0, 0, 0)
		if hwnd == 0 {
			res <- fmt.Errorf("CreateWindowExW: %v", e)
			return
		}
		defer f1DestroyWnd.Call(hwnd)
		ico, _, _ := f1LoadIcon.Call(0, 32516)
		nid := f1NID{HWnd: hwnd, UID: f1BalloonUID.Add(1), UFlags: 0x10 | 0x2 | 0x4, HIcon: ico, DwInfoFlags: 1}
		nid.CbSize = uint32(unsafe.Sizeof(nid))
		f1CopyU16(nid.SzTip[:], title)
		f1CopyU16(nid.SzInfoTitle[:], title)
		f1CopyU16(nid.SzInfo[:], text)
		if r, _, e := f1NotifyIcon.Call(0, uintptr(unsafe.Pointer(&nid))); r == 0 {
			res <- fmt.Errorf("Shell_NotifyIconW: %v", e)
			return
		}
		res <- nil
		time.Sleep(6 * time.Second)
		f1NotifyIcon.Call(2, uintptr(unsafe.Pointer(&nid)))
	}()
	return <-res
}

func f1FriendlyName(g *f1GUID) string {
	var sz uint32
	f1PwrName.Call(0, uintptr(unsafe.Pointer(g)), 0, 0, 0, uintptr(unsafe.Pointer(&sz)))
	if sz >= 2 {
		buf := make([]uint16, (sz+1)/2)
		if r, _, _ := f1PwrName.Call(0, uintptr(unsafe.Pointer(g)), 0, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz))); r == 0 {
			if s := syscall.UTF16ToString(buf); s != "" {
				return s
			}
		}
	}
	return g.String()
}

func powerPlans() ([]f1Plan, error) {
	var pg uintptr
	if r, _, _ := f1PwrActive.Call(0, uintptr(unsafe.Pointer(&pg))); r != 0 {
		return nil, fmt.Errorf("PowerGetActiveScheme: %w", syscall.Errno(r))
	}
	active := *(*f1GUID)(evPtr(pg))
	f1LFree.Call(pg)
	var out []f1Plan
	for i := 0; ; i++ {
		var g f1GUID
		sz := uint32(unsafe.Sizeof(g))
		r, _, _ := f1PwrEnum.Call(0, 0, 0, 16, uintptr(i), uintptr(unsafe.Pointer(&g)), uintptr(unsafe.Pointer(&sz)))
		if r == 259 {
			break
		}
		if r != 0 {
			return nil, fmt.Errorf("PowerEnumerate: %w", syscall.Errno(r))
		}
		out = append(out, f1Plan{GUID: g.String(), Name: f1FriendlyName(&g), Active: g == active})
	}
	return out, nil
}

func powerPlanSet(nameOrIndex string) error {
	plans, err := powerPlans()
	if err != nil {
		return err
	}
	i, err := f1PickPlan(plans, nameOrIndex)
	if err != nil {
		return err
	}
	g, err := f1ParseGUID(plans[i].GUID)
	if err != nil {
		return err
	}
	if r, _, _ := f1PwrSet.Call(0, uintptr(unsafe.Pointer(&g))); r != 0 {
		return fmt.Errorf("PowerSetActiveScheme: %w", syscall.Errno(r))
	}
	return nil
}

func clipIsSecret() bool {
	has := func(n string) (uintptr, bool) {
		p, _ := syscall.UTF16PtrFromString(n)
		f, _, _ := f1RegFormat.Call(uintptr(unsafe.Pointer(p)))
		if f == 0 {
			return 0, false
		}
		a, _, _ := f1ClipAvail.Call(f)
		return f, a != 0
	}
	if _, ok := has("ExcludeClipboardContentFromMonitorProcessing"); ok {
		return true
	}
	if _, ok := has("Clipboard Viewer Ignore"); ok {
		return true
	}
	if f, ok := has("CanIncludeInClipboardHistory"); ok {
		var b []byte
		var got bool
		if f1WithClip(func() { b, got = f1ClipBytes(f) }) != nil {
			return true
		}
		return got && len(b) >= 4 && b[0]|b[1]|b[2]|b[3] == 0
	}
	return false
}

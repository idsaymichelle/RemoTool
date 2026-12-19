//go:build windows

package main

import (
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	wmDwmapi      = syscall.NewLazyDLL("dwmapi.dll")
	wmDwmGetAttr  = wmDwmapi.NewProc("DwmGetWindowAttribute")
	wmEnumWindows = user32.NewProc("EnumWindows")
	wmIsVisible   = user32.NewProc("IsWindowVisible")
	wmIsWindow    = user32.NewProc("IsWindow")
	wmIsIconic    = user32.NewProc("IsIconic")
	wmGetTextW    = user32.NewProc("GetWindowTextW")
	wmGetWindow   = user32.NewProc("GetWindow")
	wmGetLongW    = user32.NewProc("GetWindowLongW")
	wmGetTid      = user32.NewProc("GetWindowThreadProcessId")
	wmShowWindow  = user32.NewProc("ShowWindow")
	wmShowAsync   = user32.NewProc("ShowWindowAsync")
	wmIsHung      = user32.NewProc("IsHungAppWindow")
	wmIsZoomed    = user32.NewProc("IsZoomed")
	wmSendTimeout = user32.NewProc("SendMessageTimeoutW")
	wmSetPos      = user32.NewProc("SetWindowPos")
	wmPostMessage = user32.NewProc("PostMessageW")
	wmGetFg       = user32.NewProc("GetForegroundWindow")
	wmSetFg       = user32.NewProc("SetForegroundWindow")
	wmBringTop    = user32.NewProc("BringWindowToTop")
	wmAttach      = user32.NewProc("AttachThreadInput")
	wmKeybd       = user32.NewProc("keybd_event")
	wmGetRect     = user32.NewProc("GetWindowRect")
	wmPrintWindow = user32.NewProc("PrintWindow")
	wmCurTid      = kernel32.NewProc("GetCurrentThreadId")
	wmQueryImage  = kernel32.NewProc("QueryFullProcessImageNameW")
	wmMu          sync.Mutex
	wmLast        []uintptr
	wmEnumMu      sync.Mutex
	wmEnumAcc     []uintptr
	wmEnumCB      = syscall.NewCallback(func(h, _ uintptr) uintptr { wmEnumAcc = append(wmEnumAcc, h); return 1 })
)

const (
	_ = uint(unsafe.Sizeof(wmRect{}) - 16)
	_ = uint(16 - unsafe.Sizeof(wmRect{}))
)

type wmWin struct {
	h          uintptr
	title, exe string
	hung       bool
}

func wmHung(h uintptr) bool {
	r, _, _ := wmIsHung.Call(h)
	return r != 0
}

func wmTitle(h uintptr) string {
	buf := make([]uint16, 512)
	if !wmHung(h) {
		var res uintptr
		if r, _, _ := wmSendTimeout.Call(h, 0x000D, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), 0x0002|0x0001, 250, uintptr(unsafe.Pointer(&res))); r != 0 {
			return syscall.UTF16ToString(buf)
		}
	}
	n, _, _ := wmGetTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:n])
}

func wmExe(h uintptr) string {
	var pid uint32
	wmGetTid.Call(h, uintptr(unsafe.Pointer(&pid)))
	p, _, _ := procOpenProcess.Call(0x1000, 0, uintptr(pid))
	if p == 0 {
		return "?"
	}
	defer procCloseHandle.Call(p)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if r, _, _ := wmQueryImage.Call(p, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
		return "?"
	}
	return filepath.Base(syscall.UTF16ToString(buf[:size]))
}

func wmList() []wmWin {
	wmEnumMu.Lock()
	wmEnumAcc = nil
	wmEnumWindows.Call(wmEnumCB, 0)
	all := wmEnumAcc
	wmEnumMu.Unlock()
	var out []wmWin
	for _, h := range all {
		if v, _, _ := wmIsVisible.Call(h); v == 0 {
			continue
		}
		if o, _, _ := wmGetWindow.Call(h, 4); o != 0 {
			continue
		}
		if ex, _, _ := wmGetLongW.Call(h, ^uintptr(19)); ex&0x80 != 0 {
			continue
		}
		var cloaked uint32
		wmDwmGetAttr.Call(h, 14, uintptr(unsafe.Pointer(&cloaked)), 4)
		if cloaked != 0 {
			continue
		}
		t := wmTitle(h)
		if t == "" {
			continue
		}
		if !isElevated() && hwndElevated(h) {
			t = "🔒 " + t
		}
		out = append(out, wmWin{h, t, wmExe(h), wmHung(h)})
	}
	return out
}

func wmHwnd(n int) (uintptr, error) {
	wmMu.Lock()
	defer wmMu.Unlock()
	if n < 1 || n > len(wmLast) {
		return 0, fmt.Errorf("no window #%d — request the list first (win list)", n)
	}
	h := wmLast[n-1]
	if v, _, _ := wmIsWindow.Call(h); v == 0 {
		return 0, fmt.Errorf("window #%d is already closed — refresh the list", n)
	}
	return h, nil
}

func wmFocus(h uintptr) bool {
	return wmFocusOpt(h, true)
}

func wmFocusOpt(h uintptr, attach bool) bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if v, _, _ := wmIsIconic.Call(h); v != 0 {
		wmShowAsync.Call(h, 9)
	}
	fg, _, _ := wmGetFg.Call()
	fgTid, _, _ := wmGetTid.Call(fg, 0)
	me, _, _ := wmCurTid.Call()
	wmKeybd.Call(0x12, 0, 0, 0)
	wmKeybd.Call(0x12, 0, 2, 0)
	attached := attach && fgTid != 0 && fgTid != me
	if attached {
		wmAttach.Call(me, fgTid, 1)
	}
	r, _, _ := wmSetFg.Call(h)
	wmBringTop.Call(h)
	if attached {
		wmAttach.Call(me, fgTid, 0)
	}
	return r != 0
}

func wmResolve(c wmCmd) (uintptr, error) {
	if c.H != 0 {
		if v, _, _ := wmIsWindow.Call(c.H); v == 0 {
			return 0, errors.New("the window is already closed — refresh the list")
		}
		return c.H, nil
	}
	return wmHwnd(c.N)
}

func featWin(arg string) string {
	c, err := wmParseCmd(arg)
	if err != nil {
		return err.Error()
	}
	switch c.Verb {
	case "list":
		ws := wmList()
		hs := make([]uintptr, len(ws))
		for i, w := range ws {
			hs[i] = w.h
		}
		wmMu.Lock()
		wmLast = hs
		wmMu.Unlock()
		if len(ws) == 0 {
			return "No visible windows"
		}
		var b strings.Builder
		for i, w := range ws {
			t := trunc(w.title, 60)
			if w.hung {
				t = "⏳ " + t
			}
			fmt.Fprintf(&b, "%d. %s — %s (h%x)\n", i+1, t, w.exe, w.h)
		}
		return strings.TrimRight(b.String(), "\n")
	case "active":
		fg, _, _ := wmGetFg.Call()
		if t := wmTitle(fg); fg != 0 && t != "" {
			return t
		}
		return "No active window"
	case "shot":
		return "screenshot: /win shot N (the bot sends a photo)"
	}
	h, err := wmResolve(c)
	if err != nil {
		return err.Error()
	}
	return wmAct(h, c.Verb, c.Arg)
}

func wmDescribe(h uintptr) (title, exe string, ok bool) {
	if h == 0 {
		return "", "", false
	}
	if v, _, _ := wmIsWindow.Call(h); v == 0 {
		return "", "", false
	}
	return wmTitle(h), wmExe(h), true
}

func wmAct(h uintptr, verb string, arg int) string {
	if v, _, _ := wmIsWindow.Call(h); v == 0 {
		return "the window is already closed — refresh the list"
	}
	if !isElevated() && hwndElevated(h) {
		return elLockedWin
	}
	title := trunc(wmTitle(h), 60)
	switch verb {
	case "min":
		wmShowAsync.Call(h, 6)
	case "max":
		wmShowAsync.Call(h, 3)
	case "restore":
		wmShowAsync.Call(h, 9)
	case "close":
		wmPostMessage.Call(h, 0x10, 0, 0)
	case "focus":
		fg, _, _ := wmGetFg.Call()
		if !wmFocusOpt(h, fg == 0 || !wmHung(fg)) {
			return "Windows did not allow switching focus to this window"
		}
	case "left", "right", "mon":
		if wmHung(h) {
			return "the window is not responding — cannot move it"
		}
		if msg := wmPlaceOp(h, verb, arg); msg != "" {
			return msg
		}
	default:
		return "unknown action: " + verb
	}
	return fmt.Sprintf("Done: %s (%s)", verb, title)
}

func wmPlaceOp(h uintptr, verb string, arg int) string {
	ms := scrMonitors()
	getRect := func() (r wmRect) { wmGetRect.Call(h, uintptr(unsafe.Pointer(&r))); return }
	zoomed, _, _ := wmIsZoomed.Call(h)
	if v, _, _ := wmIsIconic.Call(h); v != 0 || zoomed != 0 {
		wmShowWindow.Call(h, 9)
	}
	r := getRect()
	si := max(0, scrMonOf(ms, int(r.L), int(r.T), int(r.R-r.L), int(r.B-r.T)))
	var t wmRect
	switch verb {
	case "mon":
		if arg < 1 || arg > len(ms) {
			return fmt.Sprintf("no monitor %d (total %d)", arg, len(ms))
		}
		t = wmPlace(r, ms[si], ms[arg-1])
	default:
		t = wmHalf(ms[si], verb == "right")
		var ext wmRect
		if hr, _, _ := wmDwmGetAttr.Call(h, 9, uintptr(unsafe.Pointer(&ext)), 16); hr == 0 {
			t = wmGrow(t, r, ext)
		}
	}
	flags := uintptr(0x0004 | 0x0010)
	if zoomed == 0 {
		flags |= 0x4000
	}
	if ok, _, _ := wmSetPos.Call(h, 0, uintptr(t.L), uintptr(t.T), uintptr(t.R-t.L), uintptr(t.B-t.T), flags); ok == 0 {
		return "could not move the window"
	}
	if zoomed != 0 && verb == "mon" {
		wmShowWindow.Call(h, 3)
	}
	return ""
}

func captureWindowH(h uintptr, path string) error {
	scrDPI()
	if v, _, _ := wmIsWindow.Call(h); v == 0 {
		return errors.New("the window is already closed — refresh the list")
	}
	if !isElevated() && hwndElevated(h) {
		return errors.New(elLockedWin)
	}
	if wmHung(h) {
		return errors.New("the window is not responding — the screenshot would hang")
	}
	if v, _, _ := wmIsIconic.Call(h); v != 0 {
		return errors.New("the window is minimized — use \"↩ Normal\" (restore) first")
	}
	var r wmRect
	wmGetRect.Call(h, uintptr(unsafe.Pointer(&r)))
	w, hh := int(r.R-r.L), int(r.B-r.T)
	img, err := scrGrab(w, hh, func(mem uintptr) bool {
		ok, _, _ := wmPrintWindow.Call(h, mem, 2)
		return ok != 0
	})
	if err != nil {
		return err
	}
	var ext wmRect
	if hr, _, _ := wmDwmGetAttr.Call(h, 9, uintptr(unsafe.Pointer(&ext)), 16); hr == 0 {
		x, y, cw, ch := wmCrop(r, ext)
		img = img.SubImage(image.Rect(x, y, x+cw, y+ch)).(*image.RGBA)
	}
	return scrSave(img, path)
}

func wmListInfo() []wmInfo {
	out := []wmInfo{}
	for i, w := range wmList() {
		out = append(out, wmInfo{w.h, i + 1, trunc(w.title, 30), w.exe, strings.HasPrefix(w.title, "🔒 "), w.hung})
	}
	return out
}

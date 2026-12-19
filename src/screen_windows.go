//go:build windows

package main

import (
	"fmt"
	"image"
	"sync"
	"syscall"
	"unsafe"
)

var (
	scrGdi32               = syscall.NewLazyDLL("gdi32.dll")
	scrCreateCompatibleDC  = scrGdi32.NewProc("CreateCompatibleDC")
	scrCreateCompatibleBmp = scrGdi32.NewProc("CreateCompatibleBitmap")
	scrSelectObject        = scrGdi32.NewProc("SelectObject")
	scrBitBlt              = scrGdi32.NewProc("BitBlt")
	scrGetDIBits           = scrGdi32.NewProc("GetDIBits")
	scrDeleteObject        = scrGdi32.NewProc("DeleteObject")
	scrDeleteDC            = scrGdi32.NewProc("DeleteDC")
	scrStretchBlt          = scrGdi32.NewProc("StretchBlt")
	scrSetStretchMode      = scrGdi32.NewProc("SetStretchBltMode")
	scrSetBrushOrg         = scrGdi32.NewProc("SetBrushOrgEx")
	scrEnumDisplay         = user32.NewProc("EnumDisplayMonitors")
	scrGetMonInfo          = user32.NewProc("GetMonitorInfoW")
	scrGetCursorInfo       = user32.NewProc("GetCursorInfo")
	scrGetIconInfo         = user32.NewProc("GetIconInfo")
	scrDrawIconEx          = user32.NewProc("DrawIconEx")
	scrMonMu               sync.Mutex
	scrMonAcc              []scrMon
	scrMonCB               = syscall.NewCallback(func(hm, _, _, _ uintptr) uintptr {
		mi := scrMonInfo{size: 40}
		if r, _, _ := scrGetMonInfo.Call(hm, uintptr(unsafe.Pointer(&mi))); r != 0 {
			scrMonAcc = append(scrMonAcc, scrMon{
				X: int(mi.mon.L), Y: int(mi.mon.T), W: int(mi.mon.R - mi.mon.L), H: int(mi.mon.B - mi.mon.T),
				WX: int(mi.work.L), WY: int(mi.work.T), WW: int(mi.work.R - mi.work.L), WH: int(mi.work.B - mi.work.T),
				Primary: mi.flags&1 != 0,
			})
		}
		return 1
	})
	scrGetDC            = user32.NewProc("GetDC")
	scrReleaseDC        = user32.NewProc("ReleaseDC")
	scrGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	scrDpiOnce          sync.Once
)

type scrBIH struct {
	Size          uint32
	Width, Height int32
	Planes, Bits  uint16
	Compression   uint32
	SizeImage     uint32
	XPels, YPels  int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type scrMonInfo struct {
	size      uint32
	mon, work wmRect
	flags     uint32
}

type scrCursorInfo struct {
	size, flags uint32
	cur         uintptr
	x, y        int32
}

type scrIconInfo struct {
	icon       uint32
	hotX, hotY uint32
	mask, col  uintptr
}

const (
	_ = uint(unsafe.Sizeof(scrBIH{}) - 40)
	_ = uint(40 - unsafe.Sizeof(scrBIH{}))
	_ = uint(unsafe.Sizeof(scrMonInfo{}) - 40)
	_ = uint(40 - unsafe.Sizeof(scrMonInfo{}))
	_ = uint(unsafe.Sizeof(scrCursorInfo{}) - 24)
	_ = uint(24 - unsafe.Sizeof(scrCursorInfo{}))
	_ = uint(unsafe.Sizeof(scrIconInfo{}) - 32)
	_ = uint(32 - unsafe.Sizeof(scrIconInfo{}))
)

func scrDPI() {
	scrDpiOnce.Do(func() {
		if p := user32.NewProc("SetProcessDpiAwarenessContext"); p.Find() == nil {
			p.Call(^uintptr(3))
			return
		}
		user32.NewProc("SetProcessDPIAware").Call()
	})
}

func initDPI() { scrDPI() }

func scrGrab(w, h int, draw func(mem uintptr) bool) (*image.RGBA, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("zero image size")
	}
	sdc, _, _ := scrGetDC.Call(0)
	if sdc == 0 {
		return nil, fmt.Errorf("GetDC failed")
	}
	defer scrReleaseDC.Call(0, sdc)
	mem, _, _ := scrCreateCompatibleDC.Call(sdc)
	if mem == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer scrDeleteDC.Call(mem)
	bmp, _, _ := scrCreateCompatibleBmp.Call(sdc, uintptr(w), uintptr(h))
	if bmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer scrDeleteObject.Call(bmp)
	old, _, _ := scrSelectObject.Call(mem, bmp)
	ok := draw(mem)
	scrSelectObject.Call(mem, old)
	if !ok {
		return nil, fmt.Errorf("could not get the image")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bi := scrBIH{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, Bits: 32}
	n, _, _ := scrGetDIBits.Call(sdc, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&bi)), 0)
	if n == 0 {
		return nil, fmt.Errorf("GetDIBits failed")
	}
	for i := 0; i+3 < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2], img.Pix[i+3] = img.Pix[i+2], img.Pix[i], 255
	}
	return img, nil
}

func scrMonitors() []scrMon {
	scrDPI()
	scrMonMu.Lock()
	defer scrMonMu.Unlock()
	scrMonAcc = nil
	scrEnumDisplay.Call(0, 0, scrMonCB, 0)
	ms := scrMonAcc
	scrMonAcc = nil
	if len(ms) == 0 {
		m := func(i uintptr) int { r, _, _ := scrGetSystemMetrics.Call(i); return int(int32(r)) }
		x, y, w, h := m(76), m(77), m(78), m(79)
		if w <= 0 || h <= 0 {
			x, y, w, h = 0, 0, 1920, 1080
		}
		return []scrMon{{x, y, w, h, x, y, w, h, true}}
	}
	scrSortMons(ms)
	return ms
}

func scrCursorPos() (int, int, bool) {
	var p struct{ x, y int32 }
	if r, _, _ := inProcGetCursorPos.Call(uintptr(unsafe.Pointer(&p))); r == 0 {
		return 0, 0, false
	}
	return int(p.x), int(p.y), true
}

func scrDrawCursor(mem uintptr, x, y, w, h, dw, dh int) {
	ci := scrCursorInfo{size: 24}
	if r, _, _ := scrGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); r == 0 || ci.flags&1 == 0 || ci.cur == 0 {
		return
	}
	var ii scrIconInfo
	if r, _, _ := scrGetIconInfo.Call(ci.cur, uintptr(unsafe.Pointer(&ii))); r != 0 {
		for _, b := range []uintptr{ii.mask, ii.col} {
			if b != 0 {
				scrDeleteObject.Call(b)
			}
		}
	}
	px := (int(ci.x) - int(ii.hotX) - x) * dw / max(w, 1)
	py := (int(ci.y) - int(ii.hotY) - y) * dh / max(h, 1)
	scrDrawIconEx.Call(mem, uintptr(px), uintptr(py), ci.cur, 0, 0, 0, 0, 3)
}

func scrGrabArea(x, y, w, h, dw, dh int, cursor bool) (*image.RGBA, error) {
	scrDPI()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("empty screen area")
	}
	return scrGrab(dw, dh, func(mem uintptr) bool {
		sdc, _, _ := scrGetDC.Call(0)
		defer scrReleaseDC.Call(0, sdc)
		var r uintptr
		if dw == w && dh == h {
			r, _, _ = scrBitBlt.Call(mem, 0, 0, uintptr(w), uintptr(h), sdc, uintptr(x), uintptr(y), 0x00CC0020)
		} else {
			scrSetStretchMode.Call(mem, 4)
			scrSetBrushOrg.Call(mem, 0, 0, 0)
			r, _, _ = scrStretchBlt.Call(mem, 0, 0, uintptr(dw), uintptr(dh), sdc, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0x00CC0020)
		}
		if r == 0 {
			return false
		}
		if cursor {
			scrDrawCursor(mem, x, y, w, h, dw, dh)
		}
		return true
	})
}

func captureScreen(path string) error { return captureScreenMon(path, 0) }

func captureScreenMon(path string, mon int) error {
	x, y, w, h := scrArea(mon)
	dw, dh := scrPhotoFit(w, h)
	img, err := scrGrabArea(x, y, w, h, dw, dh, true)
	if err != nil {
		return err
	}
	return scrSave(img, path)
}

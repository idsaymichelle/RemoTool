//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	hlWevtapi  = syscall.NewLazyDLL("wevtapi.dll")
	hlSetupapi = syscall.NewLazyDLL("setupapi.dll")

	hlEvtQuery  = hlWevtapi.NewProc("EvtQuery")
	hlEvtNext   = hlWevtapi.NewProc("EvtNext")
	hlEvtRender = hlWevtapi.NewProc("EvtRender")
	hlEvtClose  = hlWevtapi.NewProc("EvtClose")

	hlGetClassDevs    = hlSetupapi.NewProc("SetupDiGetClassDevsW")
	hlEnumIfaces      = hlSetupapi.NewProc("SetupDiEnumDeviceInterfaces")
	hlIfaceDetail     = hlSetupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	hlDestroyDevs     = hlSetupapi.NewProc("SetupDiDestroyDeviceInfoList")
	hlCreateFile      = kernel32.NewProc("CreateFileW")
	hlDeviceIoControl = kernel32.NewProc("DeviceIoControl")
	hlRtlGetVersion   = mxNtdll.NewProc("RtlGetVersion")
	hlRegEnumValue    = advapi32.NewProc("RegEnumValueW")
)

type hlGUID struct {
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

var hlBatteryGUID = hlGUID{0x72631E54, 0x78A4, 0x11D0, [8]byte{0xBC, 0xF7, 0x00, 0xAA, 0x00, 0xB7, 0xB3, 0x2A}}

type hlIfaceData struct {
	Size  uint32
	Class hlGUID
	Flags uint32
	_     uintptr
}

type hlBatQuery struct {
	Tag, Level uint32
	AtRate     int32
}

type hlBatInfo struct {
	Capabilities                                             uint32
	Technology                                               uint8
	Reserved                                                 [3]uint8
	Chemistry                                                [4]uint8
	Designed, Full, Alert1, Alert2, CriticalBias, CycleCount uint32
}

type hlOSVersion struct {
	Size, Major, Minor, Build, Platform uint32
	CSD                                 [128]uint16
	_                                   [8]byte
}

var (
	_ = [1]struct{}{}[unsafe.Sizeof(hlIfaceData{})-32]
	_ = [1]struct{}{}[unsafe.Sizeof(hlBatQuery{})-12]
	_ = [1]struct{}{}[unsafe.Sizeof(hlBatInfo{})-36]
	_ = [1]struct{}{}[unsafe.Sizeof(hlOSVersion{})-284]
)

func healthReport() string {
	var items []hlItem
	for _, f := range []func() hlItem{hlCrashes, hlBattery, hlAutorun, hlSystem} {
		items = append(items, hlSafe(f))
	}
	return hlRender(items)
}

func hlSafe(f func() hlItem) (it hlItem) {
	defer func() {
		if r := recover(); r != nil {
			it = hlItem{hlNoData, "Check error", fmt.Sprint(r)}
		}
	}()
	return f()
}

func hlEvents() ([]hlEvent, error) {
	q := `*[System[(EventID=41 or EventID=6008 or (EventID=1001 and Provider[@Name='Microsoft-Windows-WER-SystemErrorReporting'])) and TimeCreated[timediff(@SystemTime) <= 2592000000]]]`
	path, _ := syscall.UTF16PtrFromString("System")
	qp, _ := syscall.UTF16PtrFromString(q)
	h, _, e := hlEvtQuery.Call(0, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(qp)), 0x1|0x200)
	if h == 0 {
		return nil, e
	}
	defer hlEvtClose.Call(h)
	var out []hlEvent
	var xbuf []uint16
	for len(out) < 500 {
		var evs [32]uintptr
		var n uint32
		if r, _, _ := hlEvtNext.Call(h, 32, uintptr(unsafe.Pointer(&evs[0])), 1000, 0, uintptr(unsafe.Pointer(&n))); r == 0 {
			break
		}
		for _, ev := range evs[:n] {
			if x := hlRenderXMLBuf(ev, &xbuf); x != "" {
				if pe, err := hlParseEvent(x); err == nil {
					out = append(out, pe)
				}
			}
			hlEvtClose.Call(ev)
		}
	}
	return out, nil
}

func hlRenderXMLBuf(ev uintptr, bp *[]uint16) string {
	if len(*bp) == 0 {
		*bp = make([]uint16, 4096)
	}
	for try := 0; try < 2; try++ {
		buf := *bp
		var used, props uint32
		r, _, _ := hlEvtRender.Call(0, ev, 1, uintptr(len(buf)*2), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
		if r != 0 {
			return syscall.UTF16ToString(buf)
		}
		if used <= uint32(len(buf)*2) {
			return ""
		}
		*bp = make([]uint16, used/2+1)
	}
	return ""
}

func hlCrashes() hlItem {
	evs, err := hlEvents()
	if err != nil {
		return hlItem{Status: hlNoData, Title: "Crashes in 30 days"}
	}
	return hlCrashItem(evs)
}

func hlBattery() hlItem {
	it := hlItem{Status: hlNoData, Title: "Battery"}
	set, _, _ := hlGetClassDevs.Call(uintptr(unsafe.Pointer(&hlBatteryGUID)), 0, 0, 0x12)
	if set == ^uintptr(0) {
		return it
	}
	defer hlDestroyDevs.Call(set)
	var d hlIfaceData
	d.Size = uint32(unsafe.Sizeof(d))
	if r, _, _ := hlEnumIfaces.Call(set, 0, uintptr(unsafe.Pointer(&hlBatteryGUID)), 0, uintptr(unsafe.Pointer(&d))); r == 0 {
		it.Text = "no battery"
		return it
	}
	var need uint32
	hlIfaceDetail.Call(set, uintptr(unsafe.Pointer(&d)), 0, 0, uintptr(unsafe.Pointer(&need)), 0)
	if need < 8 {
		return it
	}
	buf := make([]uint64, need/8+1)
	*(*uint32)(unsafe.Pointer(&buf[0])) = 8
	if r, _, _ := hlIfaceDetail.Call(set, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&buf[0])), uintptr(need), 0, 0); r == 0 {
		return it
	}
	path := (*uint16)(unsafe.Add(unsafe.Pointer(&buf[0]), 4))
	const genericRW, shareRW, openExisting = 0xC0000000, 3, 3
	fh, _, _ := hlCreateFile.Call(uintptr(unsafe.Pointer(path)), genericRW, shareRW, 0, openExisting, 0, 0)
	if fh == ^uintptr(0) {
		return it
	}
	defer procCloseHandle.Call(fh)
	var timeout, tag, got uint32
	if r, _, _ := hlDeviceIoControl.Call(fh, 0x294040, uintptr(unsafe.Pointer(&timeout)), 4, uintptr(unsafe.Pointer(&tag)), 4, uintptr(unsafe.Pointer(&got)), 0); r == 0 || tag == 0 {
		return it
	}
	q := hlBatQuery{Tag: tag}
	var bi hlBatInfo
	if r, _, _ := hlDeviceIoControl.Call(fh, 0x294044, uintptr(unsafe.Pointer(&q)), unsafe.Sizeof(q), uintptr(unsafe.Pointer(&bi)), unsafe.Sizeof(bi), uintptr(unsafe.Pointer(&got)), 0); r == 0 {
		return it
	}
	w, ok := hlBatteryWear(bi.Designed, bi.Full)
	if !ok {
		return it
	}
	it.Status = hlOK
	if w >= 40 {
		it.Status = hlBad
	} else if w >= 20 {
		it.Status = hlWarn
	}
	it.Text = fmt.Sprintf("wear %.0f%% (%d of %d mWh), cycles %d", w, bi.Full, bi.Designed, bi.CycleCount)
	return it
}

func hlRunValues(root syscall.Handle) []string {
	var k syscall.Handle
	if syscall.RegOpenKeyEx(root, syscall.StringToUTF16Ptr(`Software\Microsoft\Windows\CurrentVersion\Run`), 0, 0x20019, &k) != nil {
		return nil
	}
	defer syscall.RegCloseKey(k)
	var names []string
	buf := make([]uint16, 16384)
	for i := uint32(0); ; i++ {
		n := uint32(len(buf))
		if r, _, _ := hlRegEnumValue.Call(uintptr(k), uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0, 0, 0); r != 0 {
			return names
		}
		names = append(names, string(utf16.Decode(buf[:n])))
	}
}

func hlAutorun() hlItem {
	cu, lm := hlRunValues(syscall.HKEY_CURRENT_USER), hlRunValues(syscall.HKEY_LOCAL_MACHINE)
	lnk := 0
	if ents, err := os.ReadDir(filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs\Startup`)); err == nil {
		for _, e := range ents {
			if strings.EqualFold(filepath.Ext(e.Name()), ".lnk") {
				lnk++
			}
		}
	}
	it := hlItem{Title: "Startup apps"}
	if t := len(cu) + len(lm) + lnk; t > 15 {
		it.Status = hlWarn
	}
	it.Text = fmt.Sprintf("HKCU=%d, HKLM=%d, shortcuts=%d", len(cu), len(lm), lnk)
	if all := append(cu, lm...); len(all) > 0 {
		it.Text += " (" + strings.Join(all, ", ") + ")"
	}
	return it
}

func hlSystem() hlItem {
	up, _, _ := procGetTickCount64.Call()
	d := time.Duration(up) * time.Millisecond
	v := hlOSVersion{Size: uint32(unsafe.Sizeof(hlOSVersion{}))}
	ver := "version unknown"
	if r, _, _ := hlRtlGetVersion.Call(uintptr(unsafe.Pointer(&v))); r == 0 {
		name := "Windows 10"
		if v.Build >= 22000 {
			name = "Windows 11"
		}
		ver = fmt.Sprintf("%s (%d.%d.%d)", name, v.Major, v.Minor, v.Build)
	}
	return hlItem{Title: "System", Text: fmt.Sprintf("%s; uptime %s; booted %s", ver, hlUptime(d), time.Now().Add(-d).Format("02.01 15:04"))}
}

//go:build windows

package main

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	dvWlan      = syscall.NewLazyDLL("wlanapi.dll")
	dvWlanOpen  = dvWlan.NewProc("WlanOpenHandle")
	dvWlanClose = dvWlan.NewProc("WlanCloseHandle")
	dvWlanEnum  = dvWlan.NewProc("WlanEnumInterfaces")
	dvWlanQuery = dvWlan.NewProc("WlanQueryInterface")
	dvWlanSet   = dvWlan.NewProc("WlanSetInterface")
	dvWlanDisc  = dvWlan.NewProc("WlanDisconnect")
	dvWlanFree  = dvWlan.NewProc("WlanFreeMemory")

	dvSetup     = syscall.NewLazyDLL("setupapi.dll")
	dvGetClass  = dvSetup.NewProc("SetupDiGetClassDevsW")
	dvEnumInfo  = dvSetup.NewProc("SetupDiEnumDeviceInfo")
	dvGetProp   = dvSetup.NewProc("SetupDiGetDeviceRegistryPropertyW")
	dvGetInstID = dvSetup.NewProc("SetupDiGetDeviceInstanceIdW")
	dvDestroy   = dvSetup.NewProc("SetupDiDestroyDeviceInfoList")
	dvCfgMgr    = syscall.NewLazyDLL("cfgmgr32.dll")
	dvDevStatus = dvCfgMgr.NewProc("CM_Get_DevNode_Status")
	dvRegCreate = advapi32.NewProc("RegCreateKeyExW")
)

type dvPhyRadio struct{ Phy, SW, HW uint32 }

type dvRadioState struct {
	N   uint32
	Phy [64]dvPhyRadio
}

type dvInfoData struct {
	Size    uint32
	Class   volGUID
	DevInst uint32
	_       uintptr
}

var (
	_ = [1]struct{}{}[unsafe.Sizeof(dvPhyRadio{})-12]
	_ = [1]struct{}{}[unsafe.Sizeof(dvRadioState{})-772]
	_ = [1]struct{}{}[unsafe.Sizeof(dvInfoData{})-32]
	_ = [1]struct{}{}[unsafe.Offsetof(dvInfoData{}.DevInst)-20]
)

const dvWlanIfSize = 532

var (
	dvIIDAudioEP  = volIIDEP
	dvCLSIDRadio  = volGUID{0x581333F6, 0x28DB, 0x41BE, [8]byte{0xBC, 0x7A, 0xFF, 0x20, 0x1F, 0x12, 0xF3, 0xF6}}
	dvIIDRadioMgr = volGUID{0xDB3AFBFB, 0x08E6, 0x46C6, [8]byte{0xAA, 0x70, 0xBF, 0x9A, 0x34, 0xC3, 0x0A, 0xB7}}
)

func dvCoRun(f func() string) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := volCoInit.Call(0, 0x2); int32(hr) >= 0 {
		defer volCoUninit.Call()
	}
	return f()
}

func dvCreate(clsid, iid *volGUID) (uintptr, error) {
	var o uintptr
	hr, _, _ := volCoCreate.Call(uintptr(unsafe.Pointer(clsid)), 0, 0x17, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&o)))
	if int32(hr) < 0 {
		return 0, fmt.Errorf("CoCreateInstance: 0x%08X", uint32(hr))
	}
	return o, nil
}

func micMute(arg string) string {
	act, ok := dvAction(arg)
	if !ok {
		return dvBadArg
	}
	return dvCoRun(func() string {
		enum, err := dvCreate(&volCLSIDEnum, &volIIDEnum)
		if err != nil {
			return "❌ " + err.Error()
		}
		defer volRelease(enum)
		var dev, ep uintptr
		if err := volCall(enum, 4, 1, 0, uintptr(unsafe.Pointer(&dev))); err != nil {
			return "❌ Microphone not found: " + err.Error()
		}
		defer volRelease(dev)
		if err := volCall(dev, 3, uintptr(unsafe.Pointer(&dvIIDAudioEP)), 0x17, 0, uintptr(unsafe.Pointer(&ep))); err != nil {
			return "❌ " + err.Error()
		}
		defer volRelease(ep)
		var m int32
		if err := volCall(ep, 15, uintptr(unsafe.Pointer(&m))); err != nil {
			return "❌ " + err.Error()
		}
		if act != "status" {
			if act == "toggle" {
				m ^= 1
			} else {
				m = map[string]int32{"on": 0, "off": 1}[act]
			}
			if err := volCall(ep, 14, uintptr(m), 0); err != nil {
				return "❌ " + err.Error()
			}
		}
		return dvMicText(m != 0)
	})
}

func dvRegPath(kind string) string {
	k := "microphone"
	if kind == "camera" {
		k = "webcam"
	}
	return `Software\Microsoft\Windows\CurrentVersion\CapabilityAccessManager\ConsentStore\` + k
}

func privacyToggle(kind, arg string) string {
	act, ok := dvAction(arg)
	if !ok {
		return dvBadArg
	}
	sub, _ := syscall.UTF16PtrFromString(dvRegPath(kind))
	var h uintptr
	if r, _, _ := dvRegCreate.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(sub)), 0, 0, 0,
		keyQueryValue|keySetValue, 0, uintptr(unsafe.Pointer(&h)), 0); r != 0 {
		return fmt.Sprintf("❌ Could not open the privacy setting (code %d)", r)
	}
	defer procRegCloseKey.Call(h)
	name, _ := syscall.UTF16PtrFromString("Value")
	buf := make([]uint16, 32)
	n := uint32(len(buf) * 2)
	allow := true
	if r, _, _ := procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(name)), 0, 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		allow = !strings.EqualFold(syscall.UTF16ToString(buf), "Deny")
	}
	if act != "status" {
		allow = act == "on" || (act == "toggle" && !allow)
		v := "Deny"
		if allow {
			v = "Allow"
		}
		val := syscall.StringToUTF16(v)
		if r, _, _ := procRegSetValueExW.Call(h, uintptr(unsafe.Pointer(name)), 0, regSz,
			uintptr(unsafe.Pointer(&val[0])), uintptr(len(val)*2)); r != 0 {
			return fmt.Sprintf("❌ Could not write the setting (code %d)", r)
		}
	}
	return dvPrivacyText(kind, allow)
}

func dvWifiEach(f func(h uintptr, g *volGUID, desc string)) uint32 {
	var ver uint32
	var h uintptr
	if r, _, _ := dvWlanOpen.Call(2, 0, uintptr(unsafe.Pointer(&ver)), uintptr(unsafe.Pointer(&h))); r != 0 {
		return uint32(r)
	}
	defer dvWlanClose.Call(h, 0)
	var list unsafe.Pointer
	if r, _, _ := dvWlanEnum.Call(h, 0, uintptr(unsafe.Pointer(&list))); r != 0 {
		return uint32(r)
	}
	defer dvWlanFree.Call(uintptr(list))
	n := *(*uint32)(list)
	for i := uint32(0); i < n; i++ {
		p := unsafe.Add(list, 8+uintptr(i)*dvWlanIfSize)
		f(h, (*volGUID)(p), syscall.UTF16ToString((*[256]uint16)(unsafe.Add(p, 16))[:]))
	}
	return 0
}

func wifiRadio(arg string) string {
	act, ok := dvAction(arg)
	if !ok {
		return dvBadArg
	}
	var out []string
	count := 0
	denied := false
	code := dvWifiEach(func(h uintptr, g *volGUID, desc string) {
		count++
		var sz, vt uint32
		var data unsafe.Pointer
		if r, _, _ := dvWlanQuery.Call(h, uintptr(unsafe.Pointer(g)), 4, 0, uintptr(unsafe.Pointer(&sz)),
			uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&vt))); r != 0 || data == nil {
			out = append(out, desc+": radio state is not available")
			return
		}
		st := *(*dvRadioState)(data)
		dvWlanFree.Call(uintptr(data))
		for i := uint32(0); i < min(st.N, 64); i++ {
			ph := st.Phy[i]
			if act != "status" {
				want := uint32(2)
				if act == "on" || (act == "toggle" && ph.SW == 2) {
					want = 1
				}
				if ph.SW != want {
					ph.SW = want
					r, _, _ := dvWlanSet.Call(h, uintptr(unsafe.Pointer(g)), 4, unsafe.Sizeof(ph), uintptr(unsafe.Pointer(&ph)), 0)
					if r == 5 {
						denied = true
					} else if r != 0 {
						out = append(out, fmt.Sprintf("%s: error %d", desc, r))
						continue
					}
				}
			}
			s := map[uint32]string{1: "on", 2: "off"}[ph.SW]
			if ph.HW == 2 {
				s += ", hardware switch is off"
			}
			out = append(out, desc+": "+s)
		}
	})
	switch {
	case denied:
		return "🔒 Administrator rights are required for this"
	case code != 0 || count == 0:
		return "There is no Wi-Fi adapter or the WLAN service is not running"
	}
	return "✅ 📶 Wi-Fi radio\n" + strings.Join(out, "\n")
}

func wifiDisconnect() string {
	n := 0
	code := dvWifiEach(func(h uintptr, g *volGUID, _ string) {
		if r, _, _ := dvWlanDisc.Call(h, uintptr(unsafe.Pointer(g)), 0); r == 0 {
			n++
		}
	})
	if code != 0 || n == 0 {
		return "Wi-Fi: there is nothing to disconnect from"
	}
	return "✅ Disconnected from the Wi-Fi network"
}

func airplaneMode(arg string) string {
	act, ok := dvAction(arg)
	if !ok {
		return dvBadArg
	}
	return dvCoRun(func() string {
		rm, err := dvCreate(&dvCLSIDRadio, &dvIIDRadioMgr)
		if err != nil {
			return "✈️ Airplane mode: " + dvNA
		}
		defer volRelease(rm)
		var on, a2, a3 int32
		if err := volCall(rm, 5, uintptr(unsafe.Pointer(&on)), uintptr(unsafe.Pointer(&a2)), uintptr(unsafe.Pointer(&a3))); err != nil {
			return "✈️ Airplane mode: " + dvNA
		}
		if act != "status" {
			plane := act == "on" || (act == "toggle" && on != 0)
			v := uintptr(1)
			if plane {
				v = 0
			}
			if err := volCall(rm, 6, v); err != nil {
				return "❌ Could not switch airplane mode: " + err.Error()
			}
			on = int32(v)
		}
		if on != 0 {
			return "✈️ Airplane mode is off"
		}
		return "✈️ Airplane mode is on: Wi-Fi and Bluetooth are turned off"
	})
}

func dvProp(set uintptr, di *dvInfoData, prop uintptr) string {
	var buf [256]uint16
	if r, _, _ := dvGetProp.Call(set, uintptr(unsafe.Pointer(di)), prop, 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), 0); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}

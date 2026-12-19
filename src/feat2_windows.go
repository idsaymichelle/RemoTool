//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	f2Wlan      = syscall.NewLazyDLL("wlanapi.dll")
	f2WlanOpen  = f2Wlan.NewProc("WlanOpenHandle")
	f2WlanClose = f2Wlan.NewProc("WlanCloseHandle")
	f2WlanEnum  = f2Wlan.NewProc("WlanEnumInterfaces")
	f2WlanQuery = f2Wlan.NewProc("WlanQueryInterface")
	f2WlanFree  = f2Wlan.NewProc("WlanFreeMemory")
	f2Iph       = syscall.NewLazyDLL("iphlpapi.dll")
	f2TcpTable  = f2Iph.NewProc("GetExtendedTcpTable")
	f2Adv       = syscall.NewLazyDLL("advapi32.dll")
	f2RegOpen   = f2Adv.NewProc("RegOpenKeyExW")
	f2RegEnum   = f2Adv.NewProc("RegEnumKeyExW")
	f2RegQuery  = f2Adv.NewProc("RegQueryValueExW")
	f2RegClose  = f2Adv.NewProc("RegCloseKey")
)

type f2WlanIf struct {
	GUID  [16]byte
	Desc  [256]uint16
	State uint32
}

type f2WlanAssoc struct {
	SSIDLen uint32
	SSID    [32]byte
	BssType uint32
	Bssid   [6]byte
	PhyType uint32
	PhyIdx  uint32
	Quality uint32
	Rx, Tx  uint32
}

type f2WlanConn struct {
	State   uint32
	Mode    uint32
	Profile [256]uint16
	Assoc   f2WlanAssoc
	Sec     [4]uint32
}

const (
	_ = uint(unsafe.Sizeof(f2WlanIf{}) - 532)
	_ = uint(532 - unsafe.Sizeof(f2WlanIf{}))
	_ = uint(unsafe.Sizeof(f2WlanAssoc{}) - 68)
	_ = uint(68 - unsafe.Sizeof(f2WlanAssoc{}))
	_ = uint(unsafe.Offsetof(f2WlanAssoc{}.Quality) - 56)
	_ = uint(56 - unsafe.Offsetof(f2WlanAssoc{}.Quality))
	_ = uint(unsafe.Sizeof(f2WlanConn{}) - 604)
	_ = uint(604 - unsafe.Sizeof(f2WlanConn{}))
)

func wifiInfo() string {
	var ver, h uint32
	if r, _, _ := f2WlanOpen.Call(2, 0, uintptr(unsafe.Pointer(&ver)), uintptr(unsafe.Pointer(&h))); r != 0 {
		return "Wi-Fi: no data\n" + f2LocalIPs()
	}
	defer f2WlanClose.Call(uintptr(h), 0)
	var list unsafe.Pointer
	if r, _, _ := f2WlanEnum.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&list))); r != 0 || list == nil {
		return "Wi-Fi: no adapters\n" + f2LocalIPs()
	}
	defer f2WlanFree.Call(uintptr(list))
	n := *(*uint32)(list)
	out := ""
	for i := uint32(0); i < n; i++ {
		ifc := (*f2WlanIf)(unsafe.Add(list, 8+uintptr(i)*unsafe.Sizeof(f2WlanIf{})))
		desc := syscall.UTF16ToString(ifc.Desc[:])
		var sz uint32
		var data unsafe.Pointer
		var vt uint32
		r, _, _ := f2WlanQuery.Call(uintptr(h), uintptr(unsafe.Pointer(&ifc.GUID)), 7, 0,
			uintptr(unsafe.Pointer(&sz)), uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&vt)))
		if r != 0 || data == nil {
			out += fmt.Sprintf("Wi-Fi: not connected\nInterface: %s\n", desc)
			continue
		}
		if sz >= uint32(unsafe.Sizeof(f2WlanConn{})) {
			c := (*f2WlanConn)(data)
			a := &c.Assoc
			out += f2WifiFormat(string(a.SSID[:min(a.SSIDLen, 32)]), a.Quality, a.Rx, a.Tx, desc) + "\n"
		}
		f2WlanFree.Call(uintptr(data))
	}
	if out == "" {
		out = "Wi-Fi: no data\n"
	}
	return out + f2LocalIPs()
}

func netConns(filter string) string {
	var size uint32
	var buf []byte
	failed := true
	for try := 0; try < 5; try++ {
		var p uintptr
		if len(buf) > 0 {
			p = uintptr(unsafe.Pointer(&buf[0]))
		}
		r, _, _ := f2TcpTable.Call(p, uintptr(unsafe.Pointer(&size)), 0, 2, 5, 0)
		if r == 0 {
			failed = false
			break
		}
		if r != 122 {
			return fmt.Sprintf("GetExtendedTcpTable: error %d", r)
		}
		buf = make([]byte, size+512)
		size = uint32(len(buf))
	}
	if failed {
		return "GetExtendedTcpTable: could not get the table, try again"
	}
	if len(buf) == 0 {
		return "No connections"
	}
	names := map[int]string{}
	for _, p := range listProcs() {
		names[p.PID] = p.Name
	}
	return f2FormatConns(f2ParseTcpTable(buf), names, filter)
}

func f2ForegroundExe() string {
	h, _, _ := wmGetFg.Call()
	if h == 0 {
		return "unknown"
	}
	if e := wmExe(h); e != "?" {
		return e
	}
	return "unknown"
}

func f2RegValue(k uintptr, name string, typ *uint32, data []byte) (n uint32, ok bool) {
	np, _ := syscall.UTF16PtrFromString(name)
	n = uint32(len(data))
	var p uintptr
	if n > 0 {
		p = uintptr(unsafe.Pointer(&data[0]))
	}
	r, _, _ := f2RegQuery.Call(k, uintptr(unsafe.Pointer(np)), 0, uintptr(unsafe.Pointer(typ)), p, uintptr(unsafe.Pointer(&n)))
	return n, r == 0
}

func f2RegStr(k uintptr, name string) string {
	var t uint32
	n, ok := f2RegValue(k, name, &t, nil)
	if !ok || (t != 1 && t != 2) || n < 2 {
		return ""
	}
	b := make([]byte, n+2)
	if n, ok = f2RegValue(k, name, &t, b[:n]); !ok || n < 2 {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&b[0])), (len(b))/2))
}

func f2RegDword(k uintptr, name string) uint32 {
	var t uint32
	b := make([]byte, 4)
	if n, ok := f2RegValue(k, name, &t, b); !ok || t != 4 || n != 4 {
		return 0
	}
	return *(*uint32)(unsafe.Pointer(&b[0]))
}

func installedApps(filter string) string {
	const read = 0x20019 | 0x0100
	const u = `Software\Microsoft\Windows\CurrentVersion\Uninstall`
	roots := []struct {
		hive uintptr
		path string
	}{{0x80000002, u}, {0x80000001, u}, {0x80000002, `Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`}}
	var apps []f2App
	for _, rt := range roots {
		p, _ := syscall.UTF16PtrFromString(rt.path)
		var k uintptr
		if r, _, _ := f2RegOpen.Call(rt.hive, uintptr(unsafe.Pointer(p)), 0, read, uintptr(unsafe.Pointer(&k))); r != 0 {
			continue
		}
		for i := 0; i < 10000; i++ {
			buf := make([]uint16, 256)
			n := uint32(len(buf))
			r, _, _ := f2RegEnum.Call(k, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0, 0, 0)
			if r == 259 {
				break
			}
			if r != 0 {
				continue
			}
			sp, _ := syscall.UTF16PtrFromString(syscall.UTF16ToString(buf[:n]))
			var sk uintptr
			if r, _, _ := f2RegOpen.Call(k, uintptr(unsafe.Pointer(sp)), 0, read, uintptr(unsafe.Pointer(&sk))); r != 0 {
				continue
			}
			if name := f2RegStr(sk, "DisplayName"); name != "" && f2RegDword(sk, "SystemComponent") != 1 {
				apps = append(apps, f2App{name, f2RegStr(sk, "DisplayVersion"), f2RegStr(sk, "Publisher"), f2RegStr(sk, "InstallDate")})
			}
			f2RegClose.Call(sk)
		}
		f2RegClose.Call(k)
	}
	return f2FormatApps(f2PrepApps(apps, filter))
}

//go:build windows

package main

import (
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	trgIphlpapi = syscall.NewLazyDLL("iphlpapi.dll")
	trgWlanapi  = syscall.NewLazyDLL("wlanapi.dll")
	trgAdvapi   = syscall.NewLazyDLL("advapi32.dll")

	trgNotifyIPIf  = trgIphlpapi.NewProc("NotifyIpInterfaceChange")
	trgWlanOpen    = trgWlanapi.NewProc("WlanOpenHandle")
	trgWlanRegNot  = trgWlanapi.NewProc("WlanRegisterNotification")
	trgRegOpen     = trgAdvapi.NewProc("RegOpenKeyExW")
	trgRegClose    = trgAdvapi.NewProc("RegCloseKey")
	trgRegEnum     = trgAdvapi.NewProc("RegEnumKeyExW")
	trgRegQuery    = trgAdvapi.NewProc("RegQueryValueExW")
	trgRegNotify   = trgAdvapi.NewProc("RegNotifyChangeKeyValue")
	trgCreateEvent = kernel32.NewProc("CreateEventW")
	trgWaitOne     = kernel32.NewProc("WaitForSingleObject")
)

type trgWlanNotif struct {
	Source, Code uint32
	Guid         evGUID
	Size         uint32
	Data         uintptr
}

type trgWlanConn struct {
	Mode    uint32
	Profile [256]uint16
	SsidLen uint32
	Ssid    [32]byte
	BssType uint32
	Secure  uint32
}

var (
	_ = [1]struct{}{}[unsafe.Sizeof(trgWlanNotif{})-40]
	_ = [1]struct{}{}[unsafe.Sizeof(trgWlanConn{})-560]
)

const (
	trgAcm = 0x8
)

func trgPlatformStart() {
	trgGo(trgNetStart)
	trgGo(trgWifiStart)
	trgGo(trgAppLoop)
	trgGo(trgRebootLoop)
}

func trgListProcs() []ProcInfo { return snapshotProcesses() }

var (
	trgNetMu    sync.Mutex
	trgNetTimer *time.Timer
	trgNetState int
	trgNetCb    uintptr
	trgNetH     uintptr
)

func trgNetKick() {
	trgNetMu.Lock()
	defer trgNetMu.Unlock()
	if trgNetTimer == nil {
		trgNetTimer = time.AfterFunc(3*time.Second, func() {
			trgGo(func() {
				pcEmit("net.change", "", nil)
				trgNetCheck()
			})
		})
		return
	}
	trgNetTimer.Reset(3 * time.Second)
}

func trgDial() bool {
	return trgAnyUp(trgProbeAddrs, func(addr string) bool {
		c, err := net.DialTimeout("tcp", addr, 3*time.Second)
		if err != nil {
			return false
		}
		c.Close()
		return true
	})
}

var trgNetDownAt atomic.Int64

func trgNetCheck() {
	up := trgDial()
	if !up {
		time.Sleep(2 * time.Second)
		up = trgDial()
	}
	trgNetMu.Lock()
	next, ev := trgNetStep(trgNetState, up)
	trgNetState = next
	trgNetMu.Unlock()
	trgNetIsDown.Store(!up)
	switch ev {
	case "net.up":
		txt := "🌐 internet is back"
		if at := trgNetDownAt.Swap(0); at > 0 {
			txt += " after " + dur(int(max(time.Now().Unix()-at, 1)))
		}
		pcEmit(ev, txt, nil)
	case "net.down":
		trgNetDownAt.Store(time.Now().Unix())
		pcEmit(ev, "📵 no internet connection", nil)
	}
}

func trgNetStart() {
	trgNetCb = syscall.NewCallback(func(ctx, row, typ uintptr) uintptr {
		trgNetKick()
		return 0
	})
	if r, _, _ := trgNotifyIPIf.Call(0, trgNetCb, 0, 0, uintptr(unsafe.Pointer(&trgNetH))); r != 0 {
		logf("triggers: NotifyIpInterfaceChange: %d", r)
	}
	for {
		trgNetMu.Lock()
		known := trgNetState == 1
		trgNetMu.Unlock()
		if known && !trgNetGate.on.Load() && time.Now().Unix()-lastPollOK.Load() < 120 {
			time.Sleep(time.Minute)
			continue
		}
		trgNetCheck()
		time.Sleep(trgNetEvery())
	}
}

func trgWifiStart() {
	var neg uint32
	var h, prev uintptr
	if r, _, _ := trgWlanOpen.Call(2, 0, uintptr(unsafe.Pointer(&neg)), uintptr(unsafe.Pointer(&h))); r != 0 {
		return
	}
	cb := syscall.NewCallback(func(data, ctx uintptr) uintptr {
		n := *(*trgWlanNotif)(evPtr(data))
		if n.Source != trgAcm {
			return 0
		}
		switch n.Code {
		case 10:
			d := map[string]any{}
			var c trgWlanConn
			sz := int(unsafe.Sizeof(c))
			if m := min(int(n.Size), sz); m >= 4+512+4+32 && n.Data != 0 {
				copy(unsafe.Slice((*byte)(unsafe.Pointer(&c)), sz)[:m], unsafe.Slice((*byte)(evPtr(n.Data)), m))
				if l := min(int(c.SsidLen), 32); l > 0 {
					d["ssid"] = string(c.Ssid[:l])
				}
			}
			text := "📶 Wi-Fi connected"
			if s, ok := d["ssid"].(string); ok {
				text += ": " + s
			}
			trgEmit("wifi.connect", text, d)
		case 21:
			trgEmit("wifi.disconnect", "📴 Wi-Fi disconnected", nil)
		}
		return 0
	})
	if r, _, _ := trgWlanRegNot.Call(h, trgAcm, 0, cb, 0, 0, uintptr(unsafe.Pointer(&prev))); r != 0 {
		logf("triggers: WlanRegisterNotification: %d", r)
	}
}

func trgRegString(h uintptr, name string) string {
	p, _ := syscall.UTF16PtrFromString(name)
	var buf [512]uint16
	var typ uint32
	size := uint32(len(buf) * 2)
	if r, _, _ := trgRegQuery.Call(h, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 || typ != 1 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}

var trgUninstall = []struct {
	hive uintptr
	path string
}{
	{tkHKLM, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	{tkHKLM, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
	{tkHKCU, `Software\Microsoft\Windows\CurrentVersion\Uninstall`},
}

func trgApps(keys []uintptr) map[string]string {
	out := map[string]string{}
	for ri, h := range keys {
		if h == 0 {
			continue
		}
		for i := uint32(0); ; i++ {
			var buf [256]uint16
			n := uint32(len(buf))
			r, _, _ := trgRegEnum.Call(h, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0, 0, 0)
			if r == 259 {
				break
			}
			if r != 0 {
				continue
			}
			name := syscall.UTF16ToString(buf[:n])
			p, _ := syscall.UTF16PtrFromString(name)
			var sub uintptr
			if r, _, _ := trgRegOpen.Call(h, uintptr(unsafe.Pointer(p)), 0, 0x20019, uintptr(unsafe.Pointer(&sub))); r != 0 {
				continue
			}
			if dn := trgRegString(sub, "DisplayName"); dn != "" {
				out[string(rune('0'+ri))+"/"+name] = dn
			}
			trgRegClose.Call(sub)
		}
	}
	return out
}

func trgAppLoop() {
	runtime.LockOSThread()
	ev, _, _ := trgCreateEvent.Call(0, 0, 0, 0)
	if ev == 0 {
		return
	}
	keys := make([]uintptr, len(trgUninstall))
	for i, u := range trgUninstall {
		keys[i] = tkOpenKey(u.hive, u.path, 0x20019)
	}
	arm := func() {
		for _, h := range keys {
			if h != 0 {
				trgRegNotify.Call(h, 1, 5, ev, 1)
			}
		}
	}
	arm()
	prev := trgApps(keys)
	for {
		if r, _, _ := trgWaitOne.Call(ev, 0xFFFFFFFF); r != 0 {
			return
		}
		time.Sleep(3 * time.Second)
		arm()
		cur := trgApps(keys)
		added, removed := trgDiffSet(prev, cur)
		prev = cur
		for _, n := range added {
			pcEmit("app.installed", "📦 app installed: "+n, map[string]any{"name": n})
		}
		for _, n := range removed {
			pcEmit("app.removed", "🗑 app removed: "+n, map[string]any{"name": n})
		}
	}
}

func trgRebootLoop() {
	prev := -1
	for {
		h := tkOpenKey(tkHKLM, `SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired`, 0x20019)
		cur := 0
		if h != 0 {
			cur = 1
			trgRegClose.Call(h)
		}
		if p := prev; trgChanged(&prev, cur) && p == 0 && cur == 1 {
			pcEmit("update.reboot", "🔄 Windows update needs a restart", nil)
		}
		time.Sleep(10 * time.Minute)
	}
}

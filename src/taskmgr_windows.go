//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	tkAdv = syscall.NewLazyDLL("advapi32.dll")
	tkIph = syscall.NewLazyDLL("iphlpapi.dll")
	tkShl = syscall.NewLazyDLL("shlwapi.dll")
	tkK32 = syscall.NewLazyDLL("kernel32.dll")
	tkPsa = syscall.NewLazyDLL("psapi.dll")

	tkRegOpen   = tkAdv.NewProc("RegOpenKeyExW")
	tkRegCreate = tkAdv.NewProc("RegCreateKeyExW")
	tkRegEnum   = tkAdv.NewProc("RegEnumValueW")
	tkRegQuery  = tkAdv.NewProc("RegQueryValueExW")
	tkRegSet    = tkAdv.NewProc("RegSetValueExW")
	tkRegClose  = tkAdv.NewProc("RegCloseKey")

	tkOpenSCM  = tkAdv.NewProc("OpenSCManagerW")
	tkEnumSvc  = tkAdv.NewProc("EnumServicesStatusExW")
	tkOpenSvc  = tkAdv.NewProc("OpenServiceW")
	tkQCfg     = tkAdv.NewProc("QueryServiceConfigW")
	tkQCfg2    = tkAdv.NewProc("QueryServiceConfig2W")
	tkQStatus  = tkAdv.NewProc("QueryServiceStatusEx")
	tkCtlSvc   = tkAdv.NewProc("ControlService")
	tkChgCfg   = tkAdv.NewProc("ChangeServiceConfigW")
	tkStartSvc = tkAdv.NewProc("StartServiceW")
	tkCloseSvc = tkAdv.NewProc("CloseServiceHandle")

	tkTCPTable = tkIph.NewProc("GetExtendedTcpTable")
	tkUDPTable = tkIph.NewProc("GetExtendedUdpTable")
	tkIndirect = tkShl.NewProc("SHLoadIndirectString")
	tkOpenProc = tkK32.NewProc("OpenProcess")
	tkCloseH   = tkK32.NewProc("CloseHandle")
	tkProcIOc  = tkK32.NewProc("GetProcessIoCounters")
	tkPerfInfo = tkPsa.NewProc("GetPerformanceInfo")
)

type tkEnumEntry struct {
	Name, Disp                                                           *uint16
	Type, State, Accepts, Win32Exit, SvcExit, Check, Wait, PID, SvcFlags uint32
}

var _ = [1]struct{}{}[unsafe.Sizeof(tkEnumEntry{})-tkSvcEntrySize]

type tkSvcCfg struct {
	Type, Start, ErrCtl uint32
	Bin, Group          uintptr
	Tag                 uint32
	Deps, User, Disp    uintptr
}

type tkPerfInfoT struct {
	Cb                                                           uint32
	CommitTotal, CommitLimit, CommitPeak, PhysTotal, PhysAvail   uintptr
	SystemCache, KernelTotal, KernelPaged, KernelNonpaged, PageS uintptr
	Handles, Procs, Threads                                      uint32
}

const (
	tkHKCU = 0x80000001
	tkHKLM = 0x80000002

	tkRunPath      = `Software\Microsoft\Windows\CurrentVersion\Run`
	tkRunOncePath  = `Software\Microsoft\Windows\CurrentVersion\RunOnce`
	tkRun32Path    = `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Run`
	tkApprovedPath = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\`
)

func tkHive(s string) uintptr {
	if s == "HKLM" {
		return tkHKLM
	}
	return tkHKCU
}

func tkOpenKey(hive uintptr, path string, access uint32) uintptr {
	p, _ := syscall.UTF16PtrFromString(path)
	var h uintptr
	if r, _, _ := tkRegOpen.Call(hive, uintptr(unsafe.Pointer(p)), 0, uintptr(access), uintptr(unsafe.Pointer(&h))); r != 0 {
		return 0
	}
	return h
}

type tkRegVal struct {
	Name string
	Typ  uint32
	Data []byte
}

func tkRegValues(h uintptr) []tkRegVal {
	var out []tkRegVal
	for i := 0; i < 2000; i++ {
		name := make([]uint16, 16384)
		data := make([]byte, 8192)
		for try := 0; try < 2; try++ {
			nl, dl, typ := uint32(len(name)), uint32(len(data)), uint32(0)
			r, _, _ := tkRegEnum.Call(h, uintptr(i), uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&nl)), 0,
				uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&dl)))
			if r == 234 && try == 0 {
				data = make([]byte, dl+2)
				continue
			}
			if r == 0 {
				out = append(out, tkRegVal{syscall.UTF16ToString(name[:nl]), typ, data[:dl]})
			}
			if r == 259 {
				return out
			}
			break
		}
	}
	return out
}

func tkRegStr(v tkRegVal) string {
	if v.Typ != 1 && v.Typ != 2 {
		return ""
	}
	u := make([]uint16, len(v.Data)/2)
	for i := range u {
		u[i] = uint16(v.Data[2*i]) | uint16(v.Data[2*i+1])<<8
	}
	return tkExpand(syscall.UTF16ToString(u))
}

func tkApprovedGet(hive string, kind, name string) []byte {
	h := tkOpenKey(tkHive(hive), tkApprovedPath+kind, 0x20019)
	if h == 0 {
		return nil
	}
	defer tkRegClose.Call(h)
	p, _ := syscall.UTF16PtrFromString(name)
	buf := make([]byte, 64)
	n, typ := uint32(len(buf)), uint32(0)
	if r, _, _ := tkRegQuery.Call(h, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r != 0 {
		return nil
	}
	return buf[:min(n, 64)]
}

func tkStartupScan() []tkStartup {
	var out []tkStartup
	add := func(hive, path, kind, src, approved string, ro bool) {
		h := tkOpenKey(tkHive(hive), path, 0x20019)
		if h == 0 {
			return
		}
		defer tkRegClose.Call(h)
		for _, v := range tkRegValues(h) {
			cmd := tkRegStr(v)
			if cmd == "" {
				continue
			}
			e := tkStartup{Name: v.Name, Cmd: cmd, Src: src, Hive: hive, Kind: kind, RO: ro, Enabled: true}
			if !ro {
				e.Enabled = tkDecodeApproved(tkApprovedGet(hive, approved, v.Name))
			}
			if p := tkExePath(cmd); p != "" {
				if _, err := os.Stat(p); err == nil {
					e.Path = p
				}
			}
			out = append(out, e)
		}
	}
	add("HKCU", tkRunPath, "Run", "Registry, current user", "Run", false)
	add("HKLM", tkRunPath, "Run", "Registry, all users", "Run", false)
	add("HKLM", tkRun32Path, "Run32", "Registry, all users, 32-bit", "Run32", false)
	add("HKCU", tkRunOncePath, "RunOnce", "Registry, once (current user)", "", true)
	add("HKLM", tkRunOncePath, "RunOnce", "Registry, once (all users)", "", true)
	for _, f := range []struct{ hive, dir, src string }{
		{"HKCU", filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs\Startup`), "Folder, current user"},
		{"HKLM", filepath.Join(os.Getenv("ProgramData"), `Microsoft\Windows\Start Menu\Programs\Startup`), "Folder, all users"},
	} {
		ents, _ := os.ReadDir(f.dir)
		for _, en := range ents {
			if en.IsDir() || strings.EqualFold(en.Name(), "desktop.ini") {
				continue
			}
			p := filepath.Join(f.dir, en.Name())
			out = append(out, tkStartup{Name: en.Name(), Cmd: p, Src: f.src, Hive: f.hive,
				Kind: "StartupFolder", Path: p, Enabled: tkDecodeApproved(tkApprovedGet(f.hive, "StartupFolder", en.Name()))})
		}
	}
	return append(out, tkLogonTasks()...)
}

func tkLogonTasks() []tkStartup {
	tkTaskMu.Lock()
	defer tkTaskMu.Unlock()
	if tkTaskCache != nil && time.Since(tkTaskAt) < 60*time.Second {
		return tkTaskCache
	}
	out := tkLogonTasksRead()
	if out == nil {
		out = []tkStartup{}
	}
	tkTaskCache, tkTaskAt = out, time.Now()
	return out
}

var (
	tkTaskMu    sync.Mutex
	tkTaskCache []tkStartup
	tkTaskAt    time.Time
)

func tkLogonTasksRead() []tkStartup {
	root := filepath.Join(os.Getenv("SystemRoot"), `System32\Tasks`)
	var out []tkStartup
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == "Microsoft" && filepath.Dir(p) == root {
				return filepath.SkipDir
			}
			return nil
		}
		if st, e := d.Info(); e != nil || st.Size() > 1<<20 {
			return nil
		}
		b, e := os.ReadFile(p)
		if e != nil {
			return nil
		}
		if cmd, logon, on := tkTaskParse(tkDecodeText(b)); logon {
			rel, _ := filepath.Rel(root, p)
			t := tkStartup{Name: rel, Cmd: cmd, Src: "Task Scheduler, at logon", Kind: "Task", RO: true, Enabled: on}
			if x := tkExePath(cmd); x != "" {
				if _, e := os.Stat(x); e == nil {
					t.Path = x
				}
			}
			out = append(out, t)
		}
		return nil
	})
	return out
}

func tkStartupApprove(e tkStartup, enable bool) string {
	kind := e.Kind
	name := e.Name
	if kind == "StartupFolder" {
		name = filepath.Base(e.Path)
	}
	p, _ := syscall.UTF16PtrFromString(tkApprovedPath + kind)
	var h uintptr
	if r, _, _ := tkRegCreate.Call(tkHive(e.Hive), uintptr(unsafe.Pointer(p)), 0, 0, 0, 0x2, 0, uintptr(unsafe.Pointer(&h)), 0); r != 0 {
		if r == 5 {
			return "No registry write access: admin mode is required."
		}
		return fmt.Sprintf("Could not open the registry key (code %d).", r)
	}
	defer tkRegClose.Call(h)
	n, _ := syscall.UTF16PtrFromString(name)
	d := tkEncodeApproved(enable, time.Now())
	if r, _, _ := tkRegSet.Call(h, uintptr(unsafe.Pointer(n)), 0, 3, uintptr(unsafe.Pointer(&d[0])), uintptr(len(d))); r != 0 {
		return fmt.Sprintf("Could not write the value (code %d).", r)
	}
	return ""
}

func tkSCM(access uintptr) uintptr {
	h, _, _ := tkOpenSCM.Call(0, 0, access)
	return h
}

func tkSvcList() []tkSvc {
	scm := tkSCM(0x5)
	if scm == 0 {
		return nil
	}
	defer tkCloseSvc.Call(scm)
	var out []tkSvc
	var buf []byte
	var resume uint32
	for try := 0; try < 20; try++ {
		var p uintptr
		if len(buf) > 0 {
			p = uintptr(unsafe.Pointer(&buf[0]))
		}
		var need, got uint32
		r, _, e := tkEnumSvc.Call(scm, 0, 0x30, 3, p, uintptr(len(buf)), uintptr(unsafe.Pointer(&need)),
			uintptr(unsafe.Pointer(&got)), uintptr(unsafe.Pointer(&resume)), 0)
		if len(buf) > 0 && got > 0 {
			out = append(out, tkParseSvc(buf, uint64(p), int(got))...)
		}
		if r != 0 || e != syscall.Errno(234) {
			break
		}
		buf = make([]byte, max(need, 8192))
	}
	return out
}

func tkSvcInfo(name string) tkSvcDetail {
	scm := tkSCM(1)
	if scm == 0 {
		return tkSvcDetail{}
	}
	defer tkCloseSvc.Call(scm)
	n, _ := syscall.UTF16PtrFromString(name)
	h, _, _ := tkOpenSvc.Call(scm, uintptr(unsafe.Pointer(n)), 1)
	if h == 0 {
		return tkSvcDetail{}
	}
	defer tkCloseSvc.Call(h)
	var d tkSvcDetail
	var need uint32
	tkQCfg.Call(h, 0, 0, uintptr(unsafe.Pointer(&need)))
	if need >= uint32(unsafe.Sizeof(tkSvcCfg{})) && need < 1<<16 {
		buf := make([]byte, need)
		if r, _, _ := tkQCfg.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(need), uintptr(unsafe.Pointer(&need))); r != 0 {
			d.Start, d.OK = (*tkSvcCfg)(unsafe.Pointer(&buf[0])).Start, true
		}
	}
	var dl [4]byte
	var nd uint32
	if r, _, _ := tkQCfg2.Call(h, 3, uintptr(unsafe.Pointer(&dl[0])), 4, uintptr(unsafe.Pointer(&nd))); r != 0 {
		d.Delayed = dl[0] != 0
	}
	need = 0
	tkQCfg2.Call(h, 1, 0, 0, uintptr(unsafe.Pointer(&need)))
	if need >= uint32(tkPtr) && need < 1<<16 {
		buf := make([]byte, need)
		if r, _, _ := tkQCfg2.Call(h, 1, uintptr(unsafe.Pointer(&buf[0])), uintptr(need), uintptr(unsafe.Pointer(&need))); r != 0 {
			base := uint64(uintptr(unsafe.Pointer(&buf[0])))
			if p := tkPtrAt(buf, 0); p >= base && p < base+uint64(len(buf)) {
				d.Desc = tkU16At(buf, int(p-base))
			}
		}
	}
	if strings.HasPrefix(d.Desc, "@") {
		src, _ := syscall.UTF16PtrFromString(d.Desc)
		var out [512]uint16
		if r, _, _ := tkIndirect.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)), 0); r == 0 {
			d.Desc = syscall.UTF16ToString(out[:])
		} else {
			d.Desc = ""
		}
	}
	return d
}

func tkSvcState(h uintptr) uint32 {
	var b [36]byte
	var need uint32
	if r, _, _ := tkQStatus.Call(h, 0, uintptr(unsafe.Pointer(&b[0])), 36, uintptr(unsafe.Pointer(&need))); r == 0 {
		return 0
	}
	return uint32(b[4]) | uint32(b[5])<<8
}

func tkErrno(e error) syscall.Errno {
	n, _ := e.(syscall.Errno)
	return n
}

func tkSvcErr(e syscall.Errno) string {
	switch e {
	case 5:
		return "no access: admin mode is required"
	case 1051:
		return "other running services depend on it; stop them first"
	case 1053:
		return "the service did not respond in time"
	case 1056:
		return "already running"
	case 1058:
		return "the service is disabled (startup type \"Disabled\")"
	case 1060:
		return "no such service"
	case 1062:
		return "already stopped"
	}
	return fmt.Sprintf("Windows error %d", uint32(e))
}

func tkSvcWait(h uintptr, want uint32, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		if tkSvcState(h) == want {
			return true
		}
	}
	return tkSvcState(h) == want
}

func tkSvcAct(name, act string) string {
	scm := tkSCM(1)
	if scm == 0 {
		return "❌ no access to the service manager"
	}
	defer tkCloseSvc.Call(scm)
	n, _ := syscall.UTF16PtrFromString(name)
	h, _, e := tkOpenSvc.Call(scm, uintptr(unsafe.Pointer(n)), 0x34)
	if h == 0 {
		return "❌ " + tkSvcErr(tkErrno(e))
	}
	defer tkCloseSvc.Call(h)
	stop := func() string {
		var st [7]uint32
		if r, _, e := tkCtlSvc.Call(h, 1, uintptr(unsafe.Pointer(&st[0]))); r == 0 {
			return "❌ " + tkSvcErr(tkErrno(e))
		}
		if !tkSvcWait(h, 1, 20*time.Second) {
			return "⏳ stopping is taking longer than usual"
		}
		return ""
	}
	start := func() string {
		if r, _, e := tkStartSvc.Call(h, 0, 0); r == 0 {
			return "❌ " + tkSvcErr(tkErrno(e))
		}
		if !tkSvcWait(h, 4, 10*time.Second) {
			return "⏳ starting is taking longer than usual"
		}
		return ""
	}
	switch act {
	case "s":
		if m := start(); m != "" {
			return m
		}
		return "✅ started"
	case "x":
		if m := stop(); m != "" {
			return m
		}
		return "✅ stopped"
	}
	if m := stop(); m != "" {
		return m
	}
	if m := start(); m != "" {
		return m
	}
	return "✅ restarted"
}

func tkSvcSetStart(name string, start uint32) string {
	scm := tkSCM(1)
	if scm == 0 {
		return "no access to the service manager"
	}
	defer tkCloseSvc.Call(scm)
	n, _ := syscall.UTF16PtrFromString(name)
	h, _, e := tkOpenSvc.Call(scm, uintptr(unsafe.Pointer(n)), 0x2)
	if h == 0 {
		return tkSvcErr(tkErrno(e))
	}
	defer tkCloseSvc.Call(h)
	const noChange = 0xFFFFFFFF
	if r, _, e := tkChgCfg.Call(h, noChange, uintptr(start), noChange, 0, 0, 0, 0, 0, 0, 0); r == 0 {
		return tkSvcErr(tkErrno(e))
	}
	return ""
}

func tkTable(proc *syscall.LazyProc, af, class uintptr) []byte {
	var size uint32
	for try := 0; try < 5; try++ {
		var buf []byte
		var p uintptr
		if size > 0 {
			buf = make([]byte, size+4096)
			size = uint32(len(buf))
			p = uintptr(unsafe.Pointer(&buf[0]))
		}
		r, _, _ := proc.Call(p, uintptr(unsafe.Pointer(&size)), 0, af, class, 0)
		switch r {
		case 0:
			if buf != nil {
				return buf[:size]
			}
			return nil
		case 122:
		default:
			return nil
		}
	}
	return nil
}

func tkNetTables() (tcp, udp []tkConn) {
	tcp = append(tkParseTCP(tkTable(tkTCPTable, 2, 5), false), tkParseTCP(tkTable(tkTCPTable, 23, 5), true)...)
	udp = append(tkParseUDP(tkTable(tkUDPTable, 2, 1), false), tkParseUDP(tkTable(tkUDPTable, 23, 1), true)...)
	return
}

func tkProcIO(pid int) (r, w uint64, ok bool) {
	h, _, _ := tkOpenProc.Call(0x1000, 0, uintptr(pid))
	if h == 0 {
		return 0, 0, false
	}
	defer tkCloseH.Call(h)
	var c [6]uint64
	if x, _, _ := tkProcIOc.Call(h, uintptr(unsafe.Pointer(&c[0]))); x == 0 {
		return 0, 0, false
	}
	return c[3], c[4], true
}

func tkSysCounts() (procs, threads, handles int) {
	var pi tkPerfInfoT
	pi.Cb = uint32(unsafe.Sizeof(pi))
	if r, _, _ := tkPerfInfo.Call(uintptr(unsafe.Pointer(&pi)), uintptr(pi.Cb)); r == 0 {
		return 0, 0, 0
	}
	return int(pi.Procs), int(pi.Threads), int(pi.Handles)
}

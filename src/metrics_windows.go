//go:build windows

package main

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	psapi    = syscall.NewLazyDLL("psapi.dll")

	procGlobalMemoryStatusEx     = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetDiskFreeSpaceExW      = kernel32.NewProc("GetDiskFreeSpaceExW")
	procGetSystemTimes           = kernel32.NewProc("GetSystemTimes")
	procGetTickCount64           = kernel32.NewProc("GetTickCount64")
	procGetSystemPowerStatus     = kernel32.NewProc("GetSystemPowerStatus")
	procCreateToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW          = kernel32.NewProc("Process32FirstW")
	procProcess32NextW           = kernel32.NewProc("Process32NextW")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
	procCloseHandle              = kernel32.NewProc("CloseHandle")
	procTerminateProcess         = kernel32.NewProc("TerminateProcess")
	procGetProcessMemoryInfo     = psapi.NewProc("GetProcessMemoryInfo")
)

const (
	th32csSnapProcess               = 0x00000002
	processTerminate                = 0x0001
	processQueryLimitedInfo         = 0x1000
	invalidHandle           uintptr = ^uintptr(0)
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

type processEntry32 struct {
	Size            uint32
	Usage           uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

type processMemoryCounters struct {
	Cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

func filetimeToU64(ft syscall.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

var cpuPrev struct {
	sync.Mutex
	idle, total uint64
	ok          bool
}

func cpuPercent() float64 {
	read := func() (idle, busy uint64, ok bool) {
		var i, k, u syscall.Filetime
		r, _, _ := procGetSystemTimes.Call(
			uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u)))
		if r == 0 {
			return 0, 0, false
		}
		idle = filetimeToU64(i)
		busy = filetimeToU64(k) + filetimeToU64(u)
		return idle, busy, true
	}
	cpuPrev.Lock()
	i1, t1, ok := read()
	i0, t0, had := cpuPrev.idle, cpuPrev.total, cpuPrev.ok
	if ok {
		cpuPrev.idle, cpuPrev.total, cpuPrev.ok = i1, t1, true
	}
	cpuPrev.Unlock()
	if !ok {
		return 0
	}
	if !had {
		return 0
	}
	total := t1 - t0
	idle := i1 - i0
	if total == 0 {
		return 0
	}
	busy := float64(total-idle) / float64(total) * 100
	if busy < 0 {
		busy = 0
	} else if busy > 100 {
		busy = 100
	}
	return busy
}

func mxSystemRoot() string {
	d := os.Getenv("SystemDrive")
	if len(d) != 2 || d[1] != ':' {
		d = "C:"
	}
	return d + `\`
}

func readSnapshot() SysSnapshot {
	s := SysSnapshot{BatPercent: -1}

	var mem memoryStatusEx
	mem.Length = uint32(unsafe.Sizeof(mem))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&mem))); r != 0 {
		s.MemTotal = mem.TotalPhys
		s.MemUsed = mem.TotalPhys - mem.AvailPhys
	}

	root, _ := syscall.UTF16PtrFromString(mxSystemRoot())
	var free, total, totalFree uint64
	if r, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(root)),
		uintptr(unsafe.Pointer(&free)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree))); r != 0 {
		s.DiskTotal = total
		s.DiskUsed = total - totalFree
	}

	if r, _, _ := procGetTickCount64.Call(); r != 0 {
		s.UptimeSec = uint64(r) / 1000
	}

	var ps systemPowerStatus
	if r, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&ps))); r != 0 {
		if ps.BatteryLifePercent != 255 {
			s.BatPercent = int(ps.BatteryLifePercent)
			s.BatCharging = ps.ACLineStatus == 1
		}
	}

	s.CPUPercent = cpuPercent()
	return s
}

func procWorkingSet(pid uint32) uint64 {
	h, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(pid))
	if h == 0 {
		return 0
	}
	defer procCloseHandle.Call(h)
	var pmc processMemoryCounters
	pmc.Cb = uint32(unsafe.Sizeof(pmc))
	if r, _, _ := procGetProcessMemoryInfo.Call(h, uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.Cb)); r == 0 {
		return 0
	}
	return uint64(pmc.WorkingSetSize)
}

func snapshotProcesses() []ProcInfo {
	snap, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == 0 || snap == invalidHandle {
		return nil
	}
	defer procCloseHandle.Call(snap)
	var pe processEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	var out []ProcInfo
	r, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	for r != 0 {
		name := syscall.UTF16ToString(pe.ExeFile[:])
		out = append(out, ProcInfo{PID: int(pe.ProcessID), Name: name})
		r, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	}
	return out
}

func listProcs() []ProcInfo {
	procs := snapshotProcesses()
	for i := range procs {
		procs[i].MemBytes = procWorkingSet(uint32(procs[i].PID))
	}
	sort.SliceStable(procs, func(a, b int) bool { return procs[a].MemBytes > procs[b].MemBytes })
	return procs
}

func terminatePID(pid uint32) bool {
	if pid == 0 || pid == 4 || pid == uint32(syscall.Getpid()) {
		return false
	}
	h, _, _ := procOpenProcess.Call(processTerminate, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer procCloseHandle.Call(h)
	r, _, _ := procTerminateProcess.Call(h, 1)
	return r != 0
}

func killProc(arg string) string {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "specify a PID or process name"
	}
	match, refused := prMatch(snapshotProcesses(), arg)
	if len(match) == 0 {
		if len(refused) > 0 {
			return "🛡 protected process, not ending it: " + refused[0].Name
		}
		return "process not found: " + arg
	}
	var killed []string
	for _, p := range match {
		if terminatePID(uint32(p.PID)) {
			killed = append(killed, strconv.Itoa(p.PID)+" "+p.Name)
		}
	}
	if len(killed) == 0 {
		return "could not end " + arg + " (no permission)"
	}
	if _, err := strconv.Atoi(arg); err == nil {
		return "ended PID " + arg
	}
	return "ended:\n" + strings.Join(killed, "\n")
}

//go:build windows

package main

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	mxNtdll    = syscall.NewLazyDLL("ntdll.dll")
	mxPowrprof = syscall.NewLazyDLL("powrprof.dll")
	mxPdh      = syscall.NewLazyDLL("pdh.dll")

	mxNtQuerySysInfo = mxNtdll.NewProc("NtQuerySystemInformation")
	mxCallNtPower    = mxPowrprof.NewProc("CallNtPowerInformation")
	mxGetPerfInfo    = psapi.NewProc("GetPerformanceInfo")
	mxGetLogDrives   = kernel32.NewProc("GetLogicalDrives")
	mxGetDriveType   = kernel32.NewProc("GetDriveTypeW")

	mxPdhOpen    = mxPdh.NewProc("PdhOpenQueryW")
	mxPdhAdd     = mxPdh.NewProc("PdhAddEnglishCounterW")
	mxPdhCollect = mxPdh.NewProc("PdhCollectQueryData")
	mxPdhArray   = mxPdh.NewProc("PdhGetFormattedCounterArrayW")
)

type mxSPPI struct {
	Idle, Kernel, User, Dpc, Interrupt int64
	InterruptCount                     uint32
}

type mxPPI struct{ Number, MaxMhz, CurrentMhz, MhzLimit, MaxIdle, CurIdle uint32 }

type mxPerfInfo struct {
	Cb                                       uint32
	CommitTotal, CommitLimit, CommitPeak     uintptr
	PhysTotal, PhysAvail, SystemCache        uintptr
	KernelTotal, KernelPaged, KernelNonpaged uintptr
	PageSize                                 uintptr
	HandleCount, ProcessCount, ThreadCount   uint32
}

type mxPdhItem struct {
	Name   *uint16
	Status uint32
	_      uint32
	Value  float64
}

var (
	_ = [1]struct{}{}[unsafe.Sizeof(mxSPPI{})-48]
	_ = [1]struct{}{}[unsafe.Sizeof(mxPPI{})-24]
	_ = [1]struct{}{}[unsafe.Sizeof(mxPerfInfo{})-104]
	_ = [1]struct{}{}[unsafe.Sizeof(mxPdhItem{})-24]
)

const (
	mxPdhFmtDouble = 0x200
	mxPdhMoreData  = 0x800007D2
	mxVolRefresh   = 30 * time.Second
)

var mx struct {
	sync.Mutex
	cores   []mxCoreTimes
	vols    []string
	volsAt  time.Time
	pdhInit bool
	query   uintptr
	hGPU    uintptr
	hVRAM   uintptr
	hRead   uintptr
	hWrite  uintptr
	coreBuf []mxSPPI
	pdhBuf  []uint64
}

func extMetrics(dst []Metric) []Metric {
	mx.Lock()
	defer mx.Unlock()
	dst = mxCores(dst)
	dst = mxMhz(dst)
	dst = mxPerf(dst)
	dst = mxDisks(dst)
	if rx, tx, ok := netRates(); ok {
		dst = append(dst, Metric{"net.rx", "B/s", rx}, Metric{"net.tx", "B/s", tx})
	}
	return mxPdhMetrics(dst)
}

func mxCores(dst []Metric) []Metric {
	if mx.coreBuf == nil {
		mx.coreBuf = make([]mxSPPI, 512)
	}
	buf := mx.coreBuf
	var ret uint32
	if r, _, _ := mxNtQuerySysInfo.Call(8, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf[0])*uintptr(len(buf)), uintptr(unsafe.Pointer(&ret))); r != 0 {
		return dst
	}
	n := int(ret) / int(unsafe.Sizeof(buf[0]))
	cur := make([]mxCoreTimes, n)
	for i := range cur {
		cur[i] = mxCoreTimes{uint64(buf[i].Idle), uint64(buf[i].Kernel), uint64(buf[i].User)}
	}
	if len(mx.cores) == n {
		for i := range cur {
			if v, ok := mxCoreBusy(mx.cores[i], cur[i]); ok {
				dst = append(dst, Metric{fmt.Sprintf("cpu.core.%d", i), "%", v})
			}
		}
	}
	mx.cores = cur
	return dst
}

func mxMhz(dst []Metric) []Metric {
	n := len(mx.cores)
	if n == 0 {
		n = runtime.NumCPU()
	}
	buf := make([]mxPPI, n)
	if r, _, _ := mxCallNtPower.Call(11, 0, 0, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf[0])*uintptr(n)); r != 0 {
		return dst
	}
	var sum, max float64
	for _, p := range buf {
		sum += float64(p.CurrentMhz)
		max = math.Max(max, float64(p.MaxMhz))
	}
	return append(dst, Metric{"cpu.mhz", "MHz", sum / float64(n)}, Metric{"cpu.mhz.max", "MHz", max})
}

func mxPerf(dst []Metric) []Metric {
	pi := mxPerfInfo{Cb: uint32(unsafe.Sizeof(mxPerfInfo{}))}
	if r, _, _ := mxGetPerfInfo.Call(uintptr(unsafe.Pointer(&pi)), uintptr(pi.Cb)); r == 0 {
		return dst
	}
	pg := float64(pi.PageSize)
	return append(dst,
		Metric{"mem.commit", "B", float64(pi.CommitTotal) * pg},
		Metric{"mem.commit.limit", "B", float64(pi.CommitLimit) * pg},
		Metric{"mem.cache", "B", float64(pi.SystemCache) * pg},
		Metric{"sys.handles", "", float64(pi.HandleCount)},
		Metric{"sys.threads", "", float64(pi.ThreadCount)},
		Metric{"sys.procs", "", float64(pi.ProcessCount)})
}

func mxDiskSizes(root string) (free, total uint64, ok bool) {
	p, _ := syscall.UTF16PtrFromString(root)
	var avail uint64
	r, _, _ := procGetDiskFreeSpaceExW.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free)))
	return free, total, r != 0 && total > 0
}

func mxDisks(dst []Metric) []Metric {
	if time.Since(mx.volsAt) > mxVolRefresh {
		mx.vols, mx.volsAt = nil, time.Now()
		mask, _, _ := mxGetLogDrives.Call()
		for i := 0; i < 26; i++ {
			if mask&(1<<uint(i)) == 0 {
				continue
			}
			root := string(rune('A'+i)) + `:\`
			p, _ := syscall.UTF16PtrFromString(root)
			if t, _, _ := mxGetDriveType.Call(uintptr(unsafe.Pointer(p))); t == 3 || t == 2 {
				if _, _, ok := mxDiskSizes(root); ok {
					mx.vols = append(mx.vols, root)
				}
			}
		}
	}
	for _, root := range mx.vols {
		free, total, ok := mxDiskSizes(root)
		if !ok {
			continue
		}
		l := root[:1]
		dst = append(dst,
			Metric{"disk." + l + ".used%", "%", float64(total-free) / float64(total) * 100},
			Metric{"disk." + l + ".free", "B", float64(free)},
			Metric{"disk." + l + ".total", "B", float64(total)})
	}
	return dst
}

func mxAddCounter(q uintptr, path string) uintptr {
	p, _ := syscall.UTF16PtrFromString(path)
	var h uintptr
	if r, _, _ := mxPdhAdd.Call(q, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&h))); r != 0 {
		return 0
	}
	return h
}

func mxPdhSum(h uintptr) (float64, bool) {
	for try := 0; try < 3; try++ {
		var size, cnt uint32
		r, _, _ := mxPdhArray.Call(h, mxPdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&cnt)), 0)
		if uint32(r) != mxPdhMoreData {
			return 0, false
		}
		if need := int(size/8 + 1); len(mx.pdhBuf) < need {
			mx.pdhBuf = make([]uint64, need)
		}
		buf := mx.pdhBuf
		r, _, _ = mxPdhArray.Call(h, mxPdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&cnt)), uintptr(unsafe.Pointer(&buf[0])))
		if uint32(r) == mxPdhMoreData {
			continue
		}
		if r != 0 || cnt == 0 {
			return 0, false
		}
		var sum float64
		for _, it := range unsafe.Slice((*mxPdhItem)(unsafe.Pointer(&buf[0])), cnt) {
			if it.Status == 0 || it.Status == 1 {
				sum += it.Value
			}
		}
		return sum, true
	}
	return 0, false
}

func mxPdhMetrics(dst []Metric) []Metric {
	if !mx.pdhInit {
		mx.pdhInit = true
		if mxPdh.Load() != nil {
			return dst
		}
		var q uintptr
		if r, _, _ := mxPdhOpen.Call(0, 0, uintptr(unsafe.Pointer(&q))); r != 0 {
			return dst
		}
		mx.query = q
		mx.hGPU = mxAddCounter(q, `\GPU Engine(*engtype_3D)\Utilization Percentage`)
		mx.hVRAM = mxAddCounter(q, `\GPU Adapter Memory(*)\Dedicated Usage`)
		mx.hRead = mxAddCounter(q, `\PhysicalDisk(_Total)\Disk Read Bytes/sec`)
		mx.hWrite = mxAddCounter(q, `\PhysicalDisk(_Total)\Disk Write Bytes/sec`)
	}
	if mx.query == 0 {
		return dst
	}
	if r, _, _ := mxPdhCollect.Call(mx.query); r != 0 {
		return dst
	}
	if mx.hGPU != 0 {
		if v, ok := mxPdhSum(mx.hGPU); ok {
			dst = append(dst, Metric{"gpu.util", "%", math.Min(v, 100)})
		}
	}
	for _, c := range []struct {
		h    uintptr
		k, u string
	}{{mx.hVRAM, "gpu.vram", "B"}, {mx.hRead, "disk.io.read", "B/s"}, {mx.hWrite, "disk.io.write", "B/s"}} {
		if c.h == 0 {
			continue
		}
		if v, ok := mxPdhSum(c.h); ok {
			dst = append(dst, Metric{c.k, c.u, v})
		}
	}
	return dst
}

func fsDrives() []fsDrive {
	var out []fsDrive
	mask, _, _ := mxGetLogDrives.Call()
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		p, _ := syscall.UTF16PtrFromString(root)
		if t, _, _ := mxGetDriveType.Call(uintptr(unsafe.Pointer(p))); t == 3 || t == 2 {
			if free, total, ok := mxDiskSizes(root); ok {
				out = append(out, fsDrive{root, free, total, t == 2})
			}
		}
	}
	return out
}

func fsDriveOf(path string) (fsDrive, bool) {
	root := filepath.VolumeName(path) + `\`
	free, total, ok := mxDiskSizes(root)
	return fsDrive{Root: root, Free: free, Total: total}, ok
}

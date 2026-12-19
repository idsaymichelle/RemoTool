//go:build windows

package main

import (
	"os/exec"
	"sync"
	"time"
	"unsafe"
)

func stPrep(c *exec.Cmd) {
	hideCmd(c)
	c.SysProcAttr.CreationFlags |= 0x00004000
}

func stCPUTime(pid int) (time.Duration, bool) {
	h, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(pid))
	if h == 0 {
		return 0, false
	}
	defer procCloseHandle.Call(h)
	var c, e, k, u struct{ lo, hi uint32 }
	if r, _, _ := sxGetProcessTimes.Call(h, uintptr(unsafe.Pointer(&c)), uintptr(unsafe.Pointer(&e)),
		uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u))); r == 0 {
		return 0, false
	}
	t := func(f struct{ lo, hi uint32 }) uint64 { return uint64(f.hi)<<32 | uint64(f.lo) }
	return time.Duration(t(k)+t(u)) * 100, true
}

var (
	stJobOnce sync.Once
	stJob     uintptr
	hjSetInfo = kernel32.NewProc("SetInformationJobObject")
)

type stJobBasic struct {
	PerProcessUserTimeLimit, PerJobUserTimeLimit int64
	LimitFlags                                   uint32
	MinWS, MaxWS                                 uintptr
	ActiveProcessLimit                           uint32
	Affinity                                     uintptr
	PriorityClass, SchedulingClass               uint32
}

type stJobExt struct {
	Basic                                 stJobBasic
	IO                                    [6]uint64
	ProcMem, JobMem, PeakProcMem, PeakJob uintptr
}

func stAttach(pid int) bool {
	stJobOnce.Do(func() {
		h := jobNew()
		if h == 0 {
			return
		}
		var info stJobExt
		info.Basic.LimitFlags = 0x2000
		if r, _, _ := hjSetInfo.Call(h, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); r == 0 {
			jobClose(h)
			return
		}
		stJob = h
	})
	return stJob != 0 && jobAdd(stJob, pid)
}

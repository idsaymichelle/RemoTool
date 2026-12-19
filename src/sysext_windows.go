//go:build windows

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	sxIphlpapi = syscall.NewLazyDLL("iphlpapi.dll")
	sxShell32  = syscall.NewLazyDLL("shell32.dll")

	sxGetIfTable2       = sxIphlpapi.NewProc("GetIfTable2")
	sxFreeMibTable      = sxIphlpapi.NewProc("FreeMibTable")
	sxSHFileOperationW  = sxShell32.NewProc("SHFileOperationW")
	sxGetProcessTimes   = kernel32.NewProc("GetProcessTimes")
	sxIfOperStatusUp    = uint32(1)
	sxIfTable2RowsStart = uintptr(8)
)

type sxIfRow2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGuid               evGUID
	Alias                       [257]uint16
	Description                 [257]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [32]uint8
	PermanentPhysicalAddress    [32]uint8
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags uint8
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGuid                 evGUID
	ConnectionType              uint32
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}

var (
	_ = [1]struct{}{}[unsafe.Sizeof(sxIfRow2{})-1352]
	_ = [1]struct{}{}[unsafe.Offsetof(sxIfRow2{}.Type)-1128]
	_ = [1]struct{}{}[unsafe.Offsetof(sxIfRow2{}.OperStatus)-1156]
	_ = [1]struct{}{}[unsafe.Offsetof(sxIfRow2{}.InOctets)-1208]
	_ = [1]struct{}{}[unsafe.Offsetof(sxIfRow2{}.OutOctets)-1280]
)

func sxIfTotals() (rx, tx uint64, ok bool) {
	var tbl *uint32
	if r, _, _ := sxGetIfTable2.Call(uintptr(unsafe.Pointer(&tbl))); r != 0 || tbl == nil {
		return 0, 0, false
	}
	defer sxFreeMibTable.Call(uintptr(unsafe.Pointer(tbl)))
	rows := unsafe.Slice((*sxIfRow2)(unsafe.Add(unsafe.Pointer(tbl), sxIfTable2RowsStart)), int(*tbl))
	for i := range rows {
		if !sxHardwareIf(rows[i].InterfaceAndOperStatusFlags, rows[i].Type) || rows[i].OperStatus != sxIfOperStatusUp {
			continue
		}
		rx += rows[i].InOctets
		tx += rows[i].OutOctets
	}
	return rx, tx, true
}

var sxNet struct {
	sync.Mutex
	rx, tx uint64
	t      time.Time
}

func netRates() (rxBps, txBps float64, ok bool) {
	sxNet.Lock()
	defer sxNet.Unlock()
	rx, tx, ok := sxIfTotals()
	if sxNet.t.IsZero() {
		if ok {
			sxNet.rx, sxNet.tx, sxNet.t = rx, tx, time.Now()
		}
		return 0, 0, false
	}
	now := time.Now()
	dt := now.Sub(sxNet.t).Seconds()
	good := ok && dt > 0 && rx >= sxNet.rx && tx >= sxNet.tx
	if ok {
		prevRx, prevTx := sxNet.rx, sxNet.tx
		sxNet.rx, sxNet.tx, sxNet.t = rx, tx, now
		if good {
			return float64(rx-prevRx) / dt, float64(tx-prevTx) / dt, true
		}
	}
	return 0, 0, false
}

func sxCPUTimes() (map[int]uint64, map[int]string) {
	times, names := map[int]uint64{}, map[int]string{}
	for _, p := range snapshotProcesses() {
		if p.PID == 0 {
			continue
		}
		h, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(p.PID))
		if h == 0 {
			continue
		}
		var c, e, k, u syscall.Filetime
		r, _, _ := sxGetProcessTimes.Call(h, uintptr(unsafe.Pointer(&c)), uintptr(unsafe.Pointer(&e)),
			uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u)))
		procCloseHandle.Call(h)
		if r != 0 {
			times[p.PID] = filetimeToU64(k) + filetimeToU64(u)
			names[p.PID] = p.Name
		}
	}
	return times, names
}

func topCPU(n int) []struct {
	PID  int
	Name string
	CPU  float64
} {
	t0, _ := sxCPUTimes()
	start := time.Now()
	time.Sleep(time.Second)
	t1, names := sxCPUTimes()
	wall := time.Since(start).Seconds() * 1e7 * float64(runtime.NumCPU())
	var out []struct {
		PID  int
		Name string
		CPU  float64
	}
	for pid, v := range t1 {
		if p, seen := t0[pid]; seen && v >= p {
			out = append(out, struct {
				PID  int
				Name string
				CPU  float64
			}{pid, names[pid], float64(v-p) / wall * 100})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CPU > out[j].CPU })
	if n >= 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

type sxShFileOp struct {
	Hwnd                 uintptr
	Func                 uint32
	From, To             *uint16
	Flags                uint16
	AnyOperationsAborted int32
	NameMappings         uintptr
	ProgressTitle        *uint16
}

var _ = [1]struct{}{}[unsafe.Sizeof(sxShFileOp{})-56]
var _ = [1]struct{}{}[unsafe.Offsetof(sxShFileOp{}.Flags)-32]
var _ = [1]struct{}{}[unsafe.Offsetof(sxShFileOp{}.AnyOperationsAborted)-36]

var (
	sxGetDriveType = kernel32.NewProc("GetDriveTypeW")
	sxVolName      = kernel32.NewProc("GetVolumeNameForVolumeMountPointW")
)

func sxBinSettings(root string) (nuke bool, maxMB uint32, haveMax bool) {
	r, _ := syscall.UTF16PtrFromString(root)
	var vn [64]uint16
	if ok, _, _ := sxVolName.Call(uintptr(unsafe.Pointer(r)), uintptr(unsafe.Pointer(&vn[0])), uintptr(len(vn))); ok == 0 {
		return false, 0, false
	}
	n := syscall.UTF16ToString(vn[:])
	i, j := strings.IndexByte(n, '{'), strings.IndexByte(n, '}')
	if i < 0 || j < i {
		return false, 0, false
	}
	var k syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, syscall.StringToUTF16Ptr(`Software\Microsoft\Windows\CurrentVersion\Explorer\BitBucket\Volume\`+n[i:j+1]), 0, syscall.KEY_READ, &k) != nil {
		return false, 0, false
	}
	defer syscall.RegCloseKey(k)
	dword := func(name string) (uint32, bool) {
		var typ, v, sz uint32 = 0, 0, 4
		if syscall.RegQueryValueEx(k, syscall.StringToUTF16Ptr(name), nil, &typ, (*byte)(unsafe.Pointer(&v)), &sz) != nil || typ != 4 {
			return 0, false
		}
		return v, true
	}
	if v, ok := dword("NukeOnDelete"); ok && v != 0 {
		nuke = true
	}
	maxMB, haveMax = dword("MaxCapacity")
	return
}

func sxRecycleCheck(abs string) error {
	vol := filepath.VolumeName(abs)
	if len(vol) != 2 || vol[1] != ':' {
		return errors.New("Recycle Bin: a network path would be deleted permanently, refused")
	}
	root, _ := syscall.UTF16PtrFromString(vol + `\`)
	if t, _, _ := sxGetDriveType.Call(uintptr(unsafe.Pointer(root))); t != 3 {
		return errors.New("Recycle Bin: this drive has none (removable or network), the file would be deleted permanently, refused")
	}
	nuke, maxMB, have := sxBinSettings(vol + `\`)
	if nuke {
		return errors.New("Recycle Bin: it is turned off on this drive, the file would be deleted permanently, refused")
	}
	if _, total, ok := mxDiskSizes(vol + `\`); ok && sxTreeExceeds(abs, sxEffLimit(total, maxMB, have)) {
		return errors.New("Recycle Bin: the file is too large for its limit, Windows would delete it permanently, refused")
	}
	return nil
}

func recycle(path string) error {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return errors.New("Recycle Bin: only 64-bit is supported")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if strings.ContainsAny(abs, "*?") {
		return errors.New("Recycle Bin: wildcard characters in the path")
	}
	if err := sxRecycleCheck(abs); err != nil {
		return err
	}
	from, err := syscall.UTF16FromString(abs)
	if err != nil {
		return err
	}
	from = append(from, 0)
	op := sxShFileOp{Func: 3, From: &from[0], Flags: 0x40 | 0x10 | 0x4 | 0x400 | 0x4000}
	res := make(chan uintptr, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		r, _, _ := sxSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
		res <- r
	}()
	select {
	case r := <-res:
		if r != 0 {
			return fmt.Errorf("Recycle Bin: SHFileOperation code 0x%X", r)
		}
	case <-time.After(2 * time.Minute):
		return errors.New("Recycle Bin: a confirmation dialog opened on the PC, no answer received")
	}
	if op.AnyOperationsAborted != 0 {
		return errors.New("Recycle Bin: operation aborted")
	}
	return nil
}

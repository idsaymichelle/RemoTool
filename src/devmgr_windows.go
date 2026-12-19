//go:build windows

package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

var (
	dmGetDevProp  = dvSetup.NewProc("SetupDiGetDevicePropertyW")
	dmLocate      = dvCfgMgr.NewProc("CM_Locate_DevNodeW")
	dmEnableNode  = dvCfgMgr.NewProc("CM_Enable_DevNode")
	dmDisableNode = dvCfgMgr.NewProc("CM_Disable_DevNode")
	dmReenum      = dvCfgMgr.NewProc("CM_Reenumerate_DevNode")
)

type dmPropKey struct {
	G   volGUID
	PID uint32
}

var dmDrvGUID = volGUID{0xA8B865DD, 0x2E3D, 0x4094, [8]byte{0xAD, 0x97, 0xE5, 0x93, 0xA7, 0x0C, 0x75, 0xD6}}

var (
	dmKeyDate     = dmPropKey{dmDrvGUID, 2}
	dmKeyVersion  = dmPropKey{dmDrvGUID, 3}
	dmKeyProvider = dmPropKey{dmDrvGUID, 9}
)

func dmPropStr(set uintptr, di *dvInfoData, k *dmPropKey) string {
	var buf [256]uint16
	var typ, need uint32
	if r, _, _ := dmGetDevProp.Call(set, uintptr(unsafe.Pointer(di)), uintptr(unsafe.Pointer(k)),
		uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&need)), 0); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}

func dmPropDate(set uintptr, di *dvInfoData) string {
	var ft syscall.Filetime
	var typ, need uint32
	if r, _, _ := dmGetDevProp.Call(set, uintptr(unsafe.Pointer(di)), uintptr(unsafe.Pointer(&dmKeyDate)),
		uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&ft)), 8, uintptr(unsafe.Pointer(&need)), 0); r == 0 {
		return ""
	}
	return time.Unix(0, ft.Nanoseconds()).UTC().Format("02.01.2006")
}

func dmWalk(flags uintptr, f func(set uintptr, di *dvInfoData, id string)) {
	set, _, _ := dvGetClass.Call(0, 0, 0, flags)
	if set == ^uintptr(0) || set == 0 {
		return
	}
	defer dvDestroy.Call(set)
	var idb [512]uint16
	for i := 0; ; i++ {
		di := dvInfoData{Size: uint32(unsafe.Sizeof(dvInfoData{}))}
		if r, _, _ := dvEnumInfo.Call(set, uintptr(i), uintptr(unsafe.Pointer(&di))); r == 0 {
			break
		}
		if r, _, _ := dvGetInstID.Call(set, uintptr(unsafe.Pointer(&di)), uintptr(unsafe.Pointer(&idb[0])), uintptr(len(idb)), 0); r == 0 {
			continue
		}
		f(set, &di, syscall.UTF16ToString(idb[:]))
	}
}

func dmEnumerate(includeHidden bool) []dmDev {
	flags := uintptr(0x4)
	if !includeHidden {
		flags |= 0x2
	}
	var res []dmDev
	dmWalk(flags, func(set uintptr, di *dvInfoData, id string) {
		var st, prob uint32
		cr, _, _ := dvDevStatus.Call(uintptr(unsafe.Pointer(&st)), uintptr(unsafe.Pointer(&prob)), uintptr(di.DevInst), 0)
		d := dmDev{ID: id, Present: cr == 0, Class: dvProp(set, di, 7)}
		d.Name = dvProp(set, di, 0x0C)
		if d.Name == "" {
			d.Name = dvProp(set, di, 0)
		}
		if d.Name == "" {
			d.Name = id
		}
		if d.Present {
			d.Started, d.Problem = st&0x8 != 0, prob
		}
		d.Provider = dmPropStr(set, di, &dmKeyProvider)
		d.Version = dmPropStr(set, di, &dmKeyVersion)
		d.Date = dmPropDate(set, di)
		res = append(res, d)
	})
	return res
}

func dmCRText(cr uintptr) string {
	if cr == 0x33 {
		return "no rights: admin mode is required"
	}
	return fmt.Sprintf("cfgmgr32 code 0x%X", cr)
}

func dmNode(id string) (uint32, error) {
	p, err := syscall.UTF16PtrFromString(id)
	if err != nil {
		return 0, err
	}
	var inst uint32
	if cr, _, _ := dmLocate.Call(uintptr(unsafe.Pointer(&inst)), uintptr(unsafe.Pointer(p)), 0); cr != 0 {
		return 0, fmt.Errorf("device not found (%s)", dmCRText(cr))
	}
	return inst, nil
}

func dmSetEnabled(id string, enable bool) error {
	inst, err := dmNode(id)
	if err != nil {
		return err
	}
	var cr uintptr
	if enable {
		cr, _, _ = dmEnableNode.Call(uintptr(inst), 0)
	} else {
		cr, _, _ = dmDisableNode.Call(uintptr(inst), 4)
	}
	if cr != 0 {
		return fmt.Errorf("%s", dmCRText(cr))
	}
	return nil
}

func dmRescan() error {
	var root uint32
	if cr, _, _ := dmLocate.Call(uintptr(unsafe.Pointer(&root)), 0, 0); cr != 0 {
		return fmt.Errorf("%s", dmCRText(cr))
	}
	if cr, _, _ := dmReenum.Call(uintptr(root), 0); cr != 0 {
		return fmt.Errorf("%s", dmCRText(cr))
	}
	return nil
}

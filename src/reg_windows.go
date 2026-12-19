//go:build windows

package main

import (
	"errors"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	rgpOpen    = advapi32.NewProc("RegOpenKeyExW")
	rgpClose   = advapi32.NewProc("RegCloseKey")
	rgpQInfo   = advapi32.NewProc("RegQueryInfoKeyW")
	rgpEnumKey = advapi32.NewProc("RegEnumKeyExW")
	rgpEnumVal = advapi32.NewProc("RegEnumValueW")
	rgpQVal    = advapi32.NewProc("RegQueryValueExW")
	rgpSetVal  = advapi32.NewProc("RegSetValueExW")
	rgpCreate  = advapi32.NewProc("RegCreateKeyExW")
	rgpDelVal  = advapi32.NewProc("RegDeleteValueW")
	rgpDelKey  = advapi32.NewProc("RegDeleteKeyExW")
	rgpDelTree = advapi32.NewProc("RegDeleteTreeW")
)

const (
	rgSamRead   = 0x20019
	rgSamWrite  = 0x20006
	rgSamDelete = 0x10000
	rgSamSet    = 2
	rgWow64     = 0x100
	rgWow32     = 0x200
	rgMoreData  = 234
	rgNoMore    = 259
)

func init() {
	rgBE = rgBackend{List: rgWinList, Get: rgWinGet, Set: rgWinSet, CreateKey: rgWinCreate, DelValue: rgWinDelValue, DelKey: rgWinDelKey}
}

func rgView(p rgPath) uint32 {
	if p.W32 {
		return rgWow32
	}
	return rgWow64
}

func rgWinOpen(p rgPath, sam uint32) (uintptr, error) {
	sub, err := syscall.UTF16PtrFromString(p.Sub)
	if err != nil {
		return 0, errors.New("the path contains a null character")
	}
	var h uintptr
	r, _, _ := rgpOpen.Call(rgRootH[p.Root], uintptr(unsafe.Pointer(sub)), 0, uintptr(sam|rgView(p)), uintptr(unsafe.Pointer(&h)))
	if r != 0 {
		return 0, rgErrno(r)
	}
	return h, nil
}

func rgWinClose(h uintptr) { rgpClose.Call(h) }

func rgWinList(p rgPath) (rgKeyInfo, error) {
	var info rgKeyInfo
	h, err := rgWinOpen(p, rgSamRead)
	if err != nil {
		return info, err
	}
	defer rgWinClose(h)
	var nSub, maxSub, nVal, maxVal uint32
	var ft syscall.Filetime
	if r, _, _ := rgpQInfo.Call(h, 0, 0, 0, uintptr(unsafe.Pointer(&nSub)), uintptr(unsafe.Pointer(&maxSub)), 0,
		uintptr(unsafe.Pointer(&nVal)), uintptr(unsafe.Pointer(&maxVal)), 0, 0, uintptr(unsafe.Pointer(&ft))); r != 0 {
		return info, rgErrno(r)
	}
	info.Last = rgFiletime(uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime))
	buf := make([]uint16, maxSub+2)
	for i := 0; i < 20000; {
		n := uint32(len(buf))
		r, _, _ := rgpEnumKey.Call(h, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0, 0, 0)
		switch r {
		case 0:
			info.Subs = append(info.Subs, string(utf16.Decode(buf[:n])))
			i++
			continue
		case rgNoMore:
		case rgMoreData:
			buf = make([]uint16, len(buf)*2)
			continue
		default:
			return info, rgErrno(r)
		}
		break
	}
	if len(info.Subs) >= 20000 {
		info.Cut = true
	}
	nbuf := make([]uint16, maxVal+2)
	for i := 0; ; {
		n := uint32(len(nbuf))
		var typ uint32
		r, _, _ := rgpEnumVal.Call(h, uintptr(i), uintptr(unsafe.Pointer(&nbuf[0])), uintptr(unsafe.Pointer(&n)), 0, uintptr(unsafe.Pointer(&typ)), 0, 0)
		switch r {
		case 0:
			info.Vals = append(info.Vals, rgValHdr{string(utf16.Decode(nbuf[:n])), typ})
			i++
			continue
		case rgNoMore:
		case rgMoreData:
			nbuf = make([]uint16, len(nbuf)*2)
			continue
		default:
			return info, rgErrno(r)
		}
		break
	}
	return info, nil
}

func rgWinGet(p rgPath, name string) (rgValue, error) {
	h, err := rgWinOpen(p, rgSamRead)
	if err != nil {
		return rgValue{}, err
	}
	defer rgWinClose(h)
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return rgValue{}, errors.New("the name contains a null character")
	}
	var typ, size uint32
	if r, _, _ := rgpQVal.Call(h, uintptr(unsafe.Pointer(n)), 0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size))); r != 0 {
		return rgValue{}, rgErrno(r)
	}
	if size > rgCap {
		return rgValue{Type: typ, Size: int(size), Big: true}, nil
	}
	for try := 0; try < 4; try++ {
		buf := make([]byte, size+1)
		sz := size
		r, _, _ := rgpQVal.Call(h, uintptr(unsafe.Pointer(n)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz)))
		switch r {
		case 0:
			return rgValue{Type: typ, Data: buf[:sz], Size: int(sz)}, nil
		case rgMoreData:
			size = sz
			if size > rgCap {
				return rgValue{Type: typ, Size: int(size), Big: true}, nil
			}
		default:
			return rgValue{}, rgErrno(r)
		}
	}
	return rgValue{}, errors.New("the value keeps changing")
}

func rgWinSet(p rgPath, name string, typ uint32, data []byte) error {
	h, err := rgWinOpen(p, rgSamSet)
	if err != nil {
		return err
	}
	defer rgWinClose(h)
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return errors.New("the name contains a null character")
	}
	var ptr uintptr
	if len(data) > 0 {
		ptr = uintptr(unsafe.Pointer(&data[0]))
	}
	if r, _, _ := rgpSetVal.Call(h, uintptr(unsafe.Pointer(n)), 0, uintptr(typ), ptr, uintptr(len(data))); r != 0 {
		return rgErrno(r)
	}
	return nil
}

func rgWinCreate(p rgPath) error {
	if p.Sub == "" {
		return errors.New("the root does not need to be created")
	}
	sub, err := syscall.UTF16PtrFromString(p.Sub)
	if err != nil {
		return errors.New("the name contains a null character")
	}
	var h uintptr
	var disp uint32
	r, _, _ := rgpCreate.Call(rgRootH[p.Root], uintptr(unsafe.Pointer(sub)), 0, 0, 0, uintptr(rgSamWrite|rgView(p)), 0,
		uintptr(unsafe.Pointer(&h)), uintptr(unsafe.Pointer(&disp)))
	if r != 0 {
		return rgErrno(r)
	}
	rgWinClose(h)
	return nil
}

func rgWinDelValue(p rgPath, name string) error {
	h, err := rgWinOpen(p, rgSamSet)
	if err != nil {
		return err
	}
	defer rgWinClose(h)
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return errors.New("the name contains a null character")
	}
	if r, _, _ := rgpDelVal.Call(h, uintptr(unsafe.Pointer(n))); r != 0 {
		return rgErrno(r)
	}
	return nil
}

func rgWinDelKey(p rgPath, tree bool) error {
	leaf := p.Leaf()
	if p.Sub == "" || leaf == "" {
		return errors.New("the root cannot be deleted")
	}
	h, err := rgWinOpen(p.Parent(), rgSamRead|rgSamWrite|rgSamDelete)
	if err != nil {
		return err
	}
	defer rgWinClose(h)
	l, err := syscall.UTF16PtrFromString(leaf)
	if err != nil {
		return errors.New("the name contains a null character")
	}
	var r uintptr
	if tree {
		r, _, _ = rgpDelTree.Call(h, uintptr(unsafe.Pointer(l)))
	} else {
		r, _, _ = rgpDelKey.Call(h, uintptr(unsafe.Pointer(l)), uintptr(rgView(p)), 0)
	}
	if r != 0 {
		return rgErrno(r)
	}
	return nil
}

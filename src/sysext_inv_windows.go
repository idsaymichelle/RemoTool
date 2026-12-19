//go:build windows

package main

import (
	"os"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	invNetapi      = syscall.NewLazyDLL("netapi32.dll")
	invNetUserEnum = invNetapi.NewProc("NetUserEnum")
	invNetGrpMem   = invNetapi.NewProc("NetLocalGroupGetMembers")
	invNetShare    = invNetapi.NewProc("NetShareEnum")
	invNetFree     = invNetapi.NewProc("NetApiBufferFree")

	invCrypt32   = syscall.NewLazyDLL("crypt32.dll")
	invCertOpen  = invCrypt32.NewProc("CertOpenSystemStoreW")
	invCertEnum  = invCrypt32.NewProc("CertEnumCertificatesInStore")
	invCertName  = invCrypt32.NewProc("CertGetNameStringW")
	invCertClose = invCrypt32.NewProc("CertCloseStore")

	invGetFW      = kernel32.NewProc("GetSystemFirmwareTable")
	invRegEnumKey = advapi32.NewProc("RegEnumKeyExW")
)

type invUserInfo1 struct {
	Name     *uint16
	Password *uint16
	Age      uint32
	Priv     uint32
	Home     *uint16
	Comment  *uint16
	Flags    uint32
	Script   *uint16
}

type invShareInfo2 struct {
	Name    *uint16
	Type    uint32
	Remark  *uint16
	Perms   uint32
	MaxUses uint32
	CurUses uint32
	Path    *uint16
	Passwd  *uint16
}

type invShareInfo1 struct {
	Name   *uint16
	Type   uint32
	Remark *uint16
}

type invBlob struct {
	Cb   uint32
	Data *byte
}

type invCertInfo struct {
	Version uint32
	Serial  invBlob
	SigAlg  struct {
		Obj    *byte
		Params invBlob
	}
	Issuer    invBlob
	NotBefore syscall.Filetime
	NotAfter  syscall.Filetime
}

type invCertCtx struct {
	Enc     uint32
	Encoded *byte
	Cb      uint32
	Info    *invCertInfo
	Store   uintptr
}

var (
	_ = [1]struct{}{}[unsafe.Sizeof(invUserInfo1{})-56]
	_ = [1]struct{}{}[unsafe.Sizeof(invShareInfo2{})-56]
	_ = [1]struct{}{}[unsafe.Sizeof(invShareInfo1{})-24]
	_ = [1]struct{}{}[unsafe.Offsetof(invCertInfo{}.NotAfter)-72]
	_ = [1]struct{}{}[unsafe.Offsetof(invCertCtx{}.Info)-24]
)

func invStr(p *uint16) string {
	if p == nil {
		return ""
	}
	n := 0
	for n < 1024 && *(*uint16)(unsafe.Add(unsafe.Pointer(p), n*2)) != 0 {
		n++
	}
	return string(utf16.Decode(unsafe.Slice(p, n)))
}

func invNetList(call func(buf, read, total *uintptr) uintptr, f func(base unsafe.Pointer, n int)) bool {
	var buf, read, total uintptr
	if r := call(&buf, &read, &total); (r != 0 && r != 234) || buf == 0 {
		return false
	}
	defer invNetFree.Call(buf)
	f(evPtr(buf), int(read))
	return true
}

func invUsers() ([]invUser, bool) {
	var res []invUser
	ok := invNetList(func(buf, read, total *uintptr) uintptr {
		r, _, _ := invNetUserEnum.Call(0, 1, 2, uintptr(unsafe.Pointer(buf)), 0xFFFFFFFF, uintptr(unsafe.Pointer(read)), uintptr(unsafe.Pointer(total)), 0)
		return r
	}, func(base unsafe.Pointer, n int) {
		for _, u := range unsafe.Slice((*invUserInfo1)(base), n) {
			res = append(res, invUser{Name: invStr(u.Name), Disabled: u.Flags&2 != 0})
		}
	})
	return res, ok
}

func invAdmins() []string {
	grp := syUserName("S-1-5-32-544")
	if grp == "" {
		grp = "Administrators"
	}
	g, _ := syscall.UTF16PtrFromString(grp)
	var res []string
	invNetList(func(buf, read, total *uintptr) uintptr {
		r, _, _ := invNetGrpMem.Call(0, uintptr(unsafe.Pointer(g)), 3, uintptr(unsafe.Pointer(buf)), 0xFFFFFFFF, uintptr(unsafe.Pointer(read)), uintptr(unsafe.Pointer(total)), 0)
		return r
	}, func(base unsafe.Pointer, n int) {
		for _, p := range unsafe.Slice((**uint16)(base), n) {
			res = append(res, invStr(p))
		}
	})
	return res
}

func invShares() ([]invShare, bool) {
	var res []invShare
	add := func(name string, typ uint32, remark, path string) {
		if typ&0x80000000 == 0 && typ&0xFF == 0 {
			res = append(res, invShare{name, path, remark})
		}
	}
	ok := invNetList(func(buf, read, total *uintptr) uintptr {
		r, _, _ := invNetShare.Call(0, 2, uintptr(unsafe.Pointer(buf)), 0xFFFFFFFF, uintptr(unsafe.Pointer(read)), uintptr(unsafe.Pointer(total)), 0)
		return r
	}, func(base unsafe.Pointer, n int) {
		for _, s := range unsafe.Slice((*invShareInfo2)(base), n) {
			add(invStr(s.Name), s.Type, invStr(s.Remark), invStr(s.Path))
		}
	})
	if ok {
		return res, true
	}
	res = nil
	ok = invNetList(func(buf, read, total *uintptr) uintptr {
		r, _, _ := invNetShare.Call(0, 1, uintptr(unsafe.Pointer(buf)), 0xFFFFFFFF, uintptr(unsafe.Pointer(read)), uintptr(unsafe.Pointer(total)), 0)
		return r
	}, func(base unsafe.Pointer, n int) {
		for _, s := range unsafe.Slice((*invShareInfo1)(base), n) {
			add(invStr(s.Name), s.Type, invStr(s.Remark), "")
		}
	})
	return res, ok
}

func invCerts() ([]invCert, bool) {
	var res []invCert
	any := false
	for _, store := range []string{"MY", "ROOT"} {
		sn, _ := syscall.UTF16PtrFromString(store)
		h, _, _ := invCertOpen.Call(0, uintptr(unsafe.Pointer(sn)))
		if h == 0 {
			continue
		}
		any = true
		for ctx := uintptr(0); ; {
			ctx, _, _ = invCertEnum.Call(h, ctx)
			if ctx == 0 {
				break
			}
			c := (*invCertCtx)(evPtr(ctx))
			if c.Info == nil {
				continue
			}
			na := c.Info.NotAfter
			var name [256]uint16
			invCertName.Call(ctx, 4, 0, 0, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
			res = append(res, invCert{Store: store, Name: syscall.UTF16ToString(name[:]), NotAfter: time.Unix(0, na.Nanoseconds())})
		}
		invCertClose.Call(h, 0)
	}
	return res, any
}

func invKBPkgs() ([]invPkg, bool) {
	const base = `SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\Packages`
	names, ok := invKBNames(base)
	if !ok {
		return nil, false
	}
	var out []invPkg
	for _, n := range names {
		if len(invKBs([]string{n})) == 0 && !strings.Contains(strings.ToLower(n), "rollupfix") {
			continue
		}
		p := invPkg{Name: n}
		p.State, _ = syRegDwordOS(base+`\`+n, "CurrentState")
		hi, ok1 := syRegDwordOS(base+`\`+n, "InstallTimeHigh")
		lo, ok2 := syRegDwordOS(base+`\`+n, "InstallTimeLow")
		if ft := int64(hi)<<32 | int64(lo); ok1 && ok2 && ft > 116444736000000000 {
			p.At = time.Unix((ft-116444736000000000)/1e7, 0)
		}
		out = append(out, p)
	}
	return out, true
}

func invKBNames(path string) ([]string, bool) {
	h, ok := syRegOpen(path)
	if !ok {
		return nil, false
	}
	defer procRegCloseKey.Call(h)
	var names []string
	var buf [256]uint16
	for i := uint32(0); ; i++ {
		n := uint32(len(buf))
		if r, _, _ := invRegEnumKey.Call(h, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0, 0, 0); r != 0 && r != 234 {
			break
		}
		names = append(names, string(utf16.Decode(buf[:n])))
	}
	return names, true
}

func invSMBIOSRaw() ([]byte, bool) {
	const rsmb = 0x52534D42
	n, _, _ := invGetFW.Call(rsmb, 0, 0, 0)
	if n == 0 || n > 1<<20 {
		return nil, false
	}
	buf := make([]byte, n)
	got, _, _ := invGetFW.Call(rsmb, 0, uintptr(unsafe.Pointer(&buf[0])), n)
	if got == 0 || got > n {
		return nil, false
	}
	return buf[:got], true
}

func invCollect() (d invData) {
	defer func() { recover() }()
	if raw, ok := invSMBIOSRaw(); ok {
		d.SM, d.HaveSM = invParseSMBIOS(invSMBIOSTable(raw)), true
	}
	d.Users, d.UsersOK = invUsers()
	d.Admins = invAdmins()
	host, _ := os.Hostname()
	invMarkAdmins(d.Users, d.Admins, strings.TrimSpace(host))
	d.Shares, d.SharesOK = invShares()
	d.Certs, d.CertsOK = invCerts()
	pk, ok := invKBPkgs()
	d.KBs, d.KBOK = invKBMerge(pk), ok
	return d
}

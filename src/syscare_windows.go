//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	syShell32   = syscall.NewLazyDLL("shell32.dll")
	syQueryRB   = syShell32.NewProc("SHQueryRecycleBinW")
	syEmptyRB   = syShell32.NewProc("SHEmptyRecycleBinW")
	syStrToSid  = advapi32.NewProc("ConvertStringSidToSidW")
	syLookupSid = advapi32.NewProc("LookupAccountSidW")
	syLocalFree = kernel32.NewProc("LocalFree")

	syNames   = map[string]string{}
	syNamesMu sync.Mutex
)

const (
	syHKLM      = 0x80000002
	syKeyRead64 = 0x20019 | 0x100
)

func syRegOpen(path string) (uintptr, bool) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var h uintptr
	r, _, _ := procRegOpenKeyExW.Call(syHKLM, uintptr(unsafe.Pointer(p)), 0, syKeyRead64, uintptr(unsafe.Pointer(&h)))
	return h, r == 0
}

func syRegKeyOS(path string) bool {
	h, ok := syRegOpen(path)
	if ok {
		procRegCloseKey.Call(h)
	}
	return ok
}

func syRegRaw(path, name string) (buf []byte, typ uint32, ok bool) {
	h, ok := syRegOpen(path)
	if !ok {
		return nil, 0, false
	}
	defer procRegCloseKey.Call(h)
	n, _ := syscall.UTF16PtrFromString(name)
	buf = make([]byte, 1024)
	size := uint32(len(buf))
	r, _, _ := procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(n)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r != 0 || size > uint32(len(buf)) {
		return nil, 0, false
	}
	return buf[:size], typ, true
}

func syRegDwordOS(path, name string) (uint32, bool) {
	b, typ, ok := syRegRaw(path, name)
	if !ok || typ != 4 || len(b) < 4 {
		return 0, false
	}
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24, true
}

func syRegStrOS(path, name string) (string, bool) {
	b, typ, ok := syRegRaw(path, name)
	if !ok || typ != 1 || len(b) < 2 {
		return "", false
	}
	u := unsafe.Slice((*uint16)(unsafe.Pointer(&b[0])), len(b)/2)
	return syscall.UTF16ToString(u), true
}

func syWinTemp() string {
	if r := os.Getenv("SystemRoot"); r != "" {
		return filepath.Join(r, "Temp")
	}
	return ""
}

func syRecycleInfo() (items, size int64, ok bool) {
	i := syRBInfo{CbSize: uint32(unsafe.Sizeof(syRBInfo{}))}
	r, _, _ := syQueryRB.Call(0, uintptr(unsafe.Pointer(&i)))
	return i.Items, i.Size, r == 0
}

func syRecycleEmpty() error {
	if r, _, _ := syEmptyRB.Call(0, 0, 0x1|0x2|0x4); r != 0 {
		return fmt.Errorf("code 0x%X", uint32(r))
	}
	return nil
}

func syRunPS(script string, timeout time.Duration) (string, error) {
	c := psCmd(script, nil)
	var out bytes.Buffer
	c.Stdout = &out
	if err := c.Start(); err != nil {
		return "", errors.New("powershell: " + err.Error())
	}
	t := time.AfterFunc(timeout, func() { c.Process.Kill() })
	err := c.Wait()
	t.Stop()
	if err != nil {
		return "", errors.New("powershell: " + err.Error())
	}
	return out.String(), nil
}

func syDefenderExe() string {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "Windows Defender", "MpCmdRun.exe")
}

func syDefenderRun(timeout time.Duration, args ...string) (int, string, error) {
	exe := syDefenderExe()
	if !fileExists(exe) {
		return 0, "", errors.New("MpCmdRun.exe not found (Defender removed?)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, exe, args...)
	hideCmd(c)
	c.Env = childEnv()
	out, err := c.CombinedOutput()
	txt := oemDecode(out)
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), txt, nil
	}
	return 0, txt, err
}

func syDefenderScan() (int, string, error) {
	return syDefenderRun(30*time.Minute, "-Scan", "-ScanType", "1")
}

func syDefenderUpdate() (int, string, error) {
	return syDefenderRun(10*time.Minute, "-SignatureUpdate")
}

func syRegBinOS(path, name string) ([]byte, bool) {
	b, typ, ok := syRegRaw(path, name)
	if !ok || typ != 3 {
		return nil, false
	}
	return b, true
}

func syRegHasOS(path, name string) bool {
	h, ok := syRegOpen(path)
	if !ok {
		return false
	}
	defer procRegCloseKey.Call(h)
	n, _ := syscall.UTF16PtrFromString(name)
	var size uint32
	r, _, _ := procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(n)), 0, 0, 0, uintptr(unsafe.Pointer(&size)))
	return r == 0 || r == 234
}

func syEvQuery(channel, q string, max int) ([]string, error) {
	path, _ := syscall.UTF16PtrFromString(channel)
	qp, _ := syscall.UTF16PtrFromString(q)
	h, _, e := hlEvtQuery.Call(0, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(qp)), 0x1|0x200)
	if h == 0 {
		return nil, e
	}
	defer hlEvtClose.Call(h)
	var out []string
	var xbuf []uint16
	for len(out) < max {
		var evs [32]uintptr
		var n uint32
		if r, _, _ := hlEvtNext.Call(h, 32, uintptr(unsafe.Pointer(&evs[0])), 1000, 0, uintptr(unsafe.Pointer(&n))); r == 0 {
			break
		}
		for _, ev := range evs[:n] {
			if x := hlRenderXMLBuf(ev, &xbuf); x != "" {
				out = append(out, x)
			}
			hlEvtClose.Call(ev)
		}
	}
	return out, nil
}

func syFetchEvents(days int) ([]syEvt, error) {
	win := fmt.Sprintf("TimeCreated[timediff(@SystemTime) <= %d]", int64(days)*86400000)
	p := func(name string, ids ...string) string {
		return "(Provider[@Name='" + name + "'] and (EventID=" + strings.Join(ids, " or EventID=") + "))"
	}
	sys := "*[System[(" + strings.Join([]string{
		p("Microsoft-Windows-Kernel-General", "12", "13"), p("Microsoft-Windows-Kernel-Power", "41", "42"),
		p("Microsoft-Windows-Power-Troubleshooter", "1"), p("Microsoft-Windows-Winlogon", "7001", "7002"), p("EventLog", "6008"),
	}, " or ") + ") and " + win + "]]"
	xs, err := syEvQuery("System", sys, 3000)
	if err != nil {
		return nil, err
	}
	rdp := "*[System[(EventID=21 or EventID=23 or EventID=24 or EventID=25) and " + win + "]]"
	if more, err := syEvQuery("Microsoft-Windows-TerminalServices-LocalSessionManager/Operational", rdp, 500); err == nil {
		xs = append(xs, more...)
	}
	var out []syEvt
	for _, x := range xs {
		if e, ok := syParseEvt(x); ok {
			if strings.HasPrefix(e.User, "S-1-") {
				e.User = syUserName(e.User)
			}
			out = append(out, e)
		}
	}
	return out, nil
}

func syUserName(sid string) string {
	syNamesMu.Lock()
	defer syNamesMu.Unlock()
	if n, ok := syNames[sid]; ok {
		return n
	}
	n := ""
	if s, err := syscall.UTF16PtrFromString(sid); err == nil {
		var psid uintptr
		if r, _, _ := syStrToSid.Call(uintptr(unsafe.Pointer(s)), uintptr(unsafe.Pointer(&psid))); r != 0 {
			var name, dom [256]uint16
			nn, dn, use := uint32(len(name)), uint32(len(dom)), uint32(0)
			if r, _, _ := syLookupSid.Call(0, psid, uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&nn)),
				uintptr(unsafe.Pointer(&dom[0])), uintptr(unsafe.Pointer(&dn)), uintptr(unsafe.Pointer(&use))); r != 0 {
				n = syscall.UTF16ToString(name[:])
			}
			syLocalFree.Call(psid)
		}
	}
	syNames[sid] = n
	return n
}

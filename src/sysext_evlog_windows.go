//go:build windows

package main

import (
	"fmt"
	"sort"
	"syscall"
	"unsafe"
)

var (
	evlOpenPub = hlWevtapi.NewProc("EvtOpenPublisherMetadata")
	evlFormat  = hlWevtapi.NewProc("EvtFormatMessage")
)

func evlQuery(channel, q string, max int) ([]evEntry, error) {
	path, _ := syscall.UTF16PtrFromString(channel)
	qp, _ := syscall.UTF16PtrFromString(q)
	h, _, e := hlEvtQuery.Call(0, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(qp)), 0x1|0x200)
	if h == 0 {
		return nil, fmt.Errorf("%s: %v", channel, e)
	}
	defer hlEvtClose.Call(h)
	var out []evEntry
	var xbuf []uint16
	for len(out) < max {
		var evs [32]uintptr
		var n uint32
		if r, _, _ := hlEvtNext.Call(h, 32, uintptr(unsafe.Pointer(&evs[0])), 1000, 0, uintptr(unsafe.Pointer(&n))); r == 0 {
			break
		}
		for _, ev := range evs[:n] {
			if x := hlRenderXMLBuf(ev, &xbuf); x != "" {
				if e, ok := evParse(x); ok {
					out = append(out, e)
				}
			}
			hlEvtClose.Call(ev)
		}
	}
	return out, nil
}

func evlFetch(days int) ([]evEntry, error) {
	q := fmt.Sprintf("*[System[(Level=1 or Level=2) and TimeCreated[timediff(@SystemTime) <= %d]]]", int64(days)*86400000)
	var all []evEntry
	var firstErr error
	ok := false
	for _, ch := range []string{"System", "Application"} {
		es, err := evlQuery(ch, q, 1500)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		ok = true
		all = append(all, es...)
	}
	if !ok {
		return nil, firstErr
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].T.After(all[j].T) })
	return all, nil
}

func evlMessage(e evEntry) string {
	if e.Rec == 0 || e.Chan == "" {
		return ""
	}
	path, _ := syscall.UTF16PtrFromString(e.Chan)
	qp, _ := syscall.UTF16PtrFromString(fmt.Sprintf("*[System[EventRecordID=%d]]", e.Rec))
	h, _, _ := hlEvtQuery.Call(0, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(qp)), 0x1)
	if h == 0 {
		return ""
	}
	defer hlEvtClose.Call(h)
	var ev uintptr
	var n uint32
	if r, _, _ := hlEvtNext.Call(h, 1, uintptr(unsafe.Pointer(&ev)), 2000, 0, uintptr(unsafe.Pointer(&n))); r == 0 || n == 0 {
		return ""
	}
	defer hlEvtClose.Call(ev)
	prov, _ := syscall.UTF16PtrFromString(e.Source)
	pub, _, _ := evlOpenPub.Call(0, uintptr(unsafe.Pointer(prov)), 0, 0, 0)
	if pub == 0 {
		return ""
	}
	defer hlEvtClose.Call(pub)
	buf := make([]uint16, 2048)
	for try := 0; try < 2; try++ {
		var used uint32
		r, _, _ := evlFormat.Call(pub, ev, 0, 0, 0, 1, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)))
		if r != 0 {
			return syscall.UTF16ToString(buf)
		}
		if int(used) <= len(buf) || used > 1<<16 {
			return ""
		}
		buf = make([]uint16, used)
	}
	return ""
}

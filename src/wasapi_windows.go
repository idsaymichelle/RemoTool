//go:build windows

package main

import (
	"context"
	"errors"
	"io"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	waIIDClient  = volGUID{0x1CB9AD4C, 0xDBFA, 0x4C32, [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	waIIDCapture = volGUID{0xC8ADBD64, 0xE71E, 0x48A0, [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
	waCoFree     = volOle32.NewProc("CoTaskMemFree")
)

type waFormat struct {
	Tag      uint16
	Channels uint16
	Rate     uint32
	ByteRate uint32
	Align    uint16
	Bits     uint16
	Size     uint16
}

type waSrc struct {
	loop           bool
	want           string
	wantNext       time.Time
	wantWait       time.Duration
	dev, cli, cap  uintptr
	ch, rate, bits int
	align          int
	id             string
	float          bool
	buf            []float32
	pos            float64
	prevL, prevR   float32
	retry          time.Time
}

func (s *waSrc) close() {
	for _, p := range []*uintptr{&s.cap, &s.cli, &s.dev} {
		if *p != 0 {
			if p == &s.cli {
				volCall(s.cli, 11)
			}
			volRelease(*p)
			*p = 0
		}
	}
}

func (s *waSrc) open(enum uintptr) error {
	if s.want != "" && time.Now().After(s.wantNext) {
		if s.openID(enum, s.want) == nil {
			s.wantWait = 0
			return nil
		}
		if waMicPresent(s.want) {
			s.wantWait = min(max(2*s.wantWait, time.Minute), 30*time.Minute)
			s.wantNext = time.Now().Add(s.wantWait)
		} else {
			s.wantWait, s.wantNext = 0, time.Time{}
		}
	}
	return s.openID(enum, "")
}

func (s *waSrc) openID(enum uintptr, want string) error {
	flow := uintptr(1)
	if s.loop {
		flow = 0
	}
	dev, cli, fpp := new(uintptr), new(uintptr), new(uintptr)
	if want != "" {
		id, err := syscall.UTF16PtrFromString(want)
		if err != nil {
			return err
		}
		if err := volCall(enum, 5, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(dev))); err != nil {
			return err
		}
	} else if err := volCall(enum, 4, flow, 0, uintptr(unsafe.Pointer(dev))); err != nil {
		return err
	}
	s.dev, s.id = *dev, waDevID(*dev)
	if err := volCall(s.dev, 3, uintptr(unsafe.Pointer(&waIIDClient)), 0x17, 0, uintptr(unsafe.Pointer(cli))); err != nil {
		s.close()
		return err
	}
	s.cli = *cli
	if err := volCall(s.cli, 8, uintptr(unsafe.Pointer(fpp))); err != nil {
		s.close()
		return err
	}
	fp := *fpp
	fptr := *(*unsafe.Pointer)(unsafe.Pointer(&fp))
	f := *(*waFormat)(fptr)
	s.ch, s.rate, s.bits, s.align = int(f.Channels), int(f.Rate), int(f.Bits), int(f.Align)
	s.float = f.Tag == 3
	if f.Tag == 0xFFFE && f.Size >= 22 {
		s.float = *(*uint32)(unsafe.Add(fptr, 24)) == 3
	}
	if s.align < s.ch*s.bits/8 {
		s.align = s.ch * s.bits / 8
	}
	flags := uintptr(0)
	if s.loop {
		flags = 0x00020000
	}
	err := volCall(s.cli, 3, 0, flags, 20_000_000, 0, fp, 0)
	waCoFree.Call(fp)
	if err == nil {
		capp := new(uintptr)
		err = volCall(s.cli, 14, uintptr(unsafe.Pointer(&waIIDCapture)), uintptr(unsafe.Pointer(capp)))
		s.cap = *capp
	}
	if err == nil {
		err = volCall(s.cli, 10)
	}
	if err != nil || s.ch < 1 || s.rate < 8000 || (s.bits != 16 && s.bits != 24 && s.bits != 32) {
		s.close()
		if err == nil {
			err = errors.New("unsupported sound format")
		}
		return err
	}
	s.pos, s.prevL, s.prevR = 0, 0, 0
	return nil
}

func (s *waSrc) sample(p []byte, i, c int) float32 {
	o := i*s.align + c*s.bits/8
	switch {
	case s.float:
		return *(*float32)(unsafe.Pointer(&p[o]))
	case s.bits == 16:
		return float32(int16(uint16(p[o])|uint16(p[o+1])<<8)) / 32768
	case s.bits == 24:
		return float32(int32(uint32(p[o])<<8|uint32(p[o+1])<<16|uint32(p[o+2])<<24)>>8) / 8388608
	default:
		return float32(int32(uint32(p[o])|uint32(p[o+1])<<8|uint32(p[o+2])<<16|uint32(p[o+3])<<24)) / 2147483648
	}
}

func (s *waSrc) drain() error {
	n, data, frames, flags := new(uint32), new(uintptr), new(uint32), new(uint32)
	for {
		if err := volCall(s.cap, 5, uintptr(unsafe.Pointer(n))); err != nil {
			return err
		}
		if *n == 0 {
			return nil
		}
		if err := volCall(s.cap, 3, uintptr(unsafe.Pointer(data)), uintptr(unsafe.Pointer(frames)), uintptr(unsafe.Pointer(flags)), 0, 0); err != nil {
			return err
		}
		data, frames, flags := *data, *frames, *flags
		silent := flags&0x2 != 0 || data == 0
		var p []byte
		if !silent && frames > 0 {
			p = unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&data))), int(frames)*s.align)
		}
		l := make([]float32, frames)
		r := make([]float32, frames)
		for i := range l {
			switch {
			case p == nil:
			case s.ch >= 6:
				fc := s.sample(p, i, 2) * 0.707
				l[i] = s.sample(p, i, 0) + fc + 0.707*s.sample(p, i, 4)
				r[i] = s.sample(p, i, 1) + fc + 0.707*s.sample(p, i, 5)
			case s.ch > 1:
				l[i], r[i] = s.sample(p, i, 0), s.sample(p, i, 1)
			default:
				l[i] = s.sample(p, i, 0)
				r[i] = l[i]
			}
		}
		volCall(s.cap, 4, uintptr(frames))
		s.buf, s.pos, s.prevL, s.prevR = waResample(s.buf, l, r, s.rate, s.pos, s.prevL, s.prevR)
	}
}

func waStream(ctx context.Context, w io.Writer, pcSound, mic bool, micID string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := volCoInit.Call(0, 0)
	if int32(hr) >= 0 {
		defer volCoUninit.Call()
	}
	var enum uintptr
	ep := new(uintptr)
	if hr, _, _ := volCoCreate.Call(uintptr(unsafe.Pointer(&volCLSIDEnum)), 0, 0x17,
		uintptr(unsafe.Pointer(&volIIDEnum)), uintptr(unsafe.Pointer(ep))); int32(hr) < 0 {
		enum = 0
	} else {
		enum = *ep
		defer volRelease(enum)
	}
	lastCheck := time.Now()
	var srcs []*waSrc
	if pcSound {
		srcs = append(srcs, &waSrc{loop: true})
	}
	if mic {
		srcs = append(srcs, &waSrc{want: micID})
	}
	defer func() {
		for _, s := range srcs {
			s.close()
		}
	}()
	m := waMixer{start: time.Now()}
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		now := time.Now()
		if enum != 0 && now.Sub(lastCheck) > 3*time.Second {
			lastCheck = now
			for _, s := range srcs {
				if s.cap != 0 && s.want == "" && waDefaultID(enum, s.loop) != s.id {
					s.close()
				}
				if s.cap != 0 && s.want != "" && s.id != s.want && now.After(s.wantNext) && waMicPresent(s.want) {
					s.close()
				}
			}
		}
		for _, s := range srcs {
			if s.cap == 0 && enum != 0 && now.After(s.retry) {
				if s.open(enum) != nil {
					s.retry = now.Add(3 * time.Second)
				}
			}
			if s.cap != 0 {
				if s.drain() != nil {
					s.close()
					s.retry = now.Add(time.Second)
				}
			}
		}
		bufs := make([]*[]float32, len(srcs))
		gains := make([]float32, len(srcs))
		for i, s := range srcs {
			bufs[i], gains[i] = &s.buf, float32(waGain(!s.loop))/100
		}
		if _, err := w.Write(m.mix(now, bufs, gains)); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func waDevID(dev uintptr) string {
	p := new(*uint16)
	if volCall(dev, 5, uintptr(unsafe.Pointer(p))) != nil || *p == nil {
		return ""
	}
	id := syscall.UTF16ToString(unsafe.Slice(*p, 512))
	waCoFree.Call(uintptr(unsafe.Pointer(*p)))
	return id
}

func waDefaultID(enum uintptr, loop bool) string {
	flow := uintptr(1)
	if loop {
		flow = 0
	}
	dev := new(uintptr)
	if volCall(enum, 4, flow, 0, uintptr(unsafe.Pointer(dev))) != nil {
		return ""
	}
	defer volRelease(*dev)
	return waDevID(*dev)
}

var (
	waPKeyName = struct {
		fmtid volGUID
		pid   uint32
	}{volGUID{0xA45C254E, 0xDF1C, 0x4EFD, [8]byte{0x80, 0x20, 0x67, 0xD1, 0x46, 0xA8, 0x50, 0xE0}}, 14}
	waPropClear = volOle32.NewProc("PropVariantClear")
)

func waMics() (list []waDev, def string, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := volCoInit.Call(0, 0); int32(hr) >= 0 {
		defer volCoUninit.Call()
	}
	ep := new(uintptr)
	if hr, _, _ := volCoCreate.Call(uintptr(unsafe.Pointer(&volCLSIDEnum)), 0, 0x17,
		uintptr(unsafe.Pointer(&volIIDEnum)), uintptr(unsafe.Pointer(ep))); int32(hr) < 0 {
		return nil, "", errors.New("no Windows audio")
	}
	enum := *ep
	defer volRelease(enum)
	def = waDefaultID(enum, false)
	col := new(uintptr)
	if err := volCall(enum, 3, 1, 1, uintptr(unsafe.Pointer(col))); err != nil {
		return nil, def, err
	}
	defer volRelease(*col)
	n := new(uint32)
	if err := volCall(*col, 3, uintptr(unsafe.Pointer(n))); err != nil {
		return nil, def, err
	}
	for i := uint32(0); i < *n && i < 32; i++ {
		dev := new(uintptr)
		if volCall(*col, 4, uintptr(i), uintptr(unsafe.Pointer(dev))) != nil {
			continue
		}
		d := waDev{ID: waDevID(*dev), Name: waDevName(*dev)}
		volRelease(*dev)
		if d.ID != "" {
			list = append(list, d)
		}
	}
	return list, def, nil
}

func waDevName(dev uintptr) string {
	ps := new(uintptr)
	if volCall(dev, 4, 0, uintptr(unsafe.Pointer(ps))) != nil {
		return ""
	}
	defer volRelease(*ps)
	pv := new([4]uint64)
	if volCall(*ps, 5, uintptr(unsafe.Pointer(&waPKeyName)), uintptr(unsafe.Pointer(pv))) != nil {
		return ""
	}
	defer waPropClear.Call(uintptr(unsafe.Pointer(pv)))
	if uint16(pv[0]) != 31 || pv[1] == 0 {
		return ""
	}
	p := uintptr(pv[1])
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), 256))
}

func waMicPresent(id string) bool {
	list, _ := waMicList()
	for _, d := range list {
		if d.ID == id {
			return true
		}
	}
	return false
}

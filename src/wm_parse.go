package main

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
)

type wmCmd struct {
	Verb string
	N    int
	H    uintptr
	Arg  int
}

const wmVerbHelp = "list, min, max, restore, close, focus, shot, left, right, mon, active"

func wmParseRef(s string) (n int, h uintptr, err error) {
	t := strings.ToLower(strings.TrimSpace(s))
	for _, p := range []string{"0x", "h", "#"} {
		if hex, ok := strings.CutPrefix(t, p); ok {
			v, e := strconv.ParseUint(hex, 16, 64)
			if e != nil || v == 0 {
				return 0, 0, fmt.Errorf("invalid window number: %q", s)
			}
			return 0, uintptr(v), nil
		}
	}
	n, e := strconv.Atoi(t)
	if e != nil || n < 1 {
		return 0, 0, fmt.Errorf("invalid window number: %q", s)
	}
	return n, 0, nil
}

func wmParseCmd(arg string) (wmCmd, error) {
	f := strings.Fields(strings.ToLower(arg))
	if len(f) == 0 {
		return wmCmd{Verb: "list"}, nil
	}
	c := wmCmd{Verb: f[0]}
	switch f[0] {
	case "list", "active":
		return c, nil
	case "min", "max", "restore", "close", "focus", "shot", "left", "right", "mon":
		if len(f) < 2 {
			return c, fmt.Errorf("specify the window number: %s N", f[0])
		}
		var err error
		if c.N, c.H, err = wmParseRef(f[1]); err != nil {
			return c, err
		}
		if f[0] == "mon" {
			if len(f) < 3 {
				return c, fmt.Errorf("specify the monitor: mon N M")
			}
			if c.Arg, err = strconv.Atoi(f[2]); err != nil || c.Arg < 1 {
				return c, fmt.Errorf("invalid monitor number: %q", f[2])
			}
		}
		return c, nil
	}
	return c, fmt.Errorf("unknown command %q (%s)", f[0], wmVerbHelp)
}

type wmRect struct{ L, T, R, B int32 }

type wmInfo struct {
	H      uintptr
	N      int
	Title  string
	Exe    string
	Locked bool
	Hung   bool
}

func wmChk(exe string) string {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(exe)))
	return fmt.Sprintf("%04x", h.Sum32()&0xffff)
}

func wmCb(verb string, h uintptr, exe string) string {
	return "wx:" + verb + ":" + strconv.FormatUint(uint64(h), 16) + ":" + wmChk(exe)
}

func wmCbParse(rest string) (verb string, h uintptr, chk string, ok bool) {
	f := strings.Split(rest, ":")
	if len(f) != 3 {
		return
	}
	v, err := strconv.ParseUint(f[1], 16, 64)
	if err != nil || v == 0 {
		return
	}
	return f[0], uintptr(v), f[2], true
}

func wmCrop(wr, ext wmRect) (x, y, w, h int) {
	W, H := int(wr.R-wr.L), int(wr.B-wr.T)
	x, y, w, h = int(ext.L-wr.L), int(ext.T-wr.T), int(ext.R-ext.L), int(ext.B-ext.T)
	if x < 0 || y < 0 || w <= 0 || h <= 0 || x+w > W || y+h > H {
		return 0, 0, W, H
	}
	return
}

func wmPlace(r wmRect, src, dst scrMon) wmRect {
	w, h := min(int(r.R-r.L), dst.WW), min(int(r.B-r.T), dst.WH)
	x := max(dst.WX, min(dst.WX+int(r.L)-src.WX, dst.WX+dst.WW-w))
	y := max(dst.WY, min(dst.WY+int(r.T)-src.WY, dst.WY+dst.WH-h))
	return wmRect{int32(x), int32(y), int32(x + w), int32(y + h)}
}

func wmHalf(m scrMon, right bool) wmRect {
	x, w := m.WX, m.WW/2
	if right {
		x += m.WW - w
	}
	return wmRect{int32(x), int32(m.WY), int32(x + w), int32(m.WY + m.WH)}
}

func wmGrow(target, wr, ext wmRect) wmRect {
	ml, mt, mr, mb := ext.L-wr.L, ext.T-wr.T, wr.R-ext.R, wr.B-ext.B
	for _, v := range []int32{ml, mt, mr, mb} {
		if v < 0 || v > 40 {
			return target
		}
	}
	return wmRect{target.L - ml, target.T - mt, target.R + mr, target.B + mb}
}

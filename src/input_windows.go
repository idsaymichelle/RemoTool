//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	inProcSendInput    = user32.NewProc("SendInput")
	inProcSetCursorPos = user32.NewProc("SetCursorPos")
	inProcGetCursorPos = user32.NewProc("GetCursorPos")
	inProcGetLastInput = user32.NewProc("GetLastInputInfo")
	inProcGetTickCount = kernel32.NewProc("GetTickCount")
	inProcMapVK        = user32.NewProc("MapVirtualKeyW")
	inProcAsyncKey     = user32.NewProc("GetAsyncKeyState")
)

const (
	inTypeMouse    = 0
	inTypeKeyboard = 1

	inKeyExtended = 0x0001
	inKeyUp       = 0x0002
	inKeyUnicode  = 0x0004

	inMouseLeftDown  = 0x0002
	inMouseLeftUp    = 0x0004
	inMouseRightDown = 0x0008
	inMouseRightUp   = 0x0010
	inMouseMidDown   = 0x0020
	inMouseMidUp     = 0x0040
	inMouseWheel     = 0x0800

	inVkReturn = 0x0D
	inVkTab    = 0x09
)

type inInput struct {
	typ uint32
	_   [4]byte
	u   [32]byte
}

const _ = uint(unsafe.Sizeof(inInput{})) - 40
const _ = 40 - uint(unsafe.Sizeof(inInput{}))

var inExtended = map[uint16]bool{0x21: true, 0x22: true, 0x23: true, 0x24: true, 0x25: true, 0x26: true, 0x27: true, 0x28: true,
	0x2C: true, 0x2D: true, 0x2E: true, 0x5B: true, 0x5C: true, 0x5D: true, 0xA3: true, 0xA5: true,
	0xAD: true, 0xAE: true, 0xAF: true, 0xB0: true, 0xB1: true, 0xB2: true, 0xB3: true,
	0x6F: true, 0x90: true}

func inKbd(vk, scan uint16, flags uint32) inInput {
	in := inInput{typ: inTypeKeyboard}
	binary.LittleEndian.PutUint16(in.u[0:], vk)
	binary.LittleEndian.PutUint16(in.u[2:], scan)
	binary.LittleEndian.PutUint32(in.u[4:], flags)
	return in
}

func inMouseIn(dx, dy int32, data, flags uint32) inInput {
	in := inInput{typ: inTypeMouse}
	binary.LittleEndian.PutUint32(in.u[0:], uint32(dx))
	binary.LittleEndian.PutUint32(in.u[4:], uint32(dy))
	binary.LittleEndian.PutUint32(in.u[8:], data)
	binary.LittleEndian.PutUint32(in.u[12:], flags)
	return in
}

func inSend(ins []inInput) error {
	if len(ins) == 0 {
		return nil
	}
	n, _, err := inProcSendInput.Call(uintptr(len(ins)), uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0]))
	if int(n) != len(ins) {
		return fmt.Errorf("SendInput: %d of %d (%v)", n, len(ins), err)
	}
	return nil
}

func inVk(vk uint16, up bool) inInput {
	var f uint32
	if inExtended[vk] {
		f |= inKeyExtended
	}
	if up {
		f |= inKeyUp
	}
	scan, _, _ := inProcMapVK.Call(uintptr(vk), 0)
	return inKbd(vk, uint16(scan), f)
}

var inModifiers = []uint16{0x5B, 0x5C, 0xA2, 0xA3, 0xA4, 0xA5, 0xA0, 0xA1}

func sysReleaseKeys() string {
	var ins []inInput
	var names []string
	for _, vk := range inModifiers {
		if st, _, _ := inProcAsyncKey.Call(uintptr(vk)); st&0x8000 != 0 {
			ins = append(ins, inVk(vk, true))
			names = append(names, inModName(vk))
		}
	}
	if len(ins) == 0 {
		return "all keys released"
	}
	if err := inSend(ins); err != nil {
		return inBlocked("the input")
	}
	return "released: " + strings.Join(names, ", ")
}

const inTypeChunk = 48

func init() { typeStop = sysTypeStop }

func sysType(text string) string { return sysTypeStop(text, nil) }

func sysTypeStop(text string, stop func() bool) string {
	if fgElevated() {
		return elLockedFg
	}
	total := 0
	for ci, chunk := range inChunks(text, inTypeChunk) {
		var ins []inInput
		for _, r := range chunk {
			switch r {
			case '\r':
				continue
			case '\n':
				ins = append(ins, inVk(inVkReturn, false), inVk(inVkReturn, true))
			case '\t':
				ins = append(ins, inVk(inVkTab, false), inVk(inVkTab, true))
			default:
				for _, u := range utf16.Encode([]rune{r}) {
					ins = append(ins, inKbd(0, u, inKeyUnicode), inKbd(0, u, inKeyUnicode|inKeyUp))
				}
			}
			total++
		}
		if stop != nil && stop() {
			return fmt.Sprintf("stopped after %d characters", total)
		}
		if ci > 0 {
			time.Sleep(10 * time.Millisecond)
		}
		if err := inSend(ins); err != nil {
			return inBlocked("the input")
		}
	}
	if total == 0 {
		return "empty text"
	}
	return fmt.Sprintf("characters typed: %d", total)
}

func sysKey(combo string) string {
	vks, err := inParseCombo(combo)
	if err != nil {
		return "error: " + err.Error()
	}
	if fgElevated() {
		return elLockedFg
	}
	mods, key := vks[:len(vks)-1], vks[len(vks)-1]
	step := func(ins ...inInput) error {
		err := inSend(ins)
		time.Sleep(40 * time.Millisecond)
		return err
	}
	var down []uint16
	defer func() {
		for i := len(down) - 1; i >= 0; i-- {
			if down[i] != 0x12 {
				step(inVk(down[i], true))
			}
		}
		for _, m := range down {
			if m == 0x12 {
				step(inVk(m, true))
			}
		}
	}()
	for _, m := range mods {
		down = append(down, m)
		if err := step(inVk(m, false)); err != nil {
			return inBlocked("the input")
		}
	}
	err = step(inVk(key, false))
	e := step(inVk(key, true))
	if e != nil {
		e = step(inVk(key, true))
	}
	if err == nil {
		err = e
	}
	if err != nil {
		return inBlocked("the input")
	}
	return "pressed: " + combo
}

func sysMouse(arg string) string {
	f := strings.Fields(strings.ToLower(arg))
	if len(f) == 0 {
		return "usage: move dx dy | to x y | click | rclick | dclick | scroll n | pos"
	}
	switch f[0] {
	case "click", "rclick", "dclick", "mclick", "ldown", "scroll":
		if fgElevated() {
			return elLockedFg
		}
	}
	nums := func(n int) ([]int, bool) {
		if len(f) != n+1 {
			return nil, false
		}
		out := make([]int, n)
		for i := range out {
			v, err := strconv.Atoi(f[i+1])
			if err != nil {
				return nil, false
			}
			out[i] = v
		}
		return out, true
	}
	click := func(down, up uint32, times int) string {
		var ins []inInput
		for i := 0; i < times; i++ {
			ins = append(ins, inMouseIn(0, 0, 0, down), inMouseIn(0, 0, 0, up))
		}
		if err := inSend(ins); err != nil {
			return inBlocked("the click")
		}
		return "done"
	}
	switch f[0] {
	case "move":
		v, ok := nums(2)
		if !ok {
			return "usage: move dx dy"
		}
		var p struct{ x, y int32 }
		if r, _, _ := inProcGetCursorPos.Call(uintptr(unsafe.Pointer(&p))); r == 0 {
			return inBlocked("reading the mouse position")
		}
		if r, _, _ := inProcSetCursorPos.Call(uintptr(p.x+int32(v[0])), uintptr(p.y+int32(v[1]))); r == 0 {
			return inBlocked("moving the mouse")
		}
		return "done"
	case "to":
		v, ok := nums(2)
		if !ok {
			return "usage: to x y"
		}
		vx, vy, vw, vh := scrArea(0)
		x, y := inClamp(v[0], v[1], vx, vy, vw, vh)
		if r, _, _ := inProcSetCursorPos.Call(uintptr(x), uintptr(y)); r == 0 {
			return inBlocked("moving the mouse")
		}
		return "done"
	case "click":
		return click(inMouseLeftDown, inMouseLeftUp, 1)
	case "rclick":
		return click(inMouseRightDown, inMouseRightUp, 1)
	case "dclick":
		return click(inMouseLeftDown, inMouseLeftUp, 2)
	case "mclick":
		return click(inMouseMidDown, inMouseMidUp, 1)
	case "ldown", "lup":
		fl := uint32(inMouseLeftDown)
		if f[0] == "lup" {
			fl = inMouseLeftUp
		}
		if err := inSend([]inInput{inMouseIn(0, 0, 0, fl)}); err != nil {
			return inBlocked("the mouse button")
		}
		return "done"
	case "scroll":
		v, ok := nums(1)
		if !ok {
			return "usage: scroll n"
		}
		if err := inSend([]inInput{inMouseIn(0, 0, uint32(int32(v[0]*120)), inMouseWheel)}); err != nil {
			return inBlocked("the input")
		}
		return "done"
	case "pos":
		var p struct{ x, y int32 }
		if r, _, err := inProcGetCursorPos.Call(uintptr(unsafe.Pointer(&p))); r == 0 {
			return "error: GetCursorPos: " + err.Error()
		}
		return fmt.Sprintf("cursor: %d %d", p.x, p.y)
	}
	return "unknown mouse command: " + f[0]
}

func sysMedia(arg string) string {
	var vk byte
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "play", "pause":
		vk = 0xB3
	case "next":
		vk = 0xB0
	case "prev":
		vk = 0xB1
	case "stop":
		vk = 0xB2
	default:
		return "usage: play|pause|next|prev|stop"
	}
	if err := tapKey(vk); err != nil {
		return inBlocked("the key")
	}
	return "done"
}

func inModName(vk uint16) string {
	switch vk {
	case 0x5B, 0x5C:
		return "Win"
	case 0xA2, 0xA3:
		return "Ctrl"
	case 0xA4, 0xA5:
		return "Alt"
	}
	return "Shift"
}

func sysMonitor(arg string) string {
	switch a := strings.ToLower(strings.TrimSpace(arg)); a {
	case "on", "off":
		return pwMonitor(a == "on")
	}
	return "usage: on|off"
}

func sysIdle() int {
	li := struct{ size, time uint32 }{size: 8}
	if r, _, _ := inProcGetLastInput.Call(uintptr(unsafe.Pointer(&li))); r == 0 {
		return -1
	}
	tick, _, _ := inProcGetTickCount.Call()
	return int(uint32(tick)-li.time) / 1000
}

package main

import (
	"fmt"
	"strconv"
	"strings"
)

var inKeyNames = map[string]uint16{
	"win": 0x5B, "ctrl": 0x11, "alt": 0x12, "shift": 0x10,
	"windows": 0x5B, "super": 0x5B, "cmd": 0x5B, "control": 0x11, "ctl": 0x11, "strg": 0x11, "option": 0x12,
	"lwin": 0x5B, "rwin": 0x5C, "lctrl": 0xA2, "rctrl": 0xA3, "lalt": 0xA4, "ralt": 0xA5, "lshift": 0xA0, "rshift": 0xA1,
	"enter": 0x0D, "return": 0x0D, "esc": 0x1B, "escape": 0x1B, "space": 0x20, "tab": 0x09, "backspace": 0x08,
	"delete": 0x2E, "del": 0x2E, "insert": 0x2D, "ins": 0x2D, "home": 0x24, "end": 0x23,
	"pageup": 0x21, "pgup": 0x21, "pagedown": 0x22, "pgdn": 0x22,
	"left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28, "printscreen": 0x2C, "prtsc": 0x2C,
	"capslock": 0x14, "numlock": 0x90, "scrolllock": 0x91, "pause": 0x13, "menu": 0x5D, "apps": 0x5D,
	"multiply": 0x6A, "add": 0x6B, "subtract": 0x6D, "decimal": 0x6E, "divide": 0x6F,
	"plus": 0xBB, "equals": 0xBB, "minus": 0xBD, "comma": 0xBC, "period": 0xBE, "slash": 0xBF, "semicolon": 0xBA,
	"quote": 0xDE, "grave": 0xC0, "backtick": 0xC0, "lbracket": 0xDB, "rbracket": 0xDD, "backslash": 0xDC,
	"mute": 0xAD, "volumedown": 0xAE, "volumeup": 0xAF, "next": 0xB0, "prev": 0xB1, "stop": 0xB2, "playpause": 0xB3,
}

var inPunct = map[byte]uint16{';': 0xBA, '=': 0xBB, ',': 0xBC, '-': 0xBD, '.': 0xBE, '/': 0xBF, '`': 0xC0,
	'[': 0xDB, '\\': 0xDC, ']': 0xDD, '\'': 0xDE, '*': 0x6A}

func inParseCombo(s string) ([]uint16, error) {
	var out []uint16
	for _, p := range strings.Split(strings.ToLower(strings.TrimSpace(s)), "+") {
		p = strings.TrimSpace(p)
		bad := fmt.Errorf("unknown key %q", p)
		switch vk, ok := inKeyNames[p]; {
		case ok:
			out = append(out, vk)
		case len(p) == 1 && (p[0] >= 'a' && p[0] <= 'z' || p[0] >= '0' && p[0] <= '9'):
			out = append(out, uint16(strings.ToUpper(p)[0]))
		case len(p) == 1 && inPunct[p[0]] != 0:
			out = append(out, inPunct[p[0]])
		case len(p) == 4 && strings.HasPrefix(p, "num") && p[3] >= '0' && p[3] <= '9':
			out = append(out, 0x60+uint16(p[3]-'0'))
		case len(p) >= 2 && len(p) <= 3 && p[0] == 'f':
			n, err := strconv.Atoi(p[1:])
			if err != nil || n < 1 || n > 24 {
				return nil, bad
			}
			out = append(out, uint16(0x6F+n))
		default:
			return nil, bad
		}
	}
	return out, nil
}

func inChunks(text string, n int) []string {
	var out []string
	r := []rune(text)
	for len(r) > n {
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	if len(r) > 0 || len(out) == 0 {
		out = append(out, string(r))
	}
	return out
}

func inClamp(x, y, vx, vy, vw, vh int) (int, int) {
	return max(vx, min(x, vx+vw-1)), max(vy, min(y, vy+vh-1))
}

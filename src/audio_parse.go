package main

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

const (
	volMuteNone = iota
	volMuteOn
	volMuteOff
	volMuteToggle
)

func volParseArg(arg string, cur float32) (target float32, mute int, show bool, err error) {
	target = -1
	s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(arg)), "%")
	switch s {
	case "", "?":
		return target, volMuteNone, true, nil
	case "mute":
		return target, volMuteOn, false, nil
	case "unmute":
		return target, volMuteOff, false, nil
	case "m":
		return target, volMuteToggle, false, nil
	case "up", "+":
		s = "+10"
	case "down", "-":
		s = "-10"
	}
	n, e := strconv.ParseFloat(s, 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return target, volMuteNone, false, errors.New("usage: /vol [0..100 | +N | -N | up | down | mute | unmute | m]")
	}
	if s[0] == '+' || s[0] == '-' {
		n += float64(cur) * 100
	}
	return float32(math.Min(100, math.Max(0, n)) / 100), volMuteNone, false, nil
}

func volExact(s string) (int, bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "%")
	if s == "" || s[0] < '0' || s[0] > '9' {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0 && n <= 100
}

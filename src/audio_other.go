//go:build !windows

package main

import (
	"fmt"
	"runtime"
)

func sysVol(arg string) string {
	target, mute, _, err := volParseArg(arg, 0.5)
	if err != nil {
		return err.Error()
	}
	switch runtime.GOOS {
	case "darwin":
		if target >= 0 {
			spawn("osascript", "-e", fmt.Sprintf("set volume output volume %d", int(target*100+0.5)))
		}
		switch mute {
		case volMuteOn:
			spawn("osascript", "-e", "set volume output muted true")
		case volMuteOff:
			spawn("osascript", "-e", "set volume output muted false")
		case volMuteToggle:
			spawn("osascript", "-e", "set volume output muted (not (output muted of (get volume settings)))")
		}
	case "linux":
		if target >= 0 {
			spawn("pactl", "set-sink-volume", "@DEFAULT_SINK@", fmt.Sprintf("%d%%", int(target*100+0.5)))
		}
		if mute != volMuteNone {
			v := map[int]string{volMuteOn: "1", volMuteOff: "0", volMuteToggle: "toggle"}[mute]
			spawn("pactl", "set-sink-mute", "@DEFAULT_SINK@", v)
		}
	}
	if target >= 0 {
		return fmt.Sprintf("volume: %d%%", int(target*100+0.5))
	}
	return "ok"
}

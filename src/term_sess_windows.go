//go:build windows

package main

import "errors"

const tssNL = "\r\n"

var tssKindList = []string{"cmd", "ps"}

func tssSpawn(kind string) (args, env []string, init string, err error) {
	switch kind {
	case "cmd":
		return []string{sys32("cmd"), "/Q", "/D", "/K"}, nil, "chcp 65001>nul" + tssNL, nil
	case "ps":
		return []string{sys32("powershell"), "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", "-"}, nil,
			"[Console]::InputEncoding=[Text.Encoding]::UTF8;[Console]::OutputEncoding=[Text.Encoding]::UTF8;$OutputEncoding=[Text.Encoding]::UTF8;$ProgressPreference='SilentlyContinue'" + tssNL, nil
	}
	return nil, nil, "", errors.New("unknown session type")
}

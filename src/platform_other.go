//go:build !windows

package main

import ()

func singleInstance() bool { return true }
func setLowPriority()      {}

func autostartEnable() string {
	return "autostart is available in the Windows build only"
}
func autostartDisable() string {
	return "autostart is available in the Windows build only"
}
func autostartStatus() bool { return false }
func autostartOn() bool     { return false }
func autostartExists() bool { return false }
func asRunRefresh()         {}
func machineGUID() string   { return "" }

func releaseInstance() {}

func setEco(on bool) {}

func migrateAutostart() {}

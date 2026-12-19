//go:build !windows

package main

func micMute(arg string) string             { return dvOnlyWin }
func privacyToggle(kind, arg string) string { return dvOnlyWin }
func wifiRadio(arg string) string           { return dvOnlyWin }
func wifiDisconnect() string                { return dvOnlyWin }
func airplaneMode(arg string) string        { return dvOnlyWin }

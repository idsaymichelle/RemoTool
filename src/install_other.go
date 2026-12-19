//go:build !windows

package main

func instHandOver() bool { return false }
func instRemoveSource()  {}
func instLegacyClean()   {}
func uninstallExtras()   {}

//go:build !windows

package main

func asDetect() (st [4]asStat) { return st }
func asApply(asMask) string    { return tsOnlyWindows }
func asApprove()               {}
func asFolderDisable() string  { return "" }
func asFolderRefresh()         {}
func asFolderOn() bool         { return false }

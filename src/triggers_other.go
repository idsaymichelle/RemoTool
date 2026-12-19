//go:build !windows

package main

func trgPlatformStart() {}

func trgListProcs() []ProcInfo { return listProcs() }

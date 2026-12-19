//go:build !pprof

package main

func cpuProfile(chatID int64, sec int) {
	post(chatID, "Profiling is available only in builds with <code>-tags pprof</code>.", "")
}

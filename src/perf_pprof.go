//go:build pprof

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"time"
)

func cpuProfile(chatID int64, sec int) {
	sec = min(max(sec, 1), 60)
	p := filepath.Join(filesDir, "cpu-"+time.Now().Format("150405")+".pprof")
	f, err := os.Create(p)
	if err != nil {
		post(chatID, "error: "+esc(err.Error()), "")
		return
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		f.Close()
		os.Remove(p)
		post(chatID, "A profile is already being recorded", "")
		return
	}
	post(chatID, fmt.Sprintf("⏱ Recording CPU profile for %d s…", sec), "")
	time.Sleep(time.Duration(sec) * time.Second)
	pprof.StopCPUProfile()
	f.Close()
	if sendFile("sendDocument", "document", chatID, p, esc("go tool pprof "+filepath.Base(p))) == nil {
		os.Remove(p)
	}
}

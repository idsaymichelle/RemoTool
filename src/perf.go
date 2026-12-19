package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"sync/atomic"
	"time"
)

var (
	startedAt   = time.Now()
	updCount    atomic.Int64
	updNanos    atomic.Int64
	updMaxNanos atomic.Int64
)

func tuneRuntime() {
	runtime.GOMAXPROCS(min(runtime.NumCPU(), 2))
	debug.SetGCPercent(50)
}

func applyMemoryLimit() {
	if mb := settingInt("perf.memory_limit"); mb > 0 {
		debug.SetMemoryLimit(int64(mb) << 20)
	} else {
		debug.SetMemoryLimit(1<<63 - 1)
	}
}

func trackUpdate(start time.Time) {
	d := time.Since(start).Nanoseconds()
	updCount.Add(1)
	updNanos.Add(d)
	for {
		m := updMaxNanos.Load()
		if d <= m || updMaxNanos.CompareAndSwap(m, d) {
			return
		}
	}
}

func selfRSS() uint64 {
	pid := os.Getpid()
	for _, p := range listProcs() {
		if p.PID == pid {
			return p.MemBytes
		}
	}
	return 0
}

func perfText() string {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	n := updCount.Load()
	avg := time.Duration(0)
	if n > 0 {
		avg = time.Duration(updNanos.Load() / n)
	}
	age := "—"
	if t := snapAt.Load(); t > 0 {
		age = time.Since(time.Unix(0, t)).Round(100 * time.Millisecond).String()
	}
	return fmt.Sprintf("⚡ Performance\n"+
		"Uptime:          %s\n"+
		"Memory (RSS):    %s\n"+
		"Go heap:         %s (from OS %s)\n"+
		"GC cycles:       %d\n"+
		"Goroutines:      %d\n"+
		"Go threads:      %d\n"+
		"Updates:         %d\n"+
		"Avg handler:     %v\n"+
		"Max handler:     %v\n"+
		"Send queue:      %d\n"+
		"Bus drops:       %d\n"+
		"Sampler:         every %v\n"+
		"Last sample:     %s ago\n"+
		"Memory limit:    %s\n"+
		"Eco mode:        %s\n\n"+
		"/perf cpu 10 — CPU profile for 10 s",
		time.Since(startedAt).Round(time.Second), human(float64(selfRSS())),
		human(float64(m.HeapInuse)), human(float64(m.Sys)), m.NumGC,
		runtime.NumGoroutine(), runtime.GOMAXPROCS(0),
		n, avg.Round(time.Microsecond), time.Duration(updMaxNanos.Load()).Round(time.Microsecond),
		outPending.Load(), bus.drops.Load(),
		sampleInterval(), age,
		map[bool]string{true: strconv.Itoa(settingInt("perf.memory_limit")) + " MB", false: "none"}[settingInt("perf.memory_limit") > 0],
		map[bool]string{true: "on", false: "off"}[settingBool("perf.eco")])
}

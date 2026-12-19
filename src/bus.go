package main

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

type Event struct {
	Topic string
	At    time.Time
	Text  string
	Data  map[string]any
}

type eventBus struct {
	mu    sync.RWMutex
	subs  map[string][]chan Event
	drops atomic.Int64
}

var bus = &eventBus{subs: map[string][]chan Event{}}

func (b *eventBus) Sub(topic string, buf int) <-chan Event {
	ch := make(chan Event, buf)
	b.mu.Lock()
	b.subs[topic] = append(b.subs[topic], ch)
	b.mu.Unlock()
	return ch
}

func (b *eventBus) HasSubs(topic string) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs[topic]) > 0
}

func (b *eventBus) Pub(e Event) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.subs[e.Topic] {
		select {
		case ch <- e:
		default:
			b.drops.Add(1)
		}
	}
}

var (
	lastSnap   atomic.Pointer[SysSnapshot]
	snapAt     atomic.Int64
	screenLock atomic.Bool
)

func sysSnapshot() SysSnapshot {
	if p := lastSnap.Load(); p != nil && time.Since(time.Unix(0, snapAt.Load())) < 5*time.Second {
		return *p
	}
	return sampleNow()
}

func sampleNow() SysSnapshot {
	s := readSnapshot()
	lastSnap.Store(&s)
	snapAt.Store(time.Now().UnixNano())
	return s
}

var (
	liveUntil   atomic.Int64
	samplerWake = make(chan struct{}, 1)
)

func samplerLive() {
	liveUntil.Store(time.Now().Add(2 * time.Minute).Unix())
	select {
	case samplerWake <- struct{}{}:
	default:
	}
}

func samplerKick() {
	select {
	case samplerWake <- struct{}{}:
	default:
	}
}

func samplerBusy() bool {
	return time.Now().Unix() < liveUntil.Load() || scWantsMetrics() || ckWantsSampler()
}

func sampleInterval() time.Duration {
	d := settingDur("sampler.interval")
	if runtime.GOOS != "windows" && d < 5*time.Second {
		d = 5 * time.Second
	}
	if !samplerBusy() && d < time.Minute {
		d = time.Minute
	}
	if screenLock.Load() {
		d *= 5
	}
	if p := lastSnap.Load(); p != nil && p.BatPercent >= 0 && p.BatPercent < 20 && !p.BatCharging {
		d *= 3
	}
	return d
}

var (
	tickHooks    []func(ms []Metric, now time.Time)
	lastHistSave = time.Now()
)

func histPath() string { return filepath.Join(dataDir(), "remotool.hist") }

type sampleTick struct {
	ms  []Metric
	now time.Time
}

var tickQ = make(chan sampleTick, 4)

func tickWorker() {
	for t := range tickQ {
		for _, h := range tickHooks {
			func() {
				defer func() {
					if r := recover(); r != nil {
						logf("tick hook panic: %v", r)
					}
				}()
				h(t.ms, t.now)
			}()
		}
	}
}

func samplerLoop() {
	safeGo(tickWorker)
	if err := histLoad(histPath()); err != nil && !os.IsNotExist(err) {
		logf("history not loaded: %v", err)
	}
	readSnapshot()
	time.Sleep(time.Second)
	wait := time.NewTimer(time.Hour)
	wait.Stop()
	for {
		s := sampleNow()
		ms := baseMetrics(s)
		for _, src := range metricSources {
			ms = src(ms)
		}
		lastMetrics.Store(&ms)
		now := time.Now()
		histRecord(ms, now)
		select {
		case tickQ <- sampleTick{ms, now}:
		default:
		}
		if now.Sub(lastHistSave) > 5*time.Minute {
			lastHistSave = now
			if err := histSave(histPath()); err != nil {
				logf("history: %v", err)
			}
		}
		if bus.HasSubs("metrics") {
			bus.Pub(Event{Topic: "metrics", Data: map[string]any{"snap": s, "metrics": ms}})
		}
		wait.Reset(sampleInterval())
		select {
		case <-wait.C:
		case <-samplerWake:
			wait.Stop()
		}
	}
}

func baseMetrics(s SysSnapshot) []Metric {
	ms := []Metric{{Key: "cpu", Unit: "%", Value: s.CPUPercent}}
	if s.MemTotal > 0 {
		ms = append(ms, Metric{"mem.used%", "%", pct(s.MemUsed, s.MemTotal)}, Metric{"mem.used", "B", float64(s.MemUsed)})
	}
	if s.DiskTotal > 0 {
		ms = append(ms, Metric{"disk.used%", "%", pct(s.DiskUsed, s.DiskTotal)})
	}
	if s.BatPercent >= 0 {
		ch := 0.0
		if s.BatCharging {
			ch = 1
		}
		ms = append(ms, Metric{"battery", "%", float64(s.BatPercent)}, Metric{"battery.charging", "", ch})
	}
	if idle := sysIdle(); idle >= 0 {
		ms = append(ms, Metric{"idle", "s", float64(idle)})
	}
	return ms
}

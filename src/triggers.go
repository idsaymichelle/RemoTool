package main

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

func pcEmit(name, text string, data map[string]any) {
	d := make(map[string]any, len(data)+1)
	for k, v := range data {
		d[k] = v
	}
	d["event"] = name
	bus.Pub(Event{Topic: "pc", Text: text, Data: d})
}

func trgGo(f func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logf("triggers: panic: %v", r)
			}
		}()
		f()
	}()
}

func trgEmit(name, text string, data map[string]any) {
	switch name {
	case "session.lock":
		screenLock.Store(true)
	case "session.unlock", "session.logon", "power.resume":
		screenLock.Store(false)
	}
	trgGo(func() { pcEmit(name, text, data) })
}

func pcEventCatalog() []struct{ Name, Title string } {
	return []struct{ Name, Title string }{
		{"session.lock", "Screen locked"},
		{"session.unlock", "Screen unlocked"},
		{"session.logon", "Signed in"},
		{"usb.add", "USB connected"},
		{"usb.remove", "USB disconnected"},
		{"power.resume", "PC woke up"},
		{"power.ac", "Running on AC power"},
		{"power.battery", "Running on battery"},
		{"display.off", "Display turned off"},
		{"display.on", "Display turned on"},
		{"battery.level", "Battery level changed"},
		{"battery.low", "Battery low"},
		{"net.change", "Network changed"},
		{"net.down", "Internet lost"},
		{"net.up", "Internet is back"},
		{"wifi.connect", "Wi-Fi connected"},
		{"wifi.disconnect", "Wi-Fi disconnected"},
		{"window.focus", "Active window changed"},
		{"app.installed", "App installed"},
		{"app.removed", "App removed"},
		{"update.reboot", "Update needs a restart"},
		{"check.fail", "A check finds a problem"},
		{"proc.start", "Process started"},
		{"proc.stop", "Process ended"},
		{"idle", "User is idle"},
		{"user.back", "User is back"},
		{"clipboard.change", "Clipboard changed"},
		{"file.new", "New file in folder"},
		{"file.change", "File in folder changed"},
	}
}

type trgDebouncer struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (d *trgDebouncer) Allow(key string, now time.Time, gap time.Duration) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, ok := d.last[key]; ok && now.Sub(t) < gap {
		return false
	}
	if d.last == nil {
		d.last = map[string]time.Time{}
	}
	d.last[key] = now
	return true
}

type trgTrail struct {
	mu    sync.Mutex
	t     *time.Timer
	first time.Time
	f     func()
}

func (d *trgTrail) Kick(gap, maxWait time.Duration, f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	d.f = f
	if d.t != nil {
		if now.Sub(d.first) < maxWait && d.t.Stop() {
			d.t.Reset(min(gap, maxWait-now.Sub(d.first)))
		}
		return
	}
	d.first = now
	d.t = time.AfterFunc(gap, func() {
		d.mu.Lock()
		f := d.f
		d.t = nil
		d.mu.Unlock()
		f()
	})
}

type trgGate struct {
	on atomic.Bool
	ch chan struct{}
}

func newTrgGate() *trgGate { return &trgGate{ch: make(chan struct{}, 1)} }

func (g *trgGate) Set(on bool) {
	g.on.Store(on)
	if on {
		select {
		case g.ch <- struct{}{}:
		default:
		}
	}
}

func (g *trgGate) Wait(d time.Duration) bool {
	for !g.on.Load() {
		<-g.ch
	}
	time.Sleep(d)
	return g.on.Load()
}

var trgIdleGate, trgNetGate = newTrgGate(), newTrgGate()

func trgWantIdle(on bool) { trgIdleGate.Set(on) }

func trgWantNet(on bool) { trgNetGate.on.Store(on) }

var trgNetIsDown atomic.Bool

func trgNetEvery() time.Duration {
	if trgNetIsDown.Load() {
		return 30 * time.Second
	}
	if trgNetGate.on.Load() {
		return time.Minute
	}
	return 5 * time.Minute
}

func trgAnyUp(addrs []string, dial func(string) bool) bool {
	ch := make(chan bool, len(addrs))
	for _, a := range addrs {
		go func() { ch <- dial(a) }()
	}
	for range addrs {
		if <-ch {
			return true
		}
	}
	return false
}

var trgProbeAddrs = []string{"api.telegram.org:443", "1.1.1.1:53", "8.8.8.8:53"}

const (
	trgIdleSec    = 300
	trgBatteryLow = 15
)

func trgIdleStep(wasIdle bool, idleSec, thr int) (nowIdle bool, ev string) {
	switch {
	case idleSec < 0:
		return wasIdle, ""
	case !wasIdle && idleSec >= thr:
		return true, "idle"
	case wasIdle && idleSec < thr:
		return false, "user.back"
	}
	return wasIdle, ""
}

func trgBatteryStep(prev, cur, thr int) bool {
	return cur >= 0 && cur <= 100 && cur < thr && (prev < 0 || prev >= thr)
}

func trgNetStep(prev int, up bool) (next int, ev string) {
	next = 2
	if up {
		next = 1
	}
	switch {
	case prev == 0 || prev == next:
		return next, ""
	case up:
		return next, "net.up"
	}
	return next, "net.down"
}

func trgChanged(prev *int, cur int) bool {
	old := *prev
	*prev = cur
	return old >= 0 && old != cur
}

func trgProcMap(ps []ProcInfo) map[int]string {
	m := make(map[int]string, len(ps))
	for _, p := range ps {
		m[p.PID] = p.Name
	}
	return m
}

func trgProcDelta(prev, cur map[int]string) (started, stopped []ProcInfo) {
	for pid, n := range cur {
		if pn, ok := prev[pid]; !ok || pn != n {
			started = append(started, ProcInfo{PID: pid, Name: n})
		}
	}
	for pid, n := range prev {
		if cn, ok := cur[pid]; !ok || cn != n {
			stopped = append(stopped, ProcInfo{PID: pid, Name: n})
		}
	}
	byPID := func(s []ProcInfo) { sort.Slice(s, func(i, j int) bool { return s[i].PID < s[j].PID }) }
	byPID(started)
	byPID(stopped)
	return
}

func trgDiffSet(prev, cur map[string]string) (added, removed []string) {
	for k, n := range cur {
		if _, ok := prev[k]; !ok {
			added = append(added, n)
		}
	}
	for k, n := range prev {
		if _, ok := cur[k]; !ok {
			removed = append(removed, n)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return
}

var trgProcWant atomic.Bool

func trgWantProcs(on bool) { trgProcWant.Store(on) }

func trgProcLoop() {
	var prev map[int]string
	for {
		time.Sleep(3 * time.Second)
		if !trgProcWant.Load() {
			prev = nil
			continue
		}
		ps := trgListProcs()
		if len(ps) == 0 {
			continue
		}
		cur := trgProcMap(ps)
		if prev != nil {
			st, sp := trgProcDelta(prev, cur)
			for _, p := range st {
				pcEmit("proc.start", "", map[string]any{"exe": p.Name, "pid": p.PID})
			}
			for _, p := range sp {
				pcEmit("proc.stop", "", map[string]any{"exe": p.Name, "pid": p.PID})
			}
		}
		prev = cur
	}
}

func trgIdleLoop() {
	was := false
	for {
		if !trgIdleGate.Wait(15 * time.Second) {
			was = false
			continue
		}
		s := sysIdle()
		var ev string
		if was, ev = trgIdleStep(was, s, trgIdleSec); ev != "" {
			d := map[string]any{}
			if ev == "idle" {
				d["sec"] = s
			}
			pcEmit(ev, "", d)
		}
	}
}

func startTriggers() {
	trgGo(trgIdleLoop)
	trgGo(trgProcLoop)
	trgPlatformStart()
}

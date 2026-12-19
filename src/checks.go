package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ckInfo = 1
	ckWarn = 2
	ckCrit = 3
)

type Check struct {
	ID       string   `json:"id"`
	Kind     string   `json:"k"`
	Name     string   `json:"n,omitempty"`
	Target   string   `json:"t,omitempty"`
	Mode     string   `json:"m,omitempty"`
	Text     string   `json:"x,omitempty"`
	Shell    string   `json:"sh,omitempty"`
	Cmd      string   `json:"cmd,omitempty"`
	Ch       string   `json:"ch,omitempty"`
	Src      string   `json:"src,omitempty"`
	Unit     string   `json:"u,omitempty"`
	Thr      float64  `json:"thr,omitempty"`
	Crit     *float64 `json:"crit,omitempty"`
	Num      int      `json:"num,omitempty"`
	N        int      `json:"cnt,omitempty"`
	Win      int      `json:"win,omitempty"`
	TLS      int      `json:"tls,omitempty"`
	Ms       int      `json:"ms,omitempty"`
	Timeout  int      `json:"to,omitempty"`
	Lvl      int      `json:"lvl,omitempty"`
	Interval int      `json:"int"`
	Fails    int      `json:"f"`
	Sev      int      `json:"sev"`
	Remind   int      `json:"rem"`
	Paused   bool     `json:"p,omitempty"`
	Snooze   int64    `json:"sn,omitempty"`
	Auto     bool     `json:"auto,omitempty"`
	CmdAuto  bool     `json:"cauto,omitempty"`
	Shot     bool     `json:"shot,omitempty"`
	Top      bool     `json:"top,omitempty"`
	Reboot   bool     `json:"reboot,omitempty"`
	By       int64    `json:"by,omitempty"`
	Steps    []Step   `json:"steps,omitempty"`
	Recover  *float64 `json:"rec,omitempty"`
}

type ckStore struct {
	Next   int     `json:"next"`
	Off    bool    `json:"off,omitempty"`
	Digest string  `json:"digest,omitempty"`
	Checks []Check `json:"checks"`
}

type ckHist struct {
	R [][2]int64 `json:"r"`
	B [][3]int64 `json:"b"`
}

type chkRes struct {
	Lvl      int
	Val, Why string
}

type chkRT struct {
	known, firing, sent, ack, flap, escalated, running bool
	fails, oks, failLvl, lvl, fireFails, epoch, last   int
	emitted                                            int
	val, why, err                                      string
	at, since, next, remind, actAt, stepsAt            time.Time
	msgID                                              int64
	changes                                            []time.Time
}

var (
	ckMu        sync.Mutex
	ck          ckStore
	ckRTs       = map[string]*chkRT{}
	ckHists     = map[string]*ckHist{}
	ckHistDirty bool
	ckHistSaved time.Time
	ckCfgDirty  bool
	ckDigestAt  time.Time
	ckWake      = make(chan struct{}, 1)
	ckSem       = make(chan struct{}, 4)
	ckOnce      sync.Once

	ckMetricsFn = func() []Metric {
		if m := metricsNow(); len(m) > 0 {
			return m
		}
		return baseMetrics(sysSnapshot())
	}
	ckSvcsFn   = func() []tkSvc { return tkSvcs() }
	ckProcsFn  = func() []ProcInfo { return prProcs() }
	ckShellFn  = ckShell
	ckPingFn   = ckPing
	ckEvlFn    = ckEvlQuery
	ckRebootFn = invPendingReboot
	ckSvcActFn = tkSvcAct
	ckKillFn   = func(pid int) bool { return prKill(pid) }
	ckShotFn   = func(chat int64) { scrShot(chat, 0) }
	ckTopFn    = func() string { return topCPUText(5) }
	ckHTTP     *http.Client
	ckDialFn   = func(addr string, d time.Duration) error {
		c, err := net.DialTimeout("tcp", addr, d)
		if err == nil {
			c.Close()
		}
		return err
	}
)

func ckN(n int, one, few, many string) string {
	switch {
	case n%100 >= 11 && n%100 <= 14:
		return many
	case n%10 == 1:
		return one
	case n%10 >= 2 && n%10 <= 4:
		return few
	}
	return many
}

func ckDefault(kind string) Check {
	c := Check{Kind: kind, Interval: 60, Fails: 3, Sev: ckWarn, Remind: 240}
	switch kind {
	case "cpu", "mem":
		c.Thr = 90
	case "disk":
		c.Thr, c.Unit = 10, "%"
	case "bat":
		c.Thr = 20
	case "svc":
		c.Fails, c.Mode = 2, "run"
	case "proc":
		c.Fails, c.Mode = 2, "run"
	case "http":
		c.Fails, c.Timeout = 2, 10
	case "evlog":
		c.Interval, c.Win, c.N, c.Ch, c.Lvl = 300, 15, 1, "System", 2
	case "script":
		c.Interval, c.Timeout, c.Shell = 900, 30, "cmd"
	case "file":
		c.Interval, c.Mode = 900, "exists"
	case "reboot":
		c.Interval, c.Fails, c.Sev = 3600, 1, ckInfo
	}
	return c
}

func ckIsMetric(k string) bool {
	return k == "cpu" || k == "mem" || k == "disk" || k == "bat" || k == "metric"
}

func ckHost(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	return u
}

func ckTitle(c Check) string {
	if c.Name != "" {
		return c.Name
	}
	switch c.Kind {
	case "cpu":
		return "CPU"
	case "mem":
		return "Memory"
	case "disk":
		if c.Target == "" {
			return "Disks"
		}
		return "Disk " + c.Target + ":"
	case "bat":
		return "Battery"
	case "svc":
		return "Service " + c.Target
	case "proc":
		return "App " + c.Target
	case "script":
		return "Script " + trunc(strings.Fields(c.Target + " ")[0], 16)
	case "evlog":
		return "Log " + c.Ch
	case "ping":
		return "Ping " + c.Target
	case "tcp":
		return c.Target + ":" + strconv.Itoa(c.Num)
	case "http":
		return "Site " + ckHost(c.Target)
	case "file":
		return "File " + filepath.Base(c.Target)
	case "reboot":
		return "PC restart"
	case "metric":
		return "Metric " + alName(c.Target)
	}
	return c.Kind
}

func ckIval(sec int) string {
	switch {
	case sec < 60:
		return fmt.Sprintf("%d s", sec)
	case sec < 3600:
		return fmt.Sprintf("%d min", sec/60)
	}
	return fmt.Sprintf("%d h", sec/3600)
}

func ckMin(m int) string {
	switch {
	case m <= 0:
		return "off"
	case m < 60:
		return fmt.Sprintf("every %d min", m)
	case m%60 == 0:
		return fmt.Sprintf("every %d h", m/60)
	}
	return fmt.Sprintf("every %d h %d min", m/60, m%60)
}

func ckSevName(s int) string {
	return map[int]string{ckInfo: "list only", ckWarn: "silent", ckCrit: "with sound"}[s]
}

func ckGB(b float64) string { return strconv.FormatFloat(b/(1<<30), 'f', 1, 64) + " GB" }

func ckCond(c Check) string {
	switch c.Kind {
	case "metric":
		dir := "above"
		if c.Mode == "<" {
			dir = "below"
		}
		s := fmt.Sprintf("%s %s %s", alName(c.Target), dir, alNum(c.Thr))
		if c.Crit != nil {
			s += fmt.Sprintf(" (critical: %s)", alNum(*c.Crit))
		}
		return s
	case "cpu", "mem":
		s := fmt.Sprintf("usage above %s%%", alNum(c.Thr))
		if c.Crit != nil {
			s += fmt.Sprintf(" (critical: %s%%)", alNum(*c.Crit))
		}
		return s
	case "bat":
		s := fmt.Sprintf("charge below %s%%", alNum(c.Thr))
		if c.Crit != nil {
			s += fmt.Sprintf(" (critical: %s%%)", alNum(*c.Crit))
		}
		return s
	case "disk":
		u := "%"
		if c.Unit == "GB" {
			u = " GB"
		}
		s := fmt.Sprintf("free space below %s%s", alNum(c.Thr), u)
		if c.Crit != nil {
			s += fmt.Sprintf(" (critical: %s%s)", alNum(*c.Crit), u)
		}
		return s
	case "svc":
		if c.Mode == "stop" {
			return "the service must be stopped"
		}
		return "the service must be running"
	case "proc":
		if c.Mode == "stop" {
			return "the app must not be running"
		}
		return "the app must be running"
	case "script":
		switch c.Mode {
		case "bad":
			return "the script output contains \"" + trunc(c.Text, 30) + "\""
		case "good":
			return "the script output does not contain \"" + trunc(c.Text, 30) + "\""
		}
		return "the script returned a non-zero code"
	case "evlog":
		s := fmt.Sprintf("%d %s in log %s within %d min", max(c.N, 1), ckN(max(c.N, 1), "event", "events", "events"), c.Ch, c.Win)
		if c.Num > 0 {
			s += fmt.Sprintf(", ID %d", c.Num)
		}
		return s
	case "ping":
		return "the host answers ping"
	case "tcp":
		return "the port is open"
	case "http":
		s := "the site opens"
		if c.Num > 0 {
			s += fmt.Sprintf(" (code %d)", c.Num)
		}
		if c.Text != "" {
			s += ", the page contains \"" + trunc(c.Text, 20) + "\""
		}
		if c.TLS > 0 {
			s += fmt.Sprintf(", certificate valid for at least %d more days", c.TLS)
		}
		if c.Ms > 0 {
			s += fmt.Sprintf(", response faster than %.1f s", float64(c.Ms)/1000)
		}
		return s
	case "file":
		switch c.Mode {
		case "missing":
			return "the file must not exist"
		case "size":
			return fmt.Sprintf("size at most %s MB", alNum(c.Thr))
		case "stale":
			return fmt.Sprintf("the file changes at least once every %d min", c.Win)
		case "new":
			return fmt.Sprintf("the file has not changed in the last %d min", c.Win)
		}
		return "the file or folder exists"
	case "reboot":
		return "the PC is not waiting for a restart"
	}
	return c.Kind
}

var (
	ckSaveMu sync.Mutex
	ckPut    = statePut
)

func ckSave() {
	ckSaveMu.Lock()
	defer ckSaveMu.Unlock()
	ckMu.Lock()
	s := ck
	s.Checks = append([]Check(nil), ck.Checks...)
	ckCfgDirty = false
	ckMu.Unlock()
	ckPut("checks", s)
}

func ckSaveIfDirty() {
	ckMu.Lock()
	d := ckCfgDirty
	ckMu.Unlock()
	if d {
		ckSave()
	}
}

func ckFlushHist(force bool) {
	ckSaveMu.Lock()
	defer ckSaveMu.Unlock()
	ckMu.Lock()
	if !ckHistDirty || (!force && alNow().Sub(ckHistSaved) < 10*time.Minute) {
		ckMu.Unlock()
		return
	}
	cp := map[string]*ckHist{}
	for k, h := range ckHists {
		cp[k] = &ckHist{append([][2]int64(nil), h.R...), append([][3]int64(nil), h.B...)}
	}
	ckHistDirty, ckHistSaved = false, alNow()
	ckMu.Unlock()
	ckPut("checks.h", cp)
}

func ckFind(id string) *Check {
	for i := range ck.Checks {
		if ck.Checks[i].ID == id {
			return &ck.Checks[i]
		}
	}
	return nil
}

func ckRTOf(id string) *chkRT {
	rt := ckRTs[id]
	if rt == nil {
		rt = &chkRT{last: -1}
		ckRTs[id] = rt
	}
	return rt
}

func ckAdd(c Check) string {
	ckMu.Lock()
	if ck.Next < 1 {
		ck.Next = 1
	}
	c.ID = "c" + strconv.Itoa(ck.Next)
	ck.Next++
	ck.Checks = append(ck.Checks, c)
	ckRTOf(c.ID).next = alNow().Add(3 * time.Second)
	ckMu.Unlock()
	ckSave()
	ckKick()
	return c.ID
}

func ckDropBy(id int64) int {
	if id == 0 {
		return 0
	}
	n := 0
	ckMu.Lock()
	for i := range ck.Checks {
		c := &ck.Checks[i]
		if c.By == id && (c.Kind == "script" || c.Cmd != "" || len(c.Steps) > 0 || c.Auto) && !c.Paused {
			c.Paused, c.CmdAuto, c.Auto = true, false, false
			n++
		}
	}
	ckMu.Unlock()
	if n > 0 {
		ckSave()
	}
	return n
}

func ckDelete(id string) bool {
	ckMu.Lock()
	found := false
	for i := range ck.Checks {
		if ck.Checks[i].ID == id {
			ck.Checks = append(ck.Checks[:i], ck.Checks[i+1:]...)
			found = true
			break
		}
	}
	delete(ckRTs, id)
	delete(ckHists, id)
	ckHistDirty = true
	ckMu.Unlock()
	if found {
		ckSave()
		ckFlushHist(true)
	}
	return found
}

func ckMigrate(rules []AlertRule) (cs []Check, left []AlertRule) {
	for _, r := range rules {
		if r.Warn == nil && r.Crit == nil {
			left = append(left, r)
			continue
		}
		kind := map[string]string{"cpu": "cpu", "mem.used%": "mem", "disk.*.used%": "disk", "battery": "bat"}[r.Metric]
		if kind == "" || len(r.Steps) > 0 || (kind == "bat") != (r.Op == "<") {
			kind = "metric"
		}
		c := ckDefault(kind)
		if kind == "metric" {
			c.Target, c.Mode, c.Steps = r.Metric, r.Op, r.Steps
		}
		if r.Recover != nil {
			v := *r.Recover
			if kind == "disk" {
				v = 100 - v
			}
			c.Recover = &v
		}
		thr, crit := r.Warn, r.Crit
		if thr == nil {
			thr, crit, c.Sev = crit, nil, ckCrit
		}
		c.Thr = *thr
		if crit != nil {
			v := *crit
			c.Crit = &v
		}
		if kind == "disk" {
			c.Thr = 100 - c.Thr
			if c.Crit != nil {
				v := 100 - *c.Crit
				c.Crit = &v
			}
		}
		if d := alDur(r.For); d > 0 {
			c.Fails = min(max(int(d/time.Minute), 1), 60)
		} else {
			c.Fails = 1
		}
		c.Remind = int(alDur(r.Repeat) / time.Minute)
		c.Paused = !r.Enabled
		c.ID = "c" + strconv.Itoa(len(cs)+1)
		cs = append(cs, c)
	}
	return
}

func ckSame(a, b Check) bool {
	return a.Kind == b.Kind && strings.EqualFold(a.Target, b.Target) && a.Mode == b.Mode && a.Thr == b.Thr &&
		a.Unit == b.Unit && a.Ch == b.Ch && a.Num == b.Num && a.Text == b.Text
}

func ckAddNew(c Check) bool {
	ckMu.Lock()
	for _, o := range ck.Checks {
		if ckSame(o, c) {
			ckMu.Unlock()
			return false
		}
	}
	ckMu.Unlock()
	ckAdd(c)
	return true
}

func ckSanitize(c *Check) {
	if c.Kind == "script" || c.Cmd != "" || len(c.Steps) > 0 {
		c.Paused = true
	}
	c.CmdAuto, c.Auto, c.Snooze = false, false, 0
}

func ckLoad() {
	var s ckStore
	if !stateGet("checks", &s) {
		alMu.Lock()
		cs, left := ckMigrate(alRules)
		alRules = left
		alMu.Unlock()
		s = ckStore{Next: len(cs) + 1, Checks: cs}
		statePut("checks", s)
		alSave()
	}
	var h map[string]*ckHist
	stateGet("checks.h", &h)
	now := alNow()
	ckSaveMu.Lock()
	defer ckSaveMu.Unlock()
	ckMu.Lock()
	ck = s
	ckRTs = map[string]*chkRT{}
	ckHists = map[string]*ckHist{}
	for k, v := range h {
		if v != nil {
			ckHists[k] = v
		}
	}
	for i, c := range ck.Checks {
		rt := ckRTOf(c.ID)
		rt.next = now.Add(time.Duration(5+i*2) * time.Second)
	}
	ckSetDigest(now)
	ckMu.Unlock()
}

func ckBoot() {
	if flag.Lookup("test.v") != nil {
		return
	}
	ckLoad()
	ckOnce.Do(func() { safeGo(ckLoop) })
	ckKick()
}

func ckWantsSampler() bool {
	ckMu.Lock()
	defer ckMu.Unlock()
	if ck.Off {
		return false
	}
	for _, c := range ck.Checks {
		if c.Kind == "metric" && !c.Paused {
			return true
		}
	}
	return false
}

func ckKick() {
	select {
	case ckWake <- struct{}{}:
	default:
	}
}

func ckMetric(key string) (float64, bool) {
	for _, m := range ckMetricsFn() {
		if m.Key == key {
			return m.Value, true
		}
	}
	return 0, false
}

func ckBand(c Check) float64 {
	switch {
	case c.Kind == "disk" && c.Unit == "GB":
		return max(0.5, c.Thr*0.1)
	case c.Recover != nil && *c.Recover != c.Thr && math.Abs(c.Thr-*c.Recover) < math.Max(math.Abs(c.Thr), 1):
		return math.Abs(c.Thr - *c.Recover)
	case c.Kind == "metric" && math.Abs(c.Thr) > 100:
		return math.Abs(c.Thr) * 0.05
	}
	return 5
}

func ckLevel(c Check, v float64, up bool, prev int) int {
	past := func(t float64) bool {
		if up {
			return v > t
		}
		return v < t
	}
	lvl := 0
	switch {
	case c.Crit != nil && past(*c.Crit):
		lvl = ckCrit
	case past(c.Thr):
		lvl = max(c.Sev, ckInfo)
	}
	hold := func(t float64) bool {
		b := ckBand(c)
		if !up {
			b = -b
		}
		return past(t - b)
	}
	if prev == ckCrit && lvl < ckCrit && c.Crit != nil && hold(*c.Crit) {
		lvl = ckCrit
	}
	if lvl == 0 && prev > 0 && hold(c.Thr) {
		lvl = min(prev, max(c.Sev, ckInfo))
	}
	return lvl
}

func ckEval(c Check, prev int) chkRes {
	sev := c.Sev
	if sev < ckInfo || sev > ckCrit {
		sev = ckWarn
	}
	fail := func(why, val string) chkRes { return chkRes{sev, val, why} }
	ok := func(val string) chkRes { return chkRes{0, val, ""} }
	unk := func(why string) chkRes { return chkRes{-1, "", why} }
	switch c.Kind {
	case "metric":
		ms := alMatch(ckMetricsFn(), c.Target)
		if len(ms) == 0 {
			return unk("no data")
		}
		up := c.Mode != "<"
		w := ms[0]
		for _, m := range ms[1:] {
			if up && m.Value > w.Value || !up && m.Value < w.Value {
				w = m
			}
		}
		val := alVal(w.Value, w.Unit)
		if l := ckLevel(c, w.Value, up, prev); l > 0 {
			return chkRes{l, val, alName(w.Key) + ": " + val}
		}
		return ok(val)
	case "cpu", "mem":
		key, name := "cpu", "CPU load"
		if c.Kind == "mem" {
			key, name = "mem.used%", "Memory in use"
		}
		v, got := ckMetric(key)
		if !got {
			return unk("no data")
		}
		val := alNum(v) + "%"
		if l := ckLevel(c, v, true, prev); l > 0 {
			return chkRes{l, val, fmt.Sprintf("%s at %s", name, val)}
		}
		return ok(val)
	case "bat":
		v, got := ckMetric("battery")
		if !got {
			return unk("no battery")
		}
		val := alNum(v) + "%"
		if ch, _ := ckMetric("battery.charging"); ch >= 0.5 {
			return ok(val + " (charging)")
		}
		if l := ckLevel(c, v, false, prev); l > 0 {
			return chkRes{l, val, "Battery is discharging: " + val}
		}
		return ok(val)
	case "disk":
		return ckEvalDisk(c, prev)
	case "svc":
		for _, s := range ckSvcsFn() {
			if !strings.EqualFold(s.Name, c.Target) && !strings.EqualFold(s.Display, c.Target) {
				continue
			}
			run, stop := s.State == 4, s.State == 1
			if !run && !stop {
				return unk("the service is changing state")
			}
			word := map[bool]string{true: "running", false: "stopped"}[run]
			if c.Mode == "stop" && run {
				return fail(fmt.Sprintf("Service %s is running but must be stopped", s.Display), word)
			}
			if c.Mode != "stop" && stop {
				return fail(fmt.Sprintf("Service %s has stopped", s.Display), word)
			}
			return ok(word)
		}
		return unk("service not found")
	case "proc":
		n, ps := 0, ckProcsFn()
		for _, p := range ps {
			if strings.EqualFold(p.Name, c.Target) || strings.EqualFold(p.Name, c.Target+".exe") {
				n++
			}
		}
		if len(ps) == 0 {
			return unk("no process list")
		}
		val := map[bool]string{true: "running", false: "not running"}[n > 0]
		if c.Mode == "stop" && n > 0 {
			return fail(fmt.Sprintf("App %s is running (%d) but must not be", c.Target, n), val)
		}
		if c.Mode != "stop" && n == 0 {
			return fail(fmt.Sprintf("App %s is not running", c.Target), val)
		}
		return ok(val)
	case "script":
		to := time.Duration(max(c.Timeout, 5)) * time.Second
		out, code, err := ckShellFn(c.Shell, c.Target, to)
		first := trunc(strings.TrimSpace(strings.SplitN(strings.TrimSpace(out), "\n", 2)[0]), 80)
		if errors.Is(err, context.DeadlineExceeded) {
			return fail(fmt.Sprintf("Script did not finish within %d s", int(to.Seconds())), "timeout")
		}
		if err != nil && code < 0 {
			return unk("the script did not start: " + err.Error())
		}
		has := c.Text != "" && strings.Contains(strings.ToLower(out), strings.ToLower(c.Text))
		switch c.Mode {
		case "bad":
			if has {
				return fail(fmt.Sprintf("The script output contains \"%s\"", c.Text), first)
			}
		case "good":
			if !has {
				return fail(fmt.Sprintf("The script output does not contain \"%s\"", c.Text), first)
			}
		default:
			if code != 0 {
				return fail(fmt.Sprintf("Script returned code %d", code), first)
			}
		}
		return ok(first)
	case "evlog":
		n, sample, err := ckEvlFn(c)
		if err != nil {
			return unk(err.Error())
		}
		val := fmt.Sprintf("%d within %d min", n, c.Win)
		if n >= max(c.N, 1) {
			return fail(fmt.Sprintf("Log %s: %d %s within %d min", c.Ch, n, ckN(n, "event", "events", "events"), c.Win), trunc(sample, 100))
		}
		return ok(val)
	case "ping":
		ms, up := ckPingFn(c.Target, 4*time.Second)
		if !up {
			return fail(fmt.Sprintf("%s does not answer ping", c.Target), "no response")
		}
		return ok(fmt.Sprintf("%d ms", ms))
	case "tcp":
		addr := net.JoinHostPort(c.Target, strconv.Itoa(c.Num))
		t0 := alNow()
		if err := ckDialFn(addr, 5*time.Second); err != nil {
			return fail(fmt.Sprintf("Port %d on %s is not responding", c.Num, c.Target), "closed")
		}
		return ok(fmt.Sprintf("open, %d ms", alNow().Sub(t0).Milliseconds()))
	case "http":
		return ckEvalHTTP(c, fail, ok)
	case "file":
		return ckEvalFile(c, fail, ok, unk)
	case "reboot":
		r := ckRebootFn()
		if len(r) > 0 {
			return fail("The PC is waiting for a restart: "+strings.Join(r, ", "), "needed")
		}
		return ok("not needed")
	}
	return unk("unknown type")
}

func ckEvalDisk(c Check, prev int) chkRes {
	type drv struct {
		name        string
		free, total float64
	}
	var ds []drv
	ms := ckMetricsFn()
	for _, m := range ms {
		if l, ok := strings.CutPrefix(m.Key, "disk."); ok && strings.HasSuffix(l, ".free") {
			l = strings.TrimSuffix(l, ".free")
			for _, t := range ms {
				if t.Key == "disk."+l+".total" && t.Value > 0 {
					ds = append(ds, drv{l, m.Value, t.Value})
				}
			}
		}
	}
	if len(ds) == 0 && c.Unit != "GB" {
		for _, m := range ms {
			if m.Key == "disk.used%" {
				ds = append(ds, drv{"", 100 - m.Value, 100})
			}
		}
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].name < ds[j].name })
	worst, wl, wv, parts := "", 0, 1e18, []string{}
	seen, lowV, lowTxt := false, 1e18, ""
	for _, d := range ds {
		if c.Target != "" && !strings.EqualFold(strings.TrimSuffix(c.Target, ":"), d.name) {
			continue
		}
		seen = true
		v := d.free / d.total * 100
		if c.Unit == "GB" {
			v = d.free / (1 << 30)
		}
		txt := fmt.Sprintf("%s %s%%", d.name, alNum(d.free/d.total*100))
		if d.name != "" && d.total > 100 {
			txt = fmt.Sprintf("%s: %s%% (%s)", d.name, alNum(d.free/d.total*100), ckGB(d.free))
		}
		parts = append(parts, txt)
		if l := ckLevel(c, v, false, 0); l > wl || (l == wl && l > 0 && v < wv) {
			wl, wv, worst = l, v, txt
		}
		if v < lowV {
			lowV, lowTxt = v, txt
		}
	}
	if wl == 0 && prev > 0 && seen {
		if l := ckLevel(c, lowV, false, prev); l > 0 {
			wl, worst = l, lowTxt
		}
	}
	if !seen {
		return chkRes{-1, "", "disk not found"}
	}
	if wl > 0 {
		return chkRes{wl, worst, "Disk space is running out: " + worst}
	}
	return chkRes{0, strings.Join(parts, ", "), ""}
}

func ckClient(timeout time.Duration) *http.Client {
	if ckHTTP != nil {
		return ckHTTP
	}
	return &http.Client{Timeout: timeout}
}

func ckEvalHTTP(c Check, fail func(string, string) chkRes, ok func(string) chkRes) chkRes {
	to := time.Duration(max(c.Timeout, 3)) * time.Second
	host := ckHost(c.Target)
	t0 := alNow()
	req, err := http.NewRequest("GET", c.Target, nil)
	if err != nil {
		return chkRes{-1, "", "invalid address"}
	}
	req.Header.Set("User-Agent", "RemoTool-check")
	resp, err := ckClient(to).Do(req)
	if err != nil {
		e := err.Error()
		if i := strings.LastIndex(e, ": "); i >= 0 {
			e = e[i+2:]
		}
		return fail(fmt.Sprintf("Site %s is unreachable: %s", host, trunc(e, 60)), "no response")
	}
	defer resp.Body.Close()
	var body []byte
	if c.Text != "" {
		body, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	} else {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	}
	ms := alNow().Sub(t0).Milliseconds()
	val := fmt.Sprintf("code %d, %d ms", resp.StatusCode, ms)
	if (c.Num > 0 && resp.StatusCode != c.Num) || (c.Num == 0 && resp.StatusCode >= 400) {
		return fail(fmt.Sprintf("Site %s answered with code %d", host, resp.StatusCode), val)
	}
	if c.Text != "" && !strings.Contains(strings.ToLower(string(body)), strings.ToLower(c.Text)) {
		return fail(fmt.Sprintf("The page %s does not contain \"%s\"", host, c.Text), val)
	}
	if c.Ms > 0 && int(ms) > c.Ms {
		return fail(fmt.Sprintf("Site %s is slow to respond: %d ms", host, ms), val)
	}
	if c.TLS > 0 && resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		days := int(resp.TLS.PeerCertificates[0].NotAfter.Sub(alNow()).Hours() / 24)
		val += fmt.Sprintf(", certificate valid for %d more days", days)
		if days < c.TLS {
			return fail(fmt.Sprintf("Certificate of %s expires in %d days", host, days), val)
		}
	}
	return ok(val)
}

func ckTreeSize(p string) int64 {
	var n, files int64
	filepath.WalkDir(p, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if files++; files > 50000 {
			return filepath.SkipAll
		}
		if !d.IsDir() {
			if fi, e := d.Info(); e == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

func ckEvalFile(c Check, fail func(string, string) chkRes, ok func(string) chkRes, unk func(string) chkRes) chkRes {
	name := filepath.Base(c.Target)
	fi, err := os.Stat(c.Target)
	exists := err == nil
	switch c.Mode {
	case "missing":
		if exists {
			return fail(fmt.Sprintf("%s exists but must not", name), "present")
		}
		return ok("absent")
	case "exists":
		if !exists {
			return fail(fmt.Sprintf("%s is missing or was not created", name), "absent")
		}
		return ok("present")
	}
	if !exists {
		return fail(fmt.Sprintf("%s not found", name), "absent")
	}
	switch c.Mode {
	case "size":
		sz := fi.Size()
		if fi.IsDir() {
			sz = ckTreeSize(c.Target)
		}
		mb := float64(sz) / (1 << 20)
		val := alNum(float64(int(mb*10))/10) + " MB"
		if mb > c.Thr {
			return fail(fmt.Sprintf("%s grew to %s (limit %s MB)", name, val, alNum(c.Thr)), val)
		}
		return ok(val)
	case "stale", "new":
		age := alNow().Sub(fi.ModTime())
		val := "changed " + alSpan(age) + " ago"
		lim := time.Duration(c.Win) * time.Minute
		if c.Mode == "stale" && age > lim {
			return fail(fmt.Sprintf("%s has not changed for %s", name, alSpan(age)), val)
		}
		if c.Mode == "new" && age <= lim {
			return fail(fmt.Sprintf("%s changed %s ago", name, alSpan(age)), val)
		}
		return ok(val)
	}
	return unk("unknown condition")
}

func ckShell(shell, code string, timeout time.Duration) (string, int, error) {
	args := ckShellArgs(shell, code)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	hideCmd(c)
	c.Env = childEnv()
	c.WaitDelay = 2 * time.Second
	c.Cancel = func() error {
		if c.Process != nil {
			killTree(c.Process.Pid)
			return c.Process.Kill()
		}
		return nil
	}
	var b strings.Builder
	w := &ckCap{b: &b, mu: new(sync.Mutex)}
	c.Stdout, c.Stderr = w, w
	err := c.Run()
	if ctx.Err() != nil {
		return w.String(), -1, context.DeadlineExceeded
	}
	out := oemDecode([]byte(w.String()))
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out, ee.ExitCode(), nil
	}
	if err != nil {
		return out, -1, err
	}
	return out, 0, nil
}

type ckCap struct {
	b  *strings.Builder
	mu *sync.Mutex
}

func (w *ckCap) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func (w *ckCap) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.b.Len() < 64<<10 {
		w.b.Write(p)
	}
	return len(p), nil
}

func ckHostOK(h string) bool {
	if h == "" || len(h) > 253 || h[0] == '-' {
		return false
	}
	for _, r := range h {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == ':' || r == '_') {
			return false
		}
	}
	return true
}

func ckPing(host string, timeout time.Duration) (int, bool) {
	if !ckHostOK(host) {
		return 0, false
	}
	args := ckPingArgs(host, timeout)
	ctx, cancel := context.WithTimeout(context.Background(), timeout+3*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	hideCmd(c)
	out, err := c.CombinedOutput()
	s := strings.ToLower(string(out))
	if err != nil || !strings.Contains(s, "ttl=") {
		return 0, false
	}
	return ckPingMs(s), true
}

var ckPingRe = regexp.MustCompile(`(\d+)[^\d\s=]{1,3}\s+ttl=`)

func ckPingMs(s string) int {
	m := ckPingRe.FindStringSubmatch(strings.ToLower(s))
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func ckChange(rt *chkRT, now time.Time) bool {
	ckFlapPrune(rt, now)
	rt.changes = append(rt.changes, now)
	was := rt.flap
	rt.flap = len(rt.changes) > 3
	return rt.flap && !was
}

func ckFlapPrune(rt *chkRT, now time.Time) {
	for len(rt.changes) > 0 && now.Sub(rt.changes[0]) > 30*time.Minute {
		rt.changes = rt.changes[1:]
	}
	if len(rt.changes) <= 3 {
		rt.flap = false
	}
}

func ckRecord(id string, now time.Time, lvl int) {
	h := ckHists[id]
	if h == nil {
		h = &ckHist{}
		ckHists[id] = h
	}
	h.R = append(h.R, [2]int64{now.Unix(), int64(lvl)})
	if len(h.R) > 50 {
		h.R = h.R[len(h.R)-50:]
	}
	hr, bad := now.Unix()/3600, int64(0)
	if lvl > 0 {
		bad = 1
	}
	if n := len(h.B); n > 0 && h.B[n-1][0] == hr {
		h.B[n-1][1]++
		h.B[n-1][2] += bad
	} else {
		h.B = append(h.B, [3]int64{hr, 1, bad})
		if len(h.B) > 168 {
			h.B = h.B[len(h.B)-168:]
		}
	}
	ckHistDirty = true
}

func ckUptime(h *ckHist, now time.Time, hours int) float64 {
	if h == nil {
		return -1
	}
	from := now.Unix()/3600 - int64(hours) + 1
	var tot, bad int64
	for _, b := range h.B {
		if b[0] >= from {
			tot += b[1]
			bad += b[2]
		}
	}
	if tot == 0 {
		return -1
	}
	return 100 * float64(tot-bad) / float64(tot)
}

func ckSpark(h *ckHist, now time.Time) string {
	cells := []rune("▁▂▃▄▅▆▇█")
	hr := now.Unix() / 3600
	out := make([]rune, 24)
	for i := range out {
		out[i] = ' '
		if h == nil {
			continue
		}
		for _, b := range h.B {
			if b[0] == hr-23+int64(i) && b[1] > 0 {
				u := float64(b[1]-b[2]) / float64(b[1])
				out[i] = cells[int(u*7+0.5)]
			}
		}
	}
	return string(out)
}

var ckLvlEmoji = map[int]string{ckInfo: "🔵", ckWarn: "🟡", ckCrit: "🔴"}

func ckText(c Check, rt *chkRT, now time.Time) string {
	n := max(rt.fireFails, 1)
	s := fmt.Sprintf("%s %s (%d %s in a row)", ckLvlEmoji[rt.lvl], esc(rt.why), n, ckN(n, "check", "checks", "checks"))
	s += fmt.Sprintf("\n<i>%s, since %s, for %s</i>", esc(cfgPCName()), rt.since.Format("15:04"), alSpan(now.Sub(rt.since)))
	if rt.val != "" && !strings.Contains(rt.why, rt.val) {
		s += "\nNow: " + esc(rt.val)
	}
	switch {
	case rt.ack:
		s += "\n✋ acknowledged"
	case c.Snooze > now.Unix():
		s += "\n🔕 quiet until " + time.Unix(c.Snooze, 0).In(now.Location()).Format("15:04")
	}
	return s
}

func ckKB(c Check) string {
	id := c.ID
	rows := [][]map[string]string{
		{btn("🔕 1 h", "ck:sn:"+id+":60"), btn("🔕 8 h", "ck:sn:"+id+":480"), btn("🔕 Till morning", "ck:sn:"+id+":m")},
		{btn("✅ Ack", "ck:ack:"+id), btn("📸 Screenshot", "ck:shot:"+id), btn("📋 Check", "p:ck:c:"+id)},
	}
	switch {
	case c.Kind == "svc" && c.Mode != "stop":
		rows = append(rows, []map[string]string{btn("🛠 Restart service", "ck:fix:"+id)})
	case c.Kind == "svc":
		rows = append(rows, []map[string]string{btn("🛠 Stop service", "ck:fix:"+id)})
	case c.Kind == "proc" && c.Mode == "stop":
		rows = append(rows, []map[string]string{btn("🛑 Close app", "ck:fix:"+id)})
	}
	if c.Cmd != "" {
		rows = append(rows, []map[string]string{btn("▶ Run command", "ck:cmd:"+id)})
	}
	if c.Reboot {
		rows = append(rows, []map[string]string{btnStyle("🔄 Reboot PC", "ck:reb:"+id, "danger")})
	}
	return kbJSON(rows)
}

func ckApply(c *Check, rt *chkRT, r chkRes, now time.Time) (fx []func()) {
	rt.at = now
	if r.Lvl < 0 {
		rt.err = r.Why
		return nil
	}
	rt.err, rt.val, rt.known, rt.last = "", r.Val, true, r.Lvl
	ckRecord(c.ID, now, r.Lvl)
	ckFlapPrune(rt, now)
	if r.Lvl == 0 {
		rt.oks++
		rt.fails, rt.failLvl = 0, 0
		if rt.firing && rt.oks >= 2 {
			fx = ckResolve(c, rt, now)
		}
		return
	}
	wasCrit := rt.firing && rt.lvl == ckCrit
	rt.oks = 0
	rt.fails++
	rt.failLvl = max(rt.failLvl, r.Lvl)
	rt.why = r.Why
	if !rt.firing {
		if rt.fails < max(c.Fails, 1) {
			return
		}
		fx = ckStartFire(c, rt, now)
	} else {
		if r.Lvl > rt.lvl {
			rt.escalated = true
		}
		rt.lvl = r.Lvl
	}
	if rt.firing && rt.lvl == ckCrit && !wasCrit && len(c.Steps) > 0 && c.Snooze <= now.Unix() &&
		(rt.stepsAt.IsZero() || now.Sub(rt.stepsAt) >= ckStepsGap) {
		rt.stepsAt = now
		steps := c.Steps
		fx = append(fx, func() { safeGo(func() { ckRunStepsFn(steps) }) })
	}
	return append(fx, ckNotify(c, rt, now)...)
}

const ckStepsGap = 5 * time.Minute

var ckRunStepsFn = func(steps []Step) { runSteps(context.Background(), owner, steps, OriginEvent) }

func ckStartFire(c *Check, rt *chkRT, now time.Time) (fx []func()) {
	rt.firing, rt.lvl, rt.since, rt.sent, rt.ack, rt.msgID = true, rt.failLvl, now, false, false, 0
	rt.fireFails, rt.remind, rt.escalated = rt.fails, now, false
	rt.epoch++
	if ckChange(rt, now) {
		fx = append(fx, ckFlapFx(ckTitle(*c), len(rt.changes)))
	}
	if now.Sub(rt.actAt) >= 5*time.Minute && (c.Auto || c.CmdAuto) {
		rt.actAt = now
		cc := *c
		fx = append(fx, func() {
			if cc.Auto {
				ckRunFix(cc, 0)
			}
			if cc.CmdAuto && cc.Cmd != "" {
				ckRunCmd(cc)
			}
		})
	}
	return
}

func ckNotify(c *Check, rt *chkRT, now time.Time) (fx []func()) {
	expired := c.Snooze != 0 && c.Snooze <= now.Unix()
	if expired {
		c.Snooze, ckCfgDirty = 0, true
	}
	if c.Snooze > now.Unix() || rt.flap || rt.lvl < ckWarn {
		return nil
	}
	cc, id, ep, mid, silent := *c, c.ID, rt.epoch, rt.msgID, rt.lvl < ckCrit
	switch {
	case !rt.sent:
		rt.sent, rt.remind = true, now
		txt, kb, why := ckText(cc, rt, now), ckKB(cc), rt.why
		emit := rt.emitted != rt.epoch
		rt.emitted = rt.epoch
		fx = append(fx, func() {
			if emit {
				pcEmit("check.fail", "", map[string]any{"id": cc.ID, "name": ckTitle(cc), "why": why})
			}
			m := alSend(owner, txt, kb, silent, 0)
			ckMu.Lock()
			if r := ckRTs[id]; r != nil && r.epoch == ep {
				r.msgID = m
				if m == 0 {
					r.sent = false
				}
			}
			ckMu.Unlock()
			if cc.Shot {
				ckShotFn(owner)
			}
			if cc.Top {
				alSend(owner, "<pre>"+esc(ckTopFn())+"</pre>", "", true, 0)
			}
		})
	case rt.escalated:
		txt, kb, why := ckText(cc, rt, now), ckKB(cc), rt.why
		fx = append(fx, func() {
			if mid != 0 {
				alEdit(owner, mid, txt, kb)
			}
			if !silent {
				alSend(owner, "🔴 Got worse: "+esc(why), "", false, mid)
			}
		})
	case !rt.ack && (expired || (c.Remind > 0 && now.Sub(rt.remind) >= time.Duration(c.Remind)*time.Minute)):
		rt.remind = now
		txt := fmt.Sprintf("⏰ Still failing: %s, for %s", esc(rt.why), alSpan(now.Sub(rt.since)))
		kb := ckKB(cc)
		fx = append(fx, func() { alSend(owner, txt, kb, silent, mid) })
	}
	rt.escalated = false
	return
}

func ckFlapFx(title string, n int) func() {
	return func() {
		alSend(owner, fmt.Sprintf("⚠️ <b>%s</b> is unstable: %d %s in 30 min. Messages about it are hidden while this lasts.", esc(title), n, ckN(n, "switch", "switches", "switches")), "", true, 0)
	}
}

func ckResolve(c *Check, rt *chkRT, now time.Time) (fx []func()) {
	sent, mid, since, val, title, last := rt.sent, rt.msgID, rt.since, rt.val, ckTitle(*c), ""
	if sent {
		last = ckText(*c, rt, now)
	}
	rt.firing, rt.sent, rt.msgID, rt.lvl, rt.ack, rt.fails, rt.failLvl = false, false, 0, 0, false, 0, 0
	c.Snooze = 0
	ckCfgDirty = true
	if ckChange(rt, now) {
		fx = append(fx, ckFlapFx(title, len(rt.changes)))
		if sent && mid != 0 {
			fx = append(fx, func() { alEdit(owner, mid, last+"\n✅ recovered", "") })
		}
		return fx
	}
	if !sent || rt.flap {
		return nil
	}
	dur := alSpan(now.Sub(since))
	return []func(){func() {
		if mid != 0 {
			alEdit(owner, mid, last+"\n✅ recovered", "")
		}
		t := "✅ Recovered: <b>" + esc(title) + "</b>"
		if val != "" {
			t += " — " + esc(val)
		}
		alSend(owner, t+"\n<i>the problem lasted "+dur+"</i>", "", true, mid)
	}}
}

func ckRunFix(c Check, chat int64) string {
	var msg string
	switch {
	case c.Kind == "svc":
		act := "s"
		if c.Mode == "stop" {
			act = "x"
		} else {
			for _, s := range ckSvcsFn() {
				if strings.EqualFold(s.Name, c.Target) && s.State == 4 {
					act = "r"
				}
			}
		}
		msg = "🛠 Service " + esc(c.Target) + ": " + esc(ckSvcActFn(c.Target, act))
	case c.Kind == "proc":
		var match, refused []ProcInfo
		al := strings.ToLower(strings.TrimSpace(c.Target))
		for _, p := range ckProcsFn() {
			if ln := strings.ToLower(p.Name); ln != al && ln != al+".exe" {
				continue
			}
			if prProtected(p.Name, p.PID) {
				refused = append(refused, p)
			} else {
				match = append(match, p)
			}
		}
		n := 0
		for _, p := range match {
			if ckKillFn(p.PID) {
				n++
			}
		}
		msg = fmt.Sprintf("🛠 App %s: closed %d", esc(c.Target), n)
		if len(refused) > 0 && n == 0 {
			msg = "🛡 A system process cannot be closed"
		}
	default:
		return ""
	}
	if chat != 0 {
		alSend(chat, msg, "", true, 0)
	} else {
		alSend(owner, msg, "", true, 0)
	}
	return msg
}

func ckRunCmd(c Check) {
	out, code, err := ckShellFn(c.Shell, c.Cmd, 2*time.Minute)
	t := fmt.Sprintf("▶ Command after failure \"%s\": ", esc(ckTitle(c)))
	switch {
	case err != nil:
		t += "failed: " + esc(err.Error())
	case code != 0:
		t += fmt.Sprintf("code %d", code)
	default:
		t += "done"
	}
	if o := strings.TrimSpace(out); o != "" {
		t += "\n<pre>" + esc(trunc(o, 600)) + "</pre>"
	}
	alSend(owner, t, "", true, 0)
}

func ckIvl(c Check) time.Duration {
	if c.Interval < 10 {
		return time.Minute
	}
	return time.Duration(c.Interval) * time.Second
}

func ckSetDigest(now time.Time) {
	ckDigestAt = time.Time{}
	var h, m int
	if _, err := fmt.Sscanf(ck.Digest, "%d:%d", &h, &m); ck.Digest == "" || err != nil || h > 23 || m > 59 {
		return
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	ckDigestAt = t
}

func ckDigestText(now time.Time) string {
	var bad []string
	ok, paused := 0, 0
	for _, c := range ck.Checks {
		rt := ckRTOf(c.ID)
		switch {
		case c.Paused:
			paused++
		case rt.firing:
			bad = append(bad, ckLvlEmoji[rt.lvl]+" "+esc(rt.why))
		case rt.known && rt.last == 0:
			ok++
		}
	}
	s := "📰 <b>Checks summary</b> at " + now.Format("15:04") + "\n"
	if len(bad) > 0 {
		s += strings.Join(bad, "\n") + "\n"
	}
	s += fmt.Sprintf("🟢 OK: %d", ok)
	if paused > 0 {
		s += fmt.Sprintf("\n⏸ Paused: %d", paused)
	}
	return s
}

func ckSchedule(now time.Time) time.Duration {
	ckMu.Lock()
	defer ckMu.Unlock()
	next := now.Add(time.Hour)
	if !ck.Off {
		for i := range ck.Checks {
			c := &ck.Checks[i]
			rt := ckRTOf(c.ID)
			if c.Paused || rt.running {
				continue
			}
			if !rt.next.After(now) {
				rt.running = true
				rt.next = now.Add(ckIvl(*c))
				id := c.ID
				safeGo(func() { ckRunOne(id, 0) })
			}
			if rt.next.Before(next) {
				next = rt.next
			}
		}
	}
	if !ckDigestAt.IsZero() {
		if !ckDigestAt.After(now) {
			txt := ckDigestText(now)
			safeGo(func() { alSend(owner, txt, "", true, 0) })
			ckSetDigest(now)
		}
		if !ckDigestAt.IsZero() && ckDigestAt.Before(next) {
			next = ckDigestAt
		}
	}
	d := next.Sub(now)
	if d < 200*time.Millisecond {
		d = 200 * time.Millisecond
	}
	return d
}

func ckLoop() {
	t := time.NewTimer(time.Hour)
	for {
		d := ckSchedule(alNow())
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		t.Reset(d)
		select {
		case <-t.C:
		case <-ckWake:
		}
	}
}

func ckRunNow(id string, chat int64) bool {
	ckMu.Lock()
	c := ckFind(id)
	if c == nil || ckRTOf(id).running {
		ckMu.Unlock()
		return false
	}
	rt := ckRTOf(id)
	rt.running = true
	rt.next = alNow().Add(ckIvl(*c))
	ckMu.Unlock()
	safeGo(func() { ckRunOne(id, chat) })
	return true
}

func ckRunOne(id string, chat int64) {
	ckSem <- struct{}{}
	defer func() { <-ckSem }()
	defer ckKick()
	defer func() {
		ckMu.Lock()
		if rt := ckRTs[id]; rt != nil {
			rt.running = false
		}
		ckMu.Unlock()
	}()
	ckMu.Lock()
	c := ckFind(id)
	if c == nil {
		ckMu.Unlock()
		return
	}
	cc, prev := *c, 0
	if rt := ckRTOf(id); rt.firing {
		prev = rt.lvl
	}
	ckMu.Unlock()
	r := ckEval(cc, prev)
	now := alNow()
	ckMu.Lock()
	c = ckFind(id)
	if c == nil {
		ckMu.Unlock()
		return
	}
	fx := ckApply(c, ckRTOf(id), r, now)
	ckMu.Unlock()
	for _, f := range fx {
		f()
	}
	if chat != 0 {
		alSend(chat, ckResultText(cc, r), kbJSON([][]map[string]string{{btn("📋 Card", "p:ck:c:"+id)}}), true, 0)
	}
	ckSaveIfDirty()
	ckFlushHist(len(fx) > 0)
}

func ckResultText(c Check, r chkRes) string {
	switch {
	case r.Lvl < 0:
		return "⚪ <b>" + esc(ckTitle(c)) + "</b>: could not check — " + esc(r.Why)
	case r.Lvl == 0:
		return "🟢 <b>" + esc(ckTitle(c)) + "</b>: all OK — " + esc(r.Val)
	}
	return ckLvlEmoji[r.Lvl] + " <b>" + esc(ckTitle(c)) + "</b>: " + esc(r.Why)
}

func ckActive() []string {
	ckMu.Lock()
	defer ckMu.Unlock()
	var out []string
	now := alNow()
	for _, c := range ck.Checks {
		if rt := ckRTs[c.ID]; rt != nil && rt.firing && !c.Paused {
			out = append(out, fmt.Sprintf("%s %s, %s", ckLvlEmoji[rt.lvl], esc(trunc(rt.why, 60)), alSpan(now.Sub(rt.since))))
		}
	}
	return out
}

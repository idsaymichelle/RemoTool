package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

func f2LocalIPs() string {
	var out []string
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				out = append(out, ifc.Name+" "+n.IP.String())
			}
		}
	}
	if len(out) == 0 {
		return "IPv4: none"
	}
	return "IPv4: " + strings.Join(out, ", ")
}

func f2WifiFormat(ssid string, quality, rxKbps, txKbps uint32, iface string) string {
	return fmt.Sprintf("Wi-Fi: %s\nSignal: %d%%\nSpeed: RX %d / TX %d Mbit/s\nInterface: %s",
		ssid, quality, rxKbps/1000, txKbps/1000, iface)
}

type f2TcpRow struct{ State, LAddr, LPort, RAddr, RPort, PID uint32 }

func f2Port(v uint32) int { return int(v&0xff)<<8 | int(v>>8&0xff) }

func f2IPv4(v uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}

func f2ParseTcpTable(b []byte) []f2TcpRow {
	if len(b) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b))
	var rows []f2TcpRow
	for i := 0; i < n && 4+(i+1)*24 <= len(b); i++ {
		p := b[4+i*24:]
		var f [6]uint32
		for j := range f {
			f[j] = binary.LittleEndian.Uint32(p[j*4:])
		}
		rows = append(rows, f2TcpRow{f[0], f[1], f[2], f[3], f[4], f[5]})
	}
	return rows
}

var f2States = map[uint32]string{1: "CLOSED", 2: "LISTEN", 3: "SYN_SENT", 4: "SYN_RCVD", 5: "ESTAB", 6: "FIN_WAIT1",
	7: "FIN_WAIT2", 8: "CLOSE_WAIT", 9: "CLOSING", 10: "LAST_ACK", 11: "TIME_WAIT", 12: "DELETE_TCB"}

func f2FormatConns(rows []f2TcpRow, names map[int]string, filter string) string {
	filter = strings.ToLower(strings.TrimSpace(filter))
	type line struct {
		proc, l, r, st string
		pid            int
		port           int
	}
	var ls []line
	for _, r := range rows {
		name := names[int(r.PID)]
		if name == "" {
			name = "?"
		}
		switch {
		case filter == "listen" && r.State != 2, filter == "est" && r.State != 5:
			continue
		case filter != "" && filter != "listen" && filter != "est" && !strings.Contains(strings.ToLower(name), filter):
			continue
		}
		st := f2States[r.State]
		if st == "" {
			st = fmt.Sprint(r.State)
		}
		ls = append(ls, line{name, fmt.Sprintf("%s:%d", f2IPv4(r.LAddr), f2Port(r.LPort)),
			fmt.Sprintf("%s:%d", f2IPv4(r.RAddr), f2Port(r.RPort)), st, int(r.PID), f2Port(r.LPort)})
	}
	if len(ls) == 0 {
		return "No connections"
	}
	sort.SliceStable(ls, func(a, b int) bool {
		if ls[a].proc != ls[b].proc {
			return strings.ToLower(ls[a].proc) < strings.ToLower(ls[b].proc)
		}
		return ls[a].port < ls[b].port
	})
	var sb strings.Builder
	fmt.Fprintf(&sb, "%-6s %-18s %-22s %-22s %s\n", "PID", "Process", "Local", "Remote", "State")
	for i, l := range ls {
		if i == 40 {
			fmt.Fprintf(&sb, "… %d more\n", len(ls)-40)
			break
		}
		p := []rune(l.proc)
		if len(p) > 18 {
			p = p[:18]
		}
		fmt.Fprintf(&sb, "%-6d %-18s %-22s %-22s %s\n", l.pid, string(p), l.l, l.r, l.st)
	}
	return strings.TrimRight(sb.String(), "\n")
}

type f2App struct{ Name, Ver, Pub, Date string }

func f2PrepApps(in []f2App, filter string) []f2App {
	filter = strings.ToLower(strings.TrimSpace(filter))
	seen := map[string]int{}
	var out []f2App
	for _, a := range in {
		a.Name = strings.TrimSpace(a.Name)
		k := strings.ToLower(a.Name)
		if k == "" {
			continue
		}
		if i, ok := seen[k]; ok {
			if out[i].Ver == "" {
				out[i].Ver = a.Ver
			}
			continue
		}
		if filter != "" && !strings.Contains(k, filter) {
			continue
		}
		seen[k] = len(out)
		out = append(out, a)
	}
	sort.Slice(out, func(a, b int) bool { return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name) })
	return out
}

func f2FormatApps(apps []f2App) string {
	if len(apps) == 0 {
		return "Nothing found"
	}
	var sb strings.Builder
	for i, a := range apps {
		if i == 60 {
			fmt.Fprintf(&sb, "… %d more", len(apps)-60)
			break
		}
		sb.WriteString(a.Name)
		if a.Ver != "" {
			sb.WriteString(" " + a.Ver)
		}
		if a.Pub != "" {
			sb.WriteString(" — " + a.Pub)
		}
		if len(a.Date) == 8 {
			sb.WriteString(" (" + a.Date[:4] + "-" + a.Date[4:6] + "-" + a.Date[6:] + ")")
		}
		sb.WriteByte('\n')
	}
	return fmt.Sprintf("Apps: %d\n%s", len(apps), strings.TrimRight(sb.String(), "\n"))
}

type f2Watch struct {
	Exe, Args, Dir string
	Enabled        bool
}

var f2Notify = notify

const (
	f2MaxStarts = 5
	f2StartWin  = 10 * time.Minute
	f2BackMax   = 5 * time.Minute
)

func f2Backoff(n int) time.Duration {
	if n <= 0 {
		return 0
	}
	if n > 7 {
		return f2BackMax
	}
	return min(5*time.Second<<(n-1), f2BackMax)
}

func f2WatchDecide(hist []time.Time, now time.Time) (pruned []time.Time, start, paused bool) {
	for _, t := range hist {
		if now.Sub(t) < f2StartWin {
			pruned = append(pruned, t)
		}
	}
	if len(pruned) >= f2MaxStarts {
		return pruned, false, true
	}
	if n := len(pruned); n > 0 && now.Sub(pruned[n-1]) < f2Backoff(n) {
		return pruned, false, false
	}
	return pruned, true, false
}

func f2Base(p string) string {
	if i := strings.LastIndexAny(p, `\/`); i >= 0 {
		return p[i+1:]
	}
	return p
}

func f2Dir(p string) string {
	if i := strings.LastIndexAny(p, `\/`); i > 0 {
		return p[:i]
	}
	return ""
}

func f2Tok(s string) (tok, rest string) {
	s = strings.TrimSpace(s)
	q := false
	var sb strings.Builder
	for i, r := range s {
		switch {
		case r == '"':
			q = !q
		case (r == ' ' || r == '\t') && !q:
			return sb.String(), strings.TrimSpace(s[i:])
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String(), ""
}

func f2Split(s string) []string {
	var out []string
	for s != "" {
		var t string
		t, s = f2Tok(s)
		out = append(out, t)
	}
	return out
}

func f2WatchList() (l []f2Watch) {
	handMu.Lock()
	defer handMu.Unlock()
	stateGet("watchdog", &l)
	return
}

func watchdogCmd(arg string) string {
	var l []f2Watch
	stateGet("watchdog", &l)
	sub, rest := f2Tok(arg)
	idx := func() int {
		var n int
		if _, err := fmt.Sscan(rest, &n); err != nil || n < 1 || n > len(l) {
			return -1
		}
		return n - 1
	}
	switch strings.ToLower(sub) {
	case "", "list":
		if len(l) == 0 {
			return "Watchdog: the list is empty.\n\nAdd a program with /keep add <path to exe> [arguments]"
		}
		var sb strings.Builder
		for i, w := range l {
			on := "off"
			if w.Enabled {
				on = "on"
			}
			fmt.Fprintf(&sb, "%d. [%s] %s %s\n", i+1, on, w.Exe, w.Args)
		}
		return strings.TrimRight(sb.String(), "\n")
	case "add":
		exe, args := f2Tok(rest)
		if exe == "" {
			return "Specify the path to the exe"
		}
		if _, err := os.Stat(exe); err != nil {
			return "File not found: " + exe
		}
		l = append(l, f2Watch{Exe: exe, Args: args, Dir: f2Dir(exe), Enabled: true})
		statePut("watchdog", l)
		return fmt.Sprintf("Added: %d. %s", len(l), f2Base(exe))
	case "del":
		i := idx()
		if i < 0 {
			return "A number from the /keep list is required"
		}
		l = append(l[:i], l[i+1:]...)
		statePut("watchdog", l)
		return "Deleted"
	case "on", "off":
		i := idx()
		if i < 0 {
			return "A number from the /keep list is required"
		}
		l[i].Enabled = strings.ToLower(sub) == "on"
		statePut("watchdog", l)
		return "Done"
	}
	return "Usage: /keep | add <exe> [args] | del N | on|off N"
}

type f2WState struct {
	hist   []time.Time
	paused bool
}

var f2WOnce sync.Once

func watchdogStart() {
	f2WOnce.Do(func() {
		safeGo(func() {
			st := map[string]*f2WState{}
			for range time.Tick(10 * time.Second) {
				f2WatchOnce(st, time.Now())
			}
		})
	})
}

func f2WatchOnce(st map[string]*f2WState, now time.Time) {
	list := f2WatchList()
	var running map[string]bool
	for _, w := range list {
		if !w.Enabled {
			continue
		}
		if running == nil {
			running = map[string]bool{}
			for _, p := range snapshotProcesses() {
				running[strings.ToLower(p.Name)] = true
			}
			if len(running) == 0 {
				return
			}
		}
		name := strings.ToLower(f2Base(w.Exe))
		s := st[name]
		if s == nil {
			s = &f2WState{}
			st[name] = s
		}
		if running[name] {
			s.paused = false
			continue
		}
		var ok, paused bool
		s.hist, ok, paused = f2WatchDecide(s.hist, now)
		if paused {
			if !s.paused {
				s.paused = true
				f2Notify(fmt.Sprintf("Watchdog: %s crashed %d times in 10 min, pausing", f2Base(w.Exe), f2MaxStarts))
			}
			continue
		}
		if !ok {
			continue
		}
		s.hist = append(s.hist, now)
		c := exec.Command(w.Exe, f2Split(w.Args)...)
		c.Dir, c.Env = w.Dir, childEnv()
		if err := c.Start(); err != nil {
			f2Notify(fmt.Sprintf("Watchdog: could not start %s: %v", f2Base(w.Exe), err))
			continue
		}
		go c.Wait()
		f2Notify(fmt.Sprintf("Watchdog: restarted %s (%d/%d in 10 min)", f2Base(w.Exe), len(s.hist), f2MaxStarts))
	}
}

type f2Usage struct {
	Days map[string]map[string]int64 `json:"days"`
}

const f2KeepDays = 35

func f2UsageAdd(u *f2Usage, last, now time.Time, app string) {
	if last.IsZero() {
		return
	}
	d := min(now.Sub(last), 4*time.Minute)
	if d <= 0 {
		return
	}
	if u.Days == nil {
		u.Days = map[string]map[string]int64{}
	}
	k := now.Format("2006-01-02")
	if u.Days[k] == nil {
		u.Days[k] = map[string]int64{}
	}
	u.Days[k][app] += d.Milliseconds()
}

func f2UsagePrune(u *f2Usage, now time.Time) {
	cut := now.AddDate(0, 0, -f2KeepDays).Format("2006-01-02")
	for k := range u.Days {
		if k < cut {
			delete(u.Days, k)
		}
	}
}

func f2UsageClone(u f2Usage) f2Usage {
	c := f2Usage{Days: map[string]map[string]int64{}}
	for d, m := range u.Days {
		c.Days[d] = map[string]int64{}
		for a, v := range m {
			c.Days[d][a] = v
		}
	}
	return c
}

func f2Dur(ms int64) string {
	s := ms / 1000
	switch {
	case s >= 3600:
		return fmt.Sprintf("%dh %02dm", s/3600, s%3600/60)
	case s >= 60:
		return fmt.Sprintf("%dm", s/60)
	}
	return fmt.Sprintf("%ds", s)
}

func f2DayTotal(m map[string]int64) (t int64) {
	for _, v := range m {
		t += v
	}
	return
}

func f2FormatUsage(u f2Usage, now time.Time, days int) string {
	if days <= 0 {
		days = 7
	}
	days = min(days, f2KeepDays)
	today := u.Days[now.Format("2006-01-02")]
	var sb strings.Builder
	fmt.Fprintf(&sb, "Today: %s\n", f2Dur(f2DayTotal(today)))
	type kv struct {
		k string
		v int64
	}
	var apps []kv
	for a, v := range today {
		apps = append(apps, kv{a, v})
	}
	sort.Slice(apps, func(i, j int) bool {
		if apps[i].v != apps[j].v {
			return apps[i].v > apps[j].v
		}
		return apps[i].k < apps[j].k
	})
	for i, a := range apps {
		if i == 10 {
			break
		}
		fmt.Fprintf(&sb, "  %s — %s\n", a.k, f2Dur(a.v))
	}
	var tot []int64
	var mx int64
	for i := days - 1; i >= 0; i-- {
		t := f2DayTotal(u.Days[now.AddDate(0, 0, -i).Format("2006-01-02")])
		tot = append(tot, t)
		mx = max(mx, t)
	}
	fmt.Fprintf(&sb, "\nLast %d days:\n", days)
	for i, t := range tot {
		n := 0
		if mx > 0 {
			n = int(t * 20 / mx)
		}
		fmt.Fprintf(&sb, "%s %-20s %s\n", now.AddDate(0, 0, -(days-1-i)).Format("01-02"), strings.Repeat("█", n), f2Dur(t))
	}
	return strings.TrimRight(sb.String(), "\n")
}

var (
	f2uMu     sync.Mutex
	f2u       f2Usage
	f2uLast   time.Time
	f2uSaved  time.Time
	f2uDirty  bool
	f2uDay    string
	f2uLoaded bool
)

func usageFlush() {
	f2uMu.Lock()
	if !f2uDirty || !f2uLoaded {
		f2uMu.Unlock()
		return
	}
	f2uDirty, f2uSaved = false, time.Now()
	c := f2UsageClone(f2u)
	f2uMu.Unlock()
	statePut("usage", c)
}

func flushData() {
	histSave(histPath())
	usageFlush()
}

func usageTick(now time.Time) {
	f2uMu.Lock()
	loaded := f2uLoaded
	f2uMu.Unlock()
	if !loaded {
		var disk f2Usage
		handMu.Lock()
		stateGet("usage", &disk)
		handMu.Unlock()
		f2uMu.Lock()
		if !f2uLoaded {
			f2u, f2uLoaded = disk, true
		}
		f2uMu.Unlock()
	}
	idle := sysIdle()
	active := idle >= 0 && idle < 120 && !screenLock.Load()
	app := ""
	if active {
		app = f2ForegroundExe()
	}
	f2uMu.Lock()
	if active {
		f2UsageAdd(&f2u, f2uLast, now, app)
		f2uDirty = true
	}
	f2uLast = now
	day := now.Format("2006-01-02")
	var snap *f2Usage
	if day != f2uDay || (f2uDirty && now.Sub(f2uSaved) >= 15*time.Minute) {
		f2uDay, f2uSaved, f2uDirty = day, now, false
		f2UsagePrune(&f2u, now)
		c := f2UsageClone(f2u)
		snap = &c
	}
	f2uMu.Unlock()
	if snap != nil {
		handMu.Lock()
		statePut("usage", *snap)
		handMu.Unlock()
	}
}

func usageReport(days int) string {
	f2uMu.Lock()
	c := f2UsageClone(f2u)
	f2uMu.Unlock()
	return f2FormatUsage(c, time.Now(), days)
}

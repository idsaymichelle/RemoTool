package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

func init() {
	extScreens["alerts"] = ckScreen
	extScreens["ck"] = ckScreen
	extButtons["ck"] = ckButton
}

type ckOpt struct {
	label, val string
	on         bool
}

type ckStep struct {
	q      string
	opts   func() []ckOpt
	cols   int
	set    func(c *Check, v string) string
	ask    string
	askBtn string
	need   func(v string) string
	pick   string
	skip   func(c Check) bool
}

type ckWizard struct {
	tpl, filter string
	step, page  int
	draft       Check
	pick        []ckOpt
}

var ckWs = map[int64]*ckWizard{}

func ckWz() *ckWizard {
	w := ckWs[authUser]
	if w == nil {
		w = &ckWizard{}
		ckWs[authUser] = w
	}
	return w
}

var ckTpls = []struct{ code, label string }{
	{"disk", "💾 Disk filling up"}, {"svc", "🔧 Service stopped"}, {"proc", "🚀 App not running"},
	{"site", "🌐 Site unreachable"}, {"ping", "📡 PC not answering (ping)"}, {"evlog", "📜 Log errors"},
	{"script", "📝 Script"}, {"file", "📁 File/folder"}, {"load", "📊 CPU/RAM load"},
	{"bat", "🔋 Battery"}, {"reboot", "🔄 Restart needed"},
}

func ckTplKind(code string) string {
	return map[string]string{"disk": "disk", "svc": "svc", "proc": "proc", "site": "http", "ping": "ping", "evlog": "evlog",
		"script": "script", "file": "file", "load": "cpu", "bat": "bat", "reboot": "reboot"}[code]
}

func ckNum(v string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(v), ",", "."), 64)
	return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}

func ckDur(v string, bare time.Duration) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * bare, true
	}
	d, err := parseHumanDuration(v)
	return d, err == nil
}

func ckParseDisk(v string) (float64, string, bool) {
	s := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(v), " ", ""))
	unit := "%"
	for _, suf := range []string{"gb", "гб", "g", "г"} {
		if t, ok := strings.CutSuffix(s, suf); ok {
			s, unit = t, "GB"
			break
		}
	}
	s = strings.TrimSuffix(s, "%")
	f, ok := ckNum(s)
	if !ok || f <= 0 || (unit == "%" && f > 99) || f > 100000 {
		return 0, "", false
	}
	return f, unit, true
}

func ckToggle(cur *bool, v string) {
	switch v {
	case "1":
		*cur = true
	case "0":
		*cur = false
	default:
		*cur = !*cur
	}
}

func ckSetField(c *Check, field, v string) string {
	v = strings.TrimSpace(v)
	switch field {
	case "sev":
		n, _ := strconv.Atoi(v)
		if n < ckInfo || n > ckCrit {
			return "enter 1, 2 or 3"
		}
		c.Sev = n
	case "int":
		d, ok := ckDur(v, time.Minute)
		if !ok || d < 10*time.Second || d > 24*time.Hour {
			return "interval from 10 seconds to 24 hours, for example 5m"
		}
		if c.Interval != int(d.Seconds()) {
			c.Interval = int(d.Seconds())
			if rt := ckRTs[c.ID]; rt != nil {
				rt.next = alNow().Add(d)
			}
		}
	case "fails":
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 20 {
			return "a number from 1 to 20"
		}
		c.Fails = n
	case "rem":
		if v == "0" || strings.EqualFold(v, "off") || strings.EqualFold(v, "выкл") {
			c.Remind = 0
			return ""
		}
		d, ok := ckDur(v, time.Minute)
		if !ok || d < 5*time.Minute || d > 7*24*time.Hour {
			return "reminder from 5 minutes to 7 days, for example 2h, or 0 to turn off"
		}
		c.Remind = int(d / time.Minute)
	case "thr":
		return ckSetThr(c, v)
	case "crit":
		if strings.EqualFold(v, "off") || strings.EqualFold(v, "выкл") {
			c.Crit = nil
			return ""
		}
		old := *c
		if _, _, ok := ckParseDisk(v); c.Kind == "disk" && !ok {
			return "the threshold is a number, for example 5% or 3GB"
		}
		tmp := *c
		if msg := ckSetThr(&tmp, v); msg != "" {
			return msg
		}
		up := c.Kind == "cpu" || c.Kind == "mem" || (c.Kind == "metric" && c.Mode != "<")
		if (up && tmp.Thr <= old.Thr) || (!up && tmp.Thr >= old.Thr) {
			return "the critical threshold must be \"worse\" than the regular one (" + alNum(old.Thr) + ")"
		}
		if c.Kind == "disk" && tmp.Unit != c.Unit {
			return "the critical threshold must use the same units as the regular one"
		}
		x := tmp.Thr
		c.Crit = &x
	case "name":
		if v == "-" {
			v = ""
		}
		c.Name = trunc(v, 40)
	case "cmd":
		if v == "-" {
			v = ""
		}
		if trunc(v, 300) != c.Cmd {
			c.CmdAuto = false
		}
		c.Cmd = trunc(v, 300)
	case "auto":
		ckToggle(&c.Auto, v)
	case "cauto":
		if c.Cmd == "" {
			return "set a command first"
		}
		ckToggle(&c.CmdAuto, v)
	case "shot":
		ckToggle(&c.Shot, v)
	case "top":
		ckToggle(&c.Top, v)
	case "reb":
		ckToggle(&c.Reboot, v)
	default:
		return "?"
	}
	return ""
}

func ckSetThr(c *Check, v string) string {
	switch c.Kind {
	case "cpu", "mem", "bat":
		f, ok := ckNum(strings.TrimSuffix(v, "%"))
		if !ok || f < 1 || f > 100 {
			return "the threshold is a number from 1 to 100"
		}
		c.Thr = f
	case "disk":
		f, u, ok := ckParseDisk(v)
		if !ok {
			return "the threshold is, for example, 12% or 30GB"
		}
		if u != c.Unit {
			c.Crit = nil
		}
		c.Thr, c.Unit = f, u
	case "metric":
		f, ok := ckNum(strings.TrimSuffix(v, "%"))
		if !ok {
			return "the threshold is a number"
		}
		c.Thr = f
	case "file":
		f, ok := ckNum(v)
		if !ok || f <= 0 {
			return "the size in MB is a positive number"
		}
		c.Thr = f
	case "evlog":
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			return "number of events from 1 to 1000"
		}
		c.N = n
	default:
		return "this check has no threshold"
	}
	c.Recover = nil
	return ""
}

func ckValidate(c Check) error {
	bad := func(s string) error { return fmt.Errorf("%s", s) }
	switch c.Kind {
	case "svc", "proc", "script", "file":
		if c.Target == "" {
			return bad("nothing selected to check")
		}
	case "ping":
		if !ckHostOK(c.Target) {
			return bad("invalid host address")
		}
	case "tcp":
		if !ckHostOK(c.Target) || c.Num < 1 || c.Num > 65535 {
			return bad("a host and a port 1–65535 are required")
		}
	case "http":
		if u := ckHost(c.Target); u == c.Target || !strings.HasPrefix(c.Target, "http") {
			return bad("the address must start with http:// or https://")
		}
	case "evlog":
		if c.Ch != "System" && c.Ch != "Application" {
			return bad("log: System or Application")
		}
	case "metric":
		if c.Target == "" || strings.Count(c.Target, "*") > 1 || (c.Mode != ">" && c.Mode != "<") {
			return bad("metric: a key (one \"*\" in a mask) and the operator > or <")
		}
	case "cpu", "mem", "disk", "bat", "reboot":
	default:
		return bad("unknown type")
	}
	if (c.Kind == "script" && (c.Mode == "bad" || c.Mode == "good") && c.Text == "") || (c.Kind == "file" && (c.Mode == "size" && c.Thr <= 0 || (c.Mode == "stale" || c.Mode == "new") && c.Win <= 0)) {
		return bad("a condition parameter is missing")
	}
	return nil
}

func ckSevStep() ckStep {
	return ckStep{
		q: "How important is this?\n\n🔴 With sound: for serious problems\n🟡 Silent: a message without sound\nℹ️ List only: no messages, status in the list only",
		opts: func() []ckOpt {
			return []ckOpt{{"ℹ️ List only", "1", false}, {"🟡 Silent", "2", false}, {"🔴 With sound", "3", false}}
		},
		set: func(c *Check, v string) string { return ckSetField(c, "sev", v) },
	}
}

func ckDrives() []ckOpt {
	var o []ckOpt
	for _, m := range ckMetricsFn() {
		if l, ok := strings.CutPrefix(m.Key, "disk."); ok && strings.HasSuffix(l, ".total") {
			l = strings.TrimSuffix(l, ".total")
			o = append(o, ckOpt{label: l + ":", val: l})
		}
	}
	sort.Slice(o, func(i, j int) bool { return o[i].val < o[j].val })
	return append(o, ckOpt{label: "All disks", val: "all"})
}

func ckPickList(kind string) []ckOpt {
	var o []ckOpt
	f := strings.ToLower(ckWz().filter)
	if kind == "svc" {
		l := append([]tkSvc(nil), ckSvcsFn()...)
		sort.Slice(l, func(i, j int) bool { return strings.ToLower(l[i].Display) < strings.ToLower(l[j].Display) })
		for _, s := range l {
			if f != "" && !strings.Contains(strings.ToLower(s.Display+" "+s.Name), f) {
				continue
			}
			mark := "⏹ "
			if s.State == 4 {
				mark = "▶ "
			}
			o = append(o, ckOpt{label: trunc(mark+s.Display, 34), val: s.Name})
		}
		return o
	}
	cnt := map[string]int{}
	for _, p := range ckProcsFn() {
		cnt[p.Name]++
	}
	var names []string
	for n := range cnt {
		if f == "" || strings.Contains(strings.ToLower(n), f) {
			names = append(names, n)
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	for _, n := range names {
		l := n
		if cnt[n] > 1 {
			l += fmt.Sprintf(" ×%d", cnt[n])
		}
		o = append(o, ckOpt{label: trunc(l, 34), val: n})
	}
	return o
}

func ckSteps(tpl string) []ckStep {
	setF := func(f string) func(*Check, string) string {
		return func(c *Check, v string) string { return ckSetField(c, f, v) }
	}
	switch tpl {
	case "disk":
		return []ckStep{
			{q: "Which disk should be checked?", opts: ckDrives, set: func(c *Check, v string) string {
				c.Target = map[bool]string{true: "", false: v}[v == "all"]
				return ""
			}},
			{q: "How much free space counts as \"low\"? The bot will write when it drops below this.", ask: "Threshold, for example <code>12%</code> or <code>30GB</code>",
				opts: func() []ckOpt {
					return []ckOpt{{"10%", "10%", false}, {"15%", "15%", false}, {"20%", "20%", false}, {"5 GB", "5GB", false}, {"10 GB", "10GB", false}, {"20 GB", "20GB", false}}
				}, set: setF("thr")},
			ckSevStep(),
		}
	case "svc":
		return []ckStep{
			{q: "Which service should be watched?", pick: "svc", ask: "Service name (as in the services list, for example <code>Spooler</code>)", askBtn: "✏️ Enter name",
				set: func(c *Check, v string) string {
					if v == "" {
						return "empty name"
					}
					c.Target = v
					return ""
				}},
			{q: "If the service stops, start it again automatically?", opts: func() []ckOpt {
				return []ckOpt{{"✅ Yes", "1", false}, {"No, just notify", "0", false}}
			}, cols: 1,
				set: setF("auto")},
			ckSevStep(),
		}
	case "proc":
		return []ckStep{
			{q: "Which app should be checked?", pick: "proc", ask: "App name, for example <code>chrome.exe</code>", askBtn: "✏️ Enter name",
				set: func(c *Check, v string) string {
					if v == "" {
						return "empty name"
					}
					c.Target = v
					return ""
				}},
			{q: "When should the bot notify?", cols: 1, opts: func() []ckOpt {
				return []ckOpt{{"If NOT running", "run", false}, {"If running", "stop", false}}
			}, set: func(c *Check, v string) string { c.Mode = v; return "" }},
			ckSevStep(),
		}
	case "site":
		return []ckStep{
			{q: "Site address?", ask: "Address, for example <code>https://example.com</code>", askBtn: "✏️ Enter address",
				set: func(c *Check, v string) string {
					if !strings.Contains(v, "://") {
						v = "https://" + v
					}
					c.Target = v
					if ckValidate(*c) != nil || !ckHostOK(strings.Split(ckHost(v), ":")[0]) {
						c.Target = ""
						return "this does not look like a site address"
					}
					return ""
				}},
			{q: "What else to check besides the site opening?", cols: 1, ask: "A word that must be on the page", askBtn: "✏️ Word on page",
				opts: func() []ckOpt {
					return []ckOpt{{"Availability only", "up", false}, {"+ certificate expiry (14 d)", "tls", false}, {"+ fast response (up to 3 s)", "fast", false}}
				}, set: func(c *Check, v string) string {
					c.TLS, c.Ms, c.Text = 0, 0, ""
					switch v {
					case "up":
					case "tls":
						c.TLS = 14
					case "fast":
						c.Ms = 3000
					default:
						c.Text = v
					}
					return ""
				}},
			ckSevStep(),
		}
	case "ping":
		return []ckStep{
			{q: "Which computer or address should be checked?", ask: "Address or IP, for example <code>192.168.1.1</code>", askBtn: "✏️ Custom address",
				opts: func() []ckOpt {
					return []ckOpt{{"8.8.8.8", "8.8.8.8", false}, {"1.1.1.1", "1.1.1.1", false}, {"google.com", "google.com", false}}
				},
				set: func(c *Check, v string) string {
					if !ckHostOK(v) {
						return "the address may contain letters, digits, dots and hyphens"
					}
					c.Target = v
					return ""
				}},
			{q: "How should it be checked?", ask: "Port number, for example <code>3389</code>", askBtn: "✏️ Custom port",
				opts: func() []ckOpt {
					return []ckOpt{{"Ping", "ping", false}, {"Port 80", "80", false}, {"Port 443", "443", false}, {"RDP 3389", "3389", false}, {"SSH 22", "22", false}}
				}, set: func(c *Check, v string) string {
					if v == "ping" {
						c.Kind = "ping"
						return ""
					}
					n, err := strconv.Atoi(v)
					if err != nil || n < 1 || n > 65535 {
						return "the port is a number from 1 to 65535"
					}
					c.Kind, c.Num = "tcp", n
					return ""
				}},
			ckSevStep(),
		}
	case "evlog":
		return []ckStep{
			{q: "Which Windows log should be watched?", opts: func() []ckOpt { return []ckOpt{{"System", "System", false}, {"Application", "Application", false}} },
				set: func(c *Check, v string) string { c.Ch = v; return "" }},
			{q: "Which events count as a problem?", cols: 1, ask: "Event number (Event ID), for example <code>7034</code>", askBtn: "✏️ Event number",
				opts: func() []ckOpt {
					return []ckOpt{{"Critical only", "lvl:1", false}, {"Errors and critical", "lvl:2", false}, {"+ warnings", "lvl:3", false}}
				}, set: func(c *Check, v string) string {
					if l, ok := strings.CutPrefix(v, "lvl:"); ok {
						n, _ := strconv.Atoi(l)
						c.Num, c.Lvl = 0, n
						return ""
					}
					n, err := strconv.Atoi(v)
					if err != nil || n < 1 {
						return "the event number is a whole number from 1"
					}
					c.Num, c.Lvl = n, 3
					return ""
				}},
			{q: "How many such events count as a problem?", opts: func() []ckOpt {
				return []ckOpt{{"1 in 5 min", "1/5", false}, {"3 in 15 min", "3/15", false}, {"1 in 1 h", "1/60", false}, {"5 in 1 h", "5/60", false}, {"10 in 1 h", "10/60", false}}
			}, set: func(c *Check, v string) string {
				a, b, _ := strings.Cut(v, "/")
				n, e1 := strconv.Atoi(a)
				w, e2 := strconv.Atoi(b)
				if e1 != nil || e2 != nil {
					return "?"
				}
				c.N, c.Win = n, w
				return ""
			}},
			ckSevStep(),
		}
	case "script":
		return []ckStep{
			{q: "What should run the script?", opts: func() []ckOpt { return []ckOpt{{"cmd", "cmd", false}, {"PowerShell", "ps", false}} },
				set: func(c *Check, v string) string { c.Shell = v; return "" }},
			{q: "Script text (one command or several separated by <code>&amp;</code> / <code>;</code>). The check passes if the script exits with code 0.", ask: "Script, for example <code>ping -n 1 192.168.1.1</code>", askBtn: "✏️ Enter script",
				set: func(c *Check, v string) string {
					if v == "" {
						return "empty"
					}
					c.Target = trunc(v, 500)
					return ""
				}},
			{q: "What counts as a problem?", cols: 1, opts: func() []ckOpt {
				return []ckOpt{{"Exit code is not 0", "code", false}, {"Output has a word…", "bad", false}, {"Output lacks a word…", "good", false}}
			}, need: func(v string) string {
				if v == "bad" {
					return "Which word in the output means a problem?"
				}
				if v == "good" {
					return "Which word must be in the output when all is well?"
				}
				return ""
			}, set: func(c *Check, v string) string {
				m, t, _ := strings.Cut(v, "|")
				c.Mode, c.Text = m, t
				return ""
			}},
			ckSevStep(),
		}
	case "file":
		return []ckStep{
			{q: "Path to the file or folder?", ask: "Full path, for example <code>C:\\Backups\\last.zip</code>", askBtn: "✏️ Enter path",
				set: func(c *Check, v string) string {
					if v == "" {
						return "empty"
					}
					c.Target = strings.Trim(v, `"`)
					return ""
				}},
			{q: "What should be checked?", cols: 1, opts: func() []ckOpt {
				return []ckOpt{{"Must exist", "exists", false}, {"Must not exist", "missing", false}, {"Size at most…", "size", false},
					{"Must be updated…", "stale", false}, {"Must not change…", "new", false}}
			}, need: func(v string) string {
				return map[string]string{"size": "Maximum size in MB, for example 500", "stale": "After how many hours without changes is it a problem? For example 24",
					"new": "A change within how many recent minutes is a problem? For example 10"}[v]
			}, set: func(c *Check, v string) string {
				m, t, _ := strings.Cut(v, "|")
				c.Mode = m
				if m == "exists" || m == "missing" {
					return ""
				}
				f, ok := ckNum(t)
				if !ok || f <= 0 {
					return "a positive number is required"
				}
				switch m {
				case "size":
					c.Thr = f
				case "stale":
					c.Win = int(f * 60)
				case "new":
					c.Win = int(f)
				}
				return ""
			}},
			ckSevStep(),
		}
	case "load":
		return []ckStep{
			{q: "What should be checked?", opts: func() []ckOpt { return []ckOpt{{"CPU", "cpu", false}, {"Memory (RAM)", "mem", false}} },
				set: func(c *Check, v string) string { c.Kind = v; return "" }},
			{q: "At what load should the bot notify? It writes if the load stays above this value for several checks in a row.", ask: "Threshold in percent, for example <code>90</code>",
				opts: func() []ckOpt { return []ckOpt{{"80%", "80", false}, {"90%", "90", false}, {"95%", "95", false}} }, set: setF("thr")},
			ckSevStep(),
		}
	case "bat":
		return []ckStep{
			{q: "At what charge should the bot notify? (while the PC is not charging)", ask: "Threshold in percent, for example <code>20</code>",
				opts: func() []ckOpt {
					return []ckOpt{{"10%", "10", false}, {"15%", "15", false}, {"20%", "20", false}, {"30%", "30", false}}
				}, set: setF("thr")},
			ckSevStep(),
		}
	case "reboot":
		s := ckSevStep()
		s.q = "The bot will check once an hour whether Windows is waiting for a restart (after updates).\n\n" + s.q
		return []ckStep{s}
	}
	return nil
}

func ckRank(c Check, rt *chkRT) int {
	switch {
	case c.Paused:
		return 6
	case rt.firing:
		return 3 - rt.lvl
	case !rt.known:
		return 4
	}
	return 5
}

func ckIcon(c Check, rt *chkRT) string {
	switch {
	case c.Paused:
		return "⏸"
	case rt.firing:
		return ckLvlEmoji[rt.lvl]
	case !rt.known:
		return "⚪"
	}
	return "🟢"
}

func ckScreen(arg string) (string, kbRows) {
	p := strings.Split(arg, ":")
	at := func(i int) string {
		if i < len(p) {
			return p[i]
		}
		return ""
	}
	switch p[0] {
	case "c":
		return ckCard(at(1))
	case "e":
		return ckEditScreen(at(1))
	case "o":
		return ckOptScreen(at(1), at(2))
	case "n":
		return ckTplScreen()
	case "w":
		return ckWizScreen(at(1))
	case "g":
		return ckGlobalScreen()
	case "ev":
		return ckEvScreen()
	case "l":
		n, _ := strconv.Atoi(at(1))
		return ckList(n)
	}
	return ckList(0)
}

const ckPerPage = 6

func ckList(page int) (string, kbRows) {
	ckMu.Lock()
	type row struct {
		c    Check
		icon string
		rank int
		val  string
	}
	var rs []row
	cnt := map[string]int{}
	for _, c := range ck.Checks {
		rt := ckRTOf(c.ID)
		r := row{ckView(c), ckIcon(c, rt), ckRank(c, rt), rt.val}
		rs = append(rs, r)
		cnt[r.icon]++
	}
	off := ck.Off
	ckMu.Unlock()
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].rank < rs[j].rank })
	pages := max((len(rs)+ckPerPage-1)/ckPerPage, 1)
	page = min(max(page, 0), pages-1)
	rows := kbRows{{btn("➕ New check", "p:ck:n")}}
	for _, r := range rs[min(page*ckPerPage, len(rs)):min(page*ckPerPage+ckPerPage, len(rs))] {
		l := r.icon + " " + ckTitle(r.c)
		if r.val != "" && !r.c.Paused {
			l += " — " + trunc(r.val, 14)
		}
		rows = append(rows, []map[string]string{btn(trunc(l, 40), "p:ck:c:"+r.c.ID)})
	}
	if pg := pagerRow("p:ck:l", page, pages); pg != nil {
		rows = append(rows, pg)
	}
	rows = append(rows, []map[string]string{btn("⚡ PC events", "p:ck:ev"), btn("⚙️ General", "p:ck:g")})
	rows = append(rows, nav("ck:l:"+strconv.Itoa(page)))
	t := "🔔 <b>Checks</b>\n\n" +
		"<b>What it is</b>\nThe bot watches the PC by itself and writes to this chat when something goes wrong: a program closed, a service stopped, a disk is full, a site does not open.\n\n" +
		"<b>How it works</b>\n• Each check runs on its own schedule.\n• An alert comes only after several failed checks in a row, so a short glitch is not reported.\n• When things are fine again, a \"✅ Recovered\" message comes.\n\n" +
		"<b>Buttons</b>\n• ➕ New check: pick a template and answer a few questions.\n• Tap a check: its state, history, settings, ▶ Check now.\n• ⚡ PC events: messages about lock, USB, power, internet.\n\n<b>Checks</b>\n"
	if len(rs) == 0 {
		t += "None yet. Tap \"➕ New check\"."
	} else {
		var parts []string
		for _, ic := range []string{"🔴", "🟡", "🔵", "⚪", "🟢", "⏸"} {
			if cnt[ic] > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", ic, cnt[ic]))
			}
		}
		t += strings.Join(parts, "\n") + "\n\nThe most important are at the top. Tap a check to see its history and settings."
	}
	if off {
		t += "\n\n⏸ <b>All checks are paused</b>: no messages will be sent. To resume: \"⚙️ General\"."
	}
	return t, rows
}

func ckSummary(c Check) string {
	var b strings.Builder
	fmt.Fprintf(&b, "What: %s: %s\n", esc(ckTitle(c)), esc(ckCond(c)))
	fmt.Fprintf(&b, "How often: every %s\n", ckIval(int(ckIvl(c).Seconds())))
	fmt.Fprintf(&b, "Alert: after %d %s in a row, %s\n", max(c.Fails, 1), ckN(max(c.Fails, 1), "check", "checks", "checks"), ckSevName(c.Sev))
	fmt.Fprintf(&b, "Remind: %s", ckMin(c.Remind))
	var acts []string
	if c.Auto {
		acts = append(acts, map[bool]string{true: "close the app itself", false: "restart the service itself"}[c.Kind == "proc"])
	}
	if c.Cmd != "" {
		acts = append(acts, "command ("+map[bool]string{true: "automatic", false: "on button"}[c.CmdAuto]+")")
	}
	if c.Shot {
		acts = append(acts, "screenshot")
	}
	if c.Top {
		acts = append(acts, "top processes")
	}
	if c.Reboot {
		acts = append(acts, "reboot button")
	}
	if len(acts) > 0 {
		b.WriteString("\nOn failure: " + strings.Join(acts, ", "))
	}
	return b.String()
}

func ckCard(id string) (string, kbRows) {
	ckMu.Lock()
	c := ckFind(id)
	if c == nil {
		ckMu.Unlock()
		return ckList(0)
	}
	cc := ckView(*c)
	rt := *ckRTOf(id)
	h := ckHists[id]
	var hh ckHist
	if h != nil {
		hh = ckHist{append([][2]int64(nil), h.R...), append([][3]int64(nil), h.B...)}
	}
	icon := ckIcon(cc, &rt)
	ckMu.Unlock()
	now := alNow()
	t := icon + " <b>" + esc(ckTitle(cc)) + "</b>\n" + esc(ckCond(cc)) + "\n\n"
	switch {
	case cc.Paused:
		t += "⏸ Paused: not being checked\n"
	case !rt.known && rt.err == "":
		t += "Not checked yet\n"
	case rt.known:
		t += "Now: " + esc(rt.val) + "\nChecked at " + rt.at.Format("15:04:05")
		if !rt.next.IsZero() && rt.next.After(now) {
			t += ", next at " + rt.next.Format("15:04:05")
		}
		t += "\n"
		if rt.firing {
			t += "⚠️ " + esc(rt.why) + "\n"
		} else if rt.fails > 0 && rt.fails < max(cc.Fails, 1) {
			t += fmt.Sprintf("⏳ %d failed %s in a row so far. An alert is sent after %d.\n", rt.fails, ckN(rt.fails, "check", "checks", "checks"), max(cc.Fails, 1))
		}
	}
	if rt.err != "" {
		t += "⚠️ Could not check: " + esc(rt.err) + "\n"
	}
	if cc.Snooze > now.Unix() {
		t += "🔕 Quiet until " + time.Unix(cc.Snooze, 0).In(now.Location()).Format("15:04") + "\n"
	}
	if len(hh.R) > 0 {
		last := ""
		for _, r := range hh.R[max(len(hh.R)-10, 0):] {
			last += map[bool]string{true: "🟢", false: ckLvlEmoji[int(r[1])]}[r[1] == 0]
		}
		up := func(h int) string {
			if u := ckUptime(&hh, now, h); u >= 0 {
				return strconv.FormatFloat(u, 'f', map[bool]int{true: 0, false: 1}[u == 100], 64) + "%"
			}
			return "—"
		}
		t += "\n<pre>24h " + ckSpark(&hh, now) + "\nUptime: 24h " + up(24) + ", 7d " + up(168) + "\nWas: " + last + "</pre>\n"
	}
	t += "\n" + ckSummary(cc)
	pa := btn("⏸ Pause", "ck:pa:"+id)
	if cc.Paused {
		pa = btn("▶ Resume", "ck:pa:"+id)
	}
	return t, kbRows{
		{btn("▶ Check now", "ck:run:"+id)},
		{pa, btn("✏️ Edit", "p:ck:e:"+id)},
		{btnStyle("🗑 Delete", "ck:del:"+id, "danger")},
		nav("ck:c:" + id),
	}
}

func ckView(c Check) Check {
	if roleOf(authUser) != roleViewer {
		return c
	}
	if c.Kind == "script" {
		c.Target = ""
		if c.Name == "" {
			c.Name = "Script"
		}
	}
	if c.Cmd != "" {
		c.Cmd = "(hidden)"
	}
	return c
}

func ckCopy(id string) (Check, bool) {
	if id == "new" {
		return ckWz().draft, ckWz().tpl != ""
	}
	ckMu.Lock()
	defer ckMu.Unlock()
	if c := ckFind(id); c != nil {
		return ckView(*c), true
	}
	return Check{}, false
}

func ckEditScreen(id string) (string, kbRows) {
	c, ok := ckCopy(id)
	if !ok {
		return ckList(0)
	}
	rows := kbRows{
		{btn("🎚 Importance", "p:ck:o:"+id+":sev"), btn("⏱ Interval", "p:ck:o:"+id+":int")},
		{btn("🔁 In a row", "p:ck:o:"+id+":fails"), btn("⏰ Reminders", "p:ck:o:"+id+":rem")},
	}
	row3 := []map[string]string{}
	if ckHasThr(c) {
		row3 = append(row3, btn("📐 Threshold", "p:ck:o:"+id+":thr"))
	}
	if ckIsMetric(c.Kind) {
		row3 = append(row3, btn("🚨 Critical", "p:ck:o:"+id+":crit"))
	}
	row3 = append(row3, btn("🛠 Actions", "p:ck:o:"+id+":act"))
	rows = append(rows, row3, []map[string]string{btn("✏️ Name", "ck:ask:"+id+":name")})
	if id == "new" {
		return "<b>✏️ New check settings</b>\n\n" + ckSummary(c), append(rows, []map[string]string{btn("◀ To summary", "p:ck:w:s")})
	}
	return "<b>✏️ " + esc(ckTitle(c)) + "</b>\n\n" + ckSummary(c) + "\n\n<i>Tap what you want to change.</i>", append(rows, nav("ck:e:"+id))
}

func ckHasThr(c Check) bool {
	return ckIsMetric(c.Kind) || c.Kind == "evlog" || (c.Kind == "file" && c.Mode == "size")
}

func ckOptions(c Check, field string) (title, help string, opts []ckOpt, ask string) {
	mk := func(label, val string, on bool) ckOpt { return ckOpt{label, val, on} }
	switch field {
	case "sev":
		return "🎚 Importance", "🔴 With sound.\n🟡 Silent: a message without sound.\nℹ️ In the list only.",
			[]ckOpt{mk("ℹ️ List only", "1", c.Sev == 1), mk("🟡 Silent", "2", c.Sev == 2), mk("🔴 With sound", "3", c.Sev == 3)}, ""
	case "int":
		var o []ckOpt
		for _, v := range []struct{ l, v string }{{"30 s", "30s"}, {"1 min", "1m"}, {"2 min", "2m"}, {"5 min", "5m"}, {"15 min", "15m"}, {"1 hour", "1h"}} {
			d, _ := ckDur(v.v, time.Minute)
			o = append(o, mk(v.l, v.v, int(d.Seconds()) == c.Interval))
		}
		return "⏱ How often to check", "More often means faster detection but more load on the PC and network.", o, "How often? For example <code>5m</code> or <code>30s</code> (from 10 seconds to 24 hours)"
	case "fails":
		var o []ckOpt
		for _, n := range []int{1, 2, 3, 5, 10} {
			o = append(o, mk(strconv.Itoa(n), strconv.Itoa(n), n == c.Fails))
		}
		return "🔁 Failures before an alert", "How many times in a row a check must fail before the bot writes. More means fewer false alarms.", o, "How many checks in a row? A number from 1 to 20"
	case "rem":
		var o []ckOpt
		for _, v := range []struct {
			l, v string
			m    int
		}{{"Off", "0", 0}, {"30 min", "30m", 30}, {"1 hour", "1h", 60}, {"4 hours", "4h", 240}, {"12 hours", "12h", 720}} {
			o = append(o, mk(v.l, v.v, v.m == c.Remind))
		}
		return "⏰ Remind", "While the problem persists, the bot will remind you at this interval (not after \"✅ Ack\").", o, "How often to remind? For example <code>2h</code>, or <code>0</code> for no reminders"
	case "thr", "crit":
		var o []ckOpt
		ps := map[string][]string{"cpu": {"70", "80", "90", "95"}, "mem": {"70", "80", "90", "95"}, "bat": {"10", "15", "20", "30"},
			"disk": {"5%", "10%", "15%", "20%", "5GB", "10GB", "20GB"}, "file": {"10", "100", "500", "1024"}, "evlog": {"1", "3", "5", "10"}}[c.Kind]
		for _, v := range ps {
			l := v
			switch {
			case strings.HasSuffix(v, "GB"):
				l = strings.TrimSuffix(v, "GB") + " GB"
			case c.Kind == "cpu" || c.Kind == "mem" || c.Kind == "bat":
				l = v + "%"
			case c.Kind == "file":
				l += " MB"
			}
			o = append(o, mk(l, v, false))
		}
		if field == "crit" {
			return "🚨 Critical threshold", "When the value reaches it, the message arrives with sound. \"Off\" means no critical threshold.",
				append(o, mk("Off", "off", c.Crit == nil)), "Critical threshold, a number. <code>off</code> removes it"
		}
		pr := "Threshold, a number"
		if c.Kind == "disk" {
			pr = "Threshold, for example <code>12%</code> or <code>30GB</code>"
		}
		return "📐 Threshold", "Current threshold: " + esc(ckCond(c)) + ".", o, pr
	case "name":
		return "✏️ Name", "", nil, "New name (up to 40 characters). <code>-</code> restores the default"
	}
	return "", "", nil, ""
}

func ckOptScreen(id, field string) (string, kbRows) {
	c, ok := ckCopy(id)
	if !ok {
		return ckList(0)
	}
	back := nav("ck:o:" + id + ":" + field)
	if field == "act" {
		return ckActScreen(id, c, back)
	}
	title, help, opts, ask := ckOptions(c, field)
	if title == "" {
		return ckEditScreen(id)
	}
	var row []map[string]string
	var out kbRows
	for _, o := range opts {
		l := o.label
		if o.on {
			l = "•" + l
		}
		row = append(row, btn(l, "ck:set:"+id+":"+field+":"+o.val))
		if len(row) == 3 || field == "sev" {
			out, row = append(out, row), nil
		}
	}
	if len(row) > 0 {
		out = append(out, row)
	}
	if ask != "" {
		out = append(out, []map[string]string{btn("✏️ Custom", "ck:ask:"+id+":"+field)})
	}
	t := "<b>" + title + "</b>\n\n" + help
	return t, append(out, back)
}

func ckActScreen(id string, c Check, back []map[string]string) (string, kbRows) {
	on := func(b bool) string { return map[bool]string{true: "on", false: "off"}[b] }
	var rows kbRows
	if c.Kind == "svc" {
		rows = append(rows, []map[string]string{btn("♻️ Auto-restart service: "+on(c.Auto), "ck:set:"+id+":auto:t")})
	}
	if c.Kind == "proc" && c.Mode == "stop" {
		rows = append(rows, []map[string]string{btn("🛑 Auto-close app: "+on(c.Auto), "ck:set:"+id+":auto:t")})
	}
	cmd := "💻 On-failure command: set"
	if c.Cmd != "" {
		cmd = "💻 Command: " + trunc(c.Cmd, 20)
	}
	rows = append(rows,
		[]map[string]string{btn(cmd, "ck:ask:"+id+":cmd")},
		[]map[string]string{btn("▶ Auto command: "+on(c.CmdAuto), "ck:set:"+id+":cauto:t")},
		[]map[string]string{btn("📸 Screenshot in message: "+on(c.Shot), "ck:set:"+id+":shot:t")},
		[]map[string]string{btn("📊 Top processes: "+on(c.Top), "ck:set:"+id+":top:t")},
		[]map[string]string{btn("🔄 Reboot button: "+on(c.Reboot), "ck:set:"+id+":reb:t")},
		back)
	return "<b>🛠 What to do on failure</b>\n\nThe message is always sent; here you choose what the bot does in addition. A reboot happens only when you press the button and confirm, never on its own.", rows
}

func ckTplScreen() (string, kbRows) {
	var rows kbRows
	for _, t := range ckTpls {
		rows = append(rows, []map[string]string{btn(t.label, "ck:wt:"+t.code)})
	}
	return "🔔 <b>New: something is wrong</b>\n\nWhat should the bot watch? Pick one: sensible settings are already filled in, you answer a couple of questions.\n\nThen: the bot messages you when it goes wrong, and again when it is fine. To do more than a message, add a rule with \"🔗 If problem\" afterwards.", append(rows, nav("ck:n"))
}

func ckWizTotal() (pos, total int) {
	steps := ckSteps(ckWz().tpl)
	for i, s := range steps {
		if s.skip != nil && s.skip(ckWz().draft) {
			continue
		}
		total++
		if i <= ckWz().step {
			pos = total
		}
	}
	return
}

func ckWizTitle() string {
	for _, t := range ckTpls {
		if t.code == ckWz().tpl {
			return t.label
		}
	}
	return ""
}

func ckWizScreen(arg string) (string, kbRows) {
	steps := ckSteps(ckWz().tpl)
	if ckWz().tpl == "" || len(steps) == 0 {
		return ckTplScreen()
	}
	if arg == "s" || ckWz().step >= len(steps) {
		d := ckWz().draft
		t := "<b>✅ Review and create</b>\n<b>" + esc(ckWizTitle()) + "</b>\n\n" + ckSummary(d)
		return t, kbRows{{btn("✅ Create", "ck:ws")}, {btn("✏️ Edit", "p:ck:e:new"), btn("❌ Cancel", "ck:wx")}}
	}
	st := steps[ckWz().step]
	pos, total := ckWizTotal()
	t := fmt.Sprintf("<b>➕ %s</b>\nStep %d of %d\n\n%s", esc(ckWizTitle()), pos, total, st.q)
	var rows kbRows
	if st.pick != "" {
		if ckWz().pick == nil {
			ckWz().pick = ckPickList(st.pick)
		}
		pages := max((len(ckWz().pick)+4)/5, 1)
		ckWz().page = min(max(ckWz().page, 0), pages-1)
		for i := ckWz().page * 5; i < min(ckWz().page*5+5, len(ckWz().pick)); i++ {
			rows = append(rows, []map[string]string{btn(ckWz().pick[i].label, "ck:wp:"+strconv.Itoa(i))})
		}
		if len(ckWz().pick) == 0 {
			t += "\n\n<i>Nothing found. Enter the name manually.</i>"
		}
		if pages > 1 {
			rows = append(rows, []map[string]string{btn("‹", "ck:wpg:"+strconv.Itoa(ckWz().page-1)), btn(fmt.Sprintf("%d/%d", ckWz().page+1, pages), "ck:wpg:"+strconv.Itoa(ckWz().page)), btn("›", "ck:wpg:"+strconv.Itoa(ckWz().page+1))})
		}
		sr := []map[string]string{btn("🔍 Search", "ck:wsr")}
		if ckWz().filter != "" {
			t += "\n\nFilter: <b>" + esc(ckWz().filter) + "</b>"
			sr = append(sr, btn("✖ Clear", "ck:wsr:x"))
		}
		rows = append(rows, sr)
	} else if st.opts != nil {
		cols := st.cols
		if cols == 0 {
			cols = 3
		}
		var row []map[string]string
		for _, o := range st.opts() {
			row = append(row, btn(o.label, "ck:wv:"+o.val))
			if len(row) == cols {
				rows, row = append(rows, row), nil
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	if st.ask != "" {
		l := st.askBtn
		if l == "" {
			l = "✏️ Custom"
		}
		rows = append(rows, []map[string]string{btn(l, "ck:wc")})
	}
	return t, append(rows, []map[string]string{btn("◀ Back", "ck:wb"), btn("❌ Cancel", "ck:wx")})
}

func ckGlobalScreen() (string, kbRows) {
	ckMu.Lock()
	off, dg := ck.Off, ck.Digest
	ckMu.Unlock()
	pa := btn("⏸ Pause all", "ck:gp")
	state := "All checks are running."
	if off {
		pa, state = btn("▶ Resume all checks", "ck:gp"), "⏸ All checks are paused: no messages will be sent."
	}
	mark := func(l, v string) map[string]string {
		if v == dg {
			l = "•" + l
		}
		return btn(l, "ck:gd:"+v)
	}
	ds := "off"
	if dg != "" {
		ds = "every day at " + dg
	}
	t := "<b>⚙️ General</b>\n\n" + state + "\n\n<b>Summary</b>: one message a day with what is broken and how many checks are OK. Now: " + ds + "."
	return t, kbRows{{pa}, {mark("Off", ""), mark("09:00", "09:00"), mark("20:00", "20:00")}, {btn("✏️ Summary time", "ck:gdc")}, nav("ck:g")}
}

func ckEvScreen() (string, kbRows) {
	t := "⚡ <b>PC events on " + esc(pcSelfName()) + "</b>\n\nA message in this chat when something happens on this PC. Each switch works on its own.\n\n" +
		"✅ <b>PC turned on</b>\nWhen Windows starts, the bot writes that this PC is on. Always on.\n"
	var rows kbRows
	for _, k := range []string{"notify.presence", "notify.lock", "notify.usb", "notify.power", "notify.net", "notify.apps"} {
		s := findSetting(k)
		on := settingBool(k)
		t += "\n<b>" + map[bool]string{true: "✅ ", false: "⬜ "}[on] + esc(s.Title) + "</b>\n" + esc(s.Help) + "\n"
		rows = append(rows, []map[string]string{btn(map[bool]string{true: "✅ ", false: "⬜ "}[on]+s.Title, "a:set:"+k+":"+map[bool]string{true: "off", false: "on"}[on])})
	}
	t += "\n<i>The switches of this PC are its own: each PC has its set. Open My PCs and switch to another PC to set its own.</i>\n"
	t += "\n<b>Your own text or actions</b>\nMake a rule: 🤖 Automation → ➕ New → ⚡ PC event."
	return t, append(rows, nav("ck:ev"))
}

func ckWizNextScreen() string {
	if ckWz().step >= len(ckSteps(ckWz().tpl)) {
		return "ck:w:s"
	}
	return "ck:w"
}

func ckWizApply(v string) string {
	steps := ckSteps(ckWz().tpl)
	if ckWz().step >= len(steps) {
		return ""
	}
	if msg := steps[ckWz().step].set(&ckWz().draft, v); msg != "" {
		return msg
	}
	ckWz().step++
	for ckWz().step < len(steps) && steps[ckWz().step].skip != nil && steps[ckWz().step].skip(ckWz().draft) {
		ckWz().step++
	}
	ckWz().filter, ckWz().page, ckWz().pick = "", 0, nil
	return ""
}

func ckSetOn(id, field, v string) (string, bool) {
	if field == "cauto" && roleOf(authUser) != roleOwner {
		return "only the owner can make a command run by itself", false
	}
	if id == "new" {
		if ckWz().tpl == "" {
			return "wizard closed", false
		}
		ckMu.Lock()
		m := ckSetField(&ckWz().draft, field, v)
		ckMu.Unlock()
		if m != "" {
			return m, false
		}
		return "ok", true
	}
	ckMu.Lock()
	c := ckFind(id)
	if c == nil {
		ckMu.Unlock()
		return "check deleted", false
	}
	msg := ckSetField(c, field, v)
	if msg == "" && (field == "cmd" || field == "cauto") && authUser != 0 {
		c.By = authUser
	}
	ckMu.Unlock()
	if msg != "" {
		return msg, false
	}
	ckSave()
	ckKick()
	return "saved", true
}

func ckAskPrompt(id, field string) string {
	c, _ := ckCopy(id)
	_, _, _, ask := ckOptions(c, field)
	if field == "cmd" {
		return "Command to run on failure (in the same shell as the script). <code>-</code> removes it"
	}
	return ask
}

func ckAct(rest string) (toast, next string, pop bool) {
	p := strings.Split(rest, ":")
	at := func(i int) string {
		if i < len(p) {
			return p[i]
		}
		return ""
	}
	switch p[0] {
	case "wt":
		for _, t := range ckTpls {
			if t.code == at(1) {
				d := ckDefault(ckTplKind(t.code))
				*ckWz() = ckWizard{tpl: t.code, draft: d}
				return "", "ck:w", false
			}
		}
		return "?", "", false
	case "wv":
		if m := ckWizApply(rest[min(3, len(rest)):]); m != "" {
			return m, "", false
		}
		return "", ckWizNextScreen(), false
	case "wp":
		i, err := strconv.Atoi(at(1))
		if err != nil || i < 0 || i >= len(ckWz().pick) {
			return "the list changed, choose again", "ck:w", false
		}
		if m := ckWizApply(ckWz().pick[i].val); m != "" {
			return m, "", false
		}
		return "", ckWizNextScreen(), false
	case "wpg":
		n, _ := strconv.Atoi(at(1))
		ckWz().page = n
		return "", "ck:w", false
	case "wb":
		steps := ckSteps(ckWz().tpl)
		s := min(ckWz().step, len(steps)) - 1
		for s >= 0 && steps[s].skip != nil && steps[s].skip(ckWz().draft) {
			s--
		}
		if s < 0 {
			return "", "ck:n", true
		}
		ckWz().step, ckWz().filter, ckWz().page, ckWz().pick = s, "", 0, nil
		return "", "ck:w", false
	case "wx":
		*ckWz() = ckWizard{}
		return "cancelled", "builder", true
	case "ws":
		d := ckWz().draft
		if err := ckValidate(d); err != nil {
			return err.Error(), "", false
		}
		d.By = authUser
		ckAdd(d)
		if roleOf(authUser) == roleOwner {
			ckMu.Lock()
			ck.Off = false
			ckMu.Unlock()
		}
		*ckWz() = ckWizard{}
		return "check created, the first result arrives soon", "builder", true
	case "wsr":
		if at(1) == "x" {
			ckWz().filter, ckWz().page, ckWz().pick = "", 0, nil
			return "", "ck:w", false
		}
		return "?", "", false
	case "set":
		id, field := at(1), at(2)
		v := strings.Join(p[min(3, len(p)):], ":")
		t, ok := ckSetOn(id, field, v)
		if !ok {
			return t, "", false
		}
		if field == "auto" || field == "cauto" || field == "shot" || field == "top" || field == "reb" {
			return t, "ck:o:" + id + ":act", false
		}
		return t, "ck:e:" + id, true
	case "pa":
		ckMu.Lock()
		c := ckFind(at(1))
		if c == nil {
			ckMu.Unlock()
			return "check deleted", "ck", true
		}
		c.Paused = !c.Paused
		t := map[bool]string{true: "paused", false: "enabled"}[c.Paused]
		ckRTOf(c.ID).next = alNow().Add(2 * time.Second)
		ckMu.Unlock()
		ckSave()
		ckKick()
		return t, "ck:c:" + at(1), false
	case "gp":
		ckMu.Lock()
		ck.Off = !ck.Off
		t := map[bool]string{true: "all checks paused", false: "checks enabled"}[ck.Off]
		ckMu.Unlock()
		ckSave()
		ckKick()
		return t, "ck:g", false
	case "gd":
		v := at(1)
		if v != "" {
			v += ":" + at(2)
		}
		return ckSetDigestTime(v)
	case "ack", "sn":
		return ckSnooze(at(1), p[0], at(2)), "", false
	}
	return "?", "", false
}

func ckSetDigestTime(v string) (string, string, bool) {
	if v != "" {
		var h, m int
		if _, err := fmt.Sscanf(v, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return "time like 09:00", "", false
		}
		v = fmt.Sprintf("%02d:%02d", h, m)
	}
	ckMu.Lock()
	ck.Digest = v
	ckSetDigest(alNow())
	ckMu.Unlock()
	ckSave()
	ckKick()
	return map[bool]string{true: "summary turned off", false: "summary at " + v}[v == ""], "ck:g", false
}

func ckMorning(now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, now.Location())
	if !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

func ckSnooze(id, op, arg string) string {
	now := alNow()
	ckMu.Lock()
	c := ckFind(id)
	rt := ckRTs[id]
	if c == nil || rt == nil || !rt.firing {
		ckMu.Unlock()
		return "the problem is already resolved"
	}
	toast := "acknowledged, no reminders until recovery"
	if op == "ack" {
		rt.ack, c.Snooze = true, 0
	} else {
		until := ckMorning(now)
		if arg != "m" {
			n, _ := strconv.Atoi(arg)
			if n <= 0 || n > 7*24*60 {
				n = 60
			}
			until = now.Add(time.Duration(n) * time.Minute)
		}
		rt.ack, c.Snooze = false, until.Unix()
		toast = "quiet until " + until.Format("15:04") + ", then I will remind you"
	}
	ckCfgDirty = true
	cc, mid := *c, rt.msgID
	txt := ckText(cc, rt, now)
	ckMu.Unlock()
	if mid != 0 {
		alGo(func() { alEdit(owner, mid, txt, ckKB(cc)) })
	}
	alGo(ckSaveIfDirty)
	return toast
}

func ckButton(chatID int64, rest string) string {
	p := strings.Split(rest, ":")
	at := func(i int) string {
		if i < len(p) {
			return p[i]
		}
		return ""
	}
	switch p[0] {
	case "wv":
		if steps := ckSteps(ckWz().tpl); ckWz().step < len(steps) && steps[ckWz().step].need != nil {
			v := rest[min(3, len(rest)):]
			if q := steps[ckWz().step].need(v); q != "" {
				askText(chatID, esc(q), "", func(chatID int64, text string) { ckWizText(chatID, v+"|"+text) })
				return ""
			}
		}
	case "wc":
		steps := ckSteps(ckWz().tpl)
		if ckWz().step >= len(steps) || steps[ckWz().step].ask == "" {
			return "choose a template first"
		}
		askText(chatID, steps[ckWz().step].ask, "", ckWizText)
		return ""
	case "wsr":
		if at(1) == "" {
			askText(chatID, "What to search for? Part of the name", "", func(chatID int64, text string) {
				ckWz().filter, ckWz().page, ckWz().pick = text, 0, nil
				panelGo(chatID, "ck:w")
			})
			return ""
		}
	case "ask":
		id, field := at(1), at(2)
		if _, ok := ckCopy(id); !ok {
			return "check deleted"
		}
		q := ckAskPrompt(id, field)
		if q == "" {
			return "this cannot be set for this check"
		}
		askText(chatID, q, "", func(chatID int64, text string) {
			t, ok := ckSetOn(id, field, text)
			if !ok {
				askRetry(chatID, "❌ "+esc(t))
				return
			}
			aiBack(chatID, "ck:e:"+id)
		})
		return ""
	case "gdc":
		askText(chatID, "At what time should the summary be sent? For example <code>09:00</code>", "09:00", func(chatID int64, text string) {
			if t, next, _ := ckSetDigestTime(strings.TrimSpace(text)); next == "" {
				askRetry(chatID, "❌ "+esc(t))
				return
			}
			panelGo(chatID, "ck:g")
		})
		return ""
	case "run":
		if !ckRunNow(at(1), chatID) {
			return "already being checked or deleted"
		}
		return "checking, the result will arrive as a message"
	case "del":
		c, ok := ckCopy(at(1))
		if !ok {
			return "already deleted"
		}
		id := at(1)
		askConfirm(chatID, "delete the check \""+ckTitle(c)+"\" together with its history?", func() {
			ckDelete(id)
			aiBack(chatID, "ck")
		})
		return ""
	case "shot":
		safeGo(func() { ckShotFn(chatID) })
		return "taking a screenshot"
	case "fix", "cmd", "reb":
		c, ok := ckCopy(at(1))
		if !ok {
			return "check deleted"
		}
		switch p[0] {
		case "fix":
			safeGo(func() { ckRunFix(c, chatID) })
			return "running…"
		case "cmd":
			askConfirm(chatID, "run the command: "+trunc(c.Cmd, 80)+"?", func() { safeGo(func() { ckRunCmd(c) }) })
		default:
			askConfirm(chatID, "reboot the PC now?", func() { post(chatID, sysPower("reboot"), "") })
		}
		return ""
	}
	toast, next, pop := ckAct(rest)
	switch {
	case next == "":
	case pop:
		aiBack(chatID, next)
	default:
		panelGo(chatID, next)
	}
	return toast
}

func ckWizText(chatID int64, text string) {
	if ckWz().tpl == "" {
		post(chatID, "The wizard is closed. Start again: /checks", "")
		return
	}
	if m := ckWizApply(text); m != "" {
		askRetry(chatID, "❌ "+esc(m))
		return
	}
	panelGo(chatID, ckWizNextScreen())
}

func aiBack(chatID int64, screen string) {
	for i := len(panelStack) - 1; i >= 0; i-- {
		if panelStack[i] == screen {
			panelStack = panelStack[:i]
			break
		}
	}
	showPanel(chatID, screen)
}

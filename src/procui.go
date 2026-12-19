package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const prPerPage = 8

type prGroup struct {
	Name string
	PIDs []int
	Mem  uint64
	CPU  float64
}

type procWin struct {
	PID   int
	Title string
}

var prLevels = []struct {
	Name  string
	Class uint32
}{{"Low", 0x40}, {"Lower", 0x4000}, {"Normal", 0x20}, {"Higher", 0x8000}, {"High", 0x80}}

func prLevelOf(class uint32) int {
	for i, l := range prLevels {
		if l.Class == class {
			return i
		}
	}
	return -1
}

var (
	prFilter   string
	prCPUMu    sync.Mutex
	prCPUAt    time.Time
	prCPUMap   map[int]float64
	prCPUBusy  bool
	prProcs    = listProcs
	prCPUSnap  = prSampleCPU
	prDetail   = prDetailOS
	prKill     = killPID
	prGetPrio  = procGetPrio
	prSetPrio  = procSetPrio
	prSuspend  = procSuspend
	prWindows  = procWindows
	prSelfPID  = os.Getpid
	prSelfName = func() string { p, _ := os.Executable(); return strings.ToLower(filepath.Base(p)) }
	prProtect  = map[string]bool{"system": true, "registry": true, "smss.exe": true, "csrss.exe": true,
		"wininit.exe": true, "winlogon.exe": true, "services.exe": true, "lsass.exe": true,
		"svchost.exe": true, "system idle process": true, "memory compression": true, "lsm.exe": true,
		"dwm.exe": true, "sihost.exe": true, "fontdrvhost.exe": true}
)

func init() {
	extScreens["pr"] = prScreen
	extButtons["pr"] = prButton
}

func prProtected(name string, pid int) bool {
	l := strings.ToLower(name)
	return prProtect[l] || pid == prSelfPID() || l == prSelfName() || pid == 0 || pid == 4
}

func prSampleCPU() map[int]float64 {
	m := map[int]float64{}
	for _, p := range topCPU(-1) {
		m[p.PID] = p.CPU
	}
	return m
}

func prCPU() map[int]float64 {
	prCPUMu.Lock()
	defer prCPUMu.Unlock()
	if (prCPUMap == nil || time.Since(prCPUAt) > 10*time.Second) && !prCPUBusy {
		prCPUBusy = true
		snap := prCPUSnap
		safeGo(func() {
			m := snap()
			prCPUMu.Lock()
			prCPUMap, prCPUAt, prCPUBusy = m, time.Now(), false
			prCPUMu.Unlock()
		})
	}
	if len(prCPUMap) == 0 {
		return nil
	}
	return prCPUMap
}

func prMatch(procs []ProcInfo, arg string) (match, refused []ProcInfo) {
	arg = strings.TrimSpace(arg)
	n, err := strconv.Atoi(arg)
	al := strings.ToLower(arg)
	for _, p := range procs {
		ln := strings.ToLower(p.Name)
		if err == nil && p.PID != n || err != nil && ln != al && ln != al+".exe" {
			continue
		}
		if prProtected(p.Name, p.PID) {
			refused = append(refused, p)
		} else {
			match = append(match, p)
		}
	}
	return
}

func prNames(l []ProcInfo, max int) string {
	var s []string
	for i, p := range l {
		if i == max {
			s = append(s, fmt.Sprintf("… and %d more", len(l)-max))
			break
		}
		s = append(s, p.Name+" — "+strconv.Itoa(p.PID))
	}
	return strings.Join(s, "\n")
}

func killAsk(chatID int64, arg string) {
	match, refused := prMatch(prProcs(), arg)
	switch {
	case len(match) == 0 && len(refused) > 0:
		post(chatID, "🛡 A system process or the bot itself cannot be ended:\n"+esc(prNames(refused, 5)), "")
	case len(match) == 0:
		post(chatID, "process not found: "+esc(trunc(arg, 40)), "")
	default:
		q := "End these processes?\n" + prNames(match, 8)
		if len(refused) > 0 {
			q = fmt.Sprintf("End these processes? Protected ones are skipped (%d).\n%s", len(refused), prNames(match, 8))
		}
		askConfirm(chatID, q, func() { killConfirmed(chatID, arg, match) })
	}
}

func killConfirmed(chatID int64, arg string, was []ProcInfo) {
	cur, _ := prMatch(prProcs(), arg)
	n := 0
	for _, p := range cur {
		for _, w := range was {
			if w.PID == p.PID && strings.EqualFold(w.Name, p.Name) && prKill(p.PID) {
				n++
			}
		}
	}
	post(chatID, fmt.Sprintf("Ended: %d of %d", n, len(was)), "")
}

func prDetailOS(pid int) (path string, start string) {
	p, t := procDetail(pid)
	if !t.IsZero() {
		start = t.Format("02.01 15:04")
	}
	return p, start
}

func prGroups(procs []ProcInfo, cpu map[int]float64, filter string, grouped bool) []prGroup {
	var out []prGroup
	idx := map[string]int{}
	f := strings.ToLower(filter)
	for _, p := range procs {
		if f != "" && !strings.Contains(strings.ToLower(p.Name), f) {
			continue
		}
		key := strings.ToLower(p.Name)
		if !grouped {
			key += "\x00" + strconv.Itoa(p.PID)
		}
		i, ok := idx[key]
		if !ok {
			i = len(out)
			idx[key] = i
			out = append(out, prGroup{Name: p.Name})
		}
		g := &out[i]
		g.PIDs, g.Mem, g.CPU = append(g.PIDs, p.PID), g.Mem+p.MemBytes, g.CPU+cpu[p.PID]
	}
	return out
}

func prSort(gs []prGroup, mode string) {
	sort.SliceStable(gs, func(i, j int) bool {
		a, b := gs[i], gs[j]
		switch mode {
		case "n":
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		case "c":
			if a.CPU != b.CPU {
				return a.CPU > b.CPU
			}
		}
		return a.Mem > b.Mem
	})
}

func prPages(n, page int) (pages, cur int) {
	pages = max((n+prPerPage-1)/prPerPage, 1)
	return pages, min(max(page, 0), pages-1)
}

func prMem(b uint64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.1fGB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%dMB", b>>20)
}

func prLabel(g prGroup) string {
	s := trunc(g.Name, 22)
	if len(g.PIDs) > 1 {
		s += fmt.Sprintf(" ×%d", len(g.PIDs))
	}
	return s + " — " + prMem(g.Mem)
}

var prSortName = map[string]string{"r": "RAM", "c": "CPU", "n": "Name"}
var prSortNext = map[string]string{"r": "c", "c": "n", "n": "r"}

func prScreen(arg string) (string, kbRows) {
	f := strings.Split(arg, ":")
	if len(f) > 0 && f[0] == "c" && len(f) >= 3 {
		pid, _ := strconv.Atoi(f[1])
		return prCard(pid, f[2] == "1")
	}
	if len(f) >= 3 && f[0] == "p" {
		pid, _ := strconv.Atoi(f[1])
		return prPrioScreen(pid, f[2] == "1")
	}
	if len(f) >= 1 && f[0] == "w" {
		page := 0
		if len(f) > 1 {
			page, _ = strconv.Atoi(f[1])
		}
		return prWinScreen(page)
	}
	page, mode, grouped := 0, "r", true
	if len(f) >= 4 && f[0] == "l" {
		page, _ = strconv.Atoi(f[1])
		if prSortName[f[2]] != "" {
			mode = f[2]
		}
		grouped = f[3] != "0"
	}
	return prList(page, mode, grouped)
}

func prList(page int, mode string, grouped bool) (string, kbRows) {
	procs := prProcs()
	var cpu map[int]float64
	cpuWait := false
	if mode == "c" {
		if cpu = prCPU(); cpu == nil {
			mode, cpuWait = "r", true
		}
	}
	gs := prGroups(procs, cpu, prFilter, grouped)
	prSort(gs, mode)
	pages, page := prPages(len(gs), page)
	var b strings.Builder
	b.WriteString("⚙️ <b>Processes</b>\n")
	fmt.Fprintf(&b, "Total: %d\nPage %d of %d\n", len(procs), page+1, pages)
	fmt.Fprintf(&b, "Sort: %s, %s\n", prSortName[mode], map[bool]string{true: "groups", false: "all"}[grouped])
	if cpuWait {
		b.WriteString("CPU is being measured: tap Sort again\n")
	}
	if prFilter != "" {
		fmt.Fprintf(&b, "Search: \"%s\" — %d\n", esc(trunc(prFilter, 20)), len(gs))
	}
	if len(gs) == 0 {
		b.WriteString("\nNothing found.")
	} else {
		b.WriteString("\nTap a process to open its card.")
	}
	tag := func(p int, m string, g bool) string {
		return fmt.Sprintf("pr:l:%d:%s:%s", p, m, map[bool]string{true: "1", false: "0"}[g])
	}
	var rows kbRows
	lo := page * prPerPage
	for i := lo; i < min(lo+prPerPage, len(gs)); i++ {
		g := gs[i]
		rows = append(rows, []map[string]string{btn(prLabel(g), fmt.Sprintf("p:pr:c:%d:%s", g.PIDs[0], map[bool]string{true: "1", false: "0"}[grouped]))})
	}
	rows = append(rows,
		[]map[string]string{btn("‹", "p:"+tag(max(page-1, 0), mode, grouped)), btn(fmt.Sprintf("%d/%d", page+1, pages), "p:noop"),
			btn("›", "p:"+tag(min(page+1, pages-1), mode, grouped))},
		[]map[string]string{btn("Sort: "+prSortName[prSortNext[mode]], "p:"+tag(0, prSortNext[mode], grouped)),
			btn(map[bool]string{true: "All", false: "Groups"}[grouped], "p:"+tag(0, mode, !grouped))},
	)
	last := []map[string]string{btn("🔍 Search", "pr:s"), btn("🪟 Windows", "p:pr:w:0")}
	if prFilter != "" {
		last = append(last, btn("✖ Reset", "pr:x"))
	}
	return b.String(), append(rows, last, nav("pr"))
}

func prFind(pid int, grouped bool) (name string, same []ProcInfo) {
	procs := prProcs()
	for _, p := range procs {
		if p.PID == pid {
			name = p.Name
		}
	}
	for _, p := range procs {
		if name != "" && (strings.EqualFold(p.Name, name) && (grouped || p.PID == pid)) {
			same = append(same, p)
		}
	}
	return
}

func prCard(pid int, grouped bool) (string, kbRows) {
	name, same := prFind(pid, grouped)
	if name == "" {
		return "The process has already exited.", kbRows{nav("pr")}
	}
	var mem uint64
	var pids []string
	cpu := prCPU()
	var c float64
	for _, p := range same {
		mem += p.MemBytes
		c += cpu[p.PID]
		if len(pids) < 10 {
			pids = append(pids, strconv.Itoa(p.PID))
		}
	}
	path, start := prDetail(same[0].PID)
	var b strings.Builder
	fmt.Fprintf(&b, "⚙️ <b>%s</b>\n", esc(trunc(name, 28)))
	more := ""
	if len(same) > 10 {
		more = fmt.Sprintf(" and %d more", len(same)-10)
	}
	fmt.Fprintf(&b, "Count: %d\nPID: %s%s\nMemory: %s\n", len(same), strings.Join(pids, ", "), more, prMem(mem))
	if cpu != nil {
		fmt.Fprintf(&b, "CPU: %.1f%%\n", c)
	}
	if lv := prLevelOf(prGetPrio(same[0].PID)); lv >= 0 {
		fmt.Fprintf(&b, "Priority: %s\n", prLevels[lv].Name)
	}
	var rd, wr uint64
	for _, p := range same {
		if a, c, ok := tkIO(p.PID); ok {
			rd, wr = rd+a, wr+c
		}
	}
	if rd+wr > 0 {
		fmt.Fprintf(&b, "I/O since start: read %s, write %s\n", human(float64(rd)), human(float64(wr)))
	}
	if path != "" {
		fmt.Fprintf(&b, "Path: <code>%s</code>\n", esc(path))
	}
	if start != "" {
		fmt.Fprintf(&b, "Started: %s\n", esc(start))
	}
	g := map[bool]string{true: "1", false: "0"}[grouped]
	var rows kbRows
	if prProtected(name, pid) {
		b.WriteString("\n🛡 A system process or the bot itself cannot be ended: Windows may crash and the bot would go away.")
	} else {
		rows = append(rows, []map[string]string{btnStyle("✖ End process", fmt.Sprintf("pr:k:%d", same[0].PID), "danger")})
		if len(same) > 1 {
			rows = append(rows, []map[string]string{btnStyle(fmt.Sprintf("✖ End all (%d)", len(same)), fmt.Sprintf("pr:ka:%d", same[0].PID), "danger")})
		}
		rows = append(rows, []map[string]string{btn("⚖ Priority", fmt.Sprintf("p:pr:p:%d:%s", same[0].PID, g)),
			btn("⏸ Pause", fmt.Sprintf("pr:sp:%d:%s", same[0].PID, g)), btn("▶ Resume", fmt.Sprintf("pr:rs:%d:%s", same[0].PID, g))})
	}
	row := []map[string]string{}
	if path != "" {
		row = append(row, btn("📂 Path", fmt.Sprintf("pr:o:%d", same[0].PID)))
	}
	row = append(row, btn("🔄", fmt.Sprintf("p:pr:c:%d:%s", pid, g)))
	return b.String(), append(rows, row, []map[string]string{btn("◀ Back", "p:back"), btn("🏠 Menu", "p:home")})
}

func prButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	switch act {
	case "s":
		askText(chatID, "What should I search for? Part of the process name.", "chrome", func(cid int64, t string) {
			prFilter = strings.TrimSpace(t)
			showPanel(cid, "pr")
		})
		return ""
	case "x":
		prFilter = ""
		showPanel(chatID, "pr")
		return "Search reset"
	case "k", "ka":
		pid, _ := strconv.Atoi(arg)
		name, same := prFind(pid, act == "ka")
		if name == "" {
			return "The process has already exited"
		}
		if prProtected(name, pid) {
			return "System process, not allowed"
		}
		q := fmt.Sprintf("end %s (PID %d)?", name, pid)
		if act == "ka" {
			q = fmt.Sprintf("end all %s (%d)?", name, len(same))
		}
		askConfirm(chatID, q, func() { prKillConfirmed(chatID, pid, name, act == "ka") })
		return ""
	case "pp", "sp", "rs":
		return prProcAct(chatID, act, arg)
	case "kw":
		pid, _ := strconv.Atoi(arg)
		name, _ := prFind(pid, false)
		if name == "" {
			return "The window is already closed"
		}
		if prProtected(name, pid) {
			return "System process, not allowed"
		}
		askConfirm(chatID, fmt.Sprintf("end %s (PID %d) together with its window?", name, pid), func() { prKillConfirmed(chatID, pid, name, false) })
		return ""
	case "o":
		pid, _ := strconv.Atoi(arg)
		if path, _ := prDetail(pid); path != "" {
			post(chatID, "📂 <b>Path</b>\n\n<code>"+esc(path)+"</code>", "")
			return ""
		}
		return "Path unknown"
	}
	return "unknown action"
}

func prKillConfirmed(chatID int64, pid int, name string, all bool) {
	cur, same := prFind(pid, all)
	if !strings.EqualFold(cur, name) || prProtected(cur, pid) {
		post(chatID, "The process has changed or is protected; nothing was ended.", "")
		return
	}
	n := 0
	for _, p := range same {
		if !prProtected(p.Name, p.PID) && prKill(p.PID) {
			n++
		}
	}
	post(chatID, fmt.Sprintf("Ended: %d of %d (%s)", n, len(same), esc(name)), "")
	showPanel(chatID, "pr")
}

func prPrioScreen(pid int, grouped bool) (string, kbRows) {
	name, same := prFind(pid, grouped)
	g := map[bool]string{true: "1", false: "0"}[grouped]
	back := []map[string]string{btn("◀ Back", "p:back"), btn("🏠 Menu", "p:home")}
	if name == "" {
		return "The process has already exited.", kbRows{nav("pr")}
	}
	cur := prLevelOf(prGetPrio(pid))
	text := fmt.Sprintf("⚖ <b>Priority</b>: %s\nCount: %d.\n\nThe higher the priority, the more CPU time the process gets.\n\"High\" may starve everything else.", esc(trunc(name, 28)), len(same))
	var rows kbRows
	for i, l := range prLevels {
		t := l.Name
		if i == cur {
			t = "• " + t
		}
		rows = append(rows, []map[string]string{btn(t, fmt.Sprintf("pr:pp:%d:%d:%s", pid, i, g))})
	}
	return text, append(rows, back)
}

func prProcAct(chatID int64, act, arg string) string {
	f := strings.Split(arg, ":")
	if len(f) < 2 {
		return "unknown action"
	}
	pid, _ := strconv.Atoi(f[0])
	lvl := -1
	g := f[len(f)-1]
	if act == "pp" {
		if len(f) < 3 {
			return "unknown action"
		}
		lvl, _ = strconv.Atoi(f[1])
		if lvl < 0 || lvl >= len(prLevels) {
			return "unknown level"
		}
	}
	name, same := prFind(pid, g == "1")
	if name == "" {
		return "The process has already exited"
	}
	if prProtected(name, pid) {
		return "System process, not allowed"
	}
	var pids []int
	for _, p := range same {
		if !prProtected(p.Name, p.PID) {
			pids = append(pids, p.PID)
		}
	}
	card := "pr:c:" + strconv.Itoa(pid) + ":" + g
	switch act {
	case "pp":
		n := 0
		for _, p := range pids {
			if prSetPrio(p, prLevels[lvl].Class) {
				n++
			}
		}
		showPanel(chatID, card)
		if n == 0 {
			return "Failed: are administrator rights required?"
		}
		return fmt.Sprintf("Priority \"%s\": %d of %d", prLevels[lvl].Name, n, len(pids))
	case "rs":
		n := prSuspend(pids, false)
		return fmt.Sprintf("Threads resumed: %d", n)
	}
	askConfirm(chatID, fmt.Sprintf("suspend %s (%d)? Its windows will freeze until you tap \"Resume\".", name, len(pids)), func() {
		cur, same := prFind(pid, g == "1")
		if !strings.EqualFold(cur, name) {
			post(chatID, "The process has changed; nothing was suspended.", "")
			return
		}
		pids = pids[:0]
		for _, p := range same {
			if !prProtected(p.Name, p.PID) {
				pids = append(pids, p.PID)
			}
		}
		n := prSuspend(pids, true)
		post(chatID, fmt.Sprintf("⏸ Threads suspended: %d (%s)", n, esc(name)), "")
		showPanel(chatID, card)
	})
	return ""
}

func prWinScreen(page int) (string, kbRows) {
	names := map[int]string{}
	for _, p := range prProcs() {
		names[p.PID] = p.Name
	}
	var ws []procWin
	for _, w := range prWindows() {
		if names[w.PID] != "" && !prProtected(names[w.PID], w.PID) {
			ws = append(ws, w)
		}
	}
	pages, page := prPages(len(ws), page)
	text := fmt.Sprintf("🪟 <b>Windows</b>\n\nOpen windows. Tap a window to end its process.\n\nWindows: %d\nPage %d of %d", len(ws), page+1, pages)
	if len(ws) == 0 {
		text += "\n\nNo windows visible."
	}
	var rows kbRows
	for i := page * prPerPage; i < min((page+1)*prPerPage, len(ws)); i++ {
		w := ws[i]
		rows = append(rows, []map[string]string{btn(trunc(w.Title, 22)+" — "+trunc(names[w.PID], 10), fmt.Sprintf("pr:kw:%d", w.PID))})
	}
	rows = append(rows, []map[string]string{btn("‹", fmt.Sprintf("p:pr:w:%d", max(page-1, 0))), btn(fmt.Sprintf("%d/%d", page+1, pages), "p:noop"),
		btn("›", fmt.Sprintf("p:pr:w:%d", min(page+1, pages-1)))})
	return text, append(rows, nav(fmt.Sprintf("pr:w:%d", page)))
}

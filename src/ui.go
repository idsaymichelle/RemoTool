package main

import (
	"fmt"
	"hash/fnv"
	"html"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	panelMsg    int64
	panelChat   int64
	panelScreen string
	panelHash   uint64
	panelPend   bool
	panelLate   string
	panelGen    int
	panelStack  []string
)

func esc(s string) string { return html.EscapeString(s) }

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

func bar(pct float64) string {
	f := min(max(int(pct/10+0.5), 0), 10)
	return strings.Repeat("█", f) + strings.Repeat("░", 10-f)
}

func pct(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) / float64(total) * 100
}

type kbRows = [][]map[string]string

var staticScreens = map[string]bool{"settings": true, "params": true, "more": true, "fav": true,
	"in": true, "in:mc": true, "in:m": true, "in:g": true, "g": true, "mk": true, "builder": true, "us:new": true,
	"ck:n": true, "ck:g": true, "dv:help": true, "dv:guide": true, "wu:done": true, "term": true}

func nav(screen string) []map[string]string {
	if id, _, _ := strings.Cut(screen, ":"); staticScreens[id] || staticScreens[screen] {
		return []map[string]string{btn("◀ Back", "p:back"), btn("🏠 Menu", "p:home")}
	}
	return []map[string]string{btn("◀ Back", "p:back"), btn("🔄", "p:"+screen), btn("🏠 Menu", "p:home")}
}

func panelGo(chatID int64, screen string) {
	own := chatID == panelChat
	if !own {
		panelStack = panelStack[:0]
	}
	if screen == "home" {
		panelStack = panelStack[:0]
	} else if own {
		panelPush(screen)
	}
	showPanel(chatID, screen)
}

func navUp(parent string) []map[string]string {
	return []map[string]string{btn("◀ Back", "p:"+parent), btn("🏠 Menu", "p:home")}
}

var deepScreens = map[string]bool{"ap:c": true, "ap:wc": true, "ap:pc": true, "ts:v": true, "bn:e": true, "bn:i": true}

func panelDeeper(cur, next string) bool {
	kind := func(s string) string {
		a, rest, _ := strings.Cut(s, ":")
		k, _, _ := strings.Cut(rest, ":")
		return a + ":" + k
	}
	return deepScreens[kind(next)] && kind(cur) != kind(next)
}

func panelPush(next string) {
	cur := panelScreen
	if cur == "" || cur == next {
		return
	}
	idC, _, _ := strings.Cut(cur, ":")
	idN, _, _ := strings.Cut(next, ":")
	if idC == idN && cur != idC && !panelDeeper(cur, next) {
		return
	}
	panelStack = append(panelStack, cur)
	if len(panelStack) > 20 {
		panelStack = panelStack[1:]
	}
}

type menuItem struct{ Label, Data string }

var homeMenu = [][]menuItem{
	{{"📸 Screenshot", "a:screen"}, {"📺 Screen", "p:lv"}, {"🎥 Cam & mic", "p:cam"}},
	{{"🪟 Windows", "p:win"}, {"⌨️ Input", "p:in"}, {"🎵 Media", "p:media"}},
	{{"📁 Files", "p:files"}, {"📋 Clipboard", "p:clip"}, {"🚀 Apps", "p:ap"}},
	{{"💻 Command", "p:term"}, {"🧰 Tasks", "p:tk"}, {"⚡ Power", "p:power"}},
	{{"🤖 Automation", "p:builder"}, {"🛠 Settings", "p:settings"}, {"☰ More", "p:more"}},
	{{"🖥 My PCs", "p:pcs"}},
}

var moreMenu = []struct {
	Title string
	Items []menuItem
}{
	{"Hardware and system", []menuItem{{"📊 Status", "p:status"}, {"🔌 Devices", "p:dev"}, {"🧹 System", "p:sy"}, {"🔄 Updates", "p:wu"}}},
	{"Tools", []menuItem{{"🗂 Registry", "p:rg:0"}, {"❓ Help", "p:g"}}},
}

func menuRows(m [][]menuItem) kbRows {
	var rows kbRows
	for _, r := range m {
		var row []map[string]string
		for _, it := range r {
			row = append(row, btn(it.Label, it.Data))
		}
		rows = append(rows, row)
	}
	return rows
}

func homeScreen() (string, kbRows) {
	s := sysSnapshot()
	var b strings.Builder
	b.WriteString("💻 <b>" + esc(pcSelfName()) + "</b>")
	if mem, _, _ := pcView(); len(mem.PCs) > 1 {
		b.WriteString("   ▶️ now controlled")
	}
	fmt.Fprintf(&b, "\n\nCPU %.0f%%   RAM %.0f%%", s.CPUPercent, pct(s.MemUsed, s.MemTotal))
	if s.DiskTotal > 0 {
		fmt.Fprintf(&b, "   %s %s free", homeDrive(), human(float64(s.DiskTotal-s.DiskUsed)))
	}
	b.WriteString("\nUptime " + dur(int(s.UptimeSec)))
	if s.BatPercent >= 0 {
		icon := "🔋"
		if s.BatCharging {
			icon = "🔌"
		}
		fmt.Fprintf(&b, "   %s %d%%", icon, s.BatPercent)
	}
	return b.String(), menuRows(homeMenu)
}

func homeDrive() string {
	if d := os.Getenv("SystemDrive"); d != "" {
		return d
	}
	return "Disk"
}

func localIP() string {
	c, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer c.Close()
	if a, ok := c.LocalAddr().(*net.UDPAddr); ok && a.IP.To4() != nil && !a.IP.IsLoopback() {
		return a.IP.String()
	}
	return ""
}

func moreScreen() (string, kbRows) {
	text := "☰ <b>More</b>"
	var rows kbRows
	for _, sec := range moreMenu {
		text += "\n\n<b>" + sec.Title + "</b>\n"
		var row []map[string]string
		var names []string
		for _, it := range sec.Items {
			row = append(row, btn(it.Label, it.Data))
			names = append(names, it.Label)
		}
		text += strings.Join(names, "   ")
		rows = append(rows, row)
	}
	return text, append(rows, nav("more"))
}

var termRecent []string

func termScreen() (string, kbRows) {
	var b strings.Builder
	b.WriteString("💻 <b>Command</b>\n\n" +
		"Pick a language below and send the code. It runs on the PC, and the output comes back here.\n\n" +
		"<b>Examples</b>\n" +
		"• cmd: <code>dir C:\\</code>\n" +
		"• PowerShell: <code>Get-Process | Select -First 5</code>\n\n" +
		"<b>Good to know</b>\n" +
		"• Edit your message, and the code runs again.\n" +
		"• A program that hangs: tap «⏹ Stop».\n" +
		"• A program that waits for typing (<code>pause</code>, a question) needs a terminal session.")
	b.WriteString("\n\n<b>🖥 Terminal sessions</b>\nA cmd or PowerShell window that keeps its folder, variables and history between commands and can answer questions. It opens in the folder that is open in 📁 Files.")
	rows := kbRows{{btn("⬛️ cmd", "tm:l:cmd"), btn("🟦 PowerShell", "tm:l:ps")},
		{btn("🖥 Sessions", "p:ts"), btn("🕘 History", "p:termh")}}
	return b.String(), append(rows, nav("term"))
}

func termHistScreen() (string, kbRows) {
	termRecent = termRecent[:0]
	seen := map[string]bool{}
	mine := history[authUser]
	for i := len(mine) - 1; i >= 0 && len(termRecent) < 10; i-- {
		h := mine[i]
		_, key := replyKeys[strings.TrimSpace(h)]
		code := !strings.HasPrefix(h, "/") || strings.HasPrefix(h, "/cmd ") || strings.HasPrefix(h, "/pwsh ") || strings.HasPrefix(h, "/py ")
		if code && !key && strings.TrimSpace(h) != "" && !seen[h] {
			seen[h] = true
			termRecent = append(termRecent, h)
		}
	}
	text := "🕘 <b>History</b>\n\nTap a command to run it again."
	if len(termRecent) == 0 {
		text = "🕘 <b>History</b>\n\n<i>No commands yet.</i>"
	}
	var rows kbRows
	for i, c := range termRecent {
		rows = append(rows, []map[string]string{btn(trunc(strings.ReplaceAll(c, "\n", " ⏎ "), 40), "tm:h:"+strconv.Itoa(i)+":"+fileTag(c))})
	}
	return text, append(rows, []map[string]string{btn("◀ Back", "p:term"), btn("🏠 Menu", "p:home")})
}

func termButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	switch act {
	case "l":
		cmd, name, ph := "/cmd", "cmd", "dir C:\\"
		switch arg {
		case "ps":
			cmd, name, ph = "/pwsh", "PowerShell", "Get-Process | Select -First 5"
		case "py":
			cmd, name, ph = "/py", "Python", "print(2**10)"
		}
		askTextKeep(chatID, "Code for <b>"+name+"</b>: send it as a message. Example: <code>"+esc(ph)+"</code>", func(c int64, t string) {
			recordCmd(c, cmd+" "+t, cmd+" "+t, nil)
			if askIn != 0 {
				runLangSet(srcKey{c, askIn}, cmd)
			}
			handle(c, askIn, cmd+" "+t, nil)
		})
		return ""
	case "h":
		n, tag, _ := strings.Cut(arg, ":")
		if i, err := strconv.Atoi(n); err == nil && i >= 0 && i < len(termRecent) && tag != "" && fileTag(termRecent[i]) == tag {
			handle(chatID, 0, termRecent[i], nil)
			return "Running"
		}
		return "The list changed: open it again"
	case "set":
		if ownerSetting[arg] && roleOf(authUser) != roleOwner {
			return "owner only"
		}
		if sg := findSetting(arg); sg != nil {
			askText(chatID, "<b>"+esc(sg.Title)+"</b> — new value:\n<i>"+esc(sg.Help)+"</i>", showSetting(sg), func(c int64, t string) {
				r, err := setSetting(arg, t)
				if err != nil {
					askRetry(c, "❌ "+esc(err.Error()))
					return
				}
				post(c, "✅ "+esc(r), "")
				resetPanel(c)
				showPanel(c, "params")
			})
		}
	case "clip":
		askText(chatID, "What text should be put into the PC clipboard?", "text", func(c int64, t string) {
			post(c, esc(sysClip(t)), "")
			resetPanel(c)
			showPanel(c, "clip")
		})
	}
	return ""
}

func init() {
	extButtons["tm"] = termButton
	extButtons["fu"] = fileUploadHint
	extButtons["fz"] = func(chatID int64, rest string) string {
		if n, ok := strings.CutPrefix(rest, "x:"); ok {
			if id, _ := strconv.Atoi(n); zipCancel(id) {
				return "Cancelling"
			}
			delMsg(chatID, cbMsg)
			return "Already finished"
		}
		dir := cwd
		safeGo(func() { zipAndSend(chatID, dir) })
		return "Packing the folder"
	}
	extButtons["fd"] = func(chatID int64, rest string) string {
		ds := fsDrives()
		if i, err := strconv.Atoi(rest); err == nil && i >= 0 && i < len(ds) {
			openFiles(chatID, ds[i].Root)
			return ""
		}
		return "The drive list changed: open it again"
	}
	extButtons["ch"] = func(chatID int64, rest string) string {
		t := chButton(chatID, "ch:"+rest)
		if rest != "file" {
			showPanel(chatID, "clip")
		}
		return t
	}
}

func clipPanel() (string, kbRows) {
	text, rows := chScreen()
	if !settingBool("clip.history") {
		text += "\n\n<i>History is off: Settings → Parameters.</i>"
	}
	return text, append(append(kbRows{{btn("✏️ Write", "tm:clip"), btn("🖼 Image", "a:clipimg")}}, rows...), nav("clip"))
}

func uninstScreen() (string, kbRows) {
	exe, _ := os.Executable()
	return "🗑 <b>Uninstall RemoTool from this PC</b>\n\n<b>What is removed</b>\n• the program itself <code>" + esc(filepath.Base(exe)) + "</code>\n• autostart and Task Scheduler jobs\n• settings, history and temporary files\n• what RemoTool downloaded for itself: ffmpeg (also the one it installed through winget)\n\n<b>What stays</b>\n• ffmpeg and other programs you installed yourself\n• files you saved or received through the bot", kbRows{
		{btnStyle("🗑 Uninstall now", "a:uninst", "danger")},
		nav("uninst"),
	}
}

func statusScreen() string {
	s := sysSnapshot()
	var b strings.Builder
	b.WriteString("📊 <b>Status</b>\n<pre>")
	fmt.Fprintf(&b, "CPU  %3.0f%% %s\n", s.CPUPercent, bar(s.CPUPercent))
	extra := sparkFor("cpu")
	if mhz, ok := metricValue("cpu.mhz"); ok && mhz > 0 {
		extra = fmt.Sprintf("%.1fGHz %s", mhz/1000, extra)
	}
	if extra != "" {
		b.WriteString("     " + extra + "\n")
	}
	if s.MemTotal > 0 {
		p := pct(s.MemUsed, s.MemTotal)
		fmt.Fprintf(&b, "RAM  %3.0f%% %s\n     %s of %s\n", p, bar(p), human(float64(s.MemUsed)), human(float64(s.MemTotal)))
	}
	if s.DiskTotal > 0 {
		p := pct(s.DiskUsed, s.DiskTotal)
		fmt.Fprintf(&b, "Disk %3.0f%% %s\n     free %s of %s\n", p, bar(p), human(float64(s.DiskTotal-s.DiskUsed)), human(float64(s.DiskTotal)))
	}
	for _, m := range metricsMatching("disk.*.used%") {
		vol := strings.TrimSuffix(strings.TrimPrefix(m.Key, "disk."), ".used%")
		if free, ok := metricValue("disk." + vol + ".free"); ok {
			fmt.Fprintf(&b, "%-4s %3.0f%% %s\n     free %s\n", vol+":", m.Value, bar(m.Value), human(free))
		}
	}
	if g, ok := metricValue("gpu.util"); ok {
		fmt.Fprintf(&b, "GPU  %3.0f%% %s\n", g, bar(g))
	}
	if rx, ok := metricValue("net.rx"); ok {
		tx, _ := metricValue("net.tx")
		fmt.Fprintf(&b, "Net ↓%s/s ↑%s/s\n", human(rx), human(tx))
	}
	if r, ok := metricValue("disk.io.read"); ok {
		w, _ := metricValue("disk.io.write")
		fmt.Fprintf(&b, "Disk read %s/s\n     write %s/s\n", human(r), human(w))
	}
	if c, ok := metricValue("mem.commit"); ok {
		l, _ := metricValue("mem.commit.limit")
		fmt.Fprintf(&b, "Swap %s of %s\n", human(c), human(l))
	}
	b.WriteString("</pre>")
	if a := alertsActive(); a != "" {
		b.WriteString(a + "\n")
	}
	if s.BatPercent >= 0 {
		icon := map[bool]string{true: "🔌", false: "🔋"}[s.BatCharging]
		fmt.Fprintf(&b, "%s Battery <b>%d%%</b>\n", icon, s.BatPercent)
	}
	if idle := sysIdle(); idle >= 0 {
		fmt.Fprintf(&b, "🧍 Idle: %s\n", dur(idle))
	}
	fmt.Fprintf(&b, "⏱ Uptime: %s", dur(int(s.UptimeSec)))
	return b.String()
}

func mediaScreen() (string, kbRows) {
	vol := sysVol("")
	mute := btn("🔇 Mute", "a:vol:m")
	if strings.Contains(vol, "(mute)") {
		mute = btn("🔊 Unmute", "a:vol:m")
	}
	text := "🎵 <b>Media</b>\n\n" + esc(vol) +
		"\n\n<b>Buttons</b>\n" +
		"• ⏯ ⏮ ⏭ control what is playing now: Spotify, YouTube in a browser and so on.\n" +
		"• 🔉 🔊 change the volume by 10.\n" +
		"• ✏️ Exact: type any number from 0 to 100.\n\n" +
		"<i>YouTube switches tracks only inside a playlist or a mix.</i>"
	return text, kbRows{
		{btn("⏮", "a:media:prev"), btn("⏯", "a:media:play"), btn("⏭", "a:media:next")},
		{btn("🔉 −10", "a:vol:-10"), mute, btn("🔊 +10", "a:vol:+10")},
		{btn("✏️ Exact", "a:vol:ask")},
		{btn("🎧 Play voice or audio on the PC", "p:pl")},
		nav("media"),
	}
}

func mediaCmd(chatID int64, a string) {
	if a == "" {
		resetPanel(chatID)
		showPanel(chatID, "media")
		return
	}
	sendText(chatID, sysMedia(a))
}

const jobsCap = 10

func jobsScreen() (string, kbRows) {
	var b strings.Builder
	var rows kbRows
	b.WriteString("⏱ <b>Timers</b>\n\nRun a rule or a command once later, or again and again.\n")
	if len(st.Sched) > 0 {
		b.WriteString("\n<b>Timers</b>\n")
		for i, j := range st.Sched {
			if i == jobsCap {
				fmt.Fprintf(&b, "<i>…and %d more (/jobs)</i>\n", len(st.Sched)-jobsCap)
				break
			}
			when := time.Unix(j.Next, 0).Format("02.01 15:04")
			if j.Every > 0 {
				when += ", then every " + dur(int(j.Every))
			}
			fmt.Fprintf(&b, "• #%d %s\n  <code>%s</code>\n", j.ID, when, esc(trunc(j.Cmd, 40)))
			rows = append(rows, []map[string]string{btn("✖ Delete #"+strconv.Itoa(j.ID), "a:unjob:"+strconv.Itoa(j.ID))})
		}
	}
	run := runningJobs()
	if len(run) > 0 {
		b.WriteString("\n<b>Running now</b>\n")
		for i, j := range run {
			if i == jobsCap {
				fmt.Fprintf(&b, "<i>…and %d more</i>\n", len(run)-jobsCap)
				break
			}
			fmt.Fprintf(&b, "• #%d %s, %s\n", j.id, langName[j.lang], dur(int(time.Since(j.start).Seconds())))
			rows = append(rows, []map[string]string{btnStyle("⏹ Stop #"+strconv.Itoa(j.id), "a:stop:"+strconv.Itoa(j.id), "danger")})
		}
	}
	if len(run) == 0 && len(st.Sched) == 0 {
		b.WriteString("\n<i>No timers yet.</i>\n")
	}
	b.WriteString("\n<b>Buttons</b>\n• ➕ New timer: choose when, then a rule or a command.\n• ✖ Delete: removes a timer. ⏹ Stop: ends a running command.")
	return b.String(), append(rows, []map[string]string{btnStyle("➕ New timer", "p:jobs:new", "success")}, nav("jobs"))
}

func settingsScreen() (string, kbRows) {
	onoff := func(b bool) string { return map[bool]string{true: "on", false: "off"}[b] }
	mark := func(b bool) string { return map[bool]string{true: "✅ ", false: "⬜ "}[b] }
	auto := autostartOn()
	admin := isElevated()
	text := "🛠 <b>Settings</b>\n\n" +
		"🚀 Autostart: <b>" + onoff(auto) + "</b>\n<i>RemoTool starts together with Windows.</i>\n\n" +
		"🛡 Admin mode: <b>" + onoff(admin) + "</b>" + adminPending(admin) + "\n<i>Needed to control windows that run as administrator.</i>\n\n" +
		"More in ❓ Help → Settings.\n<i>RemoTool " + esc(version) + "</i>"
	return text, kbRows{
		{btn(mark(auto)+"Autostart", "p:as"), btn(mark(admin)+"Admin mode", "a:admin:"+map[bool]string{true: "off", false: "on"}[admin])},
		{btn("⚙️ Options", "p:params"), btn("👥 Access", "p:us"), btn("📈 Bot load", "p:perf")},
		{btn("📡 Stream keys", "p:sk")},
		{btn("📦 Big files", "p:mk")},
		{btn("ℹ️ Info", "p:info"), btn("💾 Backup", "p:bk")},
		{btnStyle("🗑 Uninstall", "p:uninst", "danger")},
		nav("settings"),
	}
}

func paramsScreen() (string, kbRows) {
	var b strings.Builder
	b.WriteString("⚙️ <b>Parameters</b>\n")
	var rows kbRows
	group := ""
	for i := range registry {
		s := &registry[i]
		if s.Key == "admin.mode" || strings.HasPrefix(s.Key, "notify.") {
			continue
		}
		if s.Group != group {
			group = s.Group
			b.WriteString("\n<b>" + esc(group) + "</b>\n")
		}
		fmt.Fprintf(&b, "• %s: <b>%s</b>\n  <i>%s</i>\n", esc(s.Title), esc(showSetting(s)), esc(s.Help))
		var data, label string
		switch s.Type {
		case "bool":
			on := settingBool(s.Key)
			data = "a:set:" + s.Key + ":" + map[bool]string{true: "off", false: "on"}[on]
			label = map[bool]string{true: "✅ ", false: "⬜ "}[on] + s.Title
		case "enum":
			next := s.Enum[0]
			for j, e := range s.Enum {
				if e == settingStr(s.Key) {
					next = s.Enum[(j+1)%len(s.Enum)]
				}
			}
			data, label = "a:set:"+s.Key+":"+next, "🔁 "+s.Title+": "+next
		default:
			data, label = "tm:set:"+s.Key, "✏️ "+s.Title
		}
		if len(data) <= 64 {
			rows = append(rows, []map[string]string{btn(label, data)})
		}
	}
	return b.String(), append(rows, nav("params"))
}

func fitLines(s string, n int) string {
	ls := strings.Split(s, "\n")
	for i, l := range ls {
		ls[i] = trunc(l, n)
	}
	return strings.Join(ls, "\n")
}

func topCPUCached(n int) string {
	m := prCPU()
	if m == nil {
		return "⏳ measuring… press 🔄 a bit later"
	}
	type pc struct {
		pid  int
		cpu  float64
		name string
	}
	var top []pc
	for _, p := range listProcs() {
		if c, ok := m[p.PID]; ok {
			top = append(top, pc{p.PID, c, p.Name})
		}
	}
	sort.Slice(top, func(i, j int) bool { return top[i].cpu > top[j].cpu })
	var b strings.Builder
	fmt.Fprintf(&b, "%7s %6s  name\n", "PID", "CPU")
	for _, p := range top[:min(n, len(top))] {
		fmt.Fprintf(&b, "%7d %5.1f%%  %s\n", p.pid, p.cpu, p.name)
	}
	return b.String()
}

func reportScreen() string {
	var b strings.Builder
	b.WriteString("🧾 <b>Report</b>, " + time.Now().Format("02.01 15:04") + "\n\n")
	b.WriteString(statusScreen())
	b.WriteString("\n\n🔥 <b>Top CPU:</b>\n<pre>" + esc(fitLines(topCPUCached(8), 32)) + "</pre>")
	return b.String()
}

type browseEntry struct {
	name  string
	isDir bool
	size  int64
}

const browsePageSize = 8

var (
	browseEntries []browseEntry
	browsePage    int
	browseCardIdx int
)

func fileIcon(name string, isDir bool) string {
	if isDir {
		return "📁"
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".heic", ".svg":
		return "🖼"
	case ".mp3", ".flac", ".ogg", ".m4a", ".wav", ".aac":
		return "🎵"
	case ".mp4", ".mkv", ".mov", ".avi", ".webm", ".wmv":
		return "🎬"
	case ".zip", ".tar", ".gz", ".7z", ".rar", ".bz2", ".xz":
		return "📦"
	case ".txt", ".md", ".pdf", ".doc", ".docx", ".rtf", ".log":
		return "📝"
	case ".exe", ".msi", ".bat", ".cmd", ".ps1", ".sh", ".py", ".js", ".go":
		return "⚙️"
	}
	return "📄"
}

var browseTimeout = 3 * time.Second

func loadBrowse(path string) error {
	target := resolvePath(path)
	type listing struct {
		dirs, files []browseEntry
		err         error
	}
	got := make(chan listing, 1)
	go func() {
		info, err := os.Stat(target)
		if err != nil || !info.IsDir() {
			got <- listing{err: fmt.Errorf("not a folder: %s", target)}
			return
		}
		raw, rerr := os.ReadDir(target)
		if rerr != nil && len(raw) == 0 {
			got <- listing{err: rerr}
			return
		}
		var l listing
		for _, e := range raw {
			if e.IsDir() {
				l.dirs = append(l.dirs, browseEntry{name: e.Name(), isDir: true})
			} else {
				var sz int64
				if fi, err := e.Info(); err == nil {
					sz = fi.Size()
				}
				l.files = append(l.files, browseEntry{name: e.Name(), size: sz})
			}
		}
		got <- l
	}()
	var l listing
	select {
	case l = <-got:
	case <-time.After(browseTimeout):
		return fmt.Errorf("folder is not responding (network drive?): %s — try again later", target)
	}
	if l.err != nil {
		return l.err
	}
	cwd = target
	dirs, files := l.dirs, l.files
	byName := func(s []browseEntry) {
		sort.Slice(s, func(i, j int) bool { return strings.ToLower(s[i].name) < strings.ToLower(s[j].name) })
	}
	byName(dirs)
	byName(files)
	browseEntries, browsePage = append(dirs, files...), 0
	return nil
}

func panelFollow(chatID int64) {
	if !panelFollowOn.Load() {
		return
	}
	safeGo(func() {
		handMu.Lock()
		defer handMu.Unlock()
		if panelChat == chatID && panelMsg != 0 && !panelPend && panelScreen != "" && askings[chatID] == nil && topOf(chatID) > panelMsg {
			showPanel(chatID, panelScreen)
		}
	})
}

func panelFollowFile(chatID int64) {
	safeGo(func() {
		handMu.Lock()
		if panelChat == chatID && panelMsg != 0 {
			noteTop(chatID, panelMsg+1)
		}
		handMu.Unlock()
		panelFollow(chatID)
	})
}

var panelFollowOn atomic.Bool

type fsDrive struct {
	Root        string
	Free, Total uint64
	Removable   bool
}

func fsDriveLine(d fsDrive) string {
	used := d.Total - d.Free
	return fmt.Sprintf("%s  %s used, %s free, %s total (%.0f%% used)", d.Root, human(float64(used)), human(float64(d.Free)), human(float64(d.Total)), pct(used, d.Total))
}

func drivesScreen() (string, kbRows) {
	ds := fsDrives()
	var b strings.Builder
	b.WriteString("💽 <b>Drives</b>\n")
	var rows kbRows
	for i, d := range ds {
		used := d.Total - d.Free
		kind, tag := "", ""
		if d.Removable {
			kind, tag = "  🔌 USB", " (USB)"
		}
		fmt.Fprintf(&b, "\n<b>%s</b>%s  %s %.0f%%\n%s used, %s free, %s total\n", esc(d.Root), kind, bar(pct(used, d.Total)), pct(used, d.Total),
			human(float64(used)), human(float64(d.Free)), human(float64(d.Total)))
		rows = append(rows, []map[string]string{btn("📂 Open "+d.Root+tag, "fd:"+strconv.Itoa(i))})
	}
	if len(ds) == 0 {
		b.WriteString("\n<i>No drives found.</i>")
	}
	b.WriteString("\n<i>USB sticks and memory cards appear here when plugged in. Tap 🔄 to refresh.</i>")
	return b.String(), append(rows, nav("drives"))
}

func renderFiles() (string, kbRows) {
	total := len(browseEntries)
	pages := max((total+browsePageSize-1)/browsePageSize, 1)
	browsePage = min(max(browsePage, 0), pages-1)
	start := browsePage * browsePageSize
	end := min(start+browsePageSize, total)

	crumb := cwd
	sep := string(filepath.Separator)
	if parts := strings.Split(strings.Trim(cwd, `\/`), sep); len(parts) > 3 {
		crumb = "…" + sep + strings.Join(parts[len(parts)-3:], sep)
	}
	nDirs := 0
	for _, e := range browseEntries {
		if e.isDir {
			nDirs++
		}
	}
	text := fmt.Sprintf("📂 <b>%s</b>\nFolders: %d   Files: %d", esc(crumb), nDirs, total-nDirs)

	var rows kbRows
	for i := start; i < end; i++ {
		e := browseEntries[i]
		label := fileIcon(e.name, e.isDir) + " " + trunc(e.name, 28)
		cb := "p:f:" + strconv.Itoa(i)
		if e.isDir {
			cb = "p:d:" + strconv.Itoa(i) + ":" + fileTag(filepath.Join(cwd, e.name))
		} else {
			label += ", " + human(float64(e.size))
		}
		rows = append(rows, []map[string]string{btn(label, cb)})
	}
	if pages > 1 {
		rows = append(rows, []map[string]string{
			btn("◀", "p:pg:"+strconv.Itoa(max(browsePage-1, 0))),
			btn(fmt.Sprintf("%d/%d", browsePage+1, pages), "p:noop"),
			btn("▶", "p:pg:"+strconv.Itoa(min(browsePage+1, pages-1))),
		})
	}
	rows = append(rows, []map[string]string{btn("📁 Up", "p:up"), btn("💽 Drives", "p:drives")},
		[]map[string]string{btn("📤 Upload", "fu:send"), btn("📦 Zip folder", "fz:")},
		[]map[string]string{btn("📊 Usage", "fa:du")},
		[]map[string]string{btn("◀ Back", "p:back"), btn("🔄", "p:files"), btn("🏠 Menu", "p:home")})
	return text, rows
}

func fileUploadHint(chatID int64, rest string) string {
	if rest == "x" {
		delete(bkWaitFile, chatID)
		delete(sxWaitFile, chatID)
		if fuHints[chatID] == cbMsg {
			delete(fuHints, chatID)
		}
		askDel(chatID, cbMsg)
		return ""
	}
	fuHintDrop(chatID)
	lim := "up to 20 MB each. Larger files: Settings → «📦 Big files»."
	if mtReady() {
		lim = "up to 2 GB each."
	}
	hintShow(chatID, "📤 <b>Send files to this chat</b>\n\nOne or several at once, "+lim+"\nThen the bot asks where to save them.\nA single file can also be opened once on the PC without saving it.")
	return ""
}

func hintShow(chatID int64, text string) {
	fuHintDrop(chatID)
	kb := kbJSON(kbRows{{btn("✖ Cancel", "fu:x")}})
	safeGo(func() {
		id := sendHold(chatID, text, kb)
		handMu.Lock()
		if old := fuHints[chatID]; old != 0 {
			delMsg(chatID, old)
		}
		fuHints[chatID] = id
		handMu.Unlock()
	})
}

var fuHints = map[int64]int64{}

func fuHintDrop(chatID int64) {
	delete(bkWaitFile, chatID)
	delete(sxWaitFile, chatID)
	if id := fuHints[chatID]; id != 0 {
		delete(fuHints, chatID)
		delMsg(chatID, id)
	}
}

func renderFileCard() (string, kbRows) {
	if browseCardIdx < 0 || browseCardIdx >= len(browseEntries) || browseEntries[browseCardIdx].isDir {
		return renderFiles()
	}
	e := browseEntries[browseCardIdx]
	full := filepath.Join(cwd, e.name)
	text := fmt.Sprintf("%s <b>%s</b>\n\nSize: %s\nPath: <code>%s</code>\n\n"+
		"📥 download, 📦 to zip, 👁 open on the PC. Details: ❓ Help → Files.",
		fileIcon(e.name, false), esc(e.name), human(float64(e.size)), esc(full))
	if pv := filePreview(full); pv != "" {
		text += "\n\n<pre>" + esc(pv) + "</pre>"
	}
	idx := strconv.Itoa(browseCardIdx) + ":" + fileTag(full)
	rows := kbRows{{btn("📥 Download", "fa:dl:"+idx), btn("📦 Zip", "fa:zip:"+idx), btn("👁 Open", "fa:open:"+idx)}}
	if _, ok := langExt[strings.ToLower(filepath.Ext(e.name))]; ok {
		rows = append(rows, []map[string]string{btn("▶ Run", "fa:run:"+idx)})
	}
	return text, append(rows,
		[]map[string]string{btnStyle("🗑 Recycle", "fa:rm:"+idx, "danger")},
		nav("filecard"))
}

func fileTag(full string) string {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(full)))
	return strconv.FormatUint(uint64(h.Sum32()), 16)
}

func openFiles(chatID int64, path string) {
	if err := loadBrowse(path); err != nil {
		post(chatID, esc(err.Error()), "")
		return
	}
	showPanel(chatID, "files")
}

func fileAction(chatID int64, rest string) string {
	act, idxStr, _ := strings.Cut(rest, ":")
	if act == "du" {
		dir := cwd
		safeGo(func() { diskUsageUI(chatID, dir) })
		return "calculating…"
	}
	idxStr, tag, _ := strings.Cut(idxStr, ":")
	i, err := strconv.Atoi(idxStr)
	if err != nil || i < 0 || i >= len(browseEntries) || browseEntries[i].isDir {
		return "file is outdated — open the folder again"
	}
	full := filepath.Join(cwd, browseEntries[i].name)
	if tag != fileTag(full) {
		return "list changed — open the file again"
	}
	switch act {
	case "dl":
		safeGo(func() { sendFile("sendDocument", "document", chatID, full, "") })
		return "sending"
	case "zip":
		safeGo(func() { zipAndSend(chatID, full) })
		return "packing"
	case "open":
		return sysOpen(full)
	case "run":
		startRun(chatID, 0, langExt[strings.ToLower(filepath.Ext(full))], "", full)
		return "starting"
	case "rm":
		askConfirm(chatID, "move \""+browseEntries[i].name+"\" to the Recycle Bin?", func() {
			safeGo(func() { sendText(chatID, featRm(full)) })
		})
	}
	return ""
}

func hideOwnerOnly(rows kbRows) kbRows {
	if roleOf(authUser) == roleOwner || authUser == 0 {
		return rows
	}
	denied := func(d string) bool {
		kind, rest, _ := strings.Cut(d, ":")
		if kind == "p" {
			sc, _, _ := strings.Cut(rest, ":")
			return ownerKinds[sc] || sc == "uninst"
		}
		if kind == "tm" {
			if k, ok := strings.CutPrefix(rest, "set:"); ok && ownerSetting[k] {
				return true
			}
		}
		return !allowedButton(authUser, d)
	}
	var out kbRows
	for _, r := range rows {
		var keep []map[string]string
		for _, b := range r {
			if !denied(b["callback_data"]) {
				keep = append(keep, b)
			}
		}
		if len(keep) > 0 {
			out = append(out, keep)
		}
	}
	return out
}

func renderScreen(screen string) (string, kbRows) {
	if id, _, _ := strings.Cut(screen, ":"); id == "status" || id == "graph" || id == "ps" || id == "pr" || id == "report" || id == "alerts" {
		samplerLive()
	}
	simple := map[string]func() string{
		"report": reportScreen,
		"info":   func() string { return "ℹ️ <b>Information</b>\n<pre>" + esc(sysInfo()) + "</pre>" },
		"log":    func() string { return "📜 <b>Log</b>\n<pre>" + esc(trunc(lastLog(30), maxPre)) + "</pre>" },
		"perf":   func() string { return "<pre>" + esc(perfText()) + "</pre>" },
	}
	if f, ok := simple[screen]; ok {
		return f(), kbRows{nav(screen)}
	}
	if id, arg, _ := strings.Cut(screen, ":"); extScreens[id] != nil {
		return extScreens[id](arg)
	}
	switch screen {
	case "help":
		return guideScreen("cmds")
	case "more":
		return moreScreen()
	case "term":
		return termScreen()
	case "termh":
		return termHistScreen()
	case "uninst":
		return uninstScreen()
	case "clip":
		return clipPanel()
	case "ps":
		return extScreens["pr"]("")
	case "media":
		return mediaScreen()
	case "drives":
		return drivesScreen()
	case "input":
		return extScreens["in"]("")
	case "jobs":
		return jobsScreen()
	case "params":
		return paramsScreen()
	case "graph":
		return graphScreen()
	case "builder":
		return builderScreen()
	case "status":
		return statusScreen(), kbRows{
			{btn("📈 Charts", "p:graph"), btn("🔥 Top CPU", "a:topcpu"), btn("🩺 Health", "a:health")},
			nav("status"),
		}
	case "settings":
		return settingsScreen()
	case "files":
		return renderFiles()
	case "filecard":
		return renderFileCard()
	}
	return homeScreen()
}

func panelNav(chatID int64, rest string) string {
	if chatID != panelChat {
		panelStack = panelStack[:0]
	}
	switch {
	case rest == "back":
		prev := "home"
		for len(panelStack) > 0 && panelStack[len(panelStack)-1] == panelScreen && chatID == panelChat {
			panelStack = panelStack[:len(panelStack)-1]
		}
		if n := len(panelStack); n > 0 && chatID == panelChat {
			prev, panelStack = panelStack[n-1], panelStack[:n-1]
		} else {
			panelStack = panelStack[:0]
		}
		if !allowedButton(authUser, "p:"+prev) {
			prev = "home"
		}
		if prev == "files" || prev == "filecard" {
			pg := browsePage
			loadBrowse(cwd)
			browsePage = pg
		}
		showPanel(chatID, prev)
	case rest == "files":
		pg, refresh := browsePage, panelScreen == "files"
		if !refresh {
			panelPush("files")
		}
		panelHash = 0
		if err := loadBrowse(cwd); err != nil {
			post(chatID, esc(err.Error()), "")
			return ""
		}
		if refresh {
			browsePage = pg
		}
		showPanel(chatID, "files")
	case rest == "up":
		openFiles(chatID, filepath.Dir(cwd))
	case rest == "noop":
	case strings.HasPrefix(rest, "d:"):
		is, tag, _ := strings.Cut(rest[2:], ":")
		if i, err := strconv.Atoi(is); err == nil && i >= 0 && i < len(browseEntries) && browseEntries[i].isDir &&
			tag == fileTag(filepath.Join(cwd, browseEntries[i].name)) {
			openFiles(chatID, filepath.Join(cwd, browseEntries[i].name))
		}
	case strings.HasPrefix(rest, "pg:"):
		browsePage, _ = strconv.Atoi(rest[3:])
		showPanel(chatID, "files")
	case strings.HasPrefix(rest, "f:"):
		if i, err := strconv.Atoi(rest[2:]); err == nil && i >= 0 && i < len(browseEntries) && !browseEntries[i].isDir {
			browseCardIdx = i
			panelGo(chatID, "filecard")
		}
	default:
		if rest == panelScreen {
			panelHash = 0
		}
		panelGo(chatID, rest)
	}
	return ""
}

func showPanel(chatID int64, screen string) {
	if actor == 0 && chatID != 0 {
		oldA, oldU := actor, authUser
		actor, authUser = chatID, chatID
		defer func() { actor, authUser = oldA, oldU }()
	}
	if (panelScreen == "in:m" || panelScreen == "in:g") && screen != "in:m" && screen != "in:g" {
		inPadLeave()
	}
	text, rows := renderScreen(screen)
	if id, _, _ := strings.Cut(screen, ":"); id == "settings" || id == "params" || id == "mk" {
		rows = hideOwnerOnly(rows)
	}
	kb := kbJSON(rows)
	h := fnv.New64a()
	h.Write([]byte(text + kb))
	sum := h.Sum64()
	if panelPend && panelChat == chatID {
		panelLate, panelScreen = screen, screen
		return
	}
	if panelMsg != 0 && panelChat == chatID && topOf(chatID) > panelMsg {
		enqueue(&outQ, "deleteMessage", map[string]string{"chat_id": i64(chatID), "message_id": i64(panelMsg)}, false)
		delete(panelOf, chatID)
		panelSendNew(chatID, text, kb, screen, sum)
		return
	}
	if panelMsg != 0 && panelChat == chatID {
		if sum == panelHash && screen == panelScreen {
			return
		}
		id, prev := panelMsg, panelScreen
		panelScreen, panelHash = screen, sum
		editAsync(chatID, id, text, kb, func(r apiResp) {
			if r.OK || strings.Contains(r.Description, "not modified") {
				return
			}
			handMu.Lock()
			defer handMu.Unlock()
			if panelMsg != id || panelChat != chatID {
				return
			}
			if strings.Contains(r.Description, "message to edit not found") || strings.Contains(r.Description, "can't be edited") || strings.Contains(r.Description, "MESSAGE_ID_INVALID") {
				panelMsg, panelHash = 0, 0
				showPanel(chatID, panelScreen)
			} else {
				panelHash = 0
				if strings.HasPrefix(r.Description, "Bad Request") {
					if panelScreen == screen {
						panelScreen = prev
					}
					post(chatID, "⚠️ This screen could not be shown: "+esc(r.Description), "")
				}
			}
		})
		return
	}
	panelSendNew(chatID, text, kb, screen, sum)
}

func panelSendNew(chatID int64, text, kb, screen string, sum uint64) {
	panelGen++
	gen := panelGen
	panelMsg, panelChat, panelScreen, panelHash, panelPend, panelLate = 0, chatID, screen, sum, true, ""
	sendAsyncR(chatID, text, kb, false, func(r apiResp) {
		id := msgIDOf(r)
		handMu.Lock()
		defer handMu.Unlock()
		switch {
		case id == 0:
			if gen == panelGen {
				panelHash, panelPend, panelLate = 0, false, ""
				if strings.HasPrefix(r.Description, "Bad Request") {
					post(chatID, "⚠️ This screen could not be shown: "+esc(r.Description)+"\nTap 🏠 Menu at the bottom to open the menu again.", "")
				}
			}
		case gen == panelGen:
			panelMsg, panelPend = id, false
			panelOwn(chatID, id)
			panelLastChat.Store(chatID)
			panelLastMsg.Store(id)
			if l := panelLate; l != "" {
				panelLate, panelHash = "", 0
				showPanel(chatID, l)
			} else {
				panelFollow(chatID)
			}
		case panelChat == chatID:
			delMsg(chatID, id)
		default:
			panelOwn(chatID, id)
		}
	})
}

var panelOf = map[int64]int64{}

func panelOwn(chatID, id int64) {
	if old := panelOf[chatID]; old != 0 && old != id {
		enqueue(&outQ, "deleteMessage", map[string]string{"chat_id": i64(chatID), "message_id": i64(old)}, false)
	}
	panelOf[chatID] = id
}

func resetPanel(chatID int64) {
	if panelMsg != 0 && panelChat == chatID {
		enqueue(&outQ, "deleteMessage", map[string]string{"chat_id": i64(chatID), "message_id": i64(panelMsg)}, false)
	}
	panelGen++
	panelPend, panelLate = false, ""
	panelMsg, panelScreen, panelHash, panelStack = 0, "", 0, nil
}

func pagerRow(base string, page, pages int) []map[string]string {
	if pages < 2 {
		return nil
	}
	return []map[string]string{btn("‹", base+":"+strconv.Itoa(max(page-1, 0))),
		btn(strconv.Itoa(page+1)+"/"+strconv.Itoa(pages), "p:noop"),
		btn("›", base+":"+strconv.Itoa(min(page+1, pages-1)))}
}

var (
	bgMu   sync.Mutex
	bgWait = map[string]bgWaiter{}
)

type bgWaiter struct {
	chat          int64
	screen, title string
}

func bgLoading(key, screen, title string) {
	if c := panelActor(); c != 0 {
		bgMu.Lock()
		bgWait[key] = bgWaiter{c, screen, title}
		bgMu.Unlock()
	}
}

func bgReady(key, prefix string) {
	bgMu.Lock()
	w, ok := bgWait[key]
	delete(bgWait, key)
	bgMu.Unlock()
	if panelChat != 0 && strings.HasPrefix(panelScreen, prefix) {
		showPanel(panelChat, panelScreen)
	}
	base := strings.TrimSuffix(w.screen, ":0")
	if ok && !(panelChat == w.chat && (panelScreen == w.screen || strings.HasPrefix(panelScreen, base+":"))) {
		post(w.chat, "📬 "+w.title+": loaded. Open it to see the result.", kbJSON(kbRows{{btn("📂 Open", "bg:"+w.screen)}}))
	}
}

func bgOpen(chatID int64, screen string) string {
	delMsg(chatID, cbMsg)
	if !allowedButton(authUser, "p:"+screen) {
		return roleDeniedText
	}
	panelGo(chatID, screen)
	panelStack = panelStack[:0]
	if id, _, _ := strings.Cut(screen, ":"); id != screen {
		panelStack = append(panelStack, id)
	}
	return ""
}

const bgWaitText = "\n\n⏳ Loading. You can leave this screen: a message arrives when it is ready."

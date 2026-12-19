package main

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

type tkStartup struct {
	Name, Cmd, Src string
	Hive           string
	Kind           string
	Path           string
	Enabled        bool
	RO             bool
}

func (e tkStartup) machine() bool { return e.Hive == "HKLM" }
func (e tkStartup) ours() bool {
	return strings.Contains(strings.ToLower(e.Name+" "+e.Cmd), "remotool")
}
func (e tkStartup) id() string { return tkID(e.Src + "|" + e.Name) }

type tkSvc struct {
	Name, Display string
	State         uint32
	PID           uint32
	Accepts       uint32
}

func (s tkSvc) canStop() bool { return s.Accepts&1 != 0 }

type tkSvcDetail struct {
	Start   uint32
	Delayed bool
	Desc    string
	OK      bool
}

type tkConn struct {
	PID          int
	UDP          bool
	LAddr, RAddr string
	LPort, RPort uint16
	State        uint32
}

var (
	tkScan     = tkStartupScan
	tkApprove  = tkStartupApprove
	tkSvcs     = tkSvcList
	tkSvcOf    = tkSvcInfo
	tkSvcDo    = tkSvcAct
	tkSvcStart = tkSvcSetStart
	tkNetRows  = tkNetTables
	tkIO       = tkProcIO
	tkCounts   = tkSysCounts
	tkElevated = isElevated

	tkSvcFilter string
	tkStCache   []tkStartup
	tkStAt      time.Time
)

func init() {
	extScreens["tk"] = tkScreen
	extButtons["tk"] = tkButton
}

func tkID(s string) string {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(s)))
	return fmt.Sprintf("%08x", h.Sum32())
}

func tkDecodeApproved(b []byte) bool {
	return len(b) == 0 || b[0] == 0x02 || b[0] == 0x06
}

func tkEncodeApproved(enable bool, now time.Time) []byte {
	b := make([]byte, 12)
	if enable {
		b[0] = 0x02
		return b
	}
	b[0] = 0x03
	ft := uint64(now.Unix()+11644473600)*10000000 + uint64(now.Nanosecond()/100)
	binary.LittleEndian.PutUint64(b[4:], ft)
	return b
}

func tkExpand(s string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '%')
		if i < 0 {
			break
		}
		j := strings.IndexByte(s[i+1:], '%')
		if j < 0 {
			break
		}
		name := s[i+1 : i+1+j]
		if v := os.Getenv(name); v != "" && name != "" {
			b.WriteString(s[:i] + v)
		} else {
			b.WriteString(s[:i+j+2])
		}
		s = s[i+j+2:]
	}
	return b.String() + s
}

func tkExePath(cmd string) string {
	cmd = strings.TrimSpace(tkExpand(cmd))
	if strings.HasPrefix(cmd, `"`) {
		if i := strings.IndexByte(cmd[1:], '"'); i >= 0 {
			return cmd[1 : 1+i]
		}
		return strings.Trim(cmd, `"`)
	}
	for i := 0; i+4 <= len(cmd); i++ {
		if strings.EqualFold(cmd[i:i+4], ".exe") {
			return cmd[:i+4]
		}
	}
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

func tkTaskParse(x string) (cmd string, logon, enabled bool) {
	if !strings.Contains(x, "<LogonTrigger") {
		return "", false, false
	}
	if m := tkTag(x, "Command"); m != nil {
		cmd = strings.TrimSpace(m[1])
		if a := tkTag(x, "Arguments"); a != nil {
			cmd += " " + strings.TrimSpace(a[1])
		}
	}
	return cmd, true, !strings.Contains(tkSettings(x), "<Enabled>false</Enabled>")
}

func tkDecodeText(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		u := make([]uint16, (len(b)-2)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[2+2*i:])
		}
		return string(utf16.Decode(u))
	}
	return string(b)
}

const tkPtr = 4 << (^uintptr(0) >> 63)

const tkSvcEntrySize = (2*tkPtr + 36 + tkPtr - 1) / tkPtr * tkPtr

func tkU16At(buf []byte, off int) string {
	if off < 0 || off >= len(buf) {
		return ""
	}
	var u []uint16
	for i := off; i+1 < len(buf); i += 2 {
		c := binary.LittleEndian.Uint16(buf[i:])
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return string(utf16.Decode(u))
}

func tkPtrAt(buf []byte, off int) uint64 {
	if tkPtr == 8 {
		return binary.LittleEndian.Uint64(buf[off:])
	}
	return uint64(binary.LittleEndian.Uint32(buf[off:]))
}

func tkParseSvc(buf []byte, base uint64, n int) []tkSvc {
	var out []tkSvc
	for i := 0; i < n && (i+1)*tkSvcEntrySize <= len(buf); i++ {
		e := buf[i*tkSvcEntrySize:]
		nm, dn := tkPtrAt(e, 0), tkPtrAt(e, tkPtr)
		d := e[2*tkPtr:]
		out = append(out, tkSvc{
			Name:    tkU16At(buf, int(nm-base)),
			Display: tkU16At(buf, int(dn-base)),
			State:   binary.LittleEndian.Uint32(d[4:]),
			PID:     binary.LittleEndian.Uint32(d[28:]),
			Accepts: binary.LittleEndian.Uint32(d[8:]),
		})
	}
	return out
}

func tkIPStr(b []byte) string { return net.IP(append([]byte(nil), b...)).String() }

func tkParseTCP(buf []byte, v6 bool) []tkConn {
	if len(buf) < 4 {
		return nil
	}
	n, rs := int(binary.LittleEndian.Uint32(buf)), 24
	if v6 {
		rs = 56
	}
	var out []tkConn
	for i := 0; i < n && 4+(i+1)*rs <= len(buf); i++ {
		r := buf[4+i*rs:]
		if v6 {
			out = append(out, tkConn{LAddr: tkIPStr(r[0:16]), LPort: binary.BigEndian.Uint16(r[20:]), RAddr: tkIPStr(r[24:40]),
				RPort: binary.BigEndian.Uint16(r[44:]), State: binary.LittleEndian.Uint32(r[48:]), PID: int(binary.LittleEndian.Uint32(r[52:]))})
		} else {
			out = append(out, tkConn{State: binary.LittleEndian.Uint32(r), LAddr: tkIPStr(r[4:8]), LPort: binary.BigEndian.Uint16(r[8:]),
				RAddr: tkIPStr(r[12:16]), RPort: binary.BigEndian.Uint16(r[16:]), PID: int(binary.LittleEndian.Uint32(r[20:]))})
		}
	}
	return out
}

func tkParseUDP(buf []byte, v6 bool) []tkConn {
	if len(buf) < 4 {
		return nil
	}
	n, rs := int(binary.LittleEndian.Uint32(buf)), 12
	if v6 {
		rs = 28
	}
	var out []tkConn
	for i := 0; i < n && 4+(i+1)*rs <= len(buf); i++ {
		r := buf[4+i*rs:]
		if v6 {
			out = append(out, tkConn{UDP: true, LAddr: tkIPStr(r[0:16]), LPort: binary.BigEndian.Uint16(r[20:]), PID: int(binary.LittleEndian.Uint32(r[24:]))})
		} else {
			out = append(out, tkConn{UDP: true, LAddr: tkIPStr(r[0:4]), LPort: binary.BigEndian.Uint16(r[4:]), PID: int(binary.LittleEndian.Uint32(r[8:]))})
		}
	}
	return out
}

const tkListen = 2

func tkLive(c tkConn) bool {
	return !c.UDP && c.State != tkListen && c.State != 1 && c.State != 11 && c.State != 12
}

type tkNetGroup struct {
	Name  string
	PIDs  []int
	Conns int
	Ports int
}

func tkNetGroups(conns []tkConn, names map[int]string) []tkNetGroup {
	var out []tkNetGroup
	idx := map[string]int{}
	for _, c := range conns {
		if c.PID <= 0 {
			continue
		}
		nm := names[c.PID]
		if nm == "" {
			nm = "PID " + strconv.Itoa(c.PID)
		}
		key := strings.ToLower(nm)
		i, ok := idx[key]
		if !ok {
			i = len(out)
			idx[key] = i
			out = append(out, tkNetGroup{Name: nm})
		}
		g := &out[i]
		if !tkHasPID(g.PIDs, c.PID) {
			g.PIDs = append(g.PIDs, c.PID)
		}
		switch {
		case tkLive(c):
			g.Conns++
		case c.UDP || c.State == tkListen:
			g.Ports++
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Conns != b.Conns {
			return a.Conns > b.Conns
		}
		if a.Ports != b.Ports {
			return a.Ports > b.Ports
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return out
}

func tkHasPID(l []int, p int) bool {
	for _, x := range l {
		if x == p {
			return true
		}
	}
	return false
}

var tkSvcRule = map[string]struct {
	crit bool
	warn string
}{}

func init() {
	const core = "This service underpins Windows or its protection and networking: stopping it may cause a failure or cut the connection to the bot."
	for _, n := range []string{"rpcss", "dcomlaunch", "rpceptmapper", "lsm", "samss", "eventlog", "winmgmt", "plugplay", "power", "bfe",
		"mpssvc", "windefend", "cryptsvc", "dhcp", "dnscache", "nsi", "brokerinfrastructure", "systemeventsbroker"} {
		tkSvcRule[n] = struct {
			crit bool
			warn string
		}{true, core}
	}
	net := "This is a network service: after it stops, the connection to the bot may be lost and cannot be restored remotely."
	for _, n := range []string{"wlansvc", "netprofm", "nlasvc", "netman", "wcmsvc", "iphlpsvc", "lanmanworkstation"} {
		tkSvcRule[n] = struct {
			crit bool
			warn string
		}{false, net}
	}
	tkSvcRule["schedule"] = struct {
		crit bool
		warn string
	}{false, "This is the task scheduler: RemoTool's automatic restart depends on it."}
	for _, n := range []string{"audiosrv", "audioendpointbuilder"} {
		tkSvcRule[n] = struct {
			crit bool
			warn string
		}{false, "Without this service the PC will have no sound."}
	}
}

func tkSvcGuard(name string) (critical bool, warn string) {
	r := tkSvcRule[strings.ToLower(name)]
	return r.crit, r.warn
}

func tkSvcMatch(s tkSvc, f string, filter string) bool {
	switch f {
	case "r":
		if s.State == 1 {
			return false
		}
	case "s":
		if s.State != 1 {
			return false
		}
	}
	if filter == "" {
		return true
	}
	q := strings.ToLower(filter)
	return strings.Contains(strings.ToLower(s.Display), q) || strings.Contains(strings.ToLower(s.Name), q)
}

func tkSvcFilterList(all []tkSvc, f, filter string) []tkSvc {
	var out []tkSvc
	for _, s := range all {
		if tkSvcMatch(s, f, filter) {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Display) < strings.ToLower(out[j].Display) })
	return out
}

func tkSvcFind(id string) (tkSvc, bool) {
	for _, s := range tkSvcs() {
		if tkID(s.Name) == id {
			return s, true
		}
	}
	return tkSvc{}, false
}

func tkTabs() []map[string]string {
	return []map[string]string{btn("Processes", "p:pr"), btn("Startup", "p:tk:su:0"), btn("Services", "p:tk:sv:0:r"),
		btn("Network", "p:tk:nw:0"), btn("Performance", "p:tk:pf")}
}

func tkHeadRows(rows kbRows, screen string) kbRows {
	return append(append(kbRows{tkTabs()}, rows...), nav("tk:"+screen))
}

func tkPager(page, pages int, prefix string, suffix string) []map[string]string {
	return []map[string]string{btn("‹", fmt.Sprintf("p:tk:%s:%d%s", prefix, max(page-1, 0), suffix)),
		btn(fmt.Sprintf("%d/%d", page+1, pages), "p:noop"),
		btn("›", fmt.Sprintf("p:tk:%s:%d%s", prefix, min(page+1, pages-1), suffix))}
}

func tkScreen(arg string) (string, kbRows) {
	f := strings.Split(arg, ":")
	num := func(i int) int {
		if i < len(f) {
			n, _ := strconv.Atoi(f[i])
			return n
		}
		return 0
	}
	switch f[0] {
	case "su":
		return tkStartupList(num(1))
	case "sc":
		if len(f) > 1 {
			return tkStartupCard(f[1])
		}
	case "sv":
		fl := "r"
		if len(f) > 2 && (f[2] == "a" || f[2] == "s") {
			fl = f[2]
		}
		return tkSvcScreen(num(1), fl)
	case "sd":
		if len(f) > 1 {
			return tkSvcCard(f[1])
		}
	case "nw":
		return tkNetScreen(num(1))
	case "nc":
		return tkNetCard(num(1))
	}
	return tkPerf()
}

func tkBarLine(label string, pct float64, spark string) string {
	s := fmt.Sprintf("%-3s %s %3.0f%%", label, bar(pct), pct)
	if spark != "" {
		s += " " + spark
	}
	return s
}

func tkRate(key string) (string, bool) {
	v, ok := metricValue(key)
	return human(v) + "/s", ok
}

func tkPerf() (string, kbRows) {
	samplerLive()
	s := sysSnapshot()
	var l []string
	l = append(l, tkBarLine("CPU", s.CPUPercent, sparkFor("cpu")))
	if s.MemTotal > 0 {
		l = append(l, tkBarLine("RAM", pct(s.MemUsed, s.MemTotal), sparkFor("mem.used%")),
			fmt.Sprintf("    %s of %s", human(float64(s.MemUsed)), human(float64(s.MemTotal))))
	}
	if v, ok := metricValue("gpu.util"); ok {
		l = append(l, tkBarLine("GPU", v, sparkFor("gpu.util")))
		if m, ok := metricValue("gpu.vram"); ok {
			l = append(l, "    video memory "+human(m))
		}
	}
	var disks []string
	for _, m := range metricsMatching("disk.*.used%") {
		if k := strings.Split(m.Key, "."); len(k) == 3 && len(k[1]) == 1 {
			disks = append(disks, k[1])
		}
	}
	sort.Strings(disks)
	for _, d := range disks {
		u, _ := metricValue("disk." + d + ".used%")
		line := fmt.Sprintf("%s: %s %3.0f%%", d, bar(u), u)
		if fr, ok := metricValue("disk." + d + ".free"); ok {
			line += " free " + human(fr)
		}
		l = append(l, line)
	}
	r, ok1 := tkRate("disk.io.read")
	w, ok2 := tkRate("disk.io.write")
	if ok1 && ok2 {
		l = append(l, "Disk read "+r+" write "+w)
	}
	rx, ok1 := tkRate("net.rx")
	tx, ok2 := tkRate("net.tx")
	if ok1 && ok2 {
		l = append(l, "Network ↓"+rx+" ↑"+tx)
	}
	l = append(l, "Uptime: "+dur(int(s.UptimeSec)))
	if p, t, h := tkCounts(); p > 0 {
		l = append(l, fmt.Sprintf("Processes %d, threads %d", p, t), fmt.Sprintf("Handles %d", h))
	}
	text := "🧰 <b>Task Manager</b>: Performance\n\nWhat is loading the PC right now.\n\n" +
		"• The tabs on top: processes, startup apps, services, network.\n" +
		"• The bar is the share in use; the icon on the right shows the last 5 minutes.\n<pre>" +
		esc(strings.Join(l, "\n")) + "</pre>"
	return text, tkHeadRows(nil, "pf")
}

func tkStartups() []tkStartup {
	if tkStCache == nil || time.Since(tkStAt) > 5*time.Second {
		tkStCache, tkStAt = tkScan(), time.Now()
		sort.SliceStable(tkStCache, func(i, j int) bool {
			return strings.ToLower(tkStCache[i].Name) < strings.ToLower(tkStCache[j].Name)
		})
		if tkStCache == nil {
			tkStCache = []tkStartup{}
		}
	}
	return tkStCache
}

func tkStartupFind(id string) (tkStartup, bool) {
	for _, e := range tkStartups() {
		if e.id() == id {
			return e, true
		}
	}
	return tkStartup{}, false
}

func tkStartupLabel(e tkStartup, elevated bool) string {
	ic := "⛔"
	switch {
	case e.Kind == "Task":
		ic = "⏱"
	case e.Kind == "RunOnce":
		ic = "🔂"
	case e.Enabled:
		ic = "✅"
	}
	if e.machine() && !elevated && !e.RO {
		ic += "🔒"
	}
	if e.ours() {
		ic += "🤖"
	}
	return ic + " " + trunc(e.Name, 30)
}

const tkAdminHint = "🔒 Entries for \"all users\" require administrator rights: Settings → 🛡 Admin."

func tkStartupList(page int) (string, kbRows) {
	list := tkStartups()
	pages, page := prPages(len(list), page)
	on := 0
	for _, e := range list {
		if e.Enabled && !e.RO {
			on++
		}
	}
	var b strings.Builder
	b.WriteString("🚀 <b>Startup apps</b>\n\nPrograms that start with Windows.\nTap a row to open its card with the Turn on or Turn off button.\nThe entry is not deleted.\n")
	fmt.Fprintf(&b, "Total: %d, on: %d, page %d/%d\n", len(list), on, page+1, pages)
	b.WriteString("\n<b>Legend</b>\n• ✅ on\n• ⛔ off\n• 🔒 admin required\n• ⏱ scheduler task (view only)\n• 🤖 RemoTool\n")
	if len(list) == 0 {
		b.WriteString("\nNo entries found.")
	}
	el := tkElevated()
	var rows kbRows
	for i := page * prPerPage; i < min((page+1)*prPerPage, len(list)); i++ {
		rows = append(rows, []map[string]string{btn(tkStartupLabel(list[i], el), "p:tk:sc:"+list[i].id())})
	}
	rows = append(rows, tkPager(page, pages, "su", ""))
	return b.String(), tkHeadRows(rows, fmt.Sprintf("su:%d", page))
}

func tkStartupCard(id string) (string, kbRows) {
	e, ok := tkStartupFind(id)
	if !ok {
		return "That entry no longer exists.", kbRows{tkTabs(), nav("tk:su:0")}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🚀 <b>%s</b>\n", esc(trunc(e.Name, 40)))
	if e.Cmd != "" {
		fmt.Fprintf(&b, "Command: <code>%s</code>\n", esc(trunc(e.Cmd, 140)))
	}
	fmt.Fprintf(&b, "Source: %s\n", esc(e.Src))
	state := "⛔ Off"
	if e.Enabled {
		state = "✅ On"
	}
	if e.Kind == "RunOnce" {
		state = "🔂 Runs once at the next logon"
	}
	if e.Kind == "Task" {
		state = "⏱ Scheduler task (" + map[bool]string{true: "on", false: "off"}[e.Enabled] + "), view only"
	}
	b.WriteString("Status: " + state + "\n")
	if e.ours() {
		b.WriteString("🤖 This is RemoTool itself: if you turn it off, the bot will not start after a reboot.\n")
	}
	var rows kbRows
	var row []map[string]string
	switch {
	case e.RO:
		b.WriteString("\nThis entry can only be viewed here. Manage tasks in Windows \"Task Scheduler\".")
	case e.machine() && !tkElevated():
		b.WriteString("\n" + tkAdminHint)
	case e.Enabled:
		row = append(row, btnStyle("⛔ Turn off", "tk:t:"+e.id(), "danger"))
	default:
		row = append(row, btn("✅ Turn on", "tk:t:"+e.id()))
	}
	if e.Path != "" {
		row = append(row, btn("📂 Path", "tk:o:"+e.id()))
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	return b.String(), append(rows, tkTabs(), []map[string]string{btn("◀ Back", "p:back"), btn("🔄", "p:tk:sc:"+id), btn("🏠 Menu", "p:home")})
}

func tkStartupToggle(chatID int64, id string) string {
	e, ok := tkStartupFind(id)
	if !ok {
		return "The entry no longer exists"
	}
	if e.RO {
		return "This entry is view only"
	}
	if e.ours() && roleOf(authUser) != roleOwner {
		return "Only the owner can change RemoTool's autostart"
	}
	if e.machine() && !tkElevated() {
		return "🔒 Administrator rights required"
	}
	apply := func() {
		if msg := tkApprove(e, !e.Enabled); msg != "" {
			post(chatID, "❌ "+esc(msg), "")
		}
		tkStCache = nil
		showPanel(chatID, "tk:sc:"+id)
	}
	if e.ours() && e.Enabled {
		askConfirm(chatID, "turn off RemoTool's own autostart? After a reboot the bot will not start by itself.", apply)
		return ""
	}
	apply()
	return map[bool]string{true: "Turned off", false: "Turned on"}[e.Enabled]
}

var tkStateRu = map[uint32]string{1: "stopped", 2: "starting", 3: "stopping", 4: "running", 5: "resuming", 6: "pausing", 7: "paused"}

func tkStateIcon(st uint32) string {
	switch st {
	case 4:
		return "🟢"
	case 1:
		return "⚪"
	case 7:
		return "⏸"
	}
	return "🟡"
}

func tkStartRu(d tkSvcDetail) string {
	switch d.Start {
	case 0:
		return "at system boot"
	case 1:
		return "system"
	case 2:
		if d.Delayed {
			return "automatic (delayed)"
		}
		return "automatic"
	case 3:
		return "manual"
	case 4:
		return "disabled"
	}
	return "unknown"
}

var tkSvcFilterName = map[string]string{"r": "running", "a": "all", "s": "stopped"}

func tkSvcScreen(page int, fl string) (string, kbRows) {
	all := tkSvcs()
	list := tkSvcFilterList(all, fl, tkSvcFilter)
	pages, page := prPages(len(list), page)
	var b strings.Builder
	b.WriteString("🛠 <b>Services</b>\n\nWindows background programs.\nTap a service to open its card with start and stop (administrator rights required).\n")
	fmt.Fprintf(&b, "Total: %d, shown: %s (%d), page %d/%d\n", len(all), tkSvcFilterName[fl], len(list), page+1, pages)
	if tkSvcFilter != "" {
		fmt.Fprintf(&b, "Search: \"%s\"\n", esc(trunc(tkSvcFilter, 20)))
	}
	if len(all) == 0 {
		b.WriteString("\nThe service list is available only on Windows.")
	} else if len(list) == 0 {
		b.WriteString("\nNothing found.")
	}
	var rows kbRows
	for i := page * prPerPage; i < min((page+1)*prPerPage, len(list)); i++ {
		s := list[i]
		rows = append(rows, []map[string]string{btn(tkStateIcon(s.State)+" "+trunc(s.Display, 32), "p:tk:sd:"+tkID(s.Name))})
	}
	rows = append(rows, tkPager(page, pages, "sv", ":"+fl))
	var frow []map[string]string
	for _, f := range []struct{ k, t string }{{"r", "Running"}, {"a", "All"}, {"s", "Stopped"}} {
		t := f.t
		if f.k == fl {
			t = "• " + t
		}
		frow = append(frow, btn(t, "p:tk:sv:0:"+f.k))
	}
	last := []map[string]string{btn("🔍 Search", "tk:q")}
	if tkSvcFilter != "" {
		last = append(last, btn("✖ Reset", "tk:qx"))
	}
	return b.String(), tkHeadRows(append(rows, frow, last), fmt.Sprintf("sv:%d:%s", page, fl))
}

func tkSvcCard(id string) (string, kbRows) {
	s, ok := tkSvcFind(id)
	if !ok {
		return "Service not found.", kbRows{tkTabs(), nav("tk:sv:0:r")}
	}
	d := tkSvcOf(s.Name)
	var b strings.Builder
	fmt.Fprintf(&b, "🛠 <b>%s</b>\nName: <code>%s</code>\nStatus: %s %s\n", esc(trunc(s.Display, 50)), esc(s.Name), tkStateIcon(s.State), tkStateRu[s.State])
	if d.OK {
		b.WriteString("Startup: " + tkStartRu(d) + "\n")
	}
	if s.PID != 0 {
		fmt.Fprintf(&b, "PID: %d\n", s.PID)
	}
	if d.Desc != "" {
		fmt.Fprintf(&b, "Description: %s\n", esc(trunc(d.Desc, 300)))
	}
	crit, warn := tkSvcGuard(s.Name)
	var row []map[string]string
	running := s.State != 1
	switch {
	case !tkElevated():
		b.WriteString("\n🔒 Start, stop and startup type require administrator rights: Settings → 🛡 Admin.")
	case !running:
		row = append(row, btn("▶ Start", "tk:v:s:"+id))
	case crit:
		b.WriteString("\n🛡 " + warn + " It cannot be stopped from here.")
	case !s.canStop():
		b.WriteString("\nThis service does not accept stop requests.")
	default:
		if warn != "" {
			b.WriteString("\n⚠️ " + warn)
		}
		row = append(row, btnStyle("⏹ Stop", "tk:v:x:"+id, "danger"), btnStyle("🔄 Restart", "tk:v:r:"+id, "danger"))
	}
	var rows kbRows
	if len(row) > 0 {
		rows = append(rows, row)
	}
	if tkElevated() && d.OK {
		var mrow []map[string]string
		for _, m := range tkStartModes {
			t := m.Name
			if d.Start == m.Start {
				t = "• " + t
			}
			mrow = append(mrow, btn(t, "tk:m:"+m.Key+":"+id))
		}
		rows = append(rows, mrow)
	}
	return b.String(), append(rows, tkTabs(), []map[string]string{btn("◀ Back", "p:back"), btn("🔄", "p:tk:sd:"+id), btn("🏠 Menu", "p:home")})
}

var tkStartModes = []struct {
	Key, Name string
	Start     uint32
}{{"a", "Auto", 2}, {"m", "Manual", 3}, {"d", "Disabled", 4}}

func tkSvcSetMode(chatID int64, key, id string) string {
	s, ok := tkSvcFind(id)
	if !ok {
		return "Service not found"
	}
	if !tkElevated() {
		return "🔒 Administrator rights required"
	}
	start := uint32(0)
	label := ""
	for _, m := range tkStartModes {
		if m.Key == key {
			start, label = m.Start, m.Name
		}
	}
	if start == 0 {
		return "unknown startup type"
	}
	crit, warn := tkSvcGuard(s.Name)
	if crit && start == 4 {
		return "🛡 This service cannot be disabled"
	}
	apply := func() {
		if msg := tkSvcStart(s.Name, start); msg != "" {
			post(chatID, "❌ "+esc(msg), "")
		}
		showPanel(chatID, "tk:sd:"+id)
	}
	if start == 4 && warn != "" {
		askConfirm(chatID, "disable the service \""+trunc(s.Display, 40)+"\"? "+warn, apply)
		return ""
	}
	apply()
	return "Startup: " + label
}

func tkSvcRun(chatID int64, act, id string) string {
	s, ok := tkSvcFind(id)
	if !ok {
		return "Service not found"
	}
	if !tkElevated() {
		return "🔒 Administrator rights required"
	}
	crit, warn := tkSvcGuard(s.Name)
	if act != "s" && crit {
		return "🛡 This service cannot be stopped"
	}
	if act != "s" && !s.canStop() {
		return "This service does not accept stop requests"
	}
	do := func() {
		safeGo(func() {
			msg := tkSvcDo(s.Name, act)
			handMu.Lock()
			defer handMu.Unlock()
			post(chatID, esc(trunc(s.Display, 40))+": "+msg, "")
			if panelChat == chatID && panelScreen == "tk:sd:"+id {
				showPanel(chatID, "tk:sd:"+id)
			}
		})
	}
	if act == "s" {
		do()
		return "Starting…"
	}
	q := map[string]string{"x": "stop", "r": "restart"}[act] + " the service \"" + trunc(s.Display, 40) + "\"?"
	if warn != "" {
		q += " " + warn
	}
	askConfirm(chatID, q, do)
	return ""
}

func tkNames() map[int]string {
	m := map[int]string{}
	for _, p := range prProcs() {
		m[p.PID] = p.Name
	}
	return m
}

func tkNetScreen(page int) (string, kbRows) {
	samplerLive()
	tcp, udp := tkNetRows()
	groups := tkNetGroups(append(tcp, udp...), tkNames())
	pages, page := prPages(len(groups), page)
	var b strings.Builder
	b.WriteString("🌐 <b>Network</b>\n\nWho is online right now.\nTap a program to see where it is connected.\nWindows does not report bytes transferred per program without administrator rights, so connections are shown here.\n")
	rx, ok1 := tkRate("net.rx")
	tx, ok2 := tkRate("net.tx")
	if ok1 && ok2 {
		fmt.Fprintf(&b, "<pre>%s</pre>", esc("↓ "+rx+"  ↑ "+tx+" "+sparkFor("net.rx")))
	}
	fmt.Fprintf(&b, "Programs: %d, page %d/%d\n", len(groups), page+1, pages)
	if len(groups) == 0 {
		b.WriteString("\nNo connections visible (the tables are available only on Windows).")
	}
	var rows kbRows
	for i := page * prPerPage; i < min((page+1)*prPerPage, len(groups)); i++ {
		g := groups[i]
		lab := fmt.Sprintf("%s, %d conn.", trunc(g.Name, 22), g.Conns)
		if g.Conns == 0 {
			lab = fmt.Sprintf("%s, %d port.", trunc(g.Name, 22), g.Ports)
		}
		rows = append(rows, []map[string]string{btn(lab, fmt.Sprintf("p:tk:nc:%d", g.PIDs[0]))})
	}
	rows = append(rows, tkPager(page, pages, "nw", ""))
	return b.String(), tkHeadRows(rows, fmt.Sprintf("nw:%d", page))
}

var tkTCPRu = map[uint32]string{2: "listen", 3: "conn", 4: "conn", 5: "link", 6: "close", 7: "close", 8: "close", 9: "close", 10: "close", 11: "wait"}

func tkEndpoint(ip string, port uint16, max int) string {
	tail := ":" + strconv.Itoa(int(port))
	if strings.Contains(ip, ":") {
		ip = "[" + ip + "]"
	}
	if r := []rune(ip); len(r)+len(tail) > max {
		ip = string(r[:max-len(tail)-1]) + "…"
	}
	return ip + tail
}

func tkNetCard(pid int) (string, kbRows) {
	names := tkNames()
	name := names[pid]
	if name == "" {
		return "The process has already exited.", kbRows{tkTabs(), nav("tk:nw:0")}
	}
	tcp, udp := tkNetRows()
	var pids []int
	for p, n := range names {
		if strings.EqualFold(n, name) {
			pids = append(pids, p)
		}
	}
	has := func(p int) bool { return tkHasPID(pids, p) }
	var live []tkConn
	ports := map[int]bool{}
	uports := map[int]bool{}
	for _, c := range tcp {
		switch {
		case !has(c.PID):
		case tkLive(c):
			live = append(live, c)
		case c.State == tkListen:
			ports[int(c.LPort)] = true
		}
	}
	for _, c := range udp {
		if has(c.PID) {
			uports[int(c.LPort)] = true
		}
	}
	sort.SliceStable(live, func(i, j int) bool { return live[i].State == 5 && live[j].State != 5 })
	var b strings.Builder
	fmt.Fprintf(&b, "🌐 <b>%s</b>\nProcesses: %d, connections: %d\n", esc(trunc(name, 28)), len(pids), len(live))
	if len(live) > 0 {
		var l []string
		for i, c := range live {
			if i == 15 {
				l = append(l, fmt.Sprintf("… and %d more", len(live)-15))
				break
			}
			l = append(l, tkTCPRu[c.State]+" "+tkEndpoint(c.RAddr, c.RPort, 26))
		}
		b.WriteString("Connected to:\n<pre>" + esc(strings.Join(l, "\n")) + "</pre>")
	}
	if s := tkPortList(ports); s != "" {
		b.WriteString("Listening TCP: " + s + "\n")
	}
	if s := tkPortList(uports); s != "" {
		b.WriteString("Listening UDP: " + s + "\n")
	}
	var r, w uint64
	for _, p := range pids {
		if a, c, ok := tkIO(p); ok {
			r, w = r+a, w+c
		}
	}
	if r+w > 0 {
		fmt.Fprintf(&b, "I/O since start (approximate): read %s, write %s. This is all I/O (disk, network, pipes), not only internet traffic.\n", human(float64(r)), human(float64(w)))
	}
	return b.String(), kbRows{tkTabs(), {btn("◀ Back", "p:back"), btn("🔄", fmt.Sprintf("p:tk:nc:%d", pid)), btn("🏠 Menu", "p:home")}}
}

func tkPortList(m map[int]bool) string {
	var l []int
	for p := range m {
		l = append(l, p)
	}
	sort.Ints(l)
	var s []string
	for i, p := range l {
		if i == 12 {
			s = append(s, fmt.Sprintf("… (+%d)", len(l)-12))
			break
		}
		s = append(s, strconv.Itoa(p))
	}
	return strings.Join(s, ", ")
}

func tkButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	switch act {
	case "t":
		return tkStartupToggle(chatID, arg)
	case "o":
		e, ok := tkStartupFind(arg)
		if !ok || e.Path == "" {
			return "Path unknown"
		}
		post(chatID, "📂 <b>Path</b>\n\n<code>"+esc(e.Path)+"</code>", "")
		return ""
	case "v":
		a, id, _ := strings.Cut(arg, ":")
		return tkSvcRun(chatID, a, id)
	case "m":
		k, id, _ := strings.Cut(arg, ":")
		return tkSvcSetMode(chatID, k, id)
	case "q":
		askText(chatID, "What should I search for? Part of the service name.", "Windows Update", func(cid int64, t string) {
			tkSvcFilter = strings.TrimSpace(t)
			showPanel(cid, "tk:sv:0:a")
		})
		return ""
	case "qx":
		tkSvcFilter = ""
		showPanel(chatID, "tk:sv:0:r")
		return "Search reset"
	}
	return "unknown action"
}

func tkTag(x, tag string) []string {
	open, close := "<"+tag+">", "</"+tag+">"
	i := strings.Index(x, open)
	if i < 0 {
		return nil
	}
	rest := x[i+len(open):]
	j := strings.Index(rest, close)
	if j < 0 || strings.Contains(rest[:j], "<") {
		return nil
	}
	return []string{open + rest[:j] + close, rest[:j]}
}

func tkSettings(x string) string {
	i := strings.Index(x, "<Settings>")
	if i < 0 {
		return ""
	}
	j := strings.Index(x[i:], "</Settings>")
	if j < 0 {
		return ""
	}
	return x[i : i+j+len("</Settings>")]
}

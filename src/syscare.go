package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func init() {
	extScreens["sy"] = syScreen
	extButtons["sy"] = syButton
}

var (
	syRegDword = syRegDwordOS
	syRegStr   = syRegStrOS
	syRegKey   = syRegKeyOS
	syRegBin   = syRegBinOS
	syRegHas   = syRegHasOS
)

const (
	syOK   = "✅"
	syWarn = "⚠️"
	syUnk  = "❔"
	syNeed = "admin rights needed"
)

type syRBInfo struct {
	CbSize uint32
	_      uint32
	Size   int64
	Items  int64
}

type syCache[T any] struct {
	mu   sync.Mutex
	v    T
	ok   bool
	at   time.Time
	busy bool
}

func (c *syCache[T]) get(screen string, ttl time.Duration, fill func() T) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if (!c.ok || time.Since(c.at) > ttl) && !c.busy {
		c.busy = true
		asyncWG.Add(1)
		safeGo(func() {
			defer asyncWG.Done()
			defer func() {
				bgMu.Lock()
				delete(bgWait, "sy."+screen)
				bgMu.Unlock()
			}()
			defer func() {
				c.mu.Lock()
				c.busy = false
				c.mu.Unlock()
			}()
			v := fill()
			c.mu.Lock()
			c.v, c.ok, c.at = v, true, time.Now()
			c.mu.Unlock()
			syRefresh(screen)
		})
	}
	return c.v, c.ok
}

func (c *syCache[T]) drop() {
	c.mu.Lock()
	c.ok = false
	c.mu.Unlock()
}

func syRefresh(screen string) {
	handMu.Lock()
	defer handMu.Unlock()
	bgReady("sy."+screen, "sy:"+screen)
}

func syScreen(arg string) (string, kbRows) {
	sub, rest, _ := strings.Cut(arg, ":")
	switch sub {
	case "cl":
		return syCleanScreen()
	case "tr":
		return syTraceScreen()
	case "sec":
		return sySecScreen()
	case "ev":
		n := 0
		fmt.Sscan(rest, &n)
		return syEvScreen(n)
	case "inv":
		return invScreen(rest)
	case "lg", "lgs", "lge":
		return evlScreen(sub, rest)
	}
	return "🧹 <b>System</b>\n\nPC maintenance. Choose a section.\n\n" +
			"• 🧹 Cleanup: remove junk files.\n" +
			"• 👣 Traces: what RemoTool keeps on disk.\n" +
			"• 🛡 Security: Windows protection checks.\n" +
			"• 🕓 Sign-ins: when the PC was turned on or off, and who signed in.\n" +
			"• 🧾 Inventory: hardware, accounts, folders and certificates.\n" +
			"• 📜 Event log: Windows errors.",
		kbRows{
			{btn("🧹 Cleanup", "p:sy:cl"), btn("👣 Traces", "p:sy:tr")},
			{btn("🛡 Security", "p:sy:sec"), btn("🕓 Sign-ins", "p:sy:ev:0")},
			{btn("🧾 Inventory", "p:sy:inv"), btn("📜 Event log", "p:sy:lg:d:0")},
			{btn("🔄 Updates", "p:wu")},
			nav("sy"),
		}
}

func syButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	switch act {
	case "cl":
		return syCleanBtn(chatID, arg)
	case "tr":
		return syTraceBtn(chatID, arg)
	case "scan":
		return syScanBtn(chatID)
	case "upd":
		return syUpdBtn(chatID)
	case "rep":
		return pcReportStart(chatID)
	}
	return ""
}

type syRes struct {
	Files, Skipped int
	Bytes          int64
}

func (r *syRes) add(o syRes) { r.Files += o.Files; r.Skipped += o.Skipped; r.Bytes += o.Bytes }

type syOpt struct {
	Age  time.Duration
	Del  bool
	Skip func(string) bool
}

func syWalk(dir string, o syOpt) syRes { return syWalkN(dir, o, 0) }

func syWalkN(dir string, o syOpt, depth int) (r syRes) {
	if depth > 40 {
		return
	}
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	ents, _ := f.ReadDir(-1)
	f.Close()
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if e.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 || (o.Skip != nil && o.Skip(p)) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if e.IsDir() {
			r.add(syWalkN(p, o, depth+1))
			if o.Del && time.Since(fi.ModTime()) >= o.Age {
				os.Remove(p)
			}
			continue
		}
		if time.Since(fi.ModTime()) < o.Age {
			continue
		}
		if o.Del && os.Remove(p) != nil {
			r.Skipped++
			continue
		}
		r.Files++
		r.Bytes += fi.Size()
	}
	return
}

type syClean struct {
	Temp, Win, Own   syRes
	WinOn            bool
	RBItems, RBBytes int64
	RBOK             bool
}

var (
	syCleanC syCache[syClean]
	syOwnC   syCache[syRes]
)

func syTempRoot() string { return os.TempDir() }

func syTempSkip(own string) func(string) bool {
	return func(p string) bool { return own != "" && p == own }
}

func syOwnSkip(p string) bool { return filepath.Base(p) == "clipboard.json" }

func syScanClean(own string) syClean {
	c := syClean{WinOn: isElevated()}
	c.Temp = syWalk(syTempRoot(), syOpt{Age: 24 * time.Hour, Skip: syTempSkip(own)})
	if d := syWinTemp(); c.WinOn && d != "" {
		c.Win = syWalk(d, syOpt{Age: 24 * time.Hour})
	}
	if own != "" {
		c.Own = syWalk(own, syOpt{Age: time.Minute, Skip: syOwnSkip})
	}
	c.RBItems, c.RBBytes, c.RBOK = syRecycleInfo()
	return c
}

func syCleanScreen() (string, kbRows) {
	var b strings.Builder
	b.WriteString("🧹 <b>Cleanup</b>\n\nDeletes junk from the disk. Check the sizes below, then tap a button.\n\n<b>What each button deletes</b>\n" +
		"• 🗑 Temp: files older than a day in the temporary folder.\n" +
		"• 🗑 Bin: empties the Recycle Bin (cannot be undone).\n" +
		"• 🗑 RemoTool: RemoTool's own temporary files.\n\n" +
		"<i>Files in use are skipped.</i>\n\n")
	own := filesDir
	c, ok := syCleanC.get("cl", 30*time.Second, func() syClean { return syScanClean(own) })
	if !ok {
		b.WriteString("<i>Calculating sizes...</i>" + bgWaitText)
		bgLoading("sy.cl", "sy:cl", "🧹 <b>Cleanup</b>")
	} else {
		b.WriteString("<pre>" + esc(syCleanTable(c)) + "</pre>")
	}
	return b.String(), kbRows{
		{btn("🗑 Temp", "sy:cl:t"), btn("🗑 Bin", "sy:cl:b"), btn("🗑 RemoTool", "sy:cl:r")},
		nav("sy:cl"),
	}
}

func syCleanTable(c syClean) string {
	row := func(name string, n int64, size int64) string {
		return fmt.Sprintf("%-9s %5d files %7s\n", name, n, human(float64(size)))
	}
	s := row("Temp", int64(c.Temp.Files), c.Temp.Bytes)
	if c.WinOn {
		s += row("WinTemp", int64(c.Win.Files), c.Win.Bytes)
	}
	if c.RBOK {
		s += row("Recycle", c.RBItems, c.RBBytes)
	} else {
		s += "Recycle   no data\n"
	}
	return s + row("RemoTool", int64(c.Own.Files), c.Own.Bytes)
}

var syBusy atomic.Bool

func syCleanBtn(chatID int64, what string) string {
	q := map[string]string{
		"t": "Delete files older than a day from the temporary folder?",
		"b": "Empty the Recycle Bin? The files cannot be restored.",
		"r": "Delete RemoTool's own temporary files?",
	}[what]
	if q == "" {
		return ""
	}
	askConfirm(chatID, q, func() { syCleanRun(chatID, what) })
	return ""
}

func syCleanRun(chatID int64, what string) {
	if !syBusy.CompareAndSwap(false, true) {
		post(chatID, "Something is already running, please wait.", "")
		return
	}
	post(chatID, "🧹 Cleaning...", "")
	own := filesDir
	safeGo(func() {
		defer syBusy.Store(false)
		var tot syRes
		var rbErr string
		if what == "t" {
			tot.add(syWalk(syTempRoot(), syOpt{Age: 24 * time.Hour, Del: true, Skip: syTempSkip(own)}))
			if d := syWinTemp(); isElevated() && d != "" {
				tot.add(syWalk(d, syOpt{Age: 24 * time.Hour, Del: true}))
			}
		}
		if what == "r" && own != "" {
			tot.add(syWalk(own, syOpt{Age: time.Minute, Del: true, Skip: syOwnSkip}))
		}
		if what == "b" {
			if items, size, ok := syRecycleInfo(); ok && items > 0 {
				if err := syRecycleEmpty(); err != nil {
					rbErr = "\nCould not empty the Recycle Bin: " + err.Error()
				} else {
					tot.Bytes += size
				}
			}
		}
		syCleanC.drop()
		post(chatID, syCleanReport(tot)+esc(rbErr), "")
		syRefresh("cl")
	})
}

func syCleanReport(r syRes) string {
	s := "✅ Freed " + human(float64(r.Bytes))
	if r.Skipped > 0 {
		s += fmt.Sprintf(", %d in use skipped", r.Skipped)
	}
	return s + "."
}

var syFileNote = map[string]string{
	"remotool.json":  "settings, owners, section state",
	"remotool.hist":  "load history for charts",
	"mtproto.dat":    "connection keys for big files (MTProto)",
	".env":           "bot token: a secret, do not share it",
	"portable.txt":   "marker: data is stored next to the program",
	"netoff.json":    "which network devices you turned off",
	"clipboard.json": "clipboard history (plain text)",
}

type syFile struct {
	Name string
	Size int64
}

func syDirFiles(dir string, max int) (fs []syFile, total int64) {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if e.IsDir() || e.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			continue
		}
		if fi, err := e.Info(); err == nil {
			fs = append(fs, syFile{e.Name(), fi.Size()})
			total += fi.Size()
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].Size > fs[j].Size })
	if len(fs) > max {
		fs = fs[:max]
	}
	return
}

func syTraceLine(name string, size int64) string {
	return fmt.Sprintf("%-21s %9s\n", trunc(name, 21), human(float64(size)))
}

func syTraceScreen() (string, kbRows) {
	var b strings.Builder
	b.WriteString("👣 <b>RemoTool traces</b>\n\nEverything RemoTool stores on this PC. Nothing is hidden.\n\n<b>Buttons below</b>\n• erase temporary files and histories\n• do not touch settings or the token\n\n")
	data := dataDir()
	pre := "Data folder:\n"
	fs, _ := syDirFiles(data, 8)
	for _, f := range fs {
		pre += syTraceLine(f.Name, f.Size)
	}
	if rb := syWalk(rgBakDir(), syOpt{}); rb.Files > 0 {
		pre += syTraceLine(fmt.Sprintf("regbak: %d files", rb.Files), rb.Bytes)
	} else if len(fs) == 0 {
		pre += "  empty\n"
	}
	dir := filesDir
	if own, ok := syOwnC.get("tr", 30*time.Second, func() syRes { return syWalk(dir, syOpt{}) }); ok {
		pre += "\nTemporary folder:\n" + syTraceLine("files: "+fmt.Sprint(own.Files), own.Bytes)
	} else {
		pre += "\nTemporary folder:\n  counting...\n"
		bgLoading("sy.tr", "sy:tr", "👣 <b>RemoTool traces</b>")
	}
	if fi, err := os.Stat(chPath()); err == nil {
		pre += syTraceLine("clipboard.json", fi.Size())
	}
	if exe, err := os.Executable(); err == nil {
		sz := int64(0)
		if fi, e := os.Stat(exe); e == nil {
			sz = fi.Size()
		}
		pre += "\nProgram:\n" + syTraceLine(filepath.Base(exe), sz)
	}
	b.WriteString("<pre>" + esc(pre) + "</pre>")
	b.WriteString("\n<b>Location</b>\nData: <code>" + esc(data) + "</code>\nTemporary: <code>" + esc(filesDir) + "</code>\n\n<b>Details</b>\n")
	seen := map[string]bool{}
	for _, f := range fs {
		if n := syFileNote[f.Name]; n != "" && !seen[f.Name] {
			seen[f.Name] = true
			b.WriteString("• <code>" + esc(f.Name) + "</code> — " + n + "\n")
		}
	}
	b.WriteString("• temporary folder: screenshots, archives, exports, scripts; it cleans itself once a day\n• clipboard history: kept in memory only, nothing on disk\n")
	b.WriteString("\n<b>Autostart</b>: " + syAutostartText() + "\n")
	return b.String(), kbRows{
		{btn("🧹 Temp files", "sy:tr:tmp"), btn("🧹 Clipboard", "sy:tr:clip"), btn("🧹 Load", "sy:tr:hist")},
		{btn("🧹 Registry backups", "sy:tr:reg")},
		nav("sy:tr"),
	}
}

func syAutostartText() string {
	var l []string
	names := [4]string{"registry, Run key, RemoTool value", "Task Scheduler task <code>\\RemoTool\\Autostart</code>", "Startup folder", "start on unlock"}
	for i, st := range asDetectFn() {
		if st == asOn {
			l = append(l, names[i])
		}
	}
	if len(l) == 0 {
		return "off"
	}
	return strings.Join(l, "; ")
}

func syTraceBtn(chatID int64, what string) string {
	q := map[string]string{
		"tmp":  "Erase RemoTool temporary files (screenshots, archives, scripts)?",
		"clip": "Erase the clipboard history?",
		"hist": "Erase the load history (charts will start over)?",
		"reg":  "Delete all registry backups? They cannot be restored afterwards.",
	}[what]
	if q == "" {
		return ""
	}
	askConfirm(chatID, q, func() {
		var msg string
		switch what {
		case "tmp":
			dir := filesDir
			safeGo(func() {
				r := syWalk(dir, syOpt{Age: time.Minute, Del: true, Skip: syOwnSkip})
				syCleanC.drop()
				syOwnC.drop()
				post(chatID, syCleanReport(r), "")
				handMu.Lock()
				defer handMu.Unlock()
				if panelChat == chatID && panelScreen == "sy:tr" {
					showPanel(chatID, "sy:tr")
				}
			})
			return
		case "clip":
			chButton(chatID, "ch:clear")
			os.Remove(chPath())
			msg = "🗑 Clipboard history erased."
		case "reg":
			os.RemoveAll(rgBakDir())
			msg = "🗑 Registry backups erased."
		case "hist":
			hsMu.Lock()
			hsData = map[string]*hsSeries{}
			hsMu.Unlock()
			for _, ext := range []string{"", ".bak", ".tmp"} {
				os.Remove(histPath() + ext)
			}
			msg = "🗑 Load history erased."
		}
		post(chatID, msg, "")
		showPanel(chatID, "sy:tr")
	})
	return ""
}

type syAVInfo struct {
	AV []struct {
		Name  string `json:"displayName"`
		State uint32 `json:"productState"`
	} `json:"av"`
	MP  *syDefState `json:"mp"`
	Err string      `json:"-"`
}

const syAVScript = `[Console]::OutputEncoding=[Text.Encoding]::UTF8;` +
	`$a=@(Get-CimInstance -Namespace root/SecurityCenter2 -ClassName AntiVirusProduct -EA SilentlyContinue | Select displayName,productState);` +
	`@{av=$a}|ConvertTo-Json -Depth 3 -Compress`

var syAVC syCache[syAVInfo]

func syFetchAV() syAVInfo {
	out, err := syRunPS(syAVScript, 40*time.Second)
	var v syAVInfo
	if err != nil {
		v.Err = err.Error()
		return v
	}
	if i := strings.IndexByte(out, '{'); i >= 0 {
		out = out[i:]
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		v.Err = "could not parse the response"
	}
	return v
}

const (
	syDefRT  = `SOFTWARE\Microsoft\Windows Defender\Real-Time Protection`
	syDefSig = `SOFTWARE\Microsoft\Windows Defender\Signature Updates`
)

func syFiletimeBytes(b []byte) (time.Time, bool) {
	if len(b) < 8 {
		return time.Time{}, false
	}
	ft := binary.LittleEndian.Uint64(b)
	const epoch = 116444736000000000
	if ft <= epoch {
		return time.Time{}, false
	}
	t := time.Unix(0, int64(ft-epoch)*100).UTC()
	return t, t.Year() > 2000
}

type syDefState = struct {
	RT    *bool  `json:"rt"`
	Sig   string `json:"sig"`
	Quick string `json:"quick"`
}

func syDefenderReg() *syDefState {
	var r syDefState
	got := false
	if v, ok := syRegDword(syDefRT, "DisableRealtimeMonitoring"); ok {
		on := v == 0
		r.RT, got = &on, true
	} else if syRegKey(syDefRT) {
		on := true
		r.RT, got = &on, true
	}
	if b, ok := syRegBin(syDefSig, "SignaturesLastUpdated"); ok {
		if t, ok := syFiletimeBytes(b); ok {
			r.Sig, got = t.Format(time.RFC3339Nano), true
		}
	}
	if !got {
		return nil
	}
	return &r
}

func syAVState(s uint32) (on, fresh bool) { return (s>>12)&0xF == 1, (s>>4)&0xF == 0 }

func syUAC(lua uint32, okLua bool, consent uint32, okConsent bool) (string, string) {
	if !okLua {
		return syUnk, "could not read the setting"
	}
	if lua == 0 {
		return syWarn, "off: programs can change the system without asking"
	}
	if !okConsent {
		consent = 5
	}
	switch consent {
	case 0:
		return syWarn, "prompt is off: an administrator gets elevated rights silently"
	case 1, 3:
		return syOK, "on, asks for a password on changes"
	case 2:
		return syOK, "on, strictest: always notify"
	case 4:
		return syOK, "on, asks on every change"
	}
	return syOK, "on, default: asks when a program changes the system"
}

func syDate(t time.Time) string { return t.Local().Format("02.01 15:04") }

func syParseT(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil && t.Year() > 2000
}

type syLine struct{ Mark, Title, Text string }

func syAVLines(v syAVInfo, now time.Time) []syLine {
	var l []syLine
	if v.Err != "" {
		l = append(l, syLine{syUnk, "Antivirus", "could not query Windows (" + v.Err + ")"})
	}
	if len(v.AV) == 0 && v.Err == "" {
		l = append(l, syLine{syUnk, "Antivirus", "Windows reported no antivirus"})
	}
	for _, p := range v.AV {
		on, fresh := syAVState(p.State)
		m, t := syOK, "on, signatures up to date (approximately)"
		switch {
		case !on:
			m, t = syWarn, "off or replaced by another one (approximately)"
		case !fresh:
			m, t = syWarn, "on, but signatures are outdated (approximately)"
		}
		l = append(l, syLine{m, trunc(p.Name, 40), t})
	}
	return append(l, syDefLine(v.MP, now))
}

func syDefLine(mp *syDefState, now time.Time) syLine {
	if mp == nil {
		return syLine{syUnk, "Defender details", syNeed}
	}
	m, parts := syOK, []string{}
	if mp.RT != nil && !*mp.RT {
		m = syWarn
		parts = append(parts, "real-time protection is off")
	} else if mp.RT != nil {
		parts = append(parts, "real-time protection is on")
	}
	if t, ok := syParseT(mp.Sig); ok {
		parts = append(parts, "signatures from "+syDate(t))
		if now.Sub(t) > 72*time.Hour {
			m = syWarn
		}
	}
	if t, ok := syParseT(mp.Quick); ok {
		parts = append(parts, "quick scan "+syDate(t))
	}
	return syLine{m, "Defender details", strings.Join(parts, "; ")}
}

const (
	syFWKey  = `SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters\FirewallPolicy\`
	syWUKey  = `SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\`
	syCBSKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending`
)

func syRegLines(now time.Time) []syLine {
	var l []syLine
	var on, off, unk []string
	for _, p := range [][2]string{{"Domain", "domain"}, {"Standard", "private"}, {"Public", "public"}} {
		switch v, ok := syRegDword(syFWKey+p[0]+"Profile", "EnableFirewall"); {
		case !ok:
			unk = append(unk, p[1])
		case v == 0:
			off = append(off, p[1])
		default:
			on = append(on, p[1])
		}
	}
	switch {
	case len(off) > 0:
		l = append(l, syLine{syWarn, "Firewall", "off for networks: " + strings.Join(off, ", ")})
	case len(unk) == 3:
		l = append(l, syLine{syUnk, "Firewall", "could not read"})
	case len(unk) > 0:
		l = append(l, syLine{syUnk, "Firewall", "on, but not read: " + strings.Join(unk, ", ")})
	default:
		l = append(l, syLine{syOK, "Firewall", "on for all networks"})
	}
	const pol = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`
	lua, ok1 := syRegDword(pol, "EnableLUA")
	con, ok2 := syRegDword(pol, "ConsentPromptBehaviorAdmin")
	m, t := syUAC(lua, ok1, con, ok2)
	l = append(l, syLine{m, "User Account Control", t})
	if v, ok := syRegDword(`SYSTEM\CurrentControlSet\Control\SecureBoot\State`, "UEFISecureBootEnabled"); !ok {
		l = append(l, syLine{syUnk, "Secure Boot", "not used (old BIOS) or cannot be read"})
	} else if v == 1 {
		l = append(l, syLine{syOK, "Secure Boot", "on: it blocks tampering with the Windows bootloader"})
	} else {
		l = append(l, syLine{syWarn, "Secure Boot", "off in UEFI settings"})
	}
	if v, ok := syRegDword(`SYSTEM\CurrentControlSet\Control\Terminal Server`, "fDenyTSConnections"); !ok {
		l = append(l, syLine{syUnk, "Remote Desktop", "could not read"})
	} else if v == 0 {
		l = append(l, syLine{syWarn, "Remote Desktop", "on: the PC accepts network connections; turn it off if not needed"})
	} else {
		l = append(l, syLine{syOK, "Remote Desktop", "off: no network access to the PC"})
	}
	if syRegKey(syWUKey+"RebootRequired") || syRegKey(syCBSKey) {
		l = append(l, syLine{syWarn, "Restart", "the PC is waiting for a restart after updates"})
	} else {
		l = append(l, syLine{syOK, "Restart", "not required"})
	}
	if s, ok := syRegStr(syWUKey+`Results\Install`, "LastSuccessTime"); ok {
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.UTC); err == nil {
			m := syOK
			if now.Sub(t) > 60*24*time.Hour {
				m = syWarn
			}
			l = append(l, syLine{m, "Windows updates", "last installation " + t.Local().Format("02.01.2006")})
		}
	} else {
		l = append(l, syLine{syUnk, "Windows updates", "the date is not kept in the registry: see Settings > Windows Update"})
	}
	return l
}

func syBitLockerLine() syLine {
	if !isElevated() {
		return syLine{syUnk, "BitLocker and TPM", syNeed}
	}
	return syLine{syUnk, "BitLocker and TPM", "not checked here: see Settings > Privacy & security"}
}

func syRender(lines []syLine) string {
	var b strings.Builder
	for _, x := range lines {
		b.WriteString(x.Mark + " <b>" + esc(x.Title) + "</b> — " + esc(x.Text) + "\n")
	}
	return b.String()
}

func sySecScreen() (string, kbRows) {
	var b strings.Builder
	b.WriteString("🛡 <b>Security</b>\n\nA quick check of Windows security. The antivirus state is approximate.\n\n<b>Marks</b>\n• ✅ fine\n• ⚠️ worth a look\n• ❔ could not be determined\n\n<b>Buttons</b>\n• \"🔍 Scan\" runs a quick Defender scan in the background (the result arrives as a new message)\n• \"⬇ Signatures\" updates the Defender signatures\n\n")
	now := time.Now()
	mp := syDefenderReg()
	if v, ok := syAVC.get("sec", 10*time.Minute, syFetchAV); ok {
		v.MP = mp
		b.WriteString(syRender(syAVLines(v, now)))
	} else {
		b.WriteString(syUnk + " <i>Asking Windows about the antivirus...</i>" + bgWaitText + "\n\n")
		bgLoading("sy.sec", "sy:sec", "🛡 <b>Security</b>")
		b.WriteString(syRender([]syLine{syDefLine(mp, now)}))
	}
	b.WriteString(syRender(append(syRegLines(now), syBitLockerLine())))
	return b.String(), kbRows{{btn("🔍 Scan", "sy:scan"), btn("⬇ Signatures", "sy:upd")}, nav("sy:sec")}
}

func syScanBtn(chatID int64) string {
	if !syBusy.CompareAndSwap(false, true) {
		return "Something is already running, please wait"
	}
	safeGo(func() {
		defer syBusy.Store(false)
		post(chatID, "🔍 A quick Defender scan has started; I will report the result as a new message.", "")
		code, out, err := syDefenderScan()
		syAVC.drop()
		if err != nil {
			post(chatID, "❌ Could not start the scan: "+esc(err.Error()), "")
		} else {
			post(chatID, syScanReport(code, out, isElevated()), "")
		}
		syRefresh("sec")
	})
	return "Starting the scan"
}

func syUpdBtn(chatID int64) string {
	if !syBusy.CompareAndSwap(false, true) {
		return "Something is already running, please wait"
	}
	safeGo(func() {
		defer syBusy.Store(false)
		post(chatID, "⬇ Updating Defender signatures in the background. The result arrives as a new message.", "")
		code, out, err := syDefenderUpdate()
		if err != nil {
			post(chatID, "❌ The update failed: "+esc(err.Error()), "")
		} else {
			post(chatID, syUpdReport(code, out, isElevated()), "")
		}
		syRefresh("sec")
	})
	return "Updating signatures"
}

func syUpdReport(code int, out string, elevated bool) string {
	if code == 0 {
		return "✅ Defender signatures updated."
	}
	s := fmt.Sprintf("⚠️ The update finished with code %d.", code)
	if !elevated {
		s += " Admin rights may be required (Settings → Admin mode)."
	}
	if t := strings.TrimSpace(out); t != "" {
		s += "\n<pre>" + esc(trunc(t, 600)) + "</pre>"
	}
	return s + "\nThis is normal if the PC has no internet access or another antivirus manages the signatures."
}

func syScanReport(code int, out string, elevated bool) string {
	if code == 0 {
		return "✅ The quick scan is finished: no threats found."
	}
	s := fmt.Sprintf("⚠️ The scan finished with code %d: threats were found or the scan failed.", code)
	if !elevated {
		s += " Admin rights may be required (Settings → Admin mode)."
	}
	if t := strings.TrimSpace(out); t != "" {
		s += "\n<pre>" + esc(trunc(t, 600)) + "</pre>"
	}
	return s + "\nDetails are in the Windows Security app."
}

type syEvt struct {
	T    time.Time
	Kind string
	User string
}

var syKindLabel = map[string]string{
	"start": "🟢 power on", "stop": "⚫ shutdown", "sleep": "💤 sleep", "wake": "⏰ wake",
	"crash": "⚠️ crash", "dirty": "⚠️ unexpected off", "login": "🔑 sign-in", "logout": "🚪 sign-out",
	"rdp+": "🌐 RDP sign-in", "rdp-": "🌐 RDP sign-out", "rdpd": "🌐 RDP disconnected", "rdpr": "🌐 RDP reconnected",
}

func syAttr(x, tag, attr string) string {
	_, rest, ok := strings.Cut(x, "<"+tag)
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, ">")
	_, rest, ok = strings.Cut(rest, attr+"=")
	if !ok || rest == "" {
		return ""
	}
	v, _, _ := strings.Cut(rest[1:], rest[:1])
	return v
}

func syText(x, tag string) string {
	var rest string
	for off := 0; ; {
		i := strings.Index(x[off:], "<"+tag)
		if i < 0 {
			return ""
		}
		off += i + 1 + len(tag)
		if off < len(x) && (x[off] == '>' || x[off] == ' ') {
			rest = x[off:]
			break
		}
	}
	_, rest, ok := strings.Cut(rest, ">")
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(rest, "<")
	return strings.TrimSpace(v)
}

func syData(x, name string) string {
	for _, q := range []string{"'", `"`} {
		if _, rest, ok := strings.Cut(x, "Name="+q+name+q+">"); ok {
			v, _, _ := strings.Cut(rest, "<")
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func syParseEvt(x string) (syEvt, bool) {
	ev, err := hlParseEvent(x)
	if err != nil {
		return syEvt{}, false
	}
	prov := syAttr(x, "Provider", "Name")
	e := syEvt{T: ev.At}
	switch prov + "/" + fmt.Sprint(ev.ID) {
	case "Microsoft-Windows-Kernel-General/12":
		e.Kind = "start"
	case "Microsoft-Windows-Kernel-General/13":
		e.Kind = "stop"
	case "Microsoft-Windows-Kernel-Power/42":
		e.Kind = "sleep"
	case "Microsoft-Windows-Power-Troubleshooter/1":
		e.Kind = "wake"
	case "Microsoft-Windows-Kernel-Power/41":
		e.Kind = "crash"
	case "EventLog/6008":
		e.Kind = "dirty"
	case "Microsoft-Windows-Winlogon/7001", "Microsoft-Windows-Winlogon/7002":
		e.Kind = map[int]string{7001: "login", 7002: "logout"}[ev.ID]
		if e.User = syData(x, "UserSid"); e.User == "" {
			e.User = syAttr(x, "Security", "UserID")
		}
	case "Microsoft-Windows-TerminalServices-LocalSessionManager/21", "Microsoft-Windows-TerminalServices-LocalSessionManager/23",
		"Microsoft-Windows-TerminalServices-LocalSessionManager/24", "Microsoft-Windows-TerminalServices-LocalSessionManager/25":
		if a := syText(x, "Address"); a == "" || strings.EqualFold(a, "LOCAL") {
			return syEvt{}, false
		}
		e.Kind = map[int]string{21: "rdp+", 23: "rdp-", 24: "rdpd", 25: "rdpr"}[ev.ID]
		e.User = syText(x, "User")
	default:
		return syEvt{}, false
	}
	return e, true
}

type syDay struct {
	Title string
	Lines []string
}

var (
	syMonths = [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	syWdays  = [...]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
)

func syDayTitle(d, now time.Time) string {
	s := fmt.Sprintf("%d %s, %s", d.Day(), syMonths[d.Month()-1], syWdays[d.Weekday()])
	y, m, dd := now.Date()
	switch yd := time.Date(y, m, dd, 12, 0, 0, 0, now.Location()); {
	case sameDay(d, yd):
		s = "today, " + s
	case sameDay(d, yd.AddDate(0, 0, -1)):
		s = "yesterday, " + s
	}
	return s
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

func syTimeline(evs []syEvt, now time.Time) []syDay {
	sort.Slice(evs, func(i, j int) bool { return evs[i].T.Before(evs[j].T) })
	var days []syDay
	last := ""
	var lastDay time.Time
	for _, e := range evs {
		t := e.T.In(now.Location())
		label := syKindLabel[e.Kind]
		if e.User != "" {
			label += " " + e.User
		}
		line := trunc(t.Format("15:04")+" "+label, 32)
		if len(days) == 0 || !sameDay(t, lastDay) {
			days = append(days, syDay{Title: syDayTitle(t, now)})
			lastDay, last = t, ""
		}
		if line == last {
			continue
		}
		last = line
		d := &days[len(days)-1]
		d.Lines = append(d.Lines, line)
	}
	for i, j := 0, len(days)-1; i < j; i, j = i+1, j-1 {
		days[i], days[j] = days[j], days[i]
	}
	return days
}

type syEvData struct {
	Evs []syEvt
	Err string
}

var syEvC syCache[syEvData]

func syLoadEvents() syEvData {
	evs, err := syFetchEvents(7)
	if err != nil {
		return syEvData{Err: err.Error()}
	}
	return syEvData{Evs: evs}
}

func syEvScreen(page int) (string, kbRows) {
	intro := "🕓 <b>Sign-in history</b>\n\nWhen the PC was turned on, turned off or woken up, and who signed in and out.\n\n<b>How to read it</b>\n• the last 7 days, grouped by day\n• the buttons below page through the days\n• ⚠️ marks a shutdown without a proper exit (crash, power loss)\n\n"
	d, ok := syEvC.get("ev", time.Minute, syLoadEvents)
	nv := nav(fmt.Sprintf("sy:ev:%d", max(page, 0)))
	switch {
	case !ok:
		bgLoading("sy.ev", "sy:ev:0", "🕓 <b>Sign-ins</b>")
		return intro + "<i>Reading the Windows event log...</i>" + bgWaitText, kbRows{nv}
	case d.Err != "":
		return intro + "❌ Could not read the log: " + esc(trunc(d.Err, 200)), kbRows{nv}
	}
	days := syTimeline(d.Evs, time.Now())
	if len(days) == 0 {
		return intro + "No events found in the last 7 days.", kbRows{nv}
	}
	page = min(max(page, 0), len(days)-1)
	day := days[page]
	lines := day.Lines
	if len(lines) > 80 {
		lines = append(lines[:80], fmt.Sprintf("... %d more", len(day.Lines)-80))
	}
	text := intro + fmt.Sprintf("📅 <b>%s</b> (%d of %d)\n<pre>%s</pre>", esc(day.Title), page+1, len(days), esc(strings.Join(lines, "\n")))
	var row []map[string]string
	if page+1 < len(days) {
		row = append(row, btn("◀ Earlier", fmt.Sprintf("p:sy:ev:%d", page+1)))
	}
	if page > 0 {
		row = append(row, btn("Later ▶", fmt.Sprintf("p:sy:ev:%d", page-1)))
	}
	rows := kbRows{}
	if row != nil {
		rows = append(rows, row)
	}
	return text, append(rows, nv)
}

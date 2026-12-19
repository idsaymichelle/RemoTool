package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type asMask uint8

const (
	asRun asMask = 1 << iota
	asTask
	asFolder
	asUnlock
	asAll = asRun | asTask | asFolder | asUnlock
)

type asStat uint8

const (
	asOff asStat = iota
	asOn
	asBlocked
)

var asMethods = []struct {
	bit   asMask
	key   string
	label string
	name  string
}{
	{asRun, "run", "Registry", "Registry (Run)"},
	{asTask, "task", "Task", "Task Scheduler"},
	{asFolder, "folder", "Copy", "RemoTool copy in the Startup folder"},
	{asUnlock, "unlock", "Unlock", "Start when the PC is unlocked"},
}

var asLevels = []struct {
	name string
	mask asMask
	desc string
}{
	{"Basic", asRun, "registry entry"},
	{"Standard", asRun | asTask, "+ Task Scheduler job: the bot restarts itself within a minute"},
	{"Maximum", asAll, "+ a copy in the Startup folder and start when the PC is unlocked"},
}

func asNormalize(m asMask) asMask {
	if m&asTask == 0 {
		m &^= asUnlock
	}
	return m & asAll
}

func asLevelOf(m asMask) int {
	for i, l := range asLevels {
		if l.mask == asNormalize(m) {
			return i + 1
		}
	}
	return 0
}

func asMaskOf(st [4]asStat) (m asMask) {
	for i, s := range st {
		if s != asOff {
			m |= asMethods[i].bit
		}
	}
	return m
}

func asApprovedOn(d []byte) bool { return len(d) == 0 || d[0] == 0x02 || d[0] == 0x06 }

func asApprovedEnable() []byte { return append([]byte{2, 0, 0, 0}, make([]byte, 8)...) }

var (
	asDetectFn = asDetect
	asApplyFn  = asApply
)

func autostartAll() string {
	return asReport(asApplyOne(asAll), "turned on by all methods")
}

func asReport(err, okText string) string {
	if err == "" {
		return "✅ Autostart " + okText
	}
	return "❌ " + err
}

func autostartMode(arg string) string {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "on", "all", "max":
		return autostartAll()
	case "task":
		return asReport(asApplyOne(asLevels[1].mask), "turned on: Registry + Task Scheduler")
	case "run":
		return asReport(asApplyOne(asLevels[0].mask), "turned on: Registry only")
	case "off":
		return asReport(asApplyOne(0), "turned off")
	}
	st := asDetectFn()
	var b strings.Builder
	b.WriteString("Autostart methods:")
	for i, m := range asMethods {
		b.WriteString("\n" + asIcon(st[i]) + " " + m.name)
	}
	return b.String() + "\n\nCommands:\n• /autostart on: all methods\n• /autostart task: adds Task Scheduler\n• /autostart run: Registry only\n• /autostart off: turn off\n\nOr use the button: Settings → 🚀 Autostart."
}

func asIcon(s asStat) string {
	return map[asStat]string{asOff: "⬜", asOn: "✅", asBlocked: "⚠️"}[s]
}

func init() {
	extScreens["as"] = func(string) (string, kbRows) { return asScreen() }
	extButtons["as"] = asButton
}

func asScreen() (string, kbRows) {
	st := asDetectFn()
	var b strings.Builder
	b.WriteString("🚀 <b>Autostart</b>\n\nTurn on the methods you want for starting RemoTool with Windows.\nThe more methods, the more reliable. Only one copy always runs.\n")
	b.WriteString("\n<b>Methods</b>\n")
	blocked := false
	for i, mt := range asMethods {
		b.WriteString(asIcon(st[i]) + " " + esc(mt.name))
		if st[i] == asBlocked {
			blocked = true
			b.WriteString(" — <i>disabled in Task Manager</i>")
		}
		b.WriteString("\n")
	}
	if isElevated() && adminMode() && st[1] == asOn {
		b.WriteString("\n🛡 <b>Admin mode</b>: the task runs with elevated rights, without prompts.\n")
	}
	b.WriteString("\n<i>RemoTool does not run as a Windows service.\nA service cannot see the screen, so it could not take screenshots or control the mouse.\n\nSome antivirus programs are wary of several autostart methods at once.\nIf yours complains, keep only \"Registry\".</i>")
	var tg []map[string]string
	for i, mt := range asMethods {
		tg = append(tg, btn(asIcon(st[i])+" "+mt.label, "as:m:"+mt.key))
	}
	rows := kbRows{tg[:2], tg[2:]}
	if blocked {
		rows = append(rows, []map[string]string{btn("🔧 Re-enable", "as:fix")})
	}
	return b.String(), append(rows, nav("as"))
}

func asButton(chatID int64, rest string) string {
	kind, arg, _ := strings.Cut(rest, ":")
	switch kind {
	case "l":
		if len(arg) != 1 || arg[0] < '1' || int(arg[0]-'0') > len(asLevels) {
			return ""
		}
	case "m":
	case "fix":
		asApprove()
		showPanel(chatID, "as")
		return "Enabled in Task Manager"
	default:
		return ""
	}
	off := false
	if kind == "m" && asApplyMu.TryLock() {
		off = asTapMask(asLastMask(), kind, arg) == 0
		asApplyMu.Unlock()
	}
	asQueue(chatID, kind, arg)
	if off {
		return "Autostart is turning off…"
	}
	return "Applying…"
}

func asTapMask(cur asMask, kind, arg string) asMask {
	m := cur
	switch kind {
	case "l":
		m = asLevels[arg[0]-'1'].mask
	case "m":
		for _, mt := range asMethods {
			if mt.key == arg {
				if m&mt.bit != 0 {
					m &^= mt.bit
				} else {
					m |= mt.bit
					if mt.bit == asUnlock {
						m |= asTask
					}
				}
			}
		}
	}
	return asNormalize(m)
}

var asApplyMu sync.Mutex

var (
	asJobsMu sync.Mutex
	asJobs   []func()
	asBusy   bool
)

func asQueue(chatID int64, kind, arg string) {
	asJobsMu.Lock()
	asJobs = append(asJobs, func() {
		asApplyMu.Lock()
		m := asTapMask(asLastMask(), kind, arg)
		err := asApplyFn(m)
		asApplied, asAppliedOK = m, true
		asApplyMu.Unlock()
		handMu.Lock()
		defer handMu.Unlock()
		if panelChat == chatID && panelScreen == "as" {
			showPanel(chatID, "as")
		}
		if err != "" {
			post(chatID, "❌ "+esc(trunc(err, 190)), "")
		}
	})
	start := !asBusy
	asBusy = true
	asJobsMu.Unlock()
	if start {
		safeGo(func() {
			defer func() {
				asJobsMu.Lock()
				asBusy = false
				asJobsMu.Unlock()
			}()
			for {
				asJobsMu.Lock()
				if len(asJobs) == 0 {
					asBusy = false
					asApplyMu.Lock()
					asAppliedOK = false
					asApplyMu.Unlock()
					asJobsMu.Unlock()
					return
				}
				f := asJobs[0]
				asJobs = asJobs[1:]
				asJobsMu.Unlock()
				f()
			}
		})
	}
}

var (
	asApplied   asMask
	asAppliedOK bool
)

func asLastMask() asMask {
	if asAppliedOK {
		return asApplied
	}
	return asMaskOf(asDetectFn())
}

func asApplyOne(m asMask) string {
	asApplyMu.Lock()
	defer asApplyMu.Unlock()
	asAppliedOK = false
	return asApplyFn(m)
}

func asSamePath(cmd, exe string) bool {
	cmd = strings.TrimSpace(cmd)
	if strings.HasPrefix(cmd, `"`) {
		cmd, _, _ = strings.Cut(cmd[1:], `"`)
	}
	return cmd != "" && strings.EqualFold(filepath.Clean(cmd), filepath.Clean(exe))
}

var tsCache struct {
	sync.Mutex
	at             time.Time
	exists, unlock bool
}

const tsCacheTTL = 4 * time.Second

func tsCacheGet() (exists, unlock, ok bool) {
	tsCache.Lock()
	defer tsCache.Unlock()
	if time.Since(tsCache.at) < tsCacheTTL && !tsCache.at.IsZero() {
		return tsCache.exists, tsCache.unlock, true
	}
	return false, false, false
}

func tsCachePut(exists, unlock bool) {
	tsCache.Lock()
	tsCache.at, tsCache.exists, tsCache.unlock = time.Now(), exists, unlock
	tsCache.Unlock()
}

func tsCacheDrop() {
	tsCache.Lock()
	tsCache.at = time.Time{}
	tsCache.Unlock()
}

func dataMoveIn(startup, dst, inst string, dirFor func(inst string) string) {
	dataMove(startup, dst, inst, dirFor, false)
}

func dataOurs(n string) bool {
	for _, p := range []string{"remotool.", "update.state", "clipboard.json", "clipboard-history.txt", "netoff.json", "regfav.json", "starts.json", "mtproto.dat", "tgremote", "runonce-"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	switch n {
	case ".env", "ffmpeg.exe", "ffmpeg.exe.part", "regbak", "incoming":
		return true
	}
	return false
}

func dataMove(startup, dst, inst string, dirFor func(inst string) string, srcWins bool) (ok bool) {
	ok = true
	move := func(src, dir string) {
		if dir == "" {
			ok = false
			return
		}
		to := filepath.Join(dir, filepath.Base(src))
		if _, err := os.Stat(to); err == nil && !srcWins {
			os.RemoveAll(src)
			return
		}
		os.MkdirAll(dir, 0o700)
		fi, err := os.Stat(src)
		if err != nil {
			return
		}
		tmp := to + ".moving"
		os.RemoveAll(tmp)
		if os.Rename(src, tmp) != nil {
			if fi.IsDir() || copyFileNew(src, tmp) != nil {
				os.Remove(tmp)
				ok = false
				return
			}
		}
		old := to + ".old"
		os.RemoveAll(old)
		hadTo := os.Rename(to, old) == nil
		if os.Rename(tmp, to) != nil {
			if hadTo {
				os.Rename(old, to)
			}
			ok = false
			if !fileExists(src) {
				os.Rename(tmp, src)
			}
			return
		}
		os.RemoveAll(old)
		os.RemoveAll(src)
	}
	ours := []string{"remotool.json", "remotool.json.bak", "remotool.hist", "clipboard.json", "netoff.json", "regfav.json", "remotool.scruns", "starts.json", "update.state", "mtproto.dat",
		"remotool.pre-restore.json", "clipboard-history.txt"}
	for _, n := range ours {
		if p := filepath.Join(startup, n); fileExists(p) {
			move(p, dst)
		}
	}
	dirs, _ := filepath.Glob(filepath.Join(startup, "data*"))
	for _, d := range dirs {
		suffix := strings.TrimPrefix(filepath.Base(d), "data")
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() || (suffix != "" && (suffix[0] != '-' || !wizValidInstance(suffix[1:]))) {
			continue
		}
		ents, _ := os.ReadDir(d)
		foreign := false
		for _, e := range ents {
			foreign = foreign || !dataOurs(e.Name())
		}
		if foreign {
			continue
		}
		to := dst
		if suffix != inst {
			to = dirFor(suffix)
		}
		for _, e := range ents {
			move(filepath.Join(d, e.Name()), to)
		}
		os.Remove(d)
	}
	return ok
}

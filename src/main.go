package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const apiBase = "https://api.telegram.org/bot"

var version = "1.0.0"

var (
	token    string
	owner    int64
	api      = apiBase
	fileBase = "https://api.telegram.org/file/bot"
	filesDir string
)

type SysSnapshot struct {
	CPUPercent          float64
	MemUsed, MemTotal   uint64
	DiskUsed, DiskTotal uint64
	UptimeSec           uint64
	BatPercent          int
	BatCharging         bool
}

type ProcInfo struct {
	PID      int
	Name     string
	MemBytes uint64
}

func home() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return "."
}

func exeDir() string {
	if p, err := os.Executable(); err == nil {
		return filepath.Dir(p)
	}
	return "."
}

var (
	dataDirOnce sync.Once
	dataDirPath string
)

func dataDir() string {
	dataDirOnce.Do(func() {
		dataDirPath = os.Getenv("REMOTOOL_DATA")
		if dataDirPath == "" {
			if d, err := os.UserCacheDir(); err == nil {
				dataDirPath = filepath.Join(d, "RemoTool"+cfgInst())
			} else {
				dataDirPath = exeDir()
			}
		}
		os.MkdirAll(dataDirPath, 0o700)
	})
	return dataDirPath
}

func migrateData() {
	from, to := exeDir(), dataDir()
	if from == to {
		return
	}
	portable := fileExists(filepath.Join(from, "portable.txt"))
	if dataMove(from, to, cfgInst(), func(inst string) string {
		if d, err := os.UserCacheDir(); err == nil {
			return filepath.Join(d, "RemoTool"+inst)
		}
		return ""
	}, portable) && portable {
		os.Remove(filepath.Join(from, "portable.txt"))
	}
	for _, n := range []string{"remotool.json", "remotool.hist", "tgremote.json", "tgremote_favorites.json"} {
		src, dst := filepath.Join(from, n), filepath.Join(to, n)
		if !fileExists(src) || fileExists(dst) {
			continue
		}
		if os.Rename(src, dst) != nil {
			if copyFileNew(src, dst) == nil {
				os.Remove(src)
			}
		}
	}
	for _, n := range []string{"remotool.log", "remotool.log.1", "tgremote.log"} {
		os.Remove(filepath.Join(from, n))
	}
}

func readEnvFile() map[string]string {
	m := map[string]string{}
	data, err := os.ReadFile(filepath.Join(dataDir(), ".env"))
	if err != nil {
		if data, err = os.ReadFile(filepath.Join(exeDir(), ".env")); err != nil {
			return m
		}
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			m[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return m
}

var secretEnv = []string{"BOT_TOKEN", "API_HASH"}

func childEnv() []string {
	var out []string
outer:
	for _, kv := range os.Environ() {
		for _, s := range secretEnv {
			if k, _, _ := strings.Cut(kv, "="); strings.EqualFold(k, s) {
				continue outer
			}
		}
		out = append(out, kv)
	}
	return out
}

func setup() {
	f := readEnvFile()
	get := func(k, def string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		if v := f[k]; v != "" {
			return v
		}
		return def
	}
	if c := cfgFromExe(); c != nil && c.Token != "" && len(c.Users) > 0 && !envNewerThanExe() {
		users, cfgEmbedded = c.Users, true
		setToken(c.Token)
		apiID, apiHash = c.ApiID, c.ApiHash
		streamURL, streamKey = c.StreamURL, c.StreamKey
	} else {
		setToken(get("BOT_TOKEN", ""))
		users = parseIDs(get("OWNER_ID", ""))
		apiID, _ = strconv.Atoi(get("API_ID", ""))
		apiHash = get("API_HASH", "")
		streamURL, streamKey = get("STREAM_URL", ""), get("STREAM_KEY", "")
	}
	applyConfig()
	filesDir = filepath.Join(os.TempDir(), "remotool")
	os.MkdirAll(filesDir, 0o700)
}

func startCleanup() {
	cleanTemp(filesDir, 24*time.Hour)
	playerCleanup()
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe + ".new")
	}
}

var sysTools = set("cmd", "powershell", "schtasks", "taskkill", "netsh", "reg", "shutdown", "msiexec", "pnputil",
	"tasklist", "find", "chcp", "wevtutil", "powercfg", "sc", "rundll32", "ipconfig", "driverquery", "systeminfo")

func toolPath(name string) string {
	if runtime.GOOS != "windows" || strings.ContainsAny(name, `\/`) {
		return name
	}
	base := strings.ToLower(strings.TrimSuffix(strings.ToLower(name), ".exe"))
	switch {
	case sysTools[base]:
		return sys32(base)
	case base == "explorer":
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		return filepath.Join(root, "explorer.exe")
	}
	return name
}

func run(name string, args ...string) string {
	c := exec.Command(toolPath(name), args...)
	hideCmd(c)
	c.Env = childEnv()
	out, _ := c.CombinedOutput()
	return string(out)
}

func spawn(name string, args ...string) error {
	c := exec.Command(toolPath(name), args...)
	hideCmd(c)
	c.Env = childEnv()
	return c.Start()
}

var (
	handMu  sync.Mutex
	cwd     = home()
	history = map[int64][]string{}
	pending = map[string]confirm{}
	depth   atomic.Int32
)

func envNewerThanExe() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	xi, err := os.Stat(exe)
	if err != nil {
		return false
	}
	for _, d := range []string{dataDir(), exeDir()} {
		if ei, err := os.Stat(filepath.Join(d, ".env")); err == nil && ei.ModTime().After(xi.ModTime()) {
			return true
		}
	}
	return false
}

func applyConfig() {
	if len(users) > 0 {
		owner = users[0]
	}
	api = apiBase + token
}

func fromOwner(m *Message) bool {
	return m != nil && m.From != nil && isUser(m.From.ID) && m.Chat.ID == m.From.ID
}

func updateSender(u Update) int64 {
	switch {
	case u.CallbackQuery != nil:
		return u.CallbackQuery.From.ID
	case u.EditedMessage != nil && u.EditedMessage.From != nil:
		return u.EditedMessage.From.ID
	case u.Message != nil && u.Message.From != nil:
		return u.Message.From.ID
	}
	return 0
}

func handleUpdate(u Update) {
	defer trackUpdate(time.Now())
	defer func() {
		if r := recover(); r != nil {
			logf("panic: %v", r)
		}
	}()
	handMu.Lock()
	defer handMu.Unlock()
	authUser = updateSender(u)
	actor = authUser
	defer func() { actor = 0 }()
	switch {
	case u.CallbackQuery != nil:
		cb := u.CallbackQuery
		if cb.Message == nil || cb.Message.Chat.ID != cb.From.ID {
			return
		}
		if !isUser(cb.From.ID) {
			if i := strings.Index(cb.Data, "pcj:"); i >= 0 {
				toast(cb.ID, pcGuestSwitch(cb.Message.Chat.ID, cb.From.ID, cb.Data[i+4:], cb.Message.MessageID))
			}
			return
		}
		adopt := cb.Message.MessageID
		if cb.Message.Text == "" {
			adopt = 0
		}
		data, foreign := pcCheckTag(cb.Message.Chat.ID, adopt, cb.Data)
		if foreign {
			toast(cb.ID, "Now controlling "+pcSelfName()+": panel refreshed")
			return
		}
		if !allowedButton(cb.From.ID, data) {
			auditf(cb.From.ID, auditButtonLabel(cb.Message, cb.Data), "⛔ no permission")
			toast(cb.ID, roleDeniedText)
			return
		}
		if !strings.HasPrefix(data, "ask:") && !strings.HasPrefix(data, "ro:") {
			askCancel(cb.Message.Chat.ID)
		}
		if !strings.HasPrefix(data, "do:") && !strings.HasPrefix(data, "no:") {
			confirmDropChat(cb.Message.Chat.ID)
		}
		if auditButtonWorth(cb.From.ID, data) {
			auditf(cb.From.ID, auditButtonLabel(cb.Message, cb.Data), "")
		}
		logf("btn: %s", cb.Data)
		cbMsg = cb.Message.MessageID
		toast(cb.ID, onButton(cb.Message.Chat.ID, data))
		cbMsg = 0
	case u.EditedMessage != nil:
		m := u.EditedMessage
		owner := m.Chat.ID
		if !fromOwner(m) {
			return
		}
		jobsMu.Lock()
		_, had := srcJobs[srcKey{owner, m.MessageID}]
		jobsMu.Unlock()
		if had {
			if cmd := runLangs[srcKey{owner, m.MessageID}]; cmd != "" && !strings.HasPrefix(strings.TrimSpace(m.Text), "/") {
				handle(owner, m.MessageID, cmd+" "+m.Text, nil)
			} else if cmd := askReplyCmd(m); cmd != "" && !strings.HasPrefix(strings.TrimSpace(m.Text), "/") {
				handle(owner, m.MessageID, cmd+" "+m.Text, nil)
			} else if _, _, code := extractCode(m.Text, m.Entities); !code && !strings.HasPrefix(strings.TrimSpace(m.Text), "/") {
				runOffer(owner, m.MessageID, m.Text)
			} else {
				handle(owner, m.MessageID, m.Text, m.Entities)
			}
		}
	case u.Message != nil && u.Message.PinnedMessage != nil && u.Message.Chat.ID == owner:
		delMsg(owner, u.Message.MessageID)
	case u.Message != nil:
		m := u.Message
		if inviteTry(m) {
			return
		}
		if !fromOwner(m) {
			if m.From != nil && m.Chat.ID == m.From.ID && pcGuestHint(m.Chat.ID, m.From.ID) {
				return
			}
			logf("message from a foreign chat_id=%d", m.Chat.ID)
			return
		}
		owner := m.Chat.ID
		noteTop(owner, m.MessageID)
		t := strings.TrimSpace(m.Text)
		if f := incomingFile(m); f != nil {
			if !allowedFile(authUser, m.Caption) {
				auditf(authUser, "file "+m.Caption, "⛔ no permission")
				post(owner, roleDeniedText, "")
				return
			}
			if strings.HasPrefix(strings.TrimSpace(m.Caption), "/update") {
				ff := *f
				safeGo(func() { selfUpdate(owner, ff) })
				return
			}
			if strings.HasPrefix(strings.TrimSpace(m.Caption), "/reg") {
				ff, r := *f, rgRole()
				safeGo(func() { rgImportFile(owner, ff, r) })
				return
			}
			if strings.HasPrefix(strings.TrimSpace(m.Caption), "/import") {
				ff := *f
				safeGo(func() { importFile(owner, ff) })
				return
			}
			if strings.HasPrefix(strings.TrimSpace(m.Caption), "/bundle") {
				ff := *f
				safeGo(func() { bnImportFile(owner, ff) })
				return
			}
			if c := strings.TrimSpace(m.Caption); strings.HasPrefix(c, "/restore") {
				fuHintDrop(owner)
				delMsg(owner, m.MessageID)
				ff, pass := *f, strings.TrimSpace(strings.TrimPrefix(c, "/restore"))
				safeGo(func() { bkRestoreFile(owner, ff, pass) })
				return
			}
			restoring := bkWaitFile[owner]
			importing := sxWaitFile[owner]
			delete(bkWaitFile, owner)
			delete(sxWaitFile, owner)
			fuHintDrop(owner)
			if importing && strings.HasSuffix(strings.ToLower(f.name), ".json") && roleOf(authUser) == roleOwner {
				ff := *f
				safeGo(func() { importFile(owner, ff) })
				return
			}
			if restoring && strings.HasSuffix(strings.ToLower(f.name), ".rtbak") && roleOf(authUser) == roleOwner {
				ff := *f
				safeGo(func() { bkRestoreFile(owner, ff, "") })
				return
			}
			if m.Voice != nil || m.Audio != nil || plIsAudio(f.name) {
				kind := map[bool]string{true: "voice", false: "audio"}[m.Voice != nil]
				dur := 0
				if m.Voice != nil {
					dur = m.Voice.Duration
				} else if m.Audio != nil {
					dur = m.Audio.Duration
				}
				playerOffer(owner, f.fileID, f.name, f.size, kind, dur)
				return
			}
			if len(m.Photo) > 0 {
				photoOffer(owner, f.fileID, f.name, f.size)
				return
			}
			ff, dir := *f, cwd
			n := safeFileName(ff.name)
			if m := trPartRe.FindStringSubmatch(n); strings.HasSuffix(n, ".manifest.json") || (m != nil && m[2] != "000") {
				safeGo(func() { saveIncoming(owner, ff, dir) })
				return
			}
			fileOffer(owner, ff, dir)
			return
		}
		if t == "" {
			return
		}
		if m.Date > 0 && time.Since(time.Unix(m.Date, 0)) > 2*time.Minute && termSessAttached(owner) {
			post(owner, "⏳ This message arrived late, so it was not sent to the terminal. Send it again if needed.", "")
			return
		}
		if termSessIntercept(owner, m.Text) {
			return
		}
		if cmd := askReplyCmd(m); cmd != "" && !strings.HasPrefix(t, "/") {
			if a := askings[owner]; a != nil {
				askDel(owner, a.msg)
			}
			delete(askings, owner)
			runLangSet(srcKey{owner, m.MessageID}, cmd)
			recordCmd(owner, cmd+" "+m.Text, cmd+" "+m.Text, nil)
			if !lateAsk(owner, m, cmd+" "+m.Text, nil) {
				handle(owner, m.MessageID, cmd+" "+m.Text, nil)
			}
			return
		}
		if askConsumeReply(owner, m.Text, m.ReplyTo, m.MessageID) || builderText(owner, m.Text) {
			return
		}
		if r := m.ReplyTo; r != nil && r.From != nil && r.From.IsBot && strings.HasPrefix(r.Text, "✏️") && !strings.HasPrefix(t, "/") {
			post(owner, "⌛ This question is no longer valid, so the answer was not applied. Start the action again.", "")
			return
		}
		if _, key := replyKeys[t]; !key && !strings.HasPrefix(t, "/") {
			if _, _, code := extractCode(m.Text, m.Entities); !code {
				runOffer(owner, m.MessageID, m.Text)
				return
			}
		}
		recordCmd(owner, t, m.Text, m.Entities)
		if !lateAsk(owner, m, m.Text, m.Entities) {
			handle(owner, m.MessageID, m.Text, m.Entities)
		}
	}
}

func recordCmd(chat int64, t, text string, ents []Entity) {
	logf("cmd: %.200s", t)
	if strings.HasPrefix(t, "/again") || strings.HasPrefix(t, "/history") {
		return
	}
	h := text
	if lang, code, ok := extractCode(text, ents); ok && !strings.HasPrefix(t, "/") {
		h = "```" + lang + "\n" + code + "\n```"
	}
	l := append(history[chat], h)
	if len(l) > 30 {
		l = l[len(l)-30:]
	}
	history[chat] = l
}

var replyKeys = map[string]string{"🏠 Menu": "/menu", "💻 Command": "/term", "🖥 My PCs": "/pcs", "📸 Screenshot": "/screen", "📊 Status": "/status", "🪟 Windows": "/win",
	"🏠 Меню": "/menu", "💻 Команда": "/term", "🖥 Мои ПК": "/pcs", "📸 Скрин": "/screen", "📊 Статус": "/status", "🪟 Окна": "/win"}

var replyPC = func() string {
	if pcCount() > 1 {
		return "🖥 My PCs"
	}
	return ""
}

func replyMarkup() string {
	if !settingBool("ui.reply_keyboard") {
		return `{"remove_keyboard":true}`
	}
	kb := [][]map[string]string{{{"text": "💻 Command"}, {"text": "🏠 Menu"}}}
	if l := replyPC(); l != "" {
		kb = append(kb, []map[string]string{{"text": l}})
	}
	b, _ := json.Marshal(map[string]any{"keyboard": kb, "resize_keyboard": true, "is_persistent": true,
		"input_field_placeholder": "command, code or /help"})
	return string(b)
}

func handle(chatID, srcMsg int64, text string, ents []Entity) {
	if depth.Add(1) > 3 {
		depth.Add(-1)
		post(chatID, "⛔ commands are nested too deeply", "")
		return
	}
	defer depth.Add(-1)
	t := strings.TrimSpace(text)
	if c, ok := replyKeys[t]; ok {
		t = c
	}
	if inStepCmd {
		if err := commandStepAllowed(t); err != nil {
			post(chatID, "⛔ "+esc(err.Error()), "")
			return
		}
	}
	cmd, arg, _ := strings.Cut(t, " ")
	if i := strings.IndexByte(cmd, '@'); i > 0 {
		cmd = cmd[:i]
	}
	arg = strings.TrimSpace(arg)
	if !allowedArg(actor, cmd, arg) {
		auditf(actor, cmd, "⛔ no permission")
		post(chatID, roleDeniedText, "")
		return
	}
	if auditCmdWorth(actor, cmd) {
		auditf(actor, cmd, "")
	}

	if l, ok := codeCmds[cmd]; ok {
		code := arg
		if _, c, ok := extractCode(arg, nil); ok {
			code = c
		} else if _, c, ok := extractCode(text, ents); ok {
			code = c
		}
		if strings.TrimSpace(code) == "" {
			post(chatID, "send the code after the command or as a block:\n<pre>"+esc(cmd)+"\n```\ncode\n```</pre>", "")
			return
		}
		startRun(chatID, srcMsg, l, code, "")
		return
	}
	if h, ok := commands[cmd]; ok {
		h(chatID, arg)
		return
	}
	if lang, code, ok := extractCode(text, ents); ok && !strings.HasPrefix(cmd, "/") {
		startRun(chatID, srcMsg, lang, code, "")
		return
	}
	if strings.HasPrefix(cmd, "/") {
		post(chatID, "unknown command "+esc(cmd)+" — /help", "")
		return
	}
	if low := strings.ToLower(t); low == "cd" || strings.HasPrefix(low, "cd ") || strings.HasPrefix(low, "cd/") || strings.HasPrefix(low, `cd\`) {
		p := strings.TrimSpace(t[2:])
		if l := strings.ToLower(p); l == "/d" || strings.HasPrefix(l, "/d ") {
			p = strings.TrimSpace(p[2:])
		}
		if p == "" {
			post(chatID, "<code>"+esc(cwd)+"</code>", "")
			return
		}
		if err := chdir(p); err != nil {
			post(chatID, esc(err.Error()), "")
		} else {
			post(chatID, "📂 <code>"+esc(cwd)+"</code>", "")
		}
		return
	}
	startRun(chatID, srcMsg, "shell", text, "")
}

func chdir(p string) error {
	target := resolvePath(strings.Trim(p, `"`))
	if fi, err := os.Stat(target); err != nil || !fi.IsDir() {
		return fmt.Errorf("not a folder: %s", target)
	}
	cwd = filepath.Clean(target)
	browseEntries = nil
	return nil
}

var codeCmds = map[string]string{"/py": "py", "/pwsh": "ps", "/ps1": "ps", "/cmd": "cmd", "/js": "js", "/go": "go", "/sh": "sh", "/run": "shell"}

type handler func(chatID int64, arg string)

func reply(f func(string) string) handler {
	return func(cid int64, arg string) { sendText(cid, f(arg)) }
}

var commands map[string]handler

func panelCmd(screen string) handler {
	return func(cid int64, a string) {
		if !allowedButton(actor, "p:"+screen) {
			post(cid, roleDeniedText, "")
			return
		}
		resetPanel(cid)
		showPanel(cid, screen)
	}
}

func cmdsPanels() map[string]handler {
	panel := panelCmd
	return map[string]handler{
		"/start": func(cid int64, a string) {
			post(cid, "⌨️ RemoTool is ready", replyMarkup())
			panel("home")(cid, a)
		},
		"/menu":           panel("home"),
		"/term":           panel("term"),
		"/bundles":        panel("bn"),
		"/updates":        panel("wu"),
		"/pcs":            panel("pcs"),
		"/dev":            panel("dev"),
		"/alerts":         panel("alerts"),
		"/status":         panel("status"),
		"/info":           panel("info"),
		"/report":         panel("report"),
		"/help":           panel("g"),
		"/tk":             panel("tk"),
		"/sys":            panel("sy"),
		"/autostart_menu": panel("as"),
		"/jobs":           panel("jobs"),
		"/settings":       panel("settings"),
		"/build":          func(cid int64, a string) { resetPanel(cid); showPanel(cid, "builder") },
		"/uninstall":      panel("uninst"),
		"/power":          panel("power"),
		"/input":          panel("in"),
	}
}

func cmdsControl() map[string]handler {
	panel := panelCmd
	return map[string]handler{
		"/app": func(cid int64, a string) {
			if a == "" {
				panel("ap")(cid, a)
				return
			}
			appLaunchByName(cid, a)
		},
		"/apps": func(cid int64, a string) {
			if a == "" {
				panel("ap")(cid, a)
				return
			}
			safeGo(func() { sendText(cid, installedApps(a)) })
		},
		"/media": func(cid int64, a string) { mediaCmd(cid, a) },
		"/macro": func(cid int64, a string) {
			if a == "" {
				panel("in:mc")(cid, a)
				return
			}
			safeGo(func() { macroRun(cid, a) })
		},
		"/win": func(cid int64, a string) {
			if a == "" || a == "list" {
				panel("win")(cid, a)
				return
			}
			if t := wmRun(cid, a); t != "" {
				sendText(cid, t)
			}
		},
		"/screen": func(cid int64, a string) {
			if n, err := strconv.Atoi(a); err == nil {
				safeGo(func() { shotWindow(cid, n) })
			} else {
				scrShotRequest(cid)
			}
		},
		"/clip": func(cid int64, a string) {
			if a == "img" {
				safeGo(func() { clipImageCmd(cid) })
				return
			}
			if a == "" {
				panel("clip")(cid, a)
			} else {
				sendText(cid, sysClip(a))
			}
		},
		"/vol":      reply(sysVol),
		"/type":     reply(sysType),
		"/key":      reply(sysKey),
		"/mouse":    reply(sysMouse),
		"/monitor":  reply(sysMonitor),
		"/say":      reply(sysSay),
		"/notify":   reply(sysNotify),
		"/lock":     reply(func(string) string { return sysPower("lock") }),
		"/sleep":    reply(func(string) string { return sysPower("sleep") }),
		"/shutdown": func(cid int64, a string) { powerConfirm(cid, "shutdown", a) },
		"/reboot":   func(cid int64, a string) { powerConfirm(cid, "reboot", a) },
		"/abort":    reply(func(string) string { return abortPower() }),
		"/open": func(cid int64, a string) {
			if _, err := apCleanURL(a); err == nil {
				appOpenURL(cid, a)
				return
			}
			sendText(cid, sysOpen(a))
		},
		"/rec":    func(cid int64, a string) { safeGo(func() { recordScreen(cid, a) }) },
		"/cam":    func(cid int64, a string) { safeGo(func() { camShot(cid) }) },
		"/findpc": func(cid int64, a string) { n, _ := strconv.Atoi(a); post(cid, esc(findPC(min(n, 120))), "") },
		"/plan":   reply(powerPlanCmd),
		"/keep":   reply(watchdogCmd),
		"/admin": func(cid int64, a string) {
			if a != "on" && a != "off" {
				post(cid, "admin mode: /admin on or /admin off", "")
				return
			}
			adminSet(cid, a == "on")
		},
	}
}

func cmdsProcs() map[string]handler {
	panel := panelCmd
	return map[string]handler{
		"/ps": func(cid int64, a string) {
			if a == "" {
				panel("pr")(cid, a)
			} else if a == "cpu" {
				safeGo(func() { sendText(cid, topCPUText(15)) })
			} else {
				sendText(cid, sysPS(a))
			}
		},
		"/kill": func(cid int64, a string) { killAsk(cid, a) },
		"/perf": func(cid int64, a string) {
			if f := strings.Fields(a); len(f) > 0 && f[0] == "cpu" {
				n := 10
				if len(f) > 1 {
					n, _ = strconv.Atoi(f[1])
				}
				safeGo(func() { cpuProfile(cid, n) })
				return
			}
			sendText(cid, perfText())
		},
		"/stop": func(cid int64, a string) {
			n := 0
			for _, j := range runningJobs() {
				mine := j.chatID == cid || roleOf(cid) == roleOwner
				if mine && (a == "" || a == strconv.Itoa(j.id)) {
					stopJob(j)
					n++
				}
			}
			post(cid, fmt.Sprintf("runs stopped: %d", n), "")
		},
		"/health": func(cid int64, a string) { safeGo(func() { sendText(cid, healthReport()) }) },
		"/wifi":   func(cid int64, a string) { safeGo(func() { sendText(cid, wifiInfo()) }) },
		"/conns":  func(cid int64, a string) { safeGo(func() { sendText(cid, netConns(a)) }) },
		"/graph":  func(cid int64, a string) { graphCmd(cid, a) },
		"/usage": func(cid int64, a string) {
			d, err := strconv.Atoi(a)
			if err != nil || d <= 0 {
				d = 7
			}
			sendText(cid, usageReport(min(d, 35)))
		},
		"/log": func(cid int64, a string) {
			n, _ := strconv.Atoi(a)
			if n <= 0 {
				n = 40
			}
			sendText(cid, lastLog(n))
		},
	}
}

func cmdsFiles() map[string]handler {
	return map[string]handler{
		"/ls":    func(cid int64, a string) { resetPanel(cid); openFiles(cid, a) },
		"/cd":    func(cid int64, a string) { resetPanel(cid); openFiles(cid, a) },
		"/get":   func(cid int64, a string) { getFile(cid, a) },
		"/find":  func(cid int64, a string) { dir := cwd; safeGo(func() { sendText(cid, featFind(dir, a)) }) },
		"/mkdir": reply(featMkdir),
		"/mv":    func(cid int64, a string) { mvCmd(cid, a, false) },
		"/cp":    func(cid int64, a string) { mvCmd(cid, a, true) },
		"/hash":  func(cid int64, a string) { p := resolvePath(a); safeGo(func() { sendText(cid, featHash(p)) }) },
		"/cat":   reply(featCat),
		"/zip": func(cid int64, a string) {
			if a == "" {
				post(cid, "specify what to pack: /zip path", "")
				return
			}
			p := resolvePath(a)
			safeGo(func() { zipAndSend(cid, p) })
		},
		"/rm": func(cid int64, a string) {
			if a == "" {
				post(cid, "specify what to delete: /rm path", "")
				return
			}
			p := resolvePath(a)
			askConfirm(cid, "move \""+p+"\" to the Recycle Bin?", func() { safeGo(func() { sendText(cid, featRm(p)) }) })
		},
		"/join": func(cid int64, a string) {
			if a == "" {
				post(cid, "specify the file name: /join video.mp4 (parts video.mp4.001, .002… must already be sent)", "")
				return
			}
			dir := cwd
			safeGo(func() { joinParts(cid, a, dir) })
		},
		"/export": func(cid int64, a string) { exportAll(cid) },
		"/import": func(cid int64, a string) {
			post(cid, "Send the configuration file (from /export) with the caption <code>/import</code>", "")
		},
		"/du":     func(cid int64, a string) { safeGo(func() { diskUsageUI(cid, a) }) },
		"/checks": func(cid int64, a string) { panelGo(cid, "ck") },
		"/reg":    func(cid int64, a string) { rgCmd(cid, a) },
		"/stream": func(cid int64, a string) { resetPanel(cid); showPanel(cid, "st") },
	}
}

func cmdsAuto() map[string]handler {
	return map[string]handler{
		"/at":      reply(func(a string) string { return addSched(a, false) }),
		"/every":   reply(func(a string) string { return addSched(a, true) }),
		"/unjob":   reply(delSched),
		"/watch":   reply(featWatch),
		"/alert":   func(cid int64, a string) { alertCmd(cid, a) },
		"/sc":      func(cid int64, a string) { scenarioCmd(cid, a) },
		"/actions": func(cid int64, a string) { post(cid, actionsText(), "") },
		"/do":      func(cid int64, a string) { doCmd(cid, a) },
		"/fav":     func(cid int64, a string) { favCmd(cid, a) },
		"/history": func(cid int64, a string) { sendText(cid, featHistory(cid)) },
		"/again": func(cid int64, a string) {
			if h := history[cid]; func() bool { n, err := strconv.Atoi(a); return err == nil && n >= 0 && n < len(h) }() {
				n, _ := strconv.Atoi(a)
				handle(cid, 0, h[n], nil)
			} else {
				post(cid, "a number from /history", "")
			}
		},
	}
}

func cmdsBot() map[string]handler {
	return map[string]handler{
		"/set": func(cid int64, a string) {
			k, v, ok := strings.Cut(strings.TrimSpace(a), " ")
			if !ok || strings.TrimSpace(v) == "" {
				if s := findSetting(k); s != nil {
					post(cid, "<b>"+esc(s.Title)+"</b>: "+esc(showSetting(s))+"\n"+esc(s.Help), "")
				} else {
					resetPanel(cid)
					showPanel(cid, "params")
				}
				return
			}
			if k == "admin.mode" {
				adminSet(cid, strings.EqualFold(strings.TrimSpace(v), "on") || strings.TrimSpace(v) == "true")
				return
			}
			if res, err := setSetting(k, v); err != nil {
				post(cid, "⚠️ "+esc(err.Error()), "")
			} else {
				post(cid, "✅ "+esc(res), "")
			}
		},
		"/ping": func(cid int64, a string) { post(cid, "pong, version "+esc(version), "") },
		"/version": func(cid int64, a string) {
			post(cid, "RemoTool "+esc(version)+"\nGo "+strings.TrimPrefix(runtime.Version(), "go"), "")
		},
		"/autostart": reply(autostartMode),
		"/update": func(cid int64, a string) {
			post(cid, "Send the new <b>RemoTool.exe</b> as a file with the caption <code>/update</code>", "")
		},
		"/selftest": func(cid int64, a string) { safeGo(func() { sendText(cid, selftestReport()) }) },
		"/lockdown": func(cid int64, a string) { lockdownCmd(cid, a) },
		"/audit":    func(cid int64, a string) { resetPanel(cid); showPanel(cid, "au") },
		"/safe":     func(cid int64, a string) { safeCmd(cid, a) },
	}
}

func initCommands() {
	commands = map[string]handler{}
	for _, part := range []map[string]handler{cmdsPanels(), cmdsControl(), cmdsProcs(), cmdsFiles(), cmdsAuto(), cmdsBot()} {
		for k, h := range part {
			commands[k] = h
		}
	}
}

type confirm struct {
	f, no     func()
	t         time.Time
	chat, msg int64
	q         string
}

func askConfirm(chatID int64, question string, action func()) {
	askConfirmOr(chatID, question, action, nil)
}

func confirmDropChat(chatID int64) {
	for k, c := range pending {
		if c.chat == chatID {
			no := c.no
			confirmClose(k, "")
			if no != nil {
				no()
			}
		}
	}
}

func askConfirmOr(chatID int64, question string, action, no func()) string {
	confirmDropChat(chatID)
	for k, c := range pending {
		if time.Since(c.t) > 10*time.Minute {
			confirmClose(k, "")
		}
	}
	var rb [12]byte
	if _, err := rand.Read(rb[:]); err != nil {
		post(chatID, "⚠️ Could not create the confirmation.", "")
		return ""
	}
	tok := hex.EncodeToString(rb[:])
	p := msgParams(chatID, "⚠️ <b>Confirm:</b> "+esc(question), kbJSON([][]map[string]string{{
		btnStyle("✅ Yes", "do:"+tok, "danger"), btn("❌ No", "no:"+tok),
	}}))
	p[holdKey] = "1"
	reply := push(&outQ, "sendMessage", p, true)
	pending[tok] = confirm{action, no, time.Now(), chatID, 0, question}
	safeGo(func() {
		id := msgIDOf(<-reply)
		handMu.Lock()
		defer handMu.Unlock()
		if c, ok := pending[tok]; ok {
			c.msg = id
			pending[tok] = c
		} else if id != 0 {
			delMsg(chatID, id)
		}
	})
	return tok
}

func confirmClose(tok, text string) {
	c, ok := pending[tok]
	delete(pending, tok)
	if ok {
		panelFollow(c.chat)
	}
	if !ok || c.msg == 0 {
		return
	}
	if text == "" {
		delMsg(c.chat, c.msg)
		return
	}
	editLater(c.chat, c.msg, text, "")
}

var uninstalling atomic.Bool

func delMsg(chatID, id int64) {
	enqueue(&outQ, "deleteMessage", map[string]string{"chat_id": i64(chatID), "message_id": i64(id)}, false)
}

func onButton(chatID int64, data string) string {
	kind, rest, _ := strings.Cut(data, ":")
	if h := extButtons[kind]; h != nil {
		return h(chatID, rest)
	}
	switch kind {
	case "p":
		return panelNav(chatID, rest)
	case "fa":
		return fileAction(chatID, rest)
	case "do":
		c, ok := pending[rest]
		if ok && c.chat != chatID {
			return "this confirmation is not for you"
		}
		if !ok || time.Since(c.t) >= 10*time.Minute {
			confirmClose(rest, "")
			return "confirmation expired"
		}
		confirmClose(rest, "✅ "+esc(c.q))
		auditf(authUser, "confirmed: "+c.q, "ok")
		c.f()
		return "done"
	case "no":
		if c, ok := pending[rest]; ok && c.chat != chatID {
			return "this confirmation is not for you"
		}
		if c, ok := pending[rest]; ok && c.no != nil {
			c.no()
		}
		confirmClose(rest, "")
		return "cancelled"
	case "tr":
		act, id, _ := strings.Cut(rest, ":")
		n, _ := strconv.Atoi(id)
		return transferAction(chatID, act, n)
	case "sc":
		return scenarioButton(chatID, data)
	case "b":
		return builderButton(chatID, rest)
	case "al":
		return alertButton(chatID, data)
	case "x":
		act, id, _ := strings.Cut(rest, ":")
		n, _ := strconv.Atoi(id)
		return jobAction(chatID, act, n)
	case "rf":
		if p, ok := runFiles[rest]; ok {
			l := langExt[strings.ToLower(filepath.Ext(p))]
			startRun(chatID, 0, l, "", p)
			return "starting"
		}
		return "file is outdated"
	case "a":
		return quickAction(chatID, rest)
	}
	return ""
}

func quickAction(chatID int64, a string) string {
	verb, arg, _ := strings.Cut(a, ":")
	var res string
	switch verb {
	case "screen":
		return scrShotRequest(chatID)
	case "media":
		res = sysMedia(arg)
	case "vol":
		if arg == "ask" {
			askText(chatID, "Volume from 0 to 100? For example <code>35</code>", "35", func(c int64, t string) {
				n, ok := volExact(t)
				if !ok {
					askRetry(c, "❌ Send a whole number from 0 to 100.")
					return
				}
				post(c, esc(sysVol(strconv.Itoa(n))), "")
				showPanel(c, "media")
			})
			return ""
		}
		res = sysVol(arg)
	case "key":
		res = sysKey(arg)
	case "unjob":
		res = delSched(arg)
		if strings.HasPrefix(panelScreen, "ax") {
			panelNav(chatID, "back")
		} else {
			showPanel(chatID, "jobs")
		}
	case "stop":
		n, _ := strconv.Atoi(arg)
		res = jobAction(chatID, "s", n)
		showPanel(chatID, "jobs")
	case "admin":
		on := arg == "on"
		q := "turn admin mode off? RemoTool restarts without administrator rights and writes when it is back."
		if on {
			q = "turn admin mode on? RemoTool restarts with administrator rights and writes when it is back.\nWindows shows \"Allow changes?\" on the PC: someone there must click Yes."
		}
		askConfirm(chatID, q, func() { adminSet(chatID, on) })
		return ""
	case "clipimg":
		safeGo(func() { clipImageCmd(chatID) })
		return "sending the image"
	case "uninst":
		askConfirm(chatID, "Uninstall RemoTool from this PC?\n\nRemoved: the program, its autostart, settings and history, and the ffmpeg it downloaded for itself. Programs and files of your own stay.\n\nIt can only be restored by installing it again.", func() {
			if !uninstalling.CompareAndSwap(false, true) {
				return
			}
			resetPanel(chatID)
			safeGo(func() {
				defer uninstalling.Store(false)
				uninstallExtras()
				msg, exit := uninstallRun(false)
				if exit {
					instRemoveSource()
				}
				send(chatID, msg, `{"remove_keyboard":true}`)
				if exit {
					pcRemoveMe.Store(true)
					pcRemoving.Store(true)
					pcPlannedExit(true)
					flushOutbox()
					stShutdown()
					os.Exit(0)
				}
			})
		})
		return ""
	case "graph":
		if i := strings.LastIndex(arg, ":"); i > 0 {
			key, span := arg[:i], parseSpan(arg[i+1:])
			safeGo(func() { sendGraph(chatID, key, span) })
			return "building the chart"
		}
	case "topcpu":
		safeGo(func() { sendText(chatID, topCPUText(15)) })
		return "calculating"
	case "health":
		safeGo(func() { sendText(chatID, healthReport()) })
		return "building the report"
	case "set":
		k, v, _ := strings.Cut(arg, ":")
		if r, err := setSetting(k, v); err != nil {
			res = err.Error()
		} else {
			res = r
			if k == "ui.reply_keyboard" {
				kb := replyMarkup()
				safeGo(func() {
					if id := send(chatID, "⌨️", kb); id != 0 {
						delMsg(chatID, id)
					}
				})
			}
		}
		if strings.HasPrefix(k, "notify.") && (strings.HasPrefix(panelScreen, "ck") || strings.HasPrefix(panelScreen, "ax") || panelScreen == "builder") {
			showPanel(chatID, panelScreen)
		} else {
			showPanel(chatID, "params")
		}
	case "sc":
		scenarioCmd(chatID, "list")
		return ""
	case "sctpl":
		scenarioCmd(chatID, "templates")
		return ""
	case "export":
		exportAll(chatID)
		return "preparing the file"
	case "fav":
		if c, ok := st.Favorites[arg]; ok {
			handle(chatID, 0, c, nil)
			return "starting " + arg
		}
		return "not found"
	}
	if panelScreen == "media" {
		showPanel(chatID, "media")
	}
	if verb == "key" || verb == "mouse" {
		screenAfterAction(chatID)
	}
	return trunc(strings.ReplaceAll(res, "\n", " "), 190)
}

func favCmd(chatID int64, a string) {
	parts := strings.SplitN(a, " ", 3)
	switch parts[0] {
	case "", "list":
		resetPanel(chatID)
		showPanel(chatID, "fav")
		return
	case "add", "del":
		if actor != 0 && roleOf(actor) != roleOwner {
			post(chatID, "⭐ Only the owner can change Favorites. You can run one with: /fav run name", "")
			return
		}
	}
	switch parts[0] {
	case "add":
		if len(parts) == 3 {
			stMut(func() { st.Favorites[parts[1]] = parts[2] })
			saveState()
			post(chatID, "⭐ added: "+esc(parts[1]), "")
			return
		}
		post(chatID, "format: /fav add name command", "")
	case "del":
		if len(parts) >= 2 {
			if _, ok := st.Favorites[parts[1]]; !ok {
				post(chatID, "⭐ No favorite named "+esc(parts[1])+". Open ⭐ Favorites to see the list.", "")
				return
			}
			stMut(func() { delete(st.Favorites, parts[1]) })
			saveState()
			post(chatID, "deleted: "+esc(parts[1]), "")
		}
	case "run":
		if len(parts) >= 2 {
			if c, ok := st.Favorites[parts[1]]; ok {
				handle(chatID, 0, c, nil)
				return
			}
		}
		post(chatID, "not found", "")
	default:
		post(chatID, "format: /fav add name command | /fav run name | /fav del name", "")
	}
}

func featHistory(chat int64) string {
	h := history[chat]
	if len(h) == 0 {
		return "history is empty"
	}
	b := &strings.Builder{}
	for i, c := range h {
		fmt.Fprintf(b, "%d: %s\n", i, trunc(c, 100))
	}
	return b.String() + "\nrepeat: /again N"
}

func cleanTemp(dir string, maxAge time.Duration) {
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && p != dir && time.Since(fi.ModTime()) > maxAge {
			os.RemoveAll(p)
			if fi.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
}

var cbMsg int64

type runOfferT struct {
	chat, msg int64
	text      string
	at        time.Time
}

var (
	runPend     = map[string]runOfferT{}
	runOfferSeq int
	runLangs    = map[srcKey]string{}
)

func runOffer(chatID, msgID int64, text string) {
	if roleOf(chatID) == roleViewer {
		post(chatID, "Viewers cannot run commands. Use the menu: /menu", "")
		return
	}
	for k, p := range runPend {
		if time.Since(p.at) > 10*time.Minute {
			delete(runPend, k)
		}
	}
	runOfferSeq++
	id := strconv.FormatInt(time.Now().Unix()%100000, 36) + "." + strconv.Itoa(runOfferSeq)
	runPend[id] = runOfferT{chatID, msgID, text, time.Now()}
	hint := "Run your message above on the PC?"
	rows := kbRows{{btn("⬛️ cmd", "ro:cmd:"+id), btn("🟦 PowerShell", "ro:pwsh:"+id)}}
	if low := strings.ToLower(strings.TrimSpace(text)); low == "cd" || strings.HasPrefix(low, "cd ") || strings.HasPrefix(low, "cd/") || strings.HasPrefix(low, `cd\`) {
		rows = append(rows, []map[string]string{btn("📁 Change the folder", "ro:cd:"+id)})
	}
	post(chatID, hint, kbJSON(append(rows, []map[string]string{btn("✖ Cancel", "ro:x:"+id)})))
}

func init() {
	extButtons["ro"] = func(chatID int64, rest string) string {
		lang, id, _ := strings.Cut(rest, ":")
		p, ok := runPend[id]
		delete(runPend, id)
		askDel(chatID, cbMsg)
		if !ok || p.chat != chatID || time.Since(p.at) > 10*time.Minute || lang == "x" {
			return "Cancelled"
		}
		if lang == "cd" {
			handle(chatID, p.msg, p.text, nil)
			return ""
		}
		cmd := "/" + lang
		if _, known := codeCmds[cmd]; !known {
			return ""
		}
		runLangSet(srcKey{chatID, p.msg}, cmd)
		recordCmd(chatID, cmd+" "+p.text, cmd+" "+p.text, nil)
		handle(chatID, p.msg, cmd+" "+p.text, nil)
		return ""
	}
}

func runLangSet(k srcKey, cmd string) {
	if len(runLangs) >= 200 {
		clear(runLangs)
	}
	runLangs[k] = cmd
}

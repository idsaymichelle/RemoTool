package main

import (
	"os"
	"strings"
	"time"
)

func adminMode() bool { return settingBool("admin.mode") }

func adminPending(elevated bool) string {
	switch m := adminMode(); {
	case m && !elevated:
		return " (switching on: RemoTool restarts with administrator rights)"
	case !m && elevated:
		return " (switching off: RemoTool restarts without administrator rights)"
	}
	return ""
}

func startedWith(flag string) bool {
	for _, a := range os.Args[1:] {
		if a == flag {
			return true
		}
	}
	return false
}

func exitBot() { exitBotThen(nil) }

func exitBotThen(start func()) {
	stStopAll("RemoTool is closing")
	termSessCleanup()
	flushData()
	pcPlannedExit(false)
	releaseInstance()
	if start != nil {
		start()
	}
	flushOutbox()
	stShutdown()
	os.Exit(0)
}

func adminStartup() {
	if isElevated() && adminMode() && autostartTaskStatus() {
		autostartTaskEnable()
	}
}

func adminSet(chatID int64, on bool) { safeGo(func() { adminSetRun(chatID, on) }) }

func adminRedraw(chatID int64) {
	handMu.Lock()
	defer handMu.Unlock()
	if panelChat == chatID && panelScreen == "settings" {
		showPanel(chatID, "settings")
	}
}

func adminSetRun(chatID int64, on bool) {
	if on == adminMode() && on == isElevated() {
		post(chatID, map[bool]string{true: "🛡 Already running with administrator rights.", false: "Admin mode is already off."}[on], "")
		return
	}
	if on {
		setSetting("admin.mode", "on")
		adminRedraw(chatID)
		if isElevated() {
			msg := "🛡 <b>Admin mode is on</b>\n\nRemoTool runs with administrator rights now."
			if autostartTaskStatus() {
				if r := autostartTaskEnable(); strings.HasPrefix(r, "✅") {
					msg += "\n\nAfter the PC restarts, RemoTool also starts with administrator rights, without prompts."
				} else {
					msg += "\n\n⚠️ The startup task could not be updated, so after a restart it may start without these rights: " + esc(r)
				}
			} else {
				msg += "\n\nThere is no startup task, so after a restart it starts without these rights until you turn Admin mode on again."
			}
			post(chatID, msg, "")
			return
		}
		post(chatID, "🛡 <b>Administrator rights</b>\n\nA Windows prompt \"Allow changes?\" appeared on the PC.\nClick <b>Yes</b> there.\n\nRemoTool restarts with administrator rights.", "")
		safeGo(func() {
			restartNoteSave(chatID, "admin-on")
			if err := relaunchAsAdmin(); err != nil {
				setSetting("admin.mode", "off")
				adminRedraw(chatID)
				statePut("restart.note", nil)
				post(chatID, "❌ "+esc(err.Error()), "")
				return
			}
			exitBot()
		})
		return
	}
	setSetting("admin.mode", "off")
	adminRedraw(chatID)
	if !isElevated() {
		post(chatID, "Admin mode is off.", "")
		return
	}
	if !autostartTaskStatus() {
		post(chatID, "Admin mode is off. Administrator rights will end the next time RemoTool starts.", "")
		return
	}
	if r := autostartTaskEnable(); !strings.HasPrefix(r, "✅") {
		if d := autostartTaskDisable(); !strings.HasPrefix(d, "✅") {
			setSetting("admin.mode", "on")
			adminRedraw(chatID)
			post(chatID, "❌ <b>Admin mode is still on</b>\n\nThe startup task could not be rewritten:\n"+esc(r), "")
			return
		}
		post(chatID, "⚠️ <b>Autostart was turned off</b>\n\nThe startup task could not be rewritten without administrator rights, so it was removed.\n\n• Turn it on again in 🛠 Settings → 🚀 Autostart.\n\n<i>"+esc(r)+"</i>", "")
	}
	post(chatID, "🔄 Admin mode is off. RemoTool restarts without administrator rights…", "")
	restartNoteSave(chatID, "admin-off")
	exitBotThen(startUnelevated)
}

type restartNote struct {
	Chat int64  `json:"c"`
	Want string `json:"w"`
	At   int64  `json:"t"`
}

func restartNoteSave(chat int64, want string) {
	handMu.Lock()
	statePut("restart.note", restartNote{chat, want, time.Now().Unix()})
	handMu.Unlock()
	saveState()
}

func restartNoteShow() bool {
	handMu.Lock()
	defer handMu.Unlock()
	var n restartNote
	if !stateGet("restart.note", &n) || n.Chat == 0 {
		return false
	}
	statePut("restart.note", nil)
	if time.Since(time.Unix(n.At, 0)) > 10*time.Minute {
		return false
	}
	el := isElevated()
	var t string
	switch {
	case n.Want == "admin-on" && el:
		t = "✅ <b>RemoTool is back</b>\n\nIt runs with administrator rights.\nAdmin mode is on."
	case n.Want == "admin-on":
		t = "⚠️ <b>RemoTool is back</b>\n\nIt runs without administrator rights: the Windows prompt was declined or not answered.\nTurn admin mode on again to retry."
	case !el:
		t = "✅ <b>RemoTool is back</b>\n\nIt runs without administrator rights.\nAdmin mode is off."
	default:
		t = "⚠️ <b>RemoTool is back</b>\n\nIt still runs with administrator rights. They end after the next restart of the PC."
	}
	post(n.Chat, t, "")
	r, have := pcMemGet()
	pcMu.Lock()
	self := pcSelf.ID
	pcMu.Unlock()
	if have && r.Active != self && r.Active != "" {
		return true
	}
	if r.LM != 0 && r.LM != panelMsg {
		delMsg(r.LC, r.LM)
	}
	resetPanel(n.Chat)
	showPanel(n.Chat, "settings")
	return true
}

func panelAdoptOnStart() {
	r, have := pcMemGet()
	pcMu.Lock()
	self := pcSelf.ID
	pcMu.Unlock()
	if !have || r.Active != self || r.LM == 0 {
		return
	}
	handMu.Lock()
	defer handMu.Unlock()
	if panelMsg == 0 && !panelPend {
		pcAdoptPanelLocked(r.LC, r.LM, "home")
	}
}

func firstRunAutostart() {
	c := cfgFromExe()
	sig := cfgAutoSig(c)
	var done bool
	var prev string
	had := stateGet("autostart.sig", &prev)
	if stateGet("autostart.init", &done) && done && (!had || prev == sig) {
		if !had {
			statePut("autostart.sig", sig)
		}
		asFolderRefresh()
		asRunRefresh()
		return
	}
	if stateNoSave.Load() {
		return
	}
	if m := cfgAutoMask(c); m != 0 || had {
		asApplyOne(m)
	}
	statePut("autostart.init", true)
	statePut("autostart.sig", sig)
}

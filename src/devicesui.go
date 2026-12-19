package main

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	dvAdminToast = "admin mode required: Settings → 🛡 Admin"
)

var dvNetOffFn = netOff
var dvRadioOffFn = radioOff

const dvRadioBack = 10

func init() {
	extScreens["dev"] = dvScreen
	extScreens["dv"] = dvScreen
	extButtons["dv"] = dvButton
}

func dvScreen(arg string) (string, kbRows) {
	kind, rest, _ := strings.Cut(arg, ":")
	switch kind {
	case "radio":
		return dvRadioScreen()
	case "net":
		return dvNetScreen()
	case "guide":
		return "<b>📖 How to restore the internet</b>\n\n" + esc(netRestoreGuide()), kbRows{nav("dv:guide")}
	case "help":
		return "<b>ℹ️ How to use</b>\n\n" + dmHelpText, kbRows{nav("dv:help")}
	case "dm":
		return dmClassesScreen()
	case "l":
		cls, pg, _ := strings.Cut(rest, ":")
		page, _ := strconv.Atoi(pg)
		return dmListScreen(dmClassFromKey(cls), page)
	case "pr":
		page, _ := strconv.Atoi(rest)
		return dmProblemsScreen(page)
	case "s":
		page, _ := strconv.Atoi(rest)
		return dmSearchScreen(page)
	case "x":
		i, h, _ := strings.Cut(rest, ":")
		return dmCardScreen(i, h)
	}
	return dvMainScreen()
}

func dvStatusLine(s string, idx int) string {
	if strings.Contains(s, dvOnlyWin) || strings.HasPrefix(s, "❌") {
		return ""
	}
	ls := strings.Split(strings.TrimSpace(s), "\n")
	if idx >= len(ls) {
		idx = len(ls) - 1
	}
	return strings.TrimSpace(ls[idx])
}

func dvMainScreen() (string, kbRows) {
	devs, loaded := dmCached(dvWarmDone)
	probs := len(dmProblems(devs))
	text := "<b>🔌 Devices</b>\n\n" +
		"The PC's devices, as in Windows Device Manager.\n\n" +
		"• 📡 Network & radio: quick switches for Wi-Fi, Bluetooth, microphone, camera and internet.\n" +
		"• 🧩 Device Manager: all devices by type. A card shows the driver and the \"Turn off\" and \"Restart\" buttons.\n" +
		"• ⚠️ Problems: devices Windows reports, with an explanation.\n" +
		"• 🔍 Search: find a device by name.\n" +
		"• ℹ️ Details: step-by-step instructions."
	probBtn := fmt.Sprintf("⚠️ Problems (%d)", probs)
	switch {
	case !loaded:
		text += "\n\n<i>Reading the device list...</i>"
		probBtn = "⚠️ Problems"
	case probs == 0:
		text += "\n\nNo problems found ✅"
	}
	return text, kbRows{
		{btn("📡 Network & radio", "p:dv:radio")},
		{btn("🧩 Device Manager", "p:dv:dm")},
		{btn(probBtn, "p:dv:pr:0")},
		{btn("🔍 Search", "dv:find")},
		{btn("🔄 Refresh list", "dv:rf")},
		{btn("ℹ️ Details", "p:dv:help")},
		nav("dev"),
	}
}

func dvRadioScreen() (string, kbRows) {
	var b strings.Builder
	b.WriteString("<b>📡 Network & radio</b>\n")
	var st []string
	for _, l := range []string{
		dvStatusLine(wifiRadio("status"), 1),
		dvStatusLine(micMute("status"), 0),
		dvStatusLine(privacyToggle("camera", "status"), 0),
	} {
		if l != "" {
			st = append(st, esc(l))
		}
	}
	if len(st) > 0 {
		b.WriteString("\n<b>Status</b>\n" + strings.Join(st, "\n") + "\n")
	}
	b.WriteString("\n<b>How it works</b>\n• Tap a button once to turn it on, tap it again to turn it off.")
	b.WriteString("\n• \"Internet\" turns the network off for a set time and turns it back on by itself.")
	bt := "🦷 Bluetooth"
	if !dvElevated() {
		bt = "🔒 Bluetooth"
	}
	return b.String(), kbRows{
		{btn("🎤 Microphone", "dv:mic"), btn("📷 Camera", "dv:cam")},
		{btn("📶 Wi-Fi", "dv:wifi"), btn("✈️ Airplane", "dv:air"), btn(bt, "dv:bt")},
		{btn("🌐 Internet", "p:dv:net")},
		nav("dv:radio"),
	}
}

func dvNetScreen() (string, kbRows) {
	var b strings.Builder
	b.WriteString("<b>🌐 Internet</b>\n")
	b.WriteString("\n<b>What is turned off</b>\n• Without administrator rights: only the Wi-Fi radio.\n• With administrator rights: all physical adapters, including the cable one.")
	if !dvElevated() {
		b.WriteString("\n• No rights right now: the cable connection will stay.")
	}
	b.WriteString("\n\n⚠️ <b>Important</b>\n• Without the internet the bot receives no messages.\n• A chosen time brings the internet back by itself.\n• \"Forever\" can be undone only manually at the PC.")
	b.WriteString("\n\n📖 \"Guide\" explains how to restore the network manually.")
	t := func(l string, m int) map[string]string { return btn(l, fmt.Sprintf("dv:off:%d", m)) }
	return b.String(), kbRows{
		{t("5 min", 5), t("15 min", 15), t("30 min", 30)},
		{t("1 hour", 60), btn("✏️ Custom", "dv:offown"), btnStyle("⛔ Forever", "dv:offinf", "danger")},
		{btn("✅ Turn on", "dv:on"), btn("📖 Guide", "p:dv:guide")},
		nav("dv:net"),
	}
}

const dmHelpText = `<b>What this is</b>
The same device list as in Windows Device Manager, but in Telegram.

<b>How to find a device</b>
• 🧩 Device Manager, then choose a type (Sound, Network, Disk drives...). The number next to it is how many devices it has.
• Tap a device in the list to open its card.
• Or tap 🔍 Search and type part of the name, for example "realtek".

<b>What the icons mean</b>
• ✅ working
• ⛔ turned off
• ⚠️ problem
• 👻 hidden (not present now, Windows just remembers it)

Hidden devices are not shown by default. The "👁 Hidden" button shows them.

<b>What the card shows</b>
Name, type, state in words, driver (vendor, version, date) and the device ID. If there is a problem, the code and what to try are shown.

<b>Buttons on the card</b>
• ⛔ Turn off or ✅ Turn on: the device stops working (or starts). After a PC restart it comes back by itself.
• 🔁 Restart: turn off and immediately on again; this often fixes a stuck device.
• 📋 Copy ID: sends the ID as a separate message; tap it to copy.
• The bot always asks for confirmation before each action.

<b>Administrator rights</b>
Needed to turn devices on and off: Settings → 🛡 Admin. Without them you can only view.

<b>Protection</b>
The bot will not turn off: the only network adapter, the last keyboard or mouse, and system devices (processor, disks, controllers).

🔄 Refresh list queries Windows again: tap it after connecting a device or installing a driver.`

func dmNeedList() string {
	return "\n\nThe list is empty: devices are available on Windows only, or they could not be read."
}

func dmAdminLine() string {
	if dvElevated() {
		return ""
	}
	return "\n\n🔒 Turning devices on and off requires administrator rights (Settings → 🛡 Admin). You can still view them."
}

func dmDevRows(devs []dmDev) kbRows {
	var rows kbRows
	for _, d := range devs {
		i := dmIndexOf(d.ID)
		if i < 0 {
			continue
		}
		rows = append(rows, []map[string]string{btn(dmMark(d)+" "+trunc(d.Name, 28), fmt.Sprintf("p:dv:x:%d:%s", i, dmHash(d.ID)))})
	}
	return rows
}

func dmReading(title string, back kbRows) (string, kbRows) {
	return title + "\n\n<i>Reading the device list...</i>", back
}

func dmClassesScreen() (string, kbRows) {
	hid := dmHidden()
	devs, ok := dmCached(dvWarmDone)
	if !ok {
		return dmReading("<b>🧩 Device Manager</b>", kbRows{nav("dv:dm")})
	}
	all := dmVisible(devs, hid)
	classes := dmClasses(all)
	var b strings.Builder
	b.WriteString("<b>🧩 Device Manager</b>\n")
	if len(classes) == 0 {
		b.WriteString(dmNeedList())
	} else {
		b.WriteString("\nChoose a device type.\n\n• The number is how many devices there are.\n• ⚠️ shows how many of them have problems.\n\n")
		for _, c := range classes {
			p := ""
			if c.Prob > 0 {
				p = fmt.Sprintf(" ⚠️%d", c.Prob)
			}
			fmt.Fprintf(&b, "• %s — %d%s\n", esc(c.Title), c.Count, p)
		}
	}
	if hid {
		b.WriteString("\n👻 Hidden devices are shown.")
	}
	var rows kbRows
	var row []map[string]string
	for _, c := range classes {
		n := strconv.Itoa(c.Count)
		row = append(row, btn(trunc(c.Title, 11-len(n))+" "+n, "p:dv:l:"+dmClassKey(c.Class)+":0"))
		if len(row) == 2 {
			rows, row = append(rows, row), nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	hl := "👁 Hidden"
	if hid {
		hl = "✓ Hidden"
	}
	rows = append(rows, []map[string]string{btn(hl, "dv:hid")})
	return b.String(), append(rows, nav("dv:dm"))
}

func dmListScreen(class string, page int) (string, kbRows) {
	all, ok := dmCached(dvWarmDone)
	if !ok {
		return dmReading("<b>🧩 "+esc(dmClassTitle(class))+"</b>", kbRows{nav("dv:l:" + dmClassKey(class) + ":0")})
	}
	devs := dmInClass(dmVisible(all, dmHidden()), class)
	var b strings.Builder
	b.WriteString("<b>🧩 " + esc(dmClassTitle(class)) + "</b>\n")
	from, to, pages, pg := dmPage(len(devs), page)
	if len(devs) == 0 {
		return b.String() + "\nNo devices found.", kbRows{nav("dv:l:" + dmClassKey(class) + ":0")}
	}
	b.WriteString("\nTap a device to open its card.\n\n• ✅ working\n• ⛔ off\n• ⚠️ problem\n• 👻 hidden")
	if pages > 1 {
		fmt.Fprintf(&b, "\n\nPage %d of %d (%d in total).", pg+1, pages, len(devs))
	}
	rows := dmDevRows(devs[from:to])
	if p := pagerRow("dv:pg:l:"+dmClassKey(class), pg, pages); p != nil {
		rows = append(rows, p)
	}
	return b.String(), append(rows, nav(fmt.Sprintf("dv:l:%s:%d", dmClassKey(class), pg)))
}

func dmProblemsScreen(page int) (string, kbRows) {
	all, ok := dmCached(dvWarmDone)
	if !ok {
		return dmReading("<b>⚠️ Problems</b>", kbRows{nav("dv:pr:0")})
	}
	devs := dmProblems(all)
	var b strings.Builder
	b.WriteString("<b>⚠️ Problems</b>\n")
	if len(devs) == 0 {
		return b.String() + "\nWindows reports no problems with any device ✅\n\nIf something does not work but this list is empty, tap \"🔄\" (refresh the list).", kbRows{nav("dv:pr:0")}
	}
	from, to, pages, pg := dmPage(len(devs), page)
	b.WriteString("\nWindows reports problems with these devices. Tap a device to see details and buttons.\n")
	for _, d := range devs[from:to] {
		w, h := dmProblemInfo(d.Problem)
		fmt.Fprintf(&b, "\n⚠️ <b>%s</b>\n• Code %d: %s\n• Try: %s\n", esc(trunc(d.Name, 50)), d.Problem, esc(w), esc(h))
	}
	if pages > 1 {
		fmt.Fprintf(&b, "\nPage %d of %d.", pg+1, pages)
	}
	rows := dmDevRows(devs[from:to])
	if p := pagerRow("dv:pg:pr", pg, pages); p != nil {
		rows = append(rows, p)
	}
	return b.String(), append(rows, nav(fmt.Sprintf("dv:pr:%d", pg)))
}

func dmSearchScreen(page int) (string, kbRows) {
	dm.mu.Lock()
	q := dm.query
	dm.mu.Unlock()
	all, ok := dmCached(dvWarmDone)
	if !ok {
		return dmReading("<b>🔍 Search: "+esc(trunc(q, 30))+"</b>", kbRows{nav("dv:s:0")})
	}
	devs := dmSearch(dmVisible(all, dmHidden()), q)
	var b strings.Builder
	b.WriteString("<b>🔍 Search: " + esc(trunc(q, 30)) + "</b>\n")
	if len(devs) == 0 {
		return b.String() + "\nNothing found.\n\nThe search looks at the name, type, vendor and ID.\nHidden devices are searched if you turn on \"👁 Hidden\" in Device Manager.", kbRows{{btn("🔍 Search again", "dv:find")}, nav("dv:s:0")}
	}
	from, to, pages, pg := dmPage(len(devs), page)
	fmt.Fprintf(&b, "\nFound: %d. Tap a device.", len(devs))
	if pages > 1 {
		fmt.Fprintf(&b, "\nPage %d of %d.", pg+1, pages)
	}
	rows := dmDevRows(devs[from:to])
	if p := pagerRow("dv:pg:s", pg, pages); p != nil {
		rows = append(rows, p)
	}
	rows = append(rows, []map[string]string{btn("🔍 Search again", "dv:find")})
	return b.String(), append(rows, nav(fmt.Sprintf("dv:s:%d", pg)))
}

func dmCardScreen(idx, hash string) (string, kbRows) {
	i, err := strconv.Atoi(idx)
	d, ok := dmFind(i, hash)
	if err != nil || !ok {
		return "<b>🧩 Device</b>\n\nThe list has changed. Open the device again from Device Manager.", kbRows{{btn("🧩 Device Manager", "p:dv:dm")}, nav("dv:dm")}
	}
	st, hint := dmStatus(d)
	var b strings.Builder
	fmt.Fprintf(&b, "<b>🧩 %s</b>\n\nType: %s\nState: %s %s", esc(trunc(d.Name, 80)), esc(dmClassTitle(d.Class)), dmMark(d), esc(st))
	if hint != "" {
		b.WriteString("\nWhat to try: " + esc(hint) + ".")
	}
	b.WriteString("\n\n<b>Driver</b>\nVendor: " + esc(orDash(d.Provider)) + "\nVersion: " + esc(orDash(d.Version)) + "\nDate: " + esc(orDash(d.Date)))
	b.WriteString("\n\n<b>Device ID</b>\n<code>" + esc(dmShortID(d.ID)) + "</code>")
	b.WriteString(dmAdminLine())
	tag := fmt.Sprintf("%d:%s", i, dmHash(d.ID))
	var rows kbRows
	if d.Present {
		off, on := "⛔ Turn off", "✅ Turn on"
		if !dvElevated() {
			off, on = "🔒 Turn off", "🔒 Turn on"
		}
		if dmDisabled(d) {
			rows = append(rows, []map[string]string{btn(on, "dv:t:"+tag+":on")})
		} else {
			rows = append(rows, []map[string]string{btnStyle(off, "dv:t:"+tag+":off", "danger")})
		}
		rows = append(rows, []map[string]string{btn("🔁 Restart", "dv:rs:"+tag)})
	}
	rows = append(rows, []map[string]string{btn("📋 Copy ID", "dv:id:"+tag)})
	return b.String(), append(rows, nav("dv:x:"+tag))
}

func orDash(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func dmRefresh(rescan bool) string {
	if rescan {
		if err := dmRescanFn(); err != nil {
			logf("dmRescan: %v", err)
		}
	}
	devs := dmDevices(true)
	if len(devs) == 0 {
		return "the list is empty: " + dvOnlyWin + " or it could not be read"
	}
	v := dmVisible(devs, false)
	return fmt.Sprintf("Refreshed: %d devices, %d with problems", len(v), len(dmProblems(v)))
}

func dmButton(chatID int64, act, arg string) string {
	switch act {
	case "hid":
		dmSetHidden(!dmHidden())
		showPanel(chatID, "dv:dm")
		return ""
	case "rf":
		safeGo(func() {
			res := dmRefresh(true)
			handMu.Lock()
			defer handMu.Unlock()
			dvRefresh(chatID)
			post(chatID, esc(res), "")
		})
		return "Refreshing…"
	case "find":
		askText(chatID, "What to search for? Part of a name, for example: realtek, usb, wi-fi", "realtek", func(c int64, text string) {
			dm.mu.Lock()
			dm.query = strings.TrimSpace(text)
			dm.mu.Unlock()
			panelGo(c, "dv:s:0")
		})
		return ""
	}
	f := strings.Split(arg, ":")
	if len(f) < 2 {
		return "invalid button"
	}
	i, err := strconv.Atoi(f[0])
	d, ok := dmFind(i, f[1])
	if err != nil || !ok {
		return "the list is outdated: open the device again"
	}
	if act == "id" {
		post(chatID, "📋 Device ID. Tap it to copy:\n<code>"+esc(d.ID)+"</code>", "")
		return "ID sent below"
	}
	enable := act == "t" && len(f) == 3 && f[2] == "on"
	if !dvElevated() {
		return dvAdminToast
	}
	if !enable {
		if why := dmGuard(dmDevices(false), d); why != "" {
			return dvToast(why)
		}
	}
	name := trunc(d.Name, 60)
	q, run := "Turn off \""+name+"\"? It will stop working until it is turned on or the PC is restarted.", func() error { return dmSetFn(d.ID, false) }
	switch {
	case act == "rs":
		q = "Restart \"" + name + "\"? The device turns off, then turns on again."
		run = func() error {
			if err := dmSetFn(d.ID, false); err != nil {
				return err
			}
			return dmSetFn(d.ID, true)
		}
	case enable:
		q, run = "Turn on \""+name+"\"?", func() error { return dmSetFn(d.ID, true) }
	case strings.EqualFold(d.Class, "net"):
		q += " If the internet goes through it, the bot may stop receiving messages."
	}
	askConfirm(chatID, q, func() {
		safeGo(func() {
			res := "✅ Done"
			if err := run(); err != nil {
				res = "❌ Failed: " + err.Error()
			}
			dmDevices(true)
			handMu.Lock()
			defer handMu.Unlock()
			if n := dmIndexOf(d.ID); n >= 0 && panelChat == chatID && strings.HasPrefix(panelScreen, "dv:x:") && strings.HasSuffix(panelScreen, ":"+dmHash(d.ID)) {
				showPanel(chatID, fmt.Sprintf("dv:x:%d:%s", n, dmHash(d.ID)))
			}
			post(chatID, esc(res+": "+name), "")
		})
	})
	return ""
}

func dvToast(s string) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", ", ")), " ")
	if utf8.RuneCountInString(s) > 190 {
		s = string([]rune(s)[:190]) + "…"
	}
	return s
}

func dvWarmDone() {
	handMu.Lock()
	defer handMu.Unlock()
	if panelChat != 0 && (panelScreen == "dev" || strings.HasPrefix(panelScreen, "dv:")) {
		showPanel(panelChat, panelScreen)
	}
}

func dvRefresh(chatID int64) {
	if panelScreen == "dev" || panelScreen == "dv:radio" {
		showPanel(chatID, panelScreen)
	}
}

func dvButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	switch act {
	case "mic":
		defer dvRefresh(chatID)
		return dvToast(micMute("toggle"))
	case "cam":
		defer dvRefresh(chatID)
		return dvToast(privacyToggle("camera", "toggle"))
	case "wifi", "air":
		air := act == "air"
		st := dvRadio(air, "status")
		if air && strings.HasSuffix(strings.ToLower(st), "airplane mode is off") || !air && strings.Contains(st, ": on") {
			what := "Turn off Wi-Fi"
			if air {
				what = "Turn on airplane mode"
			}
			askConfirm(chatID, fmt.Sprintf("%s? If the PC is online only through Wi-Fi, the bot will go offline; everything comes back by itself in %d min.", what, dvRadioBack), func() {
				post(chatID, "📶 In 3 seconds: "+esc(what)+". It will come back by itself in "+strconv.Itoa(dvRadioBack)+" min.", "")
				time.AfterFunc(3*time.Second, func() { logf("radioOff: %s", dvRadioOffFn(air, dvRadioBack)) })
			})
			return ""
		}
		defer dvRefresh(chatID)
		return dvToast(dvRadio(air, "toggle"))
	case "bt":
		if !dvElevated() {
			return dvAdminToast
		}
		safeGo(func() {
			r := bluetoothRadio("toggle")
			handMu.Lock()
			defer handMu.Unlock()
			post(chatID, esc(r), "")
			if panelChat == chatID {
				dvRefresh(chatID)
			}
		})
		return "Switching Bluetooth..."
	case "pg":
		showPanel(chatID, "dv:"+arg)
		return ""
	case "on":
		safeGo(func() { post(chatID, esc(netOn()), "") })
		return ""
	case "off":
		m, err := strconv.Atoi(arg)
		if err != nil || m < 1 {
			return "invalid time"
		}
		return dvNetStart(chatID, m)
	case "offown":
		askText(chatID, "How long should the internet be turned off?\n\nType minutes or a duration, for example 20, 1h or 90m.", "20", func(c int64, text string) {
			d, err := pwParseDur(text)
			if err != nil {
				askRetry(c, "❌ "+esc(err.Error()))
				return
			}
			dvNetStart(c, int((d+time.Minute-1)/time.Minute))
		})
		return ""
	case "offinf":
		askConfirm(chatID, "Turn the internet off forever? The bot will stop receiving messages and the internet will not come back by itself: it can be turned back on only at the PC.", func() {
			dvNetStart(chatID, 0)
		})
		return ""
	case "t", "rs", "id", "hid", "rf", "find":
		return dmButton(chatID, act, arg)
	}
	return "unknown button"
}

func dvNetStart(chatID int64, minutes int) string {
	if runtime.GOOS != "windows" {
		return dvOnlyWin
	}
	msg := "the bot will be back online in " + strconv.Itoa(minutes) + " min"
	if minutes == 0 {
		msg = "the internet will not come back by itself; it can be turned on only at the PC"
	}
	post(chatID, "🌐 Turning the internet off in 3 seconds: "+msg+".", "")
	time.AfterFunc(3*time.Second, func() { logf("netOff: %s", dvNetOffFn(minutes)) })
	return "🌐 The internet will turn off in 3 s: " + msg
}

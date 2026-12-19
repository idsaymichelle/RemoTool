package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func init() {
	extScreens["win"] = func(string) (string, kbRows) { return wmScreen() }
	extScreens["wc"] = wmCardScreen
	extButtons["wx"] = wmButton
}

func wmScreen() (string, kbRows) {
	wins := wmListInfo()
	if wins == nil {
		return "🪟 <b>Windows</b>\n\n<i>available only on Windows</i>", kbRows{[]map[string]string{btn("◀ Back", "p:home"), btn("🔄", "p:win"), btn("🏠 Menu", "p:home")}}
	}
	text := fmt.Sprintf("🪟 <b>Windows</b>, %d\n\nChoose a window:", len(wins))
	rows := kbRows{{btn("🔀 Alt+Tab", "a:key:alt+tab"), btn("🖥 Desktop", "a:key:win+d")}}
	locked := false
	for i, w := range wins {
		if i >= 12 {
			text += "\n<i>…full list: /win list</i>"
			break
		}
		locked = locked || w.Locked
		t := w.Title
		if w.Hung {
			t = "⏳ " + t
		}
		rows = append(rows, []map[string]string{btn(t, "p:wc:h"+strconv.FormatUint(uint64(w.H), 16))})
	}
	if locked && !isElevated() {
		text += "\n\n🔒 <b>Admin window</b>\nThe 🔒 mark means the window runs as administrator (for example, Task Manager).\nWindows does not allow controlling it without admin rights.\nTurn on: Settings → 🛡 Admin."
	}
	return text, append(rows, []map[string]string{btn("◀ Back", "p:home"), btn("🔄", "p:win"), btn("🏠 Menu", "p:home")})
}

func wmCardH(arg string) (uintptr, bool) {
	n, h, err := wmParseRef(arg)
	if err != nil {
		return 0, false
	}
	if h == 0 {
		var e error
		if h, e = wmHwnd(n); e != nil {
			return 0, false
		}
	}
	return h, true
}

func wmCardScreen(arg string) (string, kbRows) {
	h, ok := wmCardH(arg)
	title, exe, live := wmDescribe(h)
	if !ok || !live {
		return "🪟 <b>Window closed</b>\n\nOpen the list again.", kbRows{{btn("🪟 To list", "p:win")}, []map[string]string{btn("◀ Back", "p:home"), btn("🔄", "p:win"), btn("🏠 Menu", "p:home")}}
	}
	text := "🪟 <b>" + esc(trunc(title, 80)) + "</b>\n<code>" + esc(exe) + "</code>"
	if !isElevated() && hwndElevated(h) {
		text += "\n\n🔒 Administrator window: needs \"🛡 Admin\" mode to control it."
	}
	c := func(verb string) string { return wmCb(verb, h, exe) }
	rows := kbRows{
		{btn("🎯 Focus", c("focus")), btn("📸 Screenshot", c("shot"))},
		{btn("➖ Minimize", c("min")), btn("⬜ Maximize", c("max")), btn("↩ Normal", c("restore"))},
		{btn("◧ Left", c("left")), btn("◨ Right", c("right"))},
	}
	if n := len(scrMonitors()); n > 1 {
		var row []map[string]string
		for k := 1; k <= min(n, 4); k++ {
			row = append(row, btn(fmt.Sprintf("→ Screen %d", k), c("mon"+strconv.Itoa(k))))
		}
		rows = append(rows, row)
	}
	rows = append(rows, []map[string]string{btnStyle("✖ Close", c("close"), "danger")},
		[]map[string]string{btn("◀ Back", "p:win"), btn("🔄", "p:wc:h"+strconv.FormatUint(uint64(h), 16)), btn("🏠 Menu", "p:home")})
	return text, rows
}

func wmButton(chatID int64, rest string) string {
	verb, h, chk, ok := wmCbParse(rest)
	if !ok {
		return "button is outdated — open the list"
	}
	_, exe, live := wmDescribe(h)
	if !live {
		return "window closed — refresh the list"
	}
	if wmChk(exe) != chk {
		return "window replaced by another — refresh the list"
	}
	arg := 0
	if k, found := strings.CutPrefix(verb, "mon"); found {
		verb, arg = "mon", func() int { n, _ := strconv.Atoi(k); return n }()
	}
	switch verb {
	case "shot":
		safeGo(func() { wmShot(chatID, h) })
		return "window screenshot"
	case "close":
		res := wmAct(h, "close", 0)
		screenAfterAction(chatID)
		panelStack = panelStack[:0]
		showPanel(chatID, "win")
		return trunc(res, 190)
	}
	res := wmAct(h, verb, arg)
	screenAfterAction(chatID)
	if verb == "focus" || strings.HasPrefix(res, "Done") {
		showPanel(chatID, "wc:h"+strconv.FormatUint(uint64(h), 16))
	}
	return trunc(res, 190)
}

func wmShot(chatID int64, h uintptr) {
	p := shotPath(fmt.Sprintf("window-%d.png", time.Now().UnixNano()))
	if err := captureWindowH(h, p); err != nil {
		post(chatID, esc(err.Error()), "")
		return
	}
	sendFile("sendPhoto", "photo", chatID, p, "")
	os.Remove(p)
}

func wmRun(chatID int64, arg string) string {
	c, err := wmParseCmd(arg)
	if err != nil {
		return err.Error()
	}
	if c.Verb == "shot" {
		h, err := wmResolve(c)
		if err != nil {
			return err.Error()
		}
		safeGo(func() { wmShot(chatID, h) })
		return ""
	}
	return featWin(arg)
}

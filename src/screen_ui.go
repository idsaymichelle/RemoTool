package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func init() {
	extScreens["mon"] = scrMonScreen
	extButtons["mon"] = scrMonButton
}

func scrMonLine(i int, m scrMon) string {
	s := fmt.Sprintf("%d: %d×%d", i+1, m.W, m.H)
	if m.Primary {
		s += " (primary)"
	}
	return s
}

func scrMonScreen(string) (string, kbRows) {
	ms := scrMonitors()
	text := "🖥 <b>Which screen to capture?</b>\n\n<pre>"
	rows := kbRows{{btn("🖥 All screens", "mon:shot:0")}}
	for i, m := range ms {
		text += esc(scrMonLine(i, m)) + "\n"
		rows = append(rows, []map[string]string{btn(fmt.Sprintf("Monitor %d", i+1), "mon:shot:"+strconv.Itoa(i+1))})
	}
	return text + "</pre>", append(rows, nav("mon:shot"))
}

func scrMonButton(chatID int64, rest string) string {
	if a, ok := strings.CutPrefix(rest, "shot:"); ok {
		n, _ := strconv.Atoi(a)
		safeGo(func() { scrShot(chatID, n) })
		return "capturing"
	}
	return ""
}

func scrShotRequest(chatID int64) string {
	if len(scrMonitors()) > 1 {
		panelGo(chatID, "mon:shot")
		return ""
	}
	safeGo(func() { scrShot(chatID, 0) })
	return "taking a screenshot"
}

func scrShot(chatID int64, mon int) {
	p := shotPath(fmt.Sprintf("screen-%d.jpg", time.Now().UnixNano()))
	apiCall("sendChatAction", map[string]string{"chat_id": i64(chatID), "action": "upload_photo"})
	if err := captureScreenMon(p, mon); err != nil {
		post(chatID, "screenshot failed: "+esc(err.Error()), "")
		return
	}
	sendFile("sendPhoto", "photo", chatID, p, "")
	os.Remove(p)
}

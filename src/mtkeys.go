package main

import (
	"strconv"
	"strings"
)

func init() {
	extScreens["mk"] = func(string) (string, kbRows) { return mkScreen() }
	extButtons["mk"] = mkButton
}

func mkScreen() (string, kbRows) {
	state := "❌ off: the bot accepts files up to 20 MB"
	if mtReady() {
		state = "✅ on: files up to 2 GB in both directions"
	}
	text := "📦 <b>Big files</b>\n\n" + state + "\n\n" +
		"<b>What is needed</b>\nTwo free values, api_id and api_hash, from my.telegram.org.\n\n" +
		"<b>How to get them</b>\n" +
		"1. Open my.telegram.org and sign in with your phone number (the code arrives in Telegram).\n" +
		"2. Open \"Create and manage your API apps\".\n" +
		"3. App title and Short name: anything. Platform: Desktop.\n" +
		"4. Tap \"🔑 Enter keys\" below and send the two values.\n\n" +
		"<b>Applies to</b>\n🌐 All your PCs, also ones added later. One set of keys works everywhere.\n\n" +
		"<i>Nothing needs to be hosted. The bot signs in by itself, not as your account. Keep api_hash secret, like a token.</i>"
	rows := kbRows{{btn("🔑 Enter keys", "mk:set")}}
	if mtReady() {
		rows = append(rows, []map[string]string{btnStyle("🗑 Turn off", "mk:off", "danger")})
	}
	return text, append(rows, nav("mk"))
}

func mkButton(chatID int64, rest string) string {
	if roleOf(authUser) != roleOwner {
		return "owner only"
	}
	switch rest {
	case "set":
		askText(chatID, "Step 1 of 2.\n\nSend your <b>api_id</b> from my.telegram.org (a number).", "", func(c int64, id string) {
			id = strings.TrimSpace(id)
			if !wizValidID(id) {
				askRetry(c, "❌ api_id is a number of up to 10 digits.")
				return
			}
			askText(c, "Step 2 of 2.\n\nSend your <b>api_hash</b> (32 characters, 0-9 and a-f).\nYour message is deleted right after it is saved.", "", func(c int64, h string) {
				h = strings.TrimSpace(h)
				if !wizValidHash(h) {
					askRetry(c, "❌ api_hash is exactly 32 characters 0-9 and a-f. Copy it again from my.telegram.org.")
					return
				}
				n, _ := strconv.Atoi(id)
				mkSave(c, n, strings.ToLower(h))
				resetPanel(c)
				showPanel(c, "mk")
			})
		})
	case "off":
		askConfirm(chatID, "turn off big files on all your PCs (the keys will be deleted)?", func() {
			mkSave(chatID, 0, "")
			showPanel(chatID, "mk")
		})
	}
	return ""
}

func mkSave(chatID int64, id int, hash string) {
	apiID, apiHash = id, hash
	pcShareKeys("a")
	safeGo(func() {
		if err := cfgPersist(); err != nil {
			post(chatID, "⚠️ The keys work until RemoTool restarts, but could not be saved: "+esc(err.Error()), "")
			return
		}
		where := "on all your PCs"
		if id == 0 {
			post(chatID, "✅ Big files turned off "+where+"; the keys were removed.", "")
		} else {
			post(chatID, "✅ Big files turned on "+where+": up to 2 GB in one piece, bigger files in parts.", "")
		}
	})
}

package main

import (
	"fmt"
	"sort"
	"strings"
)

func init() {
	extScreens["fav"] = favScreen
	extButtons["fv"] = favButton
	extScreens["bk"] = bkScreen
	extButtons["bk"] = bkButton
	extButtons["bg"] = bgOpen
	extScreens["sx"] = sxScreen
	extButtons["sx"] = sxButton
}

var sxWaitFile = map[int64]bool{}

func sxScreen(string) (string, kbRows) {
	if roleOf(panelActor()) != roleOwner {
		return "📦 <b>Export and import</b>\n\nOnly the owner can export and import the configuration.", kbRows{nav("sx")}
	}
	return "📦 <b>Export and import</b>\n\nMove your automation to another PC, or keep a readable copy.\n\n" +
			"<b>What the file holds</b>\n• Scenarios\n• Checks from Alerts\n• Favorites\n• Options from Settings\n\n" +
			"<b>📤 Export</b>\nThe bot sends a <code>.json</code> file. It is plain text without a password: anyone who has it can read it.\n\n" +
			"<b>📥 Import</b>\nTap \"📥 Import\", then send the <code>.json</code> file. The bot shows what is inside and asks before it changes anything.\n• Items with the same name are replaced.\n• Imported scenarios arrive turned off: turn them on in 📋 Rules.\n\n" +
			"<b>Need everything, with a password?</b>\nUse 🛠 Settings → 💾 Backup: an encrypted file that also keeps macros, the watchdog and app settings.",
		kbRows{{btn("📤 Export", "sx:e"), btn("📥 Import", "sx:i")}, nav("sx")}
}

func sxButton(chatID int64, rest string) string {
	if roleOf(authUser) != roleOwner {
		return "Only the owner can do this"
	}
	switch rest {
	case "e":
		exportAll(chatID)
		return "Preparing the file"
	case "i":
		hintShow(chatID, "📥 <b>Send the configuration file</b>\n\nSend the <code>.json</code> file you exported. The bot shows what is inside before importing.")
		sxWaitFile[chatID] = true
	}
	return ""
}

const favCap = 20

func favKeys() []string {
	keys := make([]string, 0, len(st.Favorites))
	for k := range st.Favorites {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func favFits(name string) bool { return len("p:fav:"+name) <= 64 }

func favScreen(arg string) (string, kbRows) {
	if arg != "" {
		return favCard(arg)
	}
	keys := favKeys()
	text := "⭐ <b>Quick buttons</b>\n\nYour own buttons for commands you use often. They are in the 🤖 Automation list too, as 📌 items.\n\n" +
		"<b>How to use</b>\n• ▶ runs the command at once.\n• ⋯ opens the card: the full command, run, delete."
	if len(keys) == 0 {
		text += "\n\n<i>No favorites yet. Tap \"➕ Add\".</i>"
	}
	var rows kbRows
	skipped := 0
	for _, k := range keys {
		if !favFits(k) || len(rows) >= favCap {
			skipped++
			continue
		}
		rows = append(rows, []map[string]string{btn("▶ "+trunc(k, 10), "a:fav:"+k), btn("⋯", "p:fav:"+k)})
	}
	if skipped > 0 {
		text += fmt.Sprintf("\n\n<i>%d more are not shown. Run one with <code>/fav run name</code>.</i>", skipped)
	}
	if roleOf(panelActor()) == roleOwner {
		rows = append(rows, []map[string]string{btn("➕ Add", "fv:n")})
	}
	return text, append(rows, nav("fav"))
}

func favCard(name string) (string, kbRows) {
	c, ok := st.Favorites[name]
	if !ok {
		return "⭐ <b>Favorites</b>\n\nThis favorite was deleted.", kbRows{nav("fav:" + name)}
	}
	text := "⭐ <b>" + esc(name) + "</b>\n\n<b>Command</b>\n<pre>" + esc(trunc(c, maxPre)) + "</pre>"
	rows := kbRows{{btn("▶ Run", "a:fav:"+name)}}
	if roleOf(panelActor()) == roleOwner {
		rows = append(rows, []map[string]string{btnStyle("🗑 Delete", "fv:d:"+name, "danger")})
	}
	return text, append(rows, nav("fav:"+name))
}

func favButton(chatID int64, rest string) string {
	if roleOf(authUser) != roleOwner {
		return "Only the owner can change Favorites"
	}
	op, name, _ := strings.Cut(rest, ":")
	switch op {
	case "n":
		askText(chatID, "Name of the new button (up to 24 characters). For example <code>Free space</code>", "", func(c int64, n string) {
			n = strings.TrimSpace(n)
			if n == "" || len([]rune(n)) > 24 || strings.ContainsAny(n, "\r\n") || !favFits(n) {
				post(c, "❌ The name must be 1 to 24 characters on one line. Nothing was added.", "")
				return
			}
			askCmd(c, "Command for <b>"+esc(n)+"</b>. Anything you would send to the bot, for example <code>/df</code> or <code>ipconfig</code>", func(c int64, cmd string) {
				cmd = strings.TrimSpace(cmd)
				if cmd == "" {
					post(c, "❌ The command is empty. Nothing was added.", "")
					return
				}
				_, had := st.Favorites[n]
				stMut(func() { st.Favorites[n] = cmd })
				saveState()
				if had {
					post(c, "⭐ "+esc(n)+": the command was replaced.", "")
				}
				resetPanel(c)
				showPanel(c, "fav")
			})
		})
		return ""
	case "d":
		if _, ok := st.Favorites[name]; !ok {
			return "Already deleted"
		}
		askConfirm(chatID, "Delete the favorite <b>"+esc(name)+"</b>?", func() {
			stMut(func() { delete(st.Favorites, name) })
			saveState()
			if panelScreen == "fav:"+name {
				panelNav(chatID, "back")
			} else if panelScreen == "fav" {
				showPanel(chatID, "fav")
			}
		})
		return ""
	}
	return ""
}

func bkScreen(string) (string, kbRows) {
	if roleOf(panelActor()) != roleOwner {
		return "💾 <b>Backup</b>\n\nOnly the owner can create and restore backups.", kbRows{nav("bk")}
	}
	text := "💾 <b>Backup</b>\n\n" +
		"<b>What is saved</b>\n• Scenarios and checks\n• Favorites and options\n• Macros, watchdog, app settings\n\n" +
		"<b>Not saved</b>\n• Users and access\n• The bot token\n\n" +
		"<b>Create</b>\nTap \"📤 Create\" and choose a password of 8 characters or more. The bot sends an encrypted <code>.rtbak</code> file. Without the password it cannot be opened.\n\n" +
		"<b>Restore</b>\nTap \"📥 Restore\", then send the <code>.rtbak</code> file. The bot asks for the password and shows what is inside before it changes anything. The current state is saved first."
	return text, kbRows{
		{btn("📤 Create", "bk:c"), btn("📥 Restore", "bk:r")},
		nav("bk"),
	}
}

var bkWaitFile = map[int64]bool{}

func bkButton(chatID int64, rest string) string {
	switch rest {
	case "c":
		askText(chatID, "Password for the backup (8 characters or more). Without it the file cannot be opened.", "", func(c int64, t string) {
			bkExport(c, t, false)
		})
	case "r":
		hintShow(chatID, "📥 <b>Send the backup file</b>\n\nSend the <code>.rtbak</code> file to this chat. The bot asks for its password next.")
		bkWaitFile[chatID] = true
	}
	return ""
}

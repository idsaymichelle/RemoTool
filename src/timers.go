package main

import (
	"strconv"
	"strings"
)

func init() {
	extScreens["jobs"] = tqScreen
	extButtons["tq"] = tqButton
}

var tqWhen = []struct {
	Label, Delay string
	Rep          bool
}{
	{"In 5 min", "5m", false}, {"In 30 min", "30m", false}, {"In 1 h", "1h", false},
	{"In 3 h", "3h", false}, {"Tomorrow", "1d", false},
	{"Every hour", "1h", true}, {"Every day", "1d", true},
}

var tqPick = map[int64]struct {
	Delay string
	Rep   bool
}{}

func tqScreen(arg string) (string, kbRows) {
	switch arg {
	case "new":
		var rows kbRows
		var row []map[string]string
		for i, w := range tqWhen {
			row = append(row, btn(w.Label, "tq:w:"+strconv.Itoa(i)))
			if len(row) == 3 || i == 4 {
				rows, row = append(rows, row), nil
			}
		}
		if row != nil {
			rows = append(rows, row)
		}
		rows = append(rows, []map[string]string{btn("✏️ Other time", "tq:wo")})
		return "⏱ <b>New timer: when?</b>\n\n• Once: in 5 minutes, 30 minutes, 1 or 3 hours, or tomorrow at this time.\n• Again and again: every hour or every day.\n• ✏️ Other time: type it, for example 45m, 2h or 1d.", append(rows, navUp("builder"))
	case "what":
		p, ok := tqPick[panelActor()]
		if !ok {
			return tqScreen("new")
		}
		when := "in " + p.Delay
		if p.Rep {
			when = "every " + p.Delay
		}
		return "⏱ <b>New timer: what?</b>\n\nWhen: <b>" + esc(when) + "</b>\n\n• ▶ Run a rule: one of your 📋 Rules.\n• ⌨️ A command: anything you would send to the bot, for example <code>/screen</code> or <code>/lock</code>.",
			kbRows{{btn("▶ Run a rule", "p:jobs:rule"), btn("⌨️ A command", "tq:c")}, navUp("jobs:new")}
	case "rule":
		sc.mu.Lock()
		var rows kbRows
		for i, s := range sc.list {
			if i == 25 || len("tq:r:"+s.ID) > 64 {
				break
			}
			rows = append(rows, []map[string]string{btn(trunc(s.Name, 30), "tq:r:"+s.ID)})
		}
		sc.mu.Unlock()
		t := "⏱ <b>New timer: which rule?</b>\n\nTap the rule to run."
		if len(rows) == 0 {
			t += "\n\n<i>No rules yet: make one in 🤖 Automation → ➕ New.</i>"
		}
		return t, append(rows, navUp("jobs:what"))
	}
	return jobsScreen()
}

func tqButton(chatID int64, rest string) string {
	op, arg, _ := strings.Cut(rest, ":")
	add := func(cmd string, say bool) string {
		p, ok := tqPick[chatID]
		if !ok {
			showPanel(chatID, "jobs:new")
			return "Choose when first"
		}
		delete(tqPick, chatID)
		res := addSched(p.Delay+" "+cmd, p.Rep)
		if say {
			post(chatID, "⏱ "+esc(res), "")
		}
		panelStack = panelStack[:0]
		showPanel(chatID, "builder")
		return trunc(res, 190)
	}
	switch op {
	case "w":
		n, err := strconv.Atoi(arg)
		if err != nil || n < 0 || n >= len(tqWhen) {
			return ""
		}
		tqPick[chatID] = struct {
			Delay string
			Rep   bool
		}{tqWhen[n].Delay, tqWhen[n].Rep}
		panelGo(chatID, "jobs:what")
	case "wo":
		askText(chatID, "When? A delay like <code>45m</code>, <code>2h</code> or <code>1d</code>. Add <code>every</code> for a repeating timer: <code>every 2h</code>", "2h", func(c int64, t string) {
			t = strings.TrimSpace(strings.ToLower(t))
			rep := strings.HasPrefix(t, "every ")
			d := strings.TrimSpace(strings.TrimPrefix(t, "every "))
			if sec, err := parseDelay(d); err != nil || (rep && sec < 60) {
				askRetry(c, "❌ Write it like 45m, 2h or 1d (a repeating timer: at least every 1m).")
				return
			}
			tqPick[c] = struct {
				Delay string
				Rep   bool
			}{d, rep}
			showPanel(c, "jobs:what")
		})
	case "c":
		askCmd(chatID, "The command to run, as you would send it to the bot. For example <code>/screen</code>", func(c int64, cmd string) {
			if strings.TrimSpace(cmd) == "" {
				askRetry(c, "❌ The command is empty.")
				return
			}
			add(strings.TrimSpace(cmd), true)
		})
	case "r":
		return add("/sc run "+arg, false)
	}
	return ""
}

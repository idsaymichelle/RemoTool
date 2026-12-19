package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

func init() {
	extScreens["ax"] = func(arg string) (string, kbRows) {
		if arg == "t" {
			return axTimerCard("")
		}
		if strings.HasPrefix(arg, "t:") {
			return axTimerCard(arg[2:])
		}
		n, _ := strconv.Atoi(arg)
		return axScreen(n)
	}
}

type axItem struct {
	On         bool
	Fixed      bool
	When, Then string
	Open       string
	Label      string
	Quick      string
}

func axItems() []axItem {
	var out []axItem
	byTimer := map[string]bool{}
	for _, j := range st.Sched {
		if id, ok := strings.CutPrefix(strings.TrimSpace(j.Cmd), "/sc run "); ok {
			byTimer[strings.TrimSpace(id)] = true
		}
	}
	sc.mu.Lock()
	names := map[string]string{}
	for _, s := range sc.list {
		names[s.ID] = s.Name
		onlyButton := len(s.Triggers) == 0 || (len(s.Triggers) == 1 && s.Triggers[0].Type == "command")
		if byTimer[s.ID] && onlyButton {
			continue
		}
		var when []string
		for _, t := range s.Triggers {
			when = append(when, bdTriggerText(t))
		}
		it := axItem{On: s.Enabled, Then: axSteps(s.Steps), Open: "p:scn:m:" + s.ID, Label: s.Name}
		if onlyButton {
			it.When, it.On, it.Quick = "📌 your button", true, "sc:run:"+s.ID
		} else {
			it.When = strings.Join(when, " or ")
		}
		out = append(out, it)
	}
	sc.mu.Unlock()
	for _, j := range st.Sched {
		when := "⏳ once at " + time.Unix(j.Next, 0).Format("02.01 15:04")
		if j.Every > 0 {
			when = "⏰ every " + dur(int(j.Every)) + ", next " + time.Unix(j.Next, 0).Format("02.01 15:04")
		}
		then := "⌨️ " + j.Cmd
		if id, ok := strings.CutPrefix(strings.TrimSpace(j.Cmd), "/sc run "); ok && names[strings.TrimSpace(id)] != "" {
			then = "▶ " + names[strings.TrimSpace(id)]
		}
		out = append(out, axItem{On: true, When: when, Then: then, Open: "p:ax:t:" + strconv.Itoa(j.ID), Label: "Timer #" + strconv.Itoa(j.ID)})
	}
	for _, k := range favKeys() {
		if !favFits(k) {
			continue
		}
		out = append(out, axItem{On: true, When: "📌 your button", Then: "⌨️ " + st.Favorites[k], Open: "p:fav:" + k, Label: k, Quick: "a:fav:" + k})
	}
	out = append(out, axItem{On: true, Fixed: true, When: "⚡ PC turned on", Then: "💬 message me", Open: "p:ck:ev", Label: "PC turned on"})
	ckMu.Lock()
	off := ck.Off
	for _, c := range ck.Checks {
		rt := ckRTOf(c.ID)
		then := "💬 message me"
		if rt.firing {
			then += " (" + ckIcon(c, rt) + " now)"
		}
		out = append(out, axItem{On: !c.Paused && !off, When: "🔔 " + ckTitle(c) + ": " + ckCond(c), Then: then, Open: "p:ck:c:" + c.ID, Label: ckTitle(c)})
	}
	ckMu.Unlock()
	for _, k := range []string{"notify.presence", "notify.lock", "notify.usb", "notify.power", "notify.net"} {
		s := findSetting(k)
		on := settingBool(k)
		out = append(out, axItem{On: on, When: "⚡ " + s.Title, Then: "💬 message me", Open: "a:set:" + k + ":" + map[bool]string{true: "off", false: "on"}[on], Label: s.Title})
	}
	return out
}

func axSteps(steps []Step) string {
	var parts []string
	for i, s := range steps {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("+%d more", len(steps)-3))
			break
		}
		parts = append(parts, stepText(s))
	}
	if len(parts) == 0 {
		return "nothing yet"
	}
	return strings.Join(parts, ", ")
}

const axPerPage = 8

func axMark(it axItem) string {
	if it.On {
		return "✅"
	}
	return "⏸"
}

func axScreen(page int) (string, kbRows) {
	items := axItems()
	pages := max((len(items)+axPerPage-1)/axPerPage, 1)
	page = min(max(page, 0), pages-1)
	var b strings.Builder
	b.WriteString("🤖 <b>Automation on " + esc(pcSelfName()) + "</b>\n\nThe PC does these by itself.\nEach one: when something happens, then do this.\n")
	var rows kbRows
	var quick []map[string]string
	for _, it := range items {
		if it.Quick != "" && len(quick) < 3 {
			quick = append(quick, btn("▶ "+trunc(it.Label, 9), it.Quick))
		}
	}
	if quick != nil {
		rows = append(rows, quick)
	}
	for i := page * axPerPage; i < min(len(items), (page+1)*axPerPage); i++ {
		it := items[i]
		line := fmt.Sprintf("\n%d. %s %s → %s", i+1, axMark(it), trunc(it.When, 60), trunc(it.Then, 50))
		if it.Fixed {
			line += " (always)"
		}
		b.WriteString(esc(line))
		label := fmt.Sprintf("%d %s %s", i+1, axMark(it), trunc(it.Label, 32))
		rows = append(rows, []map[string]string{btn(label, it.Open)})
	}
	b.WriteString("\n\n<b>Buttons</b>\n• Tap an item: what it does, turn it on or off, run it, delete it. A ⚡ PC event switches on or off at once.\n" +
		"• ➕ New: when, then what, then a name.\n• ⭐ Quick: your one-tap commands (they are in the list too).\n• ⚙️ Checks: pause all watches, the daily summary.")
	if quick != nil {
		b.WriteString("\n• ▶ on top: your 📌 buttons, run at once.")
	}
	rows = append(rows, []map[string]string{btnStyle("➕ New", "b:new", "success")})
	if pg := pagerRow("p:ax", page, pages); pg != nil {
		rows = append(rows, pg)
	}
	rows = append(rows, []map[string]string{btn("⭐ Quick", "p:fav"), btn("📦 Export", "p:sx"), btn("⚙️ Checks", "p:ck:g")})
	return b.String(), append(rows, nav("builder"))
}

func axTimerCard(ids string) (string, kbRows) {
	id, _ := strconv.Atoi(ids)
	for _, j := range st.Sched {
		if j.ID != id {
			continue
		}
		when := "Once, at " + time.Unix(j.Next, 0).Format("02.01 15:04")
		if j.Every > 0 {
			when = "Every " + dur(int(j.Every)) + ". Next: " + time.Unix(j.Next, 0).Format("02.01 15:04")
		}
		return "⏰ <b>Timer #" + ids + "</b>\n\n<b>When</b>\n" + esc(when) + "\n\n<b>Then</b>\n<code>" + esc(trunc(j.Cmd, 300)) + "</code>",
			kbRows{{btnStyle("🗑 Delete", "a:unjob:"+ids, "danger")}, navUp("builder")}
	}
	return "⏰ This timer has already run or was deleted.", kbRows{navUp("builder")}
}

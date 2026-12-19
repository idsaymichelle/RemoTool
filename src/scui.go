package main

import (
	"fmt"
	"strings"
)

func init() { extScreens["scn"] = scnScreen }

var scTplDesc = map[string]string{
	"game":    "Before a game: louder sound, closes OneDrive so it does not slow the PC, and shows a note on the screen.",
	"away":    "When you leave: stops music and video, mutes the sound, turns the monitor off and locks the PC.",
	"morning": "Every weekday at 9:00: sets the volume to 30%, opens the mail and writes \"Good morning\" here.",
	"night":   "Every night at 23:30: stops music and video, mutes the sound, turns the monitor off and locks the PC.",
	"movie":   "For a film: volume 50%, a note on the screen, and play.",
	"eod":     "Every weekday at 18:00: sends a screenshot here, writes that the workday is over, stops media and locks the PC.",
	"usb":     "When a USB device is plugged in: writes here and sends a screenshot, so you see who did it.",
	"nonet":   "When the internet is lost: a note on the PC screen, and a message here once the bot is back online.",
	"battery": "When a laptop switches to battery: writes here, lowers the volume to 30% and shows a note on the screen.",
	"report":  "Every evening at 20:00: sends the PC report (load, disks, uptime) here.",
}

func scnScreen(arg string) (string, kbRows) {
	kind, id, _ := strings.Cut(arg, ":")
	switch {
	case kind == "t" && id != "":
		return scnTplCard(id)
	case kind == "t":
		return scnTplList()
	case kind == "m" && id != "":
		return scnCard(id)
	}
	return scnMine()
}

func scnMine() (string, kbRows) {
	sc.mu.Lock()
	var rows kbRows
	n := len(sc.list)
	for i, s := range sc.list {
		if i == 30 {
			break
		}
		if len("p:scn:m:"+s.ID) <= 64 {
			rows = append(rows, []map[string]string{btn(map[bool]string{true: "✅ ", false: "💤 "}[s.Enabled]+trunc(s.Name, 30), "p:scn:m:"+s.ID)})
		}
	}
	sc.mu.Unlock()
	t := "📋 <b>Rules</b>\n\n• ✅ works by itself\n• 💤 turned off\n\nTap a rule to see what it does, run it, turn it on or off, or delete it."
	if n == 0 {
		t = "📋 <b>Rules</b>\n\nNone yet.\n• \"➕ New\" in Automation builds one with buttons."
	}
	if n > 30 {
		t += fmt.Sprintf("\n\n<i>%d more are not shown: /sc list</i>", n-30)
	}
	return t, append(rows, nav("scn"))
}

func scnDescribe(s Scenario) string {
	var tr []string
	for _, t := range s.Triggers {
		tr = append(tr, bdTriggerText(t))
	}
	if len(tr) == 0 {
		tr = []string{"👆 only by the ▶ button"}
	}
	var b strings.Builder
	b.WriteString("<b>When it starts</b>\n" + esc(strings.Join(tr, "\n")) + "\n\n<b>What it does</b>\n")
	danger := false
	for i, st := range s.Steps {
		mark := ""
		if a := actions[st.Do]; a != nil && a.Danger {
			mark, danger = " ⚠️", true
		}
		fmt.Fprintf(&b, "%d. %s%s\n", i+1, esc(stepText(st)), mark)
	}
	if danger {
		b.WriteString("\n<i>⚠️ marks a step that can close programs or lose data. When the rule starts by itself, the bot first sends you a message here with \"Yes\" and \"No\", and that step waits for your answer.</i>\n")
	}
	return b.String()
}

func scnCard(id string) (string, kbRows) {
	sc.mu.Lock()
	var cp Scenario
	if s := scFind(id); s != nil {
		cp = *s
	}
	sc.mu.Unlock()
	if cp.ID == "" {
		return "📋 <b>Rules</b>\n\nThis rule was deleted.", kbRows{nav("scn:m:" + id)}
	}
	state := "✅ Turned on: it starts by itself."
	toggle := btn("⏸ Turn off", "sc:off:"+cp.ID)
	if !cp.Enabled {
		state, toggle = "💤 Turned off: it runs only with ▶.", btn("✅ Turn on", "sc:on:"+cp.ID)
	}
	t := "🤖 <b>" + esc(cp.Name) + "</b>\n" + state + "\n\n" + scnDescribe(cp) +
		"\n<b>Buttons</b>\n• ▶ Run: do it now.\n• 🧪 Check: shows what a run would do, without doing it."
	return t, kbRows{
		{btn("▶ Run", "sc:run:"+cp.ID), btn("🧪 Check", "sc:test:"+cp.ID)},
		{toggle, btnStyle("🗑 Delete", "sc:del:"+cp.ID, "danger")},
		nav("scn:m:" + cp.ID),
	}
}

func scnTplList() (string, kbRows) {
	var rows kbRows
	for _, s := range scTemplates() {
		rows = append(rows, []map[string]string{btn(s.Name, "p:scn:t:"+s.ID)})
	}
	return "📚 <b>Ready-made</b>\n\nTested automations. Tap one to see what it does and add it.\nAn added one arrives turned off: you turn it on when you are ready.\n\n<i>Ready-made watches (a full disk, a stopped service…): ➕ New → 🔔 Something wrong.</i>", append(rows, nav("scn:t"))
}

func scnTplCard(id string) (string, kbRows) {
	for _, s := range scTemplates() {
		if s.ID != id {
			continue
		}
		t := "📚 <b>" + esc(s.Name) + "</b>\n\n" + esc(scTplDesc[id]) + "\n\n" + scnDescribe(s) +
			"\n<i>\"➕ Add\" puts it into the 🤖 Automation list, turned off. Tap it there to check it, run it and turn it on.</i>"
		return t, kbRows{{btnStyle("➕ Add", "sc:use:"+id, "success")}, navUp("scn:t")}
	}
	return scnTplList()
}

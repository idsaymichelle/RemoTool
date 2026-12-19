package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const auditMax = 1000

type auditEntry struct {
	At          time.Time
	User        int64
	Action, Res string
}

var (
	auditMu   sync.Mutex
	auditRing []auditEntry
)

func init() { extScreens["au"] = auditScreen }

func auditf(userID int64, action, result string) {
	e := auditEntry{time.Now(), userID, trunc(strings.TrimSpace(action), 80), trunc(strings.TrimSpace(result), 60)}
	auditMu.Lock()
	auditRing = append(auditRing, e)
	if len(auditRing) > auditMax {
		auditRing = append(auditRing[:0:0], auditRing[len(auditRing)-auditMax:]...)
	}
	auditMu.Unlock()
	if owner != 0 && settingBool("audit.mirror") && userID != 0 && !slices.Contains(users, userID) {
		post(owner, "📜 "+auditLine(e), "")
	}
}

func auditLine(e auditEntry) string {
	who := "system"
	if e.User != 0 {
		who = userLabel(e.User)
	}
	s := e.At.Format("15:04:05") + " " + esc(who) + ": " + esc(e.Action)
	if e.Res != "" {
		s += " → " + esc(e.Res)
	}
	return s
}

func auditLast(n int) []auditEntry {
	auditMu.Lock()
	defer auditMu.Unlock()
	var out []auditEntry
	for i := len(auditRing) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, auditRing[i])
	}
	return out
}

var auditDanger = set("/shutdown", "/reboot", "/kill", "/rm", "/mv", "/cp", "/update", "/import", "/uninstall", "/lockdown",
	"/admin", "/autostart", "/run", "/cmd", "/pwsh", "/ps1", "/py", "/js", "/go", "/sh", "/type", "/key", "/mouse", "/sleep", "/lock",
	"/sc", "/at", "/every", "/set", "/app", "/open", "/get", "/zip", "/mkdir", "/clip", "/export")

func auditCmdWorth(id int64, cmd string) bool {
	return roleOf(id) != roleOwner || auditDanger[strings.ToLower(cmd)] || !strings.HasPrefix(cmd, "/")
}

var (
	auditKinds = set("us", "as", "x", "rf")
	auditVerbs = set("admin", "auto", "uninst", "unjob", "stop", "set", "kill", "shutdown", "reboot")
)

func auditButtonWorth(id int64, data string) bool {
	kind, rest, _ := strings.Cut(data, ":")
	verb, _, _ := strings.Cut(rest, ":")
	return roleOf(id) != roleOwner || auditKinds[kind] || (kind == "a" && auditVerbs[verb])
}

func auditFilter(keep func(auditEntry) bool) []auditEntry {
	auditMu.Lock()
	defer auditMu.Unlock()
	var out []auditEntry
	for i := len(auditRing) - 1; i >= 0; i-- {
		if keep(auditRing[i]) {
			out = append(out, auditRing[i])
		}
	}
	return out
}

func auditRefused(e auditEntry) bool { return strings.HasPrefix(e.Res, "⛔") }

func auditButtonLabel(m *Message, data string) string {
	if m != nil && m.ReplyMarkup != nil {
		for _, row := range m.ReplyMarkup.InlineKeyboard {
			for _, b := range row {
				if b.Data == data {
					return "tapped " + b.Text
				}
			}
		}
	}
	return "tapped " + data
}

const auditPage = 10

func auditScreen(arg string) (string, kbRows) {
	if roleOf(authUser) != roleOwner {
		return "📜 The actions log is available to the owner only.", kbRows{nav("au")}
	}
	mir := map[bool]string{true: "on", false: "off"}[settingBool("audit.mirror")]
	if arg == "" {
		var b strings.Builder
		b.WriteString("📜 <b>Actions log of " + esc(pcSelfName()) + "</b>\n\nWhat invited people did on this PC, and dangerous actions of yours.\n\n")
		all := auditFilter(func(auditEntry) bool { return true })
		count := map[int64]int{}
		last := map[int64]auditEntry{}
		var order []int64
		for _, e := range all {
			if e.User == 0 || roleOf(e.User) == roleOwner && !slices.Contains(extraUsers, e.User) {
				continue
			}
			if count[e.User] == 0 {
				order = append(order, e.User)
				last[e.User] = e
			}
			count[e.User]++
		}
		var rows kbRows
		if len(order) == 0 {
			b.WriteString("No actions of invited people yet.\n")
		}
		more := len(order) - 8
		order = order[:min(len(order), 8)]
		for _, u := range order {
			l := last[u]
			fmt.Fprintf(&b, "<b>%s</b>: %d\n<i>last: %s %s</i>\n", esc(userLabel(u)), count[u], l.At.Format("15:04"), esc(trunc(l.Action, 40)))
			rows = append(rows, []map[string]string{btn(fmt.Sprintf("👤 %s (%d)", trunc(userLabel(u), 30), count[u]), "p:au:u:"+strconv.FormatInt(u, 10)+":0")})
		}
		if more > 0 {
			fmt.Fprintf(&b, "<i>and %d more people: see 📋 Everything</i>\n", more)
		}
		no := len(auditFilter(auditRefused))
		rows = append(rows,
			[]map[string]string{btn(fmt.Sprintf("📋 Everything (%d)", len(all)), "p:au:all:0")},
			[]map[string]string{btn(fmt.Sprintf("⛔ Refused (%d)", no), "p:au:no:0")},
			[]map[string]string{btn("📨 To chat: "+mir, "us:am")},
			[]map[string]string{btnStyle("🗑 Clear the log", "us:auclr", "danger")})
		b.WriteString("\n<b>Buttons</b>\n• 👤 a person: their actions, newest first.\n• ⛔ Refused: what someone tried without permission.\n• 📨 To chat: each action of an invited person also arrives here as a message.\n\n" +
			"<i>Kept in memory only, the last 1000 actions: nothing is written to disk, and a restart clears it. Each PC keeps its own log.</i>")
		return b.String(), append(rows, nav("au"))
	}
	f := strings.Split(arg, ":")
	page := 0
	var keep func(auditEntry) bool
	title := ""
	switch f[0] {
	case "u":
		if len(f) < 2 {
			return auditScreen("")
		}
		id, _ := strconv.ParseInt(f[1], 10, 64)
		keep, title = func(e auditEntry) bool { return e.User == id }, esc(userLabel(id))
		if len(f) > 2 {
			page, _ = strconv.Atoi(f[2])
		}
		f = f[:2]
	case "no":
		keep, title = auditRefused, "Refused"
	default:
		f[0] = "all"
		keep, title = func(auditEntry) bool { return true }, "Everything"
	}
	if f[0] != "u" && len(f) > 1 {
		page, _ = strconv.Atoi(f[1])
		f = f[:1]
	}
	es := auditFilter(keep)
	pages := max((len(es)+auditPage-1)/auditPage, 1)
	page = min(max(page, 0), pages-1)
	var b strings.Builder
	fmt.Fprintf(&b, "📜 <b>%s</b>\n<i>%d actions, page %d of %d, newest first</i>\n", title, len(es), page+1, pages)
	if len(es) == 0 {
		b.WriteString("\nNothing here yet.")
	}
	day := ""
	for _, e := range es[page*auditPage : min(len(es), (page+1)*auditPage)] {
		if d := e.At.Format("2 Jan"); d != day {
			day = d
			b.WriteString("\n<b>" + d + "</b>\n")
		}
		res := " ✅"
		switch {
		case auditRefused(e):
			res = " ⛔ " + esc(strings.TrimSpace(strings.TrimPrefix(e.Res, "⛔")))
		case e.Res != "" && e.Res != "ok":
			res = " → " + esc(e.Res)
		}
		who := ""
		if f[0] != "u" {
			who = esc(trunc(userLabel(e.User), 24)) + ": "
		}
		b.WriteString("<code>" + e.At.Format("15:04:05") + "</code> " + who + esc(e.Action) + res + "\n")
	}
	base := "p:au:" + strings.Join(f, ":") + ":"
	var pg []map[string]string
	if page > 0 {
		pg = append(pg, btn("◀ Newer", base+strconv.Itoa(page-1)))
	}
	if page < pages-1 {
		pg = append(pg, btn("Older ▶", base+strconv.Itoa(page+1)))
	}
	rows := kbRows{}
	if pg != nil {
		rows = append(rows, pg)
	}
	return b.String(), append(rows, navUp("au"))
}

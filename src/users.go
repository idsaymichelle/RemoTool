package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	botUsername string
	invite      struct {
		code  string
		role  string
		at    time.Time
		fails int
		bad   map[int64]int
	}
)

func init() {
	extScreens["us"] = usersScreen
	extButtons["us"] = usersButton
	registry = append(registry, Setting{Key: "audit.mirror", Type: "bool", Group: "System", Title: "Audit log to chat",
		Help: "Send the owner a message about what invited users do. The log itself is kept in memory only.", Default: false})
}

func usersLoad() {
	handMu.Lock()
	defer handMu.Unlock()
	stateGet("users.extra", &extraUsers)
	userNamesMu.Lock()
	userNames = map[int64]string{}
	stateGet("users.names", &userNames)
	userNamesMu.Unlock()
	userRoles = map[int64]string{}
	if !stateGet("users.roles", &userRoles) && len(extraUsers) > 0 {
		userRoles = map[int64]string{}
		for _, id := range extraUsers {
			userRoles[id] = roleOperator
		}
		usersSave()
	}
	usersPublish()
}

func usersSave() {
	ex, _ := json.Marshal(extraUsers)
	ro, _ := json.Marshal(userRoles)
	userNamesMu.RLock()
	nm, _ := json.Marshal(userNames)
	userNamesMu.RUnlock()
	stMut(func() {
		if st.Modules == nil {
			st.Modules = map[string]json.RawMessage{}
		}
		st.Modules["users.extra"], st.Modules["users.roles"], st.Modules["users.names"] = ex, ro, nm
	})
	saveState()
	usersPublish()
}

func usersPublish() {
	var ops, viewers []int64
	for _, u := range extraUsers {
		if userRoles[u] == roleOperator {
			ops = append(ops, u)
		} else {
			viewers = append(viewers, u)
		}
	}
	pcMu.Lock()
	pcMyUsers, pcMyViewers = ops, viewers
	pcMu.Unlock()
}

var (
	userNames   = map[int64]string{}
	userNamesMu sync.RWMutex
)

func userLabel(id int64) string {
	userNamesMu.RLock()
	n := userNames[id]
	userNamesMu.RUnlock()
	if n != "" {
		return n + " (" + strconv.FormatInt(id, 10) + ")"
	}
	return strconv.FormatInt(id, 10)
}

func userNameOf(u *User) string {
	n := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if u.Username != "" {
		n = strings.TrimSpace(n + " @" + u.Username)
	}
	return trunc(n, 40)
}

func usersScreen(arg string) (string, kbRows) {
	if roleOf(authUser) != roleOwner {
		return "👥 Only the owner can manage access.", kbRows{nav("us")}
	}
	pc := esc(pcSelfName())
	switch {
	case arg == "new":
		return "➕ <b>Invite to " + pc + "</b>\n\nThe invited person controls <b>this PC only</b>. To give them another PC, switch to it in 🖥 My PCs and invite them there.\n\n" +
				"<b>What an operator can do</b>\nEverything you can, except updates, uninstall, invitations and autostart.\n\n" +
				"⚠️ <b>Warning</b>\nAn operator can run commands on the PC and so could get around any limit of the bot.\nInvite only people you trust completely.",
			kbRows{{btn("👤 Create an invitation", "us:new:operator")}, navUp("us")}
	case arg == "rm":
		t := "🗑 <b>Remove someone from " + pc + "</b>\n\nWho should lose access to this PC?"
		var rows kbRows
		for _, u := range extraUsers {
			rows = append(rows, []map[string]string{btnStyle("🗑 "+trunc(userLabel(u), 40), "us:rmq:"+strconv.FormatInt(u, 10), "danger")})
		}
		if len(rows) == 0 {
			t = "🗑 <b>Remove someone</b>\n\nNobody is invited on this PC."
		}
		return t, append(rows, navUp("us"))
	case strings.HasPrefix(arg, "u:"):
		return userCardScreen(arg[2:])
	}
	var b strings.Builder
	b.WriteString("👥 <b>Access to " + pc + "</b>\n\nThese people control this PC through the bot.\nAn invitation is for one PC: the one it was made on.\n\n<b>Owner</b>\n")
	for i, u := range users {
		role := ""
		if i > 0 {
			role = " (from the exe settings)"
		}
		fmt.Fprintf(&b, "• <code>%d</code>%s\n", u, role)
	}
	var rows kbRows
	b.WriteString("\n<b>Invited</b>\n")
	if len(extraUsers) == 0 {
		b.WriteString("Nobody yet.\n")
	}
	for _, u := range extraUsers {
		b.WriteString("• " + esc(userLabel(u)) + ": " + roleName(roleOf(u)))
		if other := userOtherPCs(u); len(other) > 0 {
			b.WriteString("\n  <i>also on " + esc(strings.Join(other, ", ")) + "</i>")
		}
		b.WriteString("\n")
		rows = append(rows, []map[string]string{btn("👤 "+trunc(userLabel(u), 40), "p:us:u:"+strconv.FormatInt(u, 10))})
	}
	if invite.code != "" && time.Since(invite.at) < 10*time.Minute {
		name := "the bot"
		if botUsername != "" {
			name = "@" + botUsername
		}
		fmt.Fprintf(&b, "\n🎟 <b>Invitation to %s active</b>\n\nAsk the person to open %s in Telegram and send:\n<code>/start %s</code>\n\nThe code works for 10 minutes and only once.", pc, esc(name), invite.code)
		rows = append(rows, []map[string]string{btn("✖ Cancel code", "us:cancel")})
	} else {
		rows = append(rows, []map[string]string{btnStyle("➕ Invite", "p:us:new", "success")})
	}
	b.WriteString("\n\n<b>Buttons</b>\n• 👤 a person: what they can reach, their actions, removal.\n• 🗑 Remove…: pick who loses access.\n• 📜 Actions: what invited people did on this PC.\n• 🔒 Lockdown: remove everyone from this PC at once.")
	var tools []map[string]string
	if len(extraUsers) > 0 {
		tools = append(tools, btnStyle("🗑 Remove…", "p:us:rm", "danger"))
	}
	tools = append(tools, btn("📜 Actions", "p:au"))
	rows = append(rows, tools, []map[string]string{btnStyle("🔒 Lockdown", "us:lock", "danger")})
	return b.String(), append(rows, nav("us"))
}

func userOtherPCs(id int64) []string {
	mem, self, _ := pcView()
	var out []string
	for _, e := range mem.PCs {
		if e.ID != self.ID && (slices.Contains(e.U, id) || slices.Contains(e.W, id)) {
			out = append(out, e.Name)
		}
	}
	return out
}

func userCardScreen(ids string) (string, kbRows) {
	id, _ := strconv.ParseInt(ids, 10, 64)
	if !slices.Contains(extraUsers, id) {
		return "👤 This person no longer has access to this PC.", kbRows{navUp("us")}
	}
	pc := esc(pcSelfName())
	t := "👤 <b>" + esc(userLabel(id)) + "</b>\n\nRole: " + roleName(roleOf(id)) + "\n\n<b>Access</b>\n✅ " + pc + " (this PC)\n"
	for _, n := range userOtherPCs(id) {
		t += "✅ " + esc(n) + "\n"
	}
	t += "\n<i>To give access to another PC, switch to it in 🖥 My PCs and invite them there. To take it away there, switch to that PC and remove them in its 👥 Access.</i>"
	n := len(auditFilter(func(e auditEntry) bool { return e.User == id }))
	return t, kbRows{
		{btn(fmt.Sprintf("📜 Their actions (%d)", n), "p:au:u:"+ids)},
		{btnStyle("🗑 Remove from "+trunc(pcSelfName(), 20), "us:rmq:"+ids, "danger")},
		navUp("us"),
	}
}

func usersButton(chatID int64, rest string) string {
	if actor != 0 && roleOf(actor) != roleOwner {
		return "owner only"
	}
	act, arg, _ := strings.Cut(rest, ":")
	switch act {
	case "new":
		role := roleOperator
		n, err := rand.Int(rand.Reader, big.NewInt(900000))
		if err != nil {
			return "could not create a code"
		}
		invite.code, invite.role, invite.at, invite.fails = strconv.FormatInt(n.Int64()+100000, 10), role, time.Now(), 0
		invite.bad = nil
		auditf(actor, "invitation", roleName(role))
	case "cancel":
		invite.code = ""
	case "rmq":
		id, _ := strconv.ParseInt(arg, 10, 64)
		if !slices.Contains(extraUsers, id) {
			showPanel(chatID, "us")
			return "Already removed"
		}
		askConfirm(chatID, "Remove "+userLabel(id)+" from "+pcSelfName()+"?\n\nThey lose access to this PC at once. Their timers, rules and checks here are deleted, and their terminal sessions close.", func() {
			usersButton(chatID, "rm:"+arg)
		})
		return ""
	case "rm":
		id, _ := strconv.ParseInt(arg, 10, 64)
		if !slices.Contains(extraUsers, id) {
			break
		}
		post(id, "🔒 The owner removed your access to "+esc(pcSelfName())+".", "")
		out := extraUsers[:0:0]
		for _, u := range extraUsers {
			if u != id {
				out = append(out, u)
			}
		}
		extraUsers = out
		delete(userRoles, id)
		label := userLabel(id)
		userNamesMu.Lock()
		delete(userNames, id)
		userNamesMu.Unlock()
		usersSave()
		userDropRunning(id)
		pcBeatNow()
		auditf(actor, "removed "+label, "ok")
	case "r":
		ids, role, _ := strings.Cut(arg, ":")
		id, _ := strconv.ParseInt(ids, 10, 64)
		if roleOf(id) == "" || roleOf(id) == roleOwner || (role != roleViewer && role != roleOperator) {
			return "cannot be changed"
		}
		userRoles[id] = role
		usersSave()
		if role == roleViewer {
			userDropRunning(id)
		}
		auditf(actor, ids+" → "+role, "role")
	case "lock":
		askConfirm(chatID, "Lockdown "+pcSelfName()+"?\n\nEveryone invited on this PC loses access at once, and an open invitation is cancelled. Other PCs keep their own invitations.", func() { lockdown(chatID) })
		return ""
	case "auclr":
		askConfirm(chatID, "Clear the actions log of "+pcSelfName()+"?", func() {
			auditMu.Lock()
			auditRing = nil
			auditMu.Unlock()
			showPanel(chatID, "au")
		})
		return ""
	case "am":
		v := "on"
		if settingBool("audit.mirror") {
			v = "off"
		}
		setSetting("audit.mirror", v)
		showPanel(chatID, "au")
		return ""
	}
	showPanel(chatID, "us")
	return ""
}

func lockdownCmd(chatID int64, _ string) {
	if actor != 0 && roleOf(actor) != roleOwner {
		post(chatID, roleDeniedText, "")
		return
	}
	askConfirm(chatID, "Confirm lockdown: remove all invited users and cancel the invitation?", func() { lockdown(chatID) })
}

func lockdown(chatID int64) {
	if actor != 0 && roleOf(actor) != roleOwner {
		post(chatID, roleDeniedText, "")
		return
	}
	stStopAll("lockdown")
	lvMu.Lock()
	lv := lvCur
	lvMu.Unlock()
	if lv != nil {
		lv.stop("lockdown")
	}
	camStopChat(0)
	lrStopChat(0)
	tssMu.Lock()
	var terms []*termSess
	for _, s := range tssOpen {
		terms = append(terms, s)
	}
	tssMu.Unlock()
	for _, s := range terms {
		safeGo(func() { tssClose(s, "lockdown", 0) })
	}
	clear(askings)
	removed := append([]int64(nil), extraUsers...)
	extraUsers, userRoles, invite.code = nil, map[int64]string{}, ""
	usersSave()
	for _, u := range removed {
		userDropRunning(u)
	}
	pcBeatNow()
	auditf(actor, "lockdown", fmt.Sprintf("removed: %d", len(removed)))
	for _, u := range removed {
		post(u, "🔒 Access was revoked by the owner.", "")
	}
	post(chatID, fmt.Sprintf("🔒 <b>Lockdown of %s done</b>\n\nPeople removed: %d.\nThe invitation was cancelled.", esc(pcSelfName()), len(removed)), "")
}

func inviteTry(m *Message) bool {
	if invite.code == "" || m == nil || m.From == nil || m.Chat.ID != m.From.ID || isUser(m.From.ID) {
		return false
	}
	if time.Since(invite.at) > 10*time.Minute {
		invite.code = ""
		return false
	}
	t := strings.TrimSpace(m.Text)
	if f := strings.Fields(t); len(f) > 0 && (f[0] == "/start" || strings.HasPrefix(f[0], "/start@")) {
		t = strings.Join(f[1:], " ")
	}
	if subtle.ConstantTimeCompare([]byte(t), []byte(invite.code)) != 1 {
		if !isCode(t) {
			return false
		}
		if invite.bad == nil {
			invite.bad = map[int64]int{}
		}
		if invite.bad[m.From.ID] >= 5 {
			return false
		}
		invite.bad[m.From.ID]++
		if invite.fails++; invite.fails >= 30 {
			invite.code = ""
			post(owner, fmt.Sprintf("⚠️ <b>Someone tried to guess the invitation code</b>\n\nLast attempt: <code>%d</code>.\nThe invitation was cancelled.", m.From.ID), "")
			auditf(m.From.ID, "invitation code guessing", "⛔ invitation cancelled")
		}
		return false
	}
	role := roleOperator
	if invite.role == roleViewer {
		role = roleViewer
	}
	invite.code, invite.role = "", ""
	extraUsers = append(extraUsers, m.From.ID)
	userNamesMu.Lock()
	userNames[m.From.ID] = userNameOf(m.From)
	userNamesMu.Unlock()
	if userRoles == nil {
		userRoles = map[int64]string{}
	}
	userRoles[m.From.ID] = role
	usersSave()
	pcBeatNow()
	auditf(m.From.ID, "accepted the invitation", roleName(role))
	post(m.Chat.ID, "✅ <b>Done</b>\n\nYou can now control <b>"+esc(pcSelfName())+"</b> ("+roleName(role)+").\n\n/menu: panel\n/help: help", replyMarkup())
	post(owner, "👥 "+esc(userLabel(m.From.ID))+" joined <b>"+esc(pcSelfName())+"</b> ("+roleName(role)+").\n\nTo see or remove: 🛠 Settings → 👥 Access.", "")
	return true
}

func userDropRunning(id int64) {
	dropped := false
	stMut(func() {
		keep := st.Sched[:0]
		for _, j := range st.Sched {
			if j.By == id {
				dropped = true
				continue
			}
			keep = append(keep, j)
		}
		st.Sched = keep
	})
	if dropped {
		saveState()
	}
	ckDropBy(id)
	scDropBy(id)
	delete(askings, id)
	if bd != nil && bd.askChat == id {
		bd.awaiting = ""
		bdAskDrop()
	}
	for _, j := range runningJobs() {
		if j.chatID == id {
			safeGo(func() { stopJob(j) })
		}
	}
	bnMu.Lock()
	if j := bnJobPtr; j != nil && !j.done && (j.chat == id || j.who == id) {
		j.stop = true
	}
	bnMu.Unlock()
	safeGo(func() { termSessDropChat(id) })
	liveStopChat(id)
	camStopChat(id)
	lrStopChat(id)
	trCancelChat(id)
	stStopChat(id)
}

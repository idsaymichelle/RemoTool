package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

func secUpd(t *testing.T, s string) Update {
	var u Update
	if err := json.Unmarshal([]byte(s), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func secSetup(t *testing.T) *fakeTG {
	f := fake(t)
	initCommands()
	oldSolo := pcSolo.Load()
	pcSolo.Store(true)
	t.Cleanup(func() { pcSolo.Store(oldSolo) })
	oldE, oldR := extraUsers, userRoles
	users, extraUsers, userRoles = []int64{42}, []int64{11, 12}, map[int64]string{11: roleOperator, 12: roleViewer}
	t.Cleanup(func() {
		handMu.Lock()
		extraUsers, userRoles = oldE, oldR
		clear(askings)
		clear(pending)
		handMu.Unlock()
	})
	return f
}

func TestDemotedUserPendingAsk(t *testing.T) {
	secSetup(t)
	ran := false
	handMu.Lock()
	askText(11, "x", "", func(int64, string) { ran = true })
	usersButton0 := func() { actor = 42; usersButton(42, "r:11:viewer"); actor = 0 }
	usersButton0()
	handMu.Unlock()
	if roleOf(11) != roleViewer {
		t.Fatal("not demoted")
	}
	handleUpdate(secUpd(t, `{"update_id":1,"message":{"message_id":5,"from":{"id":11},"chat":{"id":11},"text":"hello"}}`))
	if ran {
		t.Fatal("viewer's text consumed by a pending question created while operator")
	}
}

func TestConfirmOtherUser(t *testing.T) {
	secSetup(t)
	ran := false
	handMu.Lock()
	tok := askConfirmOr(42, "owner thing", func() { ran = true }, nil)
	handMu.Unlock()
	handleUpdate(secUpd(t, `{"update_id":1,"callback_query":{"id":"c","from":{"id":11},"message":{"message_id":1,"chat":{"id":11}},"data":"do:`+tok+`"}}`))
	if ran {
		t.Fatal("operator executed the owner's pending confirmation")
	}
}

func TestDropRunningJobs(t *testing.T) {
	secSetup(t)
	j := &job{id: 9991, chatID: 11}
	jobsMu.Lock()
	jobs[j.id] = j
	jobsMu.Unlock()
	defer func() { jobsMu.Lock(); delete(jobs, j.id); jobsMu.Unlock() }()
	handMu.Lock()
	actor = 42
	usersButton(42, "rm:11")
	actor = 0
	handMu.Unlock()
	j.mu.Lock()
	s := j.stopped
	j.mu.Unlock()
	if !s {
		t.Fatal("removed user's job still running")
	}
}

func TestTaggedButtonRoles(t *testing.T) {
	zzS := secSetup
	zzS(t)
	pcMu.Lock()
	old := pcSelf.ID
	pcSelf.ID = "abc123def"
	pcMu.Unlock()
	defer func() { pcMu.Lock(); pcSelf.ID = old; pcMu.Unlock() }()
	press := func(from int64, data string) {
		handleUpdate(secUpd(t, `{"update_id":1,"callback_query":{"id":"c","from":{"id":`+i64(from)+`},"message":{"message_id":1,"chat":{"id":`+i64(from)+`}},"data":"`+data+`"}}`))
	}
	if d, f := pcCheckTag(11, 0, "@abc123:us:new"); d != "us:new" || f || allowedButton(11, d) {
		t.Fatal("operator may press tagged owner button", d, f)
	}
	if d, _ := pcCheckTag(11, 0, "@abc123:p:more"); !allowedButton(11, d) {
		t.Fatal("operator denied tagged p:more")
	}
	if d, _ := pcCheckTag(12, 0, "@abc123:p:more"); !allowedButton(12, d) {
		t.Fatal("viewer denied tagged p:more")
	}
	if d, _ := pcCheckTag(12, 0, "@abc123:p:in"); allowedButton(12, d) {
		t.Fatal("viewer may open tagged p:in")
	}
	if _, f := pcCheckTag(11, 0, "@:us:new"); !f {
		t.Fatal("empty tag accepted")
	}
	press(11, "@abc123:us:new")
}

func TestViewerScreens(t *testing.T) {
	secSetup(t)
	for _, d := range []string{"p:ts:v:1", "p:mk", "p:as", "p:us", "p:au", "p:log", "p:info", "p:settings", "p:term", "p:d:0", "p:up"} {
		if allowedButton(12, d) {
			t.Fatal("viewer may open", d)
		}
	}
	for _, d := range []string{"p:home", "p:more", "p:status", "p:perf", "p:lv", "p:back", "p:files"} {
		if !allowedButton(12, d) {
			t.Fatal("viewer denied", d)
		}
	}
	if !allowedButton(11, "p:ts:v:1") {
		t.Fatal("operator denied ts")
	}
}

func TestConfirmTokenUnique(t *testing.T) {
	secSetup(t)
	handMu.Lock()
	a := askConfirmOr(42, "a", func() {}, nil)
	b := askConfirmOr(42, "b", func() {}, nil)
	handMu.Unlock()
	if a == b || len(a) < 16 {
		t.Fatal(a, b)
	}
}

func TestAskStaleReplyRejected(t *testing.T) {
	secSetup(t)
	var got string
	handMu.Lock()
	askText(42, "first", "", func(c int64, s string) { got = "A:" + s })
	askings[42].msg = 100
	askText(42, "second", "", func(c int64, s string) { got = "B:" + s })
	askings[42].msg = 101
	old := &Message{MessageID: 100, Text: "✏️ first", From: &User{IsBot: true}}
	if !askConsumeReply(42, "x", old) || got != "" || askings[42] == nil {
		t.Fatal("stale reply was not rejected", got)
	}
	cur := &Message{MessageID: 101, Text: "✏️ second", From: &User{IsBot: true}}
	askConsumeReply(42, "y", cur)
	handMu.Unlock()
	if got != "B:y" {
		t.Fatal(got)
	}
}

func TestViewerBackNotIntoOwnerScreen(t *testing.T) {
	secSetup(t)
	handMu.Lock()
	defer handMu.Unlock()
	oldA := authUser
	defer func() { authUser = oldA }()
	panelChat, panelScreen, panelStack = 42, "ts:p", []string{"home", "ts:v:1"}
	authUser = 12
	panelNav(12, "back")
	if len(panelStack) != 0 || panelScreen == "ts:v:1" {
		t.Fatalf("viewer stepped into %q (stack %v)", panelScreen, panelStack)
	}
	panelChat, panelStack = 12, []string{"ts:v:1"}
	panelNav(12, "back")
	if panelScreen != "home" {
		t.Fatalf("got %q", panelScreen)
	}
}

func TestStaleReplyCodeRefusedCommandRuns(t *testing.T) {
	f := secSetup(t)
	filesDir = t.TempDir()
	handMu.Lock()
	delete(askings, 42)
	handMu.Unlock()
	up := func(text string) Update {
		var u Update
		s := `{"update_id":1,"message":{"message_id":9,"from":{"id":42},"chat":{"id":42},"text":` + strconv.Quote(text) +
			`,"reply_to_message":{"message_id":8,"from":{"id":1,"is_bot":true},"chat":{"id":42},"text":"✏️ Backup password"}}}`
		if err := json.Unmarshal([]byte(s), &u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	handleUpdate(up("secret-password-1"))
	_, calls := f.snapshot()
	if len(calls) == 0 || !strings.Contains(calls[len(calls)-1].Get("text"), "no longer valid") {
		t.Fatalf("stale answer not refused: %v", calls)
	}
	for _, h := range history[42] {
		if strings.Contains(h, "secret-password-1") {
			t.Fatal("a stale answer reached /history")
		}
	}
	n := len(calls)
	handleUpdate(up("/ping"))
	_, calls = f.snapshot()
	for _, c := range calls[n:] {
		if strings.Contains(c.Get("text"), "no longer valid") {
			t.Fatal("a /command typed as a reply was refused")
		}
	}
	if len(calls) == n {
		t.Fatal("/ping produced no answer")
	}
}

func TestUsersLoadMigratesRoleless(t *testing.T) {
	oldE, oldR := extraUsers, userRoles
	t.Cleanup(func() { extraUsers, userRoles = oldE, oldR; usersSave() })
	statePut("users.extra", []int64{5})
	stMut(func() { delete(st.Modules, "users.roles") })
	usersLoad()
	if roleOf(5) != roleOperator {
		t.Fatalf("role %q", roleOf(5))
	}
	var r map[int64]string
	if !stateGet("users.roles", &r) || r[5] != roleOperator {
		t.Fatal("migration not saved")
	}
	userRoles[5] = roleViewer
	usersSave()
	usersLoad()
	if roleOf(5) != roleViewer {
		t.Fatal("migration ran again")
	}
}

func TestFavOwnerOnlyAndHistoryPerUser(t *testing.T) {
	secSetup(t)
	handMu.Lock()
	defer handMu.Unlock()
	oldA := actor
	defer func() { actor = oldA }()
	actor = 11
	favCmd(11, "add Report /set audit.mirror off")
	if _, ok := st.Favorites["Report"]; ok {
		t.Fatal("an operator changed the owner's favourites")
	}
	history[42] = []string{"/owner-secret"}
	defer delete(history, 42)
	if strings.Contains(featHistory(11), "owner-secret") {
		t.Fatal("another user's history is visible")
	}
}

func TestAskPerChat(t *testing.T) {
	secSetup(t)
	handMu.Lock()
	defer handMu.Unlock()
	var got string
	askText(42, "Backup password", "", func(c int64, s string) { got = s })
	askText(12, "Registry path", "", func(int64, string) {})
	if !askConsumeReply(42, "pass-1234", nil) || got != "pass-1234" {
		t.Fatalf("the owner's question was lost: %q", got)
	}
}

func TestViewerBuilderHub(t *testing.T) {
	secSetup(t)
	handMu.Lock()
	old, oldBd := actor, bd
	actor, bd = 12, &bdState{stage: "steps", draft: Scenario{Name: "secret"}}
	text, rows := builderScreen()
	actor, bd = old, oldBd
	handMu.Unlock()
	if kb := fmt.Sprint(rows); strings.Contains(text, "secret") || strings.Contains(kb, "b:") || strings.Contains(kb, "jobs") || !strings.Contains(kb, "p:ck") {
		t.Fatal(text, kb)
	}
}

func TestInviteStartAtBotAndPerChatGuessLimit(t *testing.T) {
	msg := func(id int64, txt string) *Message {
		return &Message{Chat: Chat{ID: id}, From: &User{ID: id}, Text: txt}
	}
	old := invite
	defer func() { invite = old }()
	invite.code, invite.at, invite.fails, invite.bad = "654321", time.Now(), 0, nil
	for i := 0; i < 20; i++ {
		inviteTry(msg(9, "/start 000000"))
	}
	if invite.code == "" {
		t.Fatal("one stranger cancelled the invite")
	}
	if !inviteTry(msg(5, "/start@RemoBot 654321")) || !isUser(5) {
		t.Fatal("/start@bot CODE rejected")
	}
	extraUsers = nil
}

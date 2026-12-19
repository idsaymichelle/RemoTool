package main

import (
	"strings"
	"testing"
)

func roleFixture(t *testing.T) {
	panelDrain()
	oldSolo := pcSolo.Load()
	pcSolo.Store(true)
	t.Cleanup(func() { pcSolo.Store(oldSolo) })
	oldU, oldE, oldR := users, extraUsers, userRoles
	users, extraUsers, userRoles = []int64{1, 2}, []int64{10, 11, 12}, map[int64]string{10: roleViewer, 11: roleOperator}
	t.Cleanup(func() { panelDrain(); users, extraUsers, userRoles = oldU, oldE, oldR })
}

func TestRoleOf(t *testing.T) {
	roleFixture(t)
	for id, want := range map[int64]string{1: roleOwner, 2: roleOwner, 10: roleViewer, 11: roleOperator, 12: roleViewer, 99: "", 0: ""} {
		if got := roleOf(id); got != want {
			t.Errorf("roleOf(%d)=%q want %q", id, got, want)
		}
	}
}

func TestRoleCommandTable(t *testing.T) {
	roleFixture(t)
	for _, c := range []string{"/ps", "/screen", "/status", "/ls", "/win", "/menu"} {
		if !allowed(10, c) {
			t.Errorf("viewer must see %s", c)
		}
	}
	for _, c := range []string{"/kill", "/type", "/key", "/mouse", "/rm", "/run", "/py", "/shutdown", "/cat", "/clip", "/app", "shell", ""} {
		if allowed(10, c) {
			t.Errorf("viewer must not run %q", c)
		}
	}
	for _, c := range []string{"/update", "/uninstall", "/import", "/export", "/log", "/admin", "/lockdown", "/autostart", "/audit", "/UPDATE"} {
		if allowed(11, c) {
			t.Errorf("operator must not run %s", c)
		}
		if !allowed(1, c) {
			t.Errorf("owner must run %s", c)
		}
	}
	for _, c := range []string{"/kill", "/type", "/rm", "/py", "build"} {
		if !allowed(11, c) {
			t.Errorf("operator must run %s", c)
		}
	}
	if allowed(99, "/ping") || !allowed(0, "/shutdown") {
		t.Error("stranger denied / system allowed")
	}
	if allowedArg(11, "/set", "admin.mode on") || !allowedArg(11, "/set", "run.shell ps") || !allowedArg(1, "/set", "admin.mode on") {
		t.Error("/set owner-only settings")
	}
}

func TestRoleButtons(t *testing.T) {
	roleFixture(t)
	viewerOK := []string{"p:home", "p:ap:l:0", "p:files", "a:screen", "a:graph:cpu:1h", "a:health", "lv:go", "lv:s", "lv:t:5"}
	viewerNo := []string{"a:key:enter", "a:kill:1", "a:shutdown", "x:1", "fa:x", "us:new", "do:abc", "ap:r:1", "pr:k:1", "lv:m", "lv:c:3", "sc:run", "tk:k", "au:x"}
	for _, d := range viewerOK {
		if !allowedButton(10, d) {
			t.Errorf("viewer must press %s", d)
		}
	}
	for _, d := range viewerNo {
		if allowedButton(10, d) {
			t.Errorf("viewer must not press %s", d)
		}
	}
	for _, d := range []string{"us:new", "admin:on", "auto:task", "as:x", "au:x", "a:admin:on", "a:uninst:1", "a:set:admin.mode:true"} {
		if allowedButton(11, d) {
			t.Errorf("operator must not press %s", d)
		}
		if !allowedButton(1, d) {
			t.Errorf("owner must press %s", d)
		}
	}
	for _, d := range []string{"a:key:enter", "a:kill:1", "do:abc", "ap:r:1", "a:set:run.shell:ps"} {
		if !allowedButton(11, d) {
			t.Errorf("operator must press %s", d)
		}
	}
	if allowedButton(99, "p:home") {
		t.Error("stranger")
	}
}

func TestRoleFiles(t *testing.T) {
	roleFixture(t)
	if allowedFile(10, "") || allowedFile(10, "/update") {
		t.Error("viewer writes files")
	}
	if allowedFile(11, "/update") || allowedFile(11, " /import x") || !allowedFile(11, "") {
		t.Error("operator file rules")
	}
	if !allowedFile(1, "/update") || !allowedFile(1, "/import") {
		t.Error("owner file rules")
	}
}

func TestRoleScreensOwnerOnly(t *testing.T) {
	roleFixture(t)
	handMu.Lock()
	defer handMu.Unlock()
	old := authUser
	defer func() { authUser = old }()
	authUser = 11
	denied, _ := usersScreen("")
	if !strings.Contains(denied, "owner") {
		t.Error("operator sees users screen")
	}
	if t2, _ := auditScreen(""); !strings.Contains(t2, "owner") {
		t.Error("operator sees audit")
	}
	authUser = 1
	if t1, rows := usersScreen(""); t1 == denied {
		t.Error("owner blocked")
	} else {
		apCheckRows(t, "us", rows)
	}
	if _, rows := usersScreen("new"); len(rows) != 2 {
		t.Error("invite screen")
	}
}

func TestInviteRoleAndLockdown(t *testing.T) {
	fake(t)
	roleFixture(t)
	handMu.Lock()
	defer handMu.Unlock()
	oldA := actor
	defer func() { actor, invite.code, invite.role = oldA, "", "" }()
	actor = 1
	extraUsers, userRoles = nil, map[int64]string{}
	usersButton(42, "new:viewer")
	if invite.code == "" || invite.role != roleOperator {
		t.Fatalf("invite %+v", invite)
	}
	msg := &Message{Text: "/start " + invite.code, Chat: Chat{ID: 7}, From: &User{ID: 7}}
	if !inviteTry(msg) || roleOf(7) != roleOperator {
		t.Fatal("operator invite")
	}
	usersButton(42, "r:7:viewer")
	if roleOf(7) != roleViewer {
		t.Error("role change")
	}
	usersButton(42, "r:1:viewer")
	if roleOf(1) != roleOwner {
		t.Error("owner demoted")
	}
	invite.code = "123456"
	lockdown(42)
	if len(extraUsers) != 0 || roleOf(7) != "" || invite.code != "" {
		t.Errorf("lockdown left state: %v %v", extraUsers, invite.code)
	}
	actor = 7
	extraUsers = []int64{7}
	lockdown(42)
	if len(extraUsers) != 1 {
		t.Error("non-owner lockdown")
	}
}

func TestRolesNoBypassViaSchedOrRestore(t *testing.T) {
	handMu.Lock()
	defer handMu.Unlock()
	oldU, oldE, oldR, oldA, oldS := users, extraUsers, userRoles, actor, st.Sched
	defer func() {
		users, extraUsers, userRoles, actor = oldU, oldE, oldR, oldA
		stMut(func() { st.Sched = oldS })
	}()
	users, extraUsers, userRoles = []int64{1}, []int64{2}, map[int64]string{}
	actor = 2
	before := len(st.Sched)
	if r := addSched("1m /uninstall", false); r != roleDeniedText || len(st.Sched) != before {
		t.Fatalf("operator scheduled an owner-only command: %q", r)
	}
	if allowedFile(2, "/restore secret") {
		t.Fatal("operator may restore a backup")
	}
	if !allowedFile(1, "/restore secret") {
		t.Fatal("owner may not restore")
	}
}

func TestViewerCannotActViaArgs(t *testing.T) {
	panelDrain()
	handMu.Lock()
	defer handMu.Unlock()
	oldU, oldE, oldR := users, extraUsers, userRoles
	defer func() { users, extraUsers, userRoles = oldU, oldE, oldR }()
	users, extraUsers, userRoles = []int64{1}, []int64{3}, map[int64]string{3: roleViewer}
	for _, c := range [][2]string{{"/win", "close 3"}, {"/win", "min 1"}, {"/ls", `C:\Users`}} {
		if allowedArg(3, c[0], c[1]) {
			t.Errorf("viewer may run %s %s", c[0], c[1])
		}
	}
	for _, c := range [][2]string{{"/win", ""}, {"/win", "list"}, {"/ls", ""}} {
		if !allowedArg(3, c[0], c[1]) {
			t.Errorf("viewer may not look: %s %s", c[0], c[1])
		}
	}
	if allowedButton(3, "p:d:2") || allowedButton(3, "p:up") {
		t.Error("viewer may move the shared working folder")
	}
	if !allowedArg(1, "/win", "close 3") {
		t.Error("owner blocked")
	}
}

func TestFileTagStable(t *testing.T) {
	if fileTag(`C:\a\b.txt`) != fileTag(`c:\A\B.TXT`) || fileTag(`C:\a\b.txt`) == fileTag(`C:\a\c.txt`) {
		t.Fatal("fileTag must be case-insensitive and differ per path")
	}
}

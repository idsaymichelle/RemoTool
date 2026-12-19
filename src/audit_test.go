package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var farFuture = time.Now().Add(100 * 365 * 24 * time.Hour)

func TestAuditRing(t *testing.T) {
	auditMu.Lock()
	auditRing = nil
	auditMu.Unlock()
	for i := 0; i < auditMax+50; i++ {
		auditf(int64(i), fmt.Sprintf("cmd%d", i), "ok")
	}
	if len(auditRing) != auditMax {
		t.Fatalf("ring %d", len(auditRing))
	}
	l := auditLast(3)
	if len(l) != 3 || l[0].Action != fmt.Sprintf("cmd%d", auditMax+49) || l[2].Action != fmt.Sprintf("cmd%d", auditMax+47) {
		t.Fatalf("order %+v", l)
	}
	if auditRing[0].Action != "cmd50" {
		t.Errorf("oldest %s", auditRing[0].Action)
	}
	auditf(1, strings.Repeat("я", 500), strings.Repeat("x", 500))
	if e := auditLast(1)[0]; len([]rune(e.Action)) > 80 || len([]rune(e.Res)) > 60 {
		t.Error("not truncated")
	}
}

func TestAuditWorthAndScreen(t *testing.T) {
	roleFixture(t)
	if auditCmdWorth(1, "/ps") || !auditCmdWorth(1, "/shutdown") || !auditCmdWorth(11, "/ps") || !auditCmdWorth(1, "dir") {
		t.Error("worth")
	}
	if auditButtonWorth(1, "p:home") || !auditButtonWorth(1, "a:unjob:1") || !auditButtonWorth(1, "a:admin:on") || auditButtonWorth(1, "a:screen") || !auditButtonWorth(11, "p:home") {
		t.Error("button worth")
	}
	old := authUser
	defer func() { authUser = old }()
	authUser = 1
	auditf(11, "/kill", "⛔ no permission")
	text, rows := auditScreen("")
	if !strings.Contains(text, "/kill") || len(text) > 4000 {
		t.Errorf("screen %q", text)
	}
	apCheckRows(t, "au", rows)
	for _, ln := range strings.Split(text, "\n") {
		if strings.HasPrefix(ln, "<code>") && len([]rune(ln)) > 60 {
			t.Errorf("wide line %q", ln)
		}
	}
}

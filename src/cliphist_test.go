package main

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func chFixture(t *testing.T, text *string) {
	oR, oW, oS, oD, oE := chRead, chWrite, chIsSecret, chDataDir, chEnabled
	d := t.TempDir()
	chDataDir = func() string { return d }
	chRead = func() (string, error) { return *text, nil }
	chItems, chIgnore = nil, time.Time{}
	t.Cleanup(func() {
		chMu.Lock()
		chItems = nil
		chRead, chWrite, chIsSecret, chDataDir, chEnabled = oR, oW, oS, oD, oE
		chMu.Unlock()
	})
}

func TestChHistory(t *testing.T) {
	cur := "a"
	chFixture(t, &cur)
	chOnChange()
	chOnChange()
	if len(chItems) != 1 {
		t.Fatal(len(chItems))
	}
	for i := 0; i < 120; i++ {
		cur = strings.Repeat("x", i+1)
		chOnChange()
	}
	if len(chItems) != 100 || len(chItems[0].Text) != 120 {
		t.Fatal(len(chItems))
	}
	cur = strings.Repeat("я", 20000)
	chOnChange()
	if s := chItems[0].Text; len(s) > chMaxText+40 || !strings.HasSuffix(s, "[truncated]") {
		t.Fatal(len(s))
	}
	n := len(chItems)
	chIsSecret = func() bool { return true }
	cur = "secret"
	chOnChange()
	cur = "  \n"
	chIsSecret = func() bool { return false }
	chOnChange()
	if len(chItems) != n {
		t.Fatal("secret/empty recorded")
	}
}

func TestChOwnAndRoundTrip(t *testing.T) {
	cur := "own"
	chFixture(t, &cur)
	var mu sync.Mutex
	var set string
	chWrite = func(s string) error { mu.Lock(); set = s; mu.Unlock(); return nil }
	if err := chSetFromBot("own"); err != nil || set != "own" {
		t.Fatal(err)
	}
	chOnChange()
	if len(chItems) != 0 {
		t.Fatal("own change recorded")
	}
	chOnChange()
	cur = "<b>two</b>"
	chOnChange()
	if len(chItems) != 2 {
		t.Fatal(chItems)
	}
	os.WriteFile(chPath(), []byte("[]"), 0o600)
	chLoad()
	if _, err := os.Stat(chPath()); err == nil {
		t.Fatal("clipboard.json kept")
	}
	html, rows := chScreen()
	if !strings.Contains(html, "&lt;b&gt;") || len(rows) != 2 || rows[1][0]["callback_data"] != "ch:file" {
		t.Fatal(html, rows)
	}
	if rows[0][0]["callback_data"] != "ch:send:"+strconv.FormatInt(chItems[0].ID, 10) {
		t.Fatal(rows[0])
	}
	mu.Lock()
	set = ""
	mu.Unlock()
	if chButton(1, rows[0][0]["callback_data"]) != "📤 Sent to the chat" || set != "" || chButton(1, "ch:send:9") != "Entry not found" {
		t.Fatal("send: the entry goes to the chat, the PC clipboard is not touched")
	}
	chWrite = func(string) error { return errors.New("x") }
	chButton(1, "ch:clear")
	if len(chItems) != 0 {
		t.Fatal("clear")
	}
}

func TestChIDsSecret(t *testing.T) {
	cur := "one"
	chFixture(t, &cur)
	chOnChange()
	cur = "two"
	chOnChange()
	if chItems[0].ID == chItems[1].ID || chItems[0].ID < chItems[1].ID {
		t.Fatal("ids", chItems)
	}
	oldID := chItems[1].ID
	if _, err := os.Stat(chPath()); err == nil {
		t.Fatal("history written to disk")
	}
	cur = "three"
	chOnChange()
	chMu.Lock()
	i := chFindLocked(oldID)
	chMu.Unlock()
	if i != 2 || chItems[i].Text != "one" {
		t.Fatal(i)
	}
	chIsSecret = func() bool { return true }
	if html, _ := chScreen(); !strings.Contains(html, "🔒") || strings.Contains(html, "three</blockquote>") {
		t.Fatal(html)
	}
}

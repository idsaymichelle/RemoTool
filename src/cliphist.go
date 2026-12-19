package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type chEntry struct {
	ID   int64     `json:"ID"`
	T    time.Time `json:"T"`
	Text string    `json:"Text"`
}

const (
	chMax     = 100
	chMaxText = 10 << 10
)

var (
	chDataDir  = func() string { return filesDir }
	chRead     = clipGet
	chWrite    = clipSet
	chIsSecret = func() bool { return false }
	chEnabled  = func() bool { return true }

	chMu     sync.Mutex
	chItems  []chEntry
	chIgnore time.Time
	chLastID int64
)

func chNewID() int64 {
	id := time.Now().UnixNano()
	if id <= chLastID {
		id = chLastID + 1
	}
	chLastID = id
	return id
}

func chCleanup() {
	m, _ := filepath.Glob(filepath.Join(filesDir, "clipboard-*.txt"))
	for _, p := range m {
		os.Remove(p)
	}
}

func chFindLocked(id int64) int {
	for i, e := range chItems {
		if e.ID == id {
			return i
		}
	}
	return -1
}

func chPath() string { return filepath.Join(chDataDir(), "clipboard.json") }

func chOnChange() {
	if !chEnabled() {
		return
	}
	chMu.Lock()
	own := time.Now().Before(chIgnore)
	chIgnore = time.Time{}
	chMu.Unlock()
	if own {
		return
	}
	if chIsSecret() {
		return
	}
	var text string
	var err error
	for i := 0; i < 3; i++ {
		time.Sleep(150 * time.Millisecond)
		if text, err = chRead(); err == nil {
			break
		}
	}
	if err != nil || strings.TrimSpace(text) == "" || chIsSecret() {
		return
	}
	if len(text) > chMaxText {
		text = text[:chMaxText]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		text += "\n… [truncated]"
	}
	chMu.Lock()
	defer chMu.Unlock()
	if len(chItems) > 0 && chItems[0].Text == text {
		return
	}
	chItems = append([]chEntry{{chNewID(), time.Now(), text}}, chItems...)
	if len(chItems) > chMax {
		chItems = chItems[:chMax]
	}
}

func chSetFromBot(text string) error {
	chMu.Lock()
	chIgnore = time.Now().Add(5 * time.Second)
	chMu.Unlock()
	err := chWrite(text)
	if err != nil {
		chMu.Lock()
		chIgnore = time.Time{}
		chMu.Unlock()
	}
	return err
}

func chLoad() {
	p := chPath()
	os.Remove(p)
	os.Remove(p + ".bak")
}

func chPreview(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func chScreen() (string, [][]map[string]string) {
	var cur string
	secret := chIsSecret()
	if !secret {
		cur, _ = chRead()
	}
	if r := []rune(cur); len(r) > 1000 {
		cur = string(r[:1000]) + "…"
	}
	var sb strings.Builder
	sb.WriteString("📋 <b>Clipboard</b>\n")
	if secret {
		sb.WriteString("<i>🔒 hidden: looks like a password</i>\n")
	} else if strings.TrimSpace(cur) == "" {
		sb.WriteString("<i>empty</i>\n")
	} else {
		sb.WriteString("<blockquote expandable>" + esc(cur) + "</blockquote>\n")
	}
	chMu.Lock()
	items := append([]chEntry(nil), chItems[:min(len(chItems), 10)]...)
	chMu.Unlock()
	sb.WriteString("\nHistory:")
	if len(items) == 0 {
		sb.WriteString(" empty so far")
	}
	var rows [][]map[string]string
	var row []map[string]string
	for i, e := range items {
		fmt.Fprintf(&sb, "\n%d. %s  %s", i+1, e.T.Format("15:04"), esc(chPreview(e.Text, 40)))
		row = append(row, btn("📤 "+strconv.Itoa(i+1), "ch:send:"+strconv.FormatInt(e.ID, 10)))
		if len(row) == 5 {
			rows, row = append(rows, row), nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	rows = append(rows, []map[string]string{btn("📄 As file", "ch:file"), btn("🗑 Clear", "ch:clear")})
	return sb.String(), rows
}

func chButton(chatID int64, data string) string {
	switch {
	case strings.HasPrefix(data, "ch:send:"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(data, "ch:send:"), 10, 64)
		chMu.Lock()
		var text string
		i := chFindLocked(id)
		ok := i >= 0
		if ok {
			text = chItems[i].Text
		}
		chMu.Unlock()
		if !ok {
			return "Entry not found"
		}
		return chSendText(chatID, text)
	case data == "ch:file":
		chMu.Lock()
		var sb strings.Builder
		for _, e := range chItems {
			sb.WriteString(e.T.Format("2006-01-02 15:04:05") + "\n" + e.Text + "\n\n----------\n\n")
		}
		empty := len(chItems) == 0
		chMu.Unlock()
		if empty {
			return "History is empty"
		}
		os.MkdirAll(filesDir, 0o700)
		f, err := os.CreateTemp(filesDir, "clipboard-history-*.txt")
		if err != nil {
			return "Error: " + err.Error()
		}
		p := f.Name()
		_, err = f.WriteString(sb.String())
		f.Close()
		if err != nil {
			os.Remove(p)
			return "Error: " + err.Error()
		}
		safeGo(func() {
			defer os.Remove(p)
			sendFile("sendDocument", "document", chatID, p, "")
		})
		return "📄 Sending the file"
	case data == "ch:clear":
		chMu.Lock()
		chItems = nil
		chMu.Unlock()
		return "🗑 History cleared"
	}
	return ""
}

func chSendText(chatID int64, text string) string {
	if h := "<pre>" + esc(text) + "</pre>"; len(h) <= 3900 {
		post(chatID, h, "")
		return "📤 Sent to the chat"
	}
	os.MkdirAll(filesDir, 0o700)
	f, err := os.CreateTemp(filesDir, "clipboard-*.txt")
	if err != nil {
		return "Error: " + err.Error()
	}
	p := f.Name()
	_, err = f.WriteString(text)
	f.Close()
	if err != nil {
		os.Remove(p)
		return "Error: " + err.Error()
	}
	safeGo(func() {
		defer os.Remove(p)
		sendFile("sendDocument", "document", chatID, p, "")
	})
	return "📤 Sending as a file"
}

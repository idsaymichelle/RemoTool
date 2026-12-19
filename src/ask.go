package main

import (
	"strings"
	"time"
)

var (
	extScreens = map[string]func(arg string) (string, kbRows){}
	extButtons = map[string]func(chatID int64, rest string) string{}
)

type askState struct {
	f      func(chatID int64, text string)
	at     time.Time
	role   string
	msg    int64
	prompt string
	keep   bool
	slash  bool
}

var (
	askings = map[int64]*askState{}
	askCur  *askState
	askIn   int64
)

func init() {
	extButtons["ask"] = func(chatID int64, rest string) string {
		if rest == "x" {
			if a := askings[chatID]; a != nil && (a.msg == cbMsg || a.msg == 0) {
				askCancel(chatID)
			}
			askDel(chatID, cbMsg)
			return "Cancelled"
		}
		return ""
	}
}

func askCancel(chatID int64) {
	a := askings[chatID]
	if a == nil {
		return
	}
	delete(askings, chatID)
	askDel(chatID, a.msg)
}

func askDel(chatID, msg int64) {
	if msg != 0 {
		enqueue(&outQ, "deleteMessage", map[string]string{"chat_id": i64(chatID), "message_id": i64(msg)}, false)
	}
}

func askRetry(chatID int64, why string) {
	a := askCur
	if a == nil {
		post(chatID, why, "")
		return
	}
	askSend(chatID, &askState{f: a.f, role: a.role, prompt: a.prompt, keep: a.keep, slash: a.slash}, why+"\n\n"+a.prompt)
}

func askText(chatID int64, prompt, placeholder string, f func(chatID int64, text string)) {
	_ = placeholder
	askSend(chatID, &askState{f: f, role: roleOf(chatID), prompt: prompt}, prompt)
}

func askTextKeep(chatID int64, prompt string, f func(chatID int64, text string)) {
	askSend(chatID, &askState{f: f, role: roleOf(chatID), prompt: prompt, keep: true}, prompt)
}

func askCmd(chatID int64, prompt string, f func(chatID int64, text string)) {
	askSend(chatID, &askState{f: f, role: roleOf(chatID), prompt: prompt, slash: true}, prompt)
}

func askSend(chatID int64, a *askState, text string) {
	if old := askings[chatID]; old != nil {
		askDel(chatID, old.msg)
	}
	a.at = time.Now()
	askings[chatID] = a
	kb := kbJSON(kbRows{{btn("✖ Cancel", "ask:x")}})
	reply := push(&outQ, "sendMessage", msgParams(chatID, "✏️ "+text, kb), true)
	safeGo(func() {
		id := msgIDOf(<-reply)
		handMu.Lock()
		defer handMu.Unlock()
		if askings[chatID] == a {
			a.msg = id
		} else {
			askDel(chatID, id)
		}
	})
}

func askConsumeReply(chatID int64, text string, reply *Message, inMsg ...int64) bool {
	a := askings[chatID]
	if a == nil {
		return false
	}
	if time.Since(a.at) > 10*time.Minute || roleOf(chatID) != a.role || roleOf(chatID) == "" {
		delete(askings, chatID)
		askDel(chatID, a.msg)
		return false
	}
	if reply != nil && reply.From != nil && reply.From.IsBot && strings.HasPrefix(reply.Text, "✏️") && a.msg != 0 && reply.MessageID != a.msg {
		post(chatID, "⚠️ This answers an older question. Answer the latest one or start again.", "")
		return true
	}
	delete(askings, chatID)
	t := strings.TrimSpace(text)
	if _, key := replyKeys[t]; key || (strings.HasPrefix(t, "/") && !a.slash) {
		askDel(chatID, a.msg)
		return false
	}
	askDel(chatID, a.msg)
	askIn = 0
	for _, id := range inMsg {
		if a.keep {
			askIn = id
		} else {
			askDel(chatID, id)
		}
	}
	askCur = a
	a.f(chatID, t)
	askCur, askIn = nil, 0
	return true
}

func askReplyCmd(m *Message) string {
	if m == nil || m.ReplyTo == nil || m.ReplyTo.From == nil || !m.ReplyTo.From.IsBot {
		return ""
	}
	for prefix, cmd := range map[string]string{"✏️ Код на cmd": "/cmd", "✏️ Код на PowerShell": "/pwsh", "✏️ Код на Python": "/py", "✏️ Code for cmd": "/cmd", "✏️ Code for PowerShell": "/pwsh", "✏️ Code for Python": "/py"} {
		if strings.HasPrefix(m.ReplyTo.Text, prefix) {
			return cmd
		}
	}
	return ""
}

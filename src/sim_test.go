package main

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type simMsg struct {
	id      int64
	user    bool
	kind    string
	text    string
	kb      [][]map[string]string
	deleted bool
	edits   int
}

type simTG struct {
	slow   time.Duration
	mu     sync.Mutex
	next   int64
	msgs   []*simMsg
	events []string
}

func (s *simTG) find(id int64) *simMsg {
	for _, m := range s.msgs {
		if m.id == id {
			return m
		}
	}
	return nil
}

func (s *simTG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	var v url.Values
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		r.ParseMultipartForm(32 << 20)
		v = r.MultipartForm.Value
	} else {
		b, _ := io.ReadAll(r.Body)
		v, _ = url.ParseQuery(string(b))
	}
	kb := func() [][]map[string]string {
		var k struct {
			Inline [][]map[string]string `json:"inline_keyboard"`
		}
		json.Unmarshal([]byte(v.Get("reply_markup")), &k)
		return k.Inline
	}
	if method == "editMessageText" && s.slow > 0 {
		time.Sleep(s.slow)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.ParseInt(v.Get("message_id"), 10, 64)
	switch method {
	case "sendMessage", "sendPhoto", "sendDocument", "sendVideo", "sendAudio", "sendAnimation":
		s.next++
		m := &simMsg{id: s.next, kind: strings.ToLower(strings.TrimPrefix(method, "send")), text: v.Get("text") + v.Get("caption"), kb: kb()}
		if m.kind == "message" {
			m.kind = "text"
		}
		s.msgs = append(s.msgs, m)
		fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"chat":{"id":42}}}`, m.id)
		return
	case "editMessageText", "editMessageCaption", "editMessageMedia", "editMessageReplyMarkup":
		m := s.find(id)
		if m == nil || m.deleted {
			w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`))
			return
		}
		if method == "editMessageText" {
			m.text = v.Get("text")
		} else if c := v.Get("caption"); c != "" || method == "editMessageCaption" {
			m.text = c
		}
		if method == "editMessageMedia" {
			var md map[string]string
			json.Unmarshal([]byte(v.Get("media")), &md)
			m.text = md["caption"]
		}
		if v.Get("reply_markup") != "" || method == "editMessageText" {
			m.kb = kb()
		}
		m.edits++
	case "deleteMessage":
		if m := s.find(id); m != nil {
			m.deleted = true
			s.events = append(s.events, fmt.Sprintf("message #%d deleted", id))
		}
	case "answerCallbackQuery":
		if t := v.Get("text"); t != "" {
			s.events = append(s.events, "toast: "+t)
		}
	case "getFile":
		fmt.Fprintf(w, `{"ok":true,"result":{"file_id":%q,"file_path":"f/%s","file_size":5}}`, v.Get("file_id"), v.Get("file_id"))
		return
	}
	w.Write([]byte(`{"ok":true,"result":true}`))
}

func simPlain(s string) string {
	r := strings.NewReplacer("<b>", "**", "</b>", "**", "<i>", "_", "</i>", "_", "<code>", "`", "</code>", "`", "<pre>", "\n```\n", "</pre>", "\n```\n")
	s = r.Replace(s)
	s = regexp.MustCompile(`<[^>]+>`).ReplaceAllString(s, "")
	return html.UnescapeString(s)
}

type simRun struct {
	t   *testing.T
	tg  *simTG
	out strings.Builder
	upd int64
}

func (r *simRun) settle() {
	time.Sleep(150 * time.Millisecond)
	panelDrain()
	time.Sleep(150 * time.Millisecond)
	panelDrain()
}

func (r *simRun) userMsg(kind, text string, extra map[string]any) {
	r.tg.mu.Lock()
	r.tg.next++
	id := r.tg.next
	r.tg.msgs = append(r.tg.msgs, &simMsg{id: id, user: true, kind: kind, text: text})
	r.tg.mu.Unlock()
	m := map[string]any{"message_id": id, "date": time.Now().Unix(), "from": map[string]any{"id": 42}, "chat": map[string]any{"id": 42}}
	if kind == "text" {
		m["text"] = text
	}
	for k, v := range extra {
		m[k] = v
	}
	r.upd++
	b, _ := json.Marshal(map[string]any{"update_id": r.upd, "message": m})
	var u Update
	json.Unmarshal(b, &u)
	handleUpdate(u)
}

func (r *simRun) step(what string, do func()) {
	do()
	r.settle()
	r.snapshot(what)
}

func (r *simRun) send(text string) {
	r.step("User sends: "+text, func() { r.userMsg("text", text, nil) })
}

func (r *simRun) sendFile(kind, name string, size int) {
	r.userMsg(kind, name, map[string]any{kind: map[string]any{"file_id": "F" + name, "file_name": name, "file_size": size, "duration": 5}})
}

func (r *simRun) tap(label string) {
	r.tg.mu.Lock()
	var msg *simMsg
	var data string
	for _, exact := range []bool{true, false} {
		for i := len(r.tg.msgs) - 1; i >= 0 && msg == nil; i-- {
			m := r.tg.msgs[i]
			if m.deleted {
				continue
			}
			for _, row := range m.kb {
				for _, b := range row {
					t := b["text"]
					hit := strings.Contains(t, label)
					if exact {
						_, rest, _ := strings.Cut(t, " ")
						hit = t == label || rest == label
					}
					if hit && b["callback_data"] != "" && msg == nil {
						msg, data = m, b["callback_data"]
					}
				}
			}
		}
		if msg != nil {
			break
		}
	}
	r.tg.mu.Unlock()
	if msg == nil && label == "Menu" {
		r.out.WriteString("\n> (no Menu button on screen: the user types /menu)\n")
		r.send("/menu")
		return
	}
	if msg == nil {
		r.out.WriteString("\n> ⚠️ SIM: no button \"" + label + "\" visible — step skipped\n")
		return
	}
	r.step(fmt.Sprintf("User taps \"%s\" (on message #%d)", label, msg.id), func() {
		r.upd++
		txt := msg.text
		if msg.kind != "text" {
			txt = ""
		}
		handleUpdate(Update{UpdateID: r.upd, CallbackQuery: &CallbackQuery{ID: "cb", From: User{ID: 42}, Data: data,
			Message: &Message{MessageID: msg.id, Chat: Chat{ID: 42}, Text: txt}}})
	})
}

func (r *simRun) title(s string) { r.out.WriteString("\n\n## " + s + "\n") }

func (r *simRun) snapshot(what string) {
	r.tg.mu.Lock()
	defer r.tg.mu.Unlock()
	fmt.Fprintf(&r.out, "\n### %s\n", what)
	if len(r.tg.events) > 0 {
		r.out.WriteString("Events: " + strings.Join(r.tg.events, "; ") + "\n")
		r.tg.events = nil
	}
	var vis []*simMsg
	for _, m := range r.tg.msgs {
		if !m.deleted {
			vis = append(vis, m)
		}
	}
	if len(vis) > 5 {
		fmt.Fprintf(&r.out, "_(%d older messages above)_\n", len(vis)-5)
		vis = vis[len(vis)-5:]
	}
	handMu.Lock()
	pm := panelMsg
	handMu.Unlock()
	r.out.WriteString("Chat screen (bottom = newest):\n```\n")
	for _, m := range vis {
		who := "BOT"
		if m.user {
			who = "YOU"
		}
		tag := ""
		if m.id == pm {
			tag = " [PANEL]"
		}
		if m.edits > 0 {
			tag += " (edited)"
		}
		fmt.Fprintf(&r.out, "── #%d %s %s%s\n", m.id, who, m.kind, tag)
		if strings.HasPrefix(m.text, pcHeader) {
			r.out.WriteString("(the pinned PC-registry service message; in the real chat it is created once, pinned and then edited in place)\n")
			continue
		}
		if t := strings.TrimSpace(simPlain(m.text)); t != "" {
			r.out.WriteString(t + "\n")
		}
		for _, row := range m.kb {
			var cells []string
			for _, b := range row {
				cells = append(cells, "["+b["text"]+"]")
			}
			r.out.WriteString(strings.Join(cells, " ") + "\n")
		}
	}
	r.out.WriteString("```\n")
}

func simStart(t *testing.T) *simRun {
	tg := &simTG{}
	srv := httptest.NewServer(tg)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { apIdleWait(t) })
	panelDrain()
	api, fileBase, owner, users = srv.URL+"/botT", srv.URL+"/file/bot", 42, []int64{42}
	setToken("T")
	filesDir = t.TempDir()
	initCommands()
	handMu.Lock()
	cwd = t.TempDir()
	resetPanel(42)
	panelMsg, panelChat, panelScreen = 0, 0, ""
	handMu.Unlock()
	chatTopMu.Lock()
	delete(chatTop, 42)
	chatTopMu.Unlock()
	panelFollowOn.Store(true)
	t.Cleanup(func() { panelFollowOn.Store(false) })
	pcMu.Lock()
	oldSelf, oldMem, oldHave := pcSelf, pcMem, pcHave
	now := time.Now().Unix()
	pcSelf = pcLocal{ID: "aa11aa11", Name: "virtual"}
	pcMem = pcReg{Active: "aa11aa11", PCs: []pcEntry{
		{ID: "aa11aa11", Name: "virtual", Seen: now, Ver: version},
		{ID: "bb22bb22", Name: "office", Seen: now, Ver: version},
		{ID: "cc33cc33", Name: "test lap", Seen: now - 14*3600, Ver: version},
	}}
	pcHave = true
	pcMu.Unlock()
	t.Cleanup(func() { pcMu.Lock(); pcSelf, pcMem, pcHave = oldSelf, oldMem, oldHave; pcMu.Unlock() })

	return &simRun{t: t, tg: tg}
}

func TestSimFavAdd(t *testing.T) {
	r := simStart(t)
	stMut(func() { delete(st.Favorites, "Disk") })
	t.Cleanup(func() { stMut(func() { delete(st.Favorites, "Disk") }) })
	r.send("/menu")
	r.tap("Automation")
	r.tap("Quick")
	r.tap("Add")
	r.send("Disk")
	r.send("/df")
	handMu.Lock()
	got, scr := st.Favorites["Disk"], panelScreen
	handMu.Unlock()
	if got != "/df" || scr != "fav" {
		t.Fatalf("favorite %q, screen %q\n%s", got, scr, r.out.String())
	}
	r.tap("⋯")
	r.tap("Delete")
	r.tap("Yes")
	handMu.Lock()
	_, still := st.Favorites["Disk"]
	scr = panelScreen
	handMu.Unlock()
	if still || scr != "fav" {
		t.Fatalf("after delete: kept=%v screen %q\n%s", still, scr, r.out.String())
	}
}

func TestSimFastTaps(t *testing.T) {
	r := simStart(t)
	r.send("/menu")
	r.settle()
	r.tg.mu.Lock()
	r.tg.slow = 300 * time.Millisecond
	before := 0
	for _, m := range r.tg.msgs {
		before += m.edits
	}
	r.tg.mu.Unlock()
	var panel int64
	handMu.Lock()
	panel = panelMsg
	handMu.Unlock()
	for i, sc := range []string{"more", "settings", "more", "settings", "more"} {
		r.upd++
		handleUpdate(Update{UpdateID: r.upd, CallbackQuery: &CallbackQuery{ID: fmt.Sprint("cb", i), From: User{ID: 42}, Data: "p:" + sc,
			Message: &Message{MessageID: panel, Chat: Chat{ID: 42}}}})
	}
	panelDrain()
	r.tg.mu.Lock()
	defer r.tg.mu.Unlock()
	after := 0
	var last string
	for _, m := range r.tg.msgs {
		after += m.edits
		if m.id == panel {
			last = m.text
		}
	}
	if after-before > 2 || !strings.Contains(last, "More") {
		var l []string
		for _, m := range r.tg.msgs {
			l = append(l, fmt.Sprintf("#%d del=%v ed=%d %.20q", m.id, m.deleted, m.edits, m.text))
		}
		t.Fatalf("%d edits sent, last panel text %q, panel #%d, events %v\n%s\n%s", after-before, last, panel, r.tg.events, strings.Join(l, "\n"), r.out.String())
	}
}

func TestSimChat(t *testing.T) {
	out := os.Getenv("RT_SIM_OUT")
	if out == "" {
		t.Skip("set RT_SIM_OUT to write the chat simulation")
	}
	r := simStart(t)
	tg := r.tg
	_ = tg
	r.out.WriteString("# RemoTool chat simulation\n\nPlatform note: generated on macOS; Windows-only features answer \"Windows only\" or fail to capture — judge the flow and texts, not those errors.\n")

	r.title("1. First contact and the home screen")
	r.send("/start")
	r.tap("Status")
	r.tap("Back")
	r.tap("Screenshot")

	r.title("2. Live screen")
	r.tap("Screen")
	r.tap("Start")
	r.tap("Stream to a channel")
	r.tap("Back")

	r.title("3. Files: upload several files")
	r.tap("Menu")
	r.tap("Files")
	r.tap("Upload")
	r.tap("Cancel")
	r.tap("Upload")
	r.step("User sends three documents at once (report.pdf, photo.png, setup.exe)", func() {
		r.sendFile("document", "report.pdf", 1200)
		r.sendFile("document", "photo.png", 800)
		r.sendFile("document", "setup.exe", 5000)
		time.Sleep(fiBatchGap + 300*time.Millisecond)
	})
	r.tap("Save here")
	r.step("User sends one program (tool.exe)", func() {
		r.sendFile("document", "tool.exe", 3000)
		time.Sleep(fiBatchGap + 300*time.Millisecond)
	})
	r.tap("Cancel")

	r.title("4. A photo and a voice message")
	r.step("User sends a photo", func() {
		r.userMsg("photo", "photo", map[string]any{"photo": []map[string]any{{"file_id": "Pph", "file_size": 900}}})
	})
	r.tap("Save")
	r.tap("Cancel")
	r.step("User records a voice message", func() { r.sendFile("voice", "voice.ogg", 4000) })

	r.title("5. Input and mouse")
	r.tap("Menu")
	r.tap("Input")
	r.tap("Mouse")
	r.tap("Back")

	r.title("6. My PCs")
	r.tap("Menu")
	r.tap("My PCs")
	r.tap("office")
	r.tap("Back")
	r.tap("test lap")
	r.tap("Rename")
	r.send("old laptop")
	r.tap("Remove")
	r.tap("Forget only")
	r.tap("No")

	r.title("7. Uninstall from Settings")
	r.tap("Menu")
	r.tap("Settings")
	r.tap("Uninstall")
	r.tap("Uninstall")
	r.tap("No")

	r.title("8. Command and terminal sessions")
	r.tap("Menu")
	r.tap("Command")
	r.tap("Sessions")
	r.tap("Back")
	r.tap("History")

	r.title("9. Media, Power, More, Help")
	r.tap("Menu")
	r.tap("Media")
	r.tap("Menu")
	r.tap("Power")
	r.tap("Menu")
	r.tap("More")
	r.tap("Help")

	if err := os.WriteFile(filepath.Clean(out), []byte(r.out.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSimBackUp(t *testing.T) {
	r := simStart(t)
	r.send("/menu")
	r.tap("Automation")
	r.tap("New")
	r.tap("Cancel")
	handMu.Lock()
	scr := panelScreen
	handMu.Unlock()
	if scr != "builder" {
		t.Fatalf("after Cancel: %q\n%s", scr, r.out.String())
	}
	r.tap("Export")
	r.tap("Back")
	handMu.Lock()
	scr = panelScreen
	bgOpen(42, "ap:l:0")
	stack := fmt.Sprint(panelStack)
	handMu.Unlock()
	if scr != "builder" || stack != "[ap]" {
		t.Fatalf("Back from Export: %q; stack after Open: %s", scr, stack)
	}
}

func TestSimLoadedOpen(t *testing.T) {
	r := simStart(t)
	r.send("/menu")
	handMu.Lock()
	actor = 42
	bgLoading("sy.cl", "sy:cl", "🧹 <b>Cleanup</b>")
	actor = 0
	bgReady("sy.cl", "sy:cl")
	handMu.Unlock()
	r.settle()
	r.tap("Open")
	r.tg.mu.Lock()
	var live []*simMsg
	for _, m := range r.tg.msgs {
		if !m.deleted && !m.user {
			live = append(live, m)
		}
		if strings.Contains(m.text, "loaded") && !m.deleted {
			t.Error("the loaded message stayed")
		}
	}
	r.tg.mu.Unlock()
	handMu.Lock()
	scr, pm := panelScreen, panelMsg
	handMu.Unlock()
	if scr != "sy:cl" || len(live) == 0 || live[len(live)-1].id != pm {
		t.Fatalf("screen %q, panel #%d\n%s", scr, pm, r.out.String())
	}
	r.tap("Back")
	handMu.Lock()
	scr = panelScreen
	handMu.Unlock()
	if scr != "sy" {
		t.Fatalf("Back went to %q", scr)
	}
}

func TestSimRestoreRouting(t *testing.T) {
	r := simStart(t)
	notBackup := func() bool {
		r.tg.mu.Lock()
		defer r.tg.mu.Unlock()
		for _, m := range r.tg.msgs {
			if strings.Contains(m.text, "not a RemoTool settings backup") {
				return true
			}
		}
		return false
	}
	r.send("/menu")
	r.sendFile("document", "a.rtbak", 10)
	r.settle()
	if notBackup() {
		t.Fatal("a .rtbak without Restore went to the restore flow")
	}
	r.tap("Settings")
	r.tap("Backup")
	r.tap("Restore")
	r.sendFile("document", "b.rtbak", 10)
	r.settle()
	if !notBackup() {
		t.Fatalf("after Restore the file was not checked as a backup\n%s", r.out.String())
	}
}

func TestSimScheduledSaveBack(t *testing.T) {
	r := simStart(t)
	before := len(st.Sched)
	r.send("/menu")
	r.tap("Automation")
	r.tap("New")
	r.tap("Once later")
	r.tap("In 5 min")
	r.tap("A command")
	r.send("/ping")
	handMu.Lock()
	scr, n := panelScreen, len(st.Sched)
	var last schedJob
	if n > 0 {
		last = st.Sched[n-1]
	}
	handMu.Unlock()
	t.Cleanup(func() {
		handMu.Lock()
		delSched(strconv.Itoa(last.ID))
		handMu.Unlock()
	})
	if n != before+1 || last.Cmd != "/ping" || scr != "builder" {
		t.Fatalf("timer %+v (%d → %d), screen %q\n%s", last, before, n, scr, r.out.String())
	}
	r.tap("Back")
	handMu.Lock()
	scr = panelScreen
	handMu.Unlock()
	if scr != "builder" && scr != "home" {
		t.Fatalf("Back from Timers: %q", scr)
	}
}

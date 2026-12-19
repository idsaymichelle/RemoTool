package main

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

var preRe = regexp.MustCompile(`(?s)<pre>(.*?)</pre>`)

var preWhitelist = map[string]string{
	"info": "sysInfo: the system's \"key: value\" lines, long paths and names",
	"log":  "the last lines of the bot log",
	"perf": "perfText: the bot's own resource usage table",
}

var labelWhitelist = map[string]string{}

func checkScreen(t *testing.T, sc, text string, rows kbRows) {
	t.Helper()
	if text == "" || len(rows) == 0 {
		t.Errorf("%s: empty", sc)
		return
	}
	if n := utf8.RuneCountInString(text); n > 4096 {
		t.Errorf("%s: text %d > 4096", sc, n)
	}
	for _, r := range rows {
		for _, b := range r {
			if len(b["callback_data"]) > 64 {
				t.Errorf("%s: callback too long: %q", sc, b["callback_data"])
			}
			if len(r) > 1 && utf8.RuneCountInString(b["text"]) > 12 && b["text"] != "🏠 Menu" && labelWhitelist[b["text"]] == "" {
				t.Errorf("%s: label too long for a shared row: %q", sc, b["text"])
			}
		}
	}
	if _, ok := preWhitelist[sc]; !ok {
		for _, m := range preRe.FindAllStringSubmatch(text, -1) {
			for _, l := range strings.Split(html.UnescapeString(m[1]), "\n") {
				if utf8.RuneCountInString(l) > 32 {
					t.Errorf("%s: <pre> line longer than 32: %q", sc, l)
				}
			}
		}
	}
	if sc != "home" && !strings.Contains(kbJSON(rows[len(rows)-1:]), "p:home") {
		t.Errorf("%s: last row has no way home", sc)
	}
}

func TestScreensFitPhone(t *testing.T) {
	cwd = t.TempDir()
	os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("привет\nвторая строка\n"), 0o600)
	os.Mkdir(filepath.Join(cwd, "dir"), 0o700)
	if err := loadBrowse(cwd); err != nil {
		t.Fatal(err)
	}
	for i, e := range browseEntries {
		if e.name == "a.txt" {
			browseCardIdx = i
		}
	}
	oldAuth := authUser
	authUser = owner
	defer func() { authUser = oldAuth }()
	screens := []string{"home", "more", "status", "ps", "win", "wc:h0", "media", "files", "filecard", "pcs", "tk",
		"tk:p", "tk:s", "tk:a", "tk:n", "tk:f", "sy", "sy:cl", "sy:tr", "sy:sec", "sy:ev", "sy:inv", "sy:lg", "sy:lgs", "sy:lge",
		"in", "in:m", "in:g", "in:mc", "ap", "ap:l", "ap:f", "as", "lv", "pl", "dev", "dv:radio", "dv:net", "dv:dm", "dv:guide",
		"us", "us:new", "au", "mon", "pr", "alerts", "builder", "jobs", "fav", "settings", "params", "uninst", "ck:ev", "bk", "fav", "sx", "lv:rec", "sk", "st:ok", "scn", "scn:t", "scn:t:usb", "cam:c", "cam:m", "cam:cs", "cam:cl", "cam:s", "cam:sm", "cam:ml", "cam:ms", "cam:pc", "cam:pm", "lv:pic", "jobs:new", "jobs:what", "jobs:rule", "st:okcam", "st:okmic",
		"clip", "term", "power", "pw", "graph", "report", "info", "log", "perf", "help", "g"}
	for _, g := range guideTopics {
		for i := range g.Pages {
			arg := g.ID
			if len(g.Pages) > 1 {
				arg += ":" + string(rune('1'+i))
			}
			screens = append(screens, "g:"+arg)
		}
	}
	t.Cleanup(panelDrain)
	for _, sc := range screens {
		handMu.Lock()
		text, rows := renderScreen(sc)
		handMu.Unlock()
		checkScreen(t, sc, text, rows)
	}
}

func TestFileCardPreview(t *testing.T) {
	cwd = t.TempDir()
	os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("первая строка\n"), 0o600)
	os.WriteFile(filepath.Join(cwd, "b.bin"), []byte{0, 1, 2, 3, 0, 0}, 0o600)
	loadBrowse(cwd)
	for i, e := range browseEntries {
		browseCardIdx = i
		text, _ := renderFileCard()
		if has := strings.Contains(text, "первая строка"); has != (e.name == "a.txt") {
			t.Errorf("%s: preview=%v", e.name, has)
		}
	}
}

func TestFilesRefreshKeepsPage(t *testing.T) {
	fake(t)
	cwd = t.TempDir()
	for i := 0; i < 20; i++ {
		os.WriteFile(filepath.Join(cwd, string(rune('a'+i))+".txt"), nil, 0o600)
	}
	loadBrowse(cwd)
	handMu.Lock()
	defer handMu.Unlock()
	browsePage, panelScreen, panelMsg = 2, "files", 0
	defer func() { panelScreen, browsePage = "", 0; panelStack = nil }()
	panelNav(0, "files")
	if browsePage != 2 {
		t.Fatalf("page after refresh: %d", browsePage)
	}
	panelStack = []string{"files"}
	panelScreen = "filecard"
	panelNav(0, "back")
	if browsePage != 2 {
		t.Fatalf("page after back: %d", browsePage)
	}
}

func TestJobsAndFavCapped(t *testing.T) {
	oldSched, oldFav := st.Sched, st.Favorites
	defer stMut(func() { st.Sched, st.Favorites = oldSched, oldFav })
	stMut(func() {
		st.Sched, st.Favorites = nil, map[string]string{}
		for i := 1; i <= 15; i++ {
			st.Sched = append(st.Sched, schedJob{ID: i, Next: 1, Cmd: "x"})
			st.Favorites[strings.Repeat("я", 30)+string(rune('a'+i))] = "dir"
		}
	})
	text, rows := lockedScreen(func(string) (string, kbRows) { return jobsScreen() }, "")
	if !strings.Contains(text, "5 more") || len(rows) != 12 {
		t.Errorf("jobs not capped: rows=%d", len(rows))
	}
	checkScreen(t, "jobs", text, rows)
	text, rows = lockedScreen(favScreen, "")
	checkScreen(t, "fav", text, rows)
	for _, r := range rows[:len(rows)-1] {
		for _, b := range r {
			if utf8.RuneCountInString(b["text"]) > 27 {
				t.Errorf("fav label %q", b["text"])
			}
		}
	}
}

func TestBackStack(t *testing.T) {
	handMu.Lock()
	defer handMu.Unlock()
	panelStack, panelScreen, panelMsg, panelChat = nil, "settings", 0, 0
	defer func() { panelStack, panelScreen = nil, "" }()
	panelGo(0, "params")
	if len(panelStack) != 1 || panelStack[0] != "settings" {
		t.Fatal("stack", panelStack)
	}
	panelScreen = "params"
	panelGo(0, "params")
	if len(panelStack) != 1 {
		t.Fatal("refresh pushed", panelStack)
	}
	panelGo(0, "home")
	if len(panelStack) != 0 {
		t.Fatal("home keeps history", panelStack)
	}
}

func TestHomeMenuReachable(t *testing.T) {
	_, rows := lockedScreen(renderScreen, "home")
	if len(rows) > 8 {
		t.Errorf("home has %d rows", len(rows))
	}
	_, more := lockedScreen(renderScreen, "more")
	_, hub := lockedScreen(renderScreen, "builder")
	for _, kb := range []kbRows{rows, more, hub} {
		for _, r := range kb {
			for _, b := range r {
				if sc, ok := strings.CutPrefix(b["callback_data"], "p:"); ok && sc != "back" {
					if tx, _ := lockedScreen(renderScreen, sc); tx == "" {
						t.Errorf("%s: empty", sc)
					}
				}
			}
		}
	}
	want := []string{"a:screen", "p:lv", "p:status", "p:win", "p:in", "p:media", "p:files", "p:clip", "p:ap", "p:term",
		"p:tk", "p:power", "p:dev", "p:sy", "p:builder", "p:fav", "p:pcs", "p:settings", "p:g"}
	all := kbJSON(rows) + kbJSON(more) + kbJSON(hub)
	for _, w := range want {
		if !strings.Contains(all, `"`+w+`"`) {
			t.Errorf("no button %s on home/more", w)
		}
	}
}

func TestFavCard(t *testing.T) {
	handMu.Lock()
	defer handMu.Unlock()
	stMut(func() { st.Favorites["df"] = "/df C:" })
	defer stMut(func() { delete(st.Favorites, "df") })
	_, rows := favScreen("")
	kb := fmt.Sprint(rows)
	if !strings.Contains(kb, "a:fav:df") || !strings.Contains(kb, "p:fav:df") {
		t.Fatal(kb)
	}
	text, rows := favScreen("df")
	if !strings.Contains(text, "/df C:") || !strings.Contains(fmt.Sprint(rows), "a:fav:df") {
		t.Fatal(text, rows)
	}
	if text, _ := favScreen("gone"); !strings.Contains(text, "deleted") {
		t.Fatal(text)
	}
}

func lockedScreen(f func(string) (string, kbRows), arg string) (string, kbRows) {
	handMu.Lock()
	defer handMu.Unlock()
	return f(arg)
}

func TestPanelOwnPerChat(t *testing.T) {
	f := fake(t)
	handMu.Lock()
	old := panelOf
	panelOf = map[int64]int64{}
	panelOwn(42, 100)
	panelOwn(77, 200)
	panelOwn(42, 300)
	panelOwn(42, 300)
	panelOf = old
	handMu.Unlock()
	flushOutbox()
	names, calls := f.snapshot()
	var dels []string
	for i, n := range names {
		if n == "deleteMessage" {
			dels = append(dels, calls[i].Get("chat_id")+":"+calls[i].Get("message_id"))
		}
	}
	if len(dels) != 1 || dels[0] != "42:100" {
		t.Fatal(dels)
	}
}

func TestBackStackCardsAndChats(t *testing.T) {
	handMu.Lock()
	defer handMu.Unlock()
	defer func() { panelStack, panelScreen, panelChat = nil, "", 0 }()
	panelStack, panelScreen, panelChat = nil, "ap:l:0", 0
	panelGo(0, "ap:c:x")
	if len(panelStack) != 1 || panelStack[0] != "ap:l:0" {
		t.Fatal("card", panelStack)
	}
	panelStack, panelScreen, panelChat = nil, "settings", 1
	panelGo(2, "params")
	if len(panelStack) != 0 {
		t.Fatal("leak", panelStack)
	}
}

func TestBackStackTopToList(t *testing.T) {
	handMu.Lock()
	defer handMu.Unlock()
	oldS, oldSt := panelScreen, panelStack
	defer func() { panelScreen, panelStack = oldS, oldSt }()
	panelScreen, panelStack = "ap", nil
	panelPush("ap:l:0")
	if len(panelStack) != 1 || panelStack[0] != "ap" {
		t.Fatal(panelStack)
	}
	panelScreen = "ap:l:0"
	panelPush("ap:l:1")
	if len(panelStack) != 1 {
		t.Fatal(panelStack)
	}
}

func TestBackSkipsCurrentScreen(t *testing.T) {
	fake(t)
	handMu.Lock()
	defer handMu.Unlock()
	oldS, oldSt, oldC := panelScreen, panelStack, panelChat
	defer func() { panelScreen, panelStack, panelChat = oldS, oldSt, oldC }()
	panelChat, panelScreen, panelStack = owner, "us", []string{"settings", "us"}
	panelNav(owner, "back")
	if panelScreen != "settings" {
		t.Fatal(panelScreen, panelStack)
	}
}

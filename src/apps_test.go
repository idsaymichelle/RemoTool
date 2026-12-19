package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func apFake(t *testing.T, names ...string) {
	var l []apApp
	for _, n := range names {
		l = append(l, apApp{Name: n, Path: `C:\ProgramData\` + n + ".lnk"})
	}
	l = append(l, apApp{Name: "Калькулятор", Path: "Microsoft.WindowsCalculator_8wekyb3d8bbwe!App", Store: true})
	apMu.Lock()
	apLnk, apLnkAt, apStoreL, apStoreAt, apMerged = l, time.Now(), nil, time.Now(), nil
	apMu.Unlock()
	t.Cleanup(func() {
		apMu.Lock()
		apLnk, apLnkAt, apStoreAt, apMerged = nil, time.Time{}, time.Time{}, nil
		apMu.Unlock()
		apWg["l"].rows, apWg["u"].rows, apWg["s"].rows = nil, nil, nil
	})
}

func TestAppScore(t *testing.T) {
	cases := []struct {
		name, q  string
		min, max int
	}{
		{"Google Chrome", "chrome", 80, 80},
		{"Google Chrome", "CHROME", 80, 80},
		{"Google Chrome", "google chrome", 100, 100},
		{"Google Chrome", "goo", 90, 90},
		{"Блокнот", "bloknot", 100, 100},
		{"Блокнот", "блок", 90, 90},
		{"Telegram Desktop", "gram", 70, 70},
		{"Visual Studio Code", "vsc", 55, 55},
		{"Telegram", "telgram", 40, 40},
		{"Telegram", "firefox", 0, 0},
		{"Telegram", "", 0, 0},
	}
	for _, c := range cases {
		if s := apScore(c.name, c.q); s < c.min || s > c.max {
			t.Errorf("%q~%q = %d", c.name, c.q, s)
		}
	}
}

func TestAppSearchAndLaunchByName(t *testing.T) {
	apFake(t, "Google Chrome", "Chrome Remote Desktop", "Notepad++", "Telegram")
	h := apSearch("notepad")
	if len(h) != 1 || h[0].App.Name != "Notepad++" {
		t.Fatalf("%+v", h)
	}
	if h := apSearch("калькулятор"); len(h) != 1 || !h[0].App.Store {
		t.Fatalf("store %+v", h)
	}
	var opened []string
	old := apShell
	apShell = func(p string) error { opened = append(opened, p); return nil }
	t.Cleanup(func() { apShell = old })
	stMut(func() { st.Modules = nil })
	appLaunchByName(1, "telegram")
	if len(opened) != 1 || !strings.Contains(opened[0], "Telegram") {
		t.Fatalf("launch %v", opened)
	}
	if fv := apFavs(); len(fv) != 1 || fv[0].Name != "Telegram" {
		t.Fatalf("favs %v", fv)
	}
	stMut(func() { st.Modules = nil })
}

func TestAppCleanURL(t *testing.T) {
	ok := map[string]string{
		"https://example.com/a?b=1": "https://example.com/a?b=1",
		" http://example.com ":      "http://example.com",
		"example.com":               "https://example.com",
		"<https://example.org>":     "https://example.org",
	}
	for in, want := range ok {
		if got, err := apCleanURL(in); err != nil || got != want {
			t.Errorf("%q -> %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "file:///C:/x", "javascript:alert(1)", "https://", "https://u:p@example.com",
		"https://exa mple.com", "https://example.com/\x00", "ftp://example.com", "cmd /c calc", "https://a.com\nb"} {
		if got, err := apCleanURL(bad); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

const apSampleRu = "\r   - \r   \\ \r                    \r" +
	"Имя                       Идентификатор              Версия      Доступно    Источник\n" +
	"-----------------------------------------------------------------------------------\n" +
	"Блокнот++                 Notepad++.Notepad++        8.6.2       8.7         winget\n" +
	"Яндекс Браузер            Yandex.Browser             24.1.1.940              \n" +
	"微信                      Tencent.WeChat             3.9.8.25    3.9.9       winget\n" +
	"Python 3.12.1 (64-bit)    ARP\\Machine\\X64\\Python     3.12.1                  \n" +
	"\n" +
	"3 обновления доступны.\n"

func TestAppParseWinget(t *testing.T) {
	rows := apParseWinget(apSampleRu, false)
	if len(rows) != 4 {
		t.Fatalf("%d %+v", len(rows), rows)
	}
	if r := rows[0]; r.Name != "Блокнот++" || r.ID != "Notepad++.Notepad++" || r.Ver != "8.6.2" || r.Avail != "8.7" {
		t.Errorf("%+v", rows[0])
	}
	if r := rows[1]; r.Name != "Яндекс Браузер" || r.ID != "Yandex.Browser" || r.Avail != "" {
		t.Errorf("%+v", r)
	}
	if r := rows[2]; r.Name != "微信" || r.ID != "Tencent.WeChat" || r.Avail != "3.9.9" {
		t.Errorf("cjk %+v", r)
	}
	if r := rows[3]; r.ID != `ARP\Machine\X64\Python` || r.Ver != "3.12.1" {
		t.Errorf("%+v", r)
	}
	if len(apParseWinget("Не найдено ни одного пакета.\n", false)) != 0 {
		t.Error("empty")
	}
}

func TestAppTail(t *testing.T) {
	out := "Найден X\r\n  █████▒▒▒  40%\r\n   - \r\nУстановка...\nУспешно установлено\n"
	if got := apTail(out, 2); got != "Установка...\nУспешно установлено" {
		t.Errorf("%q", got)
	}
}

func apCheckRows(t *testing.T, sc string, rows kbRows) {
	for _, r := range rows {
		for _, b := range r {
			if len(b["callback_data"]) > 64 {
				t.Errorf("%s: callback %q", sc, b["callback_data"])
			}
			if len(r) > 1 && utf8.RuneCountInString(b["text"]) > 12 {
				t.Errorf("%s: label %q", sc, b["text"])
			}
		}
	}
	if !strings.Contains(kbJSON(rows[len(rows)-1:]), "p:home") {
		t.Errorf("%s: no way home", sc)
	}
}

func TestAppScreens(t *testing.T) {
	var names []string
	for i := 0; i < 20; i++ {
		names = append(names, fmt.Sprintf("Программа очень длинное название номер %02d", i))
	}
	apFake(t, names...)
	handMu.Lock()
	defer handMu.Unlock()
	apQuery = "программа"
	apWg["l"].rows, apWg["l"].at = []wgRow{{Name: "A", ID: "A.A", Ver: "1"}, {Name: "B", ID: "B.B", Ver: "1", Avail: "2"}}, time.Now()
	apWg["u"].rows, apWg["u"].at = []wgRow{{Name: "B", ID: "B.B", Ver: "1", Avail: "2"}}, time.Now()
	apWg["s"].rows = apWg["l"].rows
	id := apAll()[0].id()
	for _, sc := range []string{"", "l:0", "l:2", "l:99", "f:1", "fav", "c:" + id, "c:zzz", "w", "wl:l:0", "wl:u:0", "wl:s:0", "wc:l:1", "wc:s:0", "wc:u:5", "wl:x:0"} {
		text, rows := apScreen(sc)
		if text == "" || len(rows) == 0 {
			t.Fatalf("%q empty", sc)
		}
		apCheckRows(t, sc, rows)
	}
	_, rows := apScreen("l:0")
	if len(rows) != prPerPage+2 {
		t.Errorf("rows %d", len(rows))
	}
	if !strings.Contains(kbJSON(rows), "1/3") {
		t.Error("pager")
	}
	if n := len(apSearch("программа")); n != 20 {
		t.Errorf("search %d", n)
	}
	if extScreens["ap"] == nil || extButtons["ap"] == nil {
		t.Error("not registered")
	}
}

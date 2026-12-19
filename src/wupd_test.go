package main

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestWuParseLines(t *testing.T) {
	e, ok := wuParseLine("\ufeff" + `{"k":"u","id":"A","t":"2024-12 Накопительное обновление (KB5048667)","kb":"5048667","sz":671088640,"drv":false,"opt":true,"rb":true}`)
	if !ok || e.K != "u" || !strings.Contains(e.T, "Накопительное") || e.Sz != 671088640 || !e.Opt || !e.Rb {
		t.Fatalf("%+v %v", e, ok)
	}
	for _, bad := range []string{"", "WARNING: x", "{not json", `{"x":1}`} {
		if _, ok := wuParseLine(bad); ok {
			t.Errorf("%q must not parse", bad)
		}
	}
	h, ok := wuParseLine(`{"k":"h","d":"2025-01-02T10:00:00.0000000Z","t":"Обновление безопасности","rc":4,"hr":"0x80070005","op":1}`)
	if !ok || h.Rc != 4 || h.Hr != "0x80070005" {
		t.Fatalf("%+v", h)
	}
}

func TestWuKBAndTitle(t *testing.T) {
	if wuKBOf("5048667", "") != "KB5048667" || wuKBOf("", "Update (KB123456) x") != "KB123456" || wuKBOf("x", "none") != "" {
		t.Error("kb")
	}
	long := "2024-12 Cumulative Update for Windows 11 Version 24H2 for x64-based Systems (KB5048667)"
	s := wuShortTitle(long, 40)
	if strings.Contains(s, "KB5") || strings.Contains(s, "x64") || utf8.RuneCountInString(s) > 40 {
		t.Errorf("short %q", s)
	}
	ru := wuShortTitle("2024-12 Накопительное обновление для Windows 11 Version 24H2 для систем на базе процессора x64 (KB5048667)", 24)
	if utf8.RuneCountInString(ru) > 24 || !strings.HasSuffix(ru, "…") {
		t.Errorf("ru %q", ru)
	}
}

func TestWuSizeAndPlural(t *testing.T) {
	for in, want := range map[int64]string{0: "? MB", 2048: "2 KB", 671088640: "640 MB", 1288490189: "1.2 GB"} {
		if got := wuSize(in); got != want {
			t.Errorf("%d: %q want %q", in, got, want)
		}
	}
	if ckN(1, "a", "b", "c") != "a" || ckN(3, "a", "b", "c") != "b" || ckN(11, "a", "b", "c") != "c" || ckN(22, "a", "b", "c") != "b" {
		t.Error("plural")
	}
	if wuClock(80*time.Second) != "1:20" || !strings.Contains(pcAgo(7200), "2 h") {
		t.Error("clock/ago")
	}
}

func TestWuNetWinHR(t *testing.T) {
	for rel, want := range map[int]string{533320: "4.8.1", 528372: "4.8", 461808: "4.7.2", 394802: "4.6.2", 378389: "4.5", 100: ""} {
		if got := wuNetVer(rel); got != want {
			t.Errorf("%d: %q want %q", rel, got, want)
		}
	}
	if !wuIsWin11("22000") || !wuIsWin11("26100") || wuIsWin11("19045") || wuIsWin11("") {
		t.Error("win11")
	}
	if got := wuWinName("Windows 10 Pro", "24H2", "26100", ""); got != "Windows 11 Pro 24H2" {
		t.Error(got)
	}
	if got := wuWinName("Windows 10 Pro", "22H2", "19045", ""); got != "Windows 10 Pro 22H2" {
		t.Error(got)
	}
	for in, want := range map[string]string{"0x80070005": "rights", "80070005": "rights", "-2147024891": "rights", "0x8024000b": "cancel", "0x80240020": "signed in"} {
		if got := wuErrText(in, ""); !strings.Contains(got, want) {
			t.Errorf("%s: %q", in, got)
		}
	}
	if wuErrText("0x80999999", "") != "code 0x80999999" || wuErrText("0x00000000", "boom") != "boom" {
		t.Error("unknown hr")
	}
}

func TestWuInstallEnv(t *testing.T) {
	g := "0C4F2A1B-1234-4ABC-9DEF-0123456789AB"
	env, err := wuInstallEnv([]string{g, strings.ToLower(g), "11111111-2222-3333-4444-555555555555"})
	if err != nil || strings.Count(env["WU_IDS"], ",") != 1 || strings.Contains(env["WU_IDS"], "C4F") {
		t.Fatalf("%v %v", env, err)
	}
	for _, bad := range []string{"'; calc; '", g + "'; calc", "", g + ",x"} {
		if _, err := wuInstallEnv([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := wuInstallEnv(nil); err == nil {
		t.Error("empty accepted")
	}
	for _, s := range []string{wuSearchPS, wuInstallPS, wuHistPS, wuInfoPS, wuPausePS, wuResumePS} {
		if strings.Contains(s, "%s") || strings.Contains(s, "%d") {
			t.Error("format verb in script")
		}
	}
	if !strings.Contains(wuInstallPS, "$env:WU_IDS") {
		t.Error("ids must come from env")
	}
}

func TestWuLabelsAndCallbacks(t *testing.T) {
	us := []wuUpd{
		{ID: "a", Title: "2024-12 Cumulative Update for Windows 11 Version 24H2 for x64-based Systems (KB5048667)", KB: "KB5048667", Size: 671088640, Sel: true},
		{ID: "b", Title: strings.Repeat("Very long update title ", 6), KB: "KB1234567", Size: 1 << 31, Opt: true},
		{ID: "c", Title: "Driver", Drv: true, Sel: true},
	}
	for _, u := range us {
		l := wuLabel(u)
		if n := utf8.RuneCountInString(l); n > wuLabelMax {
			t.Errorf("label %d runes: %q", n, l)
		}
	}
	if !strings.HasPrefix(wuLabel(us[0]), "✅") || !strings.Contains(wuLabel(us[0]), "(KB5048667), 640 MB") || !strings.HasPrefix(wuLabel(us[1]), "⬜") {
		t.Error(wuLabel(us[0]))
	}
	wu.mu.Lock()
	wu.res, wu.haveRes = nil, true
	for i := 0; i < 30; i++ {
		u := us[i%3]
		u.ID = string(rune('a' + i%26))
		wu.res = append(wu.res, u)
	}
	wu.mu.Unlock()
	checked := 0
	for _, scr := range []string{"", "r", "r:1", "r:3", "done", "v", "d", "h"} {
		_, rows := lockedScreen(wuScreen, scr)
		for _, row := range rows {
			shared := len(row) > 1
			for _, b := range row {
				checked++
				if len(b["callback_data"]) > 64 || b["callback_data"] == "" {
					t.Errorf("%s: callback %q", scr, b["callback_data"])
				}
				if shared && utf8.RuneCountInString(b["text"]) > 12 && !strings.HasPrefix(b["callback_data"], "p:noop") {
					t.Errorf("%s: shared label %q too wide", scr, b["text"])
				}
			}
		}
	}
	if checked == 0 || extScreens["wu"] == nil || extButtons["wu"] == nil {
		t.Error("not registered")
	}
}

func init() {
	wuRunFn = func(ctx context.Context, script string, env map[string]string, on func(string)) error {
		if script == wuInstallPS {
			wuTestInstalled <- env["WU_IDS"]
		}
		if script == wuSearchPS {
			on(`{"k":"u","id":"0c4f2a1b-1234-4abc-9def-0123456789ab","t":"Обновление (KB5048667)","kb":"5048667","sz":1048576,"drv":false,"opt":false,"rb":true}`)
			on(`{"k":"done","n":1}`)
		}
		return nil
	}
}

func TestWuCheckFlow(t *testing.T) {
	var ups []wuUpd
	_ = wuRunFn(context.Background(), wuSearchPS, nil, func(l string) {
		if e, ok := wuParseLine(l); ok && e.K == "u" {
			ups = append(ups, wuUpd{ID: e.ID, KB: wuKBOf(e.KB, e.T)})
		}
	})
	if len(ups) != 1 || ups[0].KB != "KB5048667" {
		t.Fatalf("%+v", ups)
	}
	if ctx, ok := wuBegin("search"); !ok {
		t.Fatal("begin")
	} else if _, ok2 := wuBegin("search"); ok2 || ctx == nil {
		t.Error("second op must be refused")
	}
	wuEnd()
}

var wuTestInstalled = make(chan string, 4)

func TestWuInstallsAskedSnapshot(t *testing.T) {
	fake(t)
	a, d := "0c4f2a1b-1234-4abc-9def-0123456789ab", "1c4f2a1b-1234-4abc-9def-0123456789ab"
	wu.mu.Lock()
	wu.res, wu.haveRes = []wuUpd{{ID: a, Title: "A", Sel: true}, {ID: d, Title: "Driver", Drv: true}}, true
	wu.mu.Unlock()
	t.Cleanup(func() { wu.mu.Lock(); wu.res, wu.haveRes, wu.done = nil, false, nil; wu.mu.Unlock() })
	handMu.Lock()
	for k := range pending {
		delete(pending, k)
	}
	if r := wuAskSelected(42); r != "" {
		handMu.Unlock()
		t.Fatal(r)
	}
	wu.mu.Lock()
	wu.res[1].Sel = true
	wu.mu.Unlock()
	var yes func()
	for _, c := range pending {
		yes = c.f
	}
	yes()
	handMu.Unlock()
	select {
	case ids := <-wuTestInstalled:
		if ids != a {
			t.Fatalf("installed %q, asked about %q", ids, a)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("install did not start")
	}
	for i := 0; i < 500; i++ {
		wu.mu.Lock()
		busy := wu.busy
		wu.mu.Unlock()
		if busy == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	handMu.Lock()
	panelMsg, panelChat, panelScreen, panelHash, panelStack = 0, 0, "", 0, nil
	handMu.Unlock()
}

func TestWuRedrawUsesPanelOwnerRole(t *testing.T) {
	fake(t)
	wu.mu.Lock()
	wu.res, wu.haveRes = []wuUpd{{ID: "0c4f2a1b-1234-4abc-9def-0123456789ab", Title: "A", Sel: true}}, true
	wu.mu.Unlock()
	t.Cleanup(func() { wu.mu.Lock(); wu.res, wu.haveRes = nil, false; wu.mu.Unlock() })
	handMu.Lock()
	oe, or, pc, au := extraUsers, userRoles, panelChat, authUser
	extraUsers, userRoles = []int64{77}, map[int64]string{77: roleViewer}
	panelChat, actor, authUser = 77, 0, 42
	_, rows := renderScreen("wu:r")
	extraUsers, userRoles, panelChat, authUser = oe, or, pc, au
	handMu.Unlock()
	if strings.Contains(kbJSON(rows), "wu:t:") {
		t.Fatalf("viewer got toggle buttons: %s", kbJSON(rows))
	}
}

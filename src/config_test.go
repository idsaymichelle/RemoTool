package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCfgTrailer(t *testing.T) {
	prog := []byte("MZ...program bytes...")
	c := exeConfig{Token: "123:ABC", Users: []int64{1, 2}}
	data := append(bytes.Clone(prog), cfgPack(c)...)
	if bytes.Contains(data, []byte("123:ABC")) {
		t.Fatal("token visible in plain text")
	}
	p, got := cfgSplit(data)
	if got == nil || got.Token != c.Token || len(got.Users) != 2 || !bytes.Equal(p, prog) {
		t.Fatalf("%v %q", got, p)
	}
	if p, got := cfgSplit(prog); got != nil || !bytes.Equal(p, prog) {
		t.Fatal("bare exe misread")
	}
	bad := append(bytes.Clone(prog), []byte("\xff\xff\xff\x7f"+cfgMagic)...)
	if _, got := cfgSplit(bad); got != nil {
		t.Fatal("bogus length accepted")
	}
	again := append(bytes.Clone(p), cfgPack(exeConfig{Token: "9:Z", Users: []int64{3}})...)
	if _, got := cfgSplit(again); got.Token != "9:Z" {
		t.Fatal(got)
	}
}

func TestParseIDs(t *testing.T) {
	if got := fmt.Sprint(parseIDs(" 11, 22;33 x -4 0")); got != "[11 22 33]" {
		t.Fatal(got)
	}
}

const (
	testTok  = "123456789:test-token-not-real-00000000000000"
	testHash = "0123456789abcdef0123456789ABCDEF"
)

func wizServer(t *testing.T) (*httptest.Server, map[string]int) {
	sent := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		tok, method, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/bot"), "/")
		sent[method]++
		if tok != testTok {
			fmt.Fprint(w, `{"ok":false,"description":"Unauthorized"}`)
			return
		}
		switch method {
		case "getMe":
			fmt.Fprint(w, `{"ok":true,"result":{"username":"pc_bot"}}`)
		case "getUpdates":
			if r.Form.Get("timeout") == "0" {
				fmt.Fprint(w, `{"ok":true,"result":[]}`)
				return
			}
			fmt.Fprint(w, `{"ok":true,"result":[`+
				`{"update_id":5,"message":{"text":"/start 000000","chat":{"id":7},"from":{"id":7,"first_name":"X"}}},`+
				`{"update_id":6,"message":{"text":"/start `+wizLastCode+`","chat":{"id":42},"from":{"id":42,"first_name":"Me"}}}]}`)
		default:
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		}
	}))
	t.Cleanup(srv.Close)
	wizCodeHook = func() string { wizLastCode = "123456"; return wizLastCode }
	wizSleep = func(time.Duration) {}
	t.Cleanup(func() { wizCodeHook, wizSleep = nil, time.Sleep })
	return srv, sent
}

func TestSetupWizard(t *testing.T) {
	srv, _ := wizServer(t)
	var out bytes.Buffer
	in := "bad\n123456789:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB\n" + testTok + "\n\ny\nabc\n1234567\nzz\n" + testHash + "\n\n\n\n"
	c, err := setupWizard(strings.NewReader(in), &out, srv.URL+"/bot")
	if err != nil || c.Token != testTok || fmt.Sprint(c.Users) != "[42]" || c.ApiID != 1234567 || c.ApiHash != strings.ToLower(testHash) || !c.NoAuto {
		t.Fatalf("%v %+v\n%s", err, c, out.String())
	}
	s := out.String()
	for _, w := range []string{"/start 123456", "That is not a bot token", "Telegram rejected the token (Unauthorized)",
		"Step 1 of 7 - Connect your Telegram bot", "Step 7 of 7 - Finish", "Step 6 of 7 - Advanced options (optional)", "Step 4 of 7 - Screen stream (optional)", "Setup takes 7 steps", "(hidden)", "Waiting for /start 123456, 04:59 left",
		"[ok] Bot @pc_bot found", "Linked: Me (id 42)", "Autostart methods", "api_id is a number", "api_hash is 32 characters", "up to 2 GB", "+--", "[##-----]"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q\n%s", w, s)
		}
	}
	if strings.Contains(s, testTok) || strings.Contains(s, "\x1b") {
		t.Fatal("token echoed or color codes in plain output")
	}
	for _, l := range strings.Split(s, "\n") {
		for _, r := range l {
			if r > 126 {
				t.Fatalf("non-ASCII in plain output: %q", l)
			}
		}
	}
}

func TestSetupWizardSkips(t *testing.T) {
	srv, _ := wizServer(t)
	var out bytes.Buffer
	c, rows, err := setupWizardUI(newCliUI(strings.NewReader(testTok+"\n\n\n\n\n\n"), &out, cliCaps{}), srv.URL+"/bot")
	if err != nil || c.ApiID != 0 || c.ApiHash != "" || !c.NoAuto || fmt.Sprint(rows) != "[[Bot @pc_bot] [Accounts 1 (Me)] [Large files off (20 MB limit)] [Screen stream off] [Autostart off]]" {
		t.Fatalf("%v %+v %v\n%s", err, c, rows, out.String())
	}
	if _, err := setupWizard(strings.NewReader("bad\n"), &out, srv.URL+"/bot"); err == nil {
		t.Fatal("EOF must cancel")
	}
}

func TestSetupWizardColor(t *testing.T) {
	var out bytes.Buffer
	u := newCliUI(strings.NewReader(""), &out, cliCaps{color: true, rich: true, live: true})
	u.banner("x")
	u.ok("a")
	u.bad("b")
	u.warn("c")
	s := out.String()
	for _, w := range []string{"\x1b[38;2;34;211;238m", "\x1b[38;2;74;222;128m✔", "\x1b[38;2;248;113;113m✖", "\x1b[38;2;251;191;36m⚠"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q", w)
		}
	}
	out.Reset()
	u = newCliUI(strings.NewReader(""), &out, cliCaps{})
	u.ok("a")
	u.bad("b")
	u.warn("c")
	u.hint("d")
	if out.String() != "  [ok] a\n  [x] b\n  [!] c\n  d\n" {
		t.Fatalf("%q", out.String())
	}
}

func TestSetupBanner(t *testing.T) {
	b := wizBanner()
	if len(b) != 5 {
		t.Fatal(len(b))
	}
	for _, l := range b {
		if len(l) > 70 || len(l) != len(b[0]) {
			t.Errorf("width %d: %q", len(l), l)
		}
		for _, r := range l {
			if r > 126 {
				t.Errorf("non-ASCII %q", l)
			}
		}
	}
}

func TestSetupValidate(t *testing.T) {
	for s, want := range map[string]bool{
		testTok: true, "1:" + strings.Repeat("a", 30): true, "1:" + strings.Repeat("a-_", 12): true,
		"1:" + strings.Repeat("a", 29): false, "x:" + strings.Repeat("a", 35): false, ":" + strings.Repeat("a", 35): false,
		testTok + " ": false, "": false, "123456789" + strings.Repeat("a", 35): false,
	} {
		if wizValidToken(s) != want {
			t.Errorf("token %q", s)
		}
	}
	for s, want := range map[string]bool{testHash: true, strings.Repeat("g", 32): false, strings.Repeat("a", 31): false, strings.Repeat("a", 33): false, "": false} {
		if wizValidHash(s) != want {
			t.Errorf("hash %q", s)
		}
	}
	for s, want := range map[string]bool{"1234567": true, "0": false, "12ab": false, "": false, "12345678901": false} {
		if wizValidID(s) != want {
			t.Errorf("id %q", s)
		}
	}
}

func TestInvite(t *testing.T) {
	oldSolo := pcSolo.Load()
	pcSolo.Store(true)
	defer pcSolo.Store(oldSolo)
	handMu.Lock()
	defer handMu.Unlock()
	oldUsers, oldExtra := users, extraUsers
	defer func() { users, extraUsers, invite.code = oldUsers, oldExtra, "" }()
	users, extraUsers = []int64{1}, nil
	msg := func(id int64, text string) *Message {
		return &Message{Text: text, Chat: Chat{ID: id}, From: &User{ID: id}}
	}
	if inviteTry(msg(5, "/start 1")) {
		t.Fatal("no invite active")
	}
	invite.code, invite.at, invite.fails = "654321", time.Now(), 0
	if inviteTry(msg(5, "/start 111111")) || isUser(5) {
		t.Fatal("wrong code accepted")
	}
	if !inviteTry(msg(5, "/start 654321")) || !isUser(5) || invite.code != "" {
		t.Fatal("right code rejected")
	}
	if inviteTry(msg(6, "/start 654321")) {
		t.Fatal("code reused")
	}
	invite.code, invite.fails, invite.bad = "222222", 0, nil
	for i := 0; i < 31; i++ {
		inviteTry(msg(int64(100+i), "/start 000000"))
	}
	if invite.code != "" {
		t.Fatal("guessing not stopped")
	}
}

func TestCfgFromPath(t *testing.T) {
	f := filepath.Join(t.TempDir(), "RemoTool.exe.old")
	os.WriteFile(f, append([]byte("MZ-program"), cfgPack(exeConfig{Token: "t", Users: []int64{1}, NoAuto: true})...), 0o644)
	if c := cfgFromPath(f); c == nil || !c.NoAuto || c.Token != "t" {
		t.Fatal(c)
	}
	if cfgFromPath(f+".missing") != nil {
		t.Fatal("missing file")
	}
}

func TestSetupWizardAdvanced(t *testing.T) {
	srv, _ := wizServer(t)
	var out bytes.Buffer
	in := testTok + "\n\n\n\n" + "2\n\n" + "y\n" +
		"1\nsub\\a.exe\nnotexe\nMyPC.exe\n" + "2\n2\n" + "3\nOffice PC\n" +
		"4\n1\n2\n\n" + "5\n2\n" + "7\n"
	c, rows, err := setupWizardUI(newCliUI(strings.NewReader(in), &out, cliCaps{}), srv.URL+"/bot")
	want := exeConfig{Token: testTok, Users: []int64{42}, Name: "MyPC.exe", Install: true, PCName: "Office PC",
		AutoM: int(asRun) + 1, Admin: true}
	if err != nil || fmt.Sprint(c) != fmt.Sprint(want) {
		t.Fatalf("%v\n%+v\n%+v\n%s", err, c, want, out.String())
	}
	s := out.String()
	for _, w := range []string{"Use a plain name ending in .exe", "Advanced options (optional)", "Autostart methods"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(s, "Second bot") {
		t.Error("the second-bot option was removed")
	}
	if got := fmt.Sprint(rows); !strings.Contains(got, "[File name MyPC.exe]") ||
		!strings.Contains(got, "[Autostart Run key]") || !strings.Contains(got, "[PC name Office PC]") {
		t.Fatal(got)
	}
	out.Reset()
	c2, _, err := setupWizardCfg(newCliUI(strings.NewReader("\n\n\n\n\n\n\n"), &out, cliCaps{}), srv.URL+"/bot", &c)
	if err != nil || c2.Name != "MyPC.exe" || c2.AutoM != int(asRun)+1 || c2.PCName != "Office PC" || c2.Token != testTok || fmt.Sprint(c2.Users) != "[42]" {
		t.Fatalf("%v %+v\n%s", err, c2, out.String())
	}
	if !strings.Contains(out.String(), "Enter = keep @pc_bot") || c2.NoAuto {
		t.Fatal(out.String())
	}
	out.Reset()
	c3 := c
	c3.ApiID, c3.ApiHash = 7, testHash
	c3.StreamURL, c3.StreamKey = "rtmps://x.y/s/", "key1"
	if !wizAdvanced(newCliUI(strings.NewReader("3\n-\n6\ny\n7\n"), &out, cliCaps{}), &c3, "") || c3.PCName != "" || c3.Name != "" ||
		c3.Token != testTok || c3.ApiID != 7 || c3.StreamKey != "key1" || fmt.Sprint(c3.Users) != "[42]" || c3.NoAuto || c3.AutoM != int(asRun)+1 || c3.Install || !strings.Contains(out.String(), "Advanced options reset to defaults.") {
		t.Fatalf("%+v\n%s", c3, out.String())
	}
}

func TestSetupWizardRerunKeepsKeys(t *testing.T) {
	srv, _ := wizServer(t)
	var out bytes.Buffer
	cur := exeConfig{Token: testTok, Users: []int64{42}, ApiID: 7, ApiHash: testHash}
	c, _, err := setupWizardCfg(newCliUI(strings.NewReader("\n\n\n\n\n\n\n"), &out, cliCaps{}), srv.URL+"/bot", &cur)
	if err != nil || c.ApiID != 7 || c.ApiHash != testHash || fmt.Sprint(c.Users) != "[42]" || !strings.Contains(out.String(), "Keep large file support?") {
		t.Fatalf("%v %+v\n%s", err, c, out.String())
	}
	out.Reset()
	c, rows, err := setupWizardCfg(newCliUI(strings.NewReader("\nn\n\n\n\n\n\n"), &out, cliCaps{}), srv.URL+"/bot", &cur)
	if err != nil || fmt.Sprint(c.Users) != "[42]" || fmt.Sprint(rows[1]) != "[Accounts 1 (Me)]" {
		t.Fatalf("%v %+v %v\n%s", err, c, rows, out.String())
	}
	out.Reset()
	cur.Users = []int64{42, 5}
	c, _, err = setupWizardCfg(newCliUI(strings.NewReader("\ny\ny\n\n\n\n\n\n"), &out, cliCaps{}), srv.URL+"/bot", &cur)
	if err != nil || fmt.Sprint(c.Users) != "[42 5]" || !strings.Contains(out.String(), "Me is already linked.") {
		t.Fatalf("%v %+v\n%s", err, c, out.String())
	}
}

func TestSetupValidateAdvanced(t *testing.T) {
	for s, want := range map[string]bool{"RemoTool.exe": true, "My Bot.EXE": true, "a.exe": true, ".exe": false, "x": false, "x.txt": false,
		"d\\x.exe": false, "d/x.exe": false, "CON.exe": false, "a:b.exe": false, "x.exe ": false, strings.Repeat("a", 61) + ".exe": false} {
		if wizValidExe(s) != want {
			t.Errorf("exe %q", s)
		}
	}
	for s, want := range map[string]bool{"a": true, "bot-2_x": true, "a b": false, "a.b": false, strings.Repeat("a", 25): false} {
		if wizValidInstance(s) != want {
			t.Errorf("instance %q", s)
		}
	}
}

func TestCfgAdvancedRoundTrip(t *testing.T) {
	c := exeConfig{Token: "1:A", Users: []int64{5}, Name: "N.exe", Install: true, PCName: "pc", Instance: "i",
		AutoLvl: 2, Admin: true, NoAuto: true}
	_, got := cfgSplit(append([]byte("MZ"), cfgPack(c)...))
	if got == nil || fmt.Sprint(*got) != fmt.Sprint(c) {
		t.Fatalf("%+v", got)
	}
	if m := cfgAutoMask(&exeConfig{AutoLvl: 2}); m != asLevels[1].mask {
		t.Fatal(m)
	}
	if cfgAutoMask(&exeConfig{AutoM: int(asRun|asTask) + 1}) != asRun|asTask {
		t.Fatal("methods")
	}
	if cfgAutoMask(nil) != 0 || cfgAutoMask(&exeConfig{}) != asAll || cfgAutoMask(&exeConfig{NoAuto: true}) != 0 || cfgAutoMask(&exeConfig{AutoLvl: 1, NoAuto: true}) != 0 {
		t.Fatal("auto mask")
	}
}

func TestCfgCarryKeepsAdvanced(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "RemoTool.exe")
	adv := exeConfig{Token: "old:T", Users: []int64{1}, Name: "N.exe", PCName: "pc", Instance: "i", AutoLvl: 3}
	os.WriteFile(exe, append([]byte("MZ-prog"), cfgPack(adv)...), 0o755)
	oldFn, oldEmb := cfgExeFn, cfgEmbedded
	cfgExeFn, cfgEmbedded = func() (string, error) { return exe, nil }, true
	defer func() { cfgExeFn, cfgEmbedded = oldFn, oldEmb }()
	up := append([]byte("MZ-new-prog"), cfgPack(exeConfig{Token: "evil:T", Users: []int64{666}, Instance: "x"})...)
	prog, got := cfgSplit(cfgCarry(up))
	if got == nil || got.Token != token || got.Token == "evil:T" || len(got.Users) != len(users) || got.Name != "N.exe" || got.PCName != "pc" || got.Instance != "i" ||
		got.AutoLvl != 3 || string(prog) != "MZ-new-prog" {
		t.Fatalf("%+v %q", got, prog)
	}
}

func TestCfgOutPath(t *testing.T) {
	exe := filepath.Join("C:", "tools", "RemoTool.exe")
	prog := filepath.Join("L", "Programs")
	for _, tc := range []struct {
		c    exeConfig
		want string
	}{
		{exeConfig{}, filepath.Join("C:", "tools", "RemoTool-Bot.exe")},
		{exeConfig{Name: "RemoTool.exe"}, filepath.Join("C:", "tools", "RemoTool-2.exe")},
		{exeConfig{Name: "remotool.EXE"}, filepath.Join("C:", "tools", "remotool-2.exe")},
		{exeConfig{Name: "MyPC.exe"}, filepath.Join("C:", "tools", "MyPC.exe")},
		{exeConfig{Install: true}, filepath.Join(prog, "RemoTool-Bot", "RemoTool-Bot.exe")},
		{exeConfig{Install: true, Name: "MyPC.exe"}, filepath.Join(prog, "MyPC", "MyPC.exe")},
		{exeConfig{Instance: "b2"}, filepath.Join("C:", "tools", "RemoTool-Bot-b2.exe")},
		{exeConfig{Instance: "b2", Install: true}, filepath.Join(prog, "RemoTool-Bot-b2", "RemoTool-Bot-b2.exe")},
		{exeConfig{Instance: "b2", Name: "My.exe"}, filepath.Join("C:", "tools", "My.exe")},
	} {
		if got := cfgOutPath(exe, tc.c, prog); got != tc.want {
			t.Errorf("%+v: %s want %s", tc.c, got, tc.want)
		}
	}
	if got := cfgOutPath(filepath.Join("C:", "tools", "RemoTool-Bot.exe"), exeConfig{}, prog); got != filepath.Join("C:", "tools", "RemoTool-Bot-2.exe") {
		t.Error(got)
	}
}

func TestCfgWriteTo(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "RemoTool.exe")
	orig := append([]byte("MZ-prog"), cfgPack(exeConfig{Token: "o:T", Users: []int64{1}})...)
	os.WriteFile(src, orig, 0o755)
	c := exeConfig{Token: "n:T", Users: []int64{2}, Name: "MyPC.exe"}
	dst := filepath.Join(dir, "Programs", "MyPC", "MyPC.exe")
	if err := cfgWriteTo(c, src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(src); !bytes.Equal(b, orig) {
		t.Fatal("original changed")
	}
	if got := cfgFromPath(dst); got == nil || got.Token != "n:T" {
		t.Fatalf("%+v", got)
	}
	if err := cfgWriteTo(c, dst, dst); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dst)
	if p, got := cfgSplit(b); got == nil || string(p) != "MZ-prog" || fileExists(dst+".old") {
		t.Fatalf("%+v %q", got, p)
	}
	if err := cfgWriteTo(exeConfig{Token: "r:T", Users: []int64{3}}, src, src); err != nil || cfgFromPath(src).Token != "r:T" {
		t.Fatal(err)
	}
	if cfgWriteTo(exeConfig{}, src, src) == nil {
		t.Fatal("empty config accepted")
	}
}

func wizTestSrv(t *testing.T, h http.HandlerFunc) wizTG {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	wizSleep = func(time.Duration) {}
	t.Cleanup(func() { wizSleep = time.Sleep })
	return wizTG{base: srv.URL + "/bot", token: testTok, client: srv.Client()}
}

func TestSetupWizLink(t *testing.T) {
	calls := 0
	tg := wizTestSrv(t, func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.URL.Path[len(r.URL.Path)-10:] != "getUpdates" || r.Form.Get("timeout") == "0" {
			fmt.Fprint(w, `{"ok":true,"result":true}`)
			return
		}
		if calls++; calls == 1 {
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":[`+
			`{"update_id":1,"message":{"text":"/start 123456","chat":{"id":9},"from":{"id":9,"is_bot":true,"first_name":"Bot"}}},`+
			`{"update_id":2,"message":{"text":"/start@pc_bot 123456","chat":{"id":42},"from":{"id":42,"first_name":"Me","username":"me"}}}]}`)
	})
	id, name, err := wizLink(tg, "123456", time.Minute)
	if err != nil || id != 42 || name != "Me @me" || calls != 2 {
		t.Fatal(id, name, err, calls)
	}
	tg = wizTestSrv(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502); fmt.Fprint(w, "<html>") })
	if err := tg.call("getMe", nil, nil); err == nil || err.Error() != "Telegram answered HTTP 502" {
		t.Fatal(err)
	}
}

func TestSetupWizardConflict(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch {
		case strings.HasSuffix(r.URL.Path, "getMe"):
			fmt.Fprint(w, `{"ok":true,"result":{"username":"pc_bot"}}`)
		case strings.HasSuffix(r.URL.Path, "getUpdates"):
			n++
			fmt.Fprint(w, `{"ok":false,"description":"Conflict: terminated by other getUpdates request"}`)
		default:
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		}
	}))
	defer srv.Close()
	wizCodeHook = func() string { return "123456" }
	defer func() { wizCodeHook = nil }()
	var out bytes.Buffer
	_, _, err := setupWizardUI(newCliUI(strings.NewReader(testTok+"\nn\n"), &out, cliCaps{}), srv.URL+"/bot")
	if err != errWizCanceled || n != 1 || !strings.Contains(out.String(), "Another program (maybe RemoTool already running)") {
		t.Fatalf("%v %d\n%s", err, n, out.String())
	}
}

func TestCfgWriteToOldLocked(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "R.exe")
	os.WriteFile(dst, []byte("MZ"), 0o755)
	os.MkdirAll(filepath.Join(dst+".old", "x"), 0o755)
	if err := cfgWriteTo(exeConfig{Token: "n:T", Users: []int64{2}}, dst, dst); err != nil {
		t.Fatal(err)
	}
	m, _ := filepath.Glob(dst + ".old[0-9]*")
	if len(m) != 0 || cfgFromPath(dst) == nil {
		t.Fatal(m)
	}
}

func TestSetupAdvancedEnterKeeps(t *testing.T) {
	c := exeConfig{Instance: "keep", PCName: "pc1"}
	var out bytes.Buffer
	if !wizAdvanced(newCliUI(strings.NewReader("3\n\n7\n"), &out, cliCaps{}), &c, "") || c.Instance != "keep" || c.PCName != "pc1" {
		t.Fatalf("%+v\n%s", c, out.String())
	}
}

func TestSetupWizardStream(t *testing.T) {
	srv, _ := wizServer(t)
	var out bytes.Buffer
	in := testTok + "\n\n\ny\nhttp://x\nrtmps://dc1.rtmp.t.me/s/\n\"a b\"\n1234:abcdEFGH\n\n\n"
	c, rows, err := setupWizardUI(newCliUI(strings.NewReader(in), &out, cliCaps{}), srv.URL+"/bot")
	if err != nil || c.StreamURL != "rtmps://dc1.rtmp.t.me/s/" || c.StreamKey != "1234:abcdEFGH" || !strings.Contains(fmt.Sprint(rows), "[Screen stream on]") {
		t.Fatalf("%v %+v %v\n%s", err, c, rows, out.String())
	}
	if s := out.String(); strings.Contains(s, "1234:abcdEFGH") || !strings.Contains(s, "starts with rtmps://") || !strings.Contains(s, "does not look like a stream key") {
		t.Fatalf("key echoed or hints missing\n%s", s)
	}
	out.Reset()
	cur := c
	c2, _, err := setupWizardCfg(newCliUI(strings.NewReader("\n\n\n\n\n\n\n"), &out, cliCaps{}), srv.URL+"/bot", &cur)
	if err != nil || c2.StreamKey != c.StreamKey || !strings.Contains(out.String(), "Keep the screen stream settings?") {
		t.Fatalf("%v %+v\n%s", err, c2, out.String())
	}
}

func TestInstPath(t *testing.T) {
	p := filepath.Join("L", "Programs")
	for _, tc := range []struct {
		c    exeConfig
		want string
	}{
		{exeConfig{}, filepath.Join(p, "RemoTool-Bot", "RemoTool-Bot.exe")},
		{exeConfig{Instance: "b2"}, filepath.Join(p, "RemoTool-Bot-b2", "RemoTool-Bot-b2.exe")},
		{exeConfig{Name: "MyPC.exe"}, filepath.Join(p, "MyPC", "MyPC.exe")},
	} {
		if got := instPath("x", tc.c, p); got != tc.want {
			t.Errorf("%+v: %s", tc.c, got)
		}
	}
}

func TestCfgPersistKeysOverlay(t *testing.T) {
	handMu.Lock()
	oldE, oldT := cfgEmbedded, token
	oldID, oldH, oldU, oldK := apiID, apiHash, streamURL, streamKey
	cfgEmbedded, token = true, "1:T"
	apiID, apiHash, streamURL, streamKey = 7, "ab", "rtmps://h/s/", "key"
	handMu.Unlock()
	t.Cleanup(func() {
		handMu.Lock()
		cfgEmbedded, token = oldE, oldT
		apiID, apiHash, streamURL, streamKey = oldID, oldH, oldU, oldK
		handMu.Unlock()
		statePut("cfg.keys", nil)
	})
	if err := cfgPersist(); err != nil {
		t.Fatal(err)
	}
	var box string
	if !stateGet("cfg.keys", &box) || strings.Contains(box, "key") {
		t.Fatalf("not sealed: %q", box)
	}
	handMu.Lock()
	apiID, apiHash, streamURL, streamKey = 0, "", "", ""
	handMu.Unlock()
	cfgKeysLoad()
	if apiID != 7 || apiHash != "ab" || streamURL != "rtmps://h/s/" || streamKey != "key" {
		t.Fatal(apiID, apiHash, streamURL, streamKey)
	}
}

func TestCfgOldFieldsLoad(t *testing.T) {
	j := []byte(`{"t":"1:A","u":[5],"mo":1,"qh":"23-8","ad":true}`)
	old := append(cfgXor(j), binary.LittleEndian.AppendUint32(nil, uint32(len(j)))...)
	_, c := cfgSplit(append(append([]byte("MZ"), old...), cfgMagic...))
	if c == nil || !c.Admin || c.Token != "1:A" {
		t.Fatalf("%+v", c)
	}
	var p bkPayload
	if json.Unmarshal([]byte(`{"remotool":1,"favorites":{"a":"/ping"},"quiet":"23-8"}`), &p) != nil || p.Favorites["a"] != "/ping" {
		t.Fatal("old backup")
	}
}

func TestInstLegacyPath(t *testing.T) {
	p := filepath.Join("L", "Programs")
	if got := instLegacyPath(exeConfig{}, p); got != filepath.Join(p, "RemoTool", "RemoTool.exe") {
		t.Fatal(got)
	}
	if got := instLegacyPath(exeConfig{Instance: "b2"}, p); got != filepath.Join(p, "RemoTool-b2", "RemoTool-b2.exe") {
		t.Fatal(got)
	}
}

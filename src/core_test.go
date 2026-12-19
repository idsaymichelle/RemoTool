package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func fake(t *testing.T) *fakeTG {
	f := &fakeTG{}
	srv := httptest.NewServer(f)
	panelDrain()
	t.Cleanup(srv.Close)
	t.Cleanup(panelDrain)
	flushOutbox()
	api, owner, users = srv.URL+"/botT", 42, []int64{42}
	setToken("T")
	return f
}

func panelDrain() { flushOutbox(); asyncWG.Wait() }

func (f *fakeTG) snapshot() ([]string, []url.Values) {
	flushOutbox()
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.names...), append([]url.Values(nil), f.calls...)
}

func TestExtractCodeUTF16(t *testing.T) {
	text := "😀 run\nprint('привет')"
	lang, code, ok := extractCode(text, []Entity{{Type: "pre", Offset: 7, Length: 15, Language: "python"}})
	if !ok || lang != "python" || code != "print('привет')" {
		t.Fatalf("%q %q %v", lang, code, ok)
	}
	lang, code, ok = extractCode("```ps\nGet-Date\n```", nil)
	if !ok || lang != "ps" || strings.TrimSpace(code) != "Get-Date" {
		t.Fatalf("fence: %q %q %v", lang, code, ok)
	}
	if _, _, ok := extractCode("dir", nil); ok {
		t.Fatal("plain text treated as code")
	}
}

func TestHelpers(t *testing.T) {
	if l, ok := normLang("Python3"); !ok || l != "py" {
		t.Fatal(l)
	}
	if _, ok := normLang("cobol"); ok {
		t.Fatal("unknown language accepted")
	}
	if a := splitArgs(`"C:\a b.txt" D:\x`); len(a) != 2 || a[0] != `C:\a b.txt` {
		t.Fatal(a)
	}
	if a := splitArgs(`my file.txt -> other file.txt`); len(a) != 2 || a[1] != "other file.txt" {
		t.Fatal(a)
	}
	for in, want := range map[string]int{"30s": 30, "5m": 300, "2h": 7200, "1d": 86400, "10": 600} {
		if n, err := parseDelay(in); err != nil || n != want {
			t.Fatal(in, n, err)
		}
	}
	for _, bad := range []string{"", "x", "-5m", "0s"} {
		if _, err := parseDelay(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	if got := cleanOutput("\x1b[32mok\x1b[0m\r\n10%\r50%\r100%\n"); got != "ok\n100%\n" {
		t.Fatalf("%q", got)
	}
}

type fakeTG struct {
	mu       sync.Mutex
	calls    []url.Values
	names    []string
	slowSend time.Duration
}

func (f *fakeTG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/sendMessage") {
		f.mu.Lock()
		d := f.slowSend
		f.mu.Unlock()
		time.Sleep(d)
	}
	body, _ := io.ReadAll(r.Body)
	v, _ := url.ParseQuery(string(body))
	f.mu.Lock()
	f.names = append(f.names, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
	f.calls = append(f.calls, v)
	f.mu.Unlock()
	w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
}

func TestOwnerGateAndDispatch(t *testing.T) {
	f := fake(t)
	filesDir = t.TempDir()
	initCommands()

	parse := func(s string) Update {
		var u Update
		if err := json.Unmarshal([]byte(s), &u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	handleUpdate(parse(`{"update_id":1,"message":{"message_id":5,"from":{"id":7},"chat":{"id":42},"text":"/ping"}}`))
	handleUpdate(parse(`{"update_id":2,"message":{"message_id":6,"chat":{"id":42},"text":"/ping"}}`))
	handleUpdate(parse(`{"update_id":3,"callback_query":{"id":"c","from":{"id":7},"message":{"message_id":1,"chat":{"id":42}},"data":"p:home"}}`))
	if names, _ := f.snapshot(); len(names) != 0 {
		t.Fatalf("non-owner triggered API calls: %v", names)
	}
	handleUpdate(parse(`{"update_id":4,"message":{"message_id":7,"from":{"id":42},"chat":{"id":42},"text":"/ping"}}`))
	if names, calls := f.snapshot(); len(calls) != 1 || names[0] != "sendMessage" || !strings.HasPrefix(calls[0].Get("text"), "pong") {
		t.Fatalf("owner /ping: %v %v", names, calls)
	}
}

func TestFavRecursionGuard(t *testing.T) {
	fake(t)
	initCommands()
	stMut(func() { st.Favorites = map[string]string{"a": "/fav run a"} })
	handle(42, 0, "/fav run a", nil)
	if depth.Load() != 0 {
		t.Fatal("depth leaked", depth.Load())
	}
}

func TestRunnerStreamsAndStops(t *testing.T) {
	f := fake(t)
	filesDir = t.TempDir()
	cwd = t.TempDir()
	lastText := func() string {
		f.mu.Lock()
		defer f.mu.Unlock()
		for i := len(f.calls) - 1; i >= 0; i-- {
			if s := f.calls[i].Get("text"); s != "" {
				return s
			}
		}
		return ""
	}
	waitFor := func(sub string) {
		for i := 0; i < 100; i++ {
			if strings.Contains(lastText(), sub) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("no %q in %q", sub, lastText())
	}
	startRun(42, 0, "shell", "echo привет-мир", "")
	waitFor("done")
	if !strings.Contains(lastText(), "привет-мир") {
		t.Fatal(lastText())
	}
	startRun(42, 0, "shell", "exit 3", "")
	waitFor("code 3")
	startRun(42, 0, "shell", "sleep 30", "")
	time.Sleep(300 * time.Millisecond)
	for _, j := range runningJobs() {
		stopJob(j)
	}
	waitFor("stopped")
}

func TestFixes(t *testing.T) {
	if !inDir(`/tmp/A/b`, `/tmp/a`) || inDir(`/tmp/ab`, `/tmp/a`) {
		t.Fatal("inDir")
	}
	filesDir = t.TempDir()
	if _, err := featZip(filesDir + "/missing"); err == nil {
		t.Fatal("zip of a missing path must fail")
	}
	if out, err := featZip(filesDir); err != nil || !strings.HasSuffix(out, ".zip") {
		t.Fatal("zip of the temp dir", out, err)
	}
	if r := featRm("/"); !strings.HasPrefix(r, "refused") {
		t.Fatal("root delete allowed:", r)
	}
	if r := featRm(home()); !strings.HasPrefix(r, "refused") {
		t.Fatal("home delete allowed:", r)
	}
}

func TestFenceFromHistoryRuns(t *testing.T) {
	f := fake(t)
	filesDir, cwd = t.TempDir(), t.TempDir()
	initCommands()
	handle(42, 0, "```sh\necho from-history\n```", nil)
	for i := 0; i < 50; i++ {
		f.mu.Lock()
		hit := false
		for _, c := range f.calls {
			hit = hit || strings.Contains(c.Get("text"), "from-history") && strings.Contains(c.Get("text"), "done")
		}
		f.mu.Unlock()
		if hit {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("fenced history entry did not run")
}

func TestBgReadyReports(t *testing.T) {
	f := fake(t)
	handMu.Lock()
	oldS, oldC, oldA := panelScreen, panelChat, actor
	actor, panelChat, panelScreen = 42, 0, "home"
	bgLoading("t.k", "wu:v", "🧩 <b>Versions</b>")
	actor = 0
	bgReady("t.k", "wu")
	bgMu.Lock()
	_, has := bgWait["t.k"]
	bgMu.Unlock()
	panelScreen, panelChat, actor = oldS, oldC, oldA
	handMu.Unlock()
	if has {
		t.Fatal("waiter not cleared")
	}
	_, calls := f.snapshot()
	var got string
	for _, c := range calls {
		if strings.Contains(c.Get("text"), "loaded") {
			got = c.Get("text") + c.Get("reply_markup")
		}
	}
	if !strings.Contains(got, "Versions") || !strings.Contains(got, "bg:wu:v") {
		t.Fatalf("no ready message: %q", got)
	}
}

func TestEdStaleNewestWins(t *testing.T) {
	mk := func() map[string]string {
		edMu.Lock()
		defer edMu.Unlock()
		edSeq++
		p := map[string]string{"chat_id": "7", "message_id": "9", edKey: strconv.FormatUint(edSeq, 10)}
		edLast["7:9"] = p[edKey]
		return p
	}
	a, b, c := mk(), mk(), mk()
	if !edStale(a) || !edStale(b) || edStale(c) {
		t.Fatal("only the newest edit must be sent")
	}
	if edStale(map[string]string{"chat_id": "7", "message_id": "9"}) {
		t.Fatal("an unnumbered call is never skipped")
	}
	edMu.Lock()
	_, left := edLast["7:9"]
	edMu.Unlock()
	if left {
		t.Fatal("entry must be dropped once the newest is sent")
	}
}

func TestEvNotifyKey(t *testing.T) {
	for ev, want := range map[string]string{"usb.add": "notify.usb", "session.lock": "notify.lock", "power.resume": "notify.lock",
		"power.ac": "notify.power", "battery.low": "notify.power", "net.down": "notify.net", "wifi.connect": "notify.net",
		"app.installed": "notify.apps", "update.reboot": "notify.apps", "window.focus": ""} {
		if got := evNotifyKey(ev); got != want {
			t.Errorf("%s → %q, want %q", ev, got, want)
		}
		if want != "" && findSetting(want) == nil {
			t.Errorf("%s: no setting", want)
		}
	}
}

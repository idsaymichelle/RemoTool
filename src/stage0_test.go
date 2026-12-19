package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOutboxOrderAndFastLane(t *testing.T) {
	f := fake(t)
	for i := 0; i < 5; i++ {
		post(42, "m"+string(rune('0'+i)), "")
	}
	_, calls := f.snapshot()
	for i, c := range calls {
		if c.Get("text") != "m"+string(rune('0'+i)) {
			t.Fatalf("order broken at %d: %v", i, c.Get("text"))
		}
	}

	f.mu.Lock()
	f.slowSend = 1500 * time.Millisecond
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.slowSend = 0; f.mu.Unlock() }()
	initCommands()
	var u1, u2 Update
	json.Unmarshal([]byte(`{"update_id":1,"message":{"message_id":5,"from":{"id":42},"chat":{"id":42},"text":"/ping"}}`), &u1)
	json.Unmarshal([]byte(`{"update_id":2,"callback_query":{"id":"cb1","from":{"id":42},"message":{"message_id":1,"chat":{"id":42}},"data":"no:x"}}`), &u2)
	start := time.Now()
	handleUpdate(u1)
	handleUpdate(u2)
	if el := time.Since(start); el > 300*time.Millisecond {
		t.Fatalf("handlers waited for the slow send: %v", el)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		got := false
		for _, n := range f.names {
			got = got || n == "answerCallbackQuery"
		}
		f.mu.Unlock()
		if got {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("toast was stuck behind the slow sendMessage")
}

func TestEditCoalescing(t *testing.T) {
	f := fake(t)
	for i := 0; i < 10; i++ {
		editLater(42, 777, "v"+string(rune('0'+i)), "")
	}
	time.Sleep(600 * time.Millisecond)
	names, calls := f.snapshot()
	edits := 0
	last := ""
	for i, n := range names {
		if n == "editMessageText" {
			edits++
			last = calls[i].Get("text")
		}
	}
	if edits != 1 || last != "v9" {
		t.Fatalf("want 1 coalesced edit with the last text, got %d (%q)", edits, last)
	}
	editLater(42, 888, "stale", "")
	edit(42, 888, "final", "")
	time.Sleep(2500 * time.Millisecond)
	names, calls = f.snapshot()
	for i, n := range names {
		if n == "editMessageText" && calls[i].Get("text") == "stale" {
			t.Fatal("stale streaming edit was sent after the final one")
		}
	}
}

func TestSettings(t *testing.T) {
	saved := st.Settings
	stMut(func() { st.Settings = map[string]any{} })
	defer stMut(func() { st.Settings = saved })
	if settingDur("sampler.interval") != 2*time.Second || !settingBool("ui.reply_keyboard") {
		t.Fatal("defaults")
	}
	if _, err := setSetting("sampler.interval", "500ms"); err == nil {
		t.Fatal("below minimum accepted")
	}
	if _, err := setSetting("sampler.interval", "5с"); err != nil || settingDur("sampler.interval") != 5*time.Second {
		t.Fatal("russian duration", err)
	}
	if _, err := setSetting("perf.memory_limit", "abc"); err == nil {
		t.Fatal("non-number accepted")
	}
	setSetting("perf.memory_limit", "128")
	b, _ := json.Marshal(st.Settings)
	stMut(func() { st.Settings = map[string]any{} })
	json.Unmarshal(b, &st.Settings)
	if settingInt("perf.memory_limit") != 128 {
		t.Fatal("int after round trip", settingInt("perf.memory_limit"))
	}
	setSetting("perf.memory_limit", "default")
	if settingInt("perf.memory_limit") != 0 {
		t.Fatal("reset to default")
	}
	if _, err := setSetting("run.shell", "bash"); err == nil {
		t.Fatal("enum outside the list accepted")
	}
	if _, err := setSetting("nope.key", "1"); err == nil {
		t.Fatal("unknown key accepted")
	}
	if !strings.Contains(settingsText(), "sampler.interval") {
		t.Fatal("settings text")
	}
}

func TestActionsAndSteps(t *testing.T) {
	if _, err := parseStepLine("nope"); err == nil {
		t.Fatal("unknown action accepted")
	}
	if _, err := parseStepLine("media key=jump"); err == nil {
		t.Fatal("enum outside the list accepted")
	}
	s, err := parseStepLine(`notify привет мир`)
	if err != nil || s.Args["text"] != "привет мир" {
		t.Fatal("bare value fills the first param", s, err)
	}

	asked := 0
	confirmFn = func(int64, string, time.Duration) bool { asked++; return false }
	defer func() { confirmFn = confirmWait }()
	ran := false
	actions["t_danger"] = &Action{ID: "t_danger", Danger: true, Run: func(context.Context, int64, map[string]string) (string, error) {
		ran = true
		return "", nil
	}}
	actions["t_stuck"] = &Action{ID: "t_stuck", Run: func(context.Context, int64, map[string]string) (string, error) {
		time.Sleep(5 * time.Second)
		return "", nil
	}}
	defer delete(actions, "t_danger")
	defer delete(actions, "t_stuck")

	if _, err := runSteps(context.Background(), 42, []Step{{Do: "t_danger"}}, OriginEvent); err == nil || ran || asked != 1 {
		t.Fatal("dangerous automatic step must ask and stop on no", err, ran, asked)
	}
	if _, err := runSteps(context.Background(), 42, []Step{{Do: "t_danger"}}, OriginUser); err != nil || !ran || asked != 1 {
		t.Fatal("owner-started step runs without asking", err, ran, asked)
	}
	start := time.Now()
	_, err = runSteps(context.Background(), 42, []Step{{Do: "t_stuck", Timeout: "200ms"}}, OriginUser)
	if err == nil || time.Since(start) > time.Second {
		t.Fatal("stuck step must time out", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	if _, err := runSteps(ctx, 42, []Step{{Do: "delay", Args: map[string]string{"for": "10s"}}}, OriginUser); !errors.Is(err, context.Canceled) && err == nil {
		t.Fatal("delay must stop on cancel", err)
	}
}

func TestBusAndSampler(t *testing.T) {
	ch := bus.Sub("t_topic", 1)
	bus.Pub(Event{Topic: "t_topic", Text: "a"})
	before := bus.drops.Load()
	bus.Pub(Event{Topic: "t_topic", Text: "b"})
	if e := <-ch; e.Text != "a" || bus.drops.Load() != before+1 {
		t.Fatal("bus delivery/drop", e.Text)
	}
	trgEmit("session.lock", "", nil)
	if !screenLock.Load() {
		t.Fatal("lock flag")
	}
	trgEmit("session.unlock", "", nil)
	if screenLock.Load() {
		t.Fatal("unlock flag")
	}
	s := sampleNow()
	if p := lastSnap.Load(); p == nil || p.MemTotal != s.MemTotal {
		t.Fatal("snapshot cache")
	}
}

func TestStateMigration(t *testing.T) {
	legacy := filepath.Join(dataDir(), "tgremote.json")
	os.Remove(stateFile())
	os.WriteFile(legacy, []byte(`{"favorites":{"a":"/ping"},"mon":true}`), 0o600)
	defer os.Remove(stateFile())
	saved := st
	defer stMut(func() { st = saved })
	stMut(func() { st = botState{} })
	loadState()
	if st.Favorites["a"] != "/ping" || st.Schema != 2 || st.Settings == nil || st.Settings["notify.usb"] != true || st.Mon {
		t.Fatalf("migration: %+v", st)
	}
	if _, err := os.Stat(legacy); err == nil {
		t.Fatal("legacy file left behind")
	}
}

func TestCheckerFixes(t *testing.T) {
	os.WriteFile(stateFile(), []byte(`{"totp":"SECRET",`), 0o600)
	os.Remove(stateFile() + ".bak")
	saved := st
	defer stMut(func() { st = saved; stateWarning = "" })
	loadState()
	matches, _ := filepath.Glob(stateFile() + ".broken-*")
	if len(matches) != 1 || stateWarning == "" {
		t.Fatal("broken state not preserved", matches)
	}
	for _, m := range matches {
		os.Remove(m)
	}
	os.Remove(stateFile())

	fake(t)
	done := make(chan bool, 1)
	go func() { done <- confirmWait(42, "test?", 5*time.Second) }()
	var tok string
	for i := 0; i < 50 && tok == ""; i++ {
		time.Sleep(10 * time.Millisecond)
		handMu.Lock()
		for k := range pending {
			tok = k
		}
		handMu.Unlock()
	}
	handMu.Lock()
	onButton(42, "no:"+tok)
	handMu.Unlock()
	select {
	case v := <-done:
		if v {
			t.Fatal("No returned yes")
		}
	case <-time.After(time.Second):
		t.Fatal("No did not answer the waiter")
	}

	if s, err := parseStepLine(`notify text="a -> b"`); err != nil || s.Args["text"] != "a -> b" {
		t.Fatal("quoted arrow", s, err)
	}
}

func TestSwapExeRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "RemoTool.exe")
	os.WriteFile(exe, []byte("old"), 0o755)

	if err := swapExe(exe, []byte("new"), func(string) bool { return false }); err == nil {
		t.Fatal("failed start reported as success")
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatalf("rollback left %q", b)
	}
	if _, err := os.Stat(exe + ".old"); err == nil {
		t.Fatal("backup left behind after rollback")
	}

	var seen string
	if err := swapExe(exe, []byte("new"), func(p string) bool { b, _ := os.ReadFile(p); seen = string(b); return true }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" || seen != "new" {
		t.Fatalf("update not applied: %q %q", b, seen)
	}
}

func TestCleanTemp(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "old.txt"), filepath.Join(dir, "fresh.txt")
	os.WriteFile(old, []byte("x"), 0o600)
	os.WriteFile(fresh, []byte("x"), 0o600)
	past := time.Now().Add(-48 * time.Hour)
	os.Chtimes(old, past, past)
	cleanTemp(dir, 24*time.Hour)
	if _, err := os.Stat(old); err == nil {
		t.Fatal("old leftover kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh file removed")
	}
}

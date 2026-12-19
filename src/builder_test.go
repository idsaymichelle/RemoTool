package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuilderFlow(t *testing.T) {
	fake(t)
	handMu.Lock()
	defer handMu.Unlock()
	saved := sc.list
	defer func() { sc.mu.Lock(); sc.list = saved; sc.mu.Unlock(); bd = nil }()

	builderButton(42, "new")
	builderButton(42, "t:metric")
	builderButton(42, "m:0")
	builderButton(42, "op:>")
	builderButton(42, "v:90")
	builderButton(42, "f:5m")
	if bd.stage != "steps" || bd.draft.Triggers[0].Metric != "cpu" || bd.draft.Triggers[0].Value != 90 {
		t.Fatalf("trigger: %+v", bd.draft.Triggers)
	}
	builderButton(42, "add")
	builderButton(42, "a:notify")
	if bd.awaiting != "param" {
		t.Fatal("notify text should be asked", bd.awaiting)
	}
	if !builderText(42, "жарко") || len(bd.draft.Steps) != 1 || bd.draft.Steps[0].Args["text"] != "жарко" {
		t.Fatalf("param answer: %+v", bd.draft.Steps)
	}
	builderButton(42, "add")
	builderButton(42, "a:media")
	builderButton(42, "pv:play")
	if len(bd.draft.Steps) != 2 || bd.draft.Steps[1].Args["key"] != "play" {
		t.Fatalf("enum param: %+v", bd.draft.Steps)
	}
	initCommands()
	if builderText(42, "/status") {
		t.Fatal("a command must not be eaten by the builder")
	}
	if isBotCommand("/Movie night") || !isBotCommand("/status@bot now") {
		t.Fatal("isBotCommand")
	}
	builderButton(42, "save")
	if bd != nil {
		t.Fatal("draft should be cleared after save")
	}
	var found *Scenario
	for _, s := range sc.list {
		if len(s.Steps) == 2 && s.Steps[0].Do == "notify" {
			found = s
		}
	}
	if found == nil || found.Approved == "" || !strings.Contains(found.Name, "CPU") {
		t.Fatalf("saved scenario: %+v", found)
	}

	builderButton(42, "new")
	builderButton(42, "t:schedule")
	builderButton(42, "sc:custom")
	if !builderText(42, "каждые 15м") || bd.draft.Triggers[0].Cron != "*/15 * * * *" {
		t.Fatalf("custom schedule: %+v", bd.draft.Triggers)
	}
	builderText(42, "x")
	builderButton(42, "cancel")
	if bd != nil {
		t.Fatal("cancel")
	}
}

func TestParseImport(t *testing.T) {
	good, _ := json.Marshal(rtExport{RemoTool: 1, Settings: map[string]any{"perf.eco": false, "perf.memory_limit": 128.0}})
	if _, err := parseImport(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"remotool":2}`, `not json`, `{"remotool":1,"settings":{"nope":1}}`,
		`{"remotool":1,"settings":{"perf.memory_limit":99999}}`, `{"remotool":1,"alerts":"x"}`,
	} {
		if _, err := parseImport([]byte(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestImportSafety(t *testing.T) {
	if _, err := parseImport([]byte(`{"remotool":1,"alerts":{"rules":[{"id":"x","metric":"cpu","op":">"}]}}`)); err == nil {
		t.Fatal("alert rule without warn/crit accepted")
	}
	raw := `{"remotool":1,"scenarios":[{"schema":1,"id":"evil","name":"e","enabled":true,"trusted":true,
		"triggers":[{"type":"startup"}],"steps":[{"do":"kill","args":{"name":"x"}}]}]}`
	e, err := parseImport([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	var scs []Scenario
	json.Unmarshal(e.Scenarios, &scs)
	if len(scs) != 1 || scs[0].Trusted {
		t.Fatal("trusted flag kept on import")
	}
	if r := importRisk(e.Scenarios); len(r) != 1 {
		t.Fatal("dangerous auto-start scenario not reported", r)
	}
	if _, err := parseImport([]byte(`{"remotool":1,"scenarios":[{"schema":1,"id":"bad id!","name":"e","steps":[{"do":"lock"}]}]}`)); err == nil {
		t.Fatal("unsafe scenario id accepted")
	}
	for _, c := range []string{"/sc run x", "/do kill a", "/import"} {
		if commandStepAllowed(c) == nil {
			t.Fatal("allowed", c)
		}
	}
	if commandStepAllowed("/report") != nil {
		t.Fatal("/report must be allowed")
	}
	kb := kbJSON(kbRows{{btn("ok", "a:x"), btn("long", strings.Repeat("z", 70))}})
	if strings.Contains(kb, "zzz") || !strings.Contains(kb, "a:x") {
		t.Fatal(kb)
	}
}

func TestAuditFixes(t *testing.T) {
	for in, want := range map[string]string{"video.mp4.001": "video.mp4|001", "a.123": "a|123", "x.12": "", ".001": "", "file.0a1": ""} {
		got := ""
		if m := trPartRe.FindStringSubmatch(in); m != nil {
			got = m[1] + "|" + m[2]
		}
		if got != want {
			t.Fatalf("%s: %q, want %q", in, got, want)
		}
	}
	if err := joinParts(42, "nothing-sent-"+t.Name(), t.TempDir()); err == nil {
		t.Fatal("/join without parts must explain, not stay silent")
	}
}

func TestBuilderNewTriggers(t *testing.T) {
	fake(t)
	handMu.Lock()
	defer handMu.Unlock()
	defer func() { bd = nil }()
	dir := t.TempDir()
	for _, k := range []struct{ btn, ans string }{
		{"win", "YouTube"}, {"bat", "25"}, {"file", dir},
	} {
		builderButton(42, "new")
		builderButton(42, "t:"+k.btn)
		if bd.awaiting == "" {
			t.Fatal("no question for", k.btn)
		}
		if !builderText(42, k.ans) || bd.stage != "steps" || len(bd.draft.Triggers) != 1 {
			t.Fatalf("%s: %+v", k.btn, bd)
		}
		tr := bd.draft.Triggers[0]
		switch k.btn {
		case "win":
			if tr.Event != "window.focus" || tr.Match["title~"] != "YouTube" {
				t.Fatal(tr)
			}
		case "bat":
			if tr.Type != "metric" || tr.Metric != "battery" || tr.Op != "<" || tr.Value != 25 {
				t.Fatal(tr)
			}
		case "file":
			if tr.Event != "file.new" || tr.Match["dir"] == "" {
				t.Fatal(tr)
			}
		}
	}
	builderButton(42, "new")
	builderButton(42, "t:bat")
	builderText(42, "150")
	if bd.stage == "steps" {
		t.Fatal("a bad threshold was accepted")
	}
	builderButton(42, "t:file")
	builderButton(42, "new")
	builderButton(42, "t:file")
	builderText(42, filepath.Join(dir, "missing"))
	if bd.stage == "steps" {
		t.Fatal("a nonexistent folder was accepted")
	}

	builderButton(42, "new")
	builderButton(42, "t:schedule")
	builderButton(42, "sc:0")
	if bd.stage != "catch" {
		t.Fatal(bd.stage)
	}
	builderButton(42, "cu:skip")
	if bd.stage != "steps" || bd.draft.Triggers[0].Catchup != "skip" {
		t.Fatalf("%+v", bd.draft.Triggers)
	}
	builderButton(42, "new")
	builderButton(42, "t:metric")
	text, _ := builderScreen()
	if !strings.Contains(text, "part 1 of 4") {
		t.Fatal(text)
	}
	builderButton(42, "m:0")
	if text, _ = builderScreen(); !strings.Contains(text, "part 2 of 4") {
		t.Fatal(text)
	}
}

func TestBuilderLabelsFit(t *testing.T) {
	fake(t)
	handMu.Lock()
	defer handMu.Unlock()
	defer func() { bd = nil }()
	builderButton(42, "new")
	_, rows := builderScreen()
	for _, row := range rows {
		for _, b := range row {
			if len([]rune(b["text"])) > 14 && len(row) > 1 {
				t.Fatal("a long caption in a shared row:", b["text"])
			}
		}
	}
}

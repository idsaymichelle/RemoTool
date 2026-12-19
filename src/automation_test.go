package main

import (
	"slices"
	"strings"
	"testing"
)

func TestAxItems(t *testing.T) {
	chkSetup(t, Check{ID: "c1", Kind: "disk", Target: "C"})
	sc.mu.Lock()
	savedSc := sc.list
	sc.list = []*Scenario{
		{ID: "r1", Name: "Night lock", Enabled: true, Triggers: []Trigger{{Type: "schedule", Cron: "0 23 * * *"}}, Steps: []Step{{Do: "lock"}}},
		{ID: "r2", Name: "Mute", Steps: []Step{{Do: "notify", Args: map[string]string{"text": "x"}}}},
		{ID: "r3", Name: "By timer", Triggers: []Trigger{{Type: "command"}}, Steps: []Step{{Do: "lock"}}},
	}
	sc.mu.Unlock()
	handMu.Lock()
	savedSched, savedFav := st.Sched, st.Favorites
	stMut(func() {
		st.Sched = []schedJob{{ID: 7, Next: 2000000000, Cmd: "/sc run r3"}, {ID: 8, Every: 3600, Next: 2000000000, Cmd: "/screen"}}
		st.Favorites = map[string]string{"Disk": "/df"}
	})
	items := axItems()
	text, rows := axScreen(0)
	stMut(func() { st.Sched, st.Favorites = savedSched, savedFav })
	handMu.Unlock()
	t.Cleanup(func() { sc.mu.Lock(); sc.list = savedSc; sc.mu.Unlock() })

	var whens []string
	for _, it := range items {
		whens = append(whens, it.When+" → "+it.Then)
	}
	all := strings.Join(whens, "\n")
	for _, want := range []string{"⏰", "📌 your button → ", "🔔 ", "⏳ once at", "→ ▶ By timer", "⏰ every 1h", "⌨️ /df", "⚡ PC turned on → 💬 message me"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
	if strings.Count(all, "By timer") != 1 {
		t.Errorf("a rule started by a timer must be listed once:\n%s", all)
	}
	pcOn := slices.IndexFunc(items, func(it axItem) bool { return it.Fixed })
	firstCheck := slices.IndexFunc(items, func(it axItem) bool { return strings.HasPrefix(it.When, "🔔 ") })
	if items[0].Label != "Night lock" || pcOn < 0 || !strings.HasPrefix(items[pcOn].When, "⚡ PC turned on") || firstCheck < pcOn {
		t.Errorf("order: yours first, then PC turned on, then the checks and PC events:\n%s", all)
	}
	if !strings.Contains(text, "Automation on") || len(text) > 4096 {
		t.Error(text)
	}
	quick := 0
	for _, b := range rows[0] {
		if strings.HasPrefix(b["text"], "▶ ") {
			quick++
		}
	}
	if quick != 2 {
		t.Errorf("quick row %v", rows[0])
	}
}

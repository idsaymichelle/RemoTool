package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type bdState struct {
	draft    Scenario
	stage    string
	trig     Trigger
	action   string
	pi       int
	args     map[string]string
	awaiting string
	askedAt  time.Time
	askChat  int64
	askMsg   int64
	askSeq   int
	page     int
}

var bd *bdState

var bdSchedules = []struct{ Title, Cron string }{
	{"Daily 9:00", "0 9 * * *"}, {"Weekdays 9:00", "0 9 * * 1-5"}, {"Daily 23:00", "0 23 * * *"},
	{"Every hour", "0 * * * *"}, {"Every 15 min", "*/15 * * * *"},
}

var bdMetrics = []struct{ Key, Title string }{
	{"cpu", "CPU %"}, {"mem.used%", "Memory %"}, {"disk.used%", "Disk %"}, {"gpu.util", "GPU %"},
	{"battery", "Battery %"}, {"idle", "Idle, min"},
}

const bdPage = 8

func bdMetricTitle(k string) string {
	for _, m := range bdMetrics {
		if m.Key == k {
			return m.Title
		}
	}
	return k
}

func bdEventTitle(name string) string {
	for _, e := range pcEventCatalog() {
		if e.Name == name {
			return e.Title
		}
	}
	return name
}

func bdEvents() []struct{ Name, Title string } {
	var out []struct{ Name, Title string }
	for _, e := range pcEventCatalog() {
		if !strings.HasPrefix(e.Name, "file.") {
			out = append(out, e)
		}
	}
	return out
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func bdTriggerText(t Trigger) string {
	switch t.Type {
	case "schedule":
		for _, s := range bdSchedules {
			if s.Cron == t.Cron {
				return "⏰ " + s.Title
			}
		}
		return "⏰ on schedule " + t.Cron
	case "metric":
		v := strconv.FormatFloat(t.Value, 'f', -1, 64)
		if t.Metric == "idle" {
			v = strconv.Itoa(int(t.Value/60)) + " min"
		}
		s := fmt.Sprintf("📊 %s %s %s", bdMetricTitle(t.Metric), t.Op, v)
		if t.For != "" && t.For != "0s" {
			s += " for longer than " + t.For
		}
		return s
	case "event":
		var kv []string
		for k, v := range t.Match {
			kv = append(kv, strings.TrimSuffix(k, "~")+" "+map[bool]string{true: "contains", false: "="}[strings.HasSuffix(k, "~")]+" "+trunc(v, 30))
		}
		sort.Strings(kv)
		return "⚡ " + bdEventTitle(t.Event) + map[bool]string{true: " (" + strings.Join(kv, ", ") + ")", false: ""}[len(kv) > 0]
	case "startup":
		return "🚀 when the bot starts"
	}
	return "👆 manually (by button or /sc run)"
}

func bdStepText(s Step) string {
	a := actions[s.Do]
	title := s.Do
	if a != nil {
		title = a.Title
	}
	var kv []string
	for k, v := range s.Args {
		kv = append(kv, k+"="+v)
	}
	sort.Strings(kv)
	if len(kv) > 0 {
		return title + " (" + trunc(strings.Join(kv, ", "), 60) + ")"
	}
	return title
}

func bdSummary() string {
	var b strings.Builder
	b.WriteString("🛠 <b>Scenario builder</b>\n\n")
	if bd.draft.Name != "" {
		b.WriteString("Name: <b>" + esc(bd.draft.Name) + "</b>\n")
	}
	if len(bd.draft.Triggers) > 0 {
		b.WriteString("<b>Starts</b>: " + esc(bdTriggerText(bd.draft.Triggers[0])) + "\n")
	} else {
		b.WriteString("<b>Starts</b>: <i>not chosen yet</i>\n")
	}
	if len(bd.draft.Steps) == 0 {
		b.WriteString("<b>Does</b>: <i>nothing yet</i>\n")
	} else {
		b.WriteString("<b>Does</b>:\n")
		for i, s := range bd.draft.Steps {
			mark := ""
			if a := actions[s.Do]; a != nil && a.Danger {
				mark = " ⚠️"
			}
			fmt.Fprintf(&b, "  %d. %s%s\n", i+1, esc(bdStepText(s)), mark)
		}
	}
	return b.String()
}

func builderScreen() (string, kbRows) {
	if roleOf(panelActor()) == roleViewer {
		return "🤖 <b>Automation</b>\n\n<b>🔔 Checks</b>\nWhat the bot watches on the PC and its current state.", kbRows{{btn("🔔 Checks", "p:ck")}, nav("builder")}
	}
	if bd == nil {
		return axScreen(0)
	}
	text := bdSummary()
	cancel := []map[string]string{btn("❌ Cancel", "b:cancel")}
	switch bd.stage {
	case "trigger":
		return text + "\n<b>Step 1 of 3: when?</b>\n" +
			"• ⏰ Repeat: every day, on weekdays, every hour, or your own schedule.\n" +
			"• ⏳ Once later: in 30 minutes, in 3 hours, tomorrow.\n" +
			"• 🔔 Something is wrong: a disk fills up, a program or service stops, a site does not open. The bot watches it and messages you.\n" +
			"• ⚡ PC event, 📊 Load, 🔋 Battery, 🪟 Window, 📂 New file: when that happens on the PC.\n" +
			"• 🔗 If problem: when one of your 🔔 checks finds a problem, do more than a message.\n" +
			"• 📌 My button: only when you tap it. It also appears on top of the list.\n" +
			"• 🚀 Bot start: each time the bot starts.", kbRows{
			{btn("⏰ Repeat", "b:t:schedule"), btn("⏳ Once later", "b:go:jobs:new")},
			{btn("🔔 Something wrong", "b:go:ck:n")},
			{btn("⚡ PC event", "b:t:event"), btn("📊 Load", "b:t:metric")},
			{btn("🔋 Battery", "b:t:bat"), btn("🪟 Window", "b:t:win")},
			{btn("📂 New file", "b:t:file"), btn("🚀 Bot start", "b:t:startup")},
			{btn("🔗 If problem", "b:t:ckfail"), btn("📌 My button", "b:t:command")},
			cancel,
		}
	case "sched":
		var rows kbRows
		for i, s := range bdSchedules {
			rows = append(rows, []map[string]string{btn(s.Title, "b:sc:"+strconv.Itoa(i))})
		}
		return text + "\n<b>Step 1 of 3: exactly when?</b>\nPick a preset or \"✏️ Custom\": \"at 9:00 on mon-fri\", \"every 15m\".", append(rows, []map[string]string{btn("✏️ Custom", "b:sc:custom")}, cancel)
	case "catch":
		return text + "\n<b>Step 1 of 3: if the PC was asleep?</b>\nThe time passed while the PC was off or asleep. Run the missed start?", kbRows{
			{btn("Up to 10 min", "b:cu:"), btn("Skip", "b:cu:skip")}, {btn("Always run", "b:cu:run")}, cancel}
	case "metric":
		var rows kbRows
		var row []map[string]string
		for i, m := range bdMetrics {
			row = append(row, btn(m.Title, "b:m:"+strconv.Itoa(i)))
			if len(row) == 2 {
				rows, row = append(rows, row), nil
			}
		}
		if row != nil {
			rows = append(rows, row)
		}
		return text + "\n<b>Step 1 of 3, part 1 of 4: what to check?</b>\nIdle is the number of minutes without mouse or keyboard input.", append(rows, cancel)
	case "metop":
		return text + "\n<b>Step 1 of 3, part 2 of 4: " + esc(bdMetricTitle(bd.trig.Metric)) + "</b>\nAbove or below the threshold? For battery it is usually \"below\".", kbRows{
			{btn("above >", "b:op:>"), btn("below <", "b:op:<")}, cancel}
	case "metval":
		vals := []string{"20", "50", "70", "80", "90", "95"}
		if bd.trig.Metric == "battery" {
			vals = []string{"10", "15", "20", "30", "50", "80"}
		} else if bd.trig.Metric == "idle" {
			vals = []string{"5", "10", "15", "30", "60", "120"}
		}
		var row []map[string]string
		for _, v := range vals {
			row = append(row, btn(v, "b:v:"+v))
		}
		return text + "\n<b>Step 1 of 3, part 3 of 4: the value</b>\nThe scenario starts when the measurement passes this number. For idle: minutes without mouse or keyboard.", kbRows{row[:3], row[3:], {btn("✏️ Custom", "b:v:custom")}, cancel}
	case "metfor":
		return text + "\n<b>Step 1 of 3, part 4 of 4: for how long?</b>\nIt starts only if the value stays past the limit this long, so a short spike does not count.", kbRows{
			{btn("Instantly", "b:f:0s"), btn("1 min", "b:f:1m"), btn("5 min", "b:f:5m"), btn("15 min", "b:f:15m")}, cancel}
	case "event":
		cat := bdEvents()
		pages := (len(cat) + bdPage - 1) / bdPage
		bd.page = min(max(bd.page, 0), max(pages-1, 0))
		var rows kbRows
		for i := bd.page * bdPage; i < min(len(cat), (bd.page+1)*bdPage); i++ {
			rows = append(rows, []map[string]string{btn(cat[i].Title, "b:e:"+strconv.Itoa(i))})
		}
		if pages > 1 {
			rows = append(rows, []map[string]string{btn("◀", "b:ep:"+strconv.Itoa(bd.page-1)),
				btn(fmt.Sprintf("%d/%d", bd.page+1, pages), "p:noop"), btn("▶", "b:ep:"+strconv.Itoa(bd.page+1))})
		}
		return text + "\n<b>Step 1 of 3: which event?</b>\nThe scenario starts when this happens on the PC. ◀ ▶ show more events.", append(rows, cancel)
	case "action":
		ids := make([]string, 0, len(actions))
		for id := range actions {
			if !strings.HasPrefix(id, "t_") {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		pages := (len(ids) + bdPage - 1) / bdPage
		bd.page = min(max(bd.page, 0), max(pages-1, 0))
		var rows kbRows
		var row []map[string]string
		for i := bd.page * bdPage; i < min(len(ids), (bd.page+1)*bdPage); i++ {
			a := actions[ids[i]]
			label := a.Title
			if a.Danger {
				label += " ⚠️"
			}
			if len([]rune(label)) > 12 {
				if row != nil {
					rows, row = append(rows, row), nil
				}
				rows = append(rows, []map[string]string{btn(trunc(label, 28), "b:a:"+a.ID)})
				continue
			}
			row = append(row, btn(label, "b:a:"+a.ID))
			if len(row) == 2 {
				rows, row = append(rows, row), nil
			}
		}
		if row != nil {
			rows = append(rows, row)
		}
		if pages > 1 {
			rows = append(rows, []map[string]string{btn("◀", "b:ap:"+strconv.Itoa(bd.page-1)),
				btn(fmt.Sprintf("%d/%d", bd.page+1, pages), "p:noop"), btn("▶", "b:ap:"+strconv.Itoa(bd.page+1))})
		}
		return text + "\n<b>Step 2 of 3: which action?</b>\nTap the action to add. ◀ ▶ show more actions.\n\n<i>⚠️ marks an action that can close programs or lose data. When the scenario starts by itself, the bot first sends you a message here with \"Yes\" and \"No\", and the action waits for your answer.</i>", append(rows, []map[string]string{btn("◀ To steps", "b:steps")})
	case "param":
		a := actions[bd.action]
		p := a.Params[bd.pi]
		var row []map[string]string
		for _, e := range p.Enum {
			row = append(row, btn(e, "b:pv:"+e))
		}
		if row == nil {
			return text + "\n<b>" + esc(a.Title) + "</b>: " + esc(p.Title) + ": answer the ✏️ message below with your text 👇\n<i>If the question is gone, tap \"◀ To steps\" and add the step again.</i>",
				kbRows{{btn("◀ To steps", "b:steps")}}
		}
		return text + "\n<b>" + esc(a.Title) + "</b>: " + esc(p.Title), kbRows{row, {btn("◀ To steps", "b:steps")}}
	}
	rows := kbRows{{btn("➕ Add step", "b:add")}}
	hint := "\n<b>Step 2 of 3: what to do</b>\nA step is one action, for example \"set the volume\" or \"send a message\". Add one or more: they run one after another."
	if len(bd.draft.Steps) > 0 {
		hint = "\n<b>Step 3 of 3: save</b>\n• ➕ Add step: one more action.\n• ↩ Remove: drops the last step.\n• ✏️ Name: how it is listed.\n• ✅ Save: it starts working.\n\n<i>After saving, 📋 Mine → the scenario → 🧪 Check shows what it would do, without doing it.</i>"
		rows = append(rows, []map[string]string{btn("↩ Remove", "b:undo"), btn("✏️ Name", "b:name")})
		rows = append(rows, []map[string]string{btnStyle("✅ Save", "b:save", "success")})
	}
	return text + hint, append(rows, cancel)
}

func bdAsk(chatID int64, what, prompt, placeholder string) {
	bdAskDrop()
	bd.awaiting, bd.askedAt, bd.askChat = what, time.Now(), chatID
	text := "✏️ " + esc(prompt)
	if placeholder != "" {
		text += "\n<i>For example: " + esc(trunc(placeholder, 60)) + "</i>"
	}
	bdAskSend(chatID, text)
}

func bdRetry(chatID int64, warn, what string) bool {
	bd.awaiting, bd.askedAt = what, time.Now()
	bdAskSend(chatID, "⚠️ "+warn)
	return true
}

func bdAskSend(chatID int64, text string) {
	reply := push(&outQ, "sendMessage", msgParams(chatID, text, kbJSON(kbRows{{btn("✖ Cancel", "b:askx")}})), true)
	bd.askSeq++
	b, seq := bd, bd.askSeq
	safeGo(func() {
		id := msgIDOf(<-reply)
		handMu.Lock()
		defer handMu.Unlock()
		if bd == b && bd.awaiting != "" && bd.askSeq == seq {
			bdAskDrop()
			bd.askMsg = id
		} else if id != 0 {
			delMsg(chatID, id)
		}
	})
}

func bdAskDrop() {
	if bd != nil && bd.askMsg != 0 {
		delMsg(bd.askChat, bd.askMsg)
		bd.askMsg = 0
	}
}

func bdNextParam(chatID int64) {
	a := actions[bd.action]
	for bd.pi < len(a.Params) {
		p := a.Params[bd.pi]
		if len(p.Enum) > 0 {
			bd.stage = "param"
			return
		}
		bd.stage = "param"
		prompt := a.Title + ": " + p.Title
		if a.ID == "notify" || a.ID == "pc_notify" || a.ID == "say" {
			prompt += ". You can put {{metric}} (the measured value) or {{text}} (the event's own text) inside it."
		}
		bdAsk(chatID, "param", prompt, p.Title)
		return
	}
	bd.draft.Steps = append(bd.draft.Steps, Step{Do: bd.action, Args: bd.args})
	bd.stage, bd.action, bd.args, bd.awaiting = "steps", "", nil, ""
	bdAskDrop()
}

func bdSetTrigger(t Trigger) {
	bd.draft.Triggers = []Trigger{t}
	bd.stage = "steps"
}

func builderButton(chatID int64, rest string) string {
	op, arg, _ := strings.Cut(rest, ":")
	if op == "go" {
		bdAskDrop()
		bd = nil
		panelGo(chatID, arg)
		return ""
	}
	if op == "new" {
		bdAskDrop()
		bd = &bdState{stage: "trigger", draft: Scenario{Schema: 1, Enabled: true}}
		showPanel(chatID, "builder")
		return "new scenario"
	}
	if bd == nil {
		showPanel(chatID, "builder")
		return "the draft is outdated"
	}
	toast := ""
	switch op {
	case "askx":
		bdAskDrop()
		bd.awaiting = ""
		toast = "Cancelled"
	case "cancel":
		bdAskDrop()
		bd = nil
		toast = "cancelled"
	case "t":
		switch arg {
		case "schedule":
			bd.stage = "sched"
		case "metric":
			bd.stage, bd.trig = "metric", Trigger{Type: "metric"}
		case "event":
			bd.stage, bd.page = "event", 0
		case "win":
			bdAsk(chatID, "twin", "Part of the window title (for example YouTube)", "YouTube")
		case "ckfail":
			bdSetTrigger(Trigger{Type: "event", Event: "check.fail"})
		case "bat":
			bdAsk(chatID, "tbat", "Battery charge below what %? (1-99)", "20")
		case "file":
			bdAsk(chatID, "tfile", "Path to the folder to watch for a new file", `C:\Users\me\Downloads`)
		default:
			bdSetTrigger(Trigger{Type: arg})
		}
	case "sc":
		if arg == "custom" {
			bdAsk(chatID, "cron", "When to run? Write it in words. For example: \"at 9:00 on mon-fri\", \"every 2h from 9 to 18\", \"every 15m from 9 to 18\" (the last run is at 17:45) or a cron line \"0 9 * * 1-5\"", "at 9:00 on mon-fri")
		} else if i, err := strconv.Atoi(arg); err == nil && i >= 0 && i < len(bdSchedules) {
			bdSetTrigger(Trigger{Type: "schedule", Cron: bdSchedules[i].Cron})
			bd.stage = "catch"
		}
	case "cu":
		if len(bd.draft.Triggers) == 1 && (arg == "" || arg == "skip" || arg == "run") {
			bd.draft.Triggers[0].Catchup = arg
		}
		bd.stage = "steps"
	case "m":
		if i, err := strconv.Atoi(arg); err == nil && i >= 0 && i < len(bdMetrics) {
			bd.trig.Metric, bd.stage = bdMetrics[i].Key, "metop"
		}
	case "op":
		if arg == ">" || arg == "<" {
			bd.trig.Op, bd.stage = arg, "metval"
		}
	case "v":
		if arg == "custom" {
			bdAsk(chatID, "value", "Threshold: a number (for example 85; for idle, minutes)", "85")
		} else if v, err := strconv.ParseFloat(arg, 64); err == nil {
			bdSetValue(v)
		}
	case "f":
		bd.trig.For = arg
		bdSetTrigger(bd.trig)
	case "e":
		cat := bdEvents()
		if i, err := strconv.Atoi(arg); err == nil && i >= 0 && i < len(cat) {
			bdSetTrigger(Trigger{Type: "event", Event: cat[i].Name})
		}
	case "ep", "ap":
		bd.page, _ = strconv.Atoi(arg)
	case "steps":
		bd.stage, bd.awaiting = "steps", ""
		bdAskDrop()
	case "add":
		bd.stage, bd.page = "action", 0
	case "a":
		if actions[arg] != nil {
			bd.action, bd.pi, bd.args = arg, 0, map[string]string{}
			bdNextParam(chatID)
		}
	case "pv":
		a := actions[bd.action]
		if a != nil && bd.pi < len(a.Params) {
			bd.args[a.Params[bd.pi].Name] = arg
			bd.pi++
			bdNextParam(chatID)
		}
	case "undo":
		if n := len(bd.draft.Steps); n > 0 {
			bd.draft.Steps = bd.draft.Steps[:n-1]
		}
	case "name":
		bdAsk(chatID, "name", "What should the scenario be called? For example: Movie mode", "Movie mode")
	case "save":
		if bd.draft.Name == "" && len(bd.draft.Triggers) > 0 {
			bd.draft.Name = trunc(bdTriggerText(bd.draft.Triggers[0]), 40)
		}
		saved, err := scAdd(bd.draft)
		if err != nil {
			post(chatID, "⚠️ "+esc(err.Error()), "")
			return "not saved"
		}
		bdAskDrop()
		bd = nil
		post(chatID, fmt.Sprintf("✅ Rule <b>%s</b> saved (id <code>%s</code>).\nFind it in 🤖 Automation → 📋 Rules: ▶ runs it, 🧪 checks it, ⏸ turns it off", esc(saved.Name), saved.ID), "")
		toast = "saved"
	}
	showPanel(chatID, "builder")
	return toast
}

func bdSetValue(v float64) {
	if bd.trig.Metric == "idle" {
		v *= 60
	}
	bd.trig.Value, bd.stage = v, "metfor"
}

func isBotCommand(text string) bool {
	cmd, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	cmd, _, _ = strings.Cut(cmd, "@")
	_, ok := commands[cmd]
	_, code := codeCmds[cmd]
	return ok || code
}

func builderText(chatID int64, text string) bool {
	if bd == nil || bd.awaiting == "" || bd.askChat != chatID || time.Since(bd.askedAt) > 10*time.Minute {
		return false
	}
	if _, key := replyKeys[strings.TrimSpace(text)]; key {
		return false
	}
	if isBotCommand(text) && !(bd.awaiting == "param" && bd.action == "command") && bd.awaiting != "tfile" {
		bd.awaiting = ""
		bdAskDrop()
		return false
	}
	text = strings.TrimSpace(text)
	what := bd.awaiting
	bd.awaiting = ""
	bdAskDrop()
	switch what {
	case "cron":
		spec, err := humanToCron(text)
		if err != nil {
			if _, err2 := cronParse(text); err2 != nil {
				return bdRetry(chatID, "did not understand the schedule: "+esc(err.Error()), what)
			}
			spec = text
		}
		bdSetTrigger(Trigger{Type: "schedule", Cron: spec})
		bd.stage = "catch"
	case "twin", "tfile":
		t := map[string]Trigger{
			"twin":  {Type: "event", Event: "window.focus", Match: map[string]string{"title~": text}},
			"tfile": {Type: "event", Event: "file.new", Match: map[string]string{"dir": resolvePath(text)}},
		}[what]
		if text == "" || (what == "tfile" && !isDir(t.Match["dir"])) {
			return bdRetry(chatID, map[bool]string{true: "no such folder", false: "non-empty text is required"}[what == "tfile" && text != ""], what)
		}
		bdSetTrigger(t)
	case "tbat":
		v, err := strconv.Atoi(text)
		if err != nil || v < 1 || v > 99 {
			return bdRetry(chatID, "a number from 1 to 99 is required", what)
		}
		bdSetTrigger(Trigger{Type: "metric", Metric: "battery", Op: "<", Value: float64(v), For: "0s"})
	case "value":
		v, err := strconv.ParseFloat(strings.ReplaceAll(text, ",", "."), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return bdRetry(chatID, "a number is required", what)
		}
		bdSetValue(v)
	case "param":
		a := actions[bd.action]
		if a == nil || bd.pi >= len(a.Params) {
			return true
		}
		bd.args[a.Params[bd.pi].Name] = text
		bd.pi++
		bdNextParam(chatID)
	case "name":
		bd.draft.Name = trunc(text, 60)
	}
	resetPanel(chatID)
	showPanel(chatID, "builder")
	return true
}

type rtExport struct {
	RemoTool  int               `json:"remotool"`
	Exported  string            `json:"exported"`
	Scenarios json.RawMessage   `json:"scenarios,omitempty"`
	Alerts    json.RawMessage   `json:"alerts,omitempty"`
	Checks    []Check           `json:"checks,omitempty"`
	Settings  map[string]any    `json:"settings,omitempty"`
	Favorites map[string]string `json:"favorites,omitempty"`
	Timers    []schedJob        `json:"timers,omitempty"`
}

func timersMerge(list []schedJob) int {
	now, n := time.Now().Unix(), 0
	stMut(func() {
		for _, j := range list {
			if strings.TrimSpace(j.Cmd) == "" || (j.Every == 0 && j.Next <= now) || len(st.Sched) >= 100 {
				continue
			}
			if j.Every > 0 && j.Next <= now {
				j.Next = now + j.Every
			}
			st.SchedSeq++
			j.ID, j.By = st.SchedSeq, actor
			st.Sched = append(st.Sched, j)
			n++
		}
	})
	if n > 0 {
		schedKick()
	}
	return n
}

func exportAll(chatID int64) {
	scs, err := scenarioExport()
	if err != nil {
		post(chatID, "export: "+esc(err.Error()), "")
		return
	}
	e := rtExport{RemoTool: 1, Exported: time.Now().Format(time.RFC3339), Scenarios: scs}
	ckMu.Lock()
	e.Checks = append([]Check(nil), ck.Checks...)
	ckMu.Unlock()
	settingsMu.RLock()
	e.Alerts = st.Modules["alerts"]
	e.Settings = map[string]any{}
	for k, v := range st.Settings {
		e.Settings[k] = v
	}
	e.Favorites = st.Favorites
	e.Timers = append([]schedJob(nil), st.Sched...)
	b, _ := json.MarshalIndent(e, "", "  ")
	settingsMu.RUnlock()
	p := filepath.Join(filesDir, "remotool-config-"+time.Now().Format("20060102")+".json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		post(chatID, "export: "+esc(err.Error()), "")
		return
	}
	safeGo(func() {
		if sendFile("sendDocument", "document", chatID, p, "📦 RemoTool configuration. To import: 🤖 Automation → 📦 Export → 📥 Import, then send this file.") == nil {
			os.Remove(p)
		} else {
			tmpRemoveLater(p)
		}
	})
}

func parseImport(data []byte) (*rtExport, error) {
	if len(data) > 1<<20 {
		return nil, errors.New("the file is larger than 1 MB")
	}
	var e rtExport
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, fmt.Errorf("not JSON: %v", err)
	}
	if e.RemoTool != 1 {
		return nil, errors.New("this is not a RemoTool configuration file")
	}
	for k, v := range e.Settings {
		s := findSetting(k)
		if s == nil {
			return nil, fmt.Errorf("unknown setting %q", k)
		}
		if _, err := parseSetting(s, fmt.Sprint(v)); err != nil {
			return nil, fmt.Errorf("%s: %v", k, err)
		}
	}
	if len(e.Alerts) > 0 {
		var probe struct {
			Rules []AlertRule `json:"rules"`
		}
		if err := json.Unmarshal(e.Alerts, &probe); err != nil {
			return nil, fmt.Errorf("alerts: %v", err)
		}
		for _, r := range probe.Rules {
			if err := alValidate(r); err != nil {
				return nil, fmt.Errorf("alerts: %v", err)
			}
		}
	}
	for k := range e.Favorites {
		if k == "" || strings.ContainsAny(k, "\r\n") || len([]rune(k)) > 24 || !favFits(k) {
			return nil, fmt.Errorf("favorite %q: the name must be 1 to 24 characters on one line", trunc(k, 30))
		}
	}
	for i := range e.Checks {
		if err := ckValidate(e.Checks[i]); err != nil {
			return nil, fmt.Errorf("check %s: %v", ckTitle(e.Checks[i]), err)
		}
		for _, st := range e.Checks[i].Steps {
			if err := validateStep(st); err != nil {
				return nil, fmt.Errorf("check %s: %v", ckTitle(e.Checks[i]), err)
			}
		}
	}
	if len(e.Scenarios) > 0 {
		var scs []Scenario
		if err := json.Unmarshal(e.Scenarios, &scs); err != nil {
			return nil, fmt.Errorf("scenarios: %v", err)
		}
		for i := range scs {
			if err := scValidate(&scs[i]); err != nil {
				return nil, fmt.Errorf("scenario %s: %v", scs[i].ID, err)
			}
			scs[i].Trusted = false
			for _, c := range scs[i].ID {
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
					return nil, fmt.Errorf("scenario %q: the id may contain only Latin letters, digits, _ and -", scs[i].ID)
				}
			}
			if len(scs[i].ID) > 30 {
				return nil, fmt.Errorf("scenario %q: the id is longer than 30 characters", scs[i].ID)
			}
		}
		e.Scenarios, _ = json.Marshal(scs)
	}
	return &e, nil
}

func importRisk(raw json.RawMessage) []string {
	var scs []Scenario
	json.Unmarshal(raw, &scs)
	var out []string
	for _, s := range scs {
		auto := false
		for _, t := range s.Triggers {
			auto = auto || t.Type != "command"
		}
		for _, st := range s.Steps {
			if a := actions[st.Do]; a != nil && a.Danger && auto {
				out = append(out, fmt.Sprintf("«%s»: %s", s.Name, bdStepText(st)))
				break
			}
		}
	}
	return out
}

func importFile(chatID int64, f incoming) {
	if f.size > 1<<20 {
		post(chatID, "the configuration file is larger than 1 MB, so this is not it", "")
		return
	}
	data, err := downloadTelegramFile(f.fileID)
	if err != nil {
		post(chatID, "could not download: "+esc(err.Error()), "")
		return
	}
	e, err := parseImport(data)
	if err != nil {
		post(chatID, "⚠️ import: "+esc(err.Error()), "")
		return
	}
	var nsc []json.RawMessage
	json.Unmarshal(e.Scenarios, &nsc)
	q := fmt.Sprintf("import: %d rules, %d checks, %d timers, %d settings, %d favorites%s? Same-named favorites, settings and rules are replaced; identical checks are skipped, other checks are added.",
		len(nsc), len(e.Checks), len(e.Timers), len(e.Settings), len(e.Favorites), map[bool]string{true: ", alert rules", false: ""}[len(e.Alerts) > 0])
	q += " Scenarios will arrive turned off."
	if len(e.Timers) > 0 {
		var tl []string
		for i, j := range e.Timers {
			if i == 10 {
				break
			}
			when := "once"
			if j.Every > 0 {
				when = "every " + dur(int(j.Every))
			}
			tl = append(tl, when+": "+trunc(j.Cmd, 80))
		}
		q += "\n\n⚠️ These timers will run their commands by themselves after Yes:\n• " + strings.Join(tl, "\n• ")
		if len(e.Timers) > 10 {
			q += "\n\nOnly these first 10 timers are imported."
		}
	}
	if len(e.Favorites) > 0 {
		var fl []string
		for k, v := range e.Favorites {
			fl = append(fl, trunc(k, 24)+": "+trunc(v, 80))
		}
		sort.Strings(fl)
		q += "\n\nThese favorites will be added:\n• " + strings.Join(fl, "\n• ")
	}
	if risk := importRisk(e.Scenarios); len(risk) > 0 {
		q += "\n\nAll scenarios will arrive turned off: check them, then turn them on (they cannot run before that). They contain dangerous steps:\n• " + strings.Join(risk, "\n• ")
	}
	handMu.Lock()
	defer handMu.Unlock()
	askConfirm(chatID, q, func() {
		var msgs []string
		if len(nsc) > 0 {
			if n, err := scenarioImport(e.Scenarios); err != nil {
				msgs = append(msgs, "scenarios: "+err.Error())
			} else {
				msgs = append(msgs, fmt.Sprintf("scenarios: %d", n))
			}
		}
		for k, v := range e.Settings {
			if _, err := setSetting(k, fmt.Sprint(v)); err != nil {
				msgs = append(msgs, err.Error())
			}
		}
		stMut(func() {
			for k, v := range e.Favorites {
				st.Favorites[k] = v
			}
			if len(e.Alerts) > 0 {
				if st.Modules == nil {
					st.Modules = map[string]json.RawMessage{}
				}
				st.Modules["alerts"] = alDisableSteps(e.Alerts)
			}
		})
		if len(e.Alerts) > 0 {
			alertsReload()
		}
		added := 0
		for _, c := range e.Checks {
			ckSanitize(&c)
			c.By = actor
			if ckAddNew(c) {
				added++
			}
		}
		if len(e.Checks) > 0 {
			msgs = append(msgs, fmt.Sprintf("checks: added %d of %d (identical ones skipped; ones with commands are paused)", added, len(e.Checks)))
		}
		if len(e.Timers) > 0 {
			msgs = append(msgs, fmt.Sprintf("timers: added %d of %d (ones already due are skipped)", timersMerge(e.Timers[:min(len(e.Timers), 10)]), len(e.Timers)))
		}
		saveState()
		post(chatID, "✅ import done\n"+esc(strings.Join(msgs, "\n")), "")
	})
}

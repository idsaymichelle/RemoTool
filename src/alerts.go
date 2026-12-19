package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

type AlertRule struct {
	ID        string   `json:"id"`
	Metric    string   `json:"metric"`
	Op        string   `json:"op"`
	Warn      *float64 `json:"warn,omitempty"`
	Crit      *float64 `json:"crit,omitempty"`
	For       string   `json:"for,omitempty"`
	Recover   *float64 `json:"recover,omitempty"`
	Repeat    string   `json:"repeat,omitempty"`
	OnRecover bool     `json:"on_recover,omitempty"`
	Enabled   bool     `json:"enabled"`
	Steps     []Step   `json:"steps,omitempty"`
}

var (
	alMu    sync.Mutex
	alRules []AlertRule
	alNow   = time.Now
	alGo    = safeGo
	alEdit  = edit
	alSend  = func(chat int64, html, kb string, silent bool, replyTo int64) int64 {
		p := msgParams(chat, html, kb)
		if silent {
			p["disable_notification"] = "true"
		}
		if replyTo != 0 {
			p["reply_parameters"] = fmt.Sprintf(`{"message_id":%d}`, replyTo)
		}
		return msgIDOf(enqueue(&outQ, "sendMessage", p, true))
	}
)

func alF(v float64) *float64 { return &v }

func alertDefaults() []AlertRule {
	return []AlertRule{
		{ID: "cpu", Metric: "cpu", Op: ">", Warn: alF(85), Crit: alF(95), For: "5m", Recover: alF(75)},
		{ID: "bat", Metric: "battery", Op: "<", Warn: alF(15), Crit: alF(8)},
	}
}

type alStore struct {
	Rules []AlertRule `json:"rules"`
}

func alertsLoad() {
	var s alStore
	rs := alertDefaults()
	if stateGet("alerts", &s) {
		rs = s.Rules
	}
	alMu.Lock()
	alRules = rs
	alMu.Unlock()
	ckBoot()
	alMigrateLeft()
}

func alertsReload() {
	var s alStore
	if !stateGet("alerts", &s) || len(s.Rules) == 0 {
		return
	}
	alMu.Lock()
	alRules = s.Rules
	alMu.Unlock()
	alMigrateLeft()
}

func alMigrateLeft() {
	if !stateGet("checks", &ckStore{}) {
		return
	}
	alMu.Lock()
	cs, left := ckMigrate(alRules)
	alRules = left
	alMu.Unlock()
	if len(cs) == 0 {
		return
	}
	for _, c := range cs {
		ckAddNew(c)
	}
	alSave()
}

func alSave() {
	alMu.Lock()
	s := alStore{append([]AlertRule(nil), alRules...)}
	alMu.Unlock()
	statePut("alerts", s)
}

func alDur(s string) time.Duration {
	d, _ := parseHumanDuration(s)
	return d
}

func alWorse(op string, a, b float64) bool {
	if op == "<" {
		return a < b
	}
	return a > b
}

func alMatch(ms []Metric, mask string) []Metric {
	var out []Metric
	pre, suf, star := strings.Cut(mask, "*")
	for _, m := range ms {
		if (!star && m.Key == mask) || (star && len(m.Key) >= len(pre)+len(suf) && strings.HasPrefix(m.Key, pre) && strings.HasSuffix(m.Key, suf)) {
			out = append(out, m)
		}
	}
	return out
}

func alNum(v float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}

func alVal(v float64, unit string) string {
	if unit == "%" {
		return alNum(v) + "%"
	}
	return alNum(v)
}

func alName(key string) string {
	if key == "cpu" {
		return "CPU"
	}
	return key
}

func alSpan(d time.Duration) string {
	m := int(d.Minutes())
	switch {
	case m < 1:
		return "<1 min"
	case m < 60:
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

func alertButton(chatID int64, data string) string {
	return "this is an old alert; everything is now in \"🔔 Checks\""
}

const alUsage = "Format: add &lt;metric&gt; &lt;|&gt; &lt;warn&gt; [crit X] [for 5m] [recover X] [repeat 30m]\n" +
	"Example: <code>/alert add cpu &gt; 85 crit 95 for 5m recover 70 repeat 30m</code>\n" +
	"More: <code>add disk.*.used% &gt; 85 crit 95</code>, <code>add battery &lt; 20 crit 10</code>, <code>add gpu.temp &gt; 80</code>. " +
	"The rule becomes a check in \"🔔 Checks\", where you can turn it off, edit or delete it."

func alRuleLine(r AlertRule) string {
	s := fmt.Sprintf("%s %s", esc(r.Metric), esc(r.Op))
	if r.Warn != nil {
		s += " " + alNum(*r.Warn)
	}
	if r.Crit != nil {
		s += " crit " + alNum(*r.Crit)
	}
	for _, kv := range [][2]string{{"for", r.For}, {"repeat", r.Repeat}} {
		if kv[1] != "" {
			s += " " + kv[0] + " " + esc(kv[1])
		}
	}
	if r.Recover != nil {
		s += " recover " + alNum(*r.Recover)
	}
	return s
}

func alParseAdd(f []string) (AlertRule, error) {
	bad := func(m string) (AlertRule, error) { return AlertRule{}, errors.New(m) }
	if len(f) < 3 {
		return bad("a metric, an operator and a threshold are required")
	}
	if strings.Count(f[0], "*") > 1 {
		return bad("a metric mask may contain only one \"*\"")
	}
	if f[1] != ">" && f[1] != "<" {
		return bad("the operator must be > or <")
	}
	w, err := strconv.ParseFloat(f[2], 64)
	if err != nil || math.IsNaN(w) || math.IsInf(w, 0) {
		return bad("the warn threshold must be a number, not \"" + f[2] + "\"")
	}
	r := AlertRule{Metric: f[0], Op: f[1], Warn: &w, Enabled: true}
	for i := 3; i < len(f); {
		k := strings.ToLower(f[i])
		switch k {
		case "quiet", "onrecover":
			i++
			continue
		case "crit", "for", "recover", "repeat":
		default:
			return bad("unrecognized \"" + f[i] + "\"")
		}
		if i+1 >= len(f) {
			return bad("a value is required after " + k)
		}
		v := f[i+1]
		i += 2
		if k == "for" || k == "repeat" {
			if d, err := parseHumanDuration(v); err != nil || d <= 0 || d > 24*time.Hour {
				return bad(k + ": a duration up to 24h is required, for example 5m")
			}
			if k == "for" {
				r.For = v
			} else {
				r.Repeat = v
			}
			continue
		}
		x, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return bad(k + ": a number is required, not \"" + v + "\"")
		}
		if k == "crit" {
			if !alWorse(r.Op, x, w) {
				return bad("crit must be stricter than warn (for " + r.Op + ")")
			}
			r.Crit = &x
		} else {
			if !alWorse(r.Op, w, x) {
				return bad("recover must be looser than warn (for " + r.Op + ")")
			}
			r.Recover = &x
		}
	}
	return r, nil
}

func alertCmd(chatID int64, arg string) {
	f := strings.Fields(arg)
	sub := ""
	if len(f) > 0 {
		sub = strings.ToLower(f[0])
	}
	switch sub {
	case "", "list":
		panelGo(chatID, "ck")
	case "add":
		r, err := alParseAdd(f[1:])
		if err != nil {
			post(chatID, "❌ "+esc(err.Error())+"\n"+alUsage, "")
			return
		}
		cs, _ := ckMigrate([]AlertRule{r})
		if len(cs) != 1 {
			post(chatID, "❌ could not create a check from the rule\n"+alUsage, "")
			return
		}
		id := ckAdd(cs[0])
		post(chatID, "✅ added to checks: "+alRuleLine(r)+" (<code>"+id+"</code>)", "")
	default:
		post(chatID, "Alert rules are now checks: \"🔔 Checks\" (/checks). New rule: /alert add …\n"+alUsage, "")
	}
}

func alertsActive() string { return strings.Join(ckActive(), "\n") }

func alValidate(r AlertRule) error {
	switch {
	case r.ID == "" || len(r.ID) > 20:
		return fmt.Errorf("the rule has no id, or the id is longer than 20 characters")
	case r.Metric == "":
		return fmt.Errorf("%s: no metric", r.ID)
	case r.Op != ">" && r.Op != "<":
		return fmt.Errorf("%s: the operator must be > or <", r.ID)
	case r.Warn == nil && r.Crit == nil:
		return fmt.Errorf("%s: a warn or crit threshold is required", r.ID)
	}
	for _, d := range []string{r.For, r.Repeat} {
		if d != "" {
			if _, err := parseHumanDuration(d); err != nil {
				return fmt.Errorf("%s: duration %q", r.ID, d)
			}
		}
	}
	for _, st := range r.Steps {
		if err := validateStep(st); err != nil {
			return fmt.Errorf("%s: %v", r.ID, err)
		}
	}
	return nil
}

func alDisableSteps(raw []byte) []byte {
	var s alStore
	if json.Unmarshal(raw, &s) != nil {
		return raw
	}
	for i := range s.Rules {
		if len(s.Rules[i].Steps) > 0 {
			s.Rules[i].Enabled = false
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return raw
	}
	return b
}

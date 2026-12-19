package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Scenario struct {
	Schema   int       `json:"schema"`
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Enabled  bool      `json:"enabled"`
	Mode     string    `json:"mode,omitempty"`
	Triggers []Trigger `json:"triggers,omitempty"`
	If       *Cond     `json:"if,omitempty"`
	Steps    []Step    `json:"steps"`
	Timeout  string    `json:"timeout,omitempty"`
	Approved string    `json:"approved,omitempty"`
	Trusted  bool      `json:"trusted,omitempty"`
	By       int64     `json:"by,omitempty"`
}

type Trigger struct {
	Type    string            `json:"type"`
	Cron    string            `json:"cron,omitempty"`
	Metric  string            `json:"metric,omitempty"`
	Op      string            `json:"op,omitempty"`
	Value   float64           `json:"value,omitempty"`
	For     string            `json:"for,omitempty"`
	Event   string            `json:"event,omitempty"`
	Match   map[string]string `json:"match,omitempty"`
	Catchup string            `json:"catchup,omitempty"`
}

type Cond struct {
	All []Cond `json:"all,omitempty"`
	Any []Cond `json:"any,omitempty"`
	Not *Cond  `json:"not,omitempty"`
	L   string `json:"l,omitempty"`
	Op  string `json:"op,omitempty"`
	R   string `json:"r,omitempty"`
}

type scInst struct{ cancel context.CancelFunc }

type scState struct {
	run    []*scInst
	queued int
	sem    chan struct{}
	hits   []time.Time
}

type scHold struct {
	since time.Time
	fired bool
}

type scRunRec struct {
	ID, Name, Trigger string
	At                time.Time
	Dur               time.Duration
	Status            string
	Log               []string
}

var sc = struct {
	mu    sync.Mutex
	list  []*Scenario
	st    map[string]*scState
	hold  map[string]*scHold
	cron  map[string]*crSched
	runs  []scRunRec
	heavy chan struct{}
	last  time.Time
	once  sync.Once
}{st: map[string]*scState{}, hold: map[string]*scHold{}, cron: map[string]*crSched{}, heavy: make(chan struct{}, 2)}

var (
	scNowFn  = time.Now
	scNowMu  sync.RWMutex
	scNotify = func(text string) { post(owner, esc(text), "") }
)

type scCtxKey struct{}
type scChainKey struct{}
type scAutoKey struct{}

func init() {
	if actions == nil {
		actions = actionTable()
	}
	actions["scenario"] = &Action{ID: "scenario", Title: "Run a scenario", Params: []Param{{Name: "id", Type: "string", Title: "scenario id", Required: true}},
		Run: func(ctx context.Context, _ int64, a map[string]string) (string, error) {
			d, _ := ctx.Value(scCtxKey{}).(int)
			if err := scRun(ctx, a["id"], OriginScenario, nil, d+1); err != nil && !errors.Is(err, errSkipped) {
				return "", err
			}
			return "", nil
		}}
}

func scHash(s Scenario) string {
	s.Approved, s.Enabled, s.By = "", false, 0
	b, _ := json.Marshal(s)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func scCondDepth(c *Cond) int {
	if c == nil {
		return 0
	}
	m := 0
	for i := range c.All {
		m = max(m, scCondDepth(&c.All[i]))
	}
	for i := range c.Any {
		m = max(m, scCondDepth(&c.Any[i]))
	}
	return m + 1 + scCondDepth(c.Not)
}

func scValidate(s *Scenario) error {
	if len(s.ID) > 40 {
		return errors.New("the scenario id is longer than 40 characters")
	}
	if len(s.Steps) == 0 || len(s.Steps) > 50 {
		return errors.New("1 to 50 steps are required")
	}
	for i, st := range s.Steps {
		if err := validateStep(st); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		if a := actions[st.Do]; a != nil && a.Danger {
			for _, v := range st.Args {
				if scUsesEventVars(v) {
					return fmt.Errorf("step %d: {{text}} and {{event.*}} cannot be used in dangerous steps (⚠️) because they come from the outside world", i+1)
				}
			}
		}
	}
	switch s.Mode {
	case "":
		s.Mode = "single"
	case "single", "restart", "queued", "parallel":
	default:
		return fmt.Errorf("mode %q: single | restart | queued | parallel", s.Mode)
	}
	if s.Timeout == "" {
		s.Timeout = "10m"
	}
	if d, err := parseHumanDuration(s.Timeout); err != nil || d <= 0 {
		return fmt.Errorf("invalid timeout %q", s.Timeout)
	}
	if scCondDepth(s.If) > 8 {
		return errors.New("the condition is nested too deeply")
	}
	for _, t := range s.Triggers {
		switch t.Type {
		case "command", "startup":
		case "event":
			if !scKnownEvent(t.Event) {
				return fmt.Errorf("event %q: an exact name from the list is required (/build → PC event)", t.Event)
			}
			if strings.HasPrefix(t.Event, "file.") && strings.TrimSpace(t.Match["dir"]) == "" {
				return fmt.Errorf("event %s: specify a folder (dir), otherwise it will not fire", t.Event)
			}
		case "schedule":
			if _, err := cronParse(t.Cron); err != nil {
				return err
			}
			if _, _, err := scCatchup(t.Catchup); err != nil {
				return err
			}
		case "metric":
			if !slices.Contains([]string{">", "<", ">=", "<=", "==", "!="}, t.Op) || t.Metric == "" {
				return fmt.Errorf("metric: a name and an operator > < >= <= == != are required")
			}
			if _, err := parseHumanDuration(t.For); t.For != "" && err != nil {
				return fmt.Errorf("invalid \"for\" %q", t.For)
			}
		default:
			return fmt.Errorf("unknown trigger %q", t.Type)
		}
	}
	s.Schema = 1
	return nil
}

func scSave() {
	sc.mu.Lock()
	l := make([]Scenario, len(sc.list))
	for i, s := range sc.list {
		l[i] = *s
	}
	sc.mu.Unlock()
	statePut("scenarios", l)
	scSyncSources(l)
	scPoke()
}

func scSyncSources(l []Scenario) {
	var procs, idle, netw bool
	var dirs []string
	for _, s := range l {
		for _, t := range s.Triggers {
			if !s.Enabled || t.Type != "event" {
				continue
			}
			procs = procs || strings.HasPrefix(t.Event, "proc.")
			idle = idle || t.Event == "idle" || t.Event == "user.back"
			netw = netw || strings.HasPrefix(t.Event, "net.")
			if strings.HasPrefix(t.Event, "file.") && t.Match["dir"] != "" {
				dirs = append(dirs, t.Match["dir"])
			}
		}
	}
	trgWantProcs(procs)
	trgWantIdle(idle)
	trgWantNet(netw)
	watchWant(dirs)
}

func scPersist() {
	handMu.Lock()
	defer handMu.Unlock()
	scSave()
}

func scFind(id string) *Scenario {
	for _, s := range sc.list {
		if s.ID == id {
			return s
		}
	}
	return nil
}

func scAdd(s Scenario) (Scenario, error) {
	if err := scValidate(&s); err != nil {
		return s, err
	}
	s.By = actor
	sc.mu.Lock()
	if s.ID == "" {
		for n := len(sc.list) + 1; ; n++ {
			if s.ID = "s" + strconv.Itoa(n); scFind(s.ID) == nil {
				break
			}
		}
	}
	s.Approved = scHash(s)
	if old := scFind(s.ID); old != nil {
		*old = s
	} else if len(sc.list) >= 100 {
		sc.mu.Unlock()
		return s, errors.New("at most 100 scenarios")
	} else {
		sc.list = append(sc.list, &s)
	}
	sc.mu.Unlock()
	scSave()
	return s, nil
}

func scSetEnabled(id string, on bool) error {
	sc.mu.Lock()
	s := scFind(id)
	if s == nil {
		sc.mu.Unlock()
		return fmt.Errorf("no scenario %q", id)
	}
	s.Enabled = on
	if on {
		s.Approved = scHash(*s)
		scForgetLocked(id, false)
	} else {
		scForgetLocked(id, true)
	}
	sc.mu.Unlock()
	scSave()
	return nil
}

func scForgetLocked(id string, stop bool) {
	for k := range sc.hold {
		if strings.HasPrefix(k, id+"#") {
			delete(sc.hold, k)
		}
	}
	if ss := sc.st[id]; ss != nil {
		ss.hits = nil
		if stop {
			for _, o := range ss.run {
				o.cancel()
			}
		}
	}
}

func scDropBy(id int64) int {
	if id == 0 {
		return 0
	}
	n := 0
	sc.mu.Lock()
	for _, s := range sc.list {
		if s.By == id {
			scForgetLocked(s.ID, true)
			if s.Enabled {
				s.Enabled = false
				n++
			}
		}
	}
	sc.mu.Unlock()
	if n > 0 {
		scSave()
	}
	return n
}

func scDel(id string) error {
	sc.mu.Lock()
	n := len(sc.list)
	sc.list = sortedWithout(sc.list, id)
	gone := len(sc.list) < n
	scForgetLocked(id, true)
	delete(sc.st, id)
	sc.mu.Unlock()
	if !gone {
		return fmt.Errorf("no scenario %q", id)
	}
	scSave()
	scDropTimers(id)
	return nil
}

func scDropTimers(id string) {
	run, dropped := "/sc run "+id, false
	settingsMu.Lock()
	keep := st.Sched[:0]
	for _, j := range st.Sched {
		if strings.Join(strings.Fields(j.Cmd), " ") == run {
			dropped = true
			continue
		}
		keep = append(keep, j)
	}
	st.Sched = keep
	settingsMu.Unlock()
	if dropped {
		saveState()
	}
}

func sortedWithout(l []*Scenario, id string) []*Scenario {
	var out []*Scenario
	for _, s := range l {
		if s.ID != id {
			out = append(out, s)
		}
	}
	return out
}

func scFmt(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func scVar(key string, vars map[string]string) string {
	if v, ok := vars[key]; ok {
		return v
	}
	switch {
	case key == "time":
		return scNow().Format("15:04")
	case key == "date":
		return scNow().Format("2006-01-02")
	case strings.HasPrefix(key, "metric."):
		if v, ok := metricValue(key[7:]); ok {
			return scFmt(v)
		}
	}
	return ""
}

func scUsesEventVars(s string) bool {
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			return false
		}
		j := strings.Index(s[i+2:], "}}")
		if j < 0 {
			return false
		}
		j += i + 2
		k := strings.TrimSpace(s[i+2 : j])
		if k == "text" || k == "event" || strings.HasPrefix(k, "event.") {
			return true
		}
		s = s[j+2:]
	}
}

func scSafeVars(vars map[string]string) map[string]string {
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		if k != "text" && k != "event" && !strings.HasPrefix(k, "event.") {
			out[k] = v
		}
	}
	return out
}

func scKnownEvent(name string) bool {
	for _, e := range pcEventCatalog() {
		if e.Name == name {
			return true
		}
	}
	return false
}

func scExpand(s string, vars map[string]string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			return b.String() + s
		}
		j := strings.Index(s[i+2:], "}}")
		if j < 0 {
			return b.String() + s
		}
		j += i + 2
		b.WriteString(s[:i] + scVar(strings.TrimSpace(s[i+2:j]), vars))
		s = s[j+2:]
	}
}

func scHM(s string) (int, bool) {
	h, m, err := crHM(strings.TrimSpace(s))
	return h*60 + m, err == nil
}

func scNum(op string, a, b float64) bool {
	switch op {
	case ">":
		return a > b
	case "<":
		return a < b
	case ">=":
		return a >= b
	case "<=":
		return a <= b
	case "==":
		return a == b
	case "!=":
		return a != b
	}
	return false
}

func scCmp(l, op, r string) bool {
	switch op {
	case "contains":
		return strings.Contains(strings.ToLower(l), strings.ToLower(r))
	case "between":
		lo, hi, _ := strings.Cut(r, "-")
		if x, ok := scHM(l); ok && strings.Contains(l, ":") {
			a, ok1 := scHM(lo)
			b, ok2 := scHM(hi)
			return ok1 && ok2 && (a <= b && x >= a && x <= b || a > b && (x >= a || x <= b))
		}
		x, e0 := strconv.ParseFloat(l, 64)
		a, e1 := strconv.ParseFloat(lo, 64)
		b, e2 := strconv.ParseFloat(hi, 64)
		return e0 == nil && e1 == nil && e2 == nil && x >= a && x <= b
	}
	a, e1 := strconv.ParseFloat(l, 64)
	b, e2 := strconv.ParseFloat(r, 64)
	if e1 == nil && e2 == nil {
		return scNum(op, a, b)
	}
	switch op {
	case "==":
		return strings.EqualFold(l, r)
	case "!=":
		return !strings.EqualFold(l, r)
	}
	return false
}

func scEval(c *Cond, vars map[string]string) bool {
	if c == nil {
		return true
	}
	for i := range c.All {
		if !scEval(&c.All[i], vars) {
			return false
		}
	}
	if len(c.Any) > 0 {
		ok := false
		for i := range c.Any {
			ok = ok || scEval(&c.Any[i], vars)
		}
		if !ok {
			return false
		}
	}
	if c.Not != nil && scEval(c.Not, vars) {
		return false
	}
	return c.Op == "" || scCmp(scExpand(c.L, vars), c.Op, scExpand(c.R, vars))
}

func scenarioRun(id string, origin Origin, vars map[string]string) error {
	if err := scRun(context.Background(), id, origin, vars, 0); !errors.Is(err, errSkipped) {
		return err
	}
	return nil
}

var errSkipped = errors.New("condition not met")

func scHeavy(s Scenario) bool {
	for _, st := range s.Steps {
		if a := actions[st.Do]; a != nil && (a.Danger || a.ID == "screenshot") {
			return true
		}
	}
	return false
}

var scOrigins = map[Origin]string{OriginUser: "manual", OriginButton: "button", OriginSchedule: "schedule", OriginScenario: "scenario", OriginEvent: "event"}

func scRun(parent context.Context, id string, origin Origin, vars map[string]string, depth int) error {
	if depth > 2 {
		return errors.New("scenario nesting is deeper than 2")
	}
	sc.mu.Lock()
	var cp Scenario
	if s := scFind(id); s != nil {
		cp = *s
	}
	sc.mu.Unlock()
	auto := origin.automatic()
	if v, ok := parent.Value(scAutoKey{}).(bool); ok && depth > 0 {
		auto = v
	}
	switch {
	case cp.ID == "":
		return fmt.Errorf("no scenario %q", id)
	case auto && !cp.Enabled:
		return errors.New("the scenario is turned off")
	case cp.Approved == "":
		return errors.New("the scenario was imported and not reviewed yet: check /sc show " + id + ", then turn it on: /sc on " + id)
	case cp.Approved != scHash(cp):
		scNotify("⚠️ Scenario \"" + cp.Name + "\" was changed after confirmation and was not started. Check /sc show " + id + " and turn it on again: /sc on " + id)
		return errors.New("the scenario was changed after confirmation")
	}
	vars = maps.Clone(vars)
	if vars == nil {
		vars = map[string]string{}
	}
	if vars["trigger"] == "" {
		vars["trigger"] = scOrigins[origin]
	}
	if !scEval(cp.If, vars) {
		scRecord(scRunRec{ID: id, Name: cp.Name, Trigger: vars["trigger"], At: time.Now(), Status: "skipped: condition not met"})
		return errSkipped
	}
	d, _ := parseHumanDuration(cp.Timeout)
	if d <= 0 {
		d = 10 * time.Minute
	}
	chain, _ := parent.Value(scChainKey{}).([]string)
	if slices.Contains(chain, id) {
		return errors.New("the scenario calls itself (chain: " + strings.Join(append(slices.Clone(chain), id), " → ") + ")")
	}
	chain = append(slices.Clone(chain), id)
	ctx, cancel := context.WithTimeout(context.WithValue(context.WithValue(context.WithValue(parent, scCtxKey{}, depth), scChainKey{}, chain), scAutoKey{}, auto), d)
	defer cancel()
	inst := &scInst{cancel: cancel}

	sc.mu.Lock()
	ss := sc.st[id]
	if ss == nil {
		ss = &scState{sem: make(chan struct{}, 1)}
		sc.st[id] = ss
	}
	if auto && depth == 0 {
		now := time.Now()
		keep := ss.hits[:0]
		for _, h := range ss.hits {
			if now.Sub(h) < time.Minute {
				keep = append(keep, h)
			}
		}
		if ss.hits = keep; len(ss.hits) >= 6 {
			ss.hits = nil
			if s := scFind(id); s != nil {
				s.Enabled = false
			}
			sc.mu.Unlock()
			scPersist()
			scNotify("🛑 Scenario \"" + cp.Name + "\" ran more than 6 times a minute and was turned off. Turn on: /sc on " + id)
			return errors.New("run storm: the scenario is turned off")
		}
	}
	switch cp.Mode {
	case "restart":
		for _, o := range ss.run {
			o.cancel()
		}
	case "queued":
		if ss.queued >= 5 {
			sc.mu.Unlock()
			return errors.New("the scenario queue is full (5)")
		}
		ss.queued++
		sc.mu.Unlock()
		select {
		case ss.sem <- struct{}{}:
		case <-ctx.Done():
			sc.mu.Lock()
			ss.queued--
			sc.mu.Unlock()
			return ctx.Err()
		}
		defer func() { <-ss.sem }()
		sc.mu.Lock()
		ss.queued--
	case "parallel":
		if len(ss.run) >= 3 {
			sc.mu.Unlock()
			return errors.New("3 parallel runs are already in progress")
		}
	default:
		if len(ss.run) > 0 {
			sc.mu.Unlock()
			return errors.New("already running")
		}
	}
	ss.run = append(ss.run, inst)
	if auto && depth == 0 {
		ss.hits = append(ss.hits, time.Now())
	}
	sc.mu.Unlock()
	defer func() {
		sc.mu.Lock()
		for i, o := range ss.run {
			if o == inst {
				ss.run = append(ss.run[:i], ss.run[i+1:]...)
				break
			}
		}
		sc.mu.Unlock()
	}()

	started := time.Now()
	var log []string
	var err error
	if depth == 0 && scHeavy(cp) {
		select {
		case sc.heavy <- struct{}{}:
			defer func() { <-sc.heavy }()
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err == nil {
		steps := make([]Step, len(cp.Steps))
		safe := scSafeVars(vars)
		for i, s := range cp.Steps {
			steps[i] = s
			steps[i].Args = map[string]string{}
			v := vars
			if a := actions[s.Do]; a != nil && a.Danger {
				v = safe
			}
			for k, x := range s.Args {
				steps[i].Args[k] = scExpand(x, v)
			}
		}
		ro := origin
		if cp.Trusted {
			ro = OriginUser
		}
		log, err = runSteps(ctx, owner, steps, ro)
	}
	status := "ok"
	switch {
	case err == nil:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		status = "timeout"
	case errors.Is(ctx.Err(), context.Canceled):
		status = "cancelled"
	default:
		status = "error: " + err.Error()
	}
	scRecord(scRunRec{id, cp.Name, vars["trigger"], started, time.Since(started), status, log})
	if err != nil && auto && depth == 0 && status != "cancelled" {
		scNotify("⚠️ Scenario \"" + cp.Name + "\": " + status)
	}
	return err
}

const scRunsKeep = 50

func scRecord(r scRunRec) {
	sc.mu.Lock()
	sc.runs = append(sc.runs, r)
	if len(sc.runs) > scRunsKeep {
		sc.runs = append([]scRunRec(nil), sc.runs[len(sc.runs)-scRunsKeep:]...)
	}
	sc.mu.Unlock()
}

func scRunsDropFile() { os.Remove(filepath.Join(dataDir(), "remotool.scruns")) }

func scenarioRuns(n int) string {
	if n <= 0 {
		n = 10
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if len(sc.runs) == 0 {
		return "no runs yet"
	}
	var b strings.Builder
	for i := max(0, len(sc.runs)-n); i < len(sc.runs); i++ {
		r := sc.runs[i]
		icon := "✅"
		if r.Status != "ok" {
			icon = "❌"
		}
		fmt.Fprintf(&b, "%s <b>%s</b>, %s, %s, %s, %s\n", icon, esc(r.Name), r.At.Format("02.01 15:04:05"), r.Dur.Round(time.Millisecond), esc(r.Trigger), esc(trunc(r.Status, 100)))
		for _, l := range r.Log {
			b.WriteString("   " + esc(l) + "\n")
		}
	}
	return b.String()
}

func scFire(origin Origin, match func(id string, i int, t Trigger) map[string]string) {
	type job struct {
		id   string
		vars map[string]string
	}
	var jobs []job
	sc.mu.Lock()
	for _, s := range sc.list {
		if !s.Enabled {
			continue
		}
		for i, t := range s.Triggers {
			if v := match(s.ID, i, t); v != nil {
				jobs = append(jobs, job{s.ID, v})
				break
			}
		}
	}
	sc.mu.Unlock()
	for _, j := range jobs {
		safeGo(func() {
			if err := scRun(context.Background(), j.id, origin, j.vars, 0); err != nil && !errors.Is(err, errSkipped) {
				logf("scenario %s: %v", j.id, err)
			}
		})
	}
}

func scOnMetrics(e Event) {
	ms, _ := e.Data["metrics"].([]Metric)
	scFire(OriginEvent, func(id string, i int, t Trigger) map[string]string {
		if t.Type != "metric" {
			return nil
		}
		key := id + "#" + strconv.Itoa(i)
		var v float64
		found := false
		for _, m := range ms {
			if m.Key == t.Metric {
				v, found = m.Value, true
			}
		}
		if !found || !scNum(t.Op, v, t.Value) {
			delete(sc.hold, key)
			return nil
		}
		h := sc.hold[key]
		if h == nil {
			h = &scHold{since: e.At}
			sc.hold[key] = h
		}
		d, _ := parseHumanDuration(t.For)
		if h.fired || e.At.Sub(h.since) < d {
			return nil
		}
		h.fired = true
		return map[string]string{"trigger": "metric " + t.Metric, "metric": scFmt(v), "metric." + t.Metric: scFmt(v)}
	})
}

func scOnEvent(e Event) {
	name, _ := e.Data["event"].(string)
	if name == "power.resume" {
		scWoke.Store(true)
		scPoke()
	}
	vars := map[string]string{"trigger": "event " + name, "event": name, "text": e.Text}
	for k, v := range e.Data {
		vars["event."+k] = fmt.Sprint(v)
	}
	scFire(OriginEvent, func(_ string, _ int, t Trigger) map[string]string {
		if t.Type != "event" {
			return nil
		}
		if t.Event == "" || name != t.Event {
			return nil
		}
		for k, want := range t.Match {
			if !scMatchVal(k, vars, want) {
				return nil
			}
		}
		return vars
	})
}

func scMatchVal(k string, vars map[string]string, want string) bool {
	if base, ok := strings.CutSuffix(k, "~"); ok {
		return strings.Contains(strings.ToLower(vars["event."+base]), strings.ToLower(want))
	}
	have := vars["event."+k]
	if k == "dir" {
		have, want = strings.TrimRight(have, `\/`), strings.TrimRight(want, `\/`)
	}
	return strings.EqualFold(have, want)
}

func scCatchup(v string) (limit time.Duration, always bool, err error) {
	switch v {
	case "":
		return 10 * time.Minute, false, nil
	case "run":
		return 0, true, nil
	case "skip":
		return 0, false, nil
	}
	d, err := parseHumanDuration(v)
	if err != nil || d < 0 {
		return 0, false, fmt.Errorf("\"if missed\": run, skip or a duration, not %q", v)
	}
	return d, false, nil
}

func scDue(c *crSched, t Trigger, last, now time.Time) bool {
	n := c.Next(last)
	if n.IsZero() || n.After(now) {
		return false
	}
	if from := now.Add(-2 * time.Hour); from.After(n) {
		if m := c.Next(from); !m.IsZero() && !m.After(now) {
			n = m
		}
	}
	for i := 0; i < 1000; i++ {
		m := c.Next(n)
		if m.IsZero() || m.After(now) {
			break
		}
		n = m
	}
	limit, always, _ := scCatchup(t.Catchup)
	return always || now.Sub(n) <= limit+time.Minute
}

func scTick(now time.Time) {
	sc.mu.Lock()
	jumped := now.Before(sc.last)
	if jumped {
		sc.last = now
	}
	sc.mu.Unlock()
	if jumped {
		return
	}
	scFire(OriginSchedule, func(_ string, _ int, t Trigger) map[string]string {
		if t.Type != "schedule" {
			return nil
		}
		c := sc.cron[t.Cron]
		if c == nil {
			var err error
			if c, err = cronParse(t.Cron); err != nil {
				return nil
			}
			sc.cron[t.Cron] = c
		}
		if scDue(c, t, sc.last, now) {
			return map[string]string{"trigger": "schedule " + t.Cron}
		}
		return nil
	})
	sc.mu.Lock()
	sc.last = now
	sc.mu.Unlock()
}

var scWake = make(chan struct{}, 1)

func scPoke() {
	select {
	case scWake <- struct{}{}:
	default:
	}
}

const scIdleCap = 10 * time.Minute

func scNextDelay(now time.Time) time.Duration {
	best := scIdleCap
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for _, s := range sc.list {
		if !s.Enabled {
			continue
		}
		for _, t := range s.Triggers {
			if t.Type != "schedule" {
				continue
			}
			c := sc.cron[t.Cron]
			if c == nil {
				var err error
				if c, err = cronParse(t.Cron); err != nil {
					continue
				}
				sc.cron[t.Cron] = c
			}
			if n := c.Next(now); !n.IsZero() {
				best = min(best, n.Sub(now)+200*time.Millisecond)
			}
		}
	}
	return max(best, time.Second)
}

func scTimerLoop() {
	tm := time.NewTimer(time.Hour)
	defer tm.Stop()
	for {
		tm.Reset(scNextDelay(scNow()))
		select {
		case <-tm.C:
		case <-scWake:
			if !tm.Stop() {
				select {
				case <-tm.C:
				default:
				}
			}
			if !scWoke.Swap(false) {
				continue
			}
		}
		scTick(scNow())
	}
}

var scWoke atomic.Bool

func scenariosStart() {
	sc.once.Do(func() {
		var l []Scenario
		stateGet("scenarios", &l)
		sc.mu.Lock()
		for i := range l {
			sc.list = append(sc.list, &l[i])
		}
		sc.last = time.Now()
		sc.mu.Unlock()
		scSyncSources(l)
		scRunsDropFile()
		mch, pch := bus.Sub("metrics", 8), bus.Sub("pc", 32)
		safeGo(func() {
			for e := range mch {
				scOnMetrics(e)
			}
		})
		safeGo(func() {
			for e := range pch {
				scOnEvent(e)
			}
		})
		safeGo(scTimerLoop)
		scFire(OriginEvent, func(_ string, _ int, t Trigger) map[string]string {
			if t.Type == "startup" {
				return map[string]string{"trigger": "startup"}
			}
			return nil
		})
	})
}

func scTrigText(t Trigger) string {
	switch t.Type {
	case "schedule":
		return "⏰ " + t.Cron
	case "metric":
		return fmt.Sprintf("📈 %s%s%s %s", t.Metric, t.Op, scFmt(t.Value), t.For)
	case "event":
		return "⚡ " + t.Event + map[bool]string{true: "*", false: ""}[len(t.Match) > 0]
	case "startup":
		return "🚀 startup"
	}
	return "manual"
}

func scList(chatID int64) {
	sc.mu.Lock()
	var b strings.Builder
	var rows [][]map[string]string
	if len(sc.list) > 0 {
		b.WriteString("🤖 <b>My scenarios</b>\n⏸ running, 💤 turned off. ▶ run, 🧪 dry run, ⏸/✅ turn off/on, 🗑 delete.\n")
		if len(sc.list) > 25 {
			b.WriteString("<i>Only the first 25 have buttons: run the others with /sc run id.</i>\n")
		}
		b.WriteString("\n")
	}
	for i, s := range sc.list {
		var tr []string
		for _, t := range s.Triggers {
			tr = append(tr, scTrigText(t))
		}
		on, toggle := "⏸", btn("⏸", "sc:off:"+s.ID)
		if !s.Enabled {
			on, toggle = "💤", btn("✅", "sc:on:"+s.ID)
		}
		if i == 30 {
			fmt.Fprintf(&b, "…and %d more. Details: /sc show id\n", len(sc.list)-30)
		}
		if i < 30 {
			fmt.Fprintf(&b, "%s <code>%s</code> <b>%s</b> %s\n", on, esc(s.ID), esc(trunc(s.Name, 40)), esc(trunc(strings.Join(tr, ", "), 60)))
		}
		if i < 25 {
			rows = append(rows, []map[string]string{btn("▶ "+trunc(s.ID, 8), "sc:run:"+s.ID), btn("🧪", "sc:test:"+s.ID), toggle, btn("🗑", "sc:del:"+s.ID)})
		}
	}
	sc.mu.Unlock()
	if b.Len() == 0 {
		post(chatID, "No scenarios yet.\n\nA scenario is \"if X happens, do Y\". The easiest way is to build one with buttons: \"🤖 Automation\" → \"➕ New\", or take a ready-made one: <code>/sc templates</code>.\nIn one line: <code>/sc add when cpu&gt;90 5m → notify \"hot\"</code>", "")
		return
	}
	post(chatID, b.String(), kbJSON(rows))
}

func scDryRun(id string) string {
	sc.mu.Lock()
	var cp Scenario
	if s := scFind(id); s != nil {
		cp = *s
	}
	sc.mu.Unlock()
	if cp.ID == "" {
		return "no such scenario"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🧪 <b>%s</b>: dry run, nothing is started\n", esc(trunc(cp.Name, 40)))
	switch {
	case !cp.Enabled:
		b.WriteString("💤 turned off: will not start on its own\n")
	case cp.Approved != scHash(cp):
		b.WriteString("⚠️ changed after confirmation: turn it on again\n")
	default:
		b.WriteString("✅ turned on\n")
	}
	vars := map[string]string{"trigger": "dry run", "text": "<text>", "event": "<event>"}
	if cp.If == nil {
		b.WriteString("Condition: none\n")
	} else {
		fmt.Fprintf(&b, "Condition now: %s\n", map[bool]string{true: "met ✅", false: "NOT met ❌"}[scEval(cp.If, vars)])
	}
	safe := scSafeVars(vars)
	for i, st := range cp.Steps {
		v, mark := vars, ""
		if a := actions[st.Do]; a != nil && a.Danger {
			v, mark = safe, map[bool]string{true: " ⚠️ (when it starts by itself, waits for your \"Yes\" here)", false: " ⚠️"}[!cp.Trusted]
		}
		args := map[string]string{}
		for k, x := range st.Args {
			args[k] = scExpand(x, v)
		}
		st.Args = args
		fmt.Fprintf(&b, "%d. %s%s\n", i+1, esc(stepText(st)), mark)
	}
	return b.String()
}

func scRunAsync(chatID int64, id string, origin Origin) {
	safeGo(func() {
		if err := scRun(context.Background(), id, origin, nil, 0); errors.Is(err, errSkipped) {
			post(chatID, "⏭ Scenario "+esc(id)+" did not run: its condition is not met.", "")
		} else if err != nil {
			post(chatID, "❌ "+esc(err.Error()), "")
		} else {
			post(chatID, "✅ Scenario "+esc(id)+" completed. See what was done: /sc runs", "")
		}
	})
}

func scenarioCmd(chatID int64, arg string) {
	sub, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	rest = strings.TrimSpace(rest)
	reply := func(err error, ok string) {
		if err != nil {
			ok = "❌ " + err.Error()
		}
		post(chatID, esc(ok), "")
	}
	switch sub {
	case "", "list":
		scList(chatID)
	case "add":
		s, err := parseDSL(rest)
		id := ""
		if err == nil {
			var a Scenario
			a, err = scAdd(*s)
			id = a.ID
		}
		reply(err, "✅ added: "+id)
	case "use":
		for _, t := range scTemplates() {
			if t.ID == rest {
				s, err := scAdd(t)
				reply(err, "✅ template added turned off: "+s.ID+". Check /sc test "+s.ID+" and turn it on: /sc on "+s.ID)
				return
			}
		}
		post(chatID, "No such template. List: /sc templates", "")
	case "templates":
		var b strings.Builder
		for _, t := range scTemplates() {
			fmt.Fprintf(&b, "<code>%s</code> — %s\n", t.ID, esc(t.Name))
		}
		post(chatID, "📚 <b>Ready-made scenarios</b>\n"+b.String()+"\nAdd: <code>/sc use name</code>, for example <code>/sc use morning</code>. A template is added turned off: check it with 🧪 and turn it on with ✅ in \"📋 Rules\".", "")
	case "runs":
		post(chatID, scenarioRuns(10), "")
	case "show":
		sc.mu.Lock()
		s := scFind(rest)
		var b []byte
		if s != nil {
			b, _ = json.MarshalIndent(s, "", " ")
		}
		sc.mu.Unlock()
		if s == nil {
			post(chatID, "no such scenario", "")
			return
		}
		post(chatID, "<pre>"+esc(string(b))+"</pre>", "")
	case "run":
		scRunAsync(chatID, rest, OriginUser)
	case "test":
		post(chatID, scDryRun(rest), "")
	case "on", "off", "del":
		var err error
		if sub == "del" {
			err = scDel(rest)
		} else {
			err = scSetEnabled(rest, sub == "on")
		}
		reply(err, "✅ done")
	default:
		post(chatID, "Scenario commands:\n<code>/sc list</code>: list\n<code>/sc add rule</code>: add in one line\n<code>/sc run id</code>: run now, <code>/sc test id</code>: dry run\n<code>/sc on id</code>, <code>/sc off id</code>, <code>/sc del id</code>\n<code>/sc show id</code>: details, <code>/sc runs</code>: run history\n<code>/sc templates</code> and <code>/sc use name</code>: ready-made ones\nButtons are easier: /build", "")
	}
}

func scenarioButton(chatID int64, data string) string {
	act, id, _ := strings.Cut(strings.TrimPrefix(data, "sc:"), ":")
	defer func() {
		if strings.HasPrefix(panelScreen, "scn") && act != "del" {
			showPanel(chatID, panelScreen)
		}
	}()
	switch act {
	case "use":
		for _, t := range scTemplates() {
			if t.ID == id {
				s, err := scAdd(t)
				if err != nil {
					return err.Error()
				}
				panelGo(chatID, "scn:m:"+s.ID)
				return "Added, turned off"
			}
		}
		return "No such template"
	case "run":
		scRunAsync(chatID, id, OriginButton)
		return "starting"
	case "test":
		post(chatID, scDryRun(id), "")
		return "dry run"
	case "off":
		return scToast(scSetEnabled(id, false), "turned off")
	case "on", "del":
		if act == "on" {
			return scToast(scSetEnabled(id, true), "turned on")
		}
		askConfirm(chatID, "delete the scenario "+id+"?", func() {
			scDel(id)
			if panelScreen == "scn:m:"+id {
				panelNav(chatID, "back")
			} else if strings.HasPrefix(panelScreen, "scn") {
				showPanel(chatID, panelScreen)
			}
		})
		return "confirm the deletion"
	}
	return ""
}

func scToast(err error, ok string) string {
	if err != nil {
		return err.Error()
	}
	return ok
}

func scenarioExport() ([]byte, error) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	l := make([]Scenario, len(sc.list))
	for i, s := range sc.list {
		l[i] = *s
		l[i].Approved = ""
	}
	return json.MarshalIndent(l, "", " ")
}

func scenarioImport(data []byte) (int, error) {
	if len(data) > 1<<20 {
		return 0, errors.New("the file is larger than 1 MB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var in []Scenario
	if err := dec.Decode(&in); err != nil {
		return 0, err
	}
	if dec.More() || len(in) > 100 {
		return 0, errors.New("expected a single array of up to 100 scenarios")
	}
	for i := range in {
		if in[i].ID == "" {
			return 0, fmt.Errorf("scenario %d: no id", i+1)
		}
		if err := scValidate(&in[i]); err != nil {
			return 0, fmt.Errorf("%s: %w", in[i].ID, err)
		}
		in[i].Enabled, in[i].Trusted, in[i].By = false, false, actor
		in[i].Approved = ""
	}
	sc.mu.Lock()
	list := append([]*Scenario(nil), sc.list...)
	for i := range in {
		replaced := false
		for j, s := range list {
			if s.ID == in[i].ID {
				list[j], replaced = &in[i], true
			}
		}
		if !replaced {
			list = append(list, &in[i])
		}
	}
	if len(list) > 100 {
		sc.mu.Unlock()
		return 0, errors.New("at most 100 scenarios")
	}
	sc.list = list
	sc.mu.Unlock()
	scSave()
	return len(in), nil
}

func scStep(do string, kv ...string) Step {
	s := Step{Do: do, Args: map[string]string{}}
	for i := 0; i+1 < len(kv); i += 2 {
		s.Args[kv[i]] = kv[i+1]
	}
	return s
}

func scTemplates() []Scenario {
	manual, mk := []Trigger{{Type: "command"}}, func(id, name string, tr []Trigger, steps ...Step) Scenario {
		return Scenario{Schema: 1, ID: id, Name: name, Enabled: false, Mode: "single", Triggers: tr, Steps: steps, Timeout: "10m"}
	}
	cron := func(c string) []Trigger { return []Trigger{{Type: "schedule", Cron: c}} }
	ev := func(e string) []Trigger { return []Trigger{{Type: "event", Event: e}} }
	l := []Scenario{
		mk("game", "Game mode", manual, scStep("volume", "level", "70"), scStep("kill", "name", "OneDrive.exe"), scStep("pc_notify", "text", "Game mode is on")),
		mk("away", "Leaving home", manual, scStep("media", "key", "stop"), scStep("volume", "level", "mute"), scStep("delay", "for", "2s"), scStep("monitor", "state", "off"), scStep("lock")),
		mk("morning", "Work morning", cron("0 9 * * 1-5"), scStep("volume", "level", "30"), scStep("open", "target", "https://mail.google.com"), scStep("notify", "text", "☀️ Good morning")),
		mk("night", "Night", cron("30 23 * * *"), scStep("media", "key", "stop"), scStep("volume", "level", "mute"), scStep("monitor", "state", "off"), scStep("lock")),
		mk("movie", "Movie", manual, scStep("volume", "level", "50"), scStep("pc_notify", "text", "Movie"), scStep("media", "key", "play")),
		mk("eod", "End of day", cron("0 18 * * 1-5"), scStep("screenshot"), scStep("notify", "text", "The workday is over"), scStep("media", "key", "stop"), scStep("lock")),
		mk("usb", "New USB", ev("usb.add"), scStep("notify", "text", "🔌 USB connected"), scStep("screenshot")),
		mk("nonet", "Internet lost", ev("net.down"), scStep("pc_notify", "text", "Internet lost"), scStep("notify", "text", "🌐 Internet lost")),
		mk("battery", "Laptop on battery", ev("power.battery"), scStep("notify", "text", "🔋 Laptop on battery"), scStep("volume", "level", "30"), scStep("pc_notify", "text", "Running on battery")),
		mk("report", "Daily report", cron("0 20 * * *"), scStep("report")),
	}
	return l
}

func scWantsMetrics() bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for _, s := range sc.list {
		for _, t := range s.Triggers {
			if s.Enabled && t.Type == "metric" {
				return true
			}
		}
	}
	return false
}

func scNow() time.Time {
	scNowMu.RLock()
	f := scNowFn
	scNowMu.RUnlock()
	return f()
}

func scSetNow(f func() time.Time) {
	scNowMu.Lock()
	scNowFn = f
	scNowMu.Unlock()
}

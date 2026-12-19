package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	macroMaxSteps  = 200
	macroMaxTotal  = 60 * time.Second
	macroStepCost  = 100 * time.Millisecond
	macroMaxDepth  = 2
	macroMaxRepeat = 100
	macroRecWait   = 5 * time.Second
	macroLocked    = "🔒 An administrator window is active.\nWindows blocks input into it.\nTurn on \"🛡 Admin\" in Settings."
)

type macroStep struct {
	Verb string
	Arg  string
	D    time.Duration
	X, Y float64
	Rel  bool
	N    int
	Line int
}

var macroUnescape = strings.NewReplacer(`\\`, `\`, `\n`, "\n", `\t`, "\t")
var macroEscape = strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\t", `\t`, "\r", "")

func macroParseDur(s string) (time.Duration, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	unit, num := time.Millisecond, s
	switch {
	case strings.HasSuffix(s, "ms"):
		num = strings.TrimSuffix(s, "ms")
	case strings.HasSuffix(s, "s"):
		unit, num = time.Second, strings.TrimSuffix(s, "s")
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v*float64(unit) > float64(macroMaxTotal) {
		return 0, false
	}
	return time.Duration(v * float64(unit)), true
}

func macroParsePct(s string) (v float64, rel, ok bool) {
	if !strings.HasSuffix(s, "%") {
		return 0, false, false
	}
	s = strings.TrimSuffix(s, "%")
	rel = strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-")
	v, err := strconv.ParseFloat(s, 64)
	return v, rel, err == nil && v >= -100 && v <= 100 && (rel || v >= 0)
}

func macroCost(steps []macroStep) time.Duration {
	var d time.Duration
	for _, s := range steps {
		if s.Verb == "wait" {
			d += s.D
		} else {
			d += macroStepCost
		}
	}
	return d
}

func macroParse(text string) ([]macroStep, error) {
	type frame struct {
		n, line int
		body    []macroStep
	}
	stack := []*frame{{n: 1}}
	for i, raw := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		ln := i + 1
		fail := func(f string, a ...any) ([]macroStep, error) {
			return nil, fmt.Errorf("line %d: %s", ln, fmt.Sprintf(f, a...))
		}
		raw = strings.TrimLeft(raw, " \t")
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		verb, restRaw := raw, ""
		if k := strings.IndexAny(raw, " \t"); k >= 0 {
			verb, restRaw = raw[:k], raw[k+1:]
		}
		verb = strings.ToLower(strings.TrimSpace(verb))
		rest := strings.TrimSpace(restRaw)
		cur := stack[len(stack)-1]
		add := func(s macroStep) ([]macroStep, error) {
			s.Line = ln
			if len(cur.body) >= macroMaxSteps {
				return fail("more than %d steps", macroMaxSteps)
			}
			cur.body = append(cur.body, s)
			return nil, nil
		}
		var s macroStep
		switch verb {
		case "repeat":
			n, err := strconv.Atoi(rest)
			if err != nil || n < 1 || n > macroMaxRepeat {
				return fail("repeat: a number from 1 to %d is required, for example \"repeat 3\"", macroMaxRepeat)
			}
			if len(stack)-1 >= macroMaxDepth {
				return fail("repeat is nested deeper than %d levels", macroMaxDepth)
			}
			stack = append(stack, &frame{n: n, line: ln})
			continue
		case "end":
			if len(stack) == 1 {
				return fail("\"end\" without \"repeat\"")
			}
			f := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			cur = stack[len(stack)-1]
			if len(cur.body)+len(f.body)*f.n > macroMaxSteps {
				return nil, fmt.Errorf("line %d: more than %d steps after repeats", f.line, macroMaxSteps)
			}
			for k := 0; k < f.n; k++ {
				cur.body = append(cur.body, f.body...)
			}
			continue
		case "key":
			if _, err := inParseCombo(rest); err != nil {
				return fail("key: %v (example: key ctrl+c)", err)
			}
			s = macroStep{Verb: "key", Arg: strings.ToLower(rest)}
		case "type":
			t := macroUnescape.Replace(restRaw)
			if t == "" {
				return fail("type: text is required, for example \"type hello\"")
			}
			s = macroStep{Verb: "type", Arg: t}
		case "wait":
			d, ok := macroParseDur(rest)
			if !ok {
				return fail("wait: unclear time \"%s\" (examples: 500, 1s, 2.5s; at most 60 s)", rest)
			}
			s = macroStep{Verb: "wait", D: d}
		case "click":
			k := strings.ToLower(rest)
			if k == "" {
				k = "left"
			}
			if k != "left" && k != "right" && k != "middle" && k != "double" {
				return fail("click: \"%s\" — use left, right, middle or double", rest)
			}
			s = macroStep{Verb: "click", Arg: k}
		case "move":
			f := strings.Fields(rest)
			if len(f) != 2 {
				return fail("move: two percentage values are required, for example \"move 50%% 50%%\" or \"move +5%% -2%%\"")
			}
			x, rx, ok1 := macroParsePct(f[0])
			y, ry, ok2 := macroParsePct(f[1])
			if !ok1 || !ok2 || rx != ry {
				return fail("move: percentages 0–100 (a point) or signed +/- (a shift), both of the same kind")
			}
			s = macroStep{Verb: "move", X: x, Y: y, Rel: rx}
		case "scroll":
			n, err := strconv.Atoi(rest)
			if err != nil || n == 0 || n > 50 || n < -50 {
				return fail("scroll: a number from -50 to 50 (3 is up, -3 is down)")
			}
			s = macroStep{Verb: "scroll", N: n}
		case "lock", "down", "up":
			if rest != "" {
				return fail("%s: no parameters", verb)
			}
			s = macroStep{Verb: verb}
		default:
			return fail("unknown command \"%s\" (available: key type wait click move scroll repeat end lock down up)", verb)
		}
		if _, err := add(s); err != nil {
			return nil, err
		}
	}
	if len(stack) > 1 {
		return nil, fmt.Errorf("line %d: \"repeat\" without \"end\"", stack[len(stack)-1].line)
	}
	out := stack[0].body
	if len(out) == 0 {
		return nil, fmt.Errorf("the macro has no commands")
	}
	if c := macroCost(out); c > macroMaxTotal {
		return nil, fmt.Errorf("the macro runs longer than %d s (about %d s)", int(macroMaxTotal.Seconds()), int(c.Seconds()))
	}
	return out, nil
}

type macroEnv struct {
	Key, Type, Mouse func(string) string
	Lock             func() string
	Sleep            func(time.Duration)
	Stopped          func() bool
	Screen           func() (x, y, w, h int)
	Elevated         func() bool
}

type macroResult struct {
	Done    int
	Aborted bool
	Err     string
}

func macroFailed(res string) bool {
	for _, p := range []string{"error", "🔒", "usage", "unknown", "not supported"} {
		if strings.HasPrefix(res, p) {
			return true
		}
	}
	return false
}

func macroExec(steps []macroStep, env macroEnv) (r macroResult) {
	if env.Elevated != nil && env.Elevated() {
		r.Err = macroLocked
		return
	}
	held := false
	defer func() {
		if held {
			env.Mouse("lup")
		}
	}()
	vx, vy, vw, vh := env.Screen()
	pxw := func(p float64, dim int) int { return int(p/100*float64(dim) + 0.5*sign(p)) }
	abs := func(p float64, o, dim int) int { return o + macroAbsPx(p, dim) }
	for i, s := range steps {
		if env.Stopped() {
			r.Aborted = true
			return
		}
		var out string
		switch s.Verb {
		case "key":
			out = env.Key(s.Arg)
		case "type":
			out = env.Type(s.Arg)
		case "wait":
			env.Sleep(s.D)
		case "click":
			out = env.Mouse(map[string]string{"left": "click", "right": "rclick", "middle": "mclick", "double": "dclick"}[s.Arg])
		case "move":
			if s.Rel {
				d := pxw(s.X, vw)
				out = env.Mouse(fmt.Sprintf("move %d %d", d, pxw(s.Y, vw)))
			} else {
				out = env.Mouse(fmt.Sprintf("to %d %d", abs(s.X, vx, vw), abs(s.Y, vy, vh)))
			}
		case "scroll":
			out = env.Mouse(fmt.Sprintf("scroll %d", s.N))
		case "down":
			out, held = env.Mouse("ldown"), true
		case "up":
			out, held = env.Mouse("lup"), false
		case "lock":
			out = env.Lock()
		}
		if macroFailed(out) {
			r.Err = fmt.Sprintf("step %d (line %d): %s", i+1, s.Line, out)
			return
		}
		r.Done++
	}
	return
}

func macroAbsPx(p float64, dim int) int { return int(p/100*float64(max(dim-1, 0)) + 0.5) }

func macroAbsPct(x, dim int) float64 {
	if dim <= 1 {
		return 0
	}
	return max(0, min(100, float64(x)/float64(dim-1)*100))
}

func sign(v float64) float64 {
	if v < 0 {
		return -1
	}
	return 1
}

func macroRealEnv(stop *atomic.Bool) macroEnv {
	return macroEnv{
		Key: sysKey, Type: sysType, Mouse: sysMouse,
		Lock: func() string { return sysPower("lock") },
		Sleep: func(d time.Duration) {
			for end := time.Now().Add(d); time.Now().Before(end) && !stop.Load(); {
				time.Sleep(min(50*time.Millisecond, time.Until(end)))
			}
		},
		Stopped: stop.Load, Screen: inScreenRect, Elevated: fgElevated,
	}
}

type macroDef struct {
	Name string `json:"n"`
	Body string `json:"b"`
}

type macroStore struct {
	Items  []macroDef `json:"items"`
	Seeded bool       `json:"seeded"`
}

var macroDefaults = []macroDef{
	{"Lock + mute", "# mute the sound and lock the PC\nkey mute\nwait 300\nlock"},
	{"Task Manager", "key ctrl+shift+esc"},
}

var macroRetired = map[string]string{
	"Дублировать строку": "", "Следующий слайд": "",
	"Блок + без звука": "Lock + mute", "Диспетчер задач": "Task Manager", "Свернуть всё": "", "Minimize all": "",
}

var macroRetiredBody = map[string]string{
	"Дублировать строку": "# курсор в строке: копия появится ниже\nkey home\nkey shift+end\nkey ctrl+c\nkey end\nkey enter\nkey ctrl+v",
	"Следующий слайд":    "key right", "Свернуть всё": "key win+d", "Minimize all": "key win+d",
}

func macroDefaultBody(name string) string {
	for _, d := range macroDefaults {
		if d.Name == name {
			return d.Body
		}
	}
	return ""
}

func macroLoad() macroStore {
	var s macroStore
	stateGet("macros", &s)
	changed := false
	for i := 0; i < len(s.Items); i++ {
		to, old := macroRetired[s.Items[i].Name]
		if !old {
			continue
		}
		if body, has := macroRetiredBody[s.Items[i].Name]; has && to == "" && s.Items[i].Body != body {
			continue
		}
		if to != "" {
			if macroIndex(s, to) >= 0 || s.Items[i].Body != macroDefaultBody(to) {
				continue
			}
			s.Items[i].Name = to
		} else {
			s.Items = append(s.Items[:i], s.Items[i+1:]...)
			i--
		}
		changed = true
	}
	if changed {
		statePut("macros", s)
	}
	if !s.Seeded {
		for _, d := range macroDefaults {
			if macroIndex(s, d.Name) < 0 {
				s.Items = append(s.Items, d)
			}
		}
		s.Seeded = true
		statePut("macros", s)
	}
	return s
}

func macroIndex(s macroStore, name string) int {
	name = strings.TrimSpace(name)
	for i, m := range s.Items {
		if strings.EqualFold(m.Name, name) {
			return i
		}
	}
	return -1
}

func macroCleanName(n string) string {
	n = strings.Join(strings.Fields(n), " ")
	if r := []rune(n); len(r) > 30 {
		n = string(r[:30])
	}
	return n
}

func macroPut(name, body string) error {
	name = macroCleanName(name)
	if name == "" {
		return fmt.Errorf("a name is required")
	}
	if _, err := macroParse(body); err != nil {
		return err
	}
	s := macroLoad()
	if i := macroIndex(s, name); i >= 0 {
		s.Items[i].Body = body
	} else {
		s.Items = append(s.Items, macroDef{name, body})
	}
	statePut("macros", s)
	return nil
}

var macroCur struct {
	mu   sync.Mutex
	name string
	stop *atomic.Bool
}

func macroRunning() string {
	macroCur.mu.Lock()
	defer macroCur.mu.Unlock()
	return macroCur.name
}

func macroStop() bool {
	macroCur.mu.Lock()
	defer macroCur.mu.Unlock()
	if macroCur.stop == nil {
		return false
	}
	macroCur.stop.Store(true)
	return true
}

func macroRun(chatID int64, name string) string {
	handMu.Lock()
	s := macroLoad()
	handMu.Unlock()
	i := macroIndex(s, name)
	if i < 0 {
		return "macro \"" + strings.TrimSpace(name) + "\" not found"
	}
	return macroRunDef(chatID, s.Items[i])
}

func macroRunDef(chatID int64, m macroDef) string {
	steps, err := macroParse(m.Body)
	if err != nil {
		return "error in macro: " + err.Error()
	}
	stop := new(atomic.Bool)
	macroCur.mu.Lock()
	if macroCur.stop != nil {
		busy := macroCur.name
		macroCur.mu.Unlock()
		return "macro \"" + busy + "\" is already running"
	}
	macroCur.name, macroCur.stop = m.Name, stop
	macroCur.mu.Unlock()
	defer func() {
		macroCur.mu.Lock()
		macroCur.name, macroCur.stop = "", nil
		macroCur.mu.Unlock()
	}()
	var msg int64
	if chatID != 0 {
		msg = send(chatID, "▶ <b>Macro \""+esc(m.Name)+"\"</b> is running…", kbJSON(kbRows{{btnStyle("⏹ Stop", "mc:x", "danger")}}))
	}
	t0 := time.Now()
	r := macroExec(steps, macroRealEnv(stop))
	took := time.Since(t0).Round(100 * time.Millisecond)
	var res string
	switch {
	case r.Err != "":
		res = "❌ Macro \"" + m.Name + "\" stopped\n\n" + r.Err
	case r.Aborted:
		res = fmt.Sprintf("⏹ Macro \"%s\" stopped\n\nSteps done: %d of %d", m.Name, r.Done, len(steps))
	default:
		res = fmt.Sprintf("✅ Macro \"%s\" finished\n\n%d steps in %s", m.Name, r.Done, took)
	}
	if chatID != 0 {
		if msg == 0 || !edit(chatID, msg, esc(res), "") {
			post(chatID, esc(res), "")
		}
	}
	screenAfterAction(chatID)
	return res
}

type macroRecorder struct {
	on    bool
	full  bool
	lines []string
	last  time.Time
	cost  time.Duration
}

var macroRec struct {
	mu sync.Mutex
	macroRecorder
}

func (r *macroRecorder) add(line string, now time.Time) bool {
	if len(r.lines) >= macroMaxSteps || r.cost+macroStepCost > macroMaxTotal {
		r.full = true
		return false
	}
	var wait time.Duration
	if len(r.lines) > 0 && len(r.lines)+2 <= macroMaxSteps {
		d := min(now.Sub(r.last), macroRecWait, macroMaxTotal-r.cost-macroStepCost)
		if ms := d.Milliseconds() / 100 * 100; ms >= 100 {
			wait = time.Duration(ms) * time.Millisecond
			r.lines = append(r.lines, "wait "+strconv.FormatInt(ms, 10))
		}
	}
	r.lines = append(r.lines, line)
	r.cost += wait + macroStepCost
	r.last = now
	return true
}

func macroRecAdd(line string) {
	macroRec.mu.Lock()
	defer macroRec.mu.Unlock()
	if macroRec.on {
		macroRec.add(line, time.Now())
	}
}

func macroRecFull() bool {
	macroRec.mu.Lock()
	defer macroRec.mu.Unlock()
	return macroRec.on && macroRec.full
}

func macroRecStart() {
	macroRec.mu.Lock()
	macroRec.macroRecorder = macroRecorder{on: true}
	macroRec.mu.Unlock()
}

func macroRecState() (on bool, steps int, body string) {
	macroRec.mu.Lock()
	defer macroRec.mu.Unlock()
	n := 0
	for _, l := range macroRec.lines {
		if !strings.HasPrefix(l, "wait ") {
			n++
		}
	}
	return macroRec.on, n, strings.Join(macroRec.lines, "\n")
}

func macroRecStop() {
	macroRec.mu.Lock()
	macroRec.macroRecorder = macroRecorder{}
	macroRec.mu.Unlock()
}

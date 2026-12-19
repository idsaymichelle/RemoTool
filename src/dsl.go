package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type dslTok struct {
	k   byte
	s   string
	pos int
}

var dslMetrics = map[string]string{"цп": "cpu", "цпу": "cpu", "память": "mem.used%", "mem": "mem.used%", "ram": "mem.used%", "озу": "mem.used%",
	"диск": "disk.used%", "disk": "disk.used%", "батарея": "battery", "зарядка": "battery.charging", "charging": "battery.charging", "простой": "idle"}

var dslActions = map[string]string{"уведомить": "notify", "громкость": "volume", "скриншот": "screenshot", "открыть": "open", "команда": "command",
	"пауза": "delay", "заблокировать": "lock", "сон": "sleep", "выключить": "shutdown", "перезагрузить": "reboot", "сценарий": "scenario"}

func dslErr(pos int, f string, a ...any) error {
	return fmt.Errorf("position %d: %s", pos, fmt.Sprintf(f, a...))
}

func dslIsArrow(w string) bool { return w == "do" || w == "тогда" || w == "then" }

func dslLex(s string) (toks []dslTok, rest int, err error) {
	col := func(i int) int { return utf8.RuneCountInString(s[:i]) + 1 }
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case unicode.IsSpace(r):
			i += n
		case r == '→':
			return toks, i + n, nil
		case strings.HasPrefix(s[i:], "->"):
			return toks, i + 2, nil
		case r == '"':
			j := strings.IndexByte(s[i+1:], '"')
			if j < 0 {
				return nil, 0, dslErr(col(i), "missing closing quote")
			}
			toks = append(toks, dslTok{'q', s[i+1 : i+1+j], col(i)})
			i += j + 2
		case r == '(' || r == ')':
			toks = append(toks, dslTok{byte(r), string(r), col(i)})
			i += n
		case strings.ContainsRune("<>=!", r):
			j := i + 1
			if j < len(s) && s[j] == '=' {
				j++
			}
			toks = append(toks, dslTok{'o', s[i:j], col(i)})
			i = j
		default:
			j := i
			for j < len(s) {
				r2, n2 := utf8.DecodeRuneInString(s[j:])
				if unicode.IsSpace(r2) || strings.ContainsRune("\"<>=!()→", r2) || strings.HasPrefix(s[j:], "->") {
					break
				}
				j += n2
			}
			w := s[i:j]
			if dslIsArrow(strings.ToLower(w)) {
				return toks, j, nil
			}
			toks = append(toks, dslTok{'w', w, col(i)})
			i = j
		}
	}
	return nil, 0, dslErr(utf8.RuneCountInString(s)+1, "missing arrow → (or do) before the steps")
}

type dslP struct {
	t   []dslTok
	i   int
	end int
}

func (p *dslP) peek() *dslTok {
	if p.i < len(p.t) {
		return &p.t[p.i]
	}
	return nil
}

func (p *dslP) isKw(kw ...string) bool {
	t := p.peek()
	if t == nil || t.k != 'w' {
		return false
	}
	l := strings.ToLower(t.s)
	for _, k := range kw {
		if l == k {
			return true
		}
	}
	return false
}

func (p *dslP) take(what string) (dslTok, error) {
	t := p.peek()
	if t == nil {
		return dslTok{}, dslErr(p.end, "expected: %s", what)
	}
	p.i++
	return *t, nil
}

func dslRef(w string) string {
	l := strings.ToLower(w)
	switch {
	case strings.HasPrefix(l, "{{"):
		return w
	case strings.HasPrefix(l, "event."):
		return "{{" + w + "}}"
	case l == "time" || l == "время":
		return "{{time}}"
	}
	if m, ok := dslMetrics[l]; ok {
		l = m
	}
	return "{{metric." + l + "}}"
}

func dslMetric(w string) string {
	if m, ok := dslMetrics[strings.ToLower(w)]; ok {
		return m
	}
	return w
}

func (p *dslP) trigger() (Trigger, error) {
	t, err := p.take("when / at / every")
	if err != nil {
		return Trigger{}, err
	}
	w := strings.ToLower(t.s)
	if w == "когда" || w == "when" {
		if p.isKw("событие", "event") {
			p.i++
			n, err := p.take("event name, for example usb.add")
			return Trigger{Type: "event", Event: n.s}, err
		}
		if p.isKw("старт", "startup", "запуск") {
			p.i++
			return Trigger{Type: "startup"}, nil
		}
		if p.isKw("команда", "command") {
			p.i++
			return Trigger{Type: "command"}, nil
		}
		m, err := p.take("metric (cpu, mem, battery…)")
		if err != nil {
			return Trigger{}, err
		}
		o, err := p.take("operator > < >= <= == !=")
		if err != nil {
			return Trigger{}, err
		}
		op := o.s
		if op == "=" {
			op = "=="
		}
		if o.k != 'o' || op == "!" {
			return Trigger{}, dslErr(o.pos, "expected an operator > < >= <= == !=, not %q", o.s)
		}
		v, err := p.take("number")
		if err != nil {
			return Trigger{}, err
		}
		f, e := strconv.ParseFloat(strings.TrimSuffix(v.s, "%"), 64)
		if e != nil {
			return Trigger{}, dslErr(v.pos, "expected a number, not %q", v.s)
		}
		tr := Trigger{Type: "metric", Metric: dslMetric(m.s), Op: op, Value: f}
		if d := p.peek(); d != nil && !p.isKw("если", "if") {
			if _, e := parseHumanDuration(d.s); e != nil {
				return Trigger{}, dslErr(d.pos, "expected a duration (5m, 30s) or \"if\", not %q", d.s)
			}
			tr.For = d.s
			p.i++
		}
		return tr, nil
	}
	if !strings.Contains(" в at каждые каждый every по on с from ", " "+w+" ") {
		return Trigger{}, dslErr(t.pos, "expected \"when\", \"at\", \"every\" or \"on\", not %q", t.s)
	}
	parts := []string{t.s}
	for p.peek() != nil && !p.isKw("если", "if") {
		parts = append(parts, p.peek().s)
		p.i++
	}
	c, err := humanToCron(strings.Join(parts, " "))
	if err != nil {
		return Trigger{}, dslErr(t.pos, "schedule: %v", err)
	}
	return Trigger{Type: "schedule", Cron: c}, nil
}

func (p *dslP) or() (Cond, error) {
	l, err := p.and()
	if err != nil || !p.isKw("или", "or") {
		return l, err
	}
	c := Cond{Any: []Cond{l}}
	for p.isKw("или", "or") {
		p.i++
		r, err := p.and()
		if err != nil {
			return c, err
		}
		c.Any = append(c.Any, r)
	}
	return c, nil
}

func (p *dslP) and() (Cond, error) {
	l, err := p.not()
	if err != nil || !p.isKw("и", "and") {
		return l, err
	}
	c := Cond{All: []Cond{l}}
	for p.isKw("и", "and") {
		p.i++
		r, err := p.not()
		if err != nil {
			return c, err
		}
		c.All = append(c.All, r)
	}
	return c, nil
}

func (p *dslP) not() (Cond, error) {
	if p.isKw("не", "not") {
		p.i++
		c, err := p.not()
		return Cond{Not: &c}, err
	}
	if t := p.peek(); t != nil && t.k == '(' {
		p.i++
		c, err := p.or()
		if err != nil {
			return c, err
		}
		if cl, err := p.take(")"); err != nil || cl.k != ')' {
			return c, dslErr(cl.pos, "expected )")
		}
		return c, nil
	}
	r, err := p.take("condition")
	if err != nil {
		return Cond{}, err
	}
	if r.k == ')' || r.k == 'o' {
		return Cond{}, dslErr(r.pos, "expected a metric name, not %q", r.s)
	}
	c := Cond{L: dslRef(r.s)}
	nt := p.peek()
	switch {
	case nt != nil && (nt.k == 'o' || p.isKw("contains", "содержит", "between", "между")):
		p.i++
		op := strings.ToLower(nt.s)
		switch op {
		case "=":
			op = "=="
		case "содержит":
			op = "contains"
		case "между":
			op = "between"
		case "!":
			return c, dslErr(nt.pos, "invalid operator !")
		}
		v, err := p.take("value")
		if err != nil {
			return c, err
		}
		c.Op, c.R = op, dslRefVal(v)
	case c.L == "{{time}}" && nt != nil && nt.k == 'w':
		p.i++
		c.Op, c.R = "between", nt.s
	default:
		c.Op, c.R = "!=", "0"
	}
	return c, nil
}

func dslRefVal(t dslTok) string {
	if t.k == 'w' && (strings.HasPrefix(strings.ToLower(t.s), "event.") || strings.HasPrefix(t.s, "{{")) {
		return dslRef(t.s)
	}
	return t.s
}

func dslSplit(s string) (parts []string, offs []int) {
	q, start := false, 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || (s[i] == ';' && !q) {
			parts, offs = append(parts, s[start:i]), append(offs, start)
			start = i + 1
		} else if s[i] == '"' {
			q = !q
		}
	}
	return
}

func parseDSL(s string) (*Scenario, error) {
	toks, rest, err := dslLex(s)
	if err != nil {
		return nil, err
	}
	p := &dslP{t: toks, end: utf8.RuneCountInString(s[:rest]) + 1}
	tr, err := p.trigger()
	if err != nil {
		return nil, err
	}
	sn := &Scenario{Schema: 1, Name: trunc(strings.TrimSpace(s), 40), Mode: "single", Timeout: "10m", Enabled: true, Triggers: []Trigger{tr}}
	if p.isKw("если", "if") {
		p.i++
		c, err := p.or()
		if err != nil {
			return nil, err
		}
		sn.If = &c
	}
	if t := p.peek(); t != nil {
		return nil, dslErr(t.pos, "unexpected %q before the arrow", t.s)
	}
	if strings.Count(s[rest:], `"`)%2 == 1 {
		return nil, dslErr(p.end, "missing closing quote in the steps")
	}
	parts, offs := dslSplit(s[rest:])
	for k, part := range parts {
		txt := strings.TrimSpace(part)
		if txt == "" {
			continue
		}
		col := utf8.RuneCountInString(s[:rest+offs[k]]) + 1
		first, tail, _ := strings.Cut(txt, " ")
		if a, ok := dslActions[strings.ToLower(first)]; ok {
			first = a
		}
		step, err := parseStepLine(strings.TrimSpace(first + " " + tail))
		if err != nil {
			return nil, dslErr(col, "step %d: %v", len(sn.Steps)+1, err)
		}
		sn.Steps = append(sn.Steps, step)
	}
	if len(sn.Steps) == 0 {
		return nil, dslErr(p.end, "no steps after the arrow")
	}
	return sn, nil
}

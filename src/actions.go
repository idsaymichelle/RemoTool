package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

type Origin int

const (
	OriginUser Origin = iota
	OriginButton
	OriginSchedule
	OriginScenario
	OriginEvent
)

func (o Origin) automatic() bool { return o >= OriginSchedule }

type Param struct {
	Name, Type, Title string
	Enum              []string
	Required          bool
}

type Action struct {
	ID, Title string
	Danger    bool
	Params    []Param
	Run       func(ctx context.Context, chatID int64, a map[string]string) (string, error)
}

type Step struct {
	Do              string            `json:"do"`
	Args            map[string]string `json:"args,omitempty"`
	Timeout         string            `json:"timeout,omitempty"`
	ContinueOnError bool              `json:"continue_on_error,omitempty"`
}

var actions map[string]*Action

func init() { actions = actionTable() }

var inStepCmd bool

func stepHandle(chatID int64, text string) {
	handMu.Lock()
	defer handMu.Unlock()
	was := inStepCmd
	inStepCmd = true
	defer func() { inStepCmd = was }()
	handle(chatID, 0, text, nil)
}

func actionTable() map[string]*Action {
	str := func(fn func(string) string, key string) func(context.Context, int64, map[string]string) (string, error) {
		return func(_ context.Context, _ int64, a map[string]string) (string, error) { return fn(a[key]), nil }
	}
	list := []*Action{
		{ID: "notify", Title: "💬 Message me", Params: []Param{{Name: "text", Type: "string", Title: "Text", Required: true}},
			Run: func(_ context.Context, cid int64, a map[string]string) (string, error) {
				notify(a["text"])
				return "sent", nil
			}},
		{ID: "pc_notify", Title: "Notification on the PC screen", Params: []Param{{Name: "text", Type: "string", Title: "Text", Required: true}},
			Run: str(sysNotify, "text")},
		{ID: "say", Title: "Speak aloud", Params: []Param{{Name: "text", Type: "string", Title: "Text", Required: true}}, Run: str(sysSay, "text")},
		{ID: "volume", Title: "Volume", Params: []Param{{Name: "level", Type: "string", Title: "0–100, +10, -10, mute", Required: true}}, Run: str(sysVol, "level")},
		{ID: "media", Title: "Media", Params: []Param{{Name: "key", Type: "enum", Title: "Key", Enum: []string{"play", "next", "prev", "stop"}, Required: true}}, Run: str(sysMedia, "key")},
		{ID: "macro", Title: "Macro", Danger: true, Params: []Param{{Name: "name", Type: "string", Title: "Macro name", Required: true}},
			Run: func(ctx context.Context, cid int64, a map[string]string) (string, error) {
				done := make(chan struct{})
				defer close(done)
				go func() {
					select {
					case <-ctx.Done():
						macroStop()
					case <-done:
					}
				}()
				return macroRun(cid, a["name"]), nil
			}},
		{ID: "key", Title: "Hotkey", Danger: true, Params: []Param{{Name: "combo", Type: "string", Title: "For example win+d", Required: true}}, Run: str(sysKey, "combo")},
		{ID: "type", Title: "Type text", Danger: true, Params: []Param{{Name: "text", Type: "string", Title: "Text", Required: true}},
			Run: func(ctx context.Context, cid int64, a map[string]string) (string, error) {
				return typeStop(a["text"], func() bool { return ctx.Err() != nil }), nil
			}},
		{ID: "monitor", Title: "Monitor", Params: []Param{{Name: "state", Type: "enum", Title: "State", Enum: []string{"off", "on"}, Required: true}}, Run: str(sysMonitor, "state")},
		{ID: "lock", Title: "Lock the PC", Run: func(context.Context, int64, map[string]string) (string, error) { return sysPower("lock"), nil }},
		{ID: "sleep", Title: "Sleep", Danger: true, Run: func(context.Context, int64, map[string]string) (string, error) { return sysPower("sleep"), nil }},
		{ID: "shutdown", Title: "Shut down the PC", Danger: true, Run: func(context.Context, int64, map[string]string) (string, error) { return sysPower("shutdown"), nil }},
		{ID: "reboot", Title: "Restart the PC", Danger: true, Run: func(context.Context, int64, map[string]string) (string, error) { return sysPower("reboot"), nil }},
		{ID: "open", Title: "Open a link or file", Danger: true, Params: []Param{{Name: "target", Type: "string", Title: "URL or path", Required: true}}, Run: str(sysOpen, "target")},
		{ID: "kill", Title: "End a process", Danger: true, Params: []Param{{Name: "name", Type: "string", Title: "PID or name", Required: true}}, Run: str(killProc, "name")},
		{ID: "window", Title: "Window", Params: []Param{{Name: "cmd", Type: "string", Title: "min 3 / focus 2 / close 1", Required: true}}, Run: str(featWin, "cmd")},
		{ID: "clipboard", Title: "Write to the clipboard", Params: []Param{{Name: "text", Type: "string", Title: "Text", Required: true}}, Run: str(sysClip, "text")},
		{ID: "screenshot", Title: "Screenshot to Telegram",
			Run: func(_ context.Context, cid int64, _ map[string]string) (string, error) {
				doScreen(cid)
				return "sent", nil
			}},
		{ID: "command", Title: "Bot command", Danger: true, Params: []Param{{Name: "text", Type: "string", Title: "For example /report", Required: true}},
			Run: func(_ context.Context, cid int64, a map[string]string) (string, error) {
				if err := commandStepAllowed(a["text"]); err != nil {
					return "", err
				}
				stepHandle(cid, a["text"])
				return "executed", nil
			}},
		{ID: "report", Title: "System report to Telegram",
			Run: func(_ context.Context, cid int64, _ map[string]string) (string, error) {
				post(cid, reportScreen(), "")
				return "sent", nil
			}},
		{ID: "delay", Title: "Pause", Params: []Param{{Name: "for", Type: "duration", Title: "For example 30s", Required: true}},
			Run: func(ctx context.Context, _ int64, a map[string]string) (string, error) {
				d, err := parseHumanDuration(a["for"])
				if err != nil || d <= 0 || d > 24*time.Hour {
					return "", errors.New("pause: a duration up to 24h is required")
				}
				select {
				case <-time.After(d):
					return "", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}},
	}
	m := map[string]*Action{}
	for _, a := range list {
		m[a.ID] = a
	}
	return m
}

func validateStep(s Step) error {
	a := actions[s.Do]
	if a == nil {
		return fmt.Errorf("no action %q: see /actions", s.Do)
	}
	for _, p := range a.Params {
		v, ok := s.Args[p.Name]
		if p.Required && (!ok || strings.TrimSpace(v) == "") {
			return fmt.Errorf("%s: parameter %s is not set (%s)", a.ID, p.Name, p.Title)
		}
		if ok && p.Type == "enum" {
			found := false
			for _, e := range p.Enum {
				found = found || e == v
			}
			if !found {
				return fmt.Errorf("%s: %s must be one of %s", a.ID, p.Name, strings.Join(p.Enum, ", "))
			}
		}
	}
	return nil
}

var confirmFn = confirmWait

func confirmWait(chatID int64, question string, timeout time.Duration) bool {
	ans := make(chan bool, 1)
	handMu.Lock()
	tok := askConfirmOr(chatID, question, func() { ans <- true }, func() { ans <- false })
	handMu.Unlock()
	select {
	case v := <-ans:
		return v
	case <-time.After(timeout):
		handMu.Lock()
		confirmClose(tok, "⌛ no answer: step cancelled: "+esc(question))
		handMu.Unlock()
		return false
	}
}

func runSteps(ctx context.Context, chatID int64, steps []Step, origin Origin) ([]string, error) {
	var log []string
	for i, s := range steps {
		if err := validateStep(s); err != nil {
			return log, fmt.Errorf("step %d: %w", i+1, err)
		}
		a := actions[s.Do]
		if a.Danger && origin.automatic() && !confirmFn(chatID, "Confirm: run "+stepText(s)+"?", time.Minute) {
			return log, fmt.Errorf("step %d (%s): cancelled", i+1, a.Title)
		}
		d := 2 * time.Minute
		if t, err := parseHumanDuration(s.Timeout); err == nil && t > 0 {
			d = t
		}
		if s.Do == "delay" {
			d = 25 * time.Hour
		}
		sctx, cancel := context.WithTimeout(ctx, d)
		res, err := runAction(sctx, a, chatID, s.Args)
		cancel()
		if res != "" {
			log = append(log, fmt.Sprintf("%d. %s: %s", i+1, a.Title, trunc(res, 200)))
		}
		if err != nil {
			log = append(log, fmt.Sprintf("%d. %s: error: %v", i+1, a.Title, err))
			if !s.ContinueOnError {
				return log, err
			}
		}
		if ctx.Err() != nil {
			return log, ctx.Err()
		}
	}
	return log, nil
}

var typeStop = func(text string, stop func() bool) string { return sysType(text) }

func runAction(ctx context.Context, a *Action, chatID int64, args map[string]string) (string, error) {
	type out struct {
		s   string
		err error
	}
	ch := make(chan out, 1)
	safeGo(func() {
		s, err := a.Run(ctx, chatID, args)
		ch <- out{s, err}
	})
	select {
	case o := <-ch:
		return o.s, o.err
	case <-ctx.Done():
		return "", fmt.Errorf("step timed out")
	}
}

func parseStepLine(s string) (Step, error) {
	parts := splitQuoted(s)
	if len(parts) == 0 {
		return Step{}, errors.New("format: /do action key=value … ; see /actions")
	}
	st := Step{Do: parts[0], Args: map[string]string{}}
	a := actions[st.Do]
	for _, p := range parts[1:] {
		if k, v, ok := strings.Cut(p, "="); ok {
			st.Args[k] = v
		} else if a != nil && len(a.Params) > 0 {
			st.Args[a.Params[0].Name] = strings.TrimSpace(st.Args[a.Params[0].Name] + " " + p)
		}
	}
	return st, validateStep(st)
}

func actionsText() string {
	ids := make([]string, 0, len(actions))
	for id := range actions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	b.WriteString("🧩 <b>Actions</b>: the building blocks of scenarios\n\n")
	for _, id := range ids {
		a := actions[id]
		var ps []string
		for _, p := range a.Params {
			ps = append(ps, p.Name+"="+p.Title)
		}
		mark := ""
		if a.Danger {
			mark = " ⚠️"
		}
		fmt.Fprintf(&b, "<code>%s</code>%s — %s", id, mark, esc(a.Title))
		if len(ps) > 0 {
			b.WriteString(" (" + esc(strings.Join(ps, "; ")) + ")")
		}
		b.WriteString("\n")
	}
	b.WriteString("\nRun: <code>/do volume 30</code>, <code>/do notify text=\"hello\"</code>\n" +
		"⚠️ asks for confirmation when run automatically")
	return b.String()
}

func doCmd(chatID int64, arg string) {
	s, err := parseStepLine(arg)
	if err != nil {
		post(chatID, esc(err.Error()), "")
		return
	}
	safeGo(func() {
		log, err := runSteps(context.Background(), chatID, []Step{s}, OriginUser)
		msg := strings.Join(log, "\n")
		if err != nil && msg == "" {
			msg = "error: " + err.Error()
		}
		if msg == "" {
			msg = "done"
		}
		sendText(chatID, msg)
	})
}

func stepText(s Step) string {
	title := s.Do
	if a := actions[s.Do]; a != nil {
		title = a.Title
	}
	var kv []string
	for k, v := range s.Args {
		kv = append(kv, k+"="+trunc(v, 80))
	}
	sort.Strings(kv)
	if len(kv) == 0 {
		return "«" + title + "»"
	}
	return "«" + title + "» (" + strings.Join(kv, ", ") + ")"
}

var stepCmdAllowed = map[string]bool{"/report": true, "/status": true, "/info": true, "/ping": true, "/version": true,
	"/ps": true, "/screen": true, "/vol": true, "/say": true, "/notify": true, "/lock": true, "/monitor": true,
	"/health": true, "/graph": true, "/perf": true, "/wifi": true, "/conns": true, "/apps": true}

func commandStepAllowed(text string) error {
	cmd, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	if i := strings.IndexByte(cmd, '@'); i > 0 {
		cmd = cmd[:i]
	}
	if !stepCmdAllowed[strings.ToLower(cmd)] {
		return fmt.Errorf("command %s is not available in a scenario step (allowed: /report /status /info /screen /vol /say /notify /lock /monitor and similar)", cmd)
	}
	return nil
}

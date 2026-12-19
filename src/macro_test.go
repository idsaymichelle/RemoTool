package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestMacroParseVerbs(t *testing.T) {
	steps, err := macroParse("# c\nKEY Ctrl+C\ntype  hi\\nthere\nwait 500\nwait 1s\nwait 2.5s\nwait 250ms\nclick\nclick right\nclick middle\nclick double\nmove 50% 25.5%\nmove +5% -2%\nscroll 3\nscroll -2\ndown\nup\nlock")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range steps {
		got = append(got, s.Verb+"/"+s.Arg)
	}
	want := "key/ctrl+c type/ hi\nthere wait/ wait/ wait/ wait/ click/left click/right click/middle click/double move/ move/ scroll/ scroll/ down/ up/ lock/"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %q", got)
	}
	d := []time.Duration{steps[2].D, steps[3].D, steps[4].D, steps[5].D}
	if !reflect.DeepEqual(d, []time.Duration{500 * time.Millisecond, time.Second, 2500 * time.Millisecond, 250 * time.Millisecond}) {
		t.Error(d)
	}
	if m := steps[10]; m.Rel || m.X != 50 || m.Y != 25.5 {
		t.Error(m)
	}
	if m := steps[11]; !m.Rel || m.X != 5 || m.Y != -2 {
		t.Error(m)
	}
	if steps[0].Line != 2 || steps[16].Line != 18 {
		t.Error("lines", steps[0].Line, steps[16].Line)
	}
}

func TestMacroParseRepeat(t *testing.T) {
	s, err := macroParse("repeat 2\nkey a\nrepeat 3\nkey b\nend\nend\nkey c")
	if err != nil || len(s) != 2*(1+3)+1 {
		t.Fatal(len(s), err)
	}
	if s[0].Arg != "a" || s[1].Arg != "b" || s[4].Arg != "a" || s[8].Arg != "c" {
		t.Error(s)
	}
}

func TestMacroParseErrors(t *testing.T) {
	for in, want := range map[string]string{
		"key a\nfoo":             "line 2: unknown command \"foo\"",
		"key win+foo":            "line 1: key:",
		"key":                    "line 1: key:",
		"wait abc":               "line 1: wait:",
		"wait 61s":               "line 1: wait:",
		"click up":               "line 1: click:",
		"move 50 50":             "line 1: move:",
		"move 50% +5%":           "line 1: move:",
		"move 150% 1%":           "line 1: move:",
		"scroll 0":               "line 1: scroll:",
		"scroll x":               "line 1: scroll:",
		"type":                   "line 1: type:",
		"lock now":               "line 1: lock:",
		"end":                    "line 1: \"end\" without \"repeat\"",
		"key a\nrepeat 2\nkey b": "line 2: \"repeat\" without \"end\"",
		"repeat 0\nend":          "line 1: repeat:",
		"repeat 101\nend":        "line 1: repeat:",
		"repeat 2\nrepeat 2\nrepeat 2\nkey a\nend\nend\nend": "line 3: repeat is nested deeper than 2",
		"repeat 100\nrepeat 3\nkey a\nend\nend":              "line 1: more than 200 steps after repeats",
		"# only comment":                                     "the macro has no commands",
		"repeat 100\nwait 1s\nend":                           "longer than 60 s",
	} {
		_, err := macroParse(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v want %q", in, err, want)
		}
	}
	var b strings.Builder
	for i := 0; i < 201; i++ {
		b.WriteString("key a\n")
	}
	if _, err := macroParse(b.String()); err == nil || !strings.Contains(err.Error(), "line 201") {
		t.Error(err)
	}
}

func TestDefaultMacrosParse(t *testing.T) {
	if len(macroDefaults) != 2 {
		t.Fatal(len(macroDefaults))
	}
	for _, d := range macroDefaults {
		if _, err := macroParse(d.Body); err != nil {
			t.Errorf("%s: %v", d.Name, err)
		}
	}
}

type macroLog struct {
	calls  []string
	stopAt int
	checks int
	failOn string
	elev   bool
}

func (m *macroLog) env() macroEnv {
	rec := func(p string) func(string) string {
		return func(a string) string {
			m.calls = append(m.calls, p+" "+a)
			if m.failOn == p+" "+a {
				return "error: x"
			}
			return "done"
		}
	}
	return macroEnv{
		Key: rec("key"), Type: rec("type"), Mouse: rec("mouse"),
		Lock:     func() string { m.calls = append(m.calls, "lock"); return "ok" },
		Sleep:    func(d time.Duration) { m.calls = append(m.calls, "sleep "+d.String()) },
		Stopped:  func() bool { m.checks++; return m.stopAt > 0 && m.checks > m.stopAt },
		Screen:   func() (int, int, int, int) { return -1000, 0, 3000, 1000 },
		Elevated: func() bool { return m.elev },
	}
}

func TestMacroExecOrderAndMath(t *testing.T) {
	steps, _ := macroParse("key ctrl+c\nwait 1s\nclick double\nmove 50% 50%\nmove +2% -1%\nscroll -3\ntype a\ndown\nlock")
	m := &macroLog{}
	r := macroExec(steps, m.env())
	want := []string{"key ctrl+c", "sleep 1s", "mouse dclick", "mouse to 500 500", "mouse move 60 -30", "mouse scroll -3", "type a", "mouse ldown", "lock", "mouse lup"}
	if r.Done != 9 || r.Err != "" || !reflect.DeepEqual(m.calls, want) {
		t.Fatalf("%+v\n%v", r, m.calls)
	}
}

func TestMacroExecAbortAndRelease(t *testing.T) {
	steps, _ := macroParse("down\nkey a\nkey b\nkey c")
	m := &macroLog{stopAt: 2}
	r := macroExec(steps, m.env())
	if !r.Aborted || r.Done != 2 {
		t.Fatalf("%+v", r)
	}
	n := len(m.calls)
	if m.calls[n-1] != "mouse lup" {
		t.Error(m.calls)
	}
}

func TestMacroExecErrorStillReleases(t *testing.T) {
	steps, _ := macroParse("key a\nkey b\nkey c")
	m := &macroLog{failOn: "key b"}
	r := macroExec(steps, m.env())
	if r.Done != 1 || !strings.Contains(r.Err, "step 2 (line 2)") {
		t.Fatalf("%+v", r)
	}
	for _, c := range m.calls {
		if c == "mouse lup" {
			t.Error("released a button the macro never pressed", m.calls)
		}
	}
	for _, c := range m.calls {
		if c == "key key c" || c == "key c" {
			t.Error("ran after failure")
		}
	}
}

func TestMacroExecElevatedRefuses(t *testing.T) {
	steps, _ := macroParse("key a")
	m := &macroLog{elev: true}
	r := macroExec(steps, m.env())
	if r.Err != macroLocked || len(m.calls) != 0 {
		t.Fatalf("%+v %v", r, m.calls)
	}
}

func TestMacroRecorderRounding(t *testing.T) {
	var r macroRecorder
	t0 := time.Now()
	r.add("key a", t0)
	r.add("key b", t0.Add(40*time.Millisecond))
	r.add("key c", t0.Add(40*time.Millisecond+1260*time.Millisecond))
	r.add("key d", t0.Add(time.Hour))
	want := []string{"key a", "key b", "wait 1200", "key c", "wait 5000", "key d"}
	if !reflect.DeepEqual(r.lines, want) {
		t.Fatal(r.lines)
	}
	if _, err := macroParse(strings.Join(r.lines, "\n")); err != nil {
		t.Error(err)
	}
}

func TestMacroRecorderLimits(t *testing.T) {
	var r macroRecorder
	now := time.Now()
	n := 0
	for ; n < 500 && r.add("key e", now); n++ {
		now = now.Add(4 * time.Second)
	}
	if !r.full || n >= 500 {
		t.Fatal("limit never reached", n)
	}
	if _, err := macroParse(strings.Join(r.lines, "\n")); err != nil {
		t.Fatalf("%d lines: %v", len(r.lines), err)
	}
	var q macroRecorder
	for i := 0; i < 300; i++ {
		q.add("key e", now)
	}
	if len(q.lines) != macroMaxSteps || !q.full {
		t.Fatal(len(q.lines), q.full)
	}
	if _, err := macroParse(strings.Join(q.lines, "\n")); err != nil {
		t.Fatal(err)
	}
}

func TestMacroAbsPx(t *testing.T) {
	if macroAbsPx(100, 1920) != 1919 || macroAbsPx(0, 1920) != 0 || macroAbsPx(50, 1001) != 500 {
		t.Fatal(macroAbsPx(100, 1920), macroAbsPx(50, 1001))
	}
	for _, x := range []int{0, 1, 959, 1919} {
		if got := macroAbsPx(macroAbsPct(x, 1920), 1920); got != x {
			t.Errorf("roundtrip %d -> %d", x, got)
		}
	}
	steps, err := macroParse("key\tctrl+c\nmove 100% 100%")
	if err != nil || steps[0].Arg != "ctrl+c" {
		t.Fatal(steps, err)
	}
	m := &macroLog{}
	macroExec(steps, m.env())
	if m.calls[1] != "mouse to 1999 999" {
		t.Fatal(m.calls)
	}
}

func TestMacroPutAndDefaultsNotOverwriting(t *testing.T) {
	handMu.Lock()
	stMut(func() { st.Modules = nil })
	statePut("macros", macroStore{Items: []macroDef{{"Свернуть всё", "key win+d"}, {"Minimize all", "key f5"}, {"Mine", "key f6"}}})
	s := macroLoad()
	if macroIndex(s, "Свернуть всё") >= 0 || s.Items[macroIndex(s, "minimize all")].Body != "key f5" || s.Items[macroIndex(s, "mine")].Body != "key f6" || len(s.Items) != 4 {
		handMu.Unlock()
		t.Fatalf("unchanged retired default removed, the user's own same-named macro kept, 2 defaults added: %+v", s)
	}
	if err := macroPut("Новый", "key a\nbad"); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Error(err)
	}
	if err := macroPut("  Новый  ", "key a"); err != nil {
		handMu.Unlock()
		t.Fatal(err)
	}
	if s = macroLoad(); macroIndex(s, "новый") < 0 || len(s.Items) != 5 {
		handMu.Unlock()
		t.Fatalf("%+v", s)
	}
	handMu.Unlock()
	if r := macroRun(0, "no such macro"); !strings.Contains(r, "not found") {
		t.Error(r)
	}
}

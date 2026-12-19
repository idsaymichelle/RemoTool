package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func sftFake() []sftCheck {
	return []sftCheck{
		{name: "fine", fn: func() (sftStatus, string) { return sftOK, "all good" }},
		{name: "boom", hint: "do the thing", fn: func() (sftStatus, string) { panic("kaboom") }},
		{name: "hang", timeout: 50 * time.Millisecond, fn: func() (sftStatus, string) { time.Sleep(2 * time.Second); return sftOK, "" }},
		{name: "a very long check name that overflows the column", fn: func() (sftStatus, string) {
			return sftWarn, strings.Repeat("Длинное сообщение об ошибке ", 12) + "\nsecond line 🔊"
		}},
		{name: "skipped", fn: func() (sftStatus, string) { return sftSkip, "not configured" }},
	}
}

func TestStRunner(t *testing.T) {
	var seen int
	rs := sftRun(sftFake(), func(sftResult) { seen++ })
	if len(rs) != 5 || seen != 5 {
		t.Fatalf("results %d seen %d", len(rs), seen)
	}
	if rs[1].status != sftFail || !strings.Contains(rs[1].detail, "kaboom") {
		t.Errorf("panic not recovered: %+v", rs[1])
	}
	if rs[2].status != sftFail || !strings.Contains(rs[2].detail, "no answer") || rs[2].dur > time.Second {
		t.Errorf("timeout not enforced: %+v", rs[2])
	}
	if strings.ContainsAny(rs[3].detail, "\n🔊") {
		t.Errorf("detail not cleaned: %q", rs[3].detail)
	}
	if got := sftExit(rs); got != 2 {
		t.Errorf("exit code %d, want 2 (panic + hang; warnings do not count)", got)
	}
}

func TestStFormatWidth(t *testing.T) {
	rs := sftRun(sftFake(), nil)
	text := sftReport(rs)
	for _, l := range strings.Split(text, "\n") {
		if n := len([]rune(l)); n > 78 {
			t.Errorf("line %d runes: %q", n, l)
		}
	}
	for _, want := range []string{"Summary: 5 checks: 1 ok, 2 failed, 1 warnings, 1 skipped", "Failed:", "hint: do the thing", "Warnings:", "RemoTool self-test v"} {
		if !strings.Contains(text, want) {
			t.Errorf("report lacks %q:\n%s", want, text)
		}
	}
	long := strings.Repeat("x", 200)
	for _, l := range sftWrap("- p: "+long, "    ", sftWidth) {
		if len([]rune(l)) > sftWidth {
			t.Errorf("wrap overflow: %d", len([]rune(l)))
		}
	}
}

func TestStDataDirAndSubset(t *testing.T) {
	if s, d := sftDataDir(); s != sftOK {
		t.Errorf("data dir: %v %s", s, d)
	}
	for _, c := range sftChecks(false) {
		if c.full {
			t.Errorf("full-only check %q leaked into the bot subset", c.name)
		}
	}
	if len(sftChecks(true)) <= len(sftChecks(false)) {
		t.Error("full set should be larger")
	}
}

func TestStConsoleRender(t *testing.T) {
	rs := sftRun(sftFake(), nil)
	rs = append(rs, sftResult{name: "tcp api.telegram.org:443", detail: strings.Repeat("w", 90), status: sftFail, hint: strings.Repeat("hint ", 30), dur: 12 * time.Second})
	for _, caps := range []cliCaps{tuiRich, {color: true, live: true}, {}} {
		var out bytes.Buffer
		u := newCliUI(strings.NewReader(""), &out, caps)
		u.group("System")
		for _, r := range rs {
			u.p("%s", u.sftRow(r))
		}
		u.sftShow(rs)
		if !caps.color && (strings.Contains(out.String(), "\x1b") || strings.ContainsAny(out.String(), "✔✖⚠·│")) {
			t.Fatal("plain mode must be ASCII without escapes")
		}
		for _, l := range cliScreen(out.String()) {
			if n := len([]rune(l)); n > 78 {
				t.Errorf("rich=%v %d wide: %q", caps.rich, n, l)
			}
		}
	}
	for i, c := range sftChecks(true) {
		if i > 0 && sftGroup(c.name) < sftGroup(sftChecks(true)[i-1].name) {
			t.Errorf("%q out of group order", c.name)
		}
	}
}

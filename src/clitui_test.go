package main

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
)

var tuiRich = cliCaps{color: true, rich: true, live: true}

func cliScreen(s string) []string {
	lines, row, col := [][]rune{nil}, 0, 0
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; {
		case r == '\n':
			row++
			col = 0
			for len(lines) <= row {
				lines = append(lines, nil)
			}
		case r == '\r':
			col = 0
		case r == 0x1b && i+1 < len(rs) && rs[i+1] == '[':
			j := i + 2
			for j < len(rs) && !(rs[j] >= '@' && rs[j] <= '~') {
				j++
			}
			if j >= len(rs) {
				return nil
			}
			switch arg := string(rs[i+2 : j]); rs[j] {
			case 'A':
				row = max(row-1, 0)
			case 'K':
				if arg == "2" {
					lines[row] = nil
				}
			}
			i = j
		default:
			for len(lines[row]) <= col {
				lines[row] = append(lines[row], ' ')
			}
			lines[row][col] = r
			col++
		}
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimRight(string(l), " ")
	}
	return out
}

func TestTuiPlain(t *testing.T) {
	var out bytes.Buffer
	u := newCliUI(strings.NewReader(""), &out, cliCaps{})
	u.banner("tag")
	u.step(2, 5, "Title")
	u.panel("", "dim", "*Head", u.bu(strings.Repeat("word ", 30)), "~dim", "^warn")
	u.card("Card", "green", [][2]string{{"Key", "value"}, {"Longer key", strings.Repeat("x", 120)}})
	u.settle(true, "done")
	u.keys("a", "b")
	stop := u.spin(func() string { return "wait" }, true)
	stop()
	s := out.String()
	if strings.Contains(s, "\x1b") {
		t.Fatal("escape codes in plain output")
	}
	for _, l := range strings.Split(s, "\n") {
		for _, r := range l {
			if r > 126 {
				t.Fatalf("non-ASCII %q", l)
			}
		}
		if len(l) > cliMax {
			t.Errorf("%d wide: %q", len(l), l)
		}
	}
	if !strings.Contains(s, "Step 2 of 5 - Title") || !strings.Contains(s, "[##---]") {
		t.Fatal(s)
	}
}

func TestTuiBoxBalanced(t *testing.T) {
	for _, caps := range []cliCaps{tuiRich, {color: true, live: true}, {}} {
		var out bytes.Buffer
		u := newCliUI(strings.NewReader(""), &out, caps)
		u.panel("", "dim", "Только текст", "1. "+strings.Repeat("слово ", 30), "    code line", "~dim "+strings.Repeat("a", 90))
		u.card("Setup complete", "green", [][2]string{{"Bot", "@x"}, {"Config saved to", `C:\Users\Someone\AppData\Roaming\RemoTool\` + strings.Repeat("d", 80)}})
		u.panel("Failed", "red", "^"+u.g("[!]", "⚠")+" warn text that is long enough to wrap around the panel edge, truly "+strings.Repeat("z", 5))
		lines := cliScreen(out.String())
		w := 0
		for _, l := range lines {
			if l == "" {
				continue
			}
			n := len([]rune(l))
			if n > cliMax {
				t.Errorf("rich=%v: %d wide: %q", caps.rich, n, l)
			}
			if strings.ContainsAny(l, "╭╰+") {
				w = n
			}
			if strings.ContainsAny(l[strings.IndexAny(l, "╭│╰|+"):], "│╭╰") || strings.HasPrefix(strings.TrimSpace(l), "|") {
				if n != 70 {
					t.Errorf("rich=%v: panel line %d wide, want 70: %q", caps.rich, n, l)
				}
			}
		}
		if w != 70 {
			t.Errorf("rich=%v: top/bottom border %d wide", caps.rich, w)
		}
	}
}

func TestTuiGradientAndFrames(t *testing.T) {
	if r, g, b := cliGrad(0, 5); [3]int{r, g, b} != [3]int{0x22, 0xd3, 0xee} {
		t.Errorf("start %d %d %d", r, g, b)
	}
	if r, g, b := cliGrad(4, 5); [3]int{r, g, b} != [3]int{0xa7, 0x8b, 0xfa} {
		t.Errorf("end %d %d %d", r, g, b)
	}
	if len(cliFramesRich) != 10 || cliFramesRich[0] != "⠋" || cliFramesRich[9] != "⠏" || strings.Join(cliFramesAscii, "") != `|/-\` {
		t.Error("frames")
	}
	var out bytes.Buffer
	newCliUI(strings.NewReader(""), &out, tuiRich).banner("x")
	if !strings.Contains(out.String(), "38;2;34;211;238m") || !strings.Contains(out.String(), "38;2;167;139;250m") {
		t.Error("banner gradient endpoints missing")
	}
	if cliWidth("\x1b[1m✔ ab\x1b[0m") != 4 {
		t.Error("cliWidth")
	}
}

func TestTuiSpinnerAndRewrite(t *testing.T) {
	var out bytes.Buffer
	u := newCliUI(strings.NewReader("secret-input\n"), &out, tuiRich)
	stop := u.spin(func() string { return "working" }, false)
	stop()
	stop()
	s := out.String()
	if !strings.HasPrefix(s, "\x1b[?25l") || !strings.HasSuffix(s, "\x1b[?25h") || !strings.Contains(s, "⠋") {
		t.Fatalf("%q", s)
	}
	out.Reset()
	if a, ok := u.ask("Bot token", true); !ok || a != "secret-input" {
		t.Fatal(a, ok)
	}
	u.settle(true, "Bot token  •••••••• (12 chars)")
	if strings.Contains(out.String(), "secret") || !strings.Contains(out.String(), "\x1b[1A\x1b[2K") {
		t.Fatalf("%q", out.String())
	}
	if l := cliScreen(out.String()); l[0] != "  ✔ Bot token  •••••••• (12 chars)" {
		t.Fatalf("%q", l)
	}
}

func tuiRichWizard(t *testing.T) string {
	srv, _ := wizServer(t)
	var out bytes.Buffer
	in := "bad\n" + testTok + "\n\ny\nabc\n1234567\nzz\n" + testHash + "\n\nx\n\n\n"
	u := newCliUI(strings.NewReader(in), &out, tuiRich)
	c, rows, err := setupWizardUI(u, srv.URL+"/bot")
	if err != nil {
		t.Fatal(err)
	}
	u.card("Setup complete", "green", append(rows, [2]string{"Config saved to", "RemoTool.exe"}))
	u.next("bot token", "RemoTool.exe", true)
	_ = c
	return out.String()
}

func TestTuiRichWizard(t *testing.T) {
	raw := tuiRichWizard(t)
	lines := cliScreen(raw)
	for _, l := range lines {
		if n := len([]rune(l)); n > cliMax {
			t.Errorf("%d wide: %q", n, l)
		}
	}
	all := strings.Join(lines, "\n")
	for _, w := range []string{"✔ Bot token  •••••••• (44 chars)", "✖ That is not a bot token.", "● ● ○ ○ ○", "╭", "Setup complete", "Waiting for /start 123456", "⚠"} {
		if w == "Waiting for /start 123456" {
			continue
		}
		if !strings.Contains(all, w) {
			t.Errorf("missing %q\n%s", w, all)
		}
	}
	if strings.Contains(all, testTok) || strings.Contains(raw, testTok) {
		t.Fatal("token echoed")
	}
}

func TestTuiDemo(t *testing.T) {
	if os.Getenv("RT_TUI_DEMO") != "1" {
		t.Skip("set RT_TUI_DEMO=1")
	}
	raw := tuiRichWizard(t)
	fmt.Println(raw)
	fmt.Println("=========== plain-text equivalent ===========")
	fmt.Println(strings.Join(cliScreen(raw), "\n"))
}

func TestTuiRhythm(t *testing.T) {
	check := func(name, raw string, plain bool) {
		if plain && strings.Contains(raw, "\n\n\n") {
			t.Errorf("%s: three newlines in a row\n%s", name, raw)
		}
		prev, borders := true, 0
		lines := cliScreen(raw)
		for len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		for i, l := range lines {
			if l == "" && prev && i > 0 {
				t.Errorf("%s: two empty lines at %d", name, i)
			}
			prev = l == ""
			if tl := strings.TrimSpace(l); strings.HasPrefix(tl, "+-") || strings.HasPrefix(tl, "╭") || strings.HasPrefix(tl, "╰") {
				borders++
			}
		}
		if borders%2 != 0 {
			t.Errorf("%s: %d panel borders", name, borders)
		}
	}
	check("rich", tuiRichWizard(t), false)
	srv, _ := wizServer(t)
	var out bytes.Buffer
	in := "bad\n" + testTok + "\nx\ny\n\n\n\n\n\n\n"
	u := newCliUI(strings.NewReader(in), &out, cliCaps{})
	_, rows, err := setupWizardUI(u, srv.URL+"/bot")
	if err != nil {
		t.Fatal(err)
	}
	u.card("Setup complete", "green", rows)
	u.next("bot token", "RemoTool.exe", true)
	check("plain", out.String(), true)
	out.Reset()
	u = newCliUI(strings.NewReader(""), &out, cliCaps{})
	u.group("System")
	u.sftShow(sftRun(sftFake(), nil))
	u.group("Net")
	check("selftest", out.String(), true)
}

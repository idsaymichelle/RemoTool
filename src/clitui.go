package main

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type cliCaps struct{ color, rich, live bool }

func cliDetect(out io.Writer) cliCaps {
	if os.Getenv("NO_COLOR") != "" || !consoleVT(out) {
		return cliCaps{}
	}
	ct := os.Getenv("COLORTERM")
	rich := os.Getenv("WT_SESSION") != "" || ct == "truecolor" || ct == "24bit" || consoleHostRich()
	return cliCaps{color: true, rich: rich, live: true}
}

const (
	cliInner = 64
	cliMax   = 78
)

type cliUI struct {
	sc  *bufio.Reader
	got chan struct{}
	txt string
	in  io.Reader
	out io.Writer
	cliCaps
	pend   bool
	gap    bool
	errGap bool
}

func newCliUI(in io.Reader, out io.Writer, c cliCaps) *cliUI {
	return &cliUI{sc: bufio.NewReader(in), in: in, out: out, cliCaps: c}
}

var cliPal = map[string][2]string{
	"cyan":   {"38;2;34;211;238", "36"},
	"violet": {"38;2;167;139;250", "35"},
	"green":  {"38;2;74;222;128", "32"},
	"red":    {"38;2;248;113;113", "31"},
	"yellow": {"38;2;251;191;36", "33"},
	"dim":    {"38;2;125;135;150", "90"},
	"bold":   {"1", "1"},
	"pill":   {"48;2;51;65;85;38;2;203;213;225", "0"},
}

func (u *cliUI) c(role, s string) string {
	if !u.color || s == "" || role == "" {
		return s
	}
	code := cliPal[role][1]
	if u.rich {
		code = cliPal[role][0]
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (u *cliUI) g(ascii, uni string) string {
	if u.rich {
		return uni
	}
	return ascii
}

func cliGrad(i, n int) (r, g, b int) {
	f := 0.0
	if n > 1 {
		f = float64(i) / float64(n-1)
	}
	mix := func(a, z int) int { return a + int(math.Round(float64(z-a)*f)) }
	return mix(0x22, 0xa7), mix(0xd3, 0x8b), mix(0xee, 0xfa)
}

func cliWidth(s string) (n int) {
	in := false
	for _, r := range s {
		switch {
		case in:
			in = !(r >= '@' && r <= '~' && r != '[')
		case r == 0x1b:
			in = true
		default:
			n++
		}
	}
	return n
}

var cliFramesRich, cliFramesAscii = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}, []string{"|", "/", "-", "\\"}

func (u *cliUI) frames() []string {
	if u.rich {
		return cliFramesRich
	}
	return cliFramesAscii
}

func (u *cliUI) p(format string, a ...any) {
	u.pend, u.gap = false, false
	fmt.Fprintf(u.out, "  "+format+"\n", a...)
}
func (u *cliUI) blank() { u.pend, u.gap = false, true; fmt.Fprintln(u.out) }

func (u *cliUI) sep() {
	if !u.gap {
		u.blank()
	}
}
func (u *cliUI) hint(s string) {
	for _, l := range sftWrap(s, "", cliMax-2) {
		u.p("%s", u.c("dim", l))
	}
}

func (u *cliUI) mark(role, gl, textRole, s string) {
	w := cliWidth(gl) + 1
	for i, l := range sftWrap(s, strings.Repeat(" ", w), cliMax-2-w) {
		if i == 0 {
			u.p("%s %s", u.c(role, gl), u.c(textRole, l))
		} else {
			u.p("%s", u.c(textRole, l))
		}
	}
}
func (u *cliUI) ok(s string)        { u.mark("green", u.g("[ok]", "✔"), "", s) }
func (u *cliUI) bad(s string)       { u.errGap = true; u.mark("red", u.g("[x]", "✖"), "red", s) }
func (u *cliUI) warn(s string)      { u.mark("yellow", u.g("[!]", "⚠"), "yellow", s) }
func (u *cliUI) bu(s string) string { return u.g("-", "•") + " " + s }
func (u *cliUI) ar(s string) string { return u.g(">", "→") + " " + s }

func (u *cliUI) keys(parts ...string) { u.hint(strings.Join(parts, "   ")) }

func (u *cliUI) pill(v string) string {
	if u.rich {
		return u.c("pill", " "+v+" ")
	}
	return u.c("dim", v)
}

func (u *cliUI) banner(sub string) {
	u.sep()
	b := wizBanner()
	w := 0
	for _, l := range b {
		w = max(w, utf8.RuneCountInString(strings.TrimRight(l, " ")))
	}
	for i, l := range b {
		switch {
		case u.rich && u.color:
			r, g, bl := cliGrad(i, len(b))
			l = fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[0m", r, g, bl, l)
		default:
			l = u.c("cyan", l)
		}
		u.p("%s", l)
	}
	const by = "by idsaymichelle"
	u.p("%s", u.c("dim", fmt.Sprintf("%*s", w, by)))
	u.blank()
	v := "v" + strings.TrimPrefix(version, "v")
	if version == "dev" {
		v = "dev"
	}
	u.p("%s   %s", sub, u.pill(v))
	u.blank()
	u.p("%s", u.c("dim", authorURL))
	u.blank()
}

const authorURL = "github.com/idsaymichelle"

func (u *cliUI) dots(n, total int) string {
	if !u.rich {
		return u.c("cyan", "["+strings.Repeat("#", n)+strings.Repeat("-", total-n)+"]")
	}
	d := make([]string, total)
	for i := range d {
		d[i] = u.c("dim", "○")
		if i < n {
			d[i] = u.c("cyan", "●")
		}
	}
	return strings.Join(d, " ")
}

func (u *cliUI) step(n, total int, title string) {
	u.sep()
	u.p("%s  %s", u.dots(n, total), u.c("bold", fmt.Sprintf("Step %d of %d - %s", n, total, title)))
	u.blank()
}

func (u *cliUI) group(title string) {
	u.sep()
	u.p("%s %s", u.c("violet", u.g("--", "──")), u.c("bold", title))
}

func (u *cliUI) box(title, role string, lines []string) {
	u.sep()
	c := [6]string{"╭", "╮", "╰", "╯", "─", "│"}
	if !u.rich {
		c = [6]string{"+", "+", "+", "+", "-", "|"}
	}
	top := u.c(role, c[0]+c[4]) + u.c(role, strings.Repeat(c[4], cliInner+1))
	if title != "" {
		top = u.c(role, c[0]+c[4]+" ") + u.c("bold", title) + u.c(role, " "+strings.Repeat(c[4], max(cliInner-1-cliWidth(title), 0)))
	}
	u.p("%s", top+u.c(role, c[1]))
	for _, l := range lines {
		u.p("%s %s%s %s", u.c(role, c[5]), l, strings.Repeat(" ", max(cliInner-cliWidth(l), 0)), u.c(role, c[5]))
	}
	u.p("%s", u.c(role, c[2]+strings.Repeat(c[4], cliInner+2)+c[3]))
	u.blank()
}

func (u *cliUI) prep(lines []string) []string {
	var out []string
	gap := func() {
		if len(out) > 0 && out[len(out)-1] != "" {
			out = append(out, "")
		}
	}
	prev := ""
	for _, l := range lines {
		role := ""
		if l == "" {
			gap()
			prev = ""
			continue
		}
		if i := strings.IndexByte("~*^", l[0]); i >= 0 {
			role, l = []string{"dim", "bold", "yellow"}[i], l[1:]
		}
		if l == "" || l[0] == ' ' {
			out = append(out, u.c(role, l))
			continue
		}
		ind := ""
		for _, p := range []string{"• ", "→ ", "- ", "> ", "⚠ ", "[!] "} {
			if strings.HasPrefix(l, p) {
				ind = "  "
			}
		}
		if len(l) > 2 && l[0] >= '0' && l[0] <= '9' && l[1] == '.' {
			ind = "   "
		}
		kind := "para"
		switch {
		case role == "bold":
			kind = "head"
		case ind != "":
			kind = "list"
		case role == "dim":
			kind = "note"
		}
		if kind == "head" || prev != "" && prev != "head" && prev != kind {
			gap()
		}
		prev = kind
		for _, w := range sftWrap(l, ind, cliInner) {
			out = append(out, u.c(role, w))
		}
	}
	return out
}

func (u *cliUI) panel(title, role string, lines ...string) { u.box(title, role, u.prep(lines)) }

func (u *cliUI) card(title, role string, rows [][2]string) {
	kw := 0
	for _, r := range rows {
		kw = max(kw, cliWidth(r[0]))
	}
	var ls []string
	for _, r := range rows {
		for i, w := range sftWrap(r[1], "", cliInner-kw-2) {
			k := ""
			if i == 0 {
				k = r[0]
			}
			ls = append(ls, u.c("dim", k+strings.Repeat(" ", kw-cliWidth(k)))+"  "+w)
		}
	}
	u.box(title, role, ls)
}

func (u *cliUI) scan() bool {
	var b []byte
	for {
		l, more, err := u.sc.ReadLine()
		if len(b) < 1<<20 {
			b = append(b, l...)
		}
		if err != nil {
			if len(b) > 0 && err == io.EOF {
				break
			}
			return false
		}
		if !more {
			break
		}
	}
	u.txt = string(b)
	return true
}

func (u *cliUI) ask(label string, hidden bool) (string, bool) {
	if u.errGap {
		u.errGap = false
		u.sep()
	}
	u.gap = false
	if u.rich {
		fmt.Fprint(u.out, "  "+u.c("cyan", "◆")+" "+label+" "+u.c("cyan", "›")+" ")
	} else {
		fmt.Fprint(u.out, "  > "+label+": ")
	}
	if hidden {
		if restore, raw := consoleRaw(u.in); raw {
			s, ok := u.readMasked()
			restore()
			fmt.Fprintln(u.out)
			u.pend = u.live
			return strings.TrimSpace(s), ok
		}
	}
	ok := u.scan()
	_, isFile := u.in.(*os.File)
	if hidden && !u.live {
		fmt.Fprintln(u.out, u.c("dim", "(hidden)"))
	} else if hidden || !isFile {
		fmt.Fprintln(u.out)
	}
	u.pend = u.live
	if !ok {
		return "", false
	}
	return strings.TrimSpace(u.txt), true
}

func (u *cliUI) readMasked() (string, bool) {
	var got []rune
	buf := make([]byte, 256)
	var pend []byte
	for {
		n, err := u.in.Read(buf)
		if n == 0 && err != nil {
			return string(got), len(got) > 0
		}
		pend = append(pend, buf[:n]...)
		for len(pend) > 0 {
			r, size := utf8.DecodeRune(pend)
			if r == utf8.RuneError && size < 2 && !utf8.FullRune(pend) {
				break
			}
			pend = pend[size:]
			switch {
			case r == '\r' || r == '\n':
				return string(got), true
			case r == '\b' || r == 0x7f:
				if len(got) > 0 {
					got = got[:len(got)-1]
					fmt.Fprint(u.out, "\b \b")
				}
			case r == 0x03:
				return "", false
			case r >= ' ':
				got = append(got, r)
				fmt.Fprint(u.out, u.c("dim", "•"))
			}
		}
	}
}

func (u *cliUI) settle(good bool, text string) {
	if u.live && u.pend {
		fmt.Fprint(u.out, "\x1b[1A\x1b[2K\r")
	}
	u.pend = false
	if good {
		u.p("%s %s", u.c("green", u.g("[ok]", "✔")), text)
	} else {
		u.bad(text)
	}
}

func (u *cliUI) yn(q string, def bool) (bool, bool) {
	y, n := "y", "N"
	if def {
		y, n = "Y", "n"
	}
	if def {
		y = u.c("bold", u.c("cyan", y))
	} else {
		n = u.c("bold", u.c("cyan", n))
	}
	for {
		a, ok := u.ask(q+" ("+y+"/"+n+")", false)
		if !ok {
			return def, false
		}
		res, valid := def, true
		switch strings.ToLower(a) {
		case "y", "yes":
			res = true
		case "n", "no":
			res = false
		case "":
		default:
			valid = false
		}
		if !valid {
			u.settle(false, "Answer y or n.")
			continue
		}
		if u.live {
			u.settle(true, q+"  "+u.c("dim", map[bool]string{true: "yes", false: "no"}[res]))
		}
		return res, true
	}
}

func (u *cliUI) choose(label string, opts []string, def int) (int, bool) {
	u.sep()
	for i, o := range opts {
		cur := " "
		if i == def {
			cur = u.c("cyan", u.g(">", "›"))
		}
		u.p("%s %s %s", cur, u.c("bold", strconv.Itoa(i+1)+"."), o)
	}
	for {
		a, ok := u.ask(label+" ("+strconv.Itoa(def+1)+")", false)
		if !ok {
			return def, false
		}
		n := def + 1
		if a != "" {
			var err error
			if n, err = strconv.Atoi(a); err != nil {
				n = 0
			}
		}
		if n < 1 || n > len(opts) {
			u.settle(false, fmt.Sprintf("Enter a number from 1 to %d.", len(opts)))
			continue
		}
		if u.live {
			short, _, _ := strings.Cut(opts[n-1], "  ")
			for _, mk := range []string{"☐ ", "☑ ", "[ ] ", "[x] "} {
				short = strings.TrimPrefix(short, mk)
			}
			u.settle(true, label+"  "+u.c("dim", short))
		}
		return n - 1, true
	}
}

func (u *cliUI) spin(text func() string, announce bool) func() {
	if !u.live {
		if announce {
			u.p("%s", text())
		}
		return func() {}
	}
	fmt.Fprint(u.out, "\x1b[?25l")
	stop, done := make(chan struct{}), make(chan struct{})
	fr := u.frames()
	draw := func(i int) { fmt.Fprintf(u.out, "\r\x1b[2K  %s %s", u.c("cyan", fr[i%len(fr)]), text()) }
	draw(0)
	go func() {
		defer close(done)
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			case <-t.C:
				draw(i)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stop)
			<-done
			fmt.Fprint(u.out, "\r\x1b[2K\x1b[?25h")
		})
	}
}

func (u *cliUI) closeIn(d time.Duration) {
	restore, raw := consoleRaw(u.in)
	defer restore()
	if u.got == nil {
		got := make(chan struct{}, 1)
		u.got = got
		go func() {
			if raw {
				u.in.Read(make([]byte, 1))
			} else {
				u.scan()
			}
			got <- struct{}{}
		}()
	}
	got := u.got
	end := time.Now().Add(d)
	left := func() int { return int((time.Until(end) + time.Second - 1) / time.Second) }
	if !u.live {
		u.p("This window closes in %d s. Press Enter to close now.", left())
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		if u.live {
			fmt.Fprintf(u.out, "\r\x1b[2K  %s", u.c("dim", fmt.Sprintf("Closing in %d s, press %s to close now", left(), map[bool]string{true: "any key", false: "Enter"}[raw])))
		}
		select {
		case <-got:
			u.got = nil
		case <-t.C:
			if time.Now().Before(end) {
				continue
			}
		}
		if u.live {
			fmt.Fprint(u.out, "\r\x1b[2K")
		}
		return
	}
}

func (u *cliUI) close() {
	if u.live {
		fmt.Fprint(u.out, "\x1b[?25h")
	}
}

func (u *cliUI) guard() func() {
	if !u.live {
		return func() {}
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	go func() {
		if _, ok := <-ch; ok {
			fmt.Fprint(u.out, "\x1b[?25h\r\n")
			os.Exit(0)
		}
	}()
	return func() { signal.Stop(ch); close(ch); u.close() }
}

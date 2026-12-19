package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type sftStatus int

const (
	sftOK sftStatus = iota
	sftFail
	sftWarn
	sftSkip
)

type sftCheck struct {
	name    string
	hint    string
	timeout time.Duration
	full    bool
	fn      func() (sftStatus, string)
}

type sftResult struct {
	name, detail, hint string
	status             sftStatus
	group              int
	dur                time.Duration
}

const (
	sftDefaultTimeout = 15 * time.Second
	sftWidth          = 76
	sftReportName     = "RemoTool-selftest.txt"
)

func sftf(s sftStatus, format string, a ...any) (sftStatus, string) {
	return s, fmt.Sprintf(format, a...)
}

func sftRun(checks []sftCheck, each func(sftResult)) []sftResult {
	return sftRunHook(checks, nil, each)
}

func sftRunHook(checks []sftCheck, before func(sftCheck), each func(sftResult)) []sftResult {
	var out []sftResult
	for _, c := range checks {
		if before != nil {
			before(c)
		}
		r := sftRunOne(c)
		out = append(out, r)
		if each != nil {
			each(r)
		}
	}
	return out
}

func sftRunOne(c sftCheck) sftResult {
	to := c.timeout
	if to <= 0 {
		to = sftDefaultTimeout
	}
	type res struct {
		s sftStatus
		d string
	}
	ch := make(chan res, 1)
	t0 := time.Now()
	go func() {
		defer func() {
			if p := recover(); p != nil {
				ch <- res{sftFail, fmt.Sprintf("panic: %v", p)}
			}
		}()
		s, d := c.fn()
		ch <- res{s, d}
	}()
	r := sftResult{name: c.name, hint: c.hint, group: sftGroup(c.name)}
	select {
	case x := <-ch:
		r.status, r.detail = x.s, x.d
	case <-time.After(to):
		r.status, r.detail = sftFail, fmt.Sprintf("no answer after %s (hung call)", to.Round(time.Second))
	}
	r.dur = time.Since(t0)
	r.detail = sftClean(r.detail)
	return r
}

func sftClean(s string) string {
	s = strings.NewReplacer("\r\n", " | ", "\n", " | ", "\r", " ", "\t", " ").Replace(s)
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r >= 0x1F000 || (r >= 0x2190 && r <= 0x2BFF) || r == 0xFE0F {
			return -1
		}
		return r
	}, s))
}

func sftFit(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 4 {
		return string(r[:n])
	}
	return string(r[:n-3]) + "..."
}

func sftWrap(s, indent string, w int) []string {
	var lines []string
	cur := ""
	for _, word := range strings.Fields(s) {
		for len([]rune(word)) > w-len(indent) {
			k := w - len(indent) - len([]rune(cur))
			if k < 8 {
				lines, cur = append(lines, cur), indent
				continue
			}
			r := []rune(word)
			cur += string(r[:k])
			word = string(r[k:])
			lines, cur = append(lines, cur), indent
		}
		if cur != "" && cur != indent && len([]rune(cur))+1+len([]rune(word)) > w {
			lines, cur = append(lines, cur), indent
		}
		if cur != "" && cur != indent {
			cur += " "
		}
		cur += word
	}
	return append(lines, cur)
}

func sftDur(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

var sftTag = map[sftStatus]string{sftOK: "[ok]", sftFail: "[x] ", sftWarn: "[!] ", sftSkip: "[-] "}

func sftLine(r sftResult) string {
	head := fmt.Sprintf("%s %-22s %6s ", sftTag[r.status], sftFit(r.name, 22), sftDur(r.dur))
	return head + sftFit(r.detail, sftWidth-len([]rune(head)))
}

func sftCount(rs []sftResult) (n [4]int) {
	for _, r := range rs {
		n[r.status]++
	}
	return n
}

func sftSummary(rs []sftResult) string {
	n := sftCount(rs)
	var b strings.Builder
	fmt.Fprintf(&b, "Summary: %d checks: %d ok, %d failed, %d warnings, %d skipped\n", len(rs), n[sftOK], n[sftFail], n[sftWarn], n[sftSkip])
	for _, sec := range []struct {
		st    sftStatus
		title string
	}{{sftFail, "Failed"}, {sftWarn, "Warnings"}} {
		first := true
		for _, r := range rs {
			if r.status != sec.st {
				continue
			}
			if first {
				b.WriteString("\n" + sec.title + ":\n")
				first = false
			}
			for _, l := range sftWrap("- "+r.name+": "+r.detail, "    ", sftWidth) {
				b.WriteString(l + "\n")
			}
			if r.hint != "" {
				for _, l := range sftWrap("hint: "+r.hint, "    ", sftWidth) {
					b.WriteString("  " + l + "\n")
				}
			}
		}
	}
	return b.String()
}

func sftBanner() string { return "RemoTool self-test v" + strings.TrimPrefix(version, "v") }

func sftHeader() []string {
	exe, _ := os.Executable()
	return []string{
		sftBanner(),
		"Time:    " + time.Now().Format("2006-01-02 15:04:05 -07:00"),
		"Runtime: " + runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH,
		"Exe:     " + sftFit(exe, sftWidth-9),
	}
}

func sftReport(rs []sftResult) string {
	var b strings.Builder
	b.WriteString(strings.Join(sftHeader(), "\n") + "\n\n")
	for _, r := range rs {
		b.WriteString(sftLine(r) + "\n")
	}
	b.WriteString("\n" + sftSummary(rs))
	return b.String()
}

func sftExit(rs []sftResult) int { return min(sftCount(rs)[sftFail], 255) }

func selftestReport() string { return sftReport(sftRun(sftChecks(false), nil)) }

func sftChecks(full bool) []sftCheck {
	var all []sftCheck
	all = append(all, sftPlatformChecks()...)
	all = append(all, sftCommonChecks()...)
	var out []sftCheck
	for _, c := range all {
		if full || !c.full {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b sftCheck) int { return sftGroup(a.name) - sftGroup(b.name) })
	return out
}

var sftGroups = []string{"System", "Desktop", "Programs & services", "Autostart", "Network", "Telegram"}

func sftGroup(name string) int {
	for i, names := range []string{
		"windows version|data folder writable|devices (SetupAPI)|event log (24 h)",
		"screenshot|window list|foreground title|clipboard read|volume (Core Audio)|SendInput present",
		"processes|services|powershell|winget",
		"startup entries|registry Run key|task scheduler XML|startup copy",
		"tcp table",
		"bot token (getMe)|mtproto dc2",
	} {
		if slices.Contains(strings.Split(names, "|"), name) {
			return i
		}
	}
	switch {
	case strings.HasPrefix(name, "dns "), strings.HasPrefix(name, "tcp "), strings.HasPrefix(name, "https "):
		return 4
	}
	return 0
}

func (u *cliUI) sftRow(r sftResult) string {
	spec := map[sftStatus][3]string{sftOK: {"green", "[ok]", "✔"}, sftFail: {"red", "[x] ", "✖"}, sftWarn: {"yellow", "[!] ", "⚠"}, sftSkip: {"dim", "[-] ", "–"}}[r.status]
	gl := u.g(spec[1], spec[2])
	name := sftFit(r.name, 24)
	dots := u.c("dim", strings.Repeat(".", 28-cliWidth(name)-1))
	dw := sftWidth - 1 - cliWidth(gl) - 1 - 28 - 1 - 7
	det := sftFit(r.detail, dw)
	role := map[sftStatus]string{sftFail: "red", sftWarn: "yellow", sftSkip: "dim"}[r.status]
	return fmt.Sprintf("%s %s %s %s%s %s", u.c(spec[0], gl), name, dots, u.c(role, det), strings.Repeat(" ", dw-cliWidth(det)), u.c("dim", fmt.Sprintf("%6s", sftDur(r.dur))))
}

func (u *cliUI) sftShow(rs []sftResult) {
	n := sftCount(rs)
	role := "green"
	if n[sftFail] > 0 {
		role = "red"
	} else if n[sftWarn] > 0 {
		role = "yellow"
	}
	cnt := func(st sftStatus, color, tag, uni, word string) string {
		s := fmt.Sprintf("%s %d %s", u.g(tag, uni), n[st], word)
		if n[st] == 0 {
			return u.c("dim", s)
		}
		return u.c(color, s)
	}
	u.box("Summary", role, []string{
		fmt.Sprintf("%d checks", len(rs)),
		cnt(sftOK, "green", "[ok]", "✔", "ok") + "   " + cnt(sftFail, "red", "[x]", "✖", "failed") + "   " + cnt(sftWarn, "yellow", "[!]", "⚠", "warnings") + "   " + cnt(sftSkip, "dim", "[-]", "–", "skipped"),
	})
	for _, sec := range []struct {
		st          sftStatus
		title, role string
	}{{sftFail, "Failed", "red"}, {sftWarn, "Warnings", "yellow"}} {
		var ls []string
		for _, r := range rs {
			if r.status != sec.st {
				continue
			}
			ls = append(ls, u.g("- ", "• ")+r.name+": "+r.detail)
			if r.hint != "" {
				for _, l := range sftWrap("hint: "+r.hint, "  ", cliInner-2) {
					ls = append(ls, "~  "+l)
				}
			}
		}
		if ls != nil {
			u.panel(sec.title, sec.role, ls...)
		}
	}
}

func runSelftest() int {
	quiet := startedWith("--quiet")
	var u *cliUI
	var in io.Reader = strings.NewReader("")
	if quiet {
		u = newCliUI(in, io.Discard, cliCaps{})
	} else {
		cin, out, done := setupConsole()
		defer done()
		in = cin
		u = newCliUI(in, out, cliDetect(out))
	}
	defer u.guard()()
	u.banner(u.c("bold", "Self-test"))
	exe, _ := os.Executable()
	u.card("This PC", "dim", [][2]string{{"Windows", sftOSInfo()}, {"Runtime", runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH}, {"Exe", exe}, {"Data folder", dataDir()}})
	grp, stop := -1, func() {}
	rs := sftRunHook(sftChecks(true), func(c sftCheck) {
		if g := sftGroup(c.name); g != grp {
			grp = g
			u.group(sftGroups[g])
		}
		stop = u.spin(func() string { return c.name + u.c("dim", " ...") }, false)
	}, func(r sftResult) {
		stop()
		u.p("%s", u.sftRow(r))
	})
	u.sftShow(rs)
	save := quiet
	if !quiet {
		save, _ = u.yn("Save report?", false)
	}
	if save {
		if p, err := sftSave(sftReport(rs)); err != nil {
			u.bad("Could not save the report: " + err.Error())
		} else {
			u.ok("Report saved")
			for _, l := range sftWrap(p, "", sftWidth-2) {
				u.hint(l)
			}
			u.hint("Send this file to the developer.")
		}
	}
	if !quiet {
		u.sep()
		u.ask("Press Enter to close", false)
	}
	return sftExit(rs)
}

func sftSave(text string) (string, error) {
	var err error
	for _, d := range []string{exeDir(), dataDir()} {
		p := filepath.Join(d, sftReportName)
		if err = os.WriteFile(p, []byte(text), 0o600); err == nil {
			return p, nil
		}
	}
	return "", err
}

const sftHost = "api.telegram.org"

func sftCommonChecks() []sftCheck {
	return []sftCheck{
		{name: "data folder writable", hint: "settings and history cannot be saved; check folder permissions or antivirus", fn: sftDataDir},
		{name: "dns " + sftHost, hint: "no DNS: check internet, VPN, DNS server or firewall", fn: func() (sftStatus, string) {
			t0 := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			ips, err := net.DefaultResolver.LookupHost(ctx, sftHost)
			if err != nil {
				return sftf(sftFail, "%v", err)
			}
			return sftf(sftOK, "%d addr, first %s, %s", len(ips), ips[0], sftDur(time.Since(t0)))
		}},
		{name: "tcp " + sftHost + ":443", hint: "Telegram is blocked or unreachable: check firewall, proxy or VPN", fn: func() (sftStatus, string) {
			t0 := time.Now()
			c, err := net.DialTimeout("tcp", sftHost+":443", 10*time.Second)
			if err != nil {
				return sftf(sftFail, "%v", err)
			}
			c.Close()
			return sftf(sftOK, "connected in %s", sftDur(time.Since(t0)))
		}},
		{name: "https " + sftHost, hint: "TLS or proxy problem: check system clock, antivirus HTTPS scanning, proxy", fn: sftHTTPS},
		{name: "bot token (getMe)", hint: "token revoked or wrong: set up a fresh RemoTool.exe with the new token", fn: sftBot},
		{name: "mtproto dc2", hint: "large-file mode will not work; check api_id/api_hash and that UDP/TCP 443 to Telegram DCs is open", timeout: 40 * time.Second, full: true, fn: sftMT},
	}
}

func sftDataDir() (sftStatus, string) {
	d := dataDir()
	p := filepath.Join(d, fmt.Sprintf(".selftest-%d", os.Getpid()))
	defer os.Remove(p + ".tmp")
	defer os.Remove(p)
	want := []byte("remotool selftest")
	if err := atomicWrite(p, want, 0o600); err != nil {
		return sftf(sftFail, "%s: %v", d, err)
	}
	if got, err := os.ReadFile(p); err != nil || string(got) != string(want) {
		return sftf(sftFail, "%s: read-back mismatch (%v)", d, err)
	}
	return sftf(sftOK, "%s", d)
}

func sftHTTPS() (sftStatus, string) {
	t0 := time.Now()
	resp, err := (&http.Client{Timeout: 12 * time.Second}).Get("https://" + sftHost)
	if err != nil {
		return sftf(sftFail, "%s", scrub(err.Error()))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	tls := ""
	if resp.TLS != nil {
		tls = " TLS " + map[uint16]string{0x0303: "1.2", 0x0304: "1.3"}[resp.TLS.Version]
	}
	st := sftOK
	if resp.StatusCode != 200 && resp.StatusCode != 404 {
		st = sftWarn
	}
	return sftf(st, "HTTP %d%s, %d bytes, %s", resp.StatusCode, tls, len(b), sftDur(time.Since(t0)))
}

func sftBot() (sftStatus, string) {
	if token == "" {
		return sftf(sftSkip, "no bot token configured")
	}
	t0 := time.Now()
	resp, err := (&http.Client{Timeout: 12 * time.Second}).Get(apiBase + token + "/getMe")
	if err != nil {
		return sftf(sftFail, "%s", scrub(err.Error()))
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Result      struct {
			Username string `json:"username"`
		} `json:"result"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if json.Unmarshal(b, &r) != nil || !r.OK {
		return sftf(sftFail, "HTTP %d %s", resp.StatusCode, scrub(r.Description))
	}
	return sftf(sftOK, "@%s, %s", r.Result.Username, sftDur(time.Since(t0)))
}

func sftMT() (sftStatus, string) {
	if !mtReady() {
		return sftf(sftSkip, "no api_id/api_hash configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	t0 := time.Now()
	off, err := sftMTPing(ctx)
	if err != nil {
		return sftf(sftFail, "%v", err)
	}
	return sftf(sftOK, "DH handshake + ping ok, clock offset %ds, %s", off, sftDur(time.Since(t0)))
}

func sftMTPing(ctx context.Context) (int64, error) {
	tr, err := mtDial(ctx, mtDCAddrs[2][0]+":443")
	if err != nil {
		return 0, err
	}
	clk := &mtClock{}
	res, err := mtHandshake(tr, clk, 2)
	if err != nil {
		return 0, fmt.Errorf("handshake: %w", err)
	}
	c := mtNewConn(2, tr, clk, res.key[:], res.salt, nil)
	defer c.close(errMTConnClosed)
	if err := c.ping(ctx); err != nil {
		return 0, fmt.Errorf("ping: %w", err)
	}
	return int64(clk.offset()), nil
}

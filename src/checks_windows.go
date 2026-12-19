//go:build windows

package main

import (
	"fmt"
	"strings"
	"time"
)

func ckShellArgs(shell, code string) []string {
	if shell == "ps" {
		return []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", code}
	}
	return []string{"cmd.exe", "/C", code}
}

func ckPingArgs(host string, timeout time.Duration) []string {
	return []string{"ping.exe", "-n", "1", "-w", fmt.Sprint(timeout.Milliseconds()), host}
}

func ckEvlQuery(c Check) (int, string, error) {
	if strings.ContainsAny(c.Src, `'"`) || strings.ContainsAny(c.Ch, `'"/\*`) {
		return 0, "", fmt.Errorf("invalid characters in the source")
	}
	cond := fmt.Sprintf("Level>=1 and Level<=%d", max(min(c.Lvl, 3), 1))
	if c.Num > 0 {
		cond += fmt.Sprintf(" and EventID=%d", c.Num)
	}
	if c.Src != "" {
		cond += fmt.Sprintf(" and Provider[@Name='%s']", c.Src)
	}
	ms := int64(max(c.Win, 1)) * 60000
	q := fmt.Sprintf("*[System[(%s) and TimeCreated[timediff(@SystemTime) <= %d]]]", cond, ms)
	es, err := evlQuery(c.Ch, q, 1000)
	if err != nil {
		return 0, "", err
	}
	n, sample := 0, ""
	for _, e := range es {
		if c.Text != "" && !strings.Contains(strings.ToLower(e.Detail+" "+evlMessage(e)), strings.ToLower(c.Text)) {
			continue
		}
		if n == 0 {
			sample = fmt.Sprintf("%s, ID %d", e.Source, e.ID)
		}
		n++
	}
	return n, sample, nil
}

package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type mxCoreTimes struct{ Idle, Kernel, User uint64 }

func mxCoreBusy(prev, cur mxCoreTimes) (float64, bool) {
	if cur.Kernel < prev.Kernel || cur.User < prev.User || cur.Idle < prev.Idle {
		return 0, false
	}
	total := (cur.Kernel - prev.Kernel) + (cur.User - prev.User)
	idle := cur.Idle - prev.Idle
	if total == 0 || idle > total {
		return 0, false
	}
	return float64(total-idle) / float64(total) * 100, true
}

func hlBatteryWear(design, full uint32) (float64, bool) {
	if design == 0 || full == 0 {
		return 0, false
	}
	w := (1 - float64(full)/float64(design)) * 100
	if w < 0 {
		w = 0
	}
	return w, true
}

type hlEvent struct {
	ID int
	At time.Time
}

func hlParseEvent(x string) (hlEvent, error) {
	_, rest, ok := strings.Cut(x, "<EventID")
	if !ok {
		return hlEvent{}, errors.New("no EventID")
	}
	_, rest, _ = strings.Cut(rest, ">")
	num, _, _ := strings.Cut(rest, "<")
	id, err := strconv.Atoi(strings.TrimSpace(num))
	if err != nil {
		return hlEvent{}, err
	}
	_, rest, ok = strings.Cut(x, "SystemTime=")
	if !ok || rest == "" {
		return hlEvent{}, errors.New("no SystemTime")
	}
	q := rest[:1]
	val, _, _ := strings.Cut(rest[1:], q)
	t, err := time.Parse(time.RFC3339Nano, val)
	return hlEvent{id, t}, err
}

const (
	hlOK = iota
	hlWarn
	hlBad
	hlNoData
)

type hlItem struct {
	Status      int
	Title, Text string
}

func hlRender(items []hlItem) string {
	marks := [...]string{"ok", "⚠ ", "✖ ", "--"}
	var b strings.Builder
	for _, it := range items {
		text := it.Text
		if it.Status == hlNoData && text == "" {
			text = "no data"
		}
		fmt.Fprintf(&b, "%s %s: %s\n", marks[it.Status], it.Title, text)
	}
	return strings.TrimRight(b.String(), "\n")
}

func hlCrashItem(evs []hlEvent) hlItem {
	it := hlItem{Title: "Crashes in 30 days"}
	if len(evs) == 0 {
		it.Text = "none"
		return it
	}
	var n41, n6008, n1001 int
	var dates []string
	for i, e := range evs {
		switch e.ID {
		case 41:
			n41++
		case 6008:
			n6008++
		case 1001:
			n1001++
		}
		if i < 5 {
			dates = append(dates, e.At.Local().Format("02.01 15:04"))
		}
	}
	it.Status = hlWarn
	if len(evs) >= 3 {
		it.Status = hlBad
	}
	it.Text = fmt.Sprintf("Kernel-Power(41)=%d, unexpected shutdown(6008)=%d, BugCheck(1001)=%d; latest: %s",
		n41, n6008, n1001, strings.Join(dates, ", "))
	return it
}

func hlUptime(d time.Duration) string {
	d = d.Round(time.Minute)
	return fmt.Sprintf("%dd %02dh %02dm", int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60)
}

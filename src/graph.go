package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var graphSpans = []struct {
	Label string
	D     time.Duration
}{{"1h", time.Hour}, {"24h", 24 * time.Hour}, {"7d", 7 * 24 * time.Hour}, {"30d", 30 * 24 * time.Hour}}

var graphNames = map[string]string{
	"cpu": "CPU", "mem.used%": "Memory", "disk.used%": "Disk", "net.rx": "Network ↓", "net.tx": "Network ↑",
	"gpu.util": "GPU", "battery": "Battery", "cpu.mhz": "CPU frequency", "disk.io.read": "Disk read",
	"disk.io.write": "Disk write",
}

func graphName(k string) string {
	if n, ok := graphNames[k]; ok {
		return n
	}
	if strings.HasPrefix(k, "disk.") && strings.HasSuffix(k, ".used%") {
		return "Disk " + strings.TrimSuffix(strings.TrimPrefix(k, "disk."), ".used%") + ":"
	}
	return k
}

func graphUnit(k string) string {
	switch {
	case strings.HasSuffix(k, "%") || k == "cpu" || k == "gpu.util" || k == "battery":
		return "%"
	case strings.HasPrefix(k, "net.") || strings.HasPrefix(k, "disk.io."):
		return "B/s"
	case k == "cpu.mhz":
		return "MHz"
	}
	return ""
}

func parseSpan(s string) time.Duration {
	for _, sp := range graphSpans {
		if s == sp.Label {
			return sp.D
		}
	}
	if d, err := parseHumanDuration(s); err == nil && d > 0 {
		return min(d, 30*24*time.Hour)
	}
	return 24 * time.Hour
}

func graphCmd(chatID int64, a string) {
	f := strings.Fields(a)
	if len(f) == 0 {
		resetPanel(chatID)
		showPanel(chatID, "graph")
		return
	}
	span := 24 * time.Hour
	if len(f) > 1 {
		span = parseSpan(f[1])
	}
	key := f[0]
	safeGo(func() { sendGraph(chatID, key, span) })
}

func sendGraph(chatID int64, key string, span time.Duration) {
	pts := histSeries(key, span)
	png, err := renderChart(fmt.Sprintf("%s  %s", key, shortSpan(span)), pts, graphUnit(key))
	if err != nil {
		post(chatID, "📈 "+esc(graphName(key))+": "+esc(err.Error())+": history accumulates from the moment of startup", "")
		return
	}
	p := filepath.Join(filesDir, "graph-"+strings.NewReplacer("%", "", "*", "", ".", "_").Replace(key)+".png")
	if err := os.WriteFile(p, png, 0o600); err != nil {
		post(chatID, "error: "+esc(err.Error()), "")
		return
	}
	sendFile("sendPhoto", "photo", chatID, p, esc(graphName(key)+", "+shortSpan(span)))
	os.Remove(p)
}

func shortSpan(d time.Duration) string {
	if d >= 24*time.Hour {
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	if d >= time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

func graphScreen() (string, kbRows) {
	keys := histKeys()
	if len(keys) == 0 {
		return "📈 <b>Charts</b>\n\n<i>history is still accumulating: check back a bit later</i>", kbRows{nav("graph")}
	}
	var b strings.Builder
	b.WriteString("📈 <b>Charts</b>: the last 5 minutes:\n<pre>")
	var rows kbRows
	for _, k := range keys {
		var vals []float64
		for _, p := range histSeries(k, 5*time.Minute) {
			vals = append(vals, float64(p.Avg))
		}
		if len(vals) > 1 {
			fmt.Fprintf(&b, "%-12s %s\n", trunc(graphName(k), 12), sparkline(vals, 19))
		}
		row := []map[string]string{btn(trunc(graphName(k), 14), "p:noop")}
		for _, sp := range graphSpans[:3] {
			if data := "a:graph:" + k + ":" + sp.Label; len(data) <= 64 {
				row = append(row, btn(sp.Label, data))
			}
		}
		rows = append(rows, row)
		if len(rows) >= 10 {
			break
		}
	}
	b.WriteString("</pre>Tap a period to get a chart. Command: <code>/graph cpu 7d</code>")
	return b.String(), append(rows, nav("graph"))
}

func sparkFor(key string) string {
	var vals []float64
	for _, p := range histSeries(key, 5*time.Minute) {
		vals = append(vals, float64(p.Avg))
	}
	if len(vals) < 3 {
		return ""
	}
	return sparkline(vals, 12)
}

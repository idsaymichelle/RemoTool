package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type evEntry struct {
	T      time.Time
	Source string
	Chan   string
	Detail string
	ID     int
	Level  int
	Rec    int64
}

func evData(x string) []string {
	_, rest, ok := strings.Cut(x, "<EventData")
	if !ok {
		return nil
	}
	rest, _, _ = strings.Cut(rest, "</EventData>")
	var out []string
	for {
		i := strings.Index(rest, "<Data")
		if i < 0 {
			break
		}
		rest = rest[i+5:]
		gt := strings.IndexByte(rest, '>')
		if gt < 0 {
			break
		}
		if gt > 0 && rest[gt-1] == '/' {
			rest = rest[gt+1:]
			continue
		}
		rest = rest[gt+1:]
		end := strings.Index(rest, "</Data>")
		if end < 0 {
			break
		}
		if v := strings.TrimSpace(evUnescape.Replace(rest[:end])); v != "" {
			out = append(out, v)
		}
		rest = rest[end+7:]
	}
	return out
}

func evParse(x string) (evEntry, bool) {
	ev, err := hlParseEvent(x)
	if err != nil {
		return evEntry{}, false
	}
	lvl, _ := strconv.Atoi(syText(x, "Level"))
	rec, _ := strconv.ParseInt(syText(x, "EventRecordID"), 10, 64)
	e := evEntry{T: ev.At, ID: ev.ID, Level: lvl, Rec: rec,
		Source: evUnescape.Replace(syAttr(x, "Provider", "Name")), Chan: syText(x, "Channel"),
		Detail: trunc(strings.Join(evData(x), "; "), 400)}
	if e.Source == "" {
		e.Source = "(no name)"
	}
	return e, true
}

type evGroup struct {
	Source string
	N      int
	Crit   int
	Last   time.Time
	Items  []int
}

func evSince(es []evEntry, since time.Time) []evEntry {
	var r []evEntry
	for _, e := range es {
		if !e.T.Before(since) {
			r = append(r, e)
		}
	}
	return r
}

func evGroupBySource(es []evEntry) []evGroup {
	idx := map[string]int{}
	var gs []evGroup
	for i, e := range es {
		gi, ok := idx[e.Source]
		if !ok {
			gi = len(gs)
			idx[e.Source] = gi
			gs = append(gs, evGroup{Source: e.Source})
		}
		g := &gs[gi]
		g.N++
		if e.Level == 1 {
			g.Crit++
		}
		if e.T.After(g.Last) {
			g.Last = e.T
		}
		g.Items = append(g.Items, i)
	}
	for i := range gs {
		it := gs[i].Items
		sort.SliceStable(it, func(a, b int) bool { return es[it[a]].T.After(es[it[b]].T) })
	}
	sort.SliceStable(gs, func(i, j int) bool {
		if gs[i].N != gs[j].N {
			return gs[i].N > gs[j].N
		}
		if !gs[i].Last.Equal(gs[j].Last) {
			return gs[i].Last.After(gs[j].Last)
		}
		return gs[i].Source < gs[j].Source
	})
	return gs
}

type evlData struct {
	Es  []evEntry
	Err string
}

var evlMsgs = struct {
	sync.Mutex
	m    map[string]string
	busy map[string]bool
}{m: map[string]string{}, busy: map[string]bool{}}

func evlMsgGet(e evEntry) (string, bool) {
	key := e.Chan + "/" + strconv.FormatInt(e.Rec, 10)
	evlMsgs.Lock()
	defer evlMsgs.Unlock()
	if v, ok := evlMsgs.m[key]; ok {
		return v, true
	}
	if !evlMsgs.busy[key] {
		evlMsgs.busy[key] = true
		safeGo(func() {
			var msg string
			defer func() {
				evlMsgs.Lock()
				if len(evlMsgs.m) > 200 {
					evlMsgs.m = map[string]string{}
				}
				evlMsgs.m[key] = msg
				delete(evlMsgs.busy, key)
				evlMsgs.Unlock()
				syRefresh("lg")
			}()
			msg = strings.TrimSpace(evlMessageFn(e))
		})
	}
	return "", false
}

var (
	evlFetchFn   = evlFetch
	evlMessageFn = evlMessage
	evlC         syCache[evlData]
)

func evlLoad() evlData {
	es, err := evlFetchFn(7)
	if err != nil {
		return evlData{Err: err.Error()}
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].T.After(es[j].T) })
	return evlData{Es: es}
}

func evlRange(k string) (time.Duration, string) {
	if k == "w" {
		return 7 * 24 * time.Hour, "7 days"
	}
	return 24 * time.Hour, "24 hours"
}

func evlMark(level int) string {
	if level == 1 {
		return "🔴"
	}
	return "🟠"
}

const evlIntro = "📜 <b>Event log</b>\n\nWindows errors and critical events from the System and Application logs, grouped by source.\n\n<b>How to use it</b>\n• tap a source to see its events\n• tap an event to see its details\n\n"

func evlScreen(sub, rest string) (string, kbRows) {
	f := strings.Split(rest, ":")
	key := "d"
	if len(f) > 0 && f[0] == "w" {
		key = "w"
	}
	at := func(i int) int {
		if i < len(f) {
			n, _ := strconv.Atoi(f[i])
			return n
		}
		return 0
	}
	d, ok := evlC.get("lg", time.Minute, evlLoad)
	span, spanName := evlRange(key)
	nvKey := "sy:" + sub + ":" + rest
	if !ok {
		return evlIntro + "<i>Reading the Windows event log...</i>", kbRows{nav(nvKey)}
	}
	if d.Err != "" {
		return evlIntro + "❌ Could not read the log: " + esc(trunc(d.Err, 200)), kbRows{nav(nvKey)}
	}
	es := evSince(d.Es, time.Now().Add(-span))
	gs := evGroupBySource(es)
	switch sub {
	case "lgs", "lge":
		gi := at(1)
		if gi < 0 || gi >= len(gs) || len(f) < 3 || dmHash(gs[gi].Source) != f[2] {
			return "The event list has changed. Open the source again.", kbRows{nav("sy:lg:" + key + ":0")}
		}
		if sub == "lge" {
			return evlCard(es, gs[gi], key, gi, at(3))
		}
		return evlSource(es, gs[gi], key, gi, at(3))
	}
	return evlSources(es, gs, key, spanName, at(1))
}

func evlRangeRow(key string) []map[string]string {
	l := map[string]string{"d": "24 hours", "w": "7 days"}
	var r []map[string]string
	for _, k := range []string{"d", "w"} {
		t := l[k]
		if k == key {
			t = "• " + t
		}
		r = append(r, btn(t, "p:sy:lg:"+k+":0"))
	}
	return r
}

func evlSources(es []evEntry, gs []evGroup, key, spanName string, page int) (string, kbRows) {
	crit := 0
	for _, e := range es {
		if e.Level == 1 {
			crit++
		}
	}
	text := evlIntro + fmt.Sprintf("Last %s: <b>%d</b> events from %d sources, %d critical.", spanName, len(es), len(gs), crit)
	rows := kbRows{evlRangeRow(key)}
	if len(gs) == 0 {
		return text + "\n\nNo errors ✅", append(rows, nav("sy:lg:"+key+":0"))
	}
	from, to, pages, pg := dmPage(len(gs), page)
	text += fmt.Sprintf("\nPage %d of %d.", pg+1, pages)
	for gi := from; gi < to; gi++ {
		g := gs[gi]
		mark := "🟠"
		if g.Crit > 0 {
			mark = "🔴"
		}
		rows = append(rows, []map[string]string{btn(fmt.Sprintf("%s %s ×%d", mark, trunc(gs[gi].Source, 22), g.N),
			fmt.Sprintf("p:sy:lgs:%s:%d:%s:0", key, gi, dmHash(g.Source)))})
	}
	if pr := pagerRow("p:sy:lg:"+key, pg, pages); pr != nil {
		rows = append(rows, pr)
	}
	return text, append(rows, nav(fmt.Sprintf("sy:lg:%s:%d", key, pg)))
}

func evlSource(es []evEntry, g evGroup, key string, gi, page int) (string, kbRows) {
	text := fmt.Sprintf("📜 <b>%s</b>\n\nEvents: %d, latest %s.", esc(trunc(g.Source, 60)), g.N, g.Last.Local().Format("02.01 15:04"))
	from, to, pages, pg := dmPage(len(g.Items), page)
	var rows kbRows
	for k := from; k < to; k++ {
		e := es[g.Items[k]]
		rows = append(rows, []map[string]string{btn(fmt.Sprintf("%s %s, ID %d", evlMark(e.Level), e.T.Local().Format("02.01 15:04"), e.ID),
			fmt.Sprintf("p:sy:lge:%s:%d:%s:%d", key, gi, dmHash(g.Source), k))})
	}
	if pr := pagerRow(fmt.Sprintf("p:sy:lgs:%s:%d:%s", key, gi, dmHash(g.Source)), pg, pages); pr != nil {
		rows = append(rows, pr)
	}
	return text, append(rows, nav(fmt.Sprintf("sy:lgs:%s:%d:%s:%d", key, gi, dmHash(g.Source), pg)))
}

func evlCard(es []evEntry, g evGroup, key string, gi, k int) (string, kbRows) {
	nv := nav(fmt.Sprintf("sy:lge:%s:%d:%s:%d", key, gi, dmHash(g.Source), k))
	if k < 0 || k >= len(g.Items) {
		return "Event not found.", kbRows{nv}
	}
	e := es[g.Items[k]]
	lvl := "error"
	if e.Level == 1 {
		lvl = "critical"
	}
	msg, _ := evlMsgGet(e)
	if msg == "" {
		msg = e.Detail
	}
	if msg == "" {
		msg = "Event text is not available."
	}
	text := fmt.Sprintf("%s <b>%s</b>\nID %d, %s\n🕒 %s, log %s\n\n<pre>%s</pre>",
		evlMark(e.Level), esc(trunc(e.Source, 60)), e.ID, lvl, e.T.Local().Format("02.01.2006 15:04:05"), esc(e.Chan), esc(trunc(msg, 1500)))
	return text, kbRows{nv}
}

var evUnescape = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&")

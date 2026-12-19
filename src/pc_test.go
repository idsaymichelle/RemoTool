package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func pcTestReg() pcReg {
	return pcReg{Active: "aaa111", Offset: 42, PCs: []pcEntry{
		{ID: "aaa111", Name: "Home <1> & co", Seen: 1000, Ver: "v1"},
		{ID: "bbb222", Name: "Work", Seen: 990},
	}}
}

func TestPcRegRoundTrip(t *testing.T) {
	r := pcTestReg()
	txt := pcEncode(r)
	if !strings.HasPrefix(txt, pcHeader+"Home &lt;1&gt; &amp; co\n") || !strings.HasSuffix(txt, "</tg-spoiler>") {
		t.Fatal(txt)
	}
	body := strings.TrimSuffix(strings.SplitN(txt, "<tg-spoiler>", 2)[1], "</tg-spoiler>")
	if strings.ContainsAny(body, "<>") {
		t.Fatal("unescaped:", body)
	}
	plain := pcHeader + "Home <1> & co\nPCs in this bot: Home <1> & co ✅, Work\n\n" + pcNote + "\n" + htmlUnescape(body)
	got, ok := pcDecode(plain)
	if !ok || got.Active != r.Active || got.Offset != 42 || len(got.PCs) != 2 || got.PCs[0].Name != "Home <1> & co" {
		t.Fatalf("%v %+v", ok, got)
	}
	for _, bad := range []string{"", "hello", "🖥 RemoTool\n{", "🖥 RemoTool\n{}"} {
		if _, ok := pcDecode(bad); ok {
			t.Fatal("accepted", bad)
		}
	}
	if _, ok := pcDecode(pcHeader + "\n" + `{"a":"","o":0,"p":null}`); !ok {
		t.Fatal("an empty registry must be recognised")
	}
}

func htmlUnescape(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&", "&quot;", `"`, "&#34;", `"`, "&#39;", "'").Replace(s)
}

func TestPcFit(t *testing.T) {
	now := int64(100 * 24 * 3600)
	r := pcReg{Active: "a", PCs: []pcEntry{{ID: "a", Name: "A", Seen: now}, {ID: "old", Name: "Old", Seen: now - pcForget - 1}, {ID: "new", Name: "N", Seen: now - 5}}}
	pcFit(&r, "a", now)
	if len(r.PCs) != 2 || r.find("old") != nil {
		t.Fatal(r.PCs)
	}
	for i := 0; i < 200; i++ {
		r.PCs = append(r.PCs, pcEntry{ID: "x" + i64(int64(i)), Name: strings.Repeat("я", 24), Seen: now - int64(i)})
	}
	pcFit(&r, "a", now)
	if n := pcVisibleLen(pcEncode(r)); n > pcMaxText || r.find("a") == nil {
		t.Fatal(n)
	}
}

func TestPcTakeover(t *testing.T) {
	now := int64(10000)
	mk := func(seenA int64) pcReg {
		return pcReg{Active: "a", PCs: []pcEntry{{ID: "a", Seen: seenA}, {ID: "b", Seen: now - 10}, {ID: "c", Seen: now - 20}, {ID: "d", Seen: now - 500}}}
	}
	if ok, _ := pcTakeover(mk(now-30), "b", now); ok {
		t.Fatal("active is fresh")
	}
	if ok, _ := pcTakeover(mk(now-30), "a", now); ok {
		t.Fatal("self is active")
	}
	for self, want := range map[string]time.Duration{"b": 0, "c": 5 * time.Second} {
		if ok, w := pcTakeover(mk(now-91), self, now); !ok || w != want {
			t.Fatalf("%s: %v %v", self, ok, w)
		}
	}
	if _, w := pcTakeover(mk(now-91), "z", now); w != 10*time.Second {
		t.Fatal(w)
	}
	if ok, _ := pcTakeover(pcReg{PCs: []pcEntry{{ID: "b", Seen: now}}}, "b", now); !ok {
		t.Fatal("no active at all must be taken over")
	}
}

func TestPcNoteDiff(t *testing.T) {
	now := int64(10000)
	r := pcReg{PCs: []pcEntry{{ID: "me", Seen: now}, {ID: "b", Name: "B<", Seen: now - 10}}}
	msgs, st := pcNoteDiff(nil, r, "me", now)
	if len(msgs) != 0 || !st["b"] {
		t.Fatal(msgs, st)
	}
	r.PCs[1].Seen = now - 120
	if msgs, st = pcNoteDiff(st, r, "me", now); len(msgs) != 0 || !st["b"] {
		t.Fatal(msgs)
	}
	r.PCs[1].Seen = now - 200
	if msgs, st = pcNoteDiff(st, r, "me", now); len(msgs) != 1 || !strings.HasPrefix(msgs[0], "⚪ <b>B&lt;</b> is offline") {
		t.Fatal(msgs)
	}
	if msgs, st = pcNoteDiff(st, r, "me", now); len(msgs) != 0 {
		t.Fatal("repeat", msgs)
	}
	r.PCs[1].Seen = now - 5
	if msgs, _ = pcNoteDiff(st, r, "me", now); len(msgs) != 1 || msgs[0] != "🟢 <b>B&lt;</b> is online." {
		t.Fatal(msgs)
	}
}

func pcSetTest(t *testing.T, self string, pcs ...string) {
	pcMu.Lock()
	oldSelf, oldMem, oldHave := pcSelf, pcMem, pcHave
	t.Cleanup(func() { pcMu.Lock(); pcSelf, pcMem, pcHave = oldSelf, oldMem, oldHave; pcMu.Unlock() })
	pcSelf = pcLocal{ID: self, Name: "Я"}
	pcMem = pcReg{Active: self}
	for _, id := range pcs {
		pcMem.PCs = append(pcMem.PCs, pcEntry{ID: id, Name: "PC-" + id, Seen: time.Now().Unix()})
	}
	pcHave = len(pcs) > 0
	pcMu.Unlock()
}

func TestPcTag(t *testing.T) {
	pcSetTest(t, "abcdef", "abcdef")
	if pcTag("x:1") != "x:1" {
		t.Fatal("1 PC must be untouched")
	}
	pcSetTest(t, "abcdef", "abcdef", "123456")
	if got := pcTag("x:1"); got != "@abcdef:x:1" {
		t.Fatal(got)
	}
	long := strings.Repeat("a", 61)
	if pcTag(long) != long {
		t.Fatal("too long must stay untagged")
	}
	if got := pcTag(strings.Repeat("a", 56)); len(got) != 64 || !strings.HasPrefix(got, "@abcdef:") {
		t.Fatal(len(got), got)
	}
	if got := pcTag(strings.Repeat("a", 59)); len(got) != 64 || !strings.HasPrefix(got, "@abc:") {
		t.Fatal(len(got), got)
	}
	if rest, foreign := pcCheckTag(1, 0, "@abcdef:x:1"); rest != "x:1" || foreign {
		t.Fatal(rest, foreign)
	}
	if rest, foreign := pcCheckTag(1, 0, "@abc:x:1"); rest != "x:1" || foreign {
		t.Fatal(rest, foreign)
	}
	if rest, foreign := pcCheckTag(1, 0, "plain:1"); rest != "plain:1" || foreign {
		t.Fatal(rest, foreign)
	}
}

func TestPcCheckTagForeign(t *testing.T) {
	panelDrain()
	var mu sync.Mutex
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		mu.Lock()
		sent = append(sent, r.Form.Get("text")+"|"+r.Form.Get("reply_markup"))
		mu.Unlock()
		w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer srv.Close()
	old := api
	api = srv.URL
	defer func() { api = old }()
	pcSetTest(t, "abcdef", "abcdef", "123456")
	handMu.Lock()
	rest, foreign := pcCheckTag(7, 0, "@123:x:1")
	handMu.Unlock()
	flushOutbox()
	mu.Lock()
	defer mu.Unlock()
	if !foreign || rest != "" || len(sent) != 1 {
		t.Fatalf("%v %q %d %q", foreign, rest, len(sent), sent)
	}
	if !strings.Contains(sent[0], "@abcdef:p:pcs") || !strings.Contains(sent[0], "My PCs") {
		t.Fatal(sent[0])
	}
}

func TestPcScreen(t *testing.T) {
	pcSetTest(t, "abcdef", "abcdef", "123456")
	oldA, oldU := authUser, users
	users, authUser = []int64{77}, 77
	t.Cleanup(func() { authUser, users = oldA, oldU })
	pcMu.Lock()
	pcMem.PCs = append(pcMem.PCs, pcEntry{ID: "dead00", Name: "Old", Seen: time.Now().Unix() - 7300})
	pcMu.Unlock()
	txt, rows := pcScreen("")
	for _, w := range []string{"<b>🖥 My PCs</b>\n", "Controlled now: <b>PC-abcdef</b>", "🟢 PC-123456 — online", "⚪ Old — offline, seen 2 h ago"} {
		if !strings.Contains(txt, w) {
			t.Fatal(w, "\n", txt)
		}
	}
	btns := func(rows kbRows) map[string]bool {
		data := map[string]bool{}
		for _, row := range rows {
			for _, b := range row {
				data[b["callback_data"]] = true
				if len(b["callback_data"]) > 64 || len([]rune(b["text"])) > 32 {
					t.Fatal("button too long", b)
				}
			}
		}
		return data
	}
	need := func(data map[string]bool, ds ...string) {
		t.Helper()
		for _, d := range ds {
			if !data[d] {
				t.Fatal("missing", d, data)
			}
		}
	}
	need(btns(rows), "p:pcs:c:abcdef", "p:pcs:c:123456", "p:pcs:c:dead00", "p:home")
	if a, b, c := strings.Index(txt, "PC-abcdef"), strings.Index(txt, "PC-123456"), strings.Index(txt, "Old"); !(a < b && b < c) {
		t.Fatal("order\n", txt)
	}
	_, rows = pcScreen("c:123456")
	need(btns(rows), "pc:sw:123456", "pc:rn:123456", "p:pcs:rm:123456", "p:pcs")
	_, rows = pcScreen("c:dead00")
	need(btns(rows), "pc:rn:dead00", "p:pcs:rm:dead00")
	txt, rows = pcScreen("rm:dead00")
	need(btns(rows), "pc:un:dead00", "pc:rm:dead00")
	if !strings.Contains(txt, "Forget only") {
		t.Fatal(txt)
	}
	_, rows = pcScreen("rm:123456")
	if d := btns(rows); !d["pc:un:123456"] || d["pc:rm:123456"] {
		t.Fatal(d)
	}
	_, rows = pcScreen("rm:abcdef")
	need(btns(rows), "a:uninst")
	authUser = 78
	if _, rows = pcScreen("c:dead00"); btns(rows)["p:pcs:rm:dead00"] {
		t.Fatal("operator sees Remove")
	}
	if res := pcButton(1, "un:dead00"); res != "Only the owner can remove PCs" {
		t.Fatal(res)
	}
}

func TestPcBeatSelfRemove(t *testing.T) {
	pcSetTest(t, "abcdef", "abcdef", "123456")
	t.Cleanup(func() { pcRemoveMe.Store(false) })
	r := pcReg{Active: "abcdef", Rm: []string{"abcdef", "gone00"}, PCs: []pcEntry{{ID: "abcdef", Name: "A"}, {ID: "123456", Name: "B"}}}
	fn, ok := pcBeat(time.Now().Unix())
	fn(&r)
	if !pcRemoveMe.Load() || r.find("abcdef") != nil || r.Active != "" || slices.Contains(r.Rm, "abcdef") || !ok(r) {
		t.Fatalf("%+v", r)
	}
	pcRemoveMe.Store(false)
	r2 := pcReg{Active: "abcdef", Rm: []string{"gone00"}, PCs: []pcEntry{{ID: "abcdef", Name: "A"}}}
	fn, _ = pcBeat(time.Now().Unix())
	fn(&r2)
	if pcRemoveMe.Load() || r2.find("abcdef") == nil || len(r2.Rm) != 0 {
		t.Fatalf("%+v", r2)
	}
}

func TestPcObserveSkew(t *testing.T) {
	now := time.Unix(100000, 0)
	obs := map[string]pcObs{}
	for _, skew := range []int64{600, -3600 + 3000} {
		r := pcReg{PCs: []pcEntry{{ID: "me", Seen: now.Unix()}, {ID: "x", Seen: now.Unix() - skew, B: 5}}}
		got := pcObserve(map[string]pcObs{}, r, "me", now)
		if !pcOnline(*got.find("x"), now.Unix()) {
			t.Fatal("first sight, skew", skew, got.PCs)
		}
	}
	r := pcReg{PCs: []pcEntry{{ID: "me"}, {ID: "x", Seen: 1, B: 5}}}
	if got := pcObserve(map[string]pcObs{}, r, "me", now); pcOnline(*got.find("x"), now.Unix()) {
		t.Fatal("ancient entry must be offline")
	}
	r = pcReg{PCs: []pcEntry{{ID: "me"}, {ID: "x", Seen: now.Unix() + 99999, B: 7}}}
	pcObserve(obs, r, "me", now)
	later := now.Add(2 * time.Minute)
	if got := pcObserve(obs, r, "me", later); pcOnline(*got.find("x"), later.Unix()) {
		t.Fatal("stuck counter must go offline")
	}
	r.PCs[1].B = 8
	if got := pcObserve(obs, r, "me", later); !pcOnline(*got.find("x"), later.Unix()) {
		t.Fatal("changed counter must be online")
	}
	old := pcReg{PCs: []pcEntry{{ID: "me"}, {ID: "o", Seen: later.Unix() - 500}}}
	if got := pcObserve(obs, old, "me", later); got.find("o").Seen != later.Unix()-500 {
		t.Fatal("no counter: Seen untouched")
	}
}

func TestPcNotifier(t *testing.T) {
	now := int64(1000)
	r := pcReg{PCs: []pcEntry{{ID: "b", Seen: now}, {ID: "a", Seen: now}, {ID: "c", Seen: now}}}
	if !pcNotifier(r, "a", now) || pcNotifier(r, "b", now) || pcNotifier(r, "c", now) {
		t.Fatal("lowest id notifies")
	}
	r.PCs[1].Seen = now - 500
	if !pcNotifier(r, "b", now) || pcNotifier(r, "c", now) {
		t.Fatal("next lowest notifies")
	}
	r.PCs[1].Seen = now
	r.Active = "c"
	if !pcNotifier(r, "c", now) || pcNotifier(r, "a", now) {
		t.Fatal("active notifies")
	}
}

func TestPcIDFrom(t *testing.T) {
	a := pcIDFrom("AAAA-1", "Home")
	if len(a) != 8 || a != pcIDFrom("aaaa-1", "HOME") || a == pcIDFrom("AAAA-1", "Work") || pcIDFrom("", "x") != "" {
		t.Fatal(a)
	}
}

func TestPcNoteEvents(t *testing.T) {
	now := int64(10000)
	r := pcReg{PCs: []pcEntry{{ID: "me", Seen: now}, {ID: "b", Name: "B", Seen: now - 10}}}
	_, st := pcNoteEvents(nil, r, "me", now)
	r.PCs[1].Seen = now - 200
	evs, _ := pcNoteEvents(st, r, "me", now)
	if len(evs) != 1 || evs[0].ID != "b" || evs[0].On {
		t.Fatal(evs)
	}
}

func TestPcRegEntryRoundTrip(t *testing.T) {
	r := pcReg{Active: "a", PCs: []pcEntry{{ID: "a", Name: "A", B: 3, Nf: 2}}}
	var back pcReg
	if err := json.Unmarshal([]byte(strings.TrimSpace(pcEncodeBody(r))), &back); err != nil || back.PCs[0].B != 3 || back.PCs[0].Nf != 2 {
		t.Fatal(err, back)
	}
}

func pcEncodeBody(r pcReg) string {
	b, _ := json.Marshal(r)
	return string(b)
}

func TestPcBeatCounterSurvivesOldBuild(t *testing.T) {
	pcSetTest(t, "me")
	var last int64
	r := pcReg{PCs: []pcEntry{{ID: "me", B: 1}}}
	for i := 0; i < 3; i++ {
		fn, _ := pcBeat(int64(1000 + i))
		fn(&r)
		b := r.find("me").B
		if b <= last {
			t.Fatal("counter must grow, got", b, "after", last)
		}
		last = b
		r.find("me").B = 0
	}
}

func TestPcKeysSealed(t *testing.T) {
	old := token
	token = "1:test-token"
	defer func() { token = old }()
	k := pcKeys{SV: 5, SU: "rtmps://x/s/", SK: "secret-key", AV: 2, AI: 7, AH: "hash"}
	box := pcSealKeys(k)
	if box == "" || strings.Contains(box, "secret-key") {
		t.Fatal("not sealed", box)
	}
	if got, ok := pcOpenKeys(box); !ok || got != k {
		t.Fatal(got, ok)
	}
	token = "2:other-bot"
	if _, ok := pcOpenKeys(box); ok {
		t.Fatal("another token opened it")
	}
}

func TestPcNoteTextDurations(t *testing.T) {
	now := time.Unix(100000, 0)
	if on := pcNoteTextAt(pcNoteEv{Name: "Office", On: true, Since: 100000 - 3600}, now); !strings.Contains(on, "back online after") {
		t.Fatal(on)
	}
	if on := pcNoteTextAt(pcNoteEv{Name: "Office", On: true, Since: 100000 + 9999}, now); !strings.Contains(on, "is online.") {
		t.Fatal("a skewed clock must not give a negative duration:", on)
	}
	if off := pcNoteTextAt(pcNoteEv{Name: "Office"}, now); !strings.Contains(off, "no answer for over") {
		t.Fatal(off)
	}
}

func TestPcNoteBelowMovesTop(t *testing.T) {
	old := pcActive.Load()
	pcActive.Store(true)
	defer pcActive.Store(old)
	pcBelowSeen.Store(0)
	before := topOf(777)
	pcSetMem(pcReg{TC: 777, TM: before + 50})
	if topOf(777) != before+50 {
		t.Fatal("the panel must know a newer message is below it", topOf(777))
	}
	pcSetMem(pcReg{TC: 777, TM: before + 10})
	if pcBelowSeen.Load() != before+50 {
		t.Fatal(pcBelowSeen.Load())
	}
}

func TestPcSharedKeysNeedConfirm(t *testing.T) {
	old, oldU, oldK := token, streamURL, streamKey
	token = "1:test-token"
	pcMu.Lock()
	oldSV := pcSelf.KeysSV
	pcSelf.KeysSV = 0
	pcMu.Unlock()
	var oldOK bool
	stateGet("stream.ok", &oldOK)
	statePut("stream.ok", true)
	defer func() {
		token, streamURL, streamKey = old, oldU, oldK
		pcMu.Lock()
		pcSelf.KeysSV = oldSV
		pcMu.Unlock()
		statePut("stream.ok", oldOK)
	}()
	streamURL, streamKey = "rtmps://mine/", "mine"
	pcSetMem(pcReg{Keys: pcSealKeys(pcKeys{SV: 9, SU: "rtmps://other/", SK: "theirs"})})
	deadline := time.Now().Add(2 * time.Second)
	for {
		handMu.Lock()
		k, ok := streamKey, stKeysOK()
		handMu.Unlock()
		if k == "theirs" {
			if ok {
				t.Fatal("keys from another PC must be confirmed before the first stream")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("shared keys not applied", k)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

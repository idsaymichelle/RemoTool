package main

import (
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"math/big"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	pcHeader    = "🖥 RemoTool. Active PC: "
	pcFresh     = 45
	pcOffline   = 120
	pcForget    = 30 * 24 * 3600
	pcMaxText   = 3900
	pcBeatEvery = 15 * time.Second
	pcReadEvery = 3 * time.Second
	pcObsFirst  = 900
)

type pcEntry struct {
	ID   string  `json:"i"`
	Name string  `json:"n"`
	Seen int64   `json:"s"`
	Ver  string  `json:"v,omitempty"`
	B    int64   `json:"b,omitempty"`
	Nf   int64   `json:"f,omitempty"`
	Q    bool    `json:"q,omitempty"`
	U    []int64 `json:"u,omitempty"`
	W    []int64 `json:"w,omitempty"`
}

type pcKeys struct {
	SV int64  `json:"sv,omitempty"`
	SU string `json:"su,omitempty"`
	SK string `json:"sk,omitempty"`
	AV int64  `json:"av,omitempty"`
	AI int    `json:"ai,omitempty"`
	AH string `json:"ah,omitempty"`
}

type pcReg struct {
	Active    string    `json:"a"`
	Offset    int64     `json:"o"`
	PCs       []pcEntry `json:"p"`
	PanelChat int64     `json:"pc,omitempty"`
	PanelMsg  int64     `json:"pm,omitempty"`
	Keys      string    `json:"k,omitempty"`
	Rm        []string  `json:"r,omitempty"`
	LC        int64     `json:"lc,omitempty"`
	LM        int64     `json:"lm,omitempty"`
	TC        int64     `json:"tc,omitempty"`
	TM        int64     `json:"tm,omitempty"`
}

var panelLastChat, panelLastMsg atomic.Int64

type pcLocal struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Hello  bool   `json:"hello"`
	KeysSV int64  `json:"ksv,omitempty"`
	KeysAV int64  `json:"kav,omitempty"`
	Old    string `json:"old,omitempty"`
}

var (
	pcMu          sync.Mutex
	pcSelf        pcLocal
	pcMem         pcReg
	pcHave        bool
	pcNotes       map[string]bool
	pcObsMap      = map[string]pcObs{}
	pcSwitch      string
	pcSwitchPanel [2]int64

	pcNetMu  sync.Mutex
	pcActive atomic.Bool
	pcSolo   atomic.Bool
	pcOffset atomic.Int64

	pcBeatN      atomic.Int64
	pcRefusals   atomic.Int32
	pcBeatLoopOn atomic.Bool
)

func (r *pcReg) find(id string) *pcEntry {
	for i := range r.PCs {
		if r.PCs[i].ID == id {
			return &r.PCs[i]
		}
	}
	return nil
}

func (r *pcReg) clone() pcReg {
	c := *r
	c.PCs = append([]pcEntry(nil), r.PCs...)
	c.Rm = append([]string(nil), r.Rm...)
	return c
}

const pcNote = "ℹ️ RemoTool service message: the PCs use it to agree which one answers you right now. Do not delete or unpin it. To switch PCs, use \"🖥 My PCs\"."

func pcEncode(r pcReg) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(r)
	name := r.Active
	if e := r.find(r.Active); e != nil {
		name = e.Name
	}
	var names []string
	for _, e := range r.PCs {
		n := html.EscapeString(e.Name)
		if e.ID == r.Active {
			n += " ✅"
		}
		names = append(names, n)
	}
	return pcHeader + html.EscapeString(name) + "\nPCs in this bot: " + strings.Join(names, ", ") + "\n\n" + pcNote +
		"\n<tg-spoiler>" + html.EscapeString(strings.TrimSpace(b.String())) + "</tg-spoiler>"
}

func pcVisibleLen(s string) int {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			b.WriteString(s)
			break
		}
		b.WriteString(s[:i])
		j := strings.IndexByte(s[i:], '>')
		if j < 0 {
			break
		}
		s = s[i+j+1:]
	}
	return utf8.RuneCountInString(html.UnescapeString(b.String()))
}

func pcDecode(text string) (pcReg, bool) {
	var r pcReg
	head, _, ok := strings.Cut(text, "\n")
	body := text[strings.LastIndexByte(text, '\n')+1:]
	if !ok || !strings.HasPrefix(head, "🖥 RemoTool") || !strings.Contains(body, `"p":`) || json.Unmarshal([]byte(body), &r) != nil {
		return pcReg{}, false
	}
	return r, true
}

func pcFit(r *pcReg, self string, now int64) {
	keep := func(e pcEntry) bool { return e.ID == self || e.ID == r.Active }
	out := r.PCs[:0:0]
	for _, e := range r.PCs {
		if keep(e) || now-e.Seen < pcForget {
			out = append(out, e)
		}
	}
	r.PCs = out
	for len(r.PCs) > 1 && pcVisibleLen(pcEncode(*r)) > pcMaxText {
		o := -1
		for i, e := range r.PCs {
			if !keep(e) && (o < 0 || e.Seen < r.PCs[o].Seen) {
				o = i
			}
		}
		if o < 0 {
			return
		}
		r.PCs = append(r.PCs[:o], r.PCs[o+1:]...)
	}
}

func pcOnline(e pcEntry, now int64) bool {
	fresh := int64(pcFresh)
	if e.Ver != version {
		fresh = 90
	}
	return now-e.Seen <= fresh
}

func pcTakeover(r pcReg, self string, now int64) (bool, time.Duration) {
	if r.Active == self {
		return false, 0
	}
	if a := r.find(r.Active); a != nil && pcOnline(*a, now) {
		return false, 0
	}
	ids := []string{self}
	for _, e := range r.PCs {
		if e.ID != self && pcOnline(e, now) {
			ids = append(ids, e.ID)
		}
	}
	sort.Strings(ids)
	return true, time.Duration(sort.SearchStrings(ids, self)) * 5 * time.Second
}

type pcObs struct {
	B  int64
	At time.Time
}

func pcObserve(obs map[string]pcObs, r pcReg, self string, now time.Time) pcReg {
	out := r.clone()
	for i := range out.PCs {
		e := &out.PCs[i]
		switch o, known := obs[e.ID]; {
		case e.ID == self:
			e.Seen = now.Unix()
			continue
		case e.B == 0:
			continue
		case !known:
			age := max(now.Unix()-e.Seen, 0)
			if age <= pcObsFirst {
				age = 0
			}
			obs[e.ID] = pcObs{e.B, now.Add(-time.Duration(age) * time.Second)}
		case o.B != e.B:
			obs[e.ID] = pcObs{e.B, now}
		}
		e.Seen = now.Unix() - int64(now.Sub(obs[e.ID].At)/time.Second)
	}
	return out
}

func pcNotifier(r pcReg, self string, now int64) bool {
	if a := r.find(r.Active); a != nil && pcOnline(*a, now) {
		return a.ID == self
	}
	for _, e := range r.PCs {
		if e.ID < self && pcOnline(e, now) {
			return false
		}
	}
	return true
}

type pcNoteEv struct {
	ID, Name string
	On       bool
	Since    int64
}

func pcNoteDiff(prev map[string]bool, r pcReg, self string, now int64) ([]string, map[string]bool) {
	evs, next := pcNoteEvents(prev, r, self, now)
	var msgs []string
	for _, ev := range evs {
		msgs = append(msgs, pcNoteText(ev))
	}
	return msgs, next
}

func pcNoteText(ev pcNoteEv) string {
	return pcNoteTextAt(ev, time.Now())
}

func pcNoteTextAt(ev pcNoteEv, now time.Time) string {
	name := "<b>" + html.EscapeString(ev.Name) + "</b>"
	if ev.On {
		if d := now.Unix() - ev.Since + pcOffline; ev.Since > 0 && d >= 60 && d < 90*86400 {
			return "🟢 " + name + " is back online after " + dur(int(d)) + "."
		}
		return "🟢 " + name + " is online."
	}
	return "⚪ " + name + " is offline: no answer for over " + dur(pcOffline) + "."
}

func pcNoteEvents(prev map[string]bool, r pcReg, self string, now int64) ([]pcNoteEv, map[string]bool) {
	next := map[string]bool{}
	var msgs []pcNoteEv
	for _, e := range r.PCs {
		age := now - e.Seen
		was, known := prev[e.ID]
		on := was
		switch {
		case e.ID == self:
			on = true
		case !known:
			on = age <= pcFresh
		case was && age > pcOffline:
			on = false
		case !was && age <= pcFresh:
			on = true
		}
		next[e.ID] = on
		if prev != nil && e.ID != self && !e.Q && (known && on != was || !known && on) {
			msgs = append(msgs, pcNoteEv{ID: e.ID, Name: e.Name, On: on})
		}
	}
	return msgs, next
}

const (
	stOK = iota
	stNone
	stErr
	stRefused
)

func pcFetch() (pcReg, int64, int) {
	r := apiCall("getChat", map[string]string{"chat_id": i64(owner)})
	if !r.OK {
		if r.ErrorCode >= 400 && r.ErrorCode < 500 && r.ErrorCode != 429 {
			return pcReg{}, 0, stRefused
		}
		return pcReg{}, 0, stErr
	}
	var c struct {
		Pinned *struct {
			ID   int64  `json:"message_id"`
			Text string `json:"text"`
		} `json:"pinned_message"`
	}
	json.Unmarshal(r.Result, &c)
	if c.Pinned == nil {
		return pcReg{}, 0, stNone
	}
	reg, ok := pcDecode(c.Pinned.Text)
	if !ok {
		return pcReg{}, 0, stNone
	}
	return reg, c.Pinned.ID, stOK
}

func pcWrite(id int64, r pcReg) (ok, gone bool) {
	p := msgParams(owner, pcEncode(r), "")
	p["message_id"] = i64(id)
	a := apiCall("editMessageText", p)
	if a.OK || strings.Contains(a.Description, "not modified") {
		return true, false
	}
	return false, a.ErrorCode == 400
}

var pcCreateAt atomic.Int64

func pcCreate(r pcReg) (id int64, limited bool) {
	if time.Now().Unix()-pcCreateAt.Load() < 300 {
		return 0, true
	}
	p := msgParams(owner, pcEncode(r), "")
	p["disable_notification"] = "true"
	id = msgIDOf(apiCall("sendMessage", p))
	if id == 0 {
		return 0, false
	}
	if a := apiCall("pinChatMessage", map[string]string{"chat_id": i64(owner), "message_id": i64(id), "disable_notification": "true"}); !a.OK {
		logf("pin: %s", a.Description)
		apiCall("deleteMessage", map[string]string{"chat_id": i64(owner), "message_id": i64(id)})
		return 0, false
	}
	pcCreateAt.Store(time.Now().Unix())
	if topOf(owner) <= id {
		apiCall("deleteMessage", map[string]string{"chat_id": i64(owner), "message_id": i64(id + 1)})
	}
	return id, false
}

func pcMemGet() (pcReg, bool) {
	pcMu.Lock()
	defer pcMu.Unlock()
	return pcMem.clone(), pcHave
}

func pcSetMem(r pcReg) {
	nowT := time.Now()
	now := nowT.Unix()
	if r.TM > pcBelowSeen.Load() && r.TC != 0 && pcPolling() {
		pcBelowSeen.Store(r.TM)
		noteTop(r.TC, r.TM)
		panelFollow(r.TC)
	}
	pcMu.Lock()
	pcMem, pcHave = pcObserve(pcObsMap, r, pcSelf.ID, nowT), true
	var renamed *pcLocal
	if e := pcMem.find(pcSelf.ID); e != nil && e.Name != "" && e.Name != pcSelf.Name {
		pcSelf.Name = e.Name
		v := pcSelf
		renamed = &v
	}
	var keys *pcKeys
	var share []string

	k, _ := pcOpenKeys(r.Keys)
	newS, newA := k.SV > pcSelf.KeysSV, k.AV > pcSelf.KeysAV
	if k.SV == 0 && !pcShared["s"] {
		share = append(share, "s")
	}
	if k.AV == 0 && !pcShared["a"] {
		share = append(share, "a")
	}
	epoch := pcKeysEpoch
	if newS || newA {
		if newS {
			pcSelf.KeysSV = k.SV
		} else {
			k.SV = 0
		}
		if newA {
			pcSelf.KeysAV = k.AV
		} else {
			k.AV = 0
		}
		keys = &k
		v := pcSelf
		renamed = &v
	}
	var evs []pcNoteEv
	evs, pcNotes = pcNoteEvents(pcNotes, pcMem, pcSelf.ID, now)
	fire := len(evs) > 0 && pcNotifier(pcMem, pcSelf.ID, now)
	pcMu.Unlock()
	if fire {
		safeGo(func() { pcClaimNotes(evs) })
	}
	if renamed != nil || keys != nil || len(share) > 0 {
		safeGo(func() {
			handMu.Lock()
			if renamed != nil {
				statePut("pc", *renamed)
			}
			changed := false
			pcMu.Lock()
			if pcKeysEpoch != epoch {
				keys = nil
			}
			pcMu.Unlock()
			if keys != nil && keys.SV != 0 && (streamURL != keys.SU || streamKey != keys.SK) {
				streamURL, streamKey = keys.SU, keys.SK
				statePut("stream.ok", false)
				changed = true
			}
			if keys != nil && keys.AV != 0 && (apiID != keys.AI || apiHash != keys.AH) {
				apiID, apiHash = keys.AI, keys.AH
				changed = true
			}
			for _, g := range share {
				if (g == "s" && streamKey != "") || (g == "a" && apiID != 0) {
					pcShareKeys(g)
				} else {
					pcMu.Lock()
					pcShared[g] = true
					pcMu.Unlock()
				}
			}
			handMu.Unlock()
			if changed {
				if err := cfgPersist(); err != nil {
					logf("shared keys: %v", err)
				}
			}
		})
	}
}

var pcShared = map[string]bool{}

var pcKeysEpoch int

func pcShareKeys(group string) {
	su, sk, ai, ah := streamURL, streamKey, apiID, apiHash
	pcMu.Lock()
	pcShared[group] = true
	pcKeysEpoch++
	pcMu.Unlock()
	if pcSolo.Load() {
		pcMu.Lock()
		pcShared[group] = false
		pcMu.Unlock()
		return
	}
	safeGo(func() {
		for try := 0; try < 20; try++ {
			var ver int64
			ok := pcUpdate(func(r *pcReg) {
				k, _ := pcOpenKeys(r.Keys)
				pcMu.Lock()
				if group == "s" {
					k.SV = max(k.SV, pcSelf.KeysSV) + 1
					k.SU, k.SK, ver = su, sk, k.SV
				} else {
					k.AV = max(k.AV, pcSelf.KeysAV) + 1
					k.AI, k.AH, ver = ai, ah, k.AV
				}
				pcMu.Unlock()
				if box := pcSealKeys(k); box != "" {
					r.Keys = box
				}
			}, func(r pcReg) bool {
				k, _ := pcOpenKeys(r.Keys)
				if group == "s" {
					return k.SV > ver || k.SV == ver && k.SU == su && k.SK == sk
				}
				return k.AV > ver || k.AV == ver && k.AI == ai && k.AH == ah
			}, true)
			if ok {
				pcMu.Lock()
				if group == "s" {
					pcSelf.KeysSV = max(pcSelf.KeysSV, ver)
				} else {
					pcSelf.KeysAV = max(pcSelf.KeysAV, ver)
				}
				v := pcSelf
				pcMu.Unlock()
				handMu.Lock()
				statePut("pc", v)
				handMu.Unlock()
				return
			}
			time.Sleep(15 * time.Second)
		}
		pcMu.Lock()
		pcShared[group] = false
		pcMu.Unlock()
	})
}

func pcKeyAEAD() (cipher.AEAD, bool) {
	sum := sha256.Sum256([]byte("RemoTool shared keys|" + token))
	b, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, false
	}
	g, err := cipher.NewGCM(b)
	return g, err == nil
}

func pcSealKeys(k pcKeys) string {
	g, ok := pcKeyAEAD()
	if !ok {
		return ""
	}
	plain, _ := json.Marshal(k)
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ""
	}
	return base64.RawStdEncoding.EncodeToString(g.Seal(nonce, nonce, plain, nil))
}

func pcOpenKeys(box string) (pcKeys, bool) {
	var k pcKeys
	raw, err := base64.RawStdEncoding.DecodeString(box)
	g, ok := pcKeyAEAD()
	if box == "" || err != nil || !ok || len(raw) < g.NonceSize() {
		return k, false
	}
	plain, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], nil)
	if err != nil || json.Unmarshal(plain, &k) != nil {
		return k, false
	}
	return k, true
}

func pcUniqueName(r pcReg, self, want, host string) string {
	taken := func(n string) bool {
		for _, e := range r.PCs {
			if e.ID != self && strings.EqualFold(e.Name, n) {
				return true
			}
		}
		return false
	}
	if want = pcClip(want); want == "" {
		want = "PC"
	}
	if !taken(want) {
		return want
	}
	if h := pcClip(host); h != "" && !strings.EqualFold(h, want) {
		if n := pcClip(want + " " + h); !taken(n) {
			return n
		}
	}
	for i := 2; ; i++ {
		suf := " " + i64(int64(i))
		base := []rune(want)
		if len(base)+len([]rune(suf)) > 24 {
			base = base[:24-len([]rune(suf))]
		}
		if n := string(base) + suf; !taken(n) {
			return n
		}
	}
}

func pcClaimNotes(evs []pcNoteEv) {
	for _, ev := range evs {
		var flipped bool
		var since int64
		now := time.Now().Unix()
		ok := pcUpdate(func(r *pcReg) {
			flipped = false
			e := r.find(ev.ID)
			if e == nil {
				return
			}
			if e.Q {
				if ev.On {
					e.Nf = 0
				}
				return
			}
			switch {
			case !ev.On && e.Nf == 0:
				e.Nf, flipped = now, true
			case ev.On && e.Nf != 0:
				since, e.Nf, flipped = e.Nf, 0, true
			}
		}, nil, false)
		if ok && flipped {
			ev.Since = since
			id := send(owner, pcNoteText(ev), "")
			pcNoteBelow(owner, id)
			if id == 0 {
				pcUpdate(func(r *pcReg) {
					if e := r.find(ev.ID); e != nil {
						if ev.On {
							e.Nf = since
						} else {
							e.Nf = 0
						}
					}
				}, nil, false)
				pcMu.Lock()
				if pcNotes != nil {
					pcNotes[ev.ID] = !ev.On
				}
				pcMu.Unlock()
			}
		}
	}
}

func pcRead() int {
	pcNetMu.Lock()
	defer pcNetMu.Unlock()
	r, _, st := pcFetch()
	if st == stOK {
		pcSetMem(r)
	}
	return st
}

func pcUpdate(fn func(*pcReg), ok func(pcReg) bool, verify bool) bool {
	pcNetMu.Lock()
	defer pcNetMu.Unlock()
	for try := 0; try < 3; try++ {
		r, id, st := pcFetch()
		have := false
		switch st {
		case stErr:
			return false
		case stRefused:
			if _, have = pcMemGet(); !have {
				pcRefuse()
			}
			return false
		case stNone:
			r, have = pcMemGet()
			if !have {
				r = pcReg{}
			}
			id = 0
		}
		fn(&r)
		pcMu.Lock()
		self := pcSelf.ID
		pcMu.Unlock()
		pcFit(&r, self, time.Now().Unix())
		if len(r.PCs) == 0 {
			if !pcRemoveMe.Load() {
				return false
			}
			if id != 0 {
				apiCall("unpinChatMessage", map[string]string{"chat_id": i64(owner), "message_id": i64(id)})
				apiCall("deleteMessage", map[string]string{"chat_id": i64(owner), "message_id": i64(id)})
			}
			pcSetMem(r)
			return true
		}
		done, gone := false, false
		if id != 0 {
			done, gone = pcWrite(id, r)
		}
		if id == 0 || gone {
			nid, limited := pcCreate(r)
			if done = nid != 0; !done {
				if !have && !limited {
					pcRefuse()
				}
				return false
			}
		}
		if !done {
			continue
		}
		pcSetMem(r)
		pcRefusals.Store(0)
		if !verify || ok == nil {
			return true
		}
		time.Sleep(time.Second)
		if r2, _, st := pcFetch(); st == stOK && ok(r2) {
			pcSetMem(r2)
			return true
		}
		n, _ := rand.Int(rand.Reader, big.NewInt(1500))
		time.Sleep(time.Duration(300+n.Int64()) * time.Millisecond)
	}
	return false
}

func pcRefuse() {
	if pcRefusals.Add(1) >= 3 && pcSolo.CompareAndSwap(false, true) {
		safeGo(pcSoloRecover)
	}
}

func pcSoloRecover() {
	for {
		time.Sleep(10 * time.Minute)
		if _, _, st := pcFetch(); st != stOK && st != stNone {
			continue
		}
		fn, ok := pcBeat(time.Now().Unix())
		pcUpdate(fn, ok, true)
		pcMu.Lock()
		mine := pcMem.Active == pcSelf.ID
		pcMu.Unlock()
		pcActive.Store(mine)
		pcRefusals.Store(0)
		pcSolo.Store(false)
		safeGo(pcHeartbeatLoop)
		return
	}
}

func pcIDFrom(guid, host string) string {
	if guid == "" {
		return ""
	}
	h := sha256.Sum256([]byte(strings.ToLower(guid) + "|" + strings.ToLower(host)))
	return hex.EncodeToString(h[:4])
}

func pcMachineID() string { return pcIDFrom(machineGUID(), hostname()) }

func pcInit() {
	handMu.Lock()
	defer handMu.Unlock()
	var v pcLocal
	stateGet("pc", &v)
	if mid := pcMachineID(); mid != "" && v.ID != mid {
		if v.ID != "" {
			v.Old = v.ID
		}
		v.ID = mid
	}
	if v.ID == "" {
		b := make([]byte, 3)
		rand.Read(b)
		v.ID = hex.EncodeToString(b)
	}
	if v.Name == "" {
		v.Name = pcClip(cfgPCName())
		if v.Name == "" {
			v.Name = "PC"
		}
	}
	statePut("pc", v)
	pcMu.Lock()
	pcSelf = v
	pcMu.Unlock()
}

func pcClip(s string) string {
	if r := []rune(strings.TrimSpace(s)); len(r) > 24 {
		return string(r[:24])
	}
	return strings.TrimSpace(s)
}

var pcRemoveMe, pcRemoving atomic.Bool

func pcCheckRemove() {
	if !pcRemoveMe.Load() || !pcRemoving.CompareAndSwap(false, true) {
		return
	}
	name := pcSelfName()
	uninstallExtras()
	msg, exit := uninstallRun(false)
	if exit {
		instRemoveSource()
	}
	if !exit {
		pcRemoveMe.Store(false)
		pcRemoving.Store(false)
		pcNoteBelow(owner, send(owner, "⚠️ <b>"+html.EscapeString(name)+"</b>: RemoTool could not remove itself from this PC.\n\n"+msg, ""))
		return
	}
	handMu.Lock()
	if pcPolling() && panelMsg != 0 {
		resetPanel(panelChat)
	}
	handMu.Unlock()
	if id := send(owner, "🗑 <b>"+html.EscapeString(name)+"</b>: RemoTool was removed from this PC, as chosen in My PCs.\n\n"+msg, ""); id != 0 && !pcPolling() {
		pcWriteBelow(owner, id)
	}
	pcPlannedExit(true)
	flushOutbox()
	stShutdown()
	os.Exit(0)
}

var pcBelowSeen atomic.Int64

func pcNoteBelow(chatID, msgID int64) {
	if msgID == 0 || pcPolling() {
		return
	}
	safeGo(func() { pcWriteBelow(chatID, msgID) })
}

func pcWriteBelow(chatID, msgID int64) {
	pcUpdate(func(r *pcReg) {
		if msgID > r.TM {
			r.TC, r.TM = chatID, msgID
		}
	}, nil, false)
}

func pcHello() {
	handMu.Lock()
	var v pcLocal
	stateGet("pc", &v)
	first := !v.Hello
	if first {
		v.Hello = true
		statePut("pc", v)
		pcMu.Lock()
		pcSelf.Hello = true
		pcMu.Unlock()
	}
	var kbVer string
	stateGet("ui.kb", &kbVer)
	if kbVer != version {
		statePut("ui.kb", version)
	}
	handMu.Unlock()
	if kbVer != version {
		if id := send(owner, "⌨️", replyMarkup()); id != 0 {
			delMsg(owner, id)
		}
	}
	if !first {
		return
	}
	r, _ := pcMemGet()
	pcMu.Lock()
	self := pcSelf.ID
	pcMu.Unlock()
	many := len(r.PCs) > 1
	text := "✅ <b>New PC connected:</b> " + html.EscapeString(pcSelfName())
	kb := ""
	if r.Active != self {
		text += "\n\nTap below to switch to it or rename it."
		kb = kbJSON(kbRows{{btn("🖥 My PCs", "p:pcs")}})
	}
	id := send(owner, text, kb)
	if id == 0 {
		logf("cannot message the owner %d: press Start in the bot", owner)
		return
	}
	pcNoteBelow(owner, id)
	if r.Active == self || r.Active == "" {
		scr := "home"
		if many {
			scr = "pcs"
		}
		handMu.Lock()
		if r.LM != 0 && r.LM != panelMsg {
			delMsg(cmp.Or(r.LC, owner), r.LM)
		}
		resetPanel(owner)
		showPanel(owner, scr)
		handMu.Unlock()
	}
}

func pcBeat(now int64) (func(*pcReg), func(pcReg) bool) {
	pcMu.Lock()
	self := pcSelf
	pcMu.Unlock()
	return func(r *pcReg) {
			if slices.Contains(r.Rm, self.ID) || pcRemoveMe.Load() {
				r.Rm = slices.DeleteFunc(r.Rm, func(s string) bool { return s == self.ID })
				if i := indexPC(r.PCs, self.ID); i >= 0 {
					r.PCs = append(r.PCs[:i], r.PCs[i+1:]...)
				}
				if r.Active == self.ID {
					r.Active = ""
				}
				pcRemoveMe.Store(true)
				return
			}
			r.Rm = slices.DeleteFunc(r.Rm, func(s string) bool { return indexPC(r.PCs, s) < 0 })
			if self.Old != "" {
				if i := indexPC(r.PCs, self.Old); i >= 0 {
					r.PCs = append(r.PCs[:i], r.PCs[i+1:]...)
				}
				if r.Active == self.Old {
					r.Active = self.ID
				}
			}
			e := r.find(self.ID)
			if e == nil {
				r.PCs = append(r.PCs, pcEntry{ID: self.ID, Name: pcUniqueName(*r, self.ID, self.Name, hostname())})
				e = &r.PCs[len(r.PCs)-1]
			}
			if e.Name == "" {
				e.Name = pcUniqueName(*r, self.ID, self.Name, hostname())
			}
			for _, o := range r.PCs {
				if o.ID < self.ID && strings.EqualFold(o.Name, e.Name) && pcOnline(o, now) {
					e.Name = pcUniqueName(*r, self.ID, e.Name, hostname())
					break
				}
			}
			n := max(pcBeatN.Load(), e.B) + 1
			pcBeatN.Store(n)
			e.Seen, e.Ver, e.B = now, version, n
			e.Q = !settingBool("notify.presence")
			pcMu.Lock()
			e.U, e.W = slices.Clone(pcMyUsers), slices.Clone(pcMyViewers)
			pcMu.Unlock()
			if r.Active == "" {
				r.Active = self.ID
			}
			if o := pcOffset.Load(); r.Active == self.ID && pcActive.Load() && o > 0 {
				r.Offset = o
			}
			if r.Active == self.ID && pcActive.Load() {
				if m := panelLastMsg.Load(); m != 0 {
					r.LC, r.LM = panelLastChat.Load(), m
				}
			}
		}, func(r pcReg) bool {
			if pcRemoveMe.Load() {
				return r.find(self.ID) == nil
			}
			e := r.find(self.ID)
			return e != nil && e.Seen == now && (!pcActive.Load() || r.Active == self.ID)
		}
}

func indexPC(l []pcEntry, id string) int {
	for i := range l {
		if l[i].ID == id {
			return i
		}
	}
	return -1
}

func pcStart() {
	for !pcSolo.Load() {
		fn, ok := pcBeat(time.Now().Unix())
		if pcUpdate(fn, ok, true) {
			updateConfirm()
			pcCheckRemove()
			pcMu.Lock()
			old := pcSelf.Old
			pcSelf.Old = ""
			v := pcSelf
			pcMu.Unlock()
			if old != "" {
				handMu.Lock()
				statePut("pc", v)
				handMu.Unlock()
			}
			return
		}
		time.Sleep(5 * time.Second)
	}
}

func pcHeartbeatLoop() {
	if !pcBeatLoopOn.CompareAndSwap(false, true) {
		return
	}
	defer pcBeatLoopOn.Store(false)
	for {
		n, _ := rand.Int(rand.Reader, big.NewInt(3000))
		time.Sleep(pcBeatEvery + time.Duration(n.Int64())*time.Millisecond)
		if pcSolo.Load() {
			return
		}
		fn, ok := pcBeat(time.Now().Unix())
		if pcUpdate(fn, ok, false) {
			pcCheckRemove()
		}
		pcMu.Lock()
		stepDown := pcActive.Load() && pcSwitch == "" && pcHave && pcMem.Active != pcSelf.ID
		pcMu.Unlock()
		if stepDown {
			pcActive.Store(false)
		}
	}
}

func pcAwaitActive(startup bool) (int64, bool) {
	for waited := false; ; waited = true {
		if pcSolo.Load() {
			return 0, true
		}
		r, have := pcMemGet()
		pcMu.Lock()
		self := pcSelf.ID
		pcMu.Unlock()
		now := time.Now().Unix()
		if have && r.Active == self {
			pcActive.Store(true)
			if waited && r.PanelMsg != 0 && r.PanelChat != 0 {
				chat, msg := r.PanelChat, r.PanelMsg
				safeGo(func() {
					pcAdoptPanel(chat, msg, "pcs")
					pcUpdate(func(r *pcReg) {
						if r.PanelChat == chat && r.PanelMsg == msg {
							r.PanelChat, r.PanelMsg = 0, 0
						}
					}, nil, false)
				})
			} else if waited {
				lc, lm := r.LC, r.LM
				safeGo(func() { pcTookOver("", lc, lm) })
			}
			return r.Offset, (startup && !waited) || r.Offset <= 0
		}
		if stale, wait := pcTakeover(r, self, now); have && stale {
			time.Sleep(wait)
			pcRead()
			r, _ = pcMemGet()
			if stale, _ := pcTakeover(r, self, time.Now().Unix()); stale {
				off := r.Offset
				actID, actB := r.Active, int64(0)
				if a := r.find(actID); a != nil {
					actB = a.B
				}
				if pcUpdate(func(r *pcReg) {
					a := r.find(r.Active)
					if r.Active == self || a == nil || (r.Active == actID && a.B == actB && (a.B != 0 || !pcOnline(*a, time.Now().Unix()))) {
						r.Active = self
					}
				}, func(r pcReg) bool { return r.Active == self }, true) {
					pcActive.Store(true)
					old := r.find(actID)
					oldName := actID
					if old != nil {
						oldName = old.Name
					}
					lc, lm := r.LC, r.LM
					safeGo(func() { pcTookOver(oldName, lc, lm) })
					return off, true
				}
			}
			continue
		}
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(pcReadEvery/2/time.Millisecond)))
		time.Sleep(pcReadEvery + time.Duration(n.Int64())*time.Millisecond)
		pcRead()
	}
}

var pcRefreshOnce sync.Once

func pcListRefresher() {
	for {
		time.Sleep(pcReadEvery)
		handMu.Lock()
		open := panelMsg != 0 && !panelPend && (panelScreen == "pcs" || strings.HasPrefix(panelScreen, "pcs:c:")) && askings[panelChat] == nil && pcPolling() && !pcSolo.Load()
		handMu.Unlock()
		if !open {
			continue
		}
		pcRead()
		handMu.Lock()
		if panelMsg != 0 && !panelPend && (panelScreen == "pcs" || strings.HasPrefix(panelScreen, "pcs:c:")) && askings[panelChat] == nil {
			showPanel(panelChat, panelScreen)
		}
		handMu.Unlock()
	}
}

func pcSelfBack() (since int64, ok bool) {
	pcMu.Lock()
	self := pcSelf.ID
	pcMu.Unlock()
	var got int64
	ok = pcUpdate(func(r *pcReg) {
		got = 0
		if e := r.find(self); e != nil && e.Nf != 0 {
			got, e.Nf = e.Nf, 0
		}
	}, func(r pcReg) bool { e := r.find(self); return e == nil || e.Nf == 0 }, true)
	return got, ok && got != 0
}

func pcTookOver(oldName string, lc, lm int64) {
	chat := owner
	if lc != 0 && roleOf(lc) == roleOwner {
		chat = lc
	}
	handMu.Lock()
	defer handMu.Unlock()
	if lm != 0 && lm != panelMsg {
		delMsg(cmp.Or(lc, chat), lm)
	}
	if oldName != "" {
		post(chat, "⚠️ <b>"+html.EscapeString(oldName)+"</b> stopped answering. You now control <b>"+html.EscapeString(pcSelfName())+"</b>.", "")
	} else {
		post(chat, "🔁 You now control <b>"+html.EscapeString(pcSelfName())+"</b>.", "")
	}
	resetPanel(chat)
	showPanel(chat, "pcs")
}

func pcHandOver() {
	if pcSolo.Load() || !pcActive.Load() {
		return
	}
	if off := pcOffset.Load(); off > 0 {
		apiCall("getUpdates", map[string]string{"offset": i64(off), "timeout": "0", "limit": "1", "allowed_updates": allowedUpdates})
	}
	pcMu.Lock()
	self := pcSelf.ID
	pcMu.Unlock()
	if self == "" {
		return
	}
	pcUpdate(func(r *pcReg) {
		if r.Active == self && len(r.PCs) > 1 {
			r.Active = ""
			if o := pcOffset.Load(); o > 0 {
				r.Offset = o
			}
		}
	}, nil, false)
}

func pcPlannedExit(leaving bool) {
	active := pcActive.Load() || pcSolo.Load()
	if off := pcOffset.Load(); off > 0 && active {
		apiCall("getUpdates", map[string]string{"offset": i64(off), "timeout": "0", "limit": "1", "allowed_updates": allowedUpdates})
	}
	pcMu.Lock()
	self := pcSelf.ID
	pcMu.Unlock()
	if pcSolo.Load() || self == "" {
		return
	}
	if leaving {
		pcUpdate(func(r *pcReg) {
			r.PCs = slices.DeleteFunc(r.PCs, func(e pcEntry) bool { return e.ID == self })
			r.Rm = slices.DeleteFunc(r.Rm, func(s string) bool { return s == self })
			if r.Active == self {
				r.Active = ""
				if o := pcOffset.Load(); o > 0 {
					r.Offset = o
				}
			}
		}, func(r pcReg) bool { return r.find(self) == nil }, true)
		return
	}
	fn, ok := pcBeat(time.Now().Unix())
	pcUpdate(fn, ok, true)
}

func pcPolling() bool { return pcActive.Load() || pcSolo.Load() }

func pcFinishSwitch(offset int64) bool {
	pcMu.Lock()
	to := pcSwitch
	pcMu.Unlock()
	if to == "" {
		return false
	}
	pcMu.Lock()
	pc, pm, note := pcSwitchPanel[0], pcSwitchPanel[1], pcSwitchNote
	pcSwitchNote = ""
	pcMu.Unlock()
	okw := pcUpdate(func(r *pcReg) { r.Active, r.Offset, r.PanelChat, r.PanelMsg = to, offset, pc, pm },
		func(r pcReg) bool { return r.Active == to }, true)
	pcMu.Lock()
	pcSwitch, pcSwitchPanel = "", [2]int64{}
	pcMu.Unlock()
	if okw {
		pcActive.Store(false)
		if note != "" {
			post(owner, note, "")
		}
	} else {
		logf("switch failed, staying active")
		if pc != 0 {
			post(pc, "⚠️ The switch did not happen: Telegram did not take the change. This PC stays in control; try again in a moment.", "")
		}
	}
	return okw
}

var pcSwitchNote string

func pcOn409() bool {
	pcRead()
	r, _ := pcMemGet()
	pcMu.Lock()
	self := pcSelf.ID
	pcMu.Unlock()
	if r.Active != self {
		pcActive.Store(false)
		return true
	}
	time.Sleep(3 * time.Second)
	return false
}

func pcSelfName() string {
	pcMu.Lock()
	defer pcMu.Unlock()
	if pcSelf.Name == "" {
		return pcClip(cfgPCName())
	}
	return pcSelf.Name
}

func pcCount() int {
	pcMu.Lock()
	defer pcMu.Unlock()
	return len(pcMem.PCs)
}

func pcTag(data string) string {
	pcMu.Lock()
	n, id := len(pcMem.PCs), pcSelf.ID
	pcMu.Unlock()
	if n > 1 {
		for _, k := range []int{6, 3} {
			if len(id) >= k {
				if t := "@" + id[:k] + ":" + data; len(t) <= 64 {
					return t
				}
			}
		}
	}
	return data
}

func pcCheckTag(chatID, msgID int64, data string) (string, bool) {
	if !strings.HasPrefix(data, "@") {
		return data, false
	}
	tag, rest, ok := strings.Cut(data[1:], ":")
	if !ok {
		return data, false
	}
	if tag == "" {
		return "", true
	}
	pcMu.Lock()
	self := pcSelf.ID
	pcMu.Unlock()
	if strings.HasPrefix(self, tag) || strings.HasPrefix(rest, "pc:") {
		return rest, false
	}
	scr := "home"
	if rest == "p:pcs" {
		scr = "pcs"
	}
	pcAdoptPanelLocked(chatID, msgID, scr)
	return "", true
}

func pcAdoptPanel(chatID, msgID int64, screen string) {
	handMu.Lock()
	defer handMu.Unlock()
	pcAdoptPanelLocked(chatID, msgID, screen)
}

func pcAdoptPanelLocked(chatID, msgID int64, screen string) {
	if msgID == 0 {
		resetPanel(chatID)
		panelGo(chatID, screen)
		return
	}
	if panelMsg != 0 && panelMsg != msgID && panelChat == chatID {
		enqueue(&outQ, "deleteMessage", map[string]string{"chat_id": i64(chatID), "message_id": i64(panelMsg)}, false)
	}
	panelGen++
	panelMsg, panelChat, panelHash, panelPend, panelLate, panelStack = msgID, chatID, 0, false, "", nil
	panelOwn(chatID, msgID)
	panelLastChat.Store(chatID)
	panelLastMsg.Store(msgID)
	panelScreen = ""
	showPanel(chatID, screen)
}

func init() {
	pcBeatN.Store(time.Now().Unix())
	extScreens["pcs"] = pcScreen
	extButtons["pc"] = pcButton
}

func pcAgo(sec int64) string {
	switch {
	case sec < 60:
		return "just now"
	case sec < 3600:
		return i64(sec/60) + " min ago"
	case sec < 86400:
		return i64(sec/3600) + " h ago"
	}
	return i64(sec/86400) + " d ago"
}

func pcView() (mem pcReg, self pcLocal, switching string) {
	pcMu.Lock()
	mem, self, switching = pcMem.clone(), pcSelf, pcSwitch
	pcMu.Unlock()
	if len(mem.PCs) == 0 {
		mem.PCs = []pcEntry{{ID: self.ID, Name: self.Name, Seen: time.Now().Unix()}}
		mem.Active = self.ID
	}
	if switching != "" {
		mem.Active = switching
	}
	return
}

func pcScreen(arg string) (string, kbRows) {
	switch {
	case arg == "rn":
		return pcRenameScreen()
	case strings.HasPrefix(arg, "c:"):
		return pcCardScreen(arg[2:])
	case strings.HasPrefix(arg, "rm:"):
		return pcRemoveScreen(arg[3:])
	}
	now := time.Now().Unix()
	mem, self, sw := pcView()
	var b strings.Builder
	b.WriteString("<b>🖥 My PCs</b>\n")
	act := mem.find(mem.Active)
	if act != nil && (roleOf(authUser) == roleOwner || pcHas(*act, authUser)) {
		b.WriteString("\nControlled now: <b>" + html.EscapeString(act.Name) + "</b>")
		if sw != "" {
			b.WriteString("\n<i>⏳ Switching… the panel changes when the PC takes over.</i>")
		}
		b.WriteString("\n")
	}
	list := append([]pcEntry(nil), mem.PCs...)
	rank := func(e pcEntry) int {
		switch {
		case e.ID == mem.Active:
			return 0
		case e.ID == self.ID || pcOnline(e, now):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(list, func(x, y pcEntry) int {
		if d := rank(x) - rank(y); d != 0 {
			return d
		}
		return int(y.Seen - x.Seen)
	})
	if roleOf(authUser) != roleOwner {
		list = slices.DeleteFunc(list, func(e pcEntry) bool { return !pcHas(e, authUser) })
	}
	var rows kbRows
	var row []map[string]string
	for _, e := range list {
		icon := []string{"▶️", "🟢", "⚪"}[rank(e)]
		line := "\n" + icon + " " + html.EscapeString(e.Name)
		switch rank(e) {
		case 0:
			line = "\n▶️ <b>" + html.EscapeString(e.Name) + "</b> — controlled"
			if e.ID != self.ID && !pcOnline(e, now) {
				line += ", not answering"
			}
		case 1:
			line += " — online"
		default:
			line += " — offline, seen " + pcAgo(now-e.Seen)
		}
		if slices.Contains(mem.Rm, e.ID) {
			line += " <i>(uninstall pending)</i>"
		}
		b.WriteString(line)
		row = append(row, btn(icon+" "+trunc(e.Name, 16), "p:pcs:c:"+e.ID))
		if len(row) == 2 {
			rows, row = append(rows, row), nil
		}
	}
	if row != nil {
		rows = append(rows, row)
	}
	b.WriteString("\n\n" + map[bool]string{true: "Tap a PC to control, rename or remove it.", false: "Tap a PC to control it."}[roleOf(authUser) == roleOwner])
	rows = append(rows, nav("pcs"))
	return b.String(), rows
}

func pcCardScreen(id string) (string, kbRows) {
	now := time.Now().Unix()
	mem, self, _ := pcView()
	e := mem.find(id)
	if e == nil || !pcHas(*e, authUser) {
		return "<b>🖥 My PCs</b>\n\nThis PC is no longer in the list.", kbRows{{btn("◀ Back", "p:pcs"), btn("🏠 Menu", "p:home")}}
	}
	on := e.ID == self.ID || pcOnline(*e, now)
	state := "⚪ offline, seen " + pcAgo(now-e.Seen)
	switch {
	case e.ID == mem.Active && !on:
		state = "▶️ controlled, but not answering"
	case e.ID == mem.Active:
		state = "▶️ controlled now"
	case on:
		state = "🟢 online"
	}
	t := "🖥 <b>" + html.EscapeString(e.Name) + "</b>\n\nState: " + state
	if e.Ver != "" {
		t += "\nVersion: " + html.EscapeString(e.Ver)
	}
	var rows kbRows
	switch {
	case e.ID != mem.Active && on:
		rows = append(rows, []map[string]string{btn("▶️ Control this PC", "pc:sw:"+e.ID)})
	}
	if roleOf(authUser) == roleOwner {
		rows = append(rows, []map[string]string{btn("✏️ Rename", "pc:rn:"+e.ID)})
	}
	if slices.Contains(mem.Rm, e.ID) {
		when := "the next time it starts"
		if on {
			when = "within about a minute"
		}
		t += "\n\n<i>🗑 RemoTool is removed from this PC " + when + ".</i>"
		if roleOf(authUser) == roleOwner {
			rows = append(rows, []map[string]string{btn("↩️ Keep it (cancel the removal)", "pc:rk:"+e.ID)})
		}
	} else if roleOf(authUser) == roleOwner {
		rows = append(rows, []map[string]string{btnStyle("🗑 Remove…", "p:pcs:rm:"+e.ID, "danger")})
	}
	return t, append(rows, []map[string]string{btn("◀ Back", "p:pcs"), btn("🏠 Menu", "p:home")})
}

func pcRemoveScreen(id string) (string, kbRows) {
	if roleOf(authUser) != roleOwner {
		return "🖥 Only the owner can remove PCs.", kbRows{navUp("pcs")}
	}
	now := time.Now().Unix()
	mem, self, _ := pcView()
	e := mem.find(id)
	back := []map[string]string{btn("◀ Back", "p:pcs:c:"+id), btn("🏠 Menu", "p:home")}
	if e == nil {
		return "<b>🖥 My PCs</b>\n\nThis PC is no longer in the list.", kbRows{{btn("◀ Back", "p:pcs"), btn("🏠 Menu", "p:home")}}
	}
	name := html.EscapeString(e.Name)
	head := "🗑 <b>Remove " + name + "</b>\n\n"
	for _, o := range mem.PCs {
		if o.Ver != "" && o.Ver != version && pcOnline(o, now) {
			head += "<i>⚠️ " + html.EscapeString(o.Name) + " runs another RemoTool version. Update every PC first, or the removal may not be kept.</i>\n\n"
			break
		}
	}
	switch {
	case e.ID == self.ID:
		return head + "This is the PC you control now. Uninstall removes RemoTool from it completely: autostart, settings, history and the program itself.",
			kbRows{{btnStyle("🗑 Uninstall from this PC", "a:uninst", "danger")}, back}
	case pcOnline(*e, now):
		return head + "Uninstall removes RemoTool from " + name + " completely: autostart, settings, history and the program itself. " +
				"It disappears from this list soon after.",
			kbRows{{btnStyle("🗑 Uninstall from "+trunc(e.Name, 16), "pc:un:"+e.ID, "danger")}, back}
	}
	return head + name + " is offline now.\n\n" +
			"<b>Uninstall when it starts:</b> the next time this PC is on, RemoTool removes itself from it completely.\n\n" +
			"<b>Forget only:</b> it leaves this list, but RemoTool stays on that PC and it comes back here if it starts again.",
		kbRows{{btnStyle("🗑 Uninstall when it starts", "pc:un:"+e.ID, "danger")}, {btn("🧹 Forget only", "pc:rm:"+e.ID)}, back}
}

func pcRenameScreen() (string, kbRows) {
	if roleOf(authUser) != roleOwner {
		return "🖥 Only the owner can rename PCs.", kbRows{navUp("pcs")}
	}
	mem, _, _ := pcView()
	var rows kbRows
	for _, e := range mem.PCs {
		rows = append(rows, []map[string]string{btn("✏️ "+trunc(e.Name, 24), "pc:rn:"+e.ID)})
	}
	return "<b>✏️ Rename a PC</b>\n\nPick the PC to rename.", append(rows, []map[string]string{btn("◀ Back", "p:pcs")})
}

func pcButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	now := time.Now().Unix()
	pcMu.Lock()
	self, mem := pcSelf.ID, pcMem.clone()
	pcMu.Unlock()
	if len(mem.PCs) == 0 {
		mem, _, _ = pcView()
	}
	if (act == "un" || act == "rm" || act == "rk") && roleOf(authUser) != roleOwner {
		return "Only the owner can remove PCs"
	}
	if act == "rn" && roleOf(authUser) != roleOwner {
		return "Only the owner can rename PCs"
	}
	switch act {
	case "sw":
		e := mem.find(arg)
		switch {
		case arg == self && mem.Active == self:
			showPanel(chatID, "pcs")
			return "This PC is already controlled"
		case e == nil || (arg != self && !pcOnline(*e, now)):
			showPanel(chatID, "pcs")
			return "That PC is offline"
		case !pcHas(*e, authUser):
			showPanel(chatID, "pcs")
			return "That PC is offline"
		case arg == self:
			pcAsync(chatID, func() { pcUpdate(func(r *pcReg) { r.Active = self }, nil, false) })
		default:
			pcMu.Lock()
			pcSwitch = arg
			pcSwitchPanel = [2]int64{chatID, cbMsg}
			pcSwitchNote = ""
			pcMu.Unlock()
		}
		showPanel(chatID, "pcs")
		return "Switching to " + e.Name + "…"
	case "rm":
		e := mem.find(arg)
		switch {
		case arg == self:
			return "This is the current PC"
		case e == nil:
			showPanel(chatID, "pcs")
			return "PC not found"
		case pcOnline(*e, now):
			return "That PC is online: use Uninstall"
		}
		askConfirm(chatID, "forget "+e.Name+"? RemoTool stays on that PC; it comes back to the list if it starts again.", func() {
			pcAsync(chatID, func() {
				pcUpdate(func(r *pcReg) {
					if e := r.find(arg); e != nil && arg != r.Active && !pcOnline(*e, time.Now().Unix()) {
						r.PCs = slices.DeleteFunc(r.PCs, func(p pcEntry) bool { return p.ID == arg })
					}
				}, nil, false)
			})
			pcMu.Lock()
			pcMem.PCs = slices.DeleteFunc(pcMem.PCs, func(p pcEntry) bool { return p.ID == arg })
			pcMu.Unlock()
			showPanel(chatID, "pcs")
		})
		return ""
	case "un":
		e := mem.find(arg)
		if e == nil || arg == self {
			showPanel(chatID, "pcs")
			return "PC not found"
		}
		askConfirm(chatID, "uninstall RemoTool from "+e.Name+"? It can only be restored by installing it again.", func() {
			pcMu.Lock()
			if !slices.Contains(pcMem.Rm, arg) {
				pcMem.Rm = append(pcMem.Rm, arg)
			}
			pcMu.Unlock()
			pcAsync(chatID, func() {
				add := func(r *pcReg) {
					if r.find(arg) != nil && !slices.Contains(r.Rm, arg) {
						r.Rm = append(r.Rm, arg)
					}
				}
				has := func(r pcReg) bool { return r.find(arg) == nil || slices.Contains(r.Rm, arg) }
				for i := 0; i < 3 && !pcUpdate(add, has, true); i++ {
					time.Sleep(2 * time.Second)
				}
			})
			showPanel(chatID, "pcs:c:"+arg)
		})
		return ""
	case "rk":
		pcMu.Lock()
		pcMem.Rm = slices.DeleteFunc(pcMem.Rm, func(s string) bool { return s == arg })
		pcMu.Unlock()
		pcAsync(chatID, func() {
			pcUpdate(func(r *pcReg) { r.Rm = slices.DeleteFunc(r.Rm, func(s string) bool { return s == arg }) },
				func(r pcReg) bool { return !slices.Contains(r.Rm, arg) }, true)
		})
		showPanel(chatID, "pcs:c:"+arg)
		return "Removal cancelled"
	case "rn":
		if arg == "" {
			if len(mem.PCs) > 1 {
				panelGo(chatID, "pcs:rn")
				return ""
			}
			arg = self
		}
		e := mem.find(arg)
		if e == nil {
			return "PC not found"
		}
		id, old := arg, e.Name
		askText(chatID, "New name for <b>"+html.EscapeString(old)+"</b> (1–24 characters):", old, func(chatID int64, text string) {
			text = strings.TrimSpace(text)
			if n := len([]rune(text)); n < 1 || n > 24 || strings.ContainsAny(text, "<>&") || strings.ContainsFunc(text, unicode.IsControl) {
				askRetry(chatID, "❌ The name must be 1–24 characters, without &lt; &gt; &amp;.")
				return
			}
			pcMu.Lock()
			for _, o := range pcMem.PCs {
				if o.ID != id && strings.EqualFold(o.Name, text) {
					pcMu.Unlock()
					askRetry(chatID, "❌ Another PC already has this name.")
					return
				}
			}
			if e := pcMem.find(id); e != nil {
				e.Name = text
			}
			if id == pcSelf.ID {
				pcSelf.Name = text
				v := pcSelf
				pcMu.Unlock()
				statePut("pc", v)
			} else {
				pcMu.Unlock()
			}
			showPanel(chatID, "pcs:c:"+id)
			pcAsync(chatID, func() {
				pcUpdate(func(r *pcReg) {
					if e := r.find(id); e != nil {
						e.Name = text
					}
				}, func(r pcReg) bool {
					e := r.find(id)
					return e == nil || e.Name == text
				}, true)
			})
		})
		return ""
	}
	return "?"
}

func pcAsync(chatID int64, write func()) {
	safeGo(func() {
		write()
		handMu.Lock()
		defer handMu.Unlock()
		scr := "pcs"
		if panelChat == chatID && strings.HasPrefix(panelScreen, "pcs:c:") {
			scr = panelScreen
		}
		showPanel(chatID, scr)
	})
}

var pcMyUsers, pcMyViewers []int64

func pcHas(e pcEntry, id int64) bool {
	return roleOf(id) == roleOwner || slices.Contains(e.U, id)
}

func pcGuestPCs(id int64) []pcEntry {
	now := time.Now().Unix()
	mem, self, _ := pcView()
	var out []pcEntry
	for _, e := range mem.PCs {
		if e.ID != self.ID && pcOnline(e, now) && slices.Contains(e.U, id) {
			out = append(out, e)
		}
	}
	return out
}

var pcGuestSaid = map[int64]time.Time{}

func pcGuestHint(chatID, id int64) bool {
	pcs := pcGuestPCs(id)
	if len(pcs) == 0 {
		return pcViewerHint(chatID, id)
	}
	if time.Since(pcGuestSaid[id]) < time.Minute {
		return true
	}
	pcGuestSaid[id] = time.Now()
	var rows kbRows
	var names []string
	for _, e := range pcs {
		names = append(names, html.EscapeString(e.Name))
		rows = append(rows, []map[string]string{btn("▶️ Control "+trunc(e.Name, 20), "pcj:"+e.ID)})
	}
	post(chatID, "🖥 <b>Another PC is controlled now</b>\n\nThe bot works with one PC at a time.\nYou have access to: "+strings.Join(names, ", ")+".\n\nTap the button to switch the bot to your PC. The owner gets a message about it.", kbJSON(rows))
	return true
}

func pcGuestSwitch(chatID, id int64, target string, msgID int64) string {
	for _, e := range pcGuestPCs(id) {
		if e.ID != target {
			continue
		}
		pcMu.Lock()
		pcSwitch = target
		pcSwitchPanel = [2]int64{chatID, msgID}
		pcMu.Unlock()
		pcMu.Lock()
		pcSwitchNote = "🔀 " + esc(userLabel(id)) + " switched the bot to <b>" + html.EscapeString(e.Name) + "</b>.\nTap any button in your panel to go on there, or switch back in 🖥 My PCs."
		pcMu.Unlock()
		return "Switching to " + e.Name + "…"
	}
	return "That PC is not available now"
}

func pcAnyOtherOnline(r pcReg, self string) bool {
	now := time.Now().Unix()
	for _, e := range r.PCs {
		if e.ID != self && pcOnline(e, now) {
			return true
		}
	}
	return false
}

func pcBeatNow() {
	if pcSolo.Load() {
		return
	}
	safeGo(func() {
		fn, ok := pcBeat(time.Now().Unix())
		pcUpdate(fn, ok, false)
	})
}

func pcViewerHint(chatID, id int64) bool {
	now := time.Now().Unix()
	mem, self, _ := pcView()
	var names []string
	for _, e := range mem.PCs {
		if e.ID != self.ID && pcOnline(e, now) && slices.Contains(e.W, id) {
			names = append(names, html.EscapeString(e.Name))
		}
	}
	if len(names) == 0 {
		return false
	}
	if time.Since(pcGuestSaid[id]) < time.Minute {
		return true
	}
	pcGuestSaid[id] = time.Now()
	post(chatID, "🖥 <b>Another PC is controlled now</b>\n\nThe bot works with one PC at a time.\nYou can view: "+strings.Join(names, ", ")+".\n\nAsk the owner to switch the bot to it.", "")
	return true
}

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func smStruct(typ byte, formatted []byte, strs ...string) []byte {
	b := []byte{typ, byte(4 + len(formatted)), 0, 0}
	b = append(b, formatted...)
	if len(strs) == 0 {
		return append(b, 0, 0)
	}
	for _, s := range strs {
		b = append(b, s...)
		b = append(b, 0)
	}
	return append(b, 0)
}

func TestInvSMBIOS(t *testing.T) {
	bios := smStruct(0, []byte{1, 2, 0, 0, 3}, "ACME", "v1.23", "12/01/2023")
	sys := smStruct(1, []byte{1, 2, 3, 4}, "ACME Corp", "Laptop X", "1.0", "SN12345")
	board := smStruct(2, []byte{1, 2, 0, 3}, "ACME Corp", "Board Y", "BSN")
	cpuF := make([]byte, 0x1B-4)
	cpuF[0x10-4] = 1
	binary.LittleEndian.PutUint16(cpuF[0x16-4:], 3200)
	cpuF[0x18-4] = 0x41
	cpu := smStruct(4, cpuF, "Intel Core i7-1165G7")
	dimm := func(sizeMB uint16, loc string) []byte {
		f := make([]byte, 0x22-4)
		binary.LittleEndian.PutUint16(f[0x0C-4:], sizeMB)
		f[0x10-4] = 1
		f[0x12-4] = 0x1A
		binary.LittleEndian.PutUint16(f[0x15-4:], 3200)
		return smStruct(17, f, loc)
	}
	var tbl []byte
	for _, s := range [][]byte{bios, sys, board, cpu, dimm(8192, "DIMM A"), dimm(0, "DIMM B"), dimm(0x8000|3072, "DIMM C"), smStruct(127, nil)} {
		tbl = append(tbl, s...)
	}
	raw := append([]byte{0, 3, 3, 0, 0, 0, 0, 0}, tbl...)
	binary.LittleEndian.PutUint32(raw[4:], uint32(len(tbl)))
	r := invParseSMBIOS(invSMBIOSTable(raw))
	if r.BIOSVendor != "ACME" || r.BIOSVersion != "v1.23" || r.BIOSDate != "12/01/2023" {
		t.Errorf("bios %+v", r)
	}
	if r.Maker != "ACME Corp" || r.Model != "Laptop X" || r.Serial != "SN12345" {
		t.Errorf("system %+v", r)
	}
	if r.BoardModel != "Board Y" || r.CPU != "Intel Core i7-1165G7" || r.CPUMHz != 3200 {
		t.Errorf("board/cpu %+v", r)
	}
	if len(r.Slots) != 3 || r.Slots[0].SizeMB != 8192 || r.Slots[0].Type != "DDR4" || r.Slots[0].MHz != 3200 || r.Slots[1].SizeMB != 0 || r.Slots[2].SizeMB != 3 {
		t.Errorf("slots %+v", r.Slots)
	}
	txt := invRAMText(r.Slots)
	if !strings.Contains(txt, "slots 3, used 2") || !strings.Contains(txt, "8 GB DDR4 3200") {
		t.Error(txt)
	}
}

func TestInvSMBIOSBroken(t *testing.T) {
	for _, b := range [][]byte{nil, {1}, {1, 200, 0, 0}, {17, 4, 0, 0, 'a'}, bytes.Repeat([]byte{0xFF}, 40)} {
		invParseSMBIOS(b)
	}
	if invSMBIOSTable([]byte{1, 2}) != nil {
		t.Error("short table")
	}
	if invClean("To be filled by O.E.M.") != "" || invClean(" 0000 ") != "" || invClean(" X ") != "X" {
		t.Error("invClean")
	}
}

func TestInvCertsExpiring(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	d := func(n int) time.Time { return now.AddDate(0, 0, n) }
	all := []invCert{{"MY", "later", d(90)}, {"MY", "soon", d(10)}, {"MY", "dead", d(-5)}, {"ROOT", "old root", d(-400)}, {"ROOT", "root soon", d(3)}}
	got := invCertsExpiring(all, now, 30)
	if len(got) != 3 || got[0].Name != "dead" || got[1].Name != "root soon" || got[2].Name != "soon" {
		t.Fatalf("%+v", got)
	}
	txt := invCertsText(invData{Certs: all, CertsOK: true}, now, false)
	if !strings.Contains(txt, "expired 5 d ago") || !strings.Contains(txt, "in 10 d") {
		t.Error(txt)
	}
	if !strings.Contains(invCertsText(invData{CertsOK: true}, now, false), "No certificates") {
		t.Error("empty")
	}
}

func TestInvKBsAndAdmins(t *testing.T) {
	got := invKBs([]string{"Package_for_KB5034441~31bf~amd64~~10.0.1.0", "Package_for_KB5034441~x", "Package_for_RollupFix~y", "Package_for_KB5041585~z", "KB12"})
	if len(got) != 2 || got[0] != "KB5041585" || got[1] != "KB5034441" {
		t.Errorf("%v", got)
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m := invKBMerge([]invPkg{{"Package_for_KB5034441~a", invStSuperseded, t0}, {"Package_for_KB5034441~b", invStInstalled, t0.Add(time.Hour)},
		{"Package_for_RollupFix~x", invStPending, t0.Add(48 * time.Hour)}, {"Package_for_KB5041585~z", invStInstalled, t0.Add(24 * time.Hour)}})
	if len(m) != 3 || m[0].KB != "Cumulative update" || m[0].State != invStPending || m[1].KB != "KB5041585" || m[2].State != invStInstalled || !m[2].At.Equal(t0.Add(time.Hour)) {
		t.Errorf("%+v", m)
	}
	if s := invHotfixText(invData{KBOK: true, KBs: m}, false); !strings.Contains(s, "Installed: 2") || !strings.Contains(s, "Waiting for a restart: 1") {
		t.Error(s)
	}
	us := []invUser{{Name: "Alice"}, {Name: "Bob"}, {Name: "Guest", Disabled: true}}
	invMarkAdmins(us, []string{`PC\alice`, `OTHERDOM\bob`, `PC\Administrator`}, "pc")
	if !us[0].Admin || us[1].Admin || us[2].Admin {
		t.Errorf("%+v", us)
	}
}

func TestInvScreens(t *testing.T) {
	old := invCollectFn
	defer func() { invCollectFn = old; invC.drop() }()
	invCollectFn = func() invData {
		return invData{HaveSM: true, SM: invSMBIOS{Maker: "ACME <b>", Model: "X", Serial: "1", CPU: "cpu"},
			UsersOK: true, Users: []invUser{{Name: "a", Admin: true}, {Name: "b", Disabled: true}}, Admins: []string{`PC\a`},
			SharesOK: true, Shares: []invShare{{"Docs", `C:\Docs`, "my"}}, CertsOK: true, KBOK: true, KBs: []invKB{{KB: "KB1234567", State: invStInstalled, At: time.Now()}}}
	}
	invC.drop()
	invC.get("inv", 0, invCollectFn)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := invC.get("inv", time.Hour, invCollectFn); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, sc := range []string{"sy:inv", "sy:inv:u", "sy:inv:sh", "sy:inv:ce", "sy:inv:hf"} {
		text, rows := renderScreen(sc)
		if text == "" || len(rows) == 0 {
			t.Fatalf("%s is empty", sc)
		}
		if sc == "sy:inv" && strings.Contains(text, "ACME <b>") {
			t.Error("not escaped")
		}
		checkRows(t, sc, rows)
	}
	text, _ := renderScreen("sy:inv:u")
	if !strings.Contains(text, "👑") || !strings.Contains(text, "⛔") {
		t.Error(text)
	}
}

func checkRows(t *testing.T, name string, rows kbRows) {
	t.Helper()
	for _, r := range rows {
		for _, b := range r {
			if len(b["callback_data"]) > 64 {
				t.Errorf("%s: callback %q", name, b["callback_data"])
			}
			if len(r) > 1 && utf8.RuneCountInString(b["text"]) > 12 {
				t.Errorf("%s: label %q", name, b["text"])
			}
		}
	}
}

const evSampleXML = `<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='Microsoft-Windows-Kernel-Power' Guid='{x}'/><EventID>41</EventID><Level>1</Level><TimeCreated SystemTime='2026-12-04T10:00:00.123456700Z'/><EventRecordID>777</EventRecordID><Channel>System</Channel></System><EventData><Data Name='A'>one &amp; two</Data><Data Name='B'/><Data Name='C'>three</Data></EventData></Event>`

func TestEvParse(t *testing.T) {
	e, ok := evParse(evSampleXML)
	if !ok || e.ID != 41 || e.Level != 1 || e.Rec != 777 || e.Source != "Microsoft-Windows-Kernel-Power" || e.Chan != "System" {
		t.Fatalf("%+v %v", e, ok)
	}
	if e.Detail != "one & two; three" {
		t.Errorf("detail %q", e.Detail)
	}
	if _, ok := evParse("<Event/>"); ok {
		t.Error("junk accepted")
	}
}

func evFake(now time.Time) []evEntry {
	mk := func(src string, ago time.Duration, lvl, id int) evEntry {
		return evEntry{T: now.Add(-ago), Source: src, Level: lvl, ID: id, Chan: "System", Rec: int64(id), Detail: "d" + src}
	}
	return []evEntry{mk("A", time.Hour, 2, 1), mk("B", 2*time.Hour, 1, 2), mk("B", 3*time.Hour, 2, 3), mk("C", 30*time.Hour, 2, 4),
		mk("B", 50*time.Hour, 2, 5), mk("A", 5*time.Hour, 2, 6), mk("A", 6*time.Hour, 2, 7)}
}

func TestEvGroup(t *testing.T) {
	now := time.Now()
	es := evFake(now)
	if n := len(evSince(es, now.Add(-24*time.Hour))); n != 5 {
		t.Errorf("24 h: %d", n)
	}
	gs := evGroupBySource(es)
	if len(gs) != 3 || gs[0].Source != "A" || gs[0].N != 3 || gs[1].Source != "B" || gs[1].Crit != 1 {
		t.Fatalf("%+v", gs)
	}
	if es[gs[0].Items[0]].ID != 1 || es[gs[0].Items[2]].ID != 7 {
		t.Errorf("order within the group %+v", gs[0].Items)
	}
}

func TestEvlScreens(t *testing.T) {
	oldF, oldM := evlFetchFn, evlMessageFn
	defer func() { evlFetchFn, evlMessageFn = oldF, oldM; evlC.drop() }()
	now := time.Now()
	evlFetchFn = func(int) ([]evEntry, error) { return evFake(now), nil }
	gate := make(chan struct{})
	evlMessageFn = func(e evEntry) string { <-gate; return "Message <event> " + e.Source }
	evlMsgs.Lock()
	evlMsgs.m = map[string]string{}
	evlMsgs.Unlock()
	evlC.drop()
	evlC.get("lg", 0, evlLoad)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := evlC.get("lg", time.Hour, evlLoad); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	gs := evGroupBySource(evSince(evlLoad().Es, now.Add(-7*24*time.Hour)))
	h := dmHash(gs[0].Source)
	for _, sc := range []string{"sy:lg:d:0", "sy:lg:w:0", "sy:lg:w:9", "sy:lgs:w:0:" + h + ":0", "sy:lgs:w:0:" + h + ":5", "sy:lge:w:0:" + h + ":0", "sy:lge:w:0:" + h + ":99", "sy:lgs:w:0:zzzzzz:0", "sy:lgs:w:77:" + h + ":0"} {
		text, rows := renderScreen(sc)
		if text == "" || len(rows) == 0 {
			t.Fatalf("%s is empty", sc)
		}
		checkRows(t, sc, rows)
		if utf8.RuneCountInString(text) > 3900 {
			t.Errorf("%s: long text", sc)
		}
	}
	first, _ := renderScreen("sy:lge:w:0:" + h + ":0")
	if !strings.Contains(first, "dA") || strings.Contains(first, "Message") {
		t.Error("no fallback text:", first)
	}
	close(gate)
	var card string
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if card, _ = renderScreen("sy:lge:w:0:" + h + ":0"); strings.Contains(card, "Message") {
			break
		}
	}
	if !strings.Contains(card, "&lt;event&gt;") || strings.Contains(card, "<event>") {
		t.Error("message not escaped:", card)
	}
	stale, _ := renderScreen("sy:lgs:w:0:zzzzzz:0")
	if !strings.Contains(stale, "changed") {
		t.Error("stale index", stale)
	}
}

func TestSyCachePanicResetsBusy(t *testing.T) {
	var c syCache[int]
	var once sync.Once
	fill := func() int { once.Do(func() { panic("boom") }); return 7 }
	c.get("zz", 0, fill)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		busy := c.busy
		c.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.mu.Lock()
	busy := c.busy
	c.mu.Unlock()
	if busy {
		t.Fatal("busy stayed true after a panic")
	}
	for time.Now().Before(deadline) {
		if v, ok := c.get("zz", time.Hour, fill); ok && v == 7 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the cache did not recover after a panic")
}

func TestSyFiletimeAndDefLine(t *testing.T) {
	ft := uint64(116444736000000000) + uint64(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Unix())*10000000
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, ft)
	tm, ok := syFiletimeBytes(b)
	if !ok || tm.Year() != 2026 || tm.Month() != 12 {
		t.Errorf("%v %v", tm, ok)
	}
	if _, ok := syFiletimeBytes(make([]byte, 8)); ok {
		t.Error("zero time means never")
	}
	if _, ok := syFiletimeBytes([]byte{1, 2}); ok {
		t.Error("short")
	}
	off := false
	l := syDefLine(&struct {
		RT    *bool  `json:"rt"`
		Sig   string `json:"sig"`
		Quick string `json:"quick"`
	}{RT: &off, Sig: tm.Format(time.RFC3339Nano)}, tm.Add(time.Hour))
	if l.Mark != syWarn || !strings.Contains(l.Text, "is off") || !strings.Contains(l.Text, "signatures from") {
		t.Errorf("%+v", l)
	}
	if syDefLine(nil, time.Now()).Text != syNeed {
		t.Error("nil")
	}
	if !strings.Contains(syUpdReport(2, "x", false), "Admin rights") || !strings.HasPrefix(syUpdReport(0, "", true), syOK) {
		t.Error("update report")
	}
}

func TestDevFromDmAndDue(t *testing.T) {
	all := []dmDev{
		{ID: `PCI\A`, Name: "Intel Wi-Fi", Class: "Net", Present: true, Started: true},
		{ID: `ROOT\B`, Name: "WAN Miniport (IP)", Class: "Net", Present: true, Started: true},
		{ID: `PCI\C`, Name: "Realtek", Class: "NET", Present: true, Problem: 22},
		{ID: `PCI\D`, Name: "Ghost", Class: "Net"},
		{ID: `USB\E`, Name: "Kbd", Class: "Keyboard", Present: true, Started: true, Problem: 28},
	}
	n := dvFromDm(all, "net")
	if len(n) != 2 || !n[0].Enabled || n[1].Enabled || n[1].Problem {
		t.Errorf("%+v", n)
	}
	k := dvFromDm(all, "kbd")
	if len(k) != 1 || !k[0].Problem {
		t.Errorf("%+v", k)
	}
	now := time.Now()
	if d, due := dvDue(now.Add(time.Minute).Unix(), now); due || d <= 0 {
		t.Error("future expiry")
	}
	if _, due := dvDue(now.Add(-time.Minute).Unix(), now); !due {
		t.Error("expired expiry")
	}
	b, _ := jsonMarshalT(dvNetState{IDs: []string{"x"}, At: 5})
	if !strings.Contains(string(b), `"at":5`) {
		t.Error(string(b))
	}
}

func TestDmPatchKeepsCacheWarm(t *testing.T) {
	dmFake(t, []dmDev{{ID: `USB\X`, Name: "x", Class: "Mouse", Present: true, Started: true}})
	old := dmDevices(false)
	dmPatch(`usb\x`, false)
	if got := dmDevices(false)[0]; got.Started || got.Problem != dmProbDisabled || !old[0].Started {
		t.Errorf("cache: %+v, old slice was modified: %+v", got, old[0])
	}
	dmPatch(`USB\X`, true)
	if got := dmDevices(false)[0]; !got.Started || got.Problem != 0 {
		t.Errorf("%+v", got)
	}
}

func TestDmGuardOptNet(t *testing.T) {
	net := dmDev{ID: `PCI\NET`, Name: "n", Class: "Net", Present: true}
	if dmGuardOpt(nil, net, false) == "" {
		t.Error("the UI protects the physical network")
	}
	if dmGuardOpt(nil, net, true) != "" {
		t.Error("netOff turns it off deliberately")
	}
	sys := dmDev{ID: `ACPI\CPU`, Name: "cpu", Class: "Processor", Present: true}
	if dmGuardOpt(nil, sys, true) == "" {
		t.Error("system ones are always protected")
	}
	kb := dmDev{ID: `USB\K`, Name: "k", Class: "Keyboard", Present: true}
	if dmGuardOpt([]dmDev{kb}, kb, true) == "" {
		t.Error("the last keyboard is always protected")
	}
}

func TestPwFailedAndEnvText(t *testing.T) {
	if !pwFailed("error: x") || !pwFailed("sleep not supported on linux") || pwFailed("turning off") {
		t.Error("pwFailed")
	}
	long := strings.Repeat("я", 3000) + "\x00x"
	s := sysEnvText(long)
	if utf8.RuneCountInString(s) != 1500 || strings.Contains(s, "\x00") || !utf8.ValidString(s) {
		t.Error("sysEnvText")
	}
	if sysEnvText("a\x00b") != "ab" {
		t.Error("NUL")
	}
}

func TestPwSetForKeepsChat(t *testing.T) {
	oldFire := pwFire
	defer func() { pwFire = oldFire }()
	pwFire = func(string) string { return "ok" }
	handMu.Lock()
	s := pwSetFor("shutdown", time.Hour, 42)
	var got pwTimerState
	stateGet("power.timer", &got)
	pwCancel()
	handMu.Unlock()
	if s.Chat != 42 || got.Chat != 42 {
		t.Errorf("%+v %+v", s, got)
	}
}

func TestMetricHardwareIfAndTree(t *testing.T) {
	if !sxHardwareIf(1, 6) || sxHardwareIf(0, 6) || sxHardwareIf(1, 24) || sxHardwareIf(1, 131) || !sxHardwareIf(0x21, 71) {
		t.Error("sxHardwareIf")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 600), 0o600)
	os.MkdirAll(filepath.Join(dir, "sub"), 0o700)
	os.WriteFile(filepath.Join(dir, "sub", "b"), make([]byte, 600), 0o600)
	if sxTreeExceeds(dir, 2000) || !sxTreeExceeds(dir, 1000) || !sxTreeExceeds(filepath.Join(dir, "a"), 100) {
		t.Error("sxTreeExceeds")
	}
	if sxRecycleLimit(1000) != 50 || sxEffLimit(1<<40, 0, false) != 1<<40/20 || sxEffLimit(1<<40, 100, true) != 100<<20 || sxEffLimit(1000, 100, true) != 50 {
		t.Error("sxRecycleLimit/sxEffLimit")
	}
	if sxHardwareIf(3, 6) {
		t.Error("a filter layer is not counted")
	}
}

func jsonMarshalT(v any) ([]byte, error) { return json.Marshal(v) }

func TestPcReport(t *testing.T) {
	old := invCollectFn
	defer func() { invCollectFn = old }()
	invCollectFn = func() invData { return invData{UsersOK: true, Users: []invUser{{Name: "ann"}}, KBOK: true} }
	oldP := apProgsFn
	defer func() { apProgsFn = oldP }()
	apProgsFn = func() []apProg { return []apProg{{Name: "Zip & Co", Ver: "1.0", SizeKB: 2048}} }
	r := pcReport()
	for _, w := range []string{"SUMMARY", "HARDWARE", "DRIVES", "DEVICES", "MONITORS", "WINDOWS AND UPDATES", "SECURITY", "ACCOUNTS", "INSTALLED PROGRAMS", "Zip & Co  1.0", "RUNNING PROCESSES"} {
		if !strings.Contains(r, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(r, "<b>") || strings.Contains(r, "&amp;") {
		t.Error("HTML left in the report")
	}
}

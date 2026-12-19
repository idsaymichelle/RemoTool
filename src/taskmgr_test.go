package main

import (
	"encoding/binary"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

func TestTkApproved(t *testing.T) {
	for b, want := range map[string]bool{"": true, "\x02": true, "\x06\x00": true, "\x03": false, "\x00": false, "\x07": false} {
		if tkDecodeApproved([]byte(b)) != want {
			t.Errorf("decode %q", b)
		}
	}
	on := tkEncodeApproved(true, time.Now())
	if len(on) != 12 || on[0] != 2 || !tkDecodeApproved(on) || binary.LittleEndian.Uint64(on[4:]) != 0 {
		t.Fatal(on)
	}
	off := tkEncodeApproved(false, time.Unix(0, 0))
	if off[0] != 3 || tkDecodeApproved(off) || binary.LittleEndian.Uint64(off[4:]) != 116444736000000000 {
		t.Fatal(off)
	}
}

func TestTkExePath(t *testing.T) {
	for in, want := range map[string]string{
		`"C:\Program Files\A B\a.exe" -min`: `C:\Program Files\A B\a.exe`,
		`C:\Program Files\A B\a.exe /s`:     `C:\Program Files\A B\a.exe`,
		`C:\x\run.bat arg`:                  `C:\x\run.bat`,
		``:                                  ``,
		`C:\Ⱥ.exe`:                          `C:\Ⱥ.exe`,
		`C:\İsmail\app.exe x`:               `C:\İsmail\app.exe`,
	} {
		if got := tkExePath(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	t.Setenv("TKVAR", "zzz")
	if tkExpand("a%TKVAR%b%NOPE_X%c%") != "azzzb%NOPE_X%c%" {
		t.Fatal(tkExpand("a%TKVAR%b%NOPE_X%c%"))
	}
}

func TestTkTaskParse(t *testing.T) {
	x := `<Task><Triggers><LogonTrigger><Enabled>true</Enabled></LogonTrigger></Triggers><Settings><Enabled>false</Enabled></Settings><Actions><Exec><Command>C:\a.exe</Command><Arguments>-x</Arguments></Exec></Actions></Task>`
	cmd, logon, on := tkTaskParse(x)
	if cmd != `C:\a.exe -x` || !logon || on {
		t.Fatal(cmd, logon, on)
	}
	if _, l, _ := tkTaskParse("<Task><TimeTrigger/></Task>"); l {
		t.Fatal("not logon")
	}
	u := utf16.Encode([]rune(x))
	b := []byte{0xFF, 0xFE}
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	if tkDecodeText(b) != x {
		t.Fatal("utf16")
	}
}

func u16(s string) []byte {
	var b []byte
	for _, c := range utf16.Encode([]rune(s + "\x00")) {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

func TestTkParseSvc(t *testing.T) {
	const n = 2
	buf := make([]byte, n*tkSvcEntrySize)
	base := uint64(0x100000)
	var strs []byte
	put := func(i int, name, disp string, state, pid uint32) {
		e := buf[i*tkSvcEntrySize:]
		no := uint64(len(buf)) + uint64(len(strs))
		strs = append(strs, u16(name)...)
		do := uint64(len(buf)) + uint64(len(strs))
		strs = append(strs, u16(disp)...)
		if tkPtr == 8 {
			binary.LittleEndian.PutUint64(e, base+no)
			binary.LittleEndian.PutUint64(e[8:], base+do)
		} else {
			binary.LittleEndian.PutUint32(e, uint32(base+no))
			binary.LittleEndian.PutUint32(e[4:], uint32(base+do))
		}
		binary.LittleEndian.PutUint32(e[2*tkPtr+4:], state)
		binary.LittleEndian.PutUint32(e[2*tkPtr+28:], pid)
		binary.LittleEndian.PutUint32(e[2*tkPtr+8:], 5)
	}
	put(0, "Spooler", "Диспетчер печати", 4, 1234)
	put(1, "wuauserv", "Windows Update", 1, 0)
	got := tkParseSvc(append(buf, strs...), base, n)
	if len(got) != 2 || got[0] != (tkSvc{"Spooler", "Диспетчер печати", 4, 1234, 5}) || got[1].Display != "Windows Update" || got[1].State != 1 {
		t.Fatalf("%+v", got)
	}
	if tkParseSvc(buf[:10], base, 2) != nil || tkSvcEntrySize != 2*tkPtr+36+(tkPtr-(2*tkPtr+36)%tkPtr)%tkPtr {
		t.Fatal("bounds/size")
	}
}

func TestTkParseNet(t *testing.T) {
	row := make([]byte, 24)
	binary.LittleEndian.PutUint32(row, 5)
	copy(row[4:], []byte{192, 168, 1, 5})
	row[8], row[9] = 0xC3, 0x50
	copy(row[12:], []byte{8, 8, 4, 4})
	row[16], row[17] = 0x01, 0xBB
	binary.LittleEndian.PutUint32(row[20:], 777)
	buf := append([]byte{1, 0, 0, 0}, row...)
	c := tkParseTCP(buf, false)
	if len(c) != 1 || c[0].LAddr != "192.168.1.5" || c[0].LPort != 50000 || c[0].RAddr != "8.8.4.4" || c[0].RPort != 443 || c[0].PID != 777 || c[0].State != 5 {
		t.Fatalf("%+v", c)
	}
	r6 := make([]byte, 56)
	r6[15] = 1
	r6[20], r6[21] = 0x1F, 0x90
	r6[39] = 1
	r6[44], r6[45] = 0x00, 0x50
	binary.LittleEndian.PutUint32(r6[48:], 2)
	binary.LittleEndian.PutUint32(r6[52:], 42)
	c = tkParseTCP(append([]byte{1, 0, 0, 0}, r6...), true)
	if len(c) != 1 || c[0].LAddr != "::1" || c[0].LPort != 8080 || c[0].RPort != 80 || c[0].State != 2 || c[0].PID != 42 {
		t.Fatalf("%+v", c)
	}
	u := make([]byte, 12)
	u[4], u[5] = 0x14, 0xE9
	binary.LittleEndian.PutUint32(u[8:], 9)
	cu := tkParseUDP(append([]byte{1, 0, 0, 0}, u...), false)
	if len(cu) != 1 || !cu[0].UDP || cu[0].LPort != 5353 || cu[0].PID != 9 {
		t.Fatalf("%+v", cu)
	}
	if tkParseTCP([]byte{9, 0, 0, 0, 1}, false) != nil || tkParseUDP(nil, true) != nil {
		t.Fatal("short buffers")
	}
}

func TestTkNetGroups(t *testing.T) {
	conns := []tkConn{{PID: 1, State: 5}, {PID: 1, State: 5}, {PID: 2, State: 5}, {PID: 3, State: 2, LPort: 80}, {PID: 1, State: 11}, {PID: 0, State: 5}, {PID: 3, UDP: true}}
	g := tkNetGroups(conns, map[int]string{1: "chrome.exe", 2: "Chrome.exe", 3: "nginx.exe"})
	if len(g) != 2 || g[0].Name != "chrome.exe" || g[0].Conns != 3 || len(g[0].PIDs) != 2 || g[1].Ports != 2 || g[1].Conns != 0 {
		t.Fatalf("%+v", g)
	}
	if e := tkEndpoint("2a00:1450:4001:81a:0:0:0:200e", 443, 26); utf8.RuneCountInString(e) > 26 || !strings.HasSuffix(e, ":443") {
		t.Fatal(e)
	}
}

func TestTkSvcGuard(t *testing.T) {
	for _, n := range []string{"RpcSs", "DcomLaunch", "LSM", "SamSs", "EventLog", "Winmgmt", "PlugPlay", "Power", "BFE", "mpssvc", "WinDefend", "CryptSvc", "Dhcp", "Dnscache", "nsi"} {
		if c, _ := tkSvcGuard(n); !c {
			t.Errorf("%s not critical", n)
		}
	}
	if c, w := tkSvcGuard("WlanSvc"); c || w == "" {
		t.Fatal("wlan: warn only")
	}
	if c, w := tkSvcGuard("Schedule"); c || w == "" {
		t.Fatal("schedule: warn only")
	}
	if c, w := tkSvcGuard("Spooler"); c || w != "" {
		t.Fatal("spooler free")
	}
}

func tkFake(t *testing.T, elevated bool) {
	oScan, oSvcs, oSvcOf, oNet, oIO, oCnt, oEl, oProcs := tkScan, tkSvcs, tkSvcOf, tkNetRows, tkIO, tkCounts, tkElevated, prProcs
	t.Cleanup(func() {
		tkScan, tkSvcs, tkSvcOf, tkNetRows, tkIO, tkCounts, tkElevated, prProcs = oScan, oSvcs, oSvcOf, oNet, oIO, oCnt, oEl, oProcs
		tkStCache, tkSvcFilter = nil, ""
	})
	tkStCache = nil
	tkElevated = func() bool { return elevated }
	tkScan = func() []tkStartup {
		var l []tkStartup
		for i := 0; i < 11; i++ {
			l = append(l, tkStartup{Name: fmt.Sprintf("Программа-%02d-%s", i, strings.Repeat("я", 40)), Cmd: `"C:\x\a.exe" ` + strings.Repeat("-z ", 80),
				Src: "Registry, all users", Hive: "HKLM", Kind: "Run", Path: `C:\x\a.exe`, Enabled: i%2 == 0})
		}
		return append(l, tkStartup{Name: "RemoTool", Cmd: `C:\RemoTool.exe`, Src: "Registry, current user", Hive: "HKCU", Kind: "Run", Enabled: true},
			tkStartup{Name: `Лог\Задание`, Src: "Task Scheduler, at logon", Kind: "Task", RO: true, Enabled: true})
	}
	tkSvcs = func() []tkSvc {
		var l []tkSvc
		for i := 0; i < 20; i++ {
			l = append(l, tkSvc{Name: fmt.Sprintf("Svc%d", i), Display: fmt.Sprintf("Служба номер %d %s", i, strings.Repeat("ы", 50)), State: uint32(1 + 3*(i%2)), Accepts: map[bool]uint32{true: 0, false: 1}[i == 5]})
		}
		return append(l, tkSvc{Name: "RpcSs", Display: "Вызов RPC", State: 4, Accepts: 1}, tkSvc{Name: "Dnscache", Display: "DNS", State: 1})
	}
	tkSvcOf = func(string) tkSvcDetail {
		return tkSvcDetail{Start: 2, Delayed: true, Desc: strings.Repeat("описание ", 60), OK: true}
	}
	tkNetRows = func() (tcp, udp []tkConn) {
		for i := 0; i < 30; i++ {
			tcp = append(tcp, tkConn{PID: 10, State: 5, RAddr: "2a00:1450:4001:81a:0:0:0:200e", RPort: 443})
		}
		for p := 11; p < 30; p++ {
			tcp = append(tcp, tkConn{PID: p, State: 5, RAddr: "1.2.3.4", RPort: 80}, tkConn{PID: p, State: 2, LPort: uint16(p)})
		}
		return tcp, []tkConn{{PID: 10, UDP: true, LPort: 5353}}
	}
	tkIO = func(int) (uint64, uint64, bool) { return 5 << 20, 1 << 20, true }
	tkCounts = func() (int, int, int) { return 200, 3000, 90000 }
	prProcs = func() []ProcInfo {
		l := []ProcInfo{{PID: 10, Name: "chrome.exe"}}
		for p := 11; p < 30; p++ {
			l = append(l, ProcInfo{PID: p, Name: fmt.Sprintf("app%d.exe", p)})
		}
		return l
	}
}

func tkCheckRows(t *testing.T, arg string, rows kbRows) {
	t.Helper()
	for _, r := range rows {
		for _, b := range r {
			if len(b["callback_data"]) > 64 {
				t.Errorf("%s: callback %q", arg, b["callback_data"])
			}
			if len(r) > 1 && utf8.RuneCountInString(b["text"]) > 12 {
				t.Errorf("%s: label %q", arg, b["text"])
			}
			if len(r) == 1 && utf8.RuneCountInString(b["text"]) > 44 {
				t.Errorf("%s: wide label %q", arg, b["text"])
			}
		}
	}
	if !strings.Contains(kbJSON(rows[len(rows)-1:]), "p:home") {
		t.Errorf("%s: no way home", arg)
	}
}

func TestTkScreensFit(t *testing.T) {
	tkFake(t, false)
	tkSvcFilter = strings.Repeat("я", 40)
	args := []string{"", "pf", "su:0", "su:1", "su:99", "sv:0:r", "sv:1:a", "sv:2:s", "sv:99:x", "nw:0", "nw:1", "nw:99", "nc:10", "nc:11", "nc:99999", "sc:zzz", "sd:zzz"}
	for _, e := range tkStartups() {
		args = append(args, "sc:"+e.id())
	}
	for _, s := range tkSvcs() {
		args = append(args, "sd:"+tkID(s.Name))
	}
	for _, el := range []bool{false, true} {
		tkElevated = func() bool { return el }
		for _, a := range args {
			text, rows := tkScreen(a)
			if text == "" || len(rows) == 0 {
				t.Fatal(a)
			}
			tkCheckRows(t, a, rows)
			for _, l := range strings.Split(text, "<pre>") {
				pre, _, ok := strings.Cut(l, "</pre>")
				if !ok {
					continue
				}
				for _, line := range strings.Split(pre, "\n") {
					if utf8.RuneCountInString(line) > 32+8 {
						t.Errorf("%s: pre line too long: %q", a, line)
					}
				}
			}
		}
	}
	_, rows := tkScreen("su:0")
	if len(rows) != prPerPage+3 || len(rows[0]) != 5 {
		t.Fatalf("rows %d", len(rows))
	}
	for _, p := range []string{"sv:0:r", "nw:0"} {
		if _, r := tkScreen(p); len(r) < 3 {
			t.Fatal(p)
		}
	}
}

func TestTkPerfLines(t *testing.T) {
	if l := tkBarLine("CPU", 100, strings.Repeat("▇", 12)); utf8.RuneCountInString(l) > 32 {
		t.Fatal(l)
	}
	text, _ := tkPerf()
	if !strings.Contains(text, "CPU") {
		t.Fatal(text)
	}
}

func TestTkCardsAndButtons(t *testing.T) {
	tkFake(t, false)
	var ours, machine tkStartup
	for _, e := range tkStartups() {
		if e.ours() {
			ours = e
		} else if e.machine() && e.Enabled {
			machine = e
		}
	}
	_, rows := tkScreen("sc:" + machine.id())
	if strings.Contains(kbJSON(rows), "tk:t:") {
		t.Fatal("machine entry without admin must not toggle")
	}
	if got := tkButton(1, "t:"+machine.id()); !strings.Contains(got, "Administrator") {
		t.Fatal(got)
	}
	text, rows := tkScreen("sc:" + ours.id())
	if !strings.Contains(kbJSON(rows), "tk:t:") || !strings.Contains(text, "RemoTool") {
		t.Fatal(text)
	}
	text, rows = tkScreen("sd:" + tkID("RpcSs"))
	if strings.Contains(kbJSON(rows), "tk:v:") || !strings.Contains(text, "administrator") {
		t.Fatal("no admin: no service buttons")
	}
	tkElevated = func() bool { return true }
	_, rows = tkScreen("sd:" + tkID("RpcSs"))
	if strings.Contains(kbJSON(rows), "tk:v:x:") {
		t.Fatal("critical service must have no stop")
	}
	if got := tkButton(1, "v:x:"+tkID("RpcSs")); !strings.Contains(got, "cannot") {
		t.Fatal(got)
	}
	_, rows = tkScreen("sd:" + tkID("Dnscache"))
	if !strings.Contains(kbJSON(rows), "tk:v:s:") {
		t.Fatal("stopped critical service may start")
	}
	_, rows = tkScreen("sd:" + tkID("Svc3"))
	if !strings.Contains(kbJSON(rows), "tk:v:x:") || !strings.Contains(kbJSON(rows), "tk:v:r:") {
		t.Fatal("running normal service: stop/restart")
	}
	text, rows = tkScreen("sd:" + tkID("Svc5"))
	if strings.Contains(kbJSON(rows), "tk:v:x:") || strings.Contains(kbJSON(rows), "tk:v:r:") || !strings.Contains(text, "does not accept") {
		t.Fatal("service without SERVICE_ACCEPT_STOP must hide stop/restart")
	}
	if got := tkButton(1, "v:x:"+tkID("Svc5")); !strings.Contains(got, "does not accept") {
		t.Fatal(got)
	}
}

func TestTkSvcStartMode(t *testing.T) {
	tkFake(t, true)
	var set []uint32
	o := tkSvcStart
	tkSvcStart = func(n string, s uint32) string { set = append(set, s); return "" }
	defer func() { tkSvcStart = o }()
	handMu.Lock()
	defer handMu.Unlock()
	_, rows := tkScreen("sd:" + tkID("Svc3"))
	for _, k := range []string{"tk:m:a:", "tk:m:m:", "tk:m:d:"} {
		if !strings.Contains(kbJSON(rows), k) {
			t.Fatal("no", k)
		}
	}
	if got := tkButton(1, "m:d:"+tkID("RpcSs")); !strings.Contains(got, "cannot") || len(set) != 0 {
		t.Fatal("critical service must not be disabled", got)
	}
	if got := tkButton(1, "m:m:"+tkID("Svc3")); !strings.Contains(got, "Manual") || len(set) != 1 || set[0] != 3 {
		t.Fatal(got, set)
	}
	tkElevated = func() bool { return false }
	if got := tkButton(1, "m:a:"+tkID("Svc3")); !strings.Contains(got, "Administrator") || len(set) != 1 {
		t.Fatal(got)
	}
	_, rows = tkScreen("sd:" + tkID("Svc3"))
	if strings.Contains(kbJSON(rows), "tk:m:") {
		t.Fatal("start-mode buttons need admin")
	}
}

func TestTkPagination(t *testing.T) {
	tkFake(t, true)
	all := tkSvcs()
	if n := len(tkSvcFilterList(all, "a", "")); n != 22 {
		t.Fatal(n)
	}
	if n := len(tkSvcFilterList(all, "r", "")); n != 11 {
		t.Fatal(n)
	}
	if n := len(tkSvcFilterList(all, "s", "dns")); n != 1 {
		t.Fatal(n)
	}
	if p, c := prPages(22, 9); p != 3 || c != 2 {
		t.Fatal(p, c)
	}
}

func TestTkSvcRunNoRedrawAway(t *testing.T) {
	f := fake(t)
	tkFake(t, true)
	release := make(chan struct{})
	o := tkSvcDo
	tkSvcDo = func(string, string) string { <-release; return "started" }
	defer func() { tkSvcDo = o }()
	handMu.Lock()
	oldC, oldS := panelChat, panelScreen
	defer func() { handMu.Lock(); panelChat, panelScreen = oldC, oldS; handMu.Unlock() }()
	got := tkButton(1, "v:s:"+tkID("Svc3"))
	panelChat, panelScreen = 1, "home"
	handMu.Unlock()
	if !strings.Contains(got, "Starting") {
		t.Fatal(got)
	}
	close(release)
	for i := 0; ; i++ {
		_, calls := f.snapshot()
		if slices.ContainsFunc(calls, func(v url.Values) bool { return strings.Contains(v.Get("text"), "started") }) {
			break
		}
		if i > 200 {
			t.Fatal("no result")
		}
		time.Sleep(10 * time.Millisecond)
	}
	handMu.Lock()
	scr := panelScreen
	handMu.Unlock()
	if scr != "home" {
		t.Fatal("pulled back to the card:", scr)
	}
}

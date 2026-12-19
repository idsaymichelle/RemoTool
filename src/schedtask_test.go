package main

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func tsDecode(t *testing.T, b []byte) string {
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xFE || len(b)%2 != 0 {
		t.Fatal("no UTF-16LE BOM or odd length")
	}
	u := make([]uint16, 0, len(b)/2)
	for i := 2; i < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(u))
}

type tsDoc struct {
	Version    string `xml:"version,attr"`
	Desc       string `xml:"RegistrationInfo>Description"`
	LogonUser  string `xml:"Triggers>LogonTrigger>UserId"`
	LogonDelay string `xml:"Triggers>LogonTrigger>Delay"`
	Start      string `xml:"Triggers>TimeTrigger>StartBoundary"`
	Interval   string `xml:"Triggers>TimeTrigger>Repetition>Interval"`
	Duration   string `xml:"Triggers>TimeTrigger>Repetition>Duration"`
	PUser      string `xml:"Principals>Principal>UserId"`
	LogonType  string `xml:"Principals>Principal>LogonType"`
	RunLevel   string `xml:"Principals>Principal>RunLevel"`
	Policy     string `xml:"Settings>MultipleInstancesPolicy"`
	Limit      string `xml:"Settings>ExecutionTimeLimit"`
	Hidden     string `xml:"Settings>Hidden"`
	Battery    string `xml:"Settings>DisallowStartIfOnBatteries"`
	RestartInt string `xml:"Settings>RestartOnFailure>Interval"`
	RestartCnt string `xml:"Settings>RestartOnFailure>Count"`
	Cmd        string `xml:"Actions>Exec>Command"`
	Dir        string `xml:"Actions>Exec>WorkingDirectory"`
}

func TestTsTaskXML(t *testing.T) {
	now := time.Date(2026, 12, 2, 9, 5, 7, 0, time.UTC)
	exe := `C:\Users\A&B <x>\RemoTool.exe`
	dir := `C:\Users\A&B <x>`
	raw := tsTaskXML(`PC\A&B`, exe, dir, now, false, false)
	s := tsDecode(t, raw)
	if !strings.HasPrefix(s, `<?xml version="1.0" encoding="UTF-16"?>`) || !strings.Contains(s, "PC remote control") {
		t.Fatal("header/description")
	}
	if strings.Contains(s, "A&B <x>") {
		t.Fatal("the path is not escaped")
	}
	d := xml.NewDecoder(bytes.NewReader([]byte(s)))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	var v tsDoc
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{
		"version": {v.Version, "1.3"}, "logonUser": {v.LogonUser, `PC\A&B`}, "delay": {v.LogonDelay, "PT15S"},
		"start": {v.Start, "2026-12-02T09:05:07"}, "interval": {v.Interval, "PT1M"}, "duration": {v.Duration, ""},
		"puser": {v.PUser, `PC\A&B`}, "ltype": {v.LogonType, "InteractiveToken"},
		"rl": {v.RunLevel, "LeastPrivilege"}, "policy": {v.Policy, "IgnoreNew"}, "limit": {v.Limit, "PT0S"},
		"hidden": {v.Hidden, "true"}, "battery": {v.Battery, "false"}, "rint": {v.RestartInt, "PT1M"},
		"rcnt": {v.RestartCnt, "10"}, "cmd": {v.Cmd, exe}, "dir": {v.Dir, dir},
	}
	for k, p := range want {
		if p[0] != p[1] {
			t.Errorf("%s: %q != %q", k, p[0], p[1])
		}
	}
	if !strings.Contains(s, `<Principal id="Author">`) || !strings.Contains(s, `<Actions Context="Author">`) {
		t.Error("id/Context Author")
	}
	if strings.Contains(s, "SessionUnlock") {
		t.Error("unlock trigger without unlock=true")
	}
	if v.Desc != "RemoTool — PC remote control through Telegram" {
		t.Errorf("desc %q", v.Desc)
	}
}

func TestTsTaskXMLUnlock(t *testing.T) {
	now := time.Date(2026, 12, 2, 9, 5, 7, 0, time.UTC)
	s := tsDecode(t, tsTaskXML(`PC\A`, `C:\r.exe`, `C:\`, now, true, true))
	var v struct {
		Unlock []struct {
			State string `xml:"StateChange"`
			User  string `xml:"UserId"`
			On    string `xml:"Enabled"`
		} `xml:"Triggers>SessionStateChangeTrigger"`
		Level   string `xml:"Principals>Principal>RunLevel"`
		Battery string `xml:"Settings>StopIfGoingOnBatteries"`
		Limit   string `xml:"Settings>ExecutionTimeLimit"`
		Policy  string `xml:"Settings>MultipleInstancesPolicy"`
		Logon   string `xml:"Triggers>LogonTrigger>Delay"`
		Repeat  string `xml:"Triggers>TimeTrigger>Repetition>Interval"`
	}
	d := xml.NewDecoder(strings.NewReader(s))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	if len(v.Unlock) != 1 || v.Unlock[0].State != "SessionUnlock" || v.Unlock[0].User != `PC\A` || v.Unlock[0].On != "true" {
		t.Fatalf("%+v", v.Unlock)
	}
	if v.Level != "HighestAvailable" || v.Battery != "false" || v.Limit != "PT0S" || v.Policy != "IgnoreNew" || v.Logon != "PT15S" || v.Repeat != "PT1M" {
		t.Fatalf("%+v", v)
	}
}

func TestTsUninstallBatASCII(t *testing.T) {
	for _, keep := range []bool{false, true} {
		s := tsUninstallBat("1234", keep, true, true, true)
		for i := 0; i < len(s); i++ {
			if s[i] >= 0x80 {
				t.Fatalf("non-ASCII byte in the script at %d: paths must travel in env vars", i)
			}
		}
		for _, w := range []string{"%RT_EXE%", "%RT_DIR%", "%RT_DATA%", "%RT_FILES%", "PID eq 1234", `del /f /q "%~f0"`, "netsh.exe", "update.state"} {
			if !strings.Contains(s, w) {
				t.Fatal("missing", w)
			}
		}
		if strings.Contains(s, ".env\"") == keep {
			t.Fatal(".env kept =", keep)
		}
		if strings.Contains(s, "chcp") {
			t.Fatal("no code page games")
		}
	}
}

func TestTsUninstallLeft(t *testing.T) {
	if uninstallLeft(nil, false, false) != "" {
		t.Fatal("nothing left must be silent")
	}
	got := uninstallLeft([]string{`\RemoTool\Autostart`}, true, true)
	for _, w := range []string{"NOT removed", `\RemoTool\Autostart`, "registry", "Startup folder", "administrator"} {
		if !strings.Contains(got, w) {
			t.Fatal("missing", w, got)
		}
	}
}

func TestTsJoinUser(t *testing.T) {
	if tsJoinUser("PC", "Иван") != `PC\Иван` || tsJoinUser("", "u") != "u" || tsJoinUser("PC", "") != "" {
		t.Fatal("join")
	}
}

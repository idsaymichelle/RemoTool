package main

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func dmFake(t *testing.T, devs []dmDev) {
	t.Helper()
	oldL, oldE, oldH, oldA := dmListFn, dvElevated, dm.hidden, dmAsync
	dmAsync = false
	dmListFn = func(bool) []dmDev { return devs }
	dm.mu.Lock()
	dm.loaded = false
	dm.mu.Unlock()
	t.Cleanup(func() {
		dmListFn, dvElevated, dm.hidden, dmAsync = oldL, oldE, oldH, oldA
		dm.mu.Lock()
		dm.loaded, dm.devs = false, nil
		dm.mu.Unlock()
	})
}

func dmFakeDevs() []dmDev {
	var d []dmDev
	for i := 0; i < 20; i++ {
		d = append(d, dmDev{ID: strings.Repeat(`USB\VID_1234&PID_5678\`, 5) + fmt.Sprint(i), Name: fmt.Sprintf("Device %02d", i),
			Class: []string{"Net", "USB", "Keyboard", ""}[i%4], Present: i != 7, Problem: []uint32{0, 22, 28, 0}[i%4]})
	}
	return d
}

func dmCheck(t *testing.T, name string, rows kbRows) {
	t.Helper()
	for _, r := range rows {
		for _, b := range r {
			n := utf8.RuneCountInString(b["text"])
			if (len(r) > 1 && n > 12) || n > 32 || len(r) > 3 {
				t.Errorf("%s: label %q (%d) in a row of %d", name, b["text"], n, len(r))
			}
			if cd := "p:" + b["callback_data"]; len(b["callback_data"]) > 64 || b["callback_data"] == "" || len(cd) > 64+2 {
				t.Errorf("%s: callback %q", name, b["callback_data"])
			}
		}
	}
	if last := rows[len(rows)-1]; len(last) != 3 || last[0]["callback_data"] != "p:back" {
		if last[0]["callback_data"] != "p:back" {
			t.Errorf("%s: the last row is not nav", name)
		}
	}
}

func TestDevicesScreens(t *testing.T) {
	dmFake(t, dmFakeDevs())
	for _, el := range []bool{false, true} {
		dvElevated = func() bool { return el }
		for _, hid := range []bool{false, true} {
			dmSetHidden(hid)
			for _, id := range []string{"dev", "dv:radio", "dv:net", "dv:guide", "dv:help", "dv:dm", "dv:l:Net:0", "dv:l:_:9", "dv:l:Nope:0",
				"dv:pr:0", "dv:pr:5", "dv:s:0", "dv:x:0:aaaaaa", "dv:x:99:aaaaaa"} {
				text, rows := renderScreen(id)
				dmCheck(t, fmt.Sprintf("%s el=%v", id, el), rows)
				if utf8.RuneCountInString(text) > 3900 {
					t.Errorf("%s: the text is too long", id)
				}
			}
		}
	}
	dmSetHidden(true)
	dvElevated = func() bool { return false }
	d := dmDevices(false)[3]
	text, rows := dmCardScreen("3", dmHash(d.ID))
	dmCheck(t, "card", rows)
	for _, s := range []string{"State", "Driver", "<code>"} {
		if !strings.Contains(text, s) {
			t.Errorf("the card has no %q", s)
		}
	}
	if !strings.Contains(text, "required") && !strings.Contains(text, "administrator") {
		t.Error("no admin hint")
	}
}

func TestDmCallbackLengths(t *testing.T) {
	long := strings.Repeat("W", 32)
	devs := []dmDev{{ID: `PCI\X`, Name: "n", Class: long, Present: true}}
	dmFake(t, devs)
	for _, cd := range []string{"p:dv:l:" + dmClassKey(long) + ":99", "dv:pg:l:" + dmClassKey(long) + ":99", "dv:t:99999:" + dmHash("x") + ":off", "p:dv:x:99999:" + dmHash("x")} {
		if len(cd) > 64 {
			t.Errorf("%q: %d bytes", cd, len(cd))
		}
	}
}

func TestDevicesAdminToast(t *testing.T) {
	dmFake(t, []dmDev{{ID: `PCI\A`, Name: "n", Class: "Net", Present: true}})
	dvElevated = func() bool { return false }
	if got := dvButton(1, "bt"); got != dvAdminToast {
		t.Error(got)
	}
	h := dmHash(`PCI\A`)
	if got := dvButton(1, "t:0:"+h+":off"); got != dvAdminToast {
		t.Error(got)
	}
	if got := dvButton(1, "t:0:zzzzzz:off"); !strings.Contains(got, "outdated") {
		t.Error(got)
	}
	dvElevated = func() bool { return true }
	if got := dvButton(1, "t:0:"+h+":off"); !strings.Contains(got, "network adapter") {
		t.Errorf("network protection: %q", got)
	}
}

func dvPendingFind(frag string) (string, func()) {
	handMu.Lock()
	defer handMu.Unlock()
	for k, c := range pending {
		if strings.Contains(c.q, frag) {
			return k, c.f
		}
	}
	return "", nil
}

func TestDvRadioOffAsks(t *testing.T) {
	fake(t)
	old := dvRadio
	t.Cleanup(func() { dvRadio = old; handMu.Lock(); clear(pending); handMu.Unlock() })
	var calls []string
	dvRadio = func(air bool, arg string) string {
		calls = append(calls, fmt.Sprint(air, arg))
		if air {
			return "✈️ Airplane mode is off"
		}
		return "✅ 📶 Wi-Fi radio\nIntel: on"
	}
	for _, act := range []string{"wifi", "air"} {
		calls = nil
		handMu.Lock()
		got := dvButton(1, act)
		handMu.Unlock()
		if got != "" || len(calls) != 1 || !strings.HasSuffix(calls[0], "status") {
			t.Errorf("%s: %q %v", act, got, calls)
		}
		if act == "wifi" {
			if k, _ := dvPendingFind("Turn off Wi-Fi"); k == "" {
				t.Error("no confirmation for Wi-Fi")
			}
		}
	}
	if k, _ := dvPendingFind("Turn off Wi-Fi"); k != "" {
		t.Error("the Wi-Fi question must be withdrawn by the next one")
	}
	if k, _ := dvPendingFind("airplane mode"); k == "" {
		t.Error("no confirmation for airplane mode")
	}
}

func TestDvRadioOffArms(t *testing.T) {
	old := dvRadio
	t.Cleanup(func() {
		dvRadio = old
		dvMu.Lock()
		if dvTimer != nil {
			dvTimer.Stop()
			dvTimer = nil
		}
		dvSaved = dvNetState{}
		dvMu.Unlock()
	})
	dvRadio = func(air bool, arg string) string {
		return "✈️ Airplane mode is on: Wi-Fi and Bluetooth are turned off"
	}
	r := radioOff(true, 10)
	dvMu.Lock()
	ok := dvSaved.Air && dvSaved.At > 0 && dvTimer != nil
	dvMu.Unlock()
	if !ok || !strings.Contains(r, "10 min") {
		t.Fatal(r, dvSaved)
	}
}

func TestDmToggleOffHandMu(t *testing.T) {
	f := fake(t)
	dmFake(t, []dmDev{{ID: `PCI\A`, Name: "NetCard", Class: "Media", Present: true, Started: true}})
	dvElevated = func() bool { return true }
	oldSet := dmSetFn
	release := make(chan struct{})
	done := make(chan struct{})
	dmSetFn = func(string, bool) error { <-release; close(done); return nil }
	t.Cleanup(func() { dmSetFn = oldSet })
	handMu.Lock()
	dvButton(1, "t:0:"+dmHash(`PCI\A`)+":off")
	handMu.Unlock()
	k, fn := dvPendingFind("NetCard")
	if fn == nil {
		t.Fatal("no confirmation")
	}
	ret := make(chan struct{})
	go func() {
		handMu.Lock()
		fn()
		handMu.Unlock()
		close(ret)
	}()
	select {
	case <-ret:
	case <-time.After(2 * time.Second):
		t.Fatal("the confirmation waits for the CM API under handMu")
	}
	handMu.Lock()
	delete(pending, k)
	handMu.Unlock()
	close(release)
	<-done
	for i := 0; ; i++ {
		_, calls := f.snapshot()
		if slices.ContainsFunc(calls, func(v url.Values) bool { return strings.Contains(v.Get("text"), "Done: NetCard") }) {
			break
		}
		if i > 200 {
			t.Fatal("no result")
		}
		time.Sleep(10 * time.Millisecond)
	}
	handMu.Lock()
	handMu.Unlock()
}

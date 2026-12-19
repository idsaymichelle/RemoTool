package main

import (
	"strings"
	"testing"
)

func TestDmProblemInfo(t *testing.T) {
	for _, c := range []uint32{1, 3, 10, 12, 14, 18, 19, 21, 22, 24, 28, 31, 39, 43, 45, 52, 77} {
		w, h := dmProblemInfo(c)
		if w == "" || h == "" {
			t.Errorf("code %d has no text", c)
		}
	}
	if w, _ := dmProblemInfo(77); !strings.Contains(w, "77") {
		t.Error("an unknown code must be named")
	}
	if s, _ := dmStatus(dmDev{Present: true}); s != "Working normally" {
		t.Error(s)
	}
	if s, _ := dmStatus(dmDev{Present: true, Problem: 22}); s != "Turned off" {
		t.Error(s)
	}
	if s, h := dmStatus(dmDev{Present: true, Problem: 28}); !strings.Contains(s, "code 28") || h == "" {
		t.Error(s, h)
	}
	if s, _ := dmStatus(dmDev{}); !strings.Contains(s, "Not connected") {
		t.Error(s)
	}
}

func TestDmClasses(t *testing.T) {
	if dmClassTitle("Net") != "Network adapters" || dmClassTitle("DISPLAY") != "Display adapters" || dmClassTitle("") != "Other devices" || dmClassTitle("Foo") != "Foo" {
		t.Error("class titles")
	}
	cs := dmClasses([]dmDev{{Class: ""}, {Class: "Net", Present: true, Problem: 28}, {Class: "net"}, {Class: "Display"}})
	if len(cs) != 3 || cs[2].Class != "" || cs[0].Title != "Display adapters" || cs[1].Count != 2 || cs[1].Prob != 1 {
		t.Errorf("%+v", cs)
	}
	if dmClassFromKey(dmClassKey("")) != "" || dmClassFromKey(dmClassKey("Net")) != "Net" {
		t.Error("class key")
	}
}

func TestDmPage(t *testing.T) {
	for _, c := range []struct{ n, page, from, to, pages, pg int }{
		{0, 0, 0, 0, 0, 0}, {5, 0, 0, 5, 1, 0}, {8, 0, 0, 8, 1, 0}, {9, 1, 8, 9, 2, 1}, {20, 9, 16, 20, 3, 2}, {20, -3, 0, 8, 3, 0},
	} {
		f, to, pages, pg := dmPage(c.n, c.page)
		if f != c.from || to != c.to || pages != c.pages || pg != c.pg {
			t.Errorf("%+v: %d %d %d %d", c, f, to, pages, pg)
		}
	}
}

func TestDmGuard(t *testing.T) {
	devs := []dmDev{
		{ID: `USB\K1`, Class: "Keyboard", Present: true}, {ID: `USB\K2`, Class: "Keyboard", Present: true, Problem: 22},
		{ID: `USB\M1`, Class: "Mouse", Present: true}, {ID: `USB\M2`, Class: "Mouse", Present: true},
		{ID: `PCI\N1`, Class: "Net", Present: true}, {ID: `ROOT\V1`, Class: "Net", Present: true}, {ID: `SWD\V2`, Class: "Net", Present: true},
		{ID: `ACPI\CPU`, Class: "Processor", Present: true}, {ID: `SCSI\D`, Class: "DiskDrive", Present: true},
	}
	if dmGuard(devs, devs[0]) == "" {
		t.Error("last keyboard")
	}
	if dmGuard(devs, devs[2]) != "" {
		t.Error("the mouse is not the last one")
	}
	if dmGuard(devs, devs[4]) == "" {
		t.Error("the only physical network adapter (virtual ones do not count)")
	}
	if dmGuard(devs, devs[5]) != "" {
		t.Error("a virtual adapter is allowed")
	}
	two := append(append([]dmDev(nil), devs...), dmDev{ID: `PCI\N2`, Class: "Net", Present: true})
	if dmGuard(two, two[4]) == "" {
		t.Error("a physical adapter is not allowed even if there is a second one (Wi-Fi + disabled cable)")
	}
	if dmGuard(devs, devs[7]) == "" || dmGuard(devs, devs[8]) == "" {
		t.Error("system classes")
	}
}

func TestDmSearchAndHash(t *testing.T) {
	devs := []dmDev{{ID: `PCI\A`, Name: "Realtek Audio", Class: "MEDIA"}, {ID: `USB\B`, Name: "Pointer", Class: "Mouse", Provider: "Logitech"}}
	if len(dmSearch(devs, "REALTEK")) != 1 || len(dmSearch(devs, "mice")) != 1 || len(dmSearch(devs, "logi")) != 1 || dmSearch(devs, "  ") != nil {
		t.Error("search")
	}
	if dmHash(`pci\a`) != dmHash(`PCI\A`) || len(dmHash("x")) != 6 {
		t.Error("hash")
	}
	if s := dmShortID(strings.Repeat("A", 100)); len([]rune(s)) > 48 || !strings.Contains(s, "…") {
		t.Error(s)
	}
}

func TestDmVisible(t *testing.T) {
	devs := []dmDev{{Present: true}, {Present: false}}
	if len(dmVisible(devs, false)) != 1 || len(dmVisible(devs, true)) != 2 {
		t.Error("hidden")
	}
}

package main

import (
	"strings"
	"testing"
	"time"
)

func TestCfgAutoSigUnchangedForOldConfigs(t *testing.T) {
	c := &exeConfig{Name: "a.exe", AutoLvl: 2, NoAuto: true}
	if got := cfgAutoSig(c); got != "a.exe||2|true|false" {
		t.Fatal(got)
	}
	c.AutoM = 3
	if got := cfgAutoSig(c); got != "a.exe||2|true|false|3" {
		t.Fatal(got)
	}
}

func TestPcUniqueName(t *testing.T) {
	r := pcReg{PCs: []pcEntry{{ID: "a", Name: "Home"}, {ID: "b", Name: "Home Office"}}}
	if got := pcUniqueName(r, "c", "Work", "HOST"); got != "Work" {
		t.Fatal(got)
	}
	if got := pcUniqueName(r, "c", "home", "Office"); got != "home 2" {
		t.Fatal(got)
	}
	if got := pcUniqueName(r, "c", "Home", "DESK"); got != "Home DESK" {
		t.Fatal(got)
	}
	if got := pcUniqueName(r, "a", "Home", "DESK"); got != "Home" {
		t.Fatal(got)
	}
	long := strings.Repeat("x", 24)
	r.PCs = append(r.PCs, pcEntry{ID: "d", Name: long})
	if got := pcUniqueName(r, "c", long, long); len([]rune(got)) > 24 || got == long {
		t.Fatal(got)
	}
}

func TestRunOfferById(t *testing.T) {
	fake(t)
	handMu.Lock()
	defer handMu.Unlock()
	runPend = map[string]runOfferT{}
	runOffer(42, 100, "dir")
	runOffer(42, 101, "shutdown /s")
	if len(runPend) != 2 {
		t.Fatal(runPend)
	}
	var first string
	for id, p := range runPend {
		if p.text == "dir" {
			first = id
		}
	}
	if res := extButtons["ro"](42, "x:"+first); res != "Cancelled" {
		t.Fatal(res)
	}
	if _, left := runPend[first]; left || len(runPend) != 1 {
		t.Fatal("the other offer must stay", runPend)
	}
	for id, p := range runPend {
		p.at = time.Now().Add(-11 * time.Minute)
		runPend[id] = p
		if res := extButtons["ro"](42, "cmd:"+id); res != "Cancelled" {
			t.Fatal("an expired offer ran:", res)
		}
	}
	runOffer(42, 102, "echo 1")
	for id := range runPend {
		if res := extButtons["ro"](7, "cmd:"+id); res != "Cancelled" {
			t.Fatal("another chat ran the offer")
		}
	}
}

func TestFileOfferButtons(t *testing.T) {
	fake(t)
	handMu.Lock()
	defer handMu.Unlock()
	fileOffers, fileBatch = map[string]fileOfferT{}, map[int64]*fileOfferT{}
	fileOffer(42, incoming{fileID: "f1", name: "setup.exe", size: 10}, "C:\\x")
	fileOfferFlush(42)
	fileOffer(42, incoming{fileID: "f2", name: "notes.txt", size: 10}, "C:\\x")
	fileOfferFlush(42)
	if len(fileOffers) != 2 {
		t.Fatal(fileOffers)
	}
	fileOffer(42, incoming{fileID: "f3", name: "a.exe", size: 1}, "C:\\x")
	fileOffer(42, incoming{fileID: "f4", name: "b.txt", size: 1}, "C:\\x")
	fileOfferFlush(42)
	if len(fileOffers) != 3 {
		t.Fatal(fileOffers)
	}
	var exe, txt, both string
	for id, o := range fileOffers {
		if len(o.files) == 2 {
			both = id
			continue
		}
		if o.files[0].name == "setup.exe" {
			exe = id
		} else {
			txt = id
		}
	}
	if res := fileOfferButton(7, "x:"+exe); !strings.Contains(res, "no longer valid") {
		t.Fatal("another chat used the offer:", res)
	}
	if res := fileOfferButton(42, "r:"+txt); res != "" || len(fileOffers) != 3 {
		t.Fatal("opening once asks first and keeps the offer until Yes", res)
	}
	if res := fileOfferButton(42, "r:"+both); res != "" || len(fileOffers) != 3 {
		t.Fatal("a batch must not be runnable", res)
	}
	if res := fileOfferButton(42, "x:"+exe); res != "Cancelled" || len(fileOffers) != 2 {
		t.Fatal(res, fileOffers)
	}
}

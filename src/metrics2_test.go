package main

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestCoreBusy(t *testing.T) {
	v, ok := mxCoreBusy(mxCoreTimes{100, 200, 100}, mxCoreTimes{150, 300, 200})
	if !ok || math.Abs(v-75) > 1e-9 {
		t.Fatalf("got %v %v", v, ok)
	}
	if _, ok := mxCoreBusy(mxCoreTimes{100, 200, 100}, mxCoreTimes{100, 200, 100}); ok {
		t.Fatal("zero delta must be !ok")
	}
	if _, ok := mxCoreBusy(mxCoreTimes{100, 200, 100}, mxCoreTimes{50, 300, 200}); ok {
		t.Fatal("backwards counter must be !ok")
	}
}

func TestBatteryWear(t *testing.T) {
	if w, ok := hlBatteryWear(50000, 40000); !ok || math.Abs(w-20) > 1e-9 {
		t.Fatal(w, ok)
	}
	if w, _ := hlBatteryWear(50000, 52000); w != 0 {
		t.Fatal("negative wear must clamp to 0")
	}
	if _, ok := hlBatteryWear(0, 1); ok {
		t.Fatal("zero design")
	}
}

func TestParseEvent(t *testing.T) {
	x := `<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><EventID>41</EventID><TimeCreated SystemTime='2024-05-01T10:20:30.123456700Z'/></System></Event>`
	e, err := hlParseEvent(x)
	if err != nil || e.ID != 41 || e.At.Year() != 2024 || e.At.Minute() != 20 {
		t.Fatal(e, err)
	}
}

func TestReport(t *testing.T) {
	if it := hlCrashItem(nil); it.Status != hlOK || !strings.Contains(it.Text, "none") {
		t.Fatal(it)
	}
	evs := []hlEvent{{41, time.Now()}, {6008, time.Now()}, {41, time.Now()}}
	it := hlCrashItem(evs)
	if it.Status != hlBad || !strings.Contains(it.Text, "41)=2") {
		t.Fatal(it)
	}
	out := hlRender([]hlItem{it, {Status: hlNoData, Title: "Battery"}})
	if !strings.Contains(out, "✖ ") || !strings.Contains(out, "Battery: no data") || strings.Contains(out, "<") {
		t.Fatal(out)
	}
	if hlUptime(26*time.Hour+5*time.Minute) != "1d 02h 05m" {
		t.Fatal(hlUptime(26*time.Hour + 5*time.Minute))
	}
}

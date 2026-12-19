package main

import (
	"image"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestInStepMath(t *testing.T) {
	if px := inPx(2, 3840); px != 77 {
		t.Error(px)
	}
	if px := inPx(0.5, 100); px != 1 {
		t.Error(px)
	}
	if v := inStepPct(2, 2); v != 4 {
		t.Error(v)
	}
	if v := inStepPct(8, 2); v != 8 {
		t.Error("cap", v)
	}
	if v := inStepPct(0.5, 1.5); v != 0.75 {
		t.Error(v)
	}
}

func TestInAccelTiming(t *testing.T) {
	var a inAccel
	t0 := time.Now()
	var got []float64
	for i := 0; i < 6; i++ {
		got = append(got, a.next("e", t0.Add(time.Duration(i)*300*time.Millisecond)))
	}
	want := []float64{1, 1, 1.5, 1.5, 2, 2}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
	if m := a.next("e", t0.Add(5*300*time.Millisecond+1600*time.Millisecond)); m != 1 {
		t.Error("pause > 1.5 s must reset", m)
	}
	a.next("e", t0.Add(10*time.Second))
	a.next("e", t0.Add(10*time.Second))
	if m := a.next("w", t0.Add(10*time.Second)); m != 1 {
		t.Error("other direction must reset", m)
	}
}

func TestInGridMath(t *testing.T) {
	r := inRect{0, 0, 3840, 2160}
	c := r.cell(4)
	if x, y := c.centre(); x != 1920 || y != 1080 {
		t.Error(x, y)
	}
	c2 := r.cell(2).cell(6)
	if c2.W != 3840.0/9 || c2.H != 2160.0/9 {
		t.Error(c2)
	}
	if x, y := c2.centre(); x != 2773 || y != 600 {
		t.Error(x, y)
	}
	if x, y := (inRect{-1920, 0, 5760, 1080}).cell(0).centre(); x != -960 || y != 180 {
		t.Error("negative origin", x, y)
	}
}

func TestInCropRect(t *testing.T) {
	if r := inCropRect(1000, 500, 1920, 1080, 400, 300); r != image.Rect(800, 350, 1200, 650) {
		t.Error(r)
	}
	if r := inCropRect(5, 5, 1920, 1080, 400, 300); r != image.Rect(0, 0, 400, 300) {
		t.Error(r)
	}
	if r := inCropRect(1919, 1079, 1920, 1080, 400, 300); r != image.Rect(1520, 780, 1920, 1080) {
		t.Error(r)
	}
	if r := inCropRect(10, 10, 200, 100, 400, 300); r != image.Rect(0, 0, 200, 100) {
		t.Error(r)
	}
}

func TestInputScreensFitPhone(t *testing.T) {
	handMu.Lock()
	defer handMu.Unlock()
	for _, sc := range []string{"in", "in:m", "in:g", "in:mc", "in:mc:c:" + mcRef(macroLoad().Items[0], 0), "in:mc:p:0"} {
		text, rows := renderScreen(sc)
		if text == "" || len(rows) == 0 {
			t.Fatalf("%s: empty", sc)
		}
		if strings.HasPrefix(sc, "in:m") && sc == "in:m" && len(rows) > 7 {
			t.Errorf("pad: %d rows", len(rows))
		}
		for _, r := range rows {
			if len(r) > 4 {
				t.Errorf("%s: %d buttons in a row", sc, len(r))
			}
			for _, b := range r {
				if len(b["callback_data"]) > 64 {
					t.Errorf("%s: callback %q", sc, b["callback_data"])
				}
				lim := 12
				if len(r) == 4 {
					lim = 8
				}
				if len(r) > 1 && utf8.RuneCountInString(b["text"]) > lim {
					t.Errorf("%s: label too wide: %q", sc, b["text"])
				}
			}
		}
		if !strings.Contains(kbJSON(rows[len(rows)-1:]), "p:home") {
			t.Errorf("%s: no way home", sc)
		}
	}
	long := strings.Repeat("Ж", 30)
	if cb := "p:in:mc:c:199:abcdef"; len(cb) > 64 || len("mc:r:199:abcdef") > 64 || len(long) == 0 {
		t.Error("cb")
	}
}

func TestMacroStaleButton(t *testing.T) {
	handMu.Lock()
	defer handMu.Unlock()
	s := macroLoad()
	if len(s.Items) < 2 {
		t.Skip("too few macros")
	}
	stale := "0:" + dmHash(s.Items[1].Name)
	for _, v := range []string{"r", "e", "d"} {
		if got := mcButton(1, v+":"+stale); !strings.Contains(got, "changed") {
			t.Errorf("%s: %q", v, got)
		}
	}
	if got := mcButton(1, "r:0"); !strings.Contains(got, "changed") {
		t.Errorf("old button without a label: %q", got)
	}
	if txt, _ := renderScreen("in:mc:c:" + stale); strings.Contains(txt, "Steps:") {
		t.Error("the card opened by a foreign label")
	}
}

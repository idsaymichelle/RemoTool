package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestInParseCombo(t *testing.T) {
	for in, want := range map[string][]uint16{
		"win+d":          {0x5B, 0x44},
		"Ctrl+Shift+ESC": {0x11, 0x10, 0x1B},
		"f5":             {0x74},
		"alt+f4":         {0x12, 0x73},
		"5":              {0x35},
		"printscreen":    {0x2C},
		"f13":            {0x7C},
		"F24":            {0x87},
		"win+space":      {0x5B, 0x20},
		"ctrl+win+left":  {0x11, 0x5B, 0x25},
		"pgup":           {0x21},
		"capslock":       {0x14},
		"num7":           {0x67},
		"ctrl+,":         {0x11, 0xBC},
		"alt+/":          {0x12, 0xBF},
		"shift+plus":     {0x10, 0xBB},
		"numlock":        {0x90},
	} {
		got, err := inParseCombo(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %v, %v want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"win+foo", "f25", "f0", "f1x", "", "ctrl+", "num", "num10"} {
		if _, err := inParseCombo(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestInChunks(t *testing.T) {
	if got := inChunks("", 3); len(got) != 1 || got[0] != "" {
		t.Fatal(got)
	}
	got := inChunks("приветик", 3)
	if len(got) != 3 || got[0] != "при" || got[2] != "ик" {
		t.Fatal(got)
	}
	if strings.Join(inChunks(strings.Repeat("я😀", 100), 48), "") != strings.Repeat("я😀", 100) {
		t.Fatal("lossy")
	}
}

func TestInClamp(t *testing.T) {
	if x, y := inClamp(5000, -9, -1920, 0, 3840, 1080); x != 1919 || y != 0 {
		t.Fatal(x, y)
	}
	if x, y := inClamp(-3000, 2000, -1920, 0, 3840, 1080); x != -1920 || y != 1079 {
		t.Fatal(x, y)
	}
}

func TestInHoldGeneration(t *testing.T) {
	inPad.mu.Lock()
	inPad.held, inPad.gen = true, 7
	inPad.mu.Unlock()
	if inPadReleaseGen(6) {
		t.Fatal("stale timer released a newer hold")
	}
	if !inPad.held {
		t.Fatal("still held expected")
	}
	if !inPadReleaseGen(7) || inPad.held {
		t.Fatal("own timer must release")
	}
}

func TestInRecPct(t *testing.T) {
	if v := inRecPct(4, 1920, 5760); v < 1.33 || v > 1.34 {
		t.Fatal(v)
	}
	if inRecPct(4, 1920, 1920) != 4 {
		t.Fatal("single monitor must be unchanged")
	}
}

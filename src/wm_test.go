package main

import "testing"

func TestWmTrunc(t *testing.T) {
	if got := trunc("Привет, мир", 7); got != "Привет…" {
		t.Fatal(got)
	}
	if got := trunc("абв", 3); got != "абв" {
		t.Fatal(got)
	}
}

func TestWmParse(t *testing.T) {
	v, n, err := wmParse("min 3")
	if v != "min" || n != 3 || err != nil {
		t.Fatal(v, n, err)
	}
	if v, _, _ := wmParse(""); v != "list" {
		t.Fatal(v)
	}
	for _, bad := range []string{"min", "min x", "min 0", "foo"} {
		if _, _, err := wmParse(bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestWmCrop(t *testing.T) {
	wr := wmRect{100, 100, 1108, 708}
	x, y, w, h := wmCrop(wr, wmRect{108, 100, 1100, 700})
	if x != 8 || y != 0 || w != 992 || h != 600 {
		t.Fatal(x, y, w, h)
	}
	for _, bad := range []wmRect{{50, 100, 1100, 700}, {108, 100, 1200, 700}, {200, 100, 200, 700}} {
		if x, y, w, h := wmCrop(wr, bad); x != 0 || y != 0 || w != 1008 || h != 608 {
			t.Fatal(bad, x, y, w, h)
		}
	}
}

func TestWmParseCmd(t *testing.T) {
	c, err := wmParseCmd("close h1A2b")
	if err != nil || c.Verb != "close" || c.H != 0x1a2b || c.N != 0 {
		t.Fatal(c, err)
	}
	if c, err = wmParseCmd("mon 3 2"); err != nil || c.N != 3 || c.Arg != 2 {
		t.Fatal(c, err)
	}
	if c, err = wmParseCmd("shot #ff"); err != nil || c.H != 0xff {
		t.Fatal(c, err)
	}
	for _, bad := range []string{"mon 3", "mon 3 0", "close h", "close hzz", "left", "close 0"} {
		if _, err := wmParseCmd(bad); err == nil {
			t.Fatal(bad)
		}
	}
	if v, n, err := wmParse("shot 4"); v != "shot" || n != 4 || err != nil {
		t.Fatal(v, n, err)
	}
}

func TestWmCallback(t *testing.T) {
	cb := wmCb("restore", 0x1a2b3c, "chrome.exe")
	if len(cb) > 64 {
		t.Fatal(len(cb))
	}
	v, h, chk, ok := wmCbParse(cb[3:])
	if !ok || v != "restore" || h != 0x1a2b3c || chk != wmChk("CHROME.exe") {
		t.Fatal(v, h, chk, ok)
	}
	if wmChk("a.exe") == wmChk("b.exe") {
		t.Fatal("chk collision on trivial names")
	}
	for _, bad := range []string{"", "close:zz:1234", "close:0:1234", "close:1f"} {
		if _, _, _, ok := wmCbParse(bad); ok {
			t.Fatal(bad)
		}
	}
	if len(wmCb("restore", ^uintptr(0), "x")) > 64 {
		t.Fatal("too long")
	}
}

func TestWmPlace(t *testing.T) {
	a := scrMon{0, 0, 1920, 1080, 0, 0, 1920, 1040, true}
	b := scrMon{1920, 0, 2560, 1440, 1920, 0, 2560, 1400, false}
	if r := wmPlace(wmRect{100, 100, 900, 700}, a, b); r != (wmRect{2020, 100, 2820, 700}) {
		t.Fatal(r)
	}
	small := scrMon{0, 0, 800, 600, 0, 0, 800, 560, false}
	if r := wmPlace(wmRect{2400, 1200, 2800, 1370}, b, small); r != (wmRect{400, 390, 800, 560}) {
		t.Fatal(r)
	}
	if r := wmPlace(wmRect{0, 0, 3000, 2000}, a, small); r != (wmRect{0, 0, 800, 560}) {
		t.Fatal(r)
	}
	if l, r := wmHalf(a, false), wmHalf(a, true); l != (wmRect{0, 0, 960, 1040}) || r != (wmRect{960, 0, 1920, 1040}) {
		t.Fatal(l, r)
	}
	wr, ext := wmRect{100, 100, 1108, 708}, wmRect{108, 100, 1100, 700}
	if g := wmGrow(wmRect{0, 0, 960, 1040}, wr, ext); g != (wmRect{-8, 0, 968, 1048}) {
		t.Fatal(g)
	}
	if g := wmGrow(wmRect{0, 0, 960, 1040}, wr, wmRect{50, 100, 1100, 700}); g != (wmRect{0, 0, 960, 1040}) {
		t.Fatal(g)
	}
}

func TestWmScreens(t *testing.T) {
	text, rows := extScreens["wc"]("h1")
	if text == "" || len(rows) == 0 {
		t.Fatal("card of a missing window must still render")
	}
	for _, r := range rows {
		for _, b := range r {
			if len(b["callback_data"]) > 64 {
				t.Fatal(b)
			}
		}
	}
}

func wmParse(arg string) (verb string, n int, err error) {
	c, err := wmParseCmd(arg)
	if err != nil {
		return "", 0, err
	}
	return c.Verb, c.N, nil
}

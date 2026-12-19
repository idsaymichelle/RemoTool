package main

import "testing"

func TestScreenBoundsAndPick(t *testing.T) {
	ms := []scrMon{{1920, 0, 2560, 1440, 0, 0, 0, 0, false}, {-1280, 200, 1280, 1024, 0, 0, 0, 0, false}, {0, 0, 1920, 1080, 0, 0, 0, 0, true}}
	scrSortMons(ms)
	if ms[0].X != -1280 || ms[1].X != 0 || ms[2].X != 1920 {
		t.Fatal(ms)
	}
	if x, y, w, h := scrBounds(ms); x != -1280 || y != 0 || w != 5760 || h != 1440 {
		t.Fatal(x, y, w, h)
	}
	if x, y, w, h := scrPick(ms, 2); x != 0 || y != 0 || w != 1920 || h != 1080 {
		t.Fatal(x, y, w, h)
	}
	for _, bad := range []int{0, -1, 4, 99} {
		if _, _, w, _ := scrPick(ms, bad); w != 5760 {
			t.Fatal(bad, w)
		}
	}
	if x, _, w, h := scrBounds(nil); x != 0 || w != 1920 || h != 1080 {
		t.Fatal("empty fallback")
	}
}

func TestScreenNextAndFit(t *testing.T) {
	if scrNext(0, 3) != 1 || scrNext(3, 3) != 0 || scrNext(5, 3) != 0 || scrNext(0, 1) != 0 || scrNext(-1, 3) != 0 {
		t.Fatal("cycle")
	}
	if scrMonName(0, 2) != "All" || scrMonName(2, 2) != "2" || scrMonName(3, 2) != "All" {
		t.Fatal("name")
	}
	if w, h := scrPhotoFit(1920, 1080); w != 1920 || h != 1080 {
		t.Fatal(w, h)
	}
	w, h := scrPhotoFit(11520, 2160)
	if w+h > 10000 || w*2160 != h*11520 && absInt(w*2160-h*11520) > 11520*2 {
		t.Fatal(w, h)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestScreenMonOf(t *testing.T) {
	ms := []scrMon{{0, 0, 1920, 1080, 0, 0, 0, 0, true}, {1920, 0, 1920, 1080, 0, 0, 0, 0, false}}
	if scrMonOf(ms, 1800, 100, 400, 300) != 1 && scrMonOf(ms, 1800, 100, 400, 300) != 0 {
		t.Fatal("overlap")
	}
	if scrMonOf(ms, 1500, 0, 800, 500) != 0 || scrMonOf(ms, 1700, 0, 800, 500) != 1 {
		t.Fatal("most overlap wins")
	}
	if scrMonOf(ms, 5000, 5000, 10, 10) != -1 {
		t.Fatal("none")
	}
}

func TestScreenScreens(t *testing.T) {
	text, rows := extScreens["mon"]("shot")
	if text == "" || len(rows) < 3 {
		t.Fatal(text, rows)
	}
	for _, r := range rows {
		for _, b := range r {
			if len(b["callback_data"]) > 64 {
				t.Fatal(b)
			}
		}
	}
}

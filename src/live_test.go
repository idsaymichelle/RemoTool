package main

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"
)

func TestLiveHashChange(t *testing.T) {
	a := image.NewRGBA(image.Rect(0, 0, 640, 360))
	r := a.Bounds()
	h1 := liveHash(a, r)
	if liveHash(a, r) != h1 {
		t.Fatal("unstable")
	}
	for y := 0; y < 180; y++ {
		for x := 0; x < 320; x++ {
			a.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
		}
	}
	if liveHash(a, r) == h1 {
		t.Fatal("change not detected")
	}
}

func TestLiveBackoff(t *testing.T) {
	b := 3 * time.Second
	if liveBackoff(b, 0) != b || liveBackoff(b, 2) != 12*time.Second {
		t.Fatal("double")
	}
	if liveBackoff(b, 99) != liveMaxIntvl {
		t.Fatal("cap", liveBackoff(b, 99))
	}
}

func TestLiveDims(t *testing.T) {
	if w, h := liveFit(2560, 1440, 1280); w != 1280 || h != 720 {
		t.Fatal(w, h)
	}
	if w, h := liveFit(800, 600, 1280); w != 800 || h != 600 {
		t.Fatal(w, h)
	}
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	out := liveResample(src, src.Bounds(), 1280, 720)
	if out.Bounds().Dx() != 1280 || out.Bounds().Dy() != 720 {
		t.Fatal("resample")
	}
}

func TestLiveScreens(t *testing.T) {
	txt, rows := extScreens["lv"]("")
	if txt == "" || len(rows) == 0 {
		t.Fatal("empty screen")
	}
	for _, row := range liveKeyboard(5*time.Second, 2, 3) {
		for _, b := range row {
			if len(b["callback_data"]) > 64 || len([]rune(b["text"])) > 12 {
				t.Fatalf("bad button %v", b)
			}
		}
	}
}

func TestLiveRetry(t *testing.T) {
	if liveRetryWait(0) != time.Second || liveRetryWait(300) != 300*time.Second {
		t.Fatal("retry-after must be waited in full")
	}
	if liveDefault != 5*time.Second {
		t.Fatal("default must match a button")
	}
	rows := liveKeyboard(liveDefault, 0, 1)
	last := rows[len(rows)-1]
	if len(last) != 2 {
		t.Fatal("no monitor button with one monitor", last)
	}
}

func TestLiveGoViewerKeepsOwnerView(t *testing.T) {
	oldU, oldE, oldR, oldA := users, extraUsers, userRoles, actor
	users, extraUsers, userRoles = []int64{42}, []int64{12}, map[int64]string{12: roleViewer}
	own := &liveSess{chat: 42}
	lvMu.Lock()
	oldCur := lvCur
	lvCur = own
	lvMu.Unlock()
	defer func() {
		users, extraUsers, userRoles, actor = oldU, oldE, oldR, oldA
		lvMu.Lock()
		lvCur = oldCur
		lvMu.Unlock()
	}()
	actor = 12
	if got := liveButton(12, "go"); !strings.Contains(got, "Another user") {
		t.Fatal(got)
	}
	lvMu.Lock()
	same := lvCur == own && !own.stopped
	lvMu.Unlock()
	if !same {
		t.Fatal("the owner's live view was interrupted")
	}
}

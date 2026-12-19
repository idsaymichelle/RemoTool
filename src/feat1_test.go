package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"strings"
	"testing"
)

func dib(w, h, bpp int, comp uint32, extra []byte, px []byte) []byte {
	hdr := make([]byte, 40)
	le := binary.LittleEndian
	le.PutUint32(hdr, 40)
	le.PutUint32(hdr[4:], uint32(int32(w)))
	le.PutUint32(hdr[8:], uint32(int32(h)))
	le.PutUint16(hdr[12:], 1)
	le.PutUint16(hdr[14:], uint16(bpp))
	le.PutUint32(hdr[16:], comp)
	return append(append(hdr, extra...), px...)
}

func TestF1DIB(t *testing.T) {
	row := func(c ...[3]byte) []byte {
		var r []byte
		for _, p := range c {
			r = append(r, p[:]...)
		}
		return append(r, make([]byte, 12-len(r))...)
	}
	red, grn, blu := [3]byte{0, 0, 255}, [3]byte{0, 255, 0}, [3]byte{255, 0, 0}
	px := append(row(blu, blu, blu), row(red, grn, red)...)
	for _, h := range []int{2, -2} {
		p := px
		if h < 0 {
			p = append(row(red, grn, red), row(blu, blu, blu)...)
		}
		img, err := f1DIBToRGBA(dib(3, h, 24, 0, nil, p))
		if err != nil {
			t.Fatal(err)
		}
		if img.RGBAAt(0, 0) != (color.RGBA{255, 0, 0, 255}) || img.RGBAAt(1, 0) != (color.RGBA{0, 255, 0, 255}) || img.RGBAAt(2, 1) != (color.RGBA{0, 0, 255, 255}) {
			t.Errorf("h=%d: wrong pixels %v", h, img.Pix)
		}
	}
	img, err := f1DIBToRGBA(dib(2, 1, 32, 0, nil, []byte{1, 2, 3, 0, 4, 5, 6, 0}))
	if err != nil || img.RGBAAt(0, 0) != (color.RGBA{3, 2, 1, 255}) || img.RGBAAt(1, 0) != (color.RGBA{6, 5, 4, 255}) {
		t.Fatalf("32bpp: %v %v", img, err)
	}
	masks := make([]byte, 12)
	binary.LittleEndian.PutUint32(masks, 0xFF)
	binary.LittleEndian.PutUint32(masks[4:], 0xFF00)
	binary.LittleEndian.PutUint32(masks[8:], 0xFF0000)
	img, err = f1DIBToRGBA(dib(1, -1, 32, 3, masks, []byte{10, 20, 30, 0}))
	if err != nil || img.RGBAAt(0, 0) != (color.RGBA{10, 20, 30, 255}) {
		t.Fatalf("bitfields: %v %v", img, err)
	}
	if _, err := f1DIBToRGBA(nil); err == nil {
		t.Error("nil")
	}
	if _, err := f1DIBToRGBA(dib(3, 2, 24, 0, nil, px[:5])); err == nil {
		t.Error("short pixels")
	}
	if _, err := f1DIBToRGBA(dib(3, 2, 8, 0, nil, px)); err == nil {
		t.Error("8bpp")
	}
}

func TestF1DIBRoundTrip(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 5, 3))
	for i := 0; i < 5*3; i++ {
		src.Set(i%5, i/5, color.NRGBA{uint8(i * 10), uint8(255 - i*10), uint8(i), 255})
	}
	got, err := f1DIBToRGBA(f1DIBFromImage(src))
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 3; y++ {
		for x := 0; x < 5; x++ {
			a, b := src.NRGBAAt(x, y), got.RGBAAt(x, y)
			if a.R != b.R || a.G != b.G || a.B != b.B || b.A != 255 {
				t.Fatalf("(%d,%d) %v != %v", x, y, a, b)
			}
		}
	}
}

func TestF1PickPlan(t *testing.T) {
	ps := []f1Plan{{"g1", "Balanced", true}, {"g2", "High performance", false}, {"g3", "Power saver", false}, {"g4", "Ultimate Performance", false}}
	for arg, want := range map[string]int{"1": 0, "3": 2, "high": 1, "SAVER": 2, "ultimate": 3, "Balanced": 0, "g2": 1} {
		if i, err := f1PickPlan(ps, arg); err != nil || i != want {
			t.Errorf("%q: %d %v", arg, i, err)
		}
	}
	for _, arg := range []string{"", "0", "5", "zzz", "e"} {
		if _, err := f1PickPlan(ps, arg); err == nil {
			t.Errorf("%q: want error", arg)
		}
	}
}

func TestF1GUIDAndInt(t *testing.T) {
	s := "381b4222-f694-41f0-9685-ff5bb260df2e"
	g, err := f1ParseGUID("{" + s + "}")
	if err != nil || g.String() != s || g.D1 != 0x381b4222 {
		t.Fatal(g, err)
	}
	if _, err := f1ParseGUID("xyz"); err != nil == false {
		t.Fatal("want error")
	}
}

func TestF1DIBShortBitfields(t *testing.T) {
	b := make([]byte, 48)
	binary.LittleEndian.PutUint32(b[0:], 44)
	binary.LittleEndian.PutUint32(b[4:], 1)
	binary.LittleEndian.PutUint32(b[8:], 1)
	binary.LittleEndian.PutUint16(b[14:], 32)
	binary.LittleEndian.PutUint32(b[16:], 3)
	if _, err := f1DIBToRGBA(b); err == nil {
		t.Fatal("want error")
	}
}

func TestF1ParseVolAndDecode(t *testing.T) {
	var png1, jpg1 bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, 4, 3))
	png.Encode(&png1, im)
	jpeg.Encode(&jpg1, im, nil)
	for _, b := range [][]byte{png1.Bytes(), jpg1.Bytes()} {
		got, err := f1DecodeImage(bytes.NewReader(b))
		if err != nil || got.Bounds().Dx() != 4 {
			t.Fatal(err)
		}
	}
	if _, err := f1DecodeImage(bytes.NewReader([]byte("nope"))); err == nil {
		t.Fatal("garbage decoded")
	}
}

func TestF1PhotoToClip(t *testing.T) {
	oG, oS, oF := f1PhotoGet, f1PhotoSet, filesDir
	filesDir = t.TempDir()
	defer func() { f1PhotoGet, f1PhotoSet, filesDir = oG, oS, oF }()
	var used string
	f1PhotoGet = func(id, dst string) error { return os.WriteFile(dst, []byte("x"), 0o600) }
	f1PhotoSet = func(p string) error { used = p; return nil }
	if s := f1PhotoToClip("id"); !strings.Contains(s, "clipboard") || used == "" {
		t.Fatal(s)
	}
	if _, err := os.Stat(used); err == nil {
		t.Fatal("temp file left")
	}
	f1PhotoSet = func(string) error { return errors.New("bad") }
	if s := f1PhotoToClip("id"); !strings.Contains(s, "bad") {
		t.Fatal(s)
	}
}

package main

import (
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"sort"
	"strconv"
	"strings"
)

const (
	scrPhotoSum = 9000
	scrJpegQ    = 88
)

type scrMon struct {
	X, Y, W, H     int
	WX, WY, WW, WH int
	Primary        bool
}

func scrSortMons(m []scrMon) {
	sort.SliceStable(m, func(i, j int) bool {
		if m[i].X != m[j].X {
			return m[i].X < m[j].X
		}
		return m[i].Y < m[j].Y
	})
}

func scrBounds(ms []scrMon) (x, y, w, h int) {
	if len(ms) == 0 {
		return 0, 0, 1920, 1080
	}
	x0, y0, x1, y1 := ms[0].X, ms[0].Y, ms[0].X+ms[0].W, ms[0].Y+ms[0].H
	for _, m := range ms[1:] {
		x0, y0, x1, y1 = min(x0, m.X), min(y0, m.Y), max(x1, m.X+m.W), max(y1, m.Y+m.H)
	}
	return x0, y0, x1 - x0, y1 - y0
}

func scrPick(ms []scrMon, mon int) (x, y, w, h int) {
	if mon >= 1 && mon <= len(ms) {
		m := ms[mon-1]
		return m.X, m.Y, m.W, m.H
	}
	return scrBounds(ms)
}

func scrArea(mon int) (x, y, w, h int) { return scrPick(scrMonitors(), mon) }

func inScreenRect() (int, int, int, int) { return scrArea(0) }

func scrNext(cur, n int) int {
	if n < 2 || cur < 0 || cur >= n {
		return 0
	}
	return cur + 1
}

func scrMonName(mon, n int) string {
	if mon < 1 || mon > n {
		return "All"
	}
	return strconv.Itoa(mon)
}

func scrPhotoFit(w, h int) (int, int) {
	if w+h <= scrPhotoSum || w <= 0 || h <= 0 {
		return w, h
	}
	return max(1, w*scrPhotoSum/(w+h)), max(1, h*scrPhotoSum/(w+h))
}

func scrMonOf(ms []scrMon, x, y, w, h int) int {
	best, bi := 0, -1
	r := image.Rect(x, y, x+w, y+h)
	for i, m := range ms {
		if a := r.Intersect(image.Rect(m.X, m.Y, m.X+m.W, m.Y+m.H)); a.Dx()*a.Dy() > best {
			best, bi = a.Dx()*a.Dy(), i
		}
	}
	return bi
}

func scrSave(img image.Image, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if p := strings.ToLower(path); strings.HasSuffix(p, ".jpg") || strings.HasSuffix(p, ".jpeg") {
		err = jpeg.Encode(f, img, &jpeg.Options{Quality: scrJpegQ})
	} else {
		err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(f, img)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

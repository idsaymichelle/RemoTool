package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"time"
)

func sparkline(vals []float64, width int) string {
	if len(vals) == 0 || width <= 0 {
		return ""
	}
	n := min(len(vals), width)
	avg := make([]float64, n)
	for i := range avg {
		a, b := i*len(vals)/n, (i+1)*len(vals)/n
		for _, v := range vals[a:b] {
			avg[i] += v
		}
		avg[i] /= float64(b - a)
	}
	lo, hi := avg[0], avg[0]
	for _, v := range avg {
		lo, hi = min(lo, v), max(hi, v)
	}
	bars := []rune("▁▂▃▄▅▆▇█")
	var sb strings.Builder
	for _, v := range avg {
		i := 3
		if hi > lo {
			i = int((v-lo)/(hi-lo)*7 + 0.5)
		}
		sb.WriteRune(bars[i])
	}
	return sb.String()
}

const (
	chW, chH               = 800, 320
	chL, chR, chT, chB     = 64, 16, 30, 30
	chGrid, chAxis         = 1, 2
	chLine, chFill, chText = 3, 4, 5
)

var chFont = map[byte][7]byte{
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E}, '1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F}, '3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02}, '5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E}, '7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E}, '9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11}, 'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E}, 'D': {0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F}, 'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F}, 'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E}, 'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11}, 'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11}, 'N': {0x11, 0x11, 0x19, 0x15, 0x13, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E}, 'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D}, 'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E}, 'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E}, 'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x15, 0x0A}, 'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04}, 'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
	'.': {0, 0, 0, 0, 0, 0x0C, 0x0C}, ',': {0, 0, 0, 0, 0x0C, 0x04, 0x08},
	':': {0, 0x0C, 0x0C, 0, 0x0C, 0x0C, 0}, '%': {0x18, 0x19, 0x02, 0x04, 0x08, 0x13, 0x03},
	'/': {0x01, 0x01, 0x02, 0x04, 0x08, 0x10, 0x10}, '-': {0, 0, 0, 0x1F, 0, 0, 0},
	'+': {0, 0x04, 0x04, 0x1F, 0x04, 0x04, 0},
}

func chPrint(img *image.Paletted, x, y int, s string, sc int) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 32
		}
		for r, row := range chFont[c] {
			for b := 0; b < 5; b++ {
				if row>>(4-b)&1 != 0 {
					chRect(img, x+b*sc, y+r*sc, sc, sc, chText)
				}
			}
		}
		x += 6 * sc
	}
}

func chRect(img *image.Paletted, x, y, w, h int, c uint8) {
	for j := y; j < y+h; j++ {
		for i := x; i < x+w; i++ {
			if image.Pt(i, j).In(img.Rect) {
				img.SetColorIndex(i, j, c)
			}
		}
	}
}

func chFmt(v float64, unit string) string {
	switch unit {
	case "%":
		return fmt.Sprintf("%.0f%%", v)
	case "B", "B/s":
		for _, u := range []string{"", "K", "M", "G"} {
			if v < 1024 || u == "G" {
				return fmt.Sprintf("%.1f%s", v, u)
			}
			v /= 1024
		}
	}
	return fmt.Sprintf("%.4g", v)
}

func renderChart(title string, pts []hsPoint, unit string) ([]byte, error) {
	if len(pts) < 2 {
		return nil, errors.New("not enough data")
	}
	pal := color.Palette{
		color.RGBA{255, 255, 255, 255}, color.RGBA{224, 228, 232, 255}, color.RGBA{110, 115, 120, 255},
		color.RGBA{31, 119, 180, 255}, color.RGBA{196, 218, 240, 255}, color.RGBA{30, 30, 30, 255},
	}
	img := image.NewPaletted(image.Rect(0, 0, chW, chH), pal)
	x0, x1, y0, y1 := chL, chW-chR, chT, chH-chB
	lo, hi := 0.0, 100.0
	if unit != "%" {
		hi = 0
		for _, p := range pts {
			hi = max(hi, float64(p.Max))
		}
		if hi *= 1.1; hi <= 0 {
			hi = 1
		}
	}
	t0, t1 := pts[0].T, pts[len(pts)-1].T
	if t1 <= t0 {
		t1 = t0 + 1
	}
	px := func(t int64) float64 { return float64(x0) + float64(t-t0)*float64(x1-x0)/float64(t1-t0) }
	py := func(v float64) int {
		v = max(lo, min(hi, v))
		return y1 - int((v-lo)/(hi-lo)*float64(y1-y0)+0.5)
	}
	for i := 0; i+1 < len(pts); i++ {
		a, b := pts[i], pts[i+1]
		xa, xb := int(px(a.T)), int(px(b.T))
		for x := xa; x <= xb && x <= x1; x++ {
			f := 0.0
			if xb > xa {
				f = float64(x-xa) / float64(xb-xa)
			}
			top := py(float64(a.Max) + f*float64(b.Max-a.Max))
			bot := py(float64(a.Min) + f*float64(b.Min-a.Min))
			chRect(img, x, top, 1, bot-top+1, chFill)
		}
	}
	for i := 0; i <= 4; i++ {
		v := lo + (hi-lo)*float64(i)/4
		y := py(v)
		chRect(img, x0, y, x1-x0+1, 1, chGrid)
		s := chFmt(v, unit)
		chPrint(img, x0-6-6*len(s), y-3, s, 1)
	}
	for i := 0; i+1 < len(pts); i++ {
		xa, ya := int(px(pts[i].T)), py(float64(pts[i].Avg))
		xb, yb := int(px(pts[i+1].T)), py(float64(pts[i+1].Avg))
		dx, dy := max(xb-xa, xa-xb), -max(yb-ya, ya-yb)
		sx, sy := 1, 1
		if xa > xb {
			sx = -1
		}
		if ya > yb {
			sy = -1
		}
		for e := dx + dy; ; {
			chRect(img, xa, ya, 2, 2, chLine)
			if xa == xb && ya == yb {
				break
			}
			e2 := 2 * e
			if e2 >= dy {
				e += dy
				xa += sx
			}
			if e2 <= dx {
				e += dx
				ya += sy
			}
		}
	}
	chRect(img, x0, y0, 1, y1-y0+1, chAxis)
	chRect(img, x0, y1, x1-x0+1, 1, chAxis)
	lay := "15:04"
	if t1-t0 >= 86400 {
		lay = "02.01"
	}
	s0, s1 := time.Unix(t0, 0).Format(lay), time.Unix(t1, 0).Format(lay)
	chPrint(img, x0, y1+8, s0, 1)
	chPrint(img, x1-6*len(s1), y1+8, s1, 1)
	chPrint(img, x0, 8, title, 2)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

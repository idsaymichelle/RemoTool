package main

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math/bits"
	"strconv"
	"strings"
)

type f1Plan = struct {
	GUID, Name string
	Active     bool
}

func f1Chan(px, mask uint32) uint8 {
	if mask == 0 {
		return 0
	}
	s := bits.TrailingZeros32(mask)
	m := uint64(mask >> s)
	return uint8(uint64((px&mask)>>s) * 255 / m)
}

func f1DIBToRGBA(b []byte) (*image.RGBA, error) {
	if len(b) < 40 {
		return nil, errors.New("DIB: buffer too short")
	}
	le := binary.LittleEndian
	hs := int(le.Uint32(b[0:]))
	w, h := int(int32(le.Uint32(b[4:]))), int(int32(le.Uint32(b[8:])))
	bpp, comp, clr := int(le.Uint16(b[14:])), le.Uint32(b[16:]), int(le.Uint32(b[32:]))
	if hs < 40 || hs > len(b) {
		return nil, errors.New("DIB: invalid header size")
	}
	if (comp != 0 && comp != 3) || (bpp != 24 && bpp != 32) || (comp == 3 && bpp != 32) {
		return nil, fmt.Errorf("DIB: not supported (bpp=%d, compression=%d)", bpp, comp)
	}
	top := h < 0
	if top {
		h = -h
	}
	if w <= 0 || h <= 0 || w > 1<<15 || h > 1<<15 || clr < 0 || clr > 256 {
		return nil, errors.New("DIB: invalid dimensions")
	}
	rm, gm, bm, am := uint32(0xFF0000), uint32(0xFF00), uint32(0xFF), uint32(0)
	off := hs
	if comp == 3 {
		if len(b) < 52 {
			return nil, errors.New("DIB: no masks")
		}
		if hs == 40 {
			off += 12
		}
		rm, gm, bm = le.Uint32(b[40:]), le.Uint32(b[44:]), le.Uint32(b[48:])
		if hs >= 56 {
			am = le.Uint32(b[52:])
		} else if hs == 40 {
			am = 0
		}
	}
	off += clr * 4
	stride := (w*bpp + 31) / 32 * 4
	if off+stride*h > len(b) {
		return nil, errors.New("DIB: fewer pixels than declared")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	anyA := false
	for y := 0; y < h; y++ {
		sy := h - 1 - y
		if top {
			sy = y
		}
		row := b[off+sy*stride:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			if bpp == 24 {
				dst[x*4], dst[x*4+1], dst[x*4+2], dst[x*4+3] = row[x*3+2], row[x*3+1], row[x*3], 255
				continue
			}
			px := le.Uint32(row[x*4:])
			a := uint8(255)
			if am != 0 {
				a = f1Chan(px, am)
				anyA = anyA || a != 0
			}
			dst[x*4], dst[x*4+1], dst[x*4+2], dst[x*4+3] = f1Chan(px, rm), f1Chan(px, gm), f1Chan(px, bm), a
		}
	}
	if am != 0 && !anyA {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}
	return img, nil
}

func f1DIBFromImage(img image.Image) []byte {
	r := img.Bounds()
	w, h := r.Dx(), r.Dy()
	stride := (w*24 + 31) / 32 * 4
	b := make([]byte, 40+stride*h)
	le := binary.LittleEndian
	le.PutUint32(b[0:], 40)
	le.PutUint32(b[4:], uint32(w))
	le.PutUint32(b[8:], uint32(h))
	le.PutUint16(b[12:], 1)
	le.PutUint16(b[14:], 24)
	le.PutUint32(b[20:], uint32(stride*h))
	for y := 0; y < h; y++ {
		row := b[40+(h-1-y)*stride:]
		for x := 0; x < w; x++ {
			cr, cg, cb, ca := img.At(r.Min.X+x, r.Min.Y+y).RGBA()
			bg := 0xFFFF - ca
			row[x*3], row[x*3+1], row[x*3+2] = uint8((cb+bg)>>8), uint8((cg+bg)>>8), uint8((cr+bg)>>8)
		}
	}
	return b
}

type f1GUID struct {
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

func (g f1GUID) String() string {
	return fmt.Sprintf("%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x", g.D1, g.D2, g.D3,
		g.D4[0], g.D4[1], g.D4[2], g.D4[3], g.D4[4], g.D4[5], g.D4[6], g.D4[7])
}

func f1ParseGUID(s string) (f1GUID, error) {
	var g f1GUID
	s = strings.Trim(strings.TrimSpace(s), "{}")
	h := strings.ReplaceAll(s, "-", "")
	if len(s) != 36 || len(h) != 32 {
		return g, errors.New("invalid GUID: " + s)
	}
	b, err := hex.DecodeString(h)
	if err != nil {
		return g, errors.New("invalid GUID: " + s)
	}
	g.D1 = binary.BigEndian.Uint32(b[0:])
	g.D2 = binary.BigEndian.Uint16(b[4:])
	g.D3 = binary.BigEndian.Uint16(b[6:])
	copy(g.D4[:], b[8:])
	return g, nil
}

func f1PickPlan(plans []f1Plan, arg string) (int, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return -1, errors.New("empty argument")
	}
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > len(plans) {
			return -1, fmt.Errorf("no plan #%d (1..%d)", n, len(plans))
		}
		return n - 1, nil
	}
	la := strings.ToLower(arg)
	hit := -1
	for i, p := range plans {
		if strings.ToLower(p.Name) == la {
			return i, nil
		}
	}
	for i, p := range plans {
		if strings.Contains(strings.ToLower(p.Name), la) || strings.EqualFold(p.GUID, arg) {
			if hit >= 0 {
				return -1, errors.New("ambiguous: " + arg)
			}
			hit = i
		}
	}
	if hit < 0 {
		return -1, errors.New("no such plan: " + arg)
	}
	return hit, nil
}

func powerPlanCmd(arg string) string {
	plans, err := powerPlans()
	if err != nil {
		return err.Error()
	}
	if strings.TrimSpace(arg) == "" {
		var sb strings.Builder
		for i, p := range plans {
			mark := "  "
			if p.Active {
				mark = "✅"
			}
			fmt.Fprintf(&sb, "%s %d. %s\n", mark, i+1, p.Name)
		}
		return strings.TrimSpace(sb.String()) + "\n\nSend /plan with a number or part of the name."
	}
	i, err := f1PickPlan(plans, arg)
	if err != nil {
		return err.Error()
	}
	if err := powerPlanSet(plans[i].GUID); err != nil {
		return "❌ " + err.Error()
	}
	return "✅ power plan: " + plans[i].Name
}

const f1MaxPixels = 25 << 20

func f1DecodeImage(r io.Reader) (image.Image, error) {
	br, ok := r.(io.ReadSeeker)
	if !ok {
		return nil, errors.New("a ReadSeeker is required")
	}
	cfg, _, err := image.DecodeConfig(br)
	if err != nil {
		return nil, errors.New("not a PNG/JPEG image")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > f1MaxPixels {
		return nil, errors.New("the image is too large")
	}
	if _, err := br.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(br)
	return img, err
}

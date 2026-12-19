package main

import (
	"bytes"
	"crypto/sha256"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func hsReset() {
	hsMu.Lock()
	hsData = map[string]*hsSeries{}
	hsMu.Unlock()
}

func hsRec(key string, v float64, t int64) {
	histRecord([]Metric{{Key: key, Value: v}, {Key: "cpu.core.1", Value: 9}}, time.Unix(t, 0))
}

func TestHsTracked(t *testing.T) {
	for k, want := range map[string]bool{"cpu": true, "disk.C.used%": true, "disk.io.read": true, "cpu.core.1": false, "disk.C.free": false} {
		if hsTracked(k) != want {
			t.Errorf("%s: want %v", k, want)
		}
	}
}

func TestHsFold(t *testing.T) {
	hsReset()
	m0 := (time.Now().Unix()/60 - 10) * 60
	for i := 0; i < 60; i++ {
		hsRec("cpu", float64(i+1), m0+int64(i))
	}
	hsRec("cpu", 99, m0+60)
	p := histSeries("cpu", time.Hour)
	if len(p) != 1 || p[0].T != m0 || p[0].Avg != 30.5 || p[0].Min != 1 || p[0].Max != 60 {
		t.Fatalf("got %+v", p)
	}
	if ks := histKeys(); len(ks) != 1 || ks[0] != "cpu" {
		t.Fatalf("keys %v", ks)
	}
}

func TestHsLevelsAndOverflow(t *testing.T) {
	hsReset()
	start := time.Now().Unix() - 7200
	for i := 0; i <= 7200; i++ {
		hsRec("cpu", float64(i%100), start+int64(i))
	}
	if n := len(histSeries("cpu", 5*time.Minute)); n < 295 || n > 301 {
		t.Errorf("1s level: %d", n)
	}
	if p := histSeries("cpu", time.Hour); len(p) < 59 || len(p) > 61 || p[1].T-p[0].T != 60 {
		t.Errorf("1m level: %d", len(p))
	}
	if p := histSeries("cpu", 48*time.Hour); len(p) < 7 || len(p) > 9 || p[1].T-p[0].T != 900 {
		t.Errorf("15m level: %d", len(p))
	}
	if r := hsData["cpu"].lv[0].list(); len(r) != 300 || r[0].T != start+7200-299 {
		t.Errorf("ring: len %d first %d", len(r), r[0].T-start)
	}
}

func TestHsSaveLoad(t *testing.T) {
	hsReset()
	start := time.Now().Unix() - 3*3600
	for i := 0; i < 3*3600; i += 5 {
		hsRec("net.rx", float64(i), start+int64(i))
	}
	want := histSeries("net.rx", 24*time.Hour)
	path := filepath.Join(t.TempDir(), "h.bin")
	if err := histSave(path); err != nil {
		t.Fatal(err)
	}
	hsReset()
	if err := histLoad(path); err != nil {
		t.Fatal(err)
	}
	got := histSeries("net.rx", 24*time.Hour)
	if len(got) != len(want) || len(got) == 0 || got[len(got)-1] != want[len(want)-1] {
		t.Fatalf("roundtrip: %d vs %d", len(got), len(want))
	}
	raw, _ := os.ReadFile(path)
	for name, b := range map[string][]byte{"trunc": raw[:len(raw)-7], "magic": append([]byte("XXXX"), raw[4:]...), "empty": nil} {
		bad := filepath.Join(t.TempDir(), name)
		os.WriteFile(bad, b, 0o600)
		if histLoad(bad) == nil || len(histKeys()) != 0 {
			t.Errorf("%s: want error and empty state", name)
		}
	}
}

func TestSparkline(t *testing.T) {
	s := []rune(sparkline([]float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}, 5))
	if len(s) != 5 || s[0] != '▁' || s[4] != '█' {
		t.Errorf("got %q", string(s))
	}
	if f := []rune(sparkline([]float64{5, 5, 5}, 10)); len(f) != 3 || f[0] != '▄' {
		t.Errorf("flat %q", string(f))
	}
}

func TestRenderChart(t *testing.T) {
	if _, err := renderChart("x", []hsPoint{{T: 1}}, "%"); err == nil || !strings.Contains(err.Error(), "not enough") {
		t.Errorf("err %v", err)
	}
	var pts []hsPoint
	for i := 0; i < 100; i++ {
		v := float32(i % 50)
		pts = append(pts, hsPoint{int64(1700000000 + i*60), v, v - 5, v + 10})
	}
	a, err := renderChart("cpu %  24h", pts, "%")
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(a))
	if err != nil || img.Bounds().Dx() != 800 || img.Bounds().Dy() != 320 {
		t.Fatalf("decode: %v %v", err, img)
	}
	b, _ := renderChart("cpu %  24h", pts, "%")
	if sha256.Sum256(a) != sha256.Sum256(b) {
		t.Error("not deterministic")
	}
	if _, err := renderChart("net rx", pts, "B/s"); err != nil {
		t.Error(err)
	}
}

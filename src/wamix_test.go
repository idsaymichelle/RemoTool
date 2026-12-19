package main

import (
	"context"
	"encoding/binary"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWaResample(t *testing.T) {
	var buf []float32
	var pos float64
	var pl, pr float32
	in := 44100
	for p := 0; p < 10; p++ {
		l := make([]float32, in/10)
		for i := range l {
			l[i] = float32(p*in/10+i) / float32(in)
		}
		buf, pos, pl, pr = waResample(buf, l, l, in, pos, pl, pr)
	}
	frames := len(buf) / 2
	if frames < waRate-2 || frames > waRate+2 {
		t.Fatalf("%d frames for 1 s", frames)
	}
	for i := 1; i < frames; i++ {
		if d := buf[2*i] - buf[2*i-2]; d < 0 || math.Abs(float64(d)-float64(in)/waRate/float64(in)) > 1e-4 {
			t.Fatalf("frame %d step %v", i, d)
		}
	}
}

func TestWaMixer(t *testing.T) {
	t0 := time.Now()
	m := waMixer{start: t0}
	ahead := make([]float32, 2*waRate)
	b := m.mix(t0.Add(100*time.Millisecond), []*[]float32{&ahead}, nil)
	if len(b) != 4*2*waRate/10 {
		t.Fatalf("%d bytes for 0.1 s", len(b))
	}
	if len(ahead) > 2*waRate*3/10 {
		t.Fatalf("source ahead not trimmed: %d", len(ahead))
	}
	if b := m.mix(t0.Add(100*time.Millisecond), nil, nil); len(b) != 0 {
		t.Fatal("no time passed, no sound")
	}
}

func TestSoundFeedRealFFmpeg(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg here")
	}
	out := filepath.Join(t.TempDir(), "a.m4a")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	o := stOpts{stop: ctx}
	args := append(append([]string{"-hide_banner", "-loglevel", "error"}, waArgs()...), "-c:a", "aac", "-y", out)
	var log stRing
	p, err := stSpawn(ff, args, &log, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := recWait(ctx, p, true); err != nil {
		t.Fatal(err, log.take())
	}
	got, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", out).Output()
	d, _ := strconv.ParseFloat(strings.TrimSpace(string(got)), 64)
	if d < 1.5 || d > 2.6 {
		t.Fatalf("duration %v, log %q", d, log.take())
	}
}

func TestWaMixGains(t *testing.T) {
	t0 := time.Now()
	m := waMixer{start: t0}
	mic, pc := []float32{0.1, 0.1}, []float32{0.5, 0.5}
	b := m.mix(t0.Add(time.Second/40000), []*[]float32{&mic, &pc}, []float32{2, 0.5})
	if len(b) < 8 {
		t.Fatal(len(b))
	}
	if v := math.Float32frombits(binary.LittleEndian.Uint32(b)); v < 0.449 || v > 0.451 {
		t.Fatal(v)
	}
}

func TestGainStepOffGrid(t *testing.T) {
	waGain(false)
	waGainPC.Store(60)
	if v := waGainStep(false, -1); v != 50 {
		t.Fatal("down from 60:", v)
	}
	waGainPC.Store(60)
	if v := waGainStep(false, 1); v != 75 {
		t.Fatal("up from 60:", v)
	}
}

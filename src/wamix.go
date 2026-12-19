package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const waRate = 48000

const waIn = "rt-sound"

func waArgs() []string {
	return append(ffInQueue("1024"), "-f", "wav", "-ignore_length", "1", "-i", waIn)
}

func waHeader() []byte {
	h := make([]byte, 44)
	le := binary.LittleEndian
	copy(h, "RIFF")
	le.PutUint32(h[4:], 0xFFFFFFFF)
	copy(h[8:], "WAVEfmt ")
	le.PutUint32(h[16:], 16)
	le.PutUint16(h[20:], 3)
	le.PutUint16(h[22:], 2)
	le.PutUint32(h[24:], waRate)
	le.PutUint32(h[28:], waRate*2*4)
	le.PutUint16(h[32:], 2*4)
	le.PutUint16(h[34:], 32)
	copy(h[36:], "data")
	le.PutUint32(h[40:], 0xFFFFFFFF)
	return h
}

func waResample(buf, l, r []float32, rate int, pos float64, prevL, prevR float32) ([]float32, float64, float32, float32) {
	n := len(l)
	if n == 0 {
		return buf, pos, prevL, prevR
	}
	step := float64(rate) / waRate
	at := func(x []float32, prev float32, i int) float32 {
		if i < 0 {
			return prev
		}
		return x[i]
	}
	for ; pos < float64(n); pos += step {
		i := int(pos)
		f := float32(pos - float64(i))
		a, b := i-1, i
		buf = append(buf, at(l, prevL, a)+(at(l, prevL, b)-at(l, prevL, a))*f, at(r, prevR, a)+(at(r, prevR, b)-at(r, prevR, a))*f)
	}
	return buf, pos - float64(n), l[n-1], r[n-1]
}

type waMixer struct {
	start   time.Time
	written int64
}

func (m *waMixer) mix(now time.Time, bufs []*[]float32, gains []float32) []byte {
	n := min(int(int64(now.Sub(m.start).Seconds()*waRate)-m.written), waRate)
	if n <= 0 {
		return nil
	}
	m.written += int64(n)
	out := make([]float32, 2*n)
	for k, b := range bufs {
		g := float32(1)
		if k < len(gains) {
			g = gains[k]
		}
		take := min(len(*b), 2*n)
		for i := 0; i < take; i++ {
			out[i] += (*b)[i] * g
		}
		rest := (*b)[take:]
		if len(rest) > 2*waRate*3/10 {
			rest = rest[len(rest)-2*waRate/10:]
		}
		*b = append((*b)[:0], rest...)
	}
	p := make([]byte, 4*len(out))
	for i, v := range out {
		v = max(-1, min(1, v+(rand.Float32()-0.5)*2e-5))
		binary.LittleEndian.PutUint32(p[4*i:], math.Float32bits(v))
	}
	return p
}

var (
	waGainMic, waGainPC atomic.Int32
	waGainLoad          sync.Once
)

const waGainMicDef, waGainPCDef = 200, 60

var waGainLevels = []int32{0, 25, 50, 75, 100, 150, 200, 250, 300, 400}

func waGain(mic bool) int32 {
	waGainLoad.Do(func() {
		m, p := int32(waGainMicDef), int32(waGainPCDef)
		stateGet("audio.gain.mic", &m)
		stateGet("audio.gain.pc", &p)
		waGainMic.Store(m)
		waGainPC.Store(p)
	})
	if mic {
		return waGainMic.Load()
	}
	return waGainPC.Load()
}

func waGainStep(mic bool, dir int) int32 {
	cur := waGain(mic)
	i := slices.Index(waGainLevels, cur)
	if i < 0 {
		i = 0
		for j, v := range waGainLevels {
			if v <= cur {
				i = j
			}
		}
		if dir < 0 {
			dir++
		}
	}
	i = min(max(i+dir, 0), len(waGainLevels)-1)
	v := waGainLevels[i]
	if mic {
		waGainMic.Store(v)
		statePut("audio.gain.mic", v)
	} else {
		waGainPC.Store(v)
		statePut("audio.gain.pc", v)
	}
	return v
}

func waGainRows(mic, pc bool) kbRows {
	var rows kbRows
	if mic {
		rows = append(rows, []map[string]string{btn("🎙 −", "ga:m:-"), btn(fmt.Sprintf("🎙 Mic %d%%", waGain(true)), "ga:m:0"), btn("🎙 +", "ga:m:+")})
	}
	if pc {
		rows = append(rows, []map[string]string{btn("🔊 −", "ga:p:-"), btn(fmt.Sprintf("🔊 PC %d%%", waGain(false)), "ga:p:0"), btn("🔊 +", "ga:p:+")})
	}
	return rows
}

func init() {
	extButtons["ga"] = func(chatID int64, rest string) string {
		which, dir, _ := strings.Cut(rest, ":")
		d := map[string]int{"+": 1, "-": -1}[dir]
		v := waGainStep(which == "m", d)
		showPanel(chatID, panelScreen)
		return fmt.Sprintf("%s: %d%%", map[bool]string{true: "Microphone", false: "PC sound"}[which == "m"], v)
	}
}

type waDev struct{ ID, Name string }

func waMicID() string {
	var id string
	stateGet("audio.mic", &id)
	return id
}

var waMicCache struct {
	sync.Mutex
	list []waDev
	def  string
	at   time.Time
}

func waMicList() ([]waDev, string) {
	waMicCache.Lock()
	defer waMicCache.Unlock()
	if time.Since(waMicCache.at) > 10*time.Second {
		if l, d, err := waMics(); err == nil {
			waMicCache.list, waMicCache.def = l, d
		}
		waMicCache.at = time.Now()
	}
	return waMicCache.list, waMicCache.def
}

func waMicName() string {
	list, def := waMicList()
	want := waMicID()
	if want == "" {
		want = def
	}
	for _, d := range list {
		if d.ID == want {
			if want == def && waMicID() == "" {
				return d.Name + " (Windows default)"
			}
			return d.Name
		}
	}
	if waMicID() != "" {
		return "the chosen one is not connected: the Windows default is used"
	}
	return "Windows default"
}

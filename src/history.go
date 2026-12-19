package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type hsPoint struct {
	T             int64
	Avg, Min, Max float32
}

var hsCaps = [3]int{300, 1440, 2880}

type hsRing struct {
	b    []hsPoint
	head int
}

func (r *hsRing) add(p hsPoint, capN int) {
	if len(r.b) < capN {
		r.b = append(r.b, p)
		return
	}
	r.b[r.head] = p
	r.head = (r.head + 1) % capN
}

func (r *hsRing) list() []hsPoint {
	return append(append([]hsPoint(nil), r.b[r.head:]...), r.b[:r.head]...)
}

type hsAcc struct {
	bucket   int64
	n        int
	sum      float64
	min, max float32
}

type hsSeries struct {
	lv  [3]hsRing
	acc [2]hsAcc
}

var (
	hsMu   sync.Mutex
	hsData = map[string]*hsSeries{}
)

func hsTracked(key string) bool {
	switch key {
	case "cpu", "mem.used%", "disk.used%", "net.rx", "net.tx", "gpu.util", "battery",
		"cpu.mhz", "disk.io.read", "disk.io.write":
		return true
	}
	return strings.HasPrefix(key, "disk.") && strings.HasSuffix(key, ".used%")
}

func (s *hsSeries) feed(i int, t, step int64, avg, mn, mx float32) {
	a := &s.acc[i]
	if b := t / step; a.n > 0 && a.bucket != b {
		p := hsPoint{a.bucket * step, float32(a.sum / float64(a.n)), a.min, a.max}
		s.lv[i+1].add(p, hsCaps[i+1])
		if i == 0 {
			s.feed(1, p.T, 900, p.Avg, p.Min, p.Max)
		}
		a.n = 0
	}
	if a.n == 0 {
		a.bucket, a.sum, a.min, a.max = t/step, 0, mn, mx
	}
	a.n++
	a.sum += float64(avg)
	a.min = min(a.min, mn)
	a.max = max(a.max, mx)
}

func histRecord(ms []Metric, t time.Time) {
	hsMu.Lock()
	defer hsMu.Unlock()
	ts := t.Unix()
	for _, m := range ms {
		if !hsTracked(m.Key) || math.IsNaN(m.Value) || math.IsInf(m.Value, 0) {
			continue
		}
		s := hsData[m.Key]
		if s == nil {
			s = &hsSeries{}
			hsData[m.Key] = s
		}
		v := float32(m.Value)
		s.lv[0].add(hsPoint{ts, v, v, v}, hsCaps[0])
		s.feed(0, ts, 60, v, v, v)
	}
}

func histSeries(key string, span time.Duration) []hsPoint {
	hsMu.Lock()
	defer hsMu.Unlock()
	s := hsData[key]
	if s == nil {
		return nil
	}
	lv := 2
	if span <= 5*time.Minute {
		lv = 0
	} else if span <= 24*time.Hour {
		lv = 1
	}
	cut := time.Now().Add(-span).Unix()
	var out []hsPoint
	for _, p := range s.lv[lv].list() {
		if p.T >= cut {
			out = append(out, p)
		}
	}
	return out
}

func histKeys() []string {
	hsMu.Lock()
	defer hsMu.Unlock()
	ks := make([]string, 0, len(hsData))
	for k := range hsData {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

var histSaveMu sync.Mutex

func histSave(path string) error {
	histSaveMu.Lock()
	defer histSaveMu.Unlock()
	type snap struct {
		k      string
		l1, l2 []hsPoint
	}
	hsMu.Lock()
	if len(hsData) == 0 {
		hsMu.Unlock()
		return nil
	}
	snaps := make([]snap, 0, len(hsData))
	for k, s := range hsData {
		snaps = append(snaps, snap{k, s.lv[1].list(), s.lv[2].list()})
	}
	hsMu.Unlock()
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].k < snaps[j].k })
	var buf bytes.Buffer
	var err error
	w := func(v any) {
		if err == nil {
			err = binary.Write(&buf, binary.LittleEndian, v)
		}
	}
	w([]byte("RTH1"))
	w(uint16(1))
	w(uint32(len(snaps)))
	for _, sn := range snaps {
		w(uint16(len(sn.k)))
		w([]byte(sn.k))
		for _, pts := range [][]hsPoint{sn.l1, sn.l2} {
			w(uint32(len(pts)))
			w(pts)
		}
	}
	if err != nil {
		return err
	}
	return atomicWrite(path, buf.Bytes(), 0o600)
}

func histLoad(path string) error {
	var first error
	for _, p := range []string{path, path + ".bak"} {
		f, err := os.Open(p)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		data, perr := hsParse(bufio.NewReader(f))
		f.Close()
		if perr == nil {
			hsMu.Lock()
			hsData = data
			hsMu.Unlock()
			return nil
		}
		if first == nil || os.IsNotExist(first) {
			first = perr
		}
	}
	if first != nil && !os.IsNotExist(first) {
		hsMu.Lock()
		hsData = map[string]*hsSeries{}
		hsMu.Unlock()
	}
	return first
}

func hsParse(r io.Reader) (map[string]*hsSeries, error) {
	le := binary.LittleEndian
	var magic [4]byte
	var ver uint16
	var n uint32
	if err := binary.Read(r, le, &magic); err != nil || string(magic[:]) != "RTH1" {
		return nil, errors.New("history: bad header")
	}
	if err := binary.Read(r, le, &ver); err != nil || ver != 1 {
		return nil, errors.New("history: bad version")
	}
	if err := binary.Read(r, le, &n); err != nil || n > 4096 {
		return nil, errors.New("history: bad count")
	}
	out := map[string]*hsSeries{}
	for i := uint32(0); i < n; i++ {
		var nl uint16
		if err := binary.Read(r, le, &nl); err != nil || nl == 0 || nl > 256 {
			return nil, errors.New("history: bad name")
		}
		name := make([]byte, nl)
		if _, err := io.ReadFull(r, name); err != nil {
			return nil, fmt.Errorf("history: %w", err)
		}
		s := &hsSeries{}
		for _, l := range []int{1, 2} {
			var c uint32
			if err := binary.Read(r, le, &c); err != nil || int(c) > hsCaps[l] {
				return nil, errors.New("history: bad length")
			}
			s.lv[l].b = make([]hsPoint, c)
			if err := binary.Read(r, le, s.lv[l].b); err != nil {
				return nil, fmt.Errorf("history: %w", err)
			}
		}
		out[string(name)] = s
	}
	return out, nil
}

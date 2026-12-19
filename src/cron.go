package main

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

type crSched struct {
	min, hour, dom, mon, dow uint64
	domStar, dowStar         bool
}

func crField(s string, lo, hi int) (uint64, error) {
	var m uint64
	for _, item := range strings.Split(s, ",") {
		rng, step, hasStep := strings.Cut(item, "/")
		n := 1
		if hasStep {
			var err error
			if n, err = strconv.Atoi(step); err != nil || n < 1 {
				return 0, fmt.Errorf("invalid step %q", step)
			}
			n = min(n, hi+1)
		}
		a, b := lo, hi
		if rng != "*" {
			x, y, isRange := strings.Cut(rng, "-")
			var e1, e2 error
			a, e1 = strconv.Atoi(x)
			b = a
			if isRange {
				b, e2 = strconv.Atoi(y)
			} else if hasStep {
				b = hi
			}
			if e1 != nil || e2 != nil {
				return 0, fmt.Errorf("invalid value %q", item)
			}
		}
		if a < lo || b > hi || a > b {
			return 0, fmt.Errorf("%q is out of range %d-%d", item, lo, hi)
		}
		for v := a; v <= b; v += n {
			m |= 1 << uint(v)
		}
	}
	return m, nil
}

func cronParse(spec string) (*crSched, error) {
	f := strings.Fields(spec)
	if len(f) != 5 {
		return nil, errors.New("cron: 5 fields are required (minute hour day month weekday)")
	}
	c := &crSched{domStar: strings.HasPrefix(f[2], "*"), dowStar: strings.HasPrefix(f[4], "*")}
	var err error
	for i, p := range []struct {
		dst    *uint64
		lo, hi int
	}{{&c.min, 0, 59}, {&c.hour, 0, 23}, {&c.dom, 1, 31}, {&c.mon, 1, 12}, {&c.dow, 0, 7}} {
		if *p.dst, err = crField(f[i], p.lo, p.hi); err != nil {
			return nil, fmt.Errorf("cron, field %d: %w", i+1, err)
		}
	}
	if c.dow&(1<<7) != 0 {
		c.dow = c.dow&^(1<<7) | 1
	}
	return c, nil
}

func (c *crSched) dayOK(w time.Time) bool {
	d, wd := c.dom>>uint(w.Day())&1 == 1, c.dow>>uint(w.Weekday())&1 == 1
	if c.domStar || c.dowStar {
		return d && wd
	}
	return d || wd
}

func (c *crSched) Next(after time.Time) time.Time {
	loc := after.Location()
	a := after.In(loc)
	w := time.Date(a.Year(), a.Month(), a.Day(), a.Hour()-2, a.Minute()+1, 0, 0, time.UTC)
	limit := w.AddDate(5, 0, 0)
	for w.Before(limit) {
		switch {
		case c.mon>>uint(w.Month())&1 == 0:
			w = time.Date(w.Year(), w.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		case !c.dayOK(w):
			w = time.Date(w.Year(), w.Month(), w.Day()+1, 0, 0, 0, 0, time.UTC)
		case c.hour>>uint(w.Hour())&1 == 0:
			w = w.Truncate(time.Hour).Add(time.Hour)
		case c.min>>uint(w.Minute())&1 == 0:
			w = w.Add(time.Minute)
		default:
			t := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), 0, 0, loc)
			cands := []time.Time{t}
			if bits.OnesCount64(c.hour) > 1 {
				cands = []time.Time{t.Add(-time.Hour), t, t.Add(time.Hour)}
			}
			best := time.Time{}
			for _, x := range cands {
				if !x.After(after) || (!x.Equal(t) && (x.Hour() != w.Hour() || x.Minute() != w.Minute() || x.Day() != w.Day())) {
					continue
				}
				if best.IsZero() || x.Before(best) {
					best = x
				}
			}
			if !best.IsZero() {
				return best
			}
			w = w.Add(time.Minute)
		}
	}
	return time.Time{}
}

var crDow = strings.NewReplacer("-вс", "-7", "-sun", "-7", "пн", "1", "вт", "2", "ср", "3", "чт", "4", "пт", "5", "сб", "6", "вс", "0",
	"mon", "1", "tue", "2", "wed", "3", "thu", "4", "fri", "5", "sat", "6", "sun", "0",
	"будни", "1-5", "weekdays", "1-5", "выходные", "6,0", "weekends", "6,0")

func crHM(s string) (h, m int, err error) {
	hs, ms, _ := strings.Cut(s, ":")
	h, err = strconv.Atoi(hs)
	if err == nil && ms != "" {
		m, err = strconv.Atoi(ms)
	}
	if err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("invalid time %q", s)
	}
	return
}

func humanToCron(s string) (string, error) {
	if _, err := cronParse(s); err == nil {
		return strings.Join(strings.Fields(s), " "), nil
	}
	f := strings.Fields(strings.ToLower(s))
	mn, hr, dw, rng := "0", "*", "*", ""
	var sm, sh, rh1, rh2 int
	hasTime := false
	for i := 0; i < len(f); i++ {
		next := func() string {
			i++
			if i < len(f) {
				return f[i]
			}
			return ""
		}
		var err error
		switch w := f[i]; w {
		case "каждые", "каждый", "каждую", "every":
			if i+1 < len(f) && f[i+1][0] >= '0' && f[i+1][0] <= '9' {
				d, e := parseHumanDuration(next())
				switch {
				case e != nil || d <= 0:
					err = errors.New("invalid interval")
				case d%time.Hour == 0 && d/time.Hour < 24:
					sh = int(d / time.Hour)
				case d%time.Minute == 0 && d < time.Hour:
					sm = int(d / time.Minute)
				default:
					err = errors.New("interval: minutes (<60) or whole hours")
				}
			}
		case "день", "day", "ежедневно", "daily":
		case "с", "from":
			a, to, b := next(), next(), next()
			h1, _, e1 := crHM(a)
			h2, _, e2 := crHM(b)
			if to != "до" && to != "to" || e1 != nil || e2 != nil {
				err = errors.New("expected \"from H to H\"")
			}
			rng, rh1, rh2 = fmt.Sprintf("%d-%d", h1, h2), h1, h2
		case "в", "at":
			err = hmSet(next(), &mn, &hr, &hasTime)
		case "по", "on":
			dw = crDow.Replace(next())
		default:
			if err = hmSet(w, &mn, &hr, &hasTime); err != nil {
				err = fmt.Errorf("did not understand \"%s\"", w)
			}
		}
		if err != nil {
			return "", err
		}
	}
	switch {
	case sm > 0:
		mn, hr = "*/"+strconv.Itoa(sm), "*"
		if rng != "" {
			if rh2 == rh1 {
				return "", errors.New("empty range: \"from 9 to 18\"")
			}
			hr = rng
			if rh2 > rh1 {
				hr = fmt.Sprintf("%d-%d", rh1, rh2-1)
			}
		}
	case sh > 0:
		hr = "*/" + strconv.Itoa(sh)
		if rng != "" {
			hr = rng + "/" + strconv.Itoa(sh)
		}
	case !hasTime && rng != "":
		hr = rng
	case !hasTime:
		return "", errors.New("no time given: \"at 9:00\", \"every 15m\"…")
	}
	if sm > 0 && 60%sm != 0 {
		return "", crBadStep(sm, 60, "m")
	}
	if sh > 0 && rng == "" && 24%sh != 0 {
		return "", crBadStep(sh, 24, "h")
	}
	out := strings.Join([]string{mn, hr, "*", "*", dw}, " ")
	if _, err := cronParse(out); err != nil {
		return "", err
	}
	return out, nil
}

func crBadStep(n, period int, unit string) error {
	lo, hi := 1, period
	for d := 1; d <= period; d++ {
		if period%d == 0 {
			if d < n {
				lo = d
			} else if d > n && hi == period {
				hi = d
			}
		}
	}
	return fmt.Errorf("\"every %d%s\" does not divide evenly into %d%s, so cron would run at uneven intervals. Use %d%s or %d%s", n, unit, period, unit, lo, unit, hi, unit)
}

func hmSet(s string, mn, hr *string, set *bool) error {
	h, m, err := crHM(s)
	if err == nil {
		*mn, *hr, *set = strconv.Itoa(m), strconv.Itoa(h), true
	}
	return err
}

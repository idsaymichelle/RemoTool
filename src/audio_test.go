package main

import "testing"

func TestVolParseArg(t *testing.T) {
	cases := []struct {
		in     string
		cur    float32
		target float32
		mute   int
		show   bool
		err    bool
	}{
		{"", 0.5, -1, volMuteNone, true, false},
		{"?", 0.5, -1, volMuteNone, true, false},
		{"50", 0.1, 0.5, 0, false, false},
		{"50%", 0.1, 0.5, 0, false, false},
		{"150", 0.1, 1, 0, false, false},
		{"0", 0.1, 0, 0, false, false},
		{"+15", 0.5, 0.65, 0, false, false},
		{"-30", 0.1, 0, 0, false, false},
		{"up", 0.95, 1, 0, false, false},
		{"+", 0.5, 0.6, 0, false, false},
		{"-", 0.5, 0.4, 0, false, false},
		{"down", 0.5, 0.4, 0, false, false},
		{"mute", 0.5, -1, volMuteOn, false, false},
		{"Unmute", 0.5, -1, volMuteOff, false, false},
		{"m", 0.5, -1, volMuteToggle, false, false},
		{"abc", 0.5, -1, 0, false, true},
	}
	for _, c := range cases {
		tg, m, sh, err := volParseArg(c.in, c.cur)
		if (err != nil) != c.err || m != c.mute || sh != c.show || (!c.err && (tg-c.target > 1e-4 || c.target-tg > 1e-4)) {
			t.Errorf("%q: got %v %d %v %v", c.in, tg, m, sh, err)
		}
	}
}

func TestVolExact(t *testing.T) {
	for in, want := range map[string]int{"35": 35, " 0 ": 0, "100%": 100} {
		if n, ok := volExact(in); !ok || n != want {
			t.Errorf("%q → %d %v", in, n, ok)
		}
	}
	for _, bad := range []string{"-5", "+5", "150", "abc", ""} {
		if _, ok := volExact(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

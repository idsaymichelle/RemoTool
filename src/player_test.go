package main

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func plDecode(line string) (verb string, n int, ok bool) {
	f := strings.Fields(line)
	if len(f) == 0 {
		return "", 0, false
	}
	switch f[0] {
	case "play", "pause", "stop", "status":
		return f[0], 0, len(f) == 1
	case "seek", "vol":
		if len(f) != 2 {
			return "", 0, false
		}
		v, err := strconv.Atoi(f[1])
		if err != nil || f[0] == "vol" && (v < 0 || v > 100) {
			return "", 0, false
		}
		return f[0], v, true
	}
	return "", 0, false
}

func TestPlayerProtocol(t *testing.T) {
	for _, c := range []struct {
		verb string
		n    int
		line string
	}{{"play", 0, "play\n"}, {"seek", -10, "seek -10\n"}, {"seek", 10, "seek 10\n"}, {"vol", 55, "vol 55\n"}, {"vol", 500, "vol 100\n"}, {"vol", -5, "vol 0\n"}, {"status", 0, "status\n"}} {
		if got := plEncode(c.verb, c.n); got != c.line {
			t.Errorf("encode %s %d = %q", c.verb, c.n, got)
		}
		v, n, ok := plDecode(c.line)
		if !ok || v != c.verb || (c.verb == "seek" && n != c.n) {
			t.Errorf("decode %q = %s %d %v", c.line, v, n, ok)
		}
	}
	for _, bad := range []string{"", "fly", "seek", "seek x", "vol 101", "play 1"} {
		if _, _, ok := plDecode(bad); ok {
			t.Errorf("decode %q accepted", bad)
		}
	}
}

func TestPlayerStatusParse(t *testing.T) {
	s, err := plParseStatus(`{"state":"playing","pos":12.5,"dur":200,"vol":80,"err":""}` + "\r\n")
	if err != nil || s.State != "playing" || s.Pos != 12.5 || s.Dur != 200 || s.Vol != 80 {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"", "garbage", `{"pos":1}`} {
		if _, err := plParseStatus(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestPlayerBar(t *testing.T) {
	for _, c := range []struct {
		pos, dur float64
		w        int
	}{{0, 0, 20}, {5, 10, 20}, {10, 10, 20}, {99, 10, 20}, {-1, 10, 20}, {1, 2, 50}, {1, 2, 0}} {
		b := plBar(c.pos, c.dur, c.w)
		if n := utf8.RuneCountInString(b); n > 20 || n < 1 || (c.w >= 1 && c.w <= 20 && n != c.w) {
			t.Errorf("%v: width %d", c, n)
		}
	}
	if strings.Count(plBar(5, 10, 20), "█") != 10 {
		t.Error("half bar")
	}
	if plClock(65) != "1:05" || plClock(3725) != "1:02:05" {
		t.Error("clock")
	}
}

func TestPlayerAudioExtAndTempName(t *testing.T) {
	for n, want := range map[string]bool{"a.MP3": true, "b.opus": true, "c.txt": false, "d": false, "e.wma": true} {
		if plIsAudio(n) != want {
			t.Errorf("%s", n)
		}
	}
	if got := plTempName("Песня №1.MP3", "audio", 3); got != "player-3-_____1.mp3" && !strings.HasPrefix(got, "player-3-") || !strings.HasSuffix(got, ".mp3") {
		t.Errorf("%s", got)
	}
	if got := plTempName("voice", "voice", 1); !strings.HasSuffix(got, ".ogg") {
		t.Errorf("%s", got)
	}
	if got := plTempName("../../x y.flac", "audio", 2); strings.ContainsAny(got, "/\\ ") {
		t.Errorf("%s", got)
	}
}

func TestPlayerScreenIdle(t *testing.T) {
	plMu.Lock()
	plCur = nil
	plMu.Unlock()
	text, rows := plScreen()
	if !strings.Contains(text, "Player") || len(rows) != 1 {
		t.Error(text)
	}
	if extScreens["pl"] == nil || extButtons["pl"] == nil {
		t.Error("registry")
	}
}

func TestPlTrimOffersKeepsNewest(t *testing.T) {
	m := map[string]plOffer{}
	for i := 1; i <= 40; i++ {
		m[strconv.Itoa(i)] = plOffer{seq: i}
	}
	plTrimOffers(m, 30)
	if len(m) != 30 || m["40"].seq != 40 || m["10"].seq != 0 || m["11"].seq != 11 {
		t.Fatal(len(m))
	}
}

func TestPlayerStopCancelsDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	tr := &plTrack{path: filepath.Join(t.TempDir(), "x"), cancel: cancel}
	plMu.Lock()
	plStopLocked(tr, "stopped")
	plMu.Unlock()
	if ctx.Err() == nil {
		t.Fatal("download not cancelled")
	}
}

func TestWgVersionArgs(t *testing.T) {
	if a := apWingetArgs([]string{"--version"}); len(a) != 1 {
		t.Fatal(a)
	}
	in := []string{"list", "x"}
	if a := apWingetArgs(in[:1]); len(a) != 3 || a[1] != "--accept-source-agreements" || in[1] != "x" {
		t.Fatal(a, in)
	}
}

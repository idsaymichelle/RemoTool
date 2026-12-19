package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestStFind(t *testing.T) {
	root := t.TempDir()
	exe, data, la := filepath.Join(root, "exe"), filepath.Join(root, "data"), filepath.Join(root, "la")
	no := func(string) (string, error) { return "", errors.New("no") }
	mk := func(p string, age time.Duration) {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o755)
		tm := time.Now().Add(-age)
		os.Chtimes(p, tm, tm)
	}
	f := stFinder{Exe: exe, Data: data, LocalApp: la, LookPath: no}
	if stFindIn(f) != "" {
		t.Fatal("nothing yet")
	}
	pk := filepath.Join(la, "Microsoft", "WinGet", "Packages")
	mk(filepath.Join(pk, "Gyan.FFmpeg_a", "ffmpeg-6", "bin", "ffmpeg.exe"), 48*time.Hour)
	newest := filepath.Join(pk, "Gyan.FFmpeg.Essentials_b", "ffmpeg-7", "bin", "ffmpeg.exe")
	mk(newest, time.Hour)
	if got := stFindIn(f); got != newest {
		t.Fatalf("glob newest: %s", got)
	}
	links := filepath.Join(la, "Microsoft", "WinGet", "Links", "ffmpeg.exe")
	mk(links, 0)
	if got := stFindIn(f); got != links {
		t.Fatalf("links: %s", got)
	}
	f.LookPath = func(string) (string, error) { return "/bin/ffmpeg", nil }
	if got := stFindIn(f); got != "/bin/ffmpeg" {
		t.Fatalf("PATH before WinGet: %s", got)
	}
	mk(filepath.Join(data, "ffmpeg.exe"), 0)
	if got := stFindIn(f); got != filepath.Join(data, "ffmpeg.exe") {
		t.Fatalf("data: %s", got)
	}
	mk(filepath.Join(exe, "ffmpeg.exe"), 0)
	if got := stFindIn(f); got != filepath.Join(exe, "ffmpeg.exe") {
		t.Fatalf("exe dir wins: %s", got)
	}
}

func has(a []string, s ...string) bool {
	for i := range a {
		if i+len(s) <= len(a) && strings.Join(a[i:i+len(s)], "\x00") == strings.Join(s, "\x00") {
			return true
		}
	}
	return false
}

func TestStArgs(t *testing.T) {
	mon := scrMon{X: -1920, Y: 0, W: 1920, H: 1080}
	base := stArgsIn{Cap: "ddagrab", Preset: stPresets[1], Mon: mon, MonIdx: 1, URL: "rtmps://dc5.rtmp.t.me/s/", Key: "/123:abc"}
	z := base
	z.Enc, z.Zero = "h264_nvenc", true
	a := stArgs(z)
	if a[len(a)-1] != "rtmps://dc5.rtmp.t.me/s/123:abc" {
		t.Fatalf("url join: %q", a[len(a)-1])
	}
	for _, w := range [][]string{{"-c:v", "h264_nvenc"}, {"-preset", "p1"}, {"-tune", "ll"}, {"-rc", "cbr"}, {"-b:v", "2000k"}, {"-maxrate", "2000k"},
		{"-bufsize", "4000k"}, {"-g", "60"}, {"-progress", "pipe:2"}, {"-c:a", "aac"}, {"-f", "flv"}, {"-map", "[v]"}, {"-map", "0:a"}} {
		if !has(a, w...) {
			t.Errorf("missing %v in %v", w, a)
		}
	}
	if !has(a, "-filter_complex", "ddagrab=output_idx=1:framerate=30,scale_d3d11=1280:720:format=nv12[v]") {
		t.Errorf("zero-copy filter: %v", a)
	}
	n := base
	n.Enc = "libx264"
	a = stArgs(n)
	if !has(a, "-filter_complex", "ddagrab=output_idx=1:framerate=30,hwdownload,format=bgra,scale=1280:720,format=yuv420p[v]") ||
		!has(a, "-preset", "superfast") || !has(a, "-tune", "zerolatency") || !has(a, "-bf", "0") || !has(a, "-profile:v", "main") || !has(a, "-keyint_min", "60") {
		t.Errorf("libx264: %v", a)
	}
	g := base
	g.Enc, g.Cap, g.Preset = "h264_amf", "gdigrab", stPresets[2]
	a = stArgs(g)
	if !has(a, "-offset_x", "-1920") || !has(a, "-video_size", "1920x1080") || !has(a, "-vf", "scale=1920:1080,format=nv12") ||
		!has(a, "-map", "1:v") || !has(a, "-usage", "lowlatency") || !has(a, "-b:v", "3000k") || !has(a, "-g", "60") {
		t.Errorf("gdigrab/amf: %v", a)
	}
	for _, x := range a {
		if strings.HasPrefix(x, "\"") {
			t.Errorf("quoted arg %q", x)
		}
	}
	if w, h := stFit(3440, 1440, 1280, 720); w != 1280 || h != 534 {
		t.Errorf("fit ultrawide %dx%d", w, h)
	}
	if w, h := stFit(800, 600, 1280, 720); w != 800 || h != 600 {
		t.Errorf("no upscale %dx%d", w, h)
	}
}

func TestStProbeOrder(t *testing.T) {
	var tried []string
	run := func(path string, args []string, to time.Duration) (string, error) {
		if has(args, "-filters") {
			return " ddagrab  V->V  desktop", nil
		}
		for i, a := range args {
			if a == "-c:v" {
				tried = append(tried, args[i+1])
				if args[i+1] != "h264_amf" {
					return "", errors.New("exit 1")
				}
			}
		}
		return "", nil
	}
	c := stProbe("ffmpeg", run)
	if c.Enc != "h264_amf" || c.Cap != "gdigrab" || strings.Join(tried, ",") != "libx264,h264_nvenc,h264_qsv,h264_amf" {
		t.Fatalf("%+v %v", c, tried)
	}
	c = stProbe("ffmpeg", func(string, []string, time.Duration) (string, error) { return "", errors.New("x") })
	if c.Enc != "" || c.Cap != "gdigrab" {
		t.Fatalf("all fail: %+v", c)
	}
}

func TestStClassify(t *testing.T) {
	for in, want := range map[string]int{
		"[rtmp] Server error: Stream not found / NetStream.Publish.BadName": stkKey,
		"Error writing trailer: Broken pipe":                                stkNet,
		"Failed to resolve hostname dc5.rtmp.t.me":                          stkNet,
		"OpenEncodeSessionEx failed: no encode device (1)":                  stkEnc,
		"Unknown encoder 'h264_qsv'":                                        stkEnc,
		"something odd":                                                     stkOther,
	} {
		if got := stClassify(in); got != want {
			t.Errorf("%q → %d, want %d", in, got, want)
		}
	}
	if !strings.HasPrefix(stMsgOf(stkKey), "Telegram closed the stream") || stMsgOf(stkNet) != "no connection to Telegram" || stMsgOf(stkOther) != "ffmpeg exited" {
		t.Error("messages")
	}
}

func TestStPlan(t *testing.T) {
	p := stNewPlan(stCaps{Cap: "ddagrab", Enc: "h264_nvenc"})
	if !p.Zero {
		t.Fatal("nvenc+ddagrab starts zero-copy")
	}
	if d := p.onExit(time.Second, ""); !d.Restart || p.Zero || p.Cap != "ddagrab" || d.Wait != 0 {
		t.Fatalf("step 1: %+v %+v", d, p)
	}
	p.onExit(time.Second, "")
	if p.Cap != "gdigrab" {
		t.Fatal("step 2 gdigrab")
	}
	if d := p.onExit(time.Second, ""); p.Enc != "libx264" || d.Notice != stMsgEnc {
		t.Fatalf("step 3: %+v", d)
	}
	for i, w := range stBackoff {
		if d := p.onExit(time.Second, "Connection reset"); !d.Restart || d.Wait != w {
			t.Fatalf("restart %d: %+v", i, d)
		}
	}
	if d := p.onExit(time.Second, "Connection reset"); d.Restart || d.Why != stMsgNet {
		t.Fatalf("stop: %+v", d)
	}
	p = stNewPlan(stCaps{Cap: "gdigrab", Enc: "libx264"})
	if d := p.onExit(time.Hour, "[rtmp] Server error"); d.Restart || d.Why != stMsgKey {
		t.Fatalf("bad key must not retry: %+v", d)
	}
	p = stNewPlan(stCaps{Cap: "gdigrab", Enc: "libx264"})
	p.onExit(time.Second, "net: Broken pipe")
	p.onExit(time.Second, "net: Broken pipe")
	if d := p.onExit(2*time.Minute, "net: Broken pipe"); !d.Restart || d.Wait != stBackoff[0] {
		t.Fatalf("a long run resets the counter: %+v", d)
	}
}

func TestStEnvAndKeys(t *testing.T) {
	old := "BOT_TOKEN=1\r\nSTREAM_URL=x\nSTREAM_KEY=y\nAPI_ID=5\n\n"
	got := envLines(old, [][2]string{{"STREAM_URL", "rtmps://h/s"}, {"STREAM_KEY", "k123"}})
	if got != "BOT_TOKEN=1\nAPI_ID=5\nSTREAM_URL=rtmps://h/s\nSTREAM_KEY=k123\n" {
		t.Fatalf("%q", got)
	}
	if got := envLines(got, [][2]string{{"STREAM_URL", ""}, {"STREAM_KEY", ""}}); got != "BOT_TOKEN=1\nAPI_ID=5\n" {
		t.Fatalf("remove: %q", got)
	}
	if stMask("12345:abcdefgh") != "…efgh" || stMask("ab") != "…" {
		t.Error("mask")
	}
	for u, ok := range map[string]bool{"rtmps://dc5.rtmp.t.me/s/": true, "RTMP://a.b/c": true, "https://x.y": false, "rtmp://": false, "rtmp:///x": false, "rtmp://a b": false} {
		if stValidURL(u) != ok {
			t.Errorf("url %q", u)
		}
	}
	if stValidKey("a b") || stValidKey("abc") || !stValidKey("123456:AbCd-ef") || stValidKey("-x1234") {
		t.Error("key validation")
	}
	if stJoinURL("rtmp://h/s", "k") != "rtmp://h/s/k" || stJoinURL("rtmp://h/s//", "//k") != "rtmp://h/s/k" {
		t.Error("join")
	}
}

func stScreens(t *testing.T) []string {
	t.Helper()
	oldU, oldA, oldURL, oldKey, oldFF := users, authUser, streamURL, streamKey, stFF
	defer func() { users, authUser, streamURL, streamKey, stFF = oldU, oldA, oldURL, oldKey, oldFF }()
	handMu.Lock()
	defer handMu.Unlock()
	users, authUser = []int64{7}, 7
	var all []string
	chk := func() {
		for _, scr := range []func() (string, kbRows){stScreen} {
			text, rows := scr()
			all = append(all, text)
			for _, row := range rows {
				for _, b := range row {
					if len(b["callback_data"]) > 64 {
						t.Errorf("callback %q too long", b["callback_data"])
					}
					if len(row) > 1 && utf8.RuneCountInString(b["text"]) > 12 {
						t.Errorf("label %q wider than 12", b["text"])
					}
				}
			}
			for _, m := range strings.Split(text, "<pre>")[1:] {
				for _, l := range strings.Split(strings.SplitN(m, "</pre>", 2)[0], "\n") {
					if utf8.RuneCountInString(l) > 32 {
						t.Errorf("pre line %q wider than 32", l)
					}
				}
			}
		}
	}
	streamURL, streamKey, stFF = "", "", ""
	chk()
	streamURL, streamKey = "rtmps://dc5-very-long-hostname.rtmp.telegram.org/s/", "123456:abcdefghijkl"
	chk()
	stFF = os.Args[0]
	for p := range stPresets {
		statePut("stream.opts", stOpts{Preset: p, Mon: 1, Timer: 120})
		chk()
	}
	s := &stSess{chat: 7, opt: stOpts{Preset: 2}, mon: scrMon{W: 1920, H: 1080}, plan: &stPlan{Cap: "ddagrab", Enc: "h264_nvenc"},
		started: time.Now().Add(-time.Hour), until: time.Now().Add(30 * time.Minute)}
	stCur = s
	defer func() { stCur = nil }()
	chk()
	users = nil
	chk()
	return all
}

func TestStScreens(t *testing.T) {
	all := stScreens(t)
	if strings.Contains(strings.Join(all, ""), "abcdefghijkl") {
		t.Error("the key must be masked")
	}
}

type stFake struct {
	done, kill chan struct{}
	err        error
}

func (f *stFake) Wait() error {
	select {
	case <-f.done:
	case <-f.kill:
	}
	return f.err
}
func (f *stFake) Kill()    { close(f.kill) }
func (f *stFake) PID() int { return 1 }

func stSetupFake(t *testing.T, onSpawn func(n int, ring *stRing) *stFake) *int {
	oldS, oldA := stSpawn, stAfter
	n := new(int)
	var mu sync.Mutex
	stSpawn = func(path string, args []string, w io.Writer, _ stOpts) (stProc, error) {
		mu.Lock()
		defer mu.Unlock()
		*n++
		return onSpawn(*n, w.(*stRing)), nil
	}
	stAfter = func(d time.Duration) <-chan time.Time {
		c := make(chan time.Time, 1)
		if d < time.Hour {
			c <- time.Now()
		} else if d < 100*time.Hour {
			c <- time.Now()
		}
		return c
	}
	t.Cleanup(func() { stSpawn, stAfter = oldS, oldA })
	return n
}

func stNewFake(plan *stPlan, until time.Duration) *stSess {
	s := &stSess{chat: 0, ff: "ffmpeg", plan: plan, stopCh: make(chan struct{}), ring: &stRing{}, opt: stOpts{Preset: 1}, started: time.Now()}
	if until > 0 {
		s.until = time.Now().Add(until)
	}
	stMu.Lock()
	stCur = s
	stMu.Unlock()
	return s
}

func TestStSessionRestartsThenStops(t *testing.T) {
	n := stSetupFake(t, func(n int, ring *stRing) *stFake {
		ring.Write([]byte("Error writing trailer: Broken pipe"))
		f := &stFake{done: make(chan struct{}), kill: make(chan struct{}), err: errors.New("exit 1")}
		close(f.done)
		return f
	})
	s := stNewFake(stNewPlan(stCaps{Cap: "gdigrab", Enc: "libx264"}), 0)
	s.run()
	if *n != 4 || !strings.HasPrefix(s.reason, stMsgNet) || !strings.Contains(s.reason, "ffmpeg said: ") {
		t.Fatalf("spawns %d reason %q", *n, s.reason)
	}
	if stCur != nil {
		t.Fatal("session must unregister")
	}
}

func TestStSessionStopAndTimer(t *testing.T) {
	block := func(int, *stRing) *stFake { return &stFake{done: make(chan struct{}), kill: make(chan struct{})} }
	stSetupFake(t, block)
	s := stNewFake(stNewPlan(stCaps{Cap: "gdigrab", Enc: "libx264"}), 0)
	go func() { time.Sleep(20 * time.Millisecond); s.stop("by button") }()
	s.run()
	if s.reason != "by button" {
		t.Fatalf("reason %q", s.reason)
	}
	s = stNewFake(stNewPlan(stCaps{Cap: "gdigrab", Enc: "libx264"}), 3*time.Hour)
	s.run()
	if s.reason != "the timer expired" {
		t.Fatalf("timer: %q", s.reason)
	}
	stStopAll("x")
}

func TestStStopDuringProbeCancels(t *testing.T) {
	if !stBegin("probe") {
		t.Fatal("busy")
	}
	defer stEnd()
	stStopAll("lock")
	stMu.Lock()
	c := stCancel
	stMu.Unlock()
	if !c {
		t.Fatal("a stop during the probe must cancel the start")
	}
	stEnd()
	if !stBegin("probe") || stCancel {
		t.Fatal("a new start must clear the cancel flag")
	}
}

func TestStRingProgress(t *testing.T) {
	r := &stRing{}
	r.Write([]byte("frame=12\nfps=15\nbitr"))
	r.Write([]byte("ate=980.5kbits/s\nprogress=continue\n[flv] Failed to update header\n"))
	fr, kb, at := r.counters()
	if fr != 12 || kb != "980.5" || at.IsZero() {
		t.Fatal(fr, kb, at)
	}
	if got := r.take(); got != "[flv] Failed to update header\n" {
		t.Fatalf("%q", got)
	}
}

func TestStProbeCapture(t *testing.T) {
	mk := func(frame string, help string) stRunFn {
		return func(path string, args []string, to time.Duration) (string, error) {
			switch {
			case has(args, "-f", "rawvideo"):
				return frame, nil
			case has(args, "-h", "demuxer=gdigrab"):
				return help, nil
			}
			return "", nil
		}
	}
	lit := strings.Repeat("\x05", 140) + "\x80\x80\x80\x80"
	if c := stProbe("ff", mk(lit, "use_captureblt <boolean>")); c.Cap != "ddagrab" || !c.NoBlt {
		t.Fatalf("lit: %+v", c)
	}
	if c := stProbe("ff", mk(strings.Repeat("\x00", 144), "")); c.Cap != "gdigrab" || c.NoBlt {
		t.Fatalf("black: %+v", c)
	}
	a := stArgs(stArgsIn{Enc: "libx264", Cap: "gdigrab", NoBlt: true, Preset: stPresets[0], Mon: scrMon{W: 1280, H: 720}, URL: "rtmps://h/s/", Key: "k"})
	if !has(a, "-use_captureblt", "0") {
		t.Fatal(a)
	}
}

func TestFfVerBefore91(t *testing.T) {
	for v, want := range map[string]bool{"8.1.1": true, "9.0.2-essentials_build-www.gyan.dev": true, "7.1": true,
		"9.1-essentials_build-www.gyan.dev": false, "9.2": false, "10.0": false, "N-118000-gabc": false, "?": false} {
		if got := ffVerBefore91(v); got != want {
			t.Errorf("%q: %v", v, got)
		}
	}
}

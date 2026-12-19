package main

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestStMaskUTF8(t *testing.T) {
	for _, k := range []string{"aдbef", "ключ-абвг", "ключxабв", "abcдef"} {
		if m := stMask(k); !utf8.ValidString(m) {
			t.Errorf("stMask(%q) = %q invalid UTF-8", k, m)
		}
	}
}

func TestStHostCreds(t *testing.T) {
	if h := stHost("rtmp://user:secret@host.example/app"); strings.Contains(h, "secret") {
		t.Errorf("stHost leaks userinfo: %q", h)
	}
}

func TestStJoin(t *testing.T) {
	for _, c := range [][3]string{{"rtmp://h/app", "k", "rtmp://h/app/k"}, {"rtmp://h/app//", "/k", "rtmp://h/app/k"}, {"rtmp://h", "live/k", "rtmp://h/live/k"}, {"rtmp://h/app/", "k?x=1&y=2", "rtmp://h/app/k?x=1&y=2"}} {
		if g := stJoinURL(c[0], c[1]); g != c[2] {
			t.Errorf("%v -> %s", c, g)
		}
	}
	if stValidURL("rtmp://") || stValidURL("rtmp:///x") || stValidURL("RTMP://a.b/x") == false {
		t.Error("valid url")
	}
}

func TestStClassifyDTS(t *testing.T) {
	s := "[flv @ 0x1] Application provided invalid, non monotonically increasing dts to muxer in stream 1: 4013 >= 4013\n[rtmp @ 0x2] Connection reset by peer\nError writing trailer"
	if k := stClassify(s); k != stkNet {
		t.Errorf("network drop classified as %d (want stkNet=%d): key error would stop the stream for good", k, stkNet)
	}
	s2 := "[h264 @ 0x] some option not supported, ignored\n[rtmp @ 0x] Server error: Unauthorized"
	if k := stClassify(s2); k != stkKey {
		t.Errorf("key error classified as %d (enc wins first)", k)
	}
}

func TestStFit(t *testing.T) {
	for _, c := range [][4]int{{0, 0, 1280, 720}, {-1, 5, 1280, 720}, {1, 1, 1280, 720}, {5000, 1, 1280, 720}, {1, 5000, 1280, 720}, {3, 3, 2, 2}, {1921, 1081, 1920, 1080}, {7680, 4320, 1920, 1080}} {
		w, h := stFit(c[0], c[1], c[2], c[3])
		if w < 2 || h < 2 || w%2 != 0 || h%2 != 0 {
			t.Errorf("%v -> %d %d", c, w, h)
		}
	}
	a := stArgs(stArgsIn{Enc: "libx264", Cap: "gdigrab", Preset: stPresets[1], URL: "rtmp://h/a", Key: "kkkk"})
	t.Log(strings.Join(a, " "))
	for i, x := range a {
		if x == "-video_size" && a[i+1] == "0x0" {
			t.Errorf("gdigrab -video_size 0x0 for empty monitor")
		}
	}
}

func TestStRestartChain(t *testing.T) {
	p := stNewPlan(stCaps{Cap: "ddagrab", Enc: "h264_nvenc"})
	n := 0
	for i := 0; i < 50; i++ {
		d := p.onExit(time.Second, "Connection refused")
		n++
		if !d.Restart {
			break
		}
	}
	t.Log("net failures before stop:", n, p.restarts)
	p = stNewPlan(stCaps{Cap: "gdigrab", Enc: "libx264"})
	for i := 0; i < 20; i++ {
		if d := p.onExit(61*time.Second, "Connection reset"); !d.Restart || d.Wait != stBackoff[0] {
			t.Fatal(i, d)
		}
	}
	p = stNewPlan(stCaps{Cap: "ddagrab", Enc: "h264_nvenc"})
	if d := p.onExit(time.Second, "Unauthorized"); d.Restart {
		t.Error("key error must stop")
	}
}

func TestBnImport(t *testing.T) {
	data := `{"Sources":[{"Packages":[{"PackageIdentifier":"Google.Chrome"},{"PackageIdentifier":"google.chrome"},{"PackageIdentifier":"-evil"},{"PackageIdentifier":"a b"},{"PackageIdentifier":""},{"PackageIdentifier":"Мой.Пакет"},{"PackageIdentifier":"9NBLGGH4NNS1"}]},{"Packages":null},{}]}`
	apps, err := bnParseImport([]byte("\xef\xbb\xbf" + data))
	if err != nil || len(apps) != 2 {
		t.Fatalf("%v %+v", err, apps)
	}
	for _, d := range []string{`{"Sources":[]}`, `{"Sources":[{"Packages":[]}]}`, `{}`, `[]`, `null`, `{"Sources":null}`, `{"Sources":[{"Packages":[{"PackageIdentifier":5}]}]}`} {
		_, err := bnParseImport([]byte(d))
		t.Logf("%s -> %v", d, err)
	}
	b := bnBundle{Name: "x", Apps: apps}
	back, err := bnParseImport(bnExport(b))
	if err != nil || len(back) != len(apps) {
		t.Fatal(err, back)
	}
}

func TestWuLines(t *testing.T) {
	for _, l := range []string{
		`{"k":"u","id":"A","t":"x","sz":1.5e9}`,
		`{"k":"u","id":"A","t":"x","sz":"12345"}`,
		`{"k":"u","id":"A","t":"x","sz":1288490188.0}`,
		`{"k":"u","id":"A","t":"x","kb":12345}`,
		`{"k":"u","id":"A","t":null}`,
		`{"k":"res","id":"A","rc":2,"hr":-2147024891}`,
		`{"k":"res","id":"A","rc":"2"}`,
		`{"k":"u"}`,
	} {
		e, ok := wuParseLine(l)
		t.Logf("%-70s ok=%v %+v", l, ok, e)
	}
	for _, hr := range []string{"", "0", "-2147024891", "0x80070005", "80070005", "2147942405", "garbage", "0x1", "-1"} {
		t.Logf("hr %q -> %q", hr, wuErrText(hr, "m"))
	}
}

func TestWuToggleAfterRefresh(t *testing.T) {
	fake(t)
	wu.mu.Lock()
	wu.res, wu.haveRes = []wuUpd{{ID: "11111111-1111-1111-1111-111111111111", Title: "A", Sel: true}, {ID: "22222222-2222-2222-2222-222222222222", Title: "B", Sel: true}}, true
	wu.mu.Unlock()
	wuDropInstalled("11111111-1111-1111-1111-111111111111")
	wuButton(1, "t:0")
	wu.mu.Lock()
	sel := wu.res[0].Sel
	wu.mu.Unlock()
	if !sel {
		t.Error("stale button t:0 toggled B (was meant for A): index shift, no generation check")
	}
}

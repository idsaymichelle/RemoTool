package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"image"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	liveMaxW     = 1280
	liveQuality  = 65
	liveIdle     = 10 * time.Minute
	liveDefault  = 5 * time.Second
	liveMaxLevel = 5
	liveMaxIntvl = 60 * time.Second
)

var liveClient = &http.Client{Timeout: 30 * time.Second}

func liveFit(w, h, maxW int) (int, int) {
	if w <= maxW {
		return w, h
	}
	return maxW, max(1, h*maxW/w)
}

func liveRetryWait(retryAfter int) time.Duration {
	return time.Duration(max(retryAfter, 1)) * time.Second
}

func liveGrab(mon int) (*image.RGBA, error) {
	ox, oy, w, h := scrArea(mon)
	dw, dh := liveFit(w, h, liveMaxW)
	return scrGrabArea(ox, oy, w, h, dw, dh, true)
}

func liveBackoff(base time.Duration, level int) time.Duration {
	level = max(0, min(level, liveMaxLevel))
	return min(base<<level, max(liveMaxIntvl, base))
}

func liveResample(src *image.RGBA, r image.Rectangle, dw, dh int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	r = r.Intersect(src.Bounds())
	if r.Empty() || dw <= 0 || dh <= 0 {
		return dst
	}
	cw, ch := r.Dx(), r.Dy()
	for y := 0; y < dh; y++ {
		y0 := r.Min.Y + y*ch/dh
		y1 := max(r.Min.Y+(y+1)*ch/dh, y0+1)
		for x := 0; x < dw; x++ {
			x0 := r.Min.X + x*cw/dw
			x1 := max(r.Min.X+(x+1)*cw/dw, x0+1)
			var sr, sg, sb, n int
			for yy := y0; yy < y1; yy++ {
				o := src.PixOffset(x0, yy)
				for xx := x0; xx < x1; xx++ {
					sr, sg, sb, n = sr+int(src.Pix[o]), sg+int(src.Pix[o+1]), sb+int(src.Pix[o+2]), n+1
					o += 4
				}
			}
			d := dst.PixOffset(x, y)
			dst.Pix[d], dst.Pix[d+1], dst.Pix[d+2], dst.Pix[d+3] = uint8(sr/n), uint8(sg/n), uint8(sb/n), 255
		}
	}
	return dst
}

func liveHash(src *image.RGBA, r image.Rectangle) uint64 {
	s := liveResample(src, r, 32, 18)
	for i := range s.Pix {
		s.Pix[i] >>= 4
	}
	h := fnv.New64a()
	h.Write(s.Pix)
	return h.Sum64()
}

func liveKeyboard(interval time.Duration, mon, nMon int) kbRows {
	var rows kbRows
	var iv []map[string]string
	for _, s := range []int{3, 5, 10} {
		t := fmt.Sprintf("%d s", s)
		if time.Duration(s)*time.Second == interval {
			t = "✓ " + t
		}
		iv = append(iv, btn(t, fmt.Sprintf("lv:t:%d", s)))
	}
	rows = append(rows, iv)
	var last []map[string]string
	if nMon > 1 {
		last = append(last, btn("🖥 "+scrMonName(mon, nMon), "lv:d"))
	}
	return append(rows, append(last, btn("🔄", "lv:r"), btn("⏹ Stop", "lv:s")))
}

func liveCaption(frame, checked time.Time, interval time.Duration, idleLeft time.Duration) string {
	mins := max(1, int((idleLeft+time.Minute-1)/time.Minute))
	head := "🖼 Picture from " + frame.Format("15:04:05")
	if checked.Sub(frame) >= time.Second {
		head = "🖼 Screen unchanged since " + frame.Format("15:04:05") + "\nChecked at " + checked.Format("15:04:05")
	}
	return fmt.Sprintf("%s\nA new one every %d s.\nStops by itself in %d min without taps.", head, int(interval.Seconds()), mins)
}

type liveSess struct {
	chat, msg int64
	interval  time.Duration
	level, ok int
	mon       int
	press     time.Time
	hash      uint64
	hashSet   bool
	force     bool
	settle    bool
	stopped   bool
	reason    string
	frameAt   time.Time
	wake      chan struct{}
	done      chan struct{}
}

var (
	lvMu  sync.Mutex
	lvCur *liveSess
)

func (s *liveSess) kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *liveSess) stop(reason string) {
	lvMu.Lock()
	defer lvMu.Unlock()
	if s.stopped {
		return
	}
	s.stopped, s.reason = true, reason
	close(s.done)
	if lvCur == s {
		lvCur = nil
	}
}

func (s *liveSess) render(force bool) (data []byte, caption, kb string, hash uint64, err error) {
	lvMu.Lock()
	mon, base := s.mon, s.interval
	lvMu.Unlock()
	img, err := liveGrab(mon)
	if err != nil {
		return
	}
	hash = liveHash(img, img.Bounds())
	lvMu.Lock()
	force = force || s.force
	s.force = false
	changed := !s.hashSet || s.hash != hash
	idle := liveIdle - time.Since(s.press)
	iv := liveBackoff(base, s.level)
	now := time.Now()
	if changed || force || s.frameAt.IsZero() {
		s.frameAt = now
	}
	frameAt := s.frameAt
	lvMu.Unlock()
	k, _ := json.Marshal(map[string]any{"inline_keyboard": liveKeyboard(base, mon, len(scrMonitors()))})
	caption, kb = liveCaption(frameAt, now, iv, idle), string(k)
	var b bytes.Buffer
	if err = jpeg.Encode(&b, img, &jpeg.Options{Quality: liveQuality}); err != nil {
		return
	}
	return b.Bytes(), caption, kb, hash, nil
}

func liveUpload(ctx context.Context, method string, f map[string]string, field string, data []byte) apiResp {
	return liveUploadName(ctx, method, f, field, "screen.jpg", data)
}

func liveUploadName(ctx context.Context, method string, f map[string]string, field, name string, data []byte) apiResp {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k, v := range f {
		w.WriteField(k, v)
	}
	p, _ := w.CreateFormFile(field, name)
	p.Write(data)
	w.Close()
	req, err := http.NewRequestWithContext(ctx, "POST", api+"/"+method, &b)
	if err != nil {
		return apiResp{Description: scrub(err.Error())}
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := liveClient.Do(req)
	if err != nil {
		return apiResp{Description: scrub(err.Error())}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var r apiResp
	json.Unmarshal(body, &r)
	return r
}

func (s *liveSess) tick() {
	data, cap, kb, hash, err := s.render(false)
	if err != nil {
		lvMu.Lock()
		s.ok = -1000
		lvMu.Unlock()
		return
	}
	media, _ := json.Marshal(map[string]string{"type": "photo", "media": "attach://f", "caption": cap})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-s.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	r := liveUpload(ctx, "editMessageMedia", map[string]string{
		"chat_id": i64(s.chat), "message_id": i64(s.msg), "media": string(media), "reply_markup": kb,
	}, "f", data)
	lvMu.Lock()
	defer lvMu.Unlock()
	switch {
	case r.OK || strings.Contains(r.Description, "not modified"):
		s.hash, s.hashSet = hash, true
		if s.ok++; s.ok >= 10 && s.level > 0 {
			s.level, s.ok = s.level-1, 0
		}
	case r.ErrorCode == 429:
		s.level = min(s.level+1, liveMaxLevel)
		s.ok = 0
		d := liveRetryWait(r.Parameters.RetryAfter)
		lvMu.Unlock()
		select {
		case <-s.done:
		case <-time.After(d):
		}
		lvMu.Lock()
	case strings.Contains(r.Description, "not found") || strings.Contains(r.Description, "can't be edited") || r.ErrorCode == 403:
		lvMu.Unlock()
		s.stop("message unavailable")
		lvMu.Lock()
	default:
		s.ok = -1000
	}
}

func (s *liveSess) run() {
	fails := 0
	last := time.Now()
	for {
		lvMu.Lock()
		d := liveBackoff(s.interval, s.level)
		lvMu.Unlock()
		select {
		case <-s.done:
			s.finish()
			return
		case <-s.wake:
		case <-time.After(max(d-time.Since(last), 500*time.Millisecond)):
		}
		last = time.Now()
		lvMu.Lock()
		idle := time.Since(s.press) > liveIdle
		settle := s.settle
		s.settle = false
		lvMu.Unlock()
		if idle {
			s.stop("10 min without taps")
			continue
		}
		if settle {
			select {
			case <-s.done:
				continue
			case <-time.After(500 * time.Millisecond):
			}
		}
		safeGo2(s.tick)
		lvMu.Lock()
		if s.ok == -1000 {
			s.ok = 0
			if fails++; fails >= 5 {
				lvMu.Unlock()
				s.stop("cannot update the frame")
				continue
			}
		} else {
			fails = 0
		}
		lvMu.Unlock()
	}
}

func safeGo2(f func()) {
	done := make(chan struct{})
	safeGo(func() { defer close(done); f() })
	<-done
}

func liveRedraw(chatID int64) {
	safeGo(func() {
		handMu.Lock()
		defer handMu.Unlock()
		if panelChat == chatID && (panelScreen == "lv" || panelScreen == "lv:pic") {
			panelHash = 0
			showPanel(chatID, panelScreen)
		}
	})
}

func (s *liveSess) finish() {
	defer liveRedraw(s.chat)
	why := s.reason
	if why == "" {
		why = "stopped"
	}
	p := map[string]string{
		"chat_id": i64(s.chat), "message_id": i64(s.msg),
		"caption": "⏹ Live screen stopped: " + why, "reply_markup": `{"inline_keyboard":[]}`,
	}
	enqueue(&outQ, "editMessageCaption", p, false)
}

func startLive(chatID int64, preempt bool) {
	s := &liveSess{chat: chatID, interval: liveDefault, press: time.Now(),
		wake: make(chan struct{}, 1), done: make(chan struct{})}
	data, cap, kb, hash, err := s.render(true)
	if err != nil {
		post(chatID, "❌ Could not capture the screen: "+esc(err.Error()), "")
		return
	}
	r := liveUpload(context.Background(), "sendPhoto", map[string]string{"chat_id": i64(chatID), "caption": cap, "reply_markup": kb}, "photo", data)
	if !r.OK {
		post(chatID, "❌ Telegram did not accept the frame: "+esc(r.Description), "")
		return
	}
	s.msg, s.hash, s.hashSet = msgIDOf(r), hash, true
	noteTop(chatID, s.msg)
	panelFollow(chatID)
	lvMu.Lock()
	old := lvCur
	if old != nil && old.chat != chatID && !old.stopped && !preempt {
		lvMu.Unlock()
		s.stop("another user is already watching the screen")
		s.finish()
		return
	}
	lvCur = s
	lvMu.Unlock()
	if old != nil {
		old.stop("a new live view started")
	}
	liveRedraw(chatID)
	safeGo(s.run)
}

func screenAfterAction(chatID int64) {
	lvMu.Lock()
	defer lvMu.Unlock()
	if s := lvCur; s != nil && s.chat == chatID && !s.stopped {
		s.force, s.settle = true, true
		s.press = time.Now()
		s.kick()
	}
}

func liveButton(chatID int64, rest string) string {
	if rest == "go" {
		preempt := actor == 0 || roleOf(actor) == roleOwner
		lvMu.Lock()
		busy := lvCur != nil && lvCur.chat != chatID && !lvCur.stopped
		lvMu.Unlock()
		if busy && !preempt {
			return "Another user is watching the screen now — wait until they stop the live view"
		}
		safeGo(func() { startLive(chatID, preempt) })
		return "Starting…"
	}
	lvMu.Lock()
	s := lvCur
	if s == nil || s.chat != chatID || s.stopped {
		lvMu.Unlock()
		return "The live view is not running. Start it again"
	}
	s.press = time.Now()
	kind, arg, _ := strings.Cut(rest, ":")
	toastText := ""
	switch kind {
	case "s":
		lvMu.Unlock()
		s.stop("the Stop button")
		return "Stopped"
	case "t":
		if n, _ := strconv.Atoi(arg); n == 3 || n == 5 || n == 10 {
			s.interval, s.level, s.force = time.Duration(n)*time.Second, 0, true
			toastText = fmt.Sprintf("Every %d s", n)
		}
	case "d":
		s.mon, s.force = scrNext(s.mon, len(scrMonitors())), true
		toastText = "Screen: " + scrMonName(s.mon, len(scrMonitors()))
	case "r":
		s.force = true
	}
	s.kick()
	lvMu.Unlock()
	return toastText
}

func init() {
	extScreens["lv"] = liveScreen
	extButtons["lv"] = liveButton
}

func liveScreen(arg string) (string, kbRows) {
	switch {
	case strings.HasPrefix(arg, "rec"):
		return lrScreen()
	case arg == "pic":
		return livePicScreen()
	}
	t := "📺 <b>Live screen</b>\n\nWatch the PC screen from your phone, three ways.\n\n" +
		"<b>🖼 Live picture</b>\nA picture of the screen in this chat, replaced every 3, 5 or 10 seconds.\n\n" +
		"<b>📹 Record</b>\nA video of the screen with sound, sent here when it ends.\n\n" +
		"<b>📡 Channel</b>\nLive video with sound in your private Telegram channel."
	return t, kbRows{{btn("🖼 Live picture", "p:lv:pic")}, {btn("📹 Record", "p:lv:rec"), btn("📡 Channel", "p:st")}, nav("lv")}
}

func livePicScreen() (string, kbRows) {
	t := "🖼 <b>Live picture</b>\n\nA picture of the PC screen in this chat, replaced every 3, 5 or 10 seconds, even when nothing changed.\n\n" +
		"<b>How</b>\n1. Tap ▶ Start: the picture arrives in the chat.\n2. Under it: how often (3, 5 or 10 s), 🔄 to update now, ⏹ Stop.\n3. To control the PC, use ⌨️ Input and 🖱 Mouse while you watch.\n\n" +
		"<i>It stops by itself after 10 minutes without taps.</i>"
	if runtime.GOOS != "windows" {
		t += "\n\n⚠️ A screenshot may fail here: this is not Windows."
	}
	lvMu.Lock()
	on := lvCur != nil && !lvCur.stopped && lvCur.chat == panelChat
	lvMu.Unlock()
	if on {
		return t + "\n\n🔴 <b>Running</b>: the live picture is just above.", kbRows{{btnStyle("⏹ Stop", "lv:s", "danger")}, nav("lv:pic")}
	}
	return t, kbRows{{btnStyle("▶ Start", "lv:go", "success")}, nav("lv:pic")}
}

func liveStopChat(chatID int64) {
	lvMu.Lock()
	s := lvCur
	lvMu.Unlock()
	if s != nil && s.chat == chatID {
		s.stop("access revoked")
	}
}

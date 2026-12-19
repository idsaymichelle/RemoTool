package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

func init() { extButtons["lr"] = lrButton }

type lrOpts struct {
	Secs, Preset, Mon int
	Mute, Mic         bool
}

var lrLengths = []int{10, 30, 60, 300, 600}

func lrLoad() lrOpts {
	o := lrOpts{Secs: 30, Mon: 1}
	stateGet("live.rec", &o)
	if o.Preset < 0 || o.Preset >= len(stPresets) {
		o.Preset = 0
	}
	o.Mon = min(max(o.Mon, 1), max(len(scrMonitors()), 1))
	if o.Secs <= 0 {
		o.Secs = 30
	}
	return o
}

func lrLen(s int) string {
	if s < 60 {
		return fmt.Sprintf("%d s", s)
	}
	return fmt.Sprintf("%d min", s/60)
}

var (
	lrMu     sync.Mutex
	lrStop   context.CancelFunc
	lrStart  time.Time
	lrSecs   int
	lrChat   int64
	lrSaving bool
	lrDrop   bool
)

func lrStopChat(chat int64) {
	lrMu.Lock()
	defer lrMu.Unlock()
	if lrStop != nil && (chat == 0 || lrChat == chat) {
		lrDrop = true
		lrStop()
	}
}

func recSend(chatID int64, method, field, path, caption string) {
	fi, err := os.Stat(path)
	if err == nil && fi.Size() > 49<<20 {
		if sendFile("sendDocument", "document", chatID, path, caption) == nil {
			os.Remove(path)
		}
		return
	}
	sendFile(method, field, chatID, path, caption)
	os.Remove(path)
}

func lrScreen() (string, kbRows) {
	t := "📹 <b>Screen recording</b>\n\nA video of the screen, sent to this chat when it ends.\n\n"
	if r := roleOf(panelActor()); r != roleOwner && r != roleOperator {
		return t + "Only the owner or an operator can record.", kbRows{nav("lv:rec")}
	}
	if ft := ffInstallText(); ft != "" {
		rows := kbRows{}
		if r := ffInstallRow(); r != nil {
			rows = append(rows, r)
		}
		return t + ft, append(rows, nav("lv:rec"))
	}
	lrMu.Lock()
	on, at, secs, saving := lrStop != nil, lrStart, lrSecs, lrSaving
	lrMu.Unlock()
	if saving {
		return t + "⏳ <b>Saving and sending the recording…</b>\n\n<i>It arrives in this chat as a video.</i>", kbRows{nav("lv:rec")}
	}
	if on && at.IsZero() {
		return t + "⏳ <b>Starting the recording…</b>", kbRows{{btnStyle("⏹ Stop", "lr:x", "danger")}, nav("lv:rec")}
	}
	if on {
		left := max(time.Duration(secs)*time.Second-time.Since(at), 0)
		return t + fmt.Sprintf("🔴 <b>Recording</b> since %s, %s left.\n\n<i>\"⏹ Stop and send\" ends it early and sends what is recorded.</i>", at.Format("15:04:05"), lrLen(int(left.Seconds()))),
			kbRows{{btnStyle("⏹ Stop and send", "lr:x", "danger")}, nav("lv:rec")}
	}
	o := lrLoad()
	p := stPresets[o.Preset]
	onoff := map[bool]string{true: "on", false: "off"}
	t += "<pre>" + esc(fmt.Sprintf("length   %s\nquality  %s %dp %d fps\nPC sound %s\nmic      %s\nscreen   %d", lrLen(o.Secs), p.Name, p.H, p.FPS, onoff[!o.Mute], onoff[o.Mic], o.Mon)) + "</pre>\n" +
		"<b>Buttons</b>\n• ⏺ Record starts at once.\n• ⏱ length, 🎞 quality, 🖥 screen: tap to change.\n• 🔊 Sound: what the PC plays. 🎙 Mic: the microphone. Each says whether it is on.\n• 🎙 and 🔊 − / +: how loud each is.\n\n" +
		"<i>A recording too big for one message arrives as a file.</i>"
	return t, kbRows{
		{btnStyle("⏺ Record", "lr:go", "success")},
		{btn("⏱ "+lrLen(o.Secs), "lr:l"), btn("🎞 "+p.Name, "lr:q"), btn(fmt.Sprintf("🖥 Screen %d", o.Mon), "lr:m")},
		{sndBtn(o.Mute, "lr:snd"), micBtn(o.Mic, "lr:mic")},
		waGainRows(true, false)[0], waGainRows(false, true)[0],
		nav("lv:rec"),
	}
}

func lrButton(chatID int64, rest string) string {
	if r := roleOf(authUser); r != roleOwner && r != roleOperator {
		return roleDeniedText
	}
	o := lrLoad()
	switch rest {
	case "x":
		lrMu.Lock()
		if lrStop != nil {
			lrStop()
		}
		lrMu.Unlock()
		return "Stopping"
	case "go":
		ff := stFFPath()
		if ff == "" {
			return "ffmpeg is needed first"
		}
		ctx, cancel := context.WithCancel(context.Background())
		lrMu.Lock()
		if lrStop != nil || lrSaving {
			lrMu.Unlock()
			cancel()
			return "Wait until the current recording is sent"
		}
		lrStop, lrStart, lrSecs, lrChat, lrDrop = cancel, time.Time{}, o.Secs, chatID, false
		lrMu.Unlock()
		safeGo(func() { lrRun(ctx, cancel, chatID, ff, o) })
		showPanel(chatID, panelScreen)
		return "Recording"
	case "l":
		for i, s := range lrLengths {
			if s == o.Secs {
				o.Secs = lrLengths[(i+1)%len(lrLengths)]
				break
			}
		}
	case "q":
		o.Preset = (o.Preset + 1) % len(stPresets)
	case "m":
		if len(scrMonitors()) < 2 {
			return "Only one screen is connected to this PC"
		}
		o.Mon = o.Mon%len(scrMonitors()) + 1
	case "snd":
		o.Mute = !o.Mute
	case "mic":
		o.Mic = !o.Mic
	}
	statePut("live.rec", o)
	showPanel(chatID, panelScreen)
	return ""
}

func lrRun(ctx context.Context, cancel context.CancelFunc, chatID int64, ff string, o lrOpts) {
	defer func() {
		lrMu.Lock()
		lrStop, lrSaving = nil, false
		lrMu.Unlock()
		cancel()
		stRefresh(chatID)
	}()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				stRefresh(chatID)
			}
		}
	}()
	if ctx.Err() != nil {
		return
	}
	caps := stCapsCached(ff)
	if caps.Enc == "" {
		post(chatID, "❌ This ffmpeg cannot encode H.264: the recording was not made.", "")
		return
	}
	mons := scrMonitors()
	idx := min(o.Mon, max(len(mons), 1)) - 1
	var mon scrMon
	if idx < len(mons) {
		mon = mons[idx]
	}
	so := stOpts{Mute: o.Mute, Mic: o.Mic, stop: ctx}
	full := stArgs(stArgsIn{Enc: caps.Enc, Cap: caps.Cap, NoBlt: caps.NoBlt, Zero: false, Preset: stPresets[o.Preset], Mon: mon, MonIdx: idx, URL: "x", Key: "x", Sound: so.sound()})
	os.MkdirAll(filesDir, 0o700)
	mkv := filepath.Join(filesDir, "recording.mkv")
	out := filepath.Join(filesDir, "Screen "+time.Now().Format("2006-01-02 15-04")+".mp4")
	defer os.Remove(mkv)
	end := []string{"-t", strconv.Itoa(o.Secs)}
	if so.sound() {
		end = []string{"-shortest"}
	}
	args := append(append(append([]string(nil), full[:len(full)-5]...), end...), "-y", mkv)
	if ctx.Err() != nil {
		return
	}
	var log stRing
	p, err := stSpawn(ff, args, &log, so)
	if err != nil {
		post(chatID, "❌ The recording did not start: "+esc(err.Error()), "")
		return
	}
	lrMu.Lock()
	lrStart = time.Now()
	lrMu.Unlock()
	stRefresh(chatID)
	timer := time.AfterFunc(time.Duration(o.Secs)*time.Second, cancel)
	defer timer.Stop()
	if err := recWait(ctx, p, so.sound()); err != nil && ctx.Err() == nil {
		post(chatID, "❌ The recording stopped with an error:\n"+ffFail(ff, log.take()), "")
		return
	}
	took := time.Since(lrStartOf())
	lrMu.Lock()
	drop := lrDrop
	lrSaving = true
	lrMu.Unlock()
	if drop {
		return
	}
	stRefresh(chatID)
	if msg, err := stExec(ff, []string{"-hide_banner", "-loglevel", "error", "-i", mkv, "-c", "copy", "-movflags", "+faststart", "-y", out}, 2*time.Minute); err != nil {
		post(chatID, "❌ The recording could not be saved:\n<pre>"+esc(stErrTail(msg, ""))+"</pre>", "")
		os.Remove(out)
		return
	}
	recSend(chatID, "sendVideo", "video", out, "📹 Screen recording, "+lrLen(int(took.Seconds()))+" ("+esc(pcSelfName())+")")
}

func recWait(ctx context.Context, p stProc, sound bool) error {
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	if sound {
		select {
		case <-done:
			return nil
		case <-time.After(15 * time.Second):
		}
	}
	p.Kill()
	<-done
	return nil
}

func lrStartOf() time.Time {
	lrMu.Lock()
	defer lrMu.Unlock()
	return lrStart
}

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

func init() {
	extScreens["cam"] = camScreen
	extButtons["cm"] = camButton
}

func camParseDevices(out string) (video, audio []string) {
	for _, ln := range strings.Split(out, "\n") {
		if strings.Contains(ln, "Alternative name") {
			continue
		}
		a := strings.Index(ln, `"`)
		if a < 0 {
			continue
		}
		b := strings.Index(ln[a+1:], `"`)
		if b < 0 {
			continue
		}
		name := ln[a+1 : a+1+b]
		kinds := ln[a+1+b:]
		if strings.Contains(kinds, "video") {
			video = append(video, name)
		}
		if strings.Contains(kinds, "audio") {
			audio = append(audio, name)
		}
	}
	return
}

var camDev struct {
	sync.Mutex
	video, audio []string
	at           time.Time
	busy         bool
}

func camDevices(ff string) (video, audio []string, known bool) {
	camDev.Lock()
	defer camDev.Unlock()
	if time.Since(camDev.at) > time.Minute && !camDev.busy && ff != "" {
		camDev.busy = true
		safeGo(func() {
			out, _ := stExec(ff, []string{"-hide_banner", "-list_devices", "true", "-f", "dshow", "-i", "dummy"}, 15*time.Second)
			v, a := camParseDevices(out)
			camDev.Lock()
			changed := !camDev.at.IsZero() && (strings.Join(v, "|") != strings.Join(camDev.video, "|") || strings.Join(a, "|") != strings.Join(camDev.audio, "|"))
			first := camDev.at.IsZero()
			camDev.video, camDev.audio, camDev.at, camDev.busy = v, a, time.Now(), false
			camDev.Unlock()
			if first || changed {
				handMu.Lock()
				if panelChat != 0 && strings.HasPrefix(panelScreen, "cam") {
					panelHash = 0
					showPanel(panelChat, panelScreen)
				}
				handMu.Unlock()
			}
		})
	}
	return camDev.video, camDev.audio, !camDev.at.IsZero()
}

type camOpts struct {
	Cam, Clip, H, Rec, Kbps int
	Silent, ChSilent        bool
}

var (
	camClipLens = []int{5, 10, 30, 60, 300}
	camMicLens  = []int{10, 30, 60, 300, 600, 1800}
	camHeights  = []int{480, 720, 1080}
)

func camLoadOpts() camOpts {
	o := camOpts{Clip: 10, H: 720, Rec: 30}
	stateGet("cam.opts", &o)
	if o.Clip <= 0 {
		o.Clip = 10
	}
	if o.H != 480 && o.H != 720 && o.H != 1080 {
		o.H = 720
	}
	if o.Rec <= 0 {
		o.Rec = 30
	}
	if o.Kbps != 32 && o.Kbps != 64 && o.Kbps != 128 {
		o.Kbps = 64
	}
	return o
}

func camPick(list []string, i int) string {
	if len(list) == 0 {
		return ""
	}
	return list[min(max(i, 0), len(list)-1)]
}

var camRec struct {
	sync.Mutex
	stop context.CancelFunc
	drop bool
	chat int64
	what string
	at   time.Time
	secs int
}

func camStopChat(chat int64) {
	camRec.Lock()
	defer camRec.Unlock()
	if camRec.stop != nil && (chat == 0 || camRec.chat == chat) {
		camRec.drop = true
		camRec.stop()
	}
}

func camStreaming() bool {
	stMu.Lock()
	defer stMu.Unlock()
	return stCur != nil && stCur.cam != ""
}

func camBusy() (what string, at time.Time, secs int) {
	camRec.Lock()
	defer camRec.Unlock()
	if camRec.stop == nil {
		return "", time.Time{}, 0
	}
	return camRec.what, camRec.at, camRec.secs
}

var camMicKbps = []int{32, 64, 128}

func camScreen(arg string) (string, kbRows) {
	switch arg {
	case "s":
		return stScreenFor("cam")
	case "sm":
		return stScreenFor("mic")
	case "":
		t := "🎥 <b>Cam &amp; mic</b>\n\nLook and listen through the PC's webcam and microphone.\n\n" +
			"<b>📷 Camera</b>\nA photo, a video clip with sound, or the camera live in your channel.\n\n" +
			"<b>🎙 Microphone</b>\nA sound recording sent as a voice message, or the microphone live in your channel.\n\n" +
			"<i>The camera light is on while the camera records.</i>"
		return t, kbRows{{btn("📷 Camera", "p:cam:c"), btn("🎙 Microphone", "p:cam:m")}, nav("cam")}
	}
	head := map[string]string{"c": "📷 <b>Camera</b>", "cl": "⏱ <b>Clip length</b>", "cs": "⚙️ <b>Camera settings</b>",
		"m": "🎙 <b>Microphone</b>", "ml": "⏱ <b>Recording length</b>", "ms": "⚙️ <b>Microphone settings</b>",
		"pc": "🎙 <b>Which microphone</b>", "pm": "🎙 <b>Which microphone</b>"}[arg] + "\n\n"
	parent := map[string]string{"cl": "cam:c", "cs": "cam:c", "ml": "cam:m", "ms": "cam:m", "pc": "cam:cs", "pm": "cam:ms"}[arg]
	back := func() []map[string]string {
		if parent != "" {
			return navUp(parent)
		}
		return nav("cam:" + arg)
	}
	if ft := ffInstallText(); ft != "" {
		rows := kbRows{}
		if r := ffInstallRow(); r != nil {
			rows = append(rows, r)
		}
		return head + ft, append(rows, back())
	}
	o := camLoadOpts()
	switch arg {
	case "pc", "pm":
		return camMicPick(head, back())
	case "m":
		return camMicScreen(head, o)
	case "ml":
		return head + "How long a recording lasts when you tap 🎙 Record.", append(camLenRows(camMicLens, o.Rec, "cm:mlen:"), back())
	case "ms":
		var q []map[string]string
		for _, k := range camMicKbps {
			q = append(q, btn(map[bool]string{true: "✓ ", false: ""}[k == o.Kbps]+map[int]string{32: "Small", 64: "Normal", 128: "High"}[k], "cm:kb:"+strconv.Itoa(k)))
		}
		t := head + "<b>Microphone</b>: " + esc(waMicName()) + "\n<b>Quality</b>: " + map[int]string{32: "small files", 64: "normal", 128: "high, bigger files"}[o.Kbps] + "\n\n" +
			"<b>Buttons</b>\n• 🎙 Choose: which microphone records (the Windows default is used unless you pick another).\n• Small, Normal, High: the sound quality.\n• 🎙 − / +: how loud the microphone is."
		return t, kbRows{{btn("🎙 Choose", "p:cam:pm")}, q, waGainRows(true, false)[0], back()}
	}
	video, _, known := camDevices(stFFPath())
	if !known {
		return head + "⏳ Looking for the camera… this screen updates by itself.", kbRows{back()}
	}
	cam := camPick(video, o.Cam)
	switch arg {
	case "cl":
		return head + "How long a clip records when you tap 🎬 Clip.", append(camLenRows(camClipLens, o.Clip, "cm:len:"), back())
	case "cs":
		var rows kbRows
		for i, v := range video {
			rows = append(rows, []map[string]string{btn(map[bool]string{true: "✅ ", false: "📷 "}[v == cam]+trunc(v, 26), "cm:sc:"+strconv.Itoa(i))})
		}
		var q []map[string]string
		for _, h := range camHeights {
			q = append(q, btn(map[bool]string{true: "✓ ", false: ""}[h == o.H]+strconv.Itoa(h)+"p", "cm:h:"+strconv.Itoa(h)))
		}
		rows = append(rows, q, []map[string]string{micBtn(!o.Silent, "cm:snd"), btn("🎙 Choose", "p:cam:pc")}, waGainRows(true, false)[0])
		t := head + "<b>Camera</b>: tap the one to use.\n<b>Quality</b>: the clip height; higher is sharper and bigger.\n<b>Sound</b>: clips record the microphone (" + esc(trunc(waMicName(), 30)) + ") unless you turn it off.\n<b>🎙 Choose</b>: which microphone."
		if len(video) == 0 {
			t += "\n\n⚠️ No camera was found. Plug one in and tap 🔄."
		}
		return t, append(rows, back())
	}
	t := head + "<b>Camera</b>: " + map[bool]string{true: esc(cam), false: "<i>not found</i>"}[cam != ""] + "\n" +
		fmt.Sprintf("<b>Clip</b>: %s, %dp, %s\n\n", lrLen(o.Clip), o.H, map[bool]string{true: "without sound", false: "with sound"}[o.Silent]) +
		"<b>Buttons</b>\n• 📸 Photo: one picture now.\n• 🎬 Clip: a video of the set length.\n• ⏱ Length and ⚙️ Settings: the camera, quality, sound and microphone.\n• 📡 Channel: the camera live in your Telegram channel."
	rows := kbRows{}
	if what, at, secs := camBusy(); what == "clip" {
		t += fmt.Sprintf("\n\n🔴 <b>Recording a clip</b> since %s (%s).", at.Format("15:04:05"), lrLen(secs))
		rows = append(rows, []map[string]string{btnStyle("⏹ Stop and send", "cm:x", "danger")})
	} else if camStreaming() {
		t += "\n\n📡 The camera is streaming to the channel: stop the stream to take a photo or a clip."
	} else if cam != "" {
		rows = append(rows, []map[string]string{btn("📸 Photo", "cm:ph"), btn("🎬 Clip", "cm:cl")})
	} else {
		t += "\n\n⚠️ No camera was found. Plug one in and tap 🔄."
	}
	return t, append(rows, []map[string]string{btn("⏱ "+lrLen(o.Clip), "p:cam:cl"), btn("⚙️ Settings", "p:cam:cs")}, []map[string]string{btn("📡 Channel", "p:cam:s")}, back())
}

func camLenRows(lens []int, cur int, data string) kbRows {
	var rows kbRows
	var row []map[string]string
	for _, n := range lens {
		row = append(row, btn(map[bool]string{true: "✓ ", false: ""}[n == cur]+lrLen(n), data+strconv.Itoa(n)))
		if len(row) == 3 {
			rows, row = append(rows, row), nil
		}
	}
	if row != nil {
		rows = append(rows, row)
	}
	return rows
}

func camMicScreen(head string, o camOpts) (string, kbRows) {
	t := head + "<b>Microphone</b>: " + esc(waMicName()) + "\n<b>Recording</b>: " + lrLen(o.Rec) + ", " + map[int]string{32: "small", 64: "normal", 128: "high"}[o.Kbps] + " quality\n\n" +
		"<b>Buttons</b>\n• 🎙 Record: records the set length and sends a voice message. \"⏹ Stop and send\" ends it early.\n• ⏱ Length and ⚙️ Settings: how long, which microphone, the quality.\n• 📡 Listen live: the microphone in your Telegram channel, as it happens."
	if what, at, secs := camBusy(); what == "voice" {
		return t + fmt.Sprintf("\n\n🔴 <b>Recording</b> since %s (%s).", at.Format("15:04:05"), lrLen(secs)),
			kbRows{{btnStyle("⏹ Stop and send", "cm:x", "danger")}, nav("cam:m")}
	}
	return t, kbRows{
		{btnStyle("🎙 Record", "cm:ls", "success")},
		{btn("⏱ "+lrLen(o.Rec), "p:cam:ml"), btn("⚙️ Settings", "p:cam:ms")},
		{btn("📡 Listen live", "p:cam:sm")},
		nav("cam:m"),
	}
}

func camMicPick(head string, back []map[string]string) (string, kbRows) {
	list, def := waMicList()
	cur := waMicID()
	t := head + "Tap the microphone to record with. \"Windows default\" follows the one chosen in Windows (Settings → Sound → Input)."
	rows := kbRows{{btn(map[bool]string{true: "✅ ", false: ""}[cur == ""]+"Windows default", "cm:mic:-")}}
	for i, d := range list {
		name := trunc(d.Name, 28)
		if d.ID == def {
			name += " (default)"
		}
		rows = append(rows, []map[string]string{btn(map[bool]string{true: "✅ ", false: "🎙 "}[d.ID == cur]+name, "cm:mic:"+strconv.Itoa(i))})
	}
	if len(list) == 0 {
		t += "\n\n⚠️ No microphone was found. Plug one in and tap 🔄."
	}
	return t, append(rows, back)
}

func camButton(chatID int64, rest string) string {
	if r := roleOf(authUser); r != roleOwner && r != roleOperator {
		return roleDeniedText
	}
	op, arg, _ := strings.Cut(rest, ":")
	if op == "x" {
		camRec.Lock()
		if camRec.stop != nil {
			camRec.stop()
		}
		camRec.Unlock()
		return "Stopping"
	}
	ff := stFFPath()
	if ff == "" {
		return "ffmpeg is needed first"
	}
	o := camLoadOpts()
	video, _, known := camDevices(ff)
	cam := camPick(video, o.Cam)
	save := func(toast string) string {
		statePut("cam.opts", o)
		showPanel(chatID, panelScreen)
		return toast
	}
	n, _ := strconv.Atoi(arg)
	switch op {
	case "sc":
		o.Cam = n
		return save("Camera chosen")
	case "h":
		o.H = n
		return save(arg + "p")
	case "snd":
		o.Silent = !o.Silent
		return save(map[bool]string{true: "Clips without sound", false: "Clips with sound"}[o.Silent])
	case "len":
		o.Clip = n
		return save("Clip: " + lrLen(n))
	case "mlen":
		o.Rec = n
		return save("Recording: " + lrLen(n))
	case "kb":
		o.Kbps = n
		return save("Quality saved")
	case "chsnd":
		o.ChSilent = !o.ChSilent
		return save(map[bool]string{true: "Without the microphone", false: "With the microphone"}[o.ChSilent])
	case "mic":
		list, _ := waMicList()
		id := ""
		if arg != "-" {
			if n < 0 || n >= len(list) {
				return "That microphone is gone: tap 🔄"
			}
			id = list[n].ID
		}
		statePut("audio.mic", id)
		showPanel(chatID, panelScreen)
		return "Microphone chosen"
	case "ph", "cl":
		if !known || cam == "" {
			return "No camera found"
		}
		if what, _, _ := camBusy(); what == "clip" || camStreaming() {
			return "The camera is busy"
		}
		if op == "ph" {
			safeGo(func() { camOnce(context.Background(), nil, chatID, ff, "photo", cam, o, 0) })
			return "Taking a photo…"
		}
		return camStartRec(chatID, ff, "clip", cam, o, o.Clip)
	case "ls":
		return camStartRec(chatID, ff, "voice", "", o, o.Rec)
	}
	return ""
}

func camStartRec(chatID int64, ff, what, cam string, o camOpts, secs int) string {
	if secs <= 0 || secs > 3600 {
		return "Unknown length"
	}
	ctx, cancel := context.WithCancel(context.Background())
	camRec.Lock()
	if camRec.stop != nil {
		camRec.Unlock()
		cancel()
		return "Another recording is running"
	}
	camRec.stop, camRec.chat, camRec.what, camRec.at, camRec.secs, camRec.drop = cancel, chatID, what, time.Now(), secs, false
	camRec.Unlock()
	safeGo(func() {
		defer func() {
			camRec.Lock()
			camRec.stop, camRec.drop = nil, false
			camRec.Unlock()
			cancel()
			stRefresh(chatID)
		}()
		camOnce(ctx, cancel, chatID, ff, what, cam, o, secs)
	})
	showPanel(chatID, panelScreen)
	return "Recording " + lrLen(secs)
}

func camOnce(ctx context.Context, cancel context.CancelFunc, chatID int64, ff, what, cam string, o camOpts, secs int) {
	if cancel == nil {
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	os.MkdirAll(filesDir, 0o700)
	base := filepath.Join(filesDir, "cam-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	var args []string
	var out, method, field string
	so := stOpts{Mute: true, Mic: false, stop: ctx}
	switch what {
	case "photo":
		out, method, field = base+".jpg", "sendPhoto", "photo"
		args = []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-f", "dshow", "-rtbufsize", "64M", "-i", "video=" + cam, "-frames:v", "1", "-q:v", "3", "-y", out}
	case "clip":
		out, method, field = base+".mkv", "sendVideo", "video"
		so.Mic = !o.Silent
		args = []string{"-hide_banner", "-loglevel", "error"}
		vmap := "0:v"
		if so.Mic {
			args, vmap = append(args, waArgs()...), "1:v"
		} else {
			args = append(args, "-nostdin")
		}
		args = append(append(append(args, "-f", "dshow"), ffInQueue("512")...), "-rtbufsize", "128M", "-i", "video="+cam, "-map", vmap)
		if so.Mic {
			args = append(args, "-map", "0:a", "-c:a", "aac", "-b:a", "96k", "-ac", "1")
		}
		if so.Mic {
			args = append(args, "-shortest")
		} else {
			args = append(args, "-t", strconv.Itoa(secs))
		}
		args = append(args, "-vf", "scale=-2:"+strconv.Itoa(o.H)+",format=yuv420p", "-r", "15",
			"-c:v", "libx264", "-preset", "superfast", "-crf", "26", "-y", out)
	default:
		out, method, field = base+".ogg", "sendVoice", "voice"
		so.Mic = true
		args = append(append([]string{"-hide_banner", "-loglevel", "error"}, waArgs()...), "-c:a", "libopus", "-b:a", strconv.Itoa(o.Kbps)+"k", "-ac", "1", "-y", out)
	}
	defer os.Remove(out)
	var log stRing
	p, err := stSpawn(ff, args, &log, so)
	if err == nil {
		if secs > 0 {
			camRec.Lock()
			camRec.at = time.Now()
			camRec.Unlock()
			t := time.AfterFunc(time.Duration(secs)*time.Second, cancel)
			defer t.Stop()
		}
		if err = recWait(ctx, p, so.sound()); ctx.Err() != nil && what != "photo" {
			err = nil
		}
	}
	camRec.Lock()
	drop := camRec.drop
	camRec.Unlock()
	if drop {
		return
	}
	if err != nil || !fileExists(out) {
		post(chatID, "❌ The "+map[string]string{"photo": "camera", "clip": "camera", "voice": "microphone"}[what]+
			" did not record. Is it used by another program?\n"+ffFail(ff, log.take()), "")
		return
	}
	if what == "clip" {
		mp4 := base + ".mp4"
		defer os.Remove(mp4)
		if msg, err := stExec(ff, []string{"-hide_banner", "-loglevel", "error", "-i", out, "-c", "copy", "-movflags", "+faststart", "-y", mp4}, 2*time.Minute); err != nil {
			post(chatID, "❌ The clip could not be saved:\n<pre>"+esc(stErrTail(msg, ""))+"</pre>", "")
			return
		}
		out = mp4
	}
	if what == "photo" {
		sendFile(method, field, chatID, out, "")
		return
	}
	keep := out + ".send" + filepath.Ext(out)
	if os.Rename(out, keep) == nil {
		recSend(chatID, method, field, keep, "")
	}
}

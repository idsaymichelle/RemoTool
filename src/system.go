package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

func sysPS(filter string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%7s %9s  name\n", "PID", "RAM")
	shown := 0
	for _, p := range listProcs() {
		if filter != "" && !strings.Contains(strings.ToLower(p.Name), strings.ToLower(filter)) {
			continue
		}
		fmt.Fprintf(&b, "%7d %9s  %s\n", p.PID, human(float64(p.MemBytes)), p.Name)
		if shown++; shown >= 25 {
			break
		}
	}
	if shown == 0 {
		return "nothing found"
	}
	return b.String()
}

func topCPUText(n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%7s %6s  name\n", "PID", "CPU")
	for _, p := range topCPU(n) {
		fmt.Fprintf(&b, "%7d %5.1f%%  %s\n", p.PID, p.CPU, p.Name)
	}
	return b.String()
}

func human(n float64) string {
	for _, u := range []string{"B", "KB", "MB", "GB", "TB"} {
		if n < 1024 {
			if n < 10 && u != "B" {
				return fmt.Sprintf("%.1f%s", n, u)
			}
			return fmt.Sprintf("%.0f%s", n, u)
		}
		n /= 1024
	}
	return fmt.Sprintf("%.0fPB", n)
}

func dur(sec int) string {
	if sec < 0 {
		sec = 0
	}
	d, h, m, s := sec/86400, sec%86400/3600, sec%3600/60, sec%60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd %dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func externalIP() string {
	c := *httpClient
	c.Timeout = 4 * time.Second
	resp, err := c.Get("https://api.ipify.org")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	return strings.TrimSpace(string(b))
}

func sysInfo() string {
	s := sysSnapshot()
	host, _ := os.Hostname()
	b := &strings.Builder{}
	fmt.Fprintf(b, "=== SYSTEM ===\nOS: %s/%s\nCores: %d\nHost: %s\n", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), host)
	fmt.Fprintf(b, "Folder: %s\n", cwd)
	ip, gpu := infoSlow()
	if ip != "" {
		fmt.Fprintf(b, "External IP: %s\n", ip)
	}
	fmt.Fprintf(b, "\n=== RESOURCES ===\nCPU: %.0f%%\n", s.CPUPercent)
	if s.MemTotal > 0 {
		fmt.Fprintf(b, "RAM: %s / %s\n", human(float64(s.MemUsed)), human(float64(s.MemTotal)))
	}
	if s.DiskTotal > 0 {
		fmt.Fprintf(b, "Disk: %s / %s\n", human(float64(s.DiskUsed)), human(float64(s.DiskTotal)))
	}
	if gpu != "" {
		fmt.Fprintf(b, "GPU: %s\n", gpu)
	}
	fmt.Fprintf(b, "Uptime: %s\n", dur(int(s.UptimeSec)))
	onoff := map[bool]string{true: "on", false: "off"}
	fmt.Fprintf(b, "\n=== BOT ===\nVersion: %s\nAutostart: %s\nAdmin mode: %s\n",
		version, onoff[autostartOn()], onoff[isElevated()])
	return b.String()
}

var infoSlowState struct {
	sync.Mutex
	ip, gpu string
	at      time.Time
	busy    bool
}

func infoSlow() (ip, gpu string) {
	c := &infoSlowState
	c.Lock()
	defer c.Unlock()
	if time.Since(c.at) > time.Minute && !c.busy {
		c.busy = true
		safeGo(func() {
			ip, gpu := externalIP(), gpuInfo()
			c.Lock()
			c.ip, c.gpu, c.at, c.busy = ip, gpu, time.Now(), false
			c.Unlock()
			handMu.Lock()
			defer handMu.Unlock()
			if panelScreen == "info" && panelChat != 0 {
				panelHash = 0
				showPanel(panelChat, "info")
			}
		})
	}
	return c.ip, c.gpu
}

var nvSmi = func() string { p, _ := exec.LookPath("nvidia-smi"); return p }()

func gpuInfo() string {
	if nvSmi == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nvSmi, "--query-gpu=utilization.gpu,memory.used,memory.total,temperature.gpu", "--format=csv,noheader,nounits")
	hideCmd(cmd)
	out, _ := cmd.Output()
	first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	f := strings.Split(strings.TrimSpace(first), ",")
	if len(f) < 4 {
		return ""
	}
	tr := strings.TrimSpace
	return fmt.Sprintf("%s%%, VRAM %s/%s MB, %s°C", tr(f[0]), tr(f[1]), tr(f[2]), tr(f[3]))
}

func shotPath(name string) string { return filepath.Join(filesDir, name) }

func doScreen(c int64) { scrShot(c, 0) }

func shotWindow(chatID int64, n int) {
	h, err := wmHwnd(n)
	if err != nil {
		post(chatID, esc(err.Error()), "")
		return
	}
	wmShot(chatID, h)
}

func sysClip(text string) string {
	if text != "" {
		if err := chSetFromBot(text); err != nil {
			return "clipboard unavailable: " + err.Error()
		}
		return "written to the clipboard"
	}
	if chIsSecret() {
		return "🔒 hidden: looks like a password"
	}
	s, err := clipGet()
	if err != nil {
		return "clipboard unavailable: " + err.Error()
	}
	return s
}

func clipImageCmd(chatID int64) {
	p := filepath.Join(filesDir, "clip-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".png")
	ok, err := clipImage(p)
	switch {
	case err != nil:
		post(chatID, "error: "+esc(err.Error()), "")
	case !ok:
		os.Remove(p)
		post(chatID, "No picture in the clipboard.", "")
	default:
		sendFile("sendPhoto", "photo", chatID, p, "clipboard")
		os.Remove(p)
	}
}

func sysOpen(target string) string {
	if target == "" {
		return "specify a URL or path: /open https://example.com"
	}
	var err error
	switch runtime.GOOS {
	case "windows":
		err = spawn(sys32("rundll32"), "url.dll,FileProtocolHandler", target)
	case "darwin":
		err = spawn("open", target)
	default:
		err = spawn("xdg-open", target)
	}
	if err != nil {
		return "error: " + err.Error()
	}
	return "opening: " + target
}

func sysPower(kind string) string {
	cmds := map[string]map[string][]string{
		"windows": {
			"shutdown": {"shutdown", "/s", "/t", "0"},
			"reboot":   {"shutdown", "/r", "/t", "0"},
			"sleep":    {"rundll32.exe", "powrprof.dll,SetSuspendState", "0,1,0"},
			"lock":     {"rundll32.exe", "user32.dll,LockWorkStation"},
		},
		"darwin": {
			"shutdown": {"osascript", "-e", `tell app "System Events" to shut down`},
			"reboot":   {"osascript", "-e", `tell app "System Events" to restart`},
			"sleep":    {"pmset", "sleepnow"},
			"lock":     {"pmset", "displaysleepnow"},
		},
		"linux": {
			"shutdown": {"systemctl", "poweroff"},
			"reboot":   {"systemctl", "reboot"},
			"sleep":    {"systemctl", "suspend"},
			"lock":     {"loginctl", "lock-session"},
		},
	}
	if kind == "shutdown" || kind == "reboot" || kind == "sleep" {
		pcHandOver()
	}
	if runtime.GOOS == "windows" && kind == "sleep" {
		return pwSleep()
	}
	if kind == "shutdown" || kind == "reboot" {
		flushData()
	}
	table := cmds[runtime.GOOS]
	if table == nil {
		table = cmds["linux"]
	}
	c := table[kind]
	if c == nil {
		return kind + " not supported on " + runtime.GOOS
	}
	if runtime.GOOS == "windows" {
		c = append([]string{sys32(c[0])}, c[1:]...)
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command(c[0], c[1:]...)
		hideCmd(cmd)
		cmd.Env = childEnv()
		if err := runBrief(cmd); err != nil && err != errBriefTimeout {
			return "error: " + err.Error()
		}
	} else if err := spawn(c[0], c[1:]...); err != nil {
		return "error: " + err.Error()
	}
	return map[string]string{"shutdown": "shutting down", "reboot": "rebooting", "sleep": "sleeping", "lock": "locking"}[kind]
}

func powerConfirm(chatID int64, kind, delay string) {
	word := map[string]string{"shutdown": "shut down", "reboot": "reboot"}[kind]
	if delay == "" {
		askConfirm(chatID, word+" the PC now?", func() { post(chatID, sysPower(kind), "") })
		return
	}
	sec, err := parseDelay(delay)
	if err != nil || sec > 48*3600 {
		post(chatID, "delayed power action: /shutdown 30m (up to 48 h)", "")
		return
	}
	askConfirm(chatID, fmt.Sprintf("%s the PC in %s?", word, delay), func() {
		s := pwSetFor(kind, time.Duration(sec)*time.Second, chatID)
		post(chatID, esc(pwTimerLine(s))+"\nTo cancel: /abort or \"⚡ Power\" → ⏹ Cancel", "")
	})
}

func abortPower() string {
	timer := pwCancel()
	dropped := 0
	settingsMu.Lock()
	keep := st.Sched[:0]
	for _, j := range st.Sched {
		if c := strings.Fields(j.Cmd); len(c) > 0 && (c[0] == "/shutdown" || c[0] == "/reboot") {
			dropped++
			continue
		}
		keep = append(keep, j)
	}
	st.Sched = keep
	settingsMu.Unlock()
	if dropped > 0 {
		saveState()
	}
	sys, unknown := false, false
	if runtime.GOOS == "windows" {
		sys, unknown = sysShutdownAbort()
	}
	switch {
	case (timer || dropped > 0) && unknown:
		return "the bot's shutdown is cancelled; shutdown /a did not answer in time, so a Windows shutdown may still be scheduled"
	case timer || dropped > 0 || sys:
		return "shutdown cancelled"
	case unknown:
		return "shutdown /a did not answer in time: a Windows shutdown may still be scheduled"
	}
	return "no shutdown scheduled"
}

func sysShutdownAbort() (cancelled, unknown bool) {
	c := exec.Command(sys32("shutdown"), "/a")
	hideCmd(c)
	c.Env = childEnv()
	err := runBrief(c)
	return err == nil, errors.Is(err, errBriefTimeout)
}

var errBriefTimeout = errors.New("timed out")

func runBrief(c *exec.Cmd) error {
	if err := c.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		return errBriefTimeout
	}
}

func sysEnvText(s string) string {
	r := []rune(strings.ReplaceAll(s, "\x00", ""))
	if len(r) > 1500 {
		r = r[:1500]
	}
	return string(r)
}

func sysPSText(script, text string) error {
	c := psCmd(script, map[string]string{"RT_TEXT": sysEnvText(text)})
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	return nil
}

func sysSay(text string) string {
	if text == "" {
		return "specify text: /say hello"
	}
	switch runtime.GOOS {
	case "darwin":
		spawn("say", "--", text)
	case "linux":
		spawn("espeak-ng", "--", text)
	case "windows":
		if err := sysPSText("Add-Type -AssemblyName System.Speech;(New-Object System.Speech.Synthesis.SpeechSynthesizer).Speak($env:RT_TEXT)", text); err != nil {
			return "error: " + err.Error()
		}
	}
	return "speaking"
}

func sysNotify(text string) string {
	if text == "" {
		return "specify text: /notify hello"
	}
	if balloon("RemoTool", text) == nil {
		return "notification shown"
	}
	switch runtime.GOOS {
	case "darwin":
		spawn("osascript", "-e", fmt.Sprintf(`display notification "%s" with title "RemoTool"`, strings.ReplaceAll(text, `"`, "'")))
	case "linux":
		spawn("notify-send", "RemoTool", text)
	case "windows":
		if err := sysPSText("Add-Type -AssemblyName System.Windows.Forms;$n=New-Object System.Windows.Forms.NotifyIcon;"+
			"$n.Icon=[System.Drawing.SystemIcons]::Information;$n.Visible=$true;"+
			"$n.ShowBalloonTip(5000,'RemoTool',$env:RT_TEXT,[System.Windows.Forms.ToolTipIcon]::Info);Start-Sleep 6;$n.Dispose()", text); err != nil {
			return "error: " + err.Error()
		}
	}
	return "notification shown"
}

func recordScreen(chatID int64, a string) {
	sec, _ := strconv.Atoi(a)
	if sec <= 0 || sec > 60 {
		sec = 10
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil || runtime.GOOS != "windows" {
		post(chatID, "screen recording: needs Windows and ffmpeg in PATH (winget install ffmpeg)", "")
		return
	}
	p := shotPath("rec-" + strconv.FormatInt(time.Now().UnixNano(), 36) + ".mp4")
	post(chatID, fmt.Sprintf("🎥 recording %d s…", sec), "")
	run(ff, "-y", "-f", "gdigrab", "-framerate", "15", "-t", strconv.Itoa(sec), "-i", "desktop",
		"-vf", "scale=trunc(iw/4)*2:trunc(ih/4)*2", "-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p", p)
	if fileExists(p) {
		sendFile("sendVideo", "video", chatID, p, "")
		os.Remove(p)
	} else {
		post(chatID, "recording failed", "")
	}
}

func camShot(chatID int64) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil || runtime.GOOS != "windows" {
		post(chatID, "camera: needs Windows and ffmpeg in PATH (winget install ffmpeg)", "")
		return
	}
	list := run(ff, "-hide_banner", "-list_devices", "true", "-f", "dshow", "-i", "dummy")
	dev := ""
	for _, ln := range strings.Split(list, "\n") {
		if strings.Contains(ln, "(video)") {
			if a := strings.Index(ln, `"`); a >= 0 {
				if b := strings.Index(ln[a+1:], `"`); b >= 0 {
					dev = ln[a+1 : a+1+b]
					break
				}
			}
		}
	}
	if dev == "" {
		post(chatID, "webcam not found", "")
		return
	}
	p := shotPath("cam-" + strconv.FormatInt(time.Now().UnixNano(), 36) + ".jpg")
	run(ff, "-y", "-f", "dshow", "-i", "video="+dev, "-frames:v", "1", p)
	if fileExists(p) {
		sendFile("sendPhoto", "photo", chatID, p, esc(dev))
		os.Remove(p)
	} else {
		post(chatID, "camera capture failed", "")
	}
}

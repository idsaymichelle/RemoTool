package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var dangerCmds = set("/shutdown", "/reboot", "/kill", "/rm", "/update", "/uninstall", "/power", "/sleep",
	"/again", "/fav", "/do", "/sc", "/macro", "/mv", "/cp", "/at", "/every", "/key", "/type", "/mouse")

func isDangerousText(text string) bool {
	t := strings.TrimSpace(text)
	if c, ok := replyKeys[t]; ok {
		t = c
	}
	if strings.HasPrefix(t, "/") {
		cmd, _, _ := strings.Cut(t, " ")
		if i := strings.IndexByte(cmd, '@'); i > 0 {
			cmd = cmd[:i]
		}
		cmd = strings.ToLower(cmd)
		_, code := codeCmds[cmd]
		return code || dangerCmds[cmd]
	}
	low := strings.ToLower(t)
	return !(low == "cd" || strings.HasPrefix(low, "cd ") || strings.HasPrefix(low, "cd/") || strings.HasPrefix(low, `cd\`))
}

func lateNeedsAsk(text string, age time.Duration) bool {
	return age > 30*time.Minute || (age > 2*time.Minute && isDangerousText(text))
}

func lateAsk(chat int64, m *Message, text string, ents []Entity) bool {
	if m.Date <= 0 {
		return false
	}
	age := time.Since(time.Unix(m.Date, 0))
	if !lateNeedsAsk(text, age) {
		return false
	}
	id := m.MessageID
	askConfirm(chat, fmt.Sprintf("⏳ The command arrived late (%d min). Run it?\n%s", int(age/time.Minute), trunc(text, 120)),
		func() { handle(chat, id, text, ents) })
	return true
}

var (
	pollCancel   atomic.Pointer[context.CancelFunc]
	pollProgress atomic.Int64
	lastResume   atomic.Int64
	safeMode     atomic.Bool
	wdOnce       sync.Once
)

const (
	wdEvery   = time.Minute
	wdStall   = 10 * time.Minute
	resumeGap = 90 * time.Second
)

func pollTouch() { pollProgress.Store(time.Now().UnixNano()) }

func wdHold(d time.Duration) { pollProgress.Store(time.Now().Add(d).UnixNano()) }

func stalled(progress, now time.Time) bool { return now.Sub(progress) > wdStall }

func jumped(prev, now time.Time, tick time.Duration) bool {
	return now.Round(0).Sub(prev.Round(0)) > tick+resumeGap
}

func networkUp() bool {
	host := "api.telegram.org:443"
	if u, err := url.Parse(api); err == nil && u.Host != "" {
		host = u.Host
		if !strings.Contains(host, ":") {
			host += ":443"
		}
	}
	c, err := net.DialTimeout("tcp", host, 3*time.Second)
	if err == nil {
		c.Close()
	}
	return err == nil
}

func onResume() {
	logf("wake-up: resetting connections")
	for _, c := range []*http.Client{httpClient, apiClient, fileClient, http.DefaultClient} {
		c.CloseIdleConnections()
	}
	if f := pollCancel.Load(); f != nil {
		(*f)()
	}
	pollTouch()
	schedKick()
	samplerKick()
	if time.Since(time.Unix(lastResume.Load(), 0)) > 5*time.Minute {
		trgEmit("power.resume", "", nil)
	}
}

func coreWatchdogStart() {
	wdOnce.Do(func() {
		pollTouch()
		ch := bus.Sub("pc", 16)
		safeGo(func() {
			for e := range ch {
				if e.Data["event"] == "power.resume" {
					lastResume.Store(time.Now().Unix())
				}
			}
		})
		safeGo(func() {
			tk := time.NewTicker(wdEvery)
			prev := time.Now()
			for now := range tk.C {
				if jumped(prev, now, wdEvery) {
					onResume()
				}
				prev = now
				if !pcPolling() {
					pollTouch()
					continue
				}
				if stalled(time.Unix(0, pollProgress.Load()), now) && networkUp() {
					logf("watchdog: the poll loop is stuck, restarting")
					restartSelf()
				}
			}
		})
	})
}

func startsPath() string { return filepath.Join(dataDir(), "starts.json") }

func recentStarts(prev []int64, now int64) []int64 {
	out := []int64{}
	for _, t := range prev {
		if now-t < 600 && now >= t {
			out = append(out, t)
		}
	}
	return append(out, now)
}

func crashLoop(starts []int64) bool { return len(starts) >= 3 }

func noteStart() {
	var prev []int64
	if b, err := os.ReadFile(startsPath()); err == nil {
		json.Unmarshal(b, &prev)
	}
	cur := recentStarts(prev, time.Now().Unix())
	if b, err := json.Marshal(cur); err == nil {
		atomicWrite(startsPath(), b, 0o600)
	}
	if crashLoop(cur) {
		safeMode.Store(true)
		logf("safe mode: %d starts in 10 minutes without a connection", len(cur))
	}
}

var startsCleared atomic.Bool

var lastPollOK atomic.Int64

func pollOK() {
	pollTouch()
	lastPollOK.Store(time.Now().Unix())
	if startsCleared.CompareAndSwap(false, true) {
		os.Remove(startsPath())
	}
}

var safeNotified atomic.Bool

func safeNotice() {
	if safeMode.Load() && safeNotified.CompareAndSwap(false, true) {
		post(owner, "🛡 <b>Safe mode</b>: the bot restarted too often.\nScenarios, alerts and background sampling are off.\nTo exit: <code>/safe off</code> (restarts the bot).", "")
	}
}

func safeCmd(chatID int64, a string) {
	if strings.TrimSpace(a) != "off" {
		post(chatID, map[bool]string{true: "🛡 safe mode is on. To exit: /safe off", false: "safe mode is off"}[safeMode.Load()], "")
		return
	}
	os.Remove(startsPath())
	restartFailAt.Store(0)
	post(chatID, "♻️ Restarting in normal mode…", "")
	safeGo(restartSelf)
}

var restartFailAt atomic.Int64

func restartSelf() {
	if at := restartFailAt.Load(); at != 0 && time.Since(time.Unix(0, at)) < 10*time.Minute {
		return
	}
	flushData()
	flushOutbox()
	exe, err := os.Executable()
	if err == nil {
		releaseInstance()
		if _, err = tsStartDetached(exe, filepath.Dir(exe), os.Args[1:]); err != nil {
			logf("restart: %v", err)
			if !singleInstance() {
				stShutdown()
				os.Exit(3)
			}
		}
	}
	if err != nil {
		restartFailAt.Store(time.Now().UnixNano())
		post(owner, "❌ Could not restart RemoTool: "+esc(err.Error())+"\nThe bot keeps running.", "")
		return
	}
	termSessCleanup()
	stShutdown()
	os.Exit(3)
}

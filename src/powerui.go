package main

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type pwTimerState struct {
	At   int64  `json:"at"`
	Kind string `json:"kind"`
	Chat int64  `json:"chat,omitempty"`
}

var (
	pwTimerMu  sync.Mutex
	pwT        *time.Timer
	pwCur      pwTimerState
	pwFire     = func(kind string) string { return sysPower(kind) }
	pwNow      = time.Now
	pwKindWord = map[string]string{"shutdown": "Shutdown", "reboot": "Reboot"}
)

const pwMaxTimer = 48 * time.Hour

func init() {
	extScreens["power"] = func(arg string) (string, kbRows) { return pwScreen() }
	extScreens["pw"] = func(arg string) (string, kbRows) { return pwSubScreen(arg) }
	extButtons["pw"] = pwButton
}

func powerTimerInit() {
	handMu.Lock()
	defer handMu.Unlock()
	var s pwTimerState
	if !stateGet("power.timer", &s) || s.Kind == "" {
		return
	}
	if d := time.Unix(s.At, 0).Sub(pwNow()); d > 0 {
		pwArm(s, d)
		return
	}
	statePut("power.timer", pwTimerState{})
}

func pwArm(s pwTimerState, d time.Duration) {
	pwTimerMu.Lock()
	defer pwTimerMu.Unlock()
	if pwT != nil {
		pwT.Stop()
	}
	pwCur = s
	pwT = time.AfterFunc(d, func() { pwExpire(s) })
}

func pwExpire(s pwTimerState) {
	pwTimerMu.Lock()
	if pwCur != s {
		pwTimerMu.Unlock()
		return
	}
	pwT, pwCur = nil, pwTimerState{}
	pwTimerMu.Unlock()
	handMu.Lock()
	pwTimerMu.Lock()
	newer := pwT != nil
	pwTimerMu.Unlock()
	if !newer {
		statePut("power.timer", pwTimerState{})
	}
	handMu.Unlock()
	if late := pwNow().Unix() - s.At; late > 15*60 {
		logf("power timer %s skipped: the PC was asleep (%d min)", s.Kind, late/60)
		chat := s.Chat
		if chat == 0 {
			chat = owner
		}
		post(chat, "⏱ Power timer (\""+esc(s.Kind)+"\") skipped: the PC was asleep when it was due.", "")
		return
	}
	logf("power timer fired: %s", s.Kind)
	if res := pwFire(s.Kind); s.Chat != 0 && pwFailed(res) {
		post(s.Chat, "❌ The power timer failed: "+esc(res), "")
	}
}

func pwFailed(res string) bool {
	return strings.HasPrefix(res, "error") || strings.Contains(res, "not supported")
}

func pwSetFor(kind string, d time.Duration, chat int64) pwTimerState {
	s := pwTimerState{At: pwNow().Add(d).Unix(), Kind: kind, Chat: chat}
	statePut("power.timer", s)
	pwArm(s, d)
	return s
}

func pwCancel() bool {
	pwTimerMu.Lock()
	had := pwT != nil
	if pwT != nil {
		pwT.Stop()
	}
	pwT, pwCur = nil, pwTimerState{}
	pwTimerMu.Unlock()
	statePut("power.timer", pwTimerState{})
	return had
}

func pwTimerGet() (pwTimerState, bool) {
	pwTimerMu.Lock()
	defer pwTimerMu.Unlock()
	return pwCur, pwT != nil
}

func pwHumanLeft(d time.Duration) string {
	m := int((d + time.Minute - 1) / time.Minute)
	if m < 1 {
		m = 1
	}
	if m >= 60 {
		return fmt.Sprintf("%d h %02d min", m/60, m%60)
	}
	return fmt.Sprintf("%d min", m)
}

func pwTimerLine(s pwTimerState) string {
	at := time.Unix(s.At, 0)
	left := at.Sub(pwNow())
	day := ""
	now := pwNow()
	y, mo, d := now.Date()
	if ay, am, ad := at.Date(); ay != y || am != mo || ad != d {
		if ty, tm, td := now.AddDate(0, 0, 1).Date(); ay == ty && am == tm && ad == td {
			day = " tomorrow"
		} else {
			day = " on " + at.Format("Mon 2 Jan")
		}
	}
	return fmt.Sprintf("⏳ %s%s at %s (in %s)", pwKindWord[s.Kind], day, at.Format("15:04"), pwHumanLeft(left))
}

func pwParseDur(s string) (time.Duration, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	if _, err := strconv.Atoi(s); err == nil {
		s += "m"
	}
	s = strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(s, "мин", "m"), "min", "m"), ",", ".")
	d, err := parseHumanDuration(s)
	if err != nil || d < time.Minute || d > pwMaxTimer {
		return 0, fmt.Errorf("enter from 1 minute to 48 hours")
	}
	return d, nil
}

func pwParseClock(s string, now time.Time) (time.Time, error) {
	h, m, ok := strings.Cut(strings.NewReplacer(".", ":", "-", ":", " ", ":").Replace(strings.TrimSpace(s)), ":")
	hh, e1 := strconv.Atoi(h)
	mm, e2 := strconv.Atoi(m)
	if !ok || e1 != nil || e2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return time.Time{}, fmt.Errorf("format HH:MM, for example 23:40")
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location())
	if !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	return t, nil
}

func pwScreen() (string, kbRows) {
	sleep, hib, ms := pwCaps()
	var b strings.Builder
	b.WriteString("<b>⚡ Power</b>\n")
	s, has := pwTimerGet()
	if has {
		b.WriteString("\n" + pwTimerLine(s) + "\n")
	}
	if ms {
		b.WriteString("\n<b>Sleep</b>\n• This PC uses \"Modern Standby\": the screen turns off, the network may stay up.\n• While the PC sleeps, the bot may be unavailable.\n")
	} else if sleep {
		b.WriteString("\n<b>Sleep</b>\n• The PC does not respond while asleep: the bot is offline until the PC is woken.\n")
	}
	b.WriteString("\n<b>How to use</b>\n• \"🔒 Lock\" locks Windows; a password is needed to sign in.\n• \"🌑 Screen off\" turns the monitor off while the PC keeps running; any mouse movement turns it on.\n• \"⏻ Shut down…\" and \"🔄 Restart…\" run now (the bot asks for confirmation) or after a delay, for example in an hour or at 23:40.\n• While a timer runs, a \"⏹ Cancel\" button appears here.")

	row1 := []map[string]string{btn("🔒 Lock", "pw:lock")}
	if sleep || ms {
		row1 = append(row1, btn("😴 Sleep", "pw:sleep"))
	}
	if hib {
		row1 = append(row1, btn("🌙 Hibernate", "pw:hib"))
	}
	rows := kbRows{
		row1,
		{btn("🌑 Screen off", "pw:mon:off"), btn("💡 Screen on", "pw:mon:on")},
		{btnStyle("⏻ Shut down…", "p:pw:off", "danger"), btnStyle("🔄 Restart…", "p:pw:reb", "danger")},
	}
	if has {
		rows = append(rows, []map[string]string{btn("⏹ Cancel", "pw:abort")})
	}
	return b.String(), append(rows, nav("power"))
}

func pwSubScreen(arg string) (string, kbRows) {
	kind := map[string]string{"off": "shutdown", "reb": "reboot"}[arg]
	if kind == "" {
		return pwScreen()
	}
	title := map[string]string{"shutdown": "⏻ Shut down the PC", "reboot": "🔄 Restart the PC"}[kind]
	var b strings.Builder
	b.WriteString("<b>" + title + "</b>\n")
	if s, ok := pwTimerGet(); ok {
		b.WriteString("\n" + pwTimerLine(s) + "\nA new timer replaces this one.\n")
	}
	b.WriteString("\n<b>Options</b>\n• \"Now\": after your confirmation.\n• 15 min … 2 hours: counted from now.\n• \"🕐 At time\": for example 23:40 (if the time has passed, tomorrow).\n• \"✏️ Custom\": for example 90 or 1h30m (from 1 minute to 48 hours).\n\n<b>Timer</b>\nThe timer fires on its own; cancel it with \"⏹ Cancel\" on the Power screen.\nThe timer survives a bot restart.")
	t := func(l string, min int) map[string]string { return btn(l, fmt.Sprintf("pw:t:%s:%d", arg, min)) }
	return b.String(), kbRows{
		{btnStyle("Now", "pw:now:"+arg, "danger"), t("15 min", 15), t("30 min", 30)},
		{t("1 hour", 60), t("2 hours", 120)},
		{btn("🕐 At time", "pw:at:"+arg), btn("✏️ Custom", "pw:own:"+arg)},
		nav("pw:" + arg),
	}
}

func pwToast(s string) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", ", ")), " ")
	if utf8.RuneCountInString(s) > 190 {
		s = string([]rune(s)[:190]) + "…"
	}
	return s
}

func pwButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	switch act {
	case "lock":
		return pwToast(sysPower("lock"))
	case "sleep", "hib":
		what, do := "put the PC to sleep? The bot is offline until the PC is woken.", pwSleep
		if act == "hib" {
			what, do = "hibernate the PC? The bot is offline until the PC is turned on again.", pwHibernate
		}
		askConfirm(chatID, what, func() { pcHandOver(); post(chatID, esc(pwToast(do())), "") })
		return ""
	case "mon":
		return pwToast(pwMonitor(arg == "on"))
	case "abort":
		if pwCancel() {
			showPanel(chatID, "power")
			return "⏹ Timer cancelled"
		}
		return "No timer"
	case "now":
		kind := map[string]string{"off": "shutdown", "reb": "reboot"}[arg]
		if kind == "" {
			return "unknown action"
		}
		word := map[string]string{"shutdown": "shut down", "reboot": "restart"}[kind]
		askConfirm(chatID, word+" the PC now?", func() { pwCancel(); post(chatID, esc(pwFire(kind)), "") })
		return ""
	case "t":
		which, mins, _ := strings.Cut(arg, ":")
		n, err := strconv.Atoi(mins)
		if err != nil || n < 1 {
			return "invalid time"
		}
		return pwStart(chatID, which, time.Duration(n)*time.Minute)
	case "at":
		askText(chatID, "At what time?\n\nType HH:MM, for example 23:40. If the time has passed, it is counted for tomorrow.", "23:40", func(c int64, text string) {
			t, err := pwParseClock(text, pwNow())
			if err != nil {
				askRetry(c, "❌ "+esc(err.Error()))
				return
			}
			post(c, esc(pwStart(c, arg, t.Sub(pwNow()))), "")
		})
		return ""
	case "own":
		askText(chatID, "In how long?\n\nType minutes or a duration, for example 90, 1h30m or 2h.", "90", func(c int64, text string) {
			d, err := pwParseDur(text)
			if err != nil {
				askRetry(c, "❌ "+esc(err.Error()))
				return
			}
			post(c, esc(pwStart(c, arg, d)), "")
		})
		return ""
	}
	return "unknown button"
}

func pwStart(chatID int64, which string, d time.Duration) string {
	kind := map[string]string{"off": "shutdown", "reb": "reboot"}[which]
	if kind == "" {
		return "unknown action"
	}
	s := pwSetFor(kind, d, chatID)
	showPanel(chatID, "power")
	return "✅ " + pwTimerLine(s)[len("⏳ "):]
}

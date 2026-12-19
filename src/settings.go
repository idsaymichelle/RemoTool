package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Setting struct {
	Key, Type   string
	Group       string
	Title, Help string
	Default     any
	Min, Max    float64
	Enum        []string
	Apply       func()
}

var registry []Setting

func init() { registry = registryTable() }

func registryTable() []Setting {
	return []Setting{
		{Key: "ui.reply_keyboard", Type: "bool", Group: "Interface", Title: "Buttons under the input field",
			Help: "\"🏠 Menu\" and \"💻 Command\" are always visible at the bottom of the chat.", Default: true},
		{Key: "notify.presence", Type: "bool", Group: "Notifications", Title: "Online and offline",
			Help: "A message when this PC stops answering, and how long it was away when it is back. Another of your PCs notices it, so it works even when this PC loses power or the internet. Needs two or more PCs.", Default: false},
		{Key: "notify.lock", Type: "bool", Group: "Notifications", Title: "Lock, sign-in, wake-up",
			Help: "A message when the screen is locked or unlocked, someone signs in, or the PC wakes up.", Default: false},
		{Key: "notify.usb", Type: "bool", Group: "Notifications", Title: "USB devices",
			Help: "A message when a USB device is plugged in or removed.", Default: false},
		{Key: "notify.power", Type: "bool", Group: "Notifications", Title: "Power and battery",
			Help: "A message when the PC switches between AC power and battery, or the battery is low.", Default: false},
		{Key: "notify.net", Type: "bool", Group: "Notifications", Title: "Internet",
			Help: "A message when the internet or the network connection is lost or comes back.", Default: false},
		{Key: "notify.apps", Type: "bool", Group: "Notifications", Title: "Apps and updates",
			Help: "A message when an app is installed or removed, or a Windows update needs a restart.", Default: false},
		{Key: "clip.history", Type: "bool", Group: "Interface", Title: "Clipboard history",
			Help: "Remember the last 100 copied texts (passwords are not saved).", Default: true},
		{Key: "admin.mode", Type: "bool", Group: "System", Title: "Admin mode",
			Help: "Control of elevated windows (Task Manager) and disabling devices. Turn it on with the \"🛡 Admin\" button.", Default: false},
		{Key: "perf.eco", Type: "bool", Group: "System", Title: "Resource saving",
			Help: "Windows keeps RemoTool on efficiency cores: less heat and battery use.", Default: true,
			Apply: func() { setEco(settingBool("perf.eco")) }},
		{Key: "sampler.interval", Type: "duration", Group: "System", Title: "Sampling interval",
			Help:    "How often to read CPU, memory and disk for charts and alerts. A number without a unit means seconds (2 = 2 s); also 30s, 1m. With the screen locked, 5 times less often.",
			Default: "2s", Min: 1, Max: 60, Apply: samplerKick},
		{Key: "perf.memory_limit", Type: "int", Group: "System", Title: "Memory limit, MB",
			Help: "0 means no limit (RemoTool normally uses 10–20 MB).", Default: 0, Min: 0, Max: 2048,
			Apply: applyMemoryLimit},
		{Key: "run.timeout", Type: "duration", Group: "Commands", Title: "Command time limit",
			Help: "How long a command from the chat may run before it is stopped. A number without a unit means seconds (90 = 90 s); also 10m, 2h.", Default: "30m", Min: 10, Max: 86400},
		{Key: "term.idle", Type: "duration", Group: "Commands", Title: "Close idle terminals",
			Help: "A terminal session closes itself if it has not been used for this long. A number without a unit means seconds; also 30m, 2h.", Default: "2h", Min: 60, Max: 604800},
		{Key: "run.shell", Type: "enum", Group: "Commands", Title: "Default shell",
			Help: "What runs plain text: cmd or PowerShell.", Default: "cmd", Enum: []string{"cmd", "ps"}},
	}
}

func findSetting(key string) *Setting {
	for i := range registry {
		if registry[i].Key == key {
			return &registry[i]
		}
	}
	return nil
}

func settingRaw(key string) any {
	settingsMu.RLock()
	v, ok := st.Settings[key]
	settingsMu.RUnlock()
	if ok {
		return v
	}
	if s := findSetting(key); s != nil {
		return s.Default
	}
	return nil
}

func settingBool(key string) bool { b, _ := settingRaw(key).(bool); return b }

func settingStr(key string) string { s, _ := settingRaw(key).(string); return s }

func settingInt(key string) int {
	switch v := settingRaw(key).(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	return 0
}

func settingDur(key string) time.Duration {
	d, _ := time.ParseDuration(settingStr(key))
	if d <= 0 {
		if s := findSetting(key); s != nil {
			d, _ = time.ParseDuration(s.Default.(string))
		}
	}
	return d
}

func parseSetting(s *Setting, raw string) (any, error) {
	raw = strings.TrimSpace(raw)
	switch s.Type {
	case "bool":
		switch strings.ToLower(raw) {
		case "1", "on", "true", "да", "вкл":
			return true, nil
		case "0", "off", "false", "нет", "выкл":
			return false, nil
		}
		return nil, fmt.Errorf("expected on or off")
	case "int":
		n, err := strconv.Atoi(raw)
		if err != nil || float64(n) < s.Min || float64(n) > s.Max {
			return nil, fmt.Errorf("an integer from %.0f to %.0f is required", s.Min, s.Max)
		}
		return n, nil
	case "duration":
		d, err := parseHumanDuration(raw)
		if err != nil || d.Seconds() < s.Min || d.Seconds() > s.Max {
			return nil, fmt.Errorf("a duration from %s to %s is required, for example 30s, 5m, 2h",
				time.Duration(s.Min)*time.Second, time.Duration(s.Max)*time.Second)
		}
		return d.String(), nil
	case "enum":
		for _, e := range s.Enum {
			if strings.EqualFold(e, raw) {
				return e, nil
			}
		}
		return nil, fmt.Errorf("options: %s", strings.Join(s.Enum, ", "))
	}
	if len(raw) > 500 {
		return nil, fmt.Errorf("too long")
	}
	return raw, nil
}

func parseHumanDuration(s string) (time.Duration, error) {
	const limit = 10 * 365 * 24 * time.Hour
	bad := fmt.Errorf("could not parse the duration %q (examples: 30s, 5m, 2h, 1d, 1d12h)", s)
	r := strings.NewReplacer(" ", "", "мин", "m", "м", "m", "ч", "h", "с", "s", "д", "d").Replace(strings.ToLower(strings.TrimSpace(s)))
	var days int64
	if i := strings.IndexByte(r, 'd'); i >= 0 {
		n, err := strconv.ParseInt(r[:i], 10, 64)
		if err != nil || n < 0 || n > int64(limit/(24*time.Hour)) {
			return 0, bad
		}
		days, r = n, r[i+1:]
	}
	var d time.Duration
	switch n, err := strconv.ParseInt(r, 10, 64); {
	case r == "" && days > 0:
	case err == nil && days == 0:
		if n < 0 || n > int64(limit/time.Second) {
			return 0, bad
		}
		d = time.Duration(n) * time.Second
	default:
		if d, err = time.ParseDuration(r); err != nil || d < 0 {
			return 0, bad
		}
	}
	if dd := time.Duration(days) * 24 * time.Hour; d <= limit-dd {
		return dd + d, nil
	}
	return 0, bad
}

func setSetting(key, raw string) (string, error) {
	s := findSetting(key)
	if s == nil {
		return "", fmt.Errorf("no setting %q: see /set", key)
	}
	settingsMu.Lock()
	if strings.EqualFold(strings.TrimSpace(raw), "default") {
		delete(st.Settings, key)
	} else {
		v, err := parseSetting(s, raw)
		if err != nil {
			settingsMu.Unlock()
			return "", fmt.Errorf("%s: %v", s.Title, err)
		}
		st.Settings[key] = v
	}
	settingsMu.Unlock()
	saveState()
	if s.Apply != nil {
		s.Apply()
	}
	return fmt.Sprintf("%s = %s", s.Title, showSetting(s)), nil
}

func showSetting(s *Setting) string {
	switch v := settingRaw(s.Key).(type) {
	case bool:
		return map[bool]string{true: "on", false: "off"}[v]
	case float64:
		return strconv.Itoa(int(v))
	default:
		return fmt.Sprint(v)
	}
}

func settingsText() string {
	groups := map[string][]*Setting{}
	var order []string
	for i := range registry {
		s := &registry[i]
		if groups[s.Group] == nil {
			order = append(order, s.Group)
		}
		groups[s.Group] = append(groups[s.Group], s)
	}
	var b strings.Builder
	b.WriteString("⚙️ <b>Settings</b>\n")
	for _, g := range order {
		b.WriteString("\n<b>" + esc(g) + "</b>\n")
		for _, s := range groups[g] {
			if s.Key == "admin.mode" {
				continue
			}
			def := ""
			settingsMu.RLock()
			_, custom := st.Settings[s.Key]
			settingsMu.RUnlock()
			if custom {
				def = " ✎"
			}
			fmt.Fprintf(&b, "• %s: <b>%s</b>%s\n  <code>/set %s …</code> — %s\n", esc(s.Title), esc(showSetting(s)), def, s.Key, esc(s.Help))
		}
	}
	b.WriteString("\nReset: <code>/set key default</code>")
	return b.String()
}

func applySettings() {
	for _, s := range registry {
		if s.Apply != nil {
			s.Apply()
		}
	}
}

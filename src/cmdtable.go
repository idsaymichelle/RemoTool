package main

type cmdInfo struct {
	Name  string
	Args  string
	Desc  string
	Group string
	Menu  bool
	Owner bool
}

var cmdMenuOrder = []string{"menu", "settings", "screen", "status", "ls", "media", "power", "win", "stream",
	"ps", "health", "graph", "py", "pwsh", "jobs", "checks", "alert", "sc", "build", "help"}

func cmdMenuSorted() []cmdInfo {
	var out []cmdInfo
	seen := map[string]bool{}
	for _, n := range cmdMenuOrder {
		for _, c := range cmdTable {
			if c.Name == n && c.Menu && !seen[n] {
				out, seen[n] = append(out, c), true
			}
		}
	}
	for _, c := range cmdTable {
		if c.Menu && !seen[c.Name] {
			out = append(out, c)
		}
	}
	return out
}

var cmdTable = []cmdInfo{
	{"py", "code", "run Python", "Code", true, false},
	{"pwsh", "code", "run PowerShell", "Code", true, false},
	{"ps1", "code", "same as /pwsh", "Code", false, false},
	{"cmd", "code", "run cmd", "Code", false, false},
	{"js", "code", "run JavaScript", "Code", false, false},
	{"go", "code", "run Go", "Code", false, false},
	{"sh", "code", "run sh", "Code", false, false},
	{"run", "code", "run in the shell", "Code", false, false},
	{"term", "", "command with buttons", "Code", false, false},
	{"stop", "[N]", "stop a run", "Code", false, false},
	{"jobs", "", "jobs and runs", "Code", true, false},

	{"status", "", "system status", "Monitoring", true, false},
	{"graph", "[cpu 24h]", "graphs", "Monitoring", true, false},
	{"health", "", "PC health", "Monitoring", true, false},
	{"ps", "[name|cpu]", "processes", "Monitoring", true, false},
	{"kill", "name|PID", "end a process", "Monitoring", false, false},
	{"tk", "", "Task Manager", "Monitoring", false, false},
	{"info", "", "PC information", "Monitoring", false, false},
	{"report", "", "report", "Monitoring", false, false},
	{"usage", "[days]", "time tracking", "Monitoring", false, false},
	{"wifi", "", "Wi-Fi", "Monitoring", false, false},
	{"conns", "[listen|est|name]", "connections", "Monitoring", false, false},
	{"apps", "[filter]", "apps", "Monitoring", false, false},
	{"perf", "[cpu 10]", "bot load", "Monitoring", false, false},
	{"sys", "", "system", "Monitoring", false, false},
	{"selftest", "", "self-test", "Monitoring", false, false},

	{"alert", "add metric > threshold", "new check on a metric", "Alerts and scenarios", true, false},
	{"alerts", "", "alerts", "Alerts and scenarios", false, false},
	{"checks", "", "checks and notifications", "Alerts and scenarios", true, false},
	{"sc", "[list|add|run|on|off|del]", "scenarios", "Alerts and scenarios", true, false},
	{"build", "", "scenario builder", "Alerts and scenarios", true, false},
	{"actions", "", "list of actions", "Alerts and scenarios", false, false},
	{"do", "action", "run an action", "Alerts and scenarios", false, false},

	{"menu", "", "control panel", "PC control", true, false},
	{"start", "", "start, buttons", "PC control", false, false},
	{"screen", "[N]", "screenshot", "PC control", true, false},
	{"win", "[min|max|close|focus|shot N]", "windows", "PC control", true, false},
	{"rec", "", "screen recording", "PC control", false, false},
	{"cam", "", "camera", "PC control", false, false},
	{"media", "", "music and volume", "PC control", true, false},
	{"vol", "[0-100|+10|mute]", "volume", "PC control", false, false},
	{"type", "text", "type text", "PC control", false, false},
	{"key", "win+d", "press keys", "PC control", false, false},
	{"mouse", "", "mouse", "PC control", false, false},
	{"input", "", "input", "PC control", false, false},
	{"macro", "[name]", "macros", "PC control", false, false},
	{"monitor", "on|off", "monitor", "PC control", false, false},
	{"power", "", "power", "PC control", true, false},
	{"stream", "", "screen stream to a channel", "PC control", true, false},
	{"reg", "[path|import]", "registry editor", "PC control", false, false},
	{"updates", "", "Windows updates and versions", "PC control", false, false},
	{"bundles", "", "app bundles", "PC control", false, false},
	{"lock", "", "lock", "PC control", false, false},
	{"sleep", "", "sleep", "PC control", false, false},
	{"shutdown", "[30m]", "shut down", "PC control", false, false},
	{"reboot", "", "restart", "PC control", false, false},
	{"abort", "", "cancel shutdown", "PC control", false, false},
	{"plan", "", "power plan", "PC control", false, false},
	{"clip", "[text|img]", "clipboard", "PC control", false, false},
	{"open", "url|path", "open", "PC control", false, false},
	{"app", "[name]", "apps", "PC control", false, false},
	{"say", "text", "speak", "PC control", false, false},
	{"notify", "text", "notification on the PC", "PC control", false, false},
	{"findpc", "[sec]", "find the PC by sound", "PC control", false, false},
	{"keep", "", "app watchdog", "PC control", false, false},
	{"pcs", "", "my PCs", "PC control", false, false},
	{"dev", "", "devices", "PC control", false, false},

	{"ls", "[path]", "files", "Files", true, false},
	{"cd", "path", "change folder", "Files", false, false},
	{"get", "path", "download a file", "Files", false, false},
	{"find", "mask", "find a file", "Files", false, false},
	{"mkdir", "path", "create a folder", "Files", false, false},
	{"mv", "from to", "move", "Files", false, false},
	{"cp", "from to", "copy", "Files", false, false},
	{"rm", "path", "move to Recycle Bin", "Files", false, false},
	{"zip", "path", "zip", "Files", false, false},
	{"hash", "path", "SHA-256", "Files", false, false},
	{"cat", "path", "show text", "Files", false, false},
	{"join", "name", "join parts", "Files", false, false},
	{"du", "[path]", "what uses disk space", "Files", false, false},

	{"settings", "", "settings", "Automation and bot", true, false},
	{"set", "[key value]", "setting", "Automation and bot", false, false},
	{"at", "5m command", "once after a delay (number = minutes)", "Automation and bot", false, false},
	{"every", "1h command", "repeat (number = minutes)", "Automation and bot", false, false},
	{"unjob", "N", "cancel a job", "Automation and bot", false, false},
	{"fav", "[add|run|del]", "favorites", "Automation and bot", false, false},
	{"history", "", "command history", "Automation and bot", false, false},
	{"again", "N", "repeat a command", "Automation and bot", false, false},
	{"watch", "", "watching", "Automation and bot", false, false},
	{"export", "", "export settings", "Automation and bot", false, true},
	{"import", "", "import (from a file)", "Automation and bot", false, true},
	{"update", "", "update the exe (from a file)", "Automation and bot", false, true},
	{"autostart", "task|run|off", "autostart", "Automation and bot", false, true},
	{"autostart_menu", "", "autostart with buttons", "Automation and bot", false, true},
	{"admin", "on|off", "administrator rights", "Automation and bot", false, true},
	{"uninstall", "", "uninstall from the PC", "Automation and bot", false, true},
	{"lockdown", "", "panic: close access", "Automation and bot", false, true},
	{"audit", "", "audit log", "Automation and bot", false, true},
	{"safe", "[off]", "safe mode", "Automation and bot", false, true},
	{"log", "[N]", "bot log", "Automation and bot", false, true},
	{"ping", "", "connectivity check", "Automation and bot", false, false},
	{"version", "", "version", "Automation and bot", false, false},
	{"help", "", "all commands", "Automation and bot", true, false},
}

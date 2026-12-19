package main

import "strings"

const (
	roleOwner    = "owner"
	roleOperator = "operator"
	roleViewer   = "viewer"
)

var userRoles = map[int64]string{}

var actor int64

func roleOf(id int64) string {
	if id == 0 {
		return ""
	}
	for _, u := range users {
		if u == id {
			return roleOwner
		}
	}
	for _, u := range extraUsers {
		if u == id {
			if userRoles[id] == roleOperator {
				return roleOperator
			}
			return roleViewer
		}
	}
	return ""
}

func roleName(r string) string {
	switch r {
	case roleOwner:
		return "owner"
	case roleViewer:
		return "viewer"
	}
	return "operator"
}

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

var (
	viewerCmds = set("/start", "/menu", "/help", "/status", "/report", "/perf", "/ps", "/win", "/screen",
		"/ls", "/find", "/ping", "/version", "/graph", "/health", "/wifi", "/conns", "/usage", "/tk", "/dev", "/alerts", "/apps", "/updates", "/checks", "/stream")
	ownerCmds     = set("/update", "/import", "/export", "/log", "/uninstall", "/admin", "/lockdown", "/autostart", "/autostart_menu", "/audit", "/safe")
	ownerKinds    = set("us", "as", "au", "admin", "auto", "mk", "bk", "ph")
	ownerVerbs    = set("admin", "uninst")
	ownerApVerbs  = set("pu", "wun", "wup", "wua", "wus")
	viewerVerbs   = set("screen", "graph", "topcpu", "health")
	viewerKinds   = set("p", "a", "lv", "mon", "ask", "bg")
	viewerLive    = set("go", "s", "t", "b", "r", "d")
	viewerScreens = set("home", "more", "back", "noop", "files", "filecard", "pg", "f", "status", "report", "perf", "graph", "ps", "pr",
		"win", "wc", "lv", "mon", "tk", "dev", "dv", "alerts", "ap", "wu", "ck", "st", "g", "help", "builder")
	ownerSetting = set("admin.mode", "audit.mirror")
)

func allowed(id int64, cmd string) bool {
	if id == 0 {
		return true
	}
	cmd = strings.ToLower(cmd)
	switch roleOf(id) {
	case roleOwner:
		return true
	case roleOperator:
		return !ownerCmds[cmd]
	case roleViewer:
		return viewerCmds[cmd]
	}
	return false
}

func allowedArg(id int64, cmd, arg string) bool {
	if !allowed(id, cmd) {
		return false
	}
	if roleOf(id) == roleViewer && !viewerArgOK(strings.ToLower(cmd), arg) {
		return false
	}
	if strings.EqualFold(cmd, "/set") && id != 0 && roleOf(id) != roleOwner {
		k, _, _ := strings.Cut(strings.TrimSpace(arg), " ")
		return !ownerSetting[strings.ToLower(k)]
	}
	return true
}

func viewerArgOK(cmd, arg string) bool {
	a := strings.ToLower(strings.TrimSpace(arg))
	switch cmd {
	case "/win":
		return a == "" || a == "list" || strings.HasPrefix(a, "shot")
	case "/ls":
		return a == ""
	}
	return true
}

func allowedButton(id int64, data string) bool {
	if id == 0 {
		return true
	}
	kind, rest, _ := strings.Cut(data, ":")
	verb, arg, _ := strings.Cut(rest, ":")
	r := roleOf(id)
	if r == "" {
		return false
	}
	if r != roleOwner {
		if ownerKinds[kind] || (kind == "a" && ownerVerbs[verb]) || (kind == "ap" && ownerApVerbs[verb]) ||
			(kind == "a" && verb == "set" && ownerSetting[strings.SplitN(arg, ":", 2)[0]]) {
			return false
		}
	}
	if r == roleViewer {
		switch {
		case kind == "dv":
			return verb == "pg"
		case !viewerKinds[kind]:
			return false
		case kind == "a":
			return viewerVerbs[verb]
		case kind == "lv":
			return viewerLive[verb]
		case kind == "p":
			return viewerScreens[verb]
		}
	}
	return true
}

func allowedFile(id int64, caption string) bool {
	if id == 0 {
		return true
	}
	c := strings.TrimSpace(caption)
	if strings.HasPrefix(c, "/update") || strings.HasPrefix(c, "/import") || strings.HasPrefix(c, "/restore") {
		return roleOf(id) == roleOwner
	}
	r := roleOf(id)
	return r == roleOwner || r == roleOperator
}

const roleDeniedText = "⛔ No permission: this command is not available for your role"

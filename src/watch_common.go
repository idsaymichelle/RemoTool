package main

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type folderWatch interface {
	on(arg string, quiet bool) string
}

var (
	watchMu     sync.Mutex
	watchReq    []string
	watchScen   = map[string]folderWatch{}
	watchWarn   string
	watchNotify = func(text string) { safeGo(func() { scNotify(text) }) }
)

func featWatch(arg string) string {
	watchMu.Lock()
	defer watchMu.Unlock()
	r := featWatchOn(arg, false)
	watchSyncLocked()
	return r
}

func watchEvent(action uint32) string {
	switch action {
	case 1, 5:
		return "file.new"
	case 3:
		return "file.change"
	}
	return ""
}

var watchVerbs = map[uint32]string{1: "created", 2: "deleted", 3: "modified", 4: "renamed", 5: "renamed"}

func watchNote(base, path string, action uint32, quiet bool) {
	if ev := watchEvent(action); ev != "" {
		i := strings.LastIndexAny(path, `\/`)
		pcEmit(ev, "", map[string]any{"dir": base, "path": path, "name": path[i+1:]})
	}
	if !quiet {
		verb := watchVerbs[action]
		if verb == "" {
			verb = "modified"
		}
		notify("📂 " + verb + ": " + path)
	}
}

func watchKey(dir string) string { return strings.ToLower(filepath.Clean(resolvePath(dir))) }

func watchWant(dirs []string) {
	watchMu.Lock()
	defer watchMu.Unlock()
	watchReq = dirs
	watchSyncLocked()
}

func watchSyncLocked() {
	want := map[string]string{}
	for _, d := range watchReq {
		want[watchKey(d)] = d
	}
	if a := watchActivePath(); a != "" {
		delete(want, watchKey(a))
	}
	for k, w := range watchScen {
		if _, ok := want[k]; !ok {
			w.on("off", true)
			delete(watchScen, k)
		}
	}
	var bad []string
	for k, d := range want {
		if watchScen[k] != nil {
			continue
		}
		w := newWatch()
		if r := w.on(d, true); strings.HasPrefix(r, "watching") {
			watchScen[k] = w
		} else {
			bad = append(bad, d+" ("+r+")")
		}
	}
	msg := ""
	if len(bad) > 0 {
		sort.Strings(bad)
		msg = "⚠️ \"File in folder\" scenarios will not fire: watching failed: " + strings.Join(bad, "; ")
	}
	if msg != watchWarn {
		if watchWarn = msg; msg != "" {
			watchNotify(msg)
		}
	}
}

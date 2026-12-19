//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"time"
)

type pollWatch struct {
	stopCh chan struct{}
	cur    string
	quiet  bool
}

var watcher = &pollWatch{}

func watchActivePath() string { return watcher.cur }

func featWatchOn(arg string, quiet bool) string { return watcher.on(arg, quiet) }

func newWatch() *pollWatch { return &pollWatch{} }

func (w *pollWatch) on(arg string, quiet bool) string {
	if arg == "off" {
		if w.stopCh != nil {
			close(w.stopCh)
			w.stopCh, w.cur = nil, ""
			return "watching is off"
		}
		return "watching is not on"
	}
	path := resolvePath(arg)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return "not a folder: " + path
	}
	if w.stopCh != nil {
		close(w.stopCh)
	}
	w.stopCh, w.cur, w.quiet = make(chan struct{}), path, quiet
	stop := w.stopCh
	safeGo(func() { watchPoll(path, stop, quiet) })
	return "watching: " + path + " (/watch off to stop)"
}

func watchPoll(path string, stop chan struct{}, quiet bool) {
	snapshot := func() map[string]int64 {
		m := map[string]int64{}
		filepath.Walk(path, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				m[p] = fi.ModTime().Unix()
			}
			return nil
		})
		return m
	}
	prev := snapshot()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			cur := snapshot()
			for p, t := range cur {
				if pt, ok := prev[p]; !ok {
					watchNote(path, p, 1, quiet)
				} else if pt != t {
					watchNote(path, p, 3, quiet)
				}
			}
			for p := range prev {
				if _, ok := cur[p]; !ok {
					watchNote(path, p, 2, quiet)
				}
			}
			prev = cur
		}
	}
}

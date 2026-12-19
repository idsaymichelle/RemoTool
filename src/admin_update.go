package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	updFailedStarts = 2
	updExpire       = 24 * 3600
	updStateName    = "update.state"
)

var updConfirmed atomic.Bool

type updState struct {
	Pending string `json:"p,omitempty"`
	Starts  int    `json:"s,omitempty"`
	At      int64  `json:"t,omitempty"`
	Notice  string `json:"n,omitempty"`
}

func updStatePath() string { return filepath.Join(dataDir(), updStateName) }

func updLoad() (s updState) {
	if b, err := readWithBackup(updStatePath()); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func updSave(s updState) {
	if s == (updState{}) {
		os.Remove(updStatePath())
		os.Remove(updStatePath() + ".bak")
		return
	}
	b, _ := json.Marshal(s)
	atomicWrite(updStatePath(), b, 0o600)
}

func updatePendingMark(tag string) {
	updSave(updState{Pending: tag, At: time.Now().Unix()})
}

func updateAbort() { updSave(updState{}) }

func updateConfirm() {
	if !updConfirmed.CompareAndSwap(false, true) {
		return
	}
	if s := updLoad(); s.Pending != "" {
		s.Pending, s.Starts, s.At = "", 0, 0
		updSave(s)
	}
	updateCleanOld()
}

func updateCleanOld() {
	if updLoad().Pending != "" {
		return
	}
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe + ".old")
		os.Remove(exe + ".bad")
		if fileExists(exe + ".old") {
			go func() {
				for i := 0; i < 30 && fileExists(exe+".old"); i++ {
					time.Sleep(2 * time.Second)
					os.Remove(exe + ".old")
				}
			}()
		}
		pre := filepath.Base(exe) + ".old"
		ents, _ := os.ReadDir(filepath.Dir(exe))
		for _, e := range ents {
			if n := e.Name(); len(n) > len(pre) && strings.HasPrefix(n, pre) && n[len(pre)] >= '0' && n[len(pre)] <= '9' {
				os.Remove(filepath.Join(filepath.Dir(exe), n))
			}
		}
	}
}

func updDecide(s updState, now int64, haveOld bool) (next updState, rollback bool) {
	if s.Pending == "" {
		return s, false
	}
	if now-s.At > updExpire {
		s.Pending, s.Starts, s.At = "", 0, 0
		return s, false
	}
	if s.Starts >= updFailedStarts && haveOld {
		return updState{Notice: "⚠️ The new version (" + s.Pending + ") failed to start " + strconv.Itoa(s.Starts+1) + " times in a row: rolled back to the previous one."}, true
	}
	s.Starts++
	return s, false
}

func updateRecoverOnStart() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	old := exe + ".old"
	_, oerr := os.Stat(old)
	s := updLoad()
	next, rb := updDecide(s, time.Now().Unix(), oerr == nil)
	if !rb {
		if next != s {
			updSave(next)
		}
		return false
	}
	bad := exe + ".bad"
	os.Remove(bad)
	if os.Rename(exe, bad) != nil {
		return false
	}
	if os.Rename(old, exe) != nil {
		os.Rename(bad, exe)
		return false
	}
	updSave(next)
	releaseInstance()
	if _, err := tsStartDetached(exe, filepath.Dir(exe), os.Args[1:]); err != nil {
		singleInstance()
		return false
	}
	return true
}

func updateTakeNotice() string {
	s := updLoad()
	n := s.Notice
	if n != "" {
		s.Notice = ""
		updSave(s)
	}
	return n
}

func verArch(s string, i int) int {
	j := i
	for j > 0 && s[j-1] >= 'a' && s[j-1] <= 'z' {
		j--
	}
	k := i
	for k < len(s) && s[k] >= '0' && s[k] <= '9' {
		k++
	}
	switch s[j:k] {
	case "x86":
		if strings.HasPrefix(s[k:], "_64") {
			return k + 3 - i
		}
		return k - i
	case "x64", "win32", "win64", "arm64", "amd64", "i386", "win7", "win8", "win10", "win11":
		return k - i
	}
	return 0
}

func verParse(s string) []int {
	s = strings.ToLower(s)
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			continue
		}
		if w := verArch(s, i); w > 0 {
			i += w - 1
			continue
		}
		var out []int
		j := i
		for j < len(s) {
			k := j
			for k < len(s) && s[k] >= '0' && s[k] <= '9' {
				k++
			}
			if k == j {
				break
			}
			n, _ := strconv.Atoi(s[j:k])
			out = append(out, n)
			if k < len(s) && s[k] == '.' && k+1 < len(s) && s[k+1] >= '0' && s[k+1] <= '9' {
				j = k + 1
			} else {
				break
			}
		}
		return out
	}
	return nil
}

func verCompare(a, b string) int {
	x, y := verParse(a), verParse(b)
	if x == nil || y == nil {
		return 2
	}
	for i := 0; i < len(x) || i < len(y); i++ {
		var p, q int
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			if p < q {
				return -1
			}
			return 1
		}
	}
	return 0
}

func updateDowngradeWarning(fileName string) string {
	if verCompare(fileName, version) == -1 {
		return fmt.Sprintf("⚠️ The file looks like an older version (%s); the current one is %s. This is a rollback: continuing.", esc(fileName), esc(version))
	}
	return ""
}

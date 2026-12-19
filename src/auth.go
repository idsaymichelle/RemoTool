package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type schedJob struct {
	ID    int    `json:"id"`
	Every int64  `json:"every"`
	Next  int64  `json:"next"`
	Cmd   string `json:"cmd"`
	By    int64  `json:"by,omitempty"`
}

type botState struct {
	Schema    int                        `json:"schema"`
	Favorites map[string]string          `json:"favorites"`
	Settings  map[string]any             `json:"settings,omitempty"`
	Modules   map[string]json.RawMessage `json:"modules,omitempty"`
	Sched     []schedJob                 `json:"sched,omitempty"`
	SchedSeq  int                        `json:"sched_seq"`
	Mon       bool                       `json:"mon,omitempty"`
}

var stateWarning string

var (
	st         = botState{Favorites: map[string]string{}, Settings: map[string]any{}}
	settingsMu sync.RWMutex
)

func stateFile() string { return filepath.Join(dataDir(), "remotool.json") }

func loadState() {
	migrateData()
	legacy := filepath.Join(dataDir(), "tgremote.json")
	if _, err := os.Stat(stateFile()); err != nil {
		if os.Rename(legacy, stateFile()) == nil {
			logf("settings migrated: tgremote.json → remotool.json")
		}
	}
	keep := false
	_, rerr := os.ReadFile(stateFile())
	for i := 0; i < 10 && rerr != nil && !errors.Is(rerr, fs.ErrNotExist); i++ {
		time.Sleep(300 * time.Millisecond)
		_, rerr = os.ReadFile(stateFile())
	}
	if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		keep = true
		if bb, e := os.ReadFile(stateFile() + ".bak"); e == nil && json.Unmarshal(bb, &st) == nil {
			stateWarning = "⚠️ remotool.json could not be read (" + rerr.Error() + "). The previous copy (remotool.json.bak) is used; changes made now are not saved. Restart RemoTool when the file is free again."
		}
	}
	if b, err := readWithBackup(stateFile()); err == nil && !keep {
		if err := json.Unmarshal(b, &st); err != nil {
			bad := stateFile() + ".broken-" + time.Now().Format("20060102-150405")
			os.Rename(stateFile(), bad)
			st = botState{}
			if bb, e2 := os.ReadFile(stateFile() + ".bak"); e2 == nil && json.Unmarshal(bb, &st) == nil {
				stateWarning = "⚠️ remotool.json was damaged and saved as " + filepath.Base(bad) +
					". The previous copy (remotool.json.bak) was restored."
			} else {
				st = botState{}
				stateWarning = "⚠️ remotool.json was damaged and saved as " + filepath.Base(bad) +
					". Settings were reset to the defaults."
			}
			logf("%s (%v)", stateWarning, err)
		}
	} else if errors.Is(err, fs.ErrNotExist) && !keep {
		if b, err := os.ReadFile(filepath.Join(dataDir(), "tgremote_favorites.json")); err == nil {
			json.Unmarshal(b, &st.Favorites)
			saveState()
			os.Remove(filepath.Join(dataDir(), "tgremote_favorites.json"))
		}
	} else {
		keep = true
		if err == nil {
			err = rerr
		}
		if stateWarning == "" {
			stateWarning = "⚠️ remotool.json could not be read (" + err.Error() + "). The file was left untouched: changes made now are not saved. Restart RemoTool when the file is free again."
		}
		logf("%s", stateWarning)
	}
	stateNoSave.Store(keep)
	if st.Favorites == nil {
		st.Favorites = map[string]string{}
	}
	if st.Settings == nil {
		st.Settings = map[string]any{}
	}
	if st.Mon {
		for _, k := range []string{"notify.lock", "notify.usb", "notify.power", "notify.net", "notify.apps"} {
			st.Settings[k] = true
		}
		st.Mon = false
		if !keep {
			saveState()
		}
	}
	if st.Schema < 2 {
		st.Schema = 2
		if !keep {
			saveState()
		}
	}
}

func stMut(f func()) {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	f()
}

var saveMu sync.Mutex

var stateNoSave atomic.Bool

func saveState() {
	if stateNoSave.Load() {
		return
	}
	saveMu.Lock()
	defer saveMu.Unlock()
	settingsMu.RLock()
	b, _ := json.MarshalIndent(st, "", " ")
	settingsMu.RUnlock()
	if err := atomicWriteBak(stateFile(), b, 0o600); err != nil {
		logf("could not save settings: %v", err)
	}
}

var authUser int64

func isCode(t string) bool {
	if len(t) != 6 {
		return false
	}
	for i := 0; i < 6; i++ {
		if t[i] < '0' || t[i] > '9' {
			return false
		}
	}
	return true
}

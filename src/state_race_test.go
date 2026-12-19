package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStateSaveRacesHandlers(t *testing.T) {
	t.Setenv("REMOTOOL_DATA", t.TempDir())
	settingsMu.RLock()
	oldSt := st
	settingsMu.RUnlock()
	t.Cleanup(func() { stMut(func() { st = oldSt }) })
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				statePut("zz.bg", i)
			}
		}
	}()
	handMu.Lock()
	oldActor := actor
	actor = 0
	for i := 0; i < 50; i++ {
		addSched("1h /status", false)
		stMut(func() { st.Favorites["zz"+strconv.Itoa(i)] = "/status" })
		saveState()
		bkSnapshot(false)
		delSched(strconv.Itoa(st.SchedSeq))
	}
	actor = oldActor
	handMu.Unlock()
	close(stop)
	wg.Wait()
}

func TestCfgPersistConcurrentKeys(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REMOTOOL_DATA", dir)
	saveMu.Lock()
	oldDir := dataDirPath
	dataDirPath = dir
	saveMu.Unlock()
	t.Cleanup(func() { saveMu.Lock(); dataDirPath = oldDir; saveMu.Unlock() })
	handMu.Lock()
	oldE, oldID, oldH, oldU, oldK, oldT := cfgEmbedded, apiID, apiHash, streamURL, streamKey, token
	cfgEmbedded, token = false, "1:test-token"
	handMu.Unlock()
	t.Cleanup(func() {
		handMu.Lock()
		cfgEmbedded, apiID, apiHash, streamURL, streamKey, token = oldE, oldID, oldH, oldU, oldK, oldT
		handMu.Unlock()
	})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			handMu.Lock()
			if i == 0 {
				apiID, apiHash = 42, "ff"
			} else {
				streamURL, streamKey = "rtmps://h/s", "k1"
			}
			handMu.Unlock()
			if err := cfgPersist(); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if b, _ := os.ReadFile(filepath.Join(dir, ".env")); strings.Contains(string(b), "k1") || strings.Contains(string(b), "ff") {
		t.Fatalf("keys in plain text:\n%s", b)
	}
	handMu.Lock()
	apiID, apiHash, streamURL, streamKey = 0, "", "", ""
	handMu.Unlock()
	cfgKeysLoad()
	handMu.Lock()
	got := fmt.Sprintf("%v %v %v %v", apiID, apiHash, streamURL, streamKey)
	handMu.Unlock()
	if got != "42 ff rtmps://h/s k1" {
		t.Fatalf("both saves must be kept: %q", got)
	}
	t.Cleanup(func() { statePut("cfg.keys", nil) })
}

func TestPushOverflowKeepsOrder(t *testing.T) {
	q := make(chan outJob, 1)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 50; i++ {
			push(&q, "m"+strconv.Itoa(i), nil, false)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("push blocked on a full queue")
	}
	for i := 0; i < 50; i++ {
		select {
		case j := <-q:
			if j.method != "m"+strconv.Itoa(i) {
				t.Fatalf("job %d is %s", i, j.method)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("job %d never arrived", i)
		}
	}
}

func TestParseHumanDuration(t *testing.T) {
	ok := map[string]time.Duration{"30": 30 * time.Second, "5m": 5 * time.Minute, "2 мин": 2 * time.Minute, "1д12ч": 36 * time.Hour,
		"1d": 24 * time.Hour, "1h30m": 90 * time.Minute, "2ч": 2 * time.Hour, "45с": 45 * time.Second, "0": 0}
	for in, want := range ok {
		if got, err := parseHumanDuration(in); err != nil || got != want {
			t.Errorf("%q → %v, %v (want %v)", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-5", "-1d", "200000д", "99999999999999", "1d-5h", "abc", "5x", "1d2"} {
		if got, err := parseHumanDuration(in); err == nil {
			t.Errorf("%q accepted as %v", in, got)
		}
	}
}

func TestPushOverflowConcurrentNoDupNoLoss(t *testing.T) {
	q := make(chan outJob, 2)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				push(&q, strconv.Itoa(g)+":"+strconv.Itoa(i), nil, false)
			}
		}(g)
	}
	seen := map[string]bool{}
	got := 0
	timeout := time.After(5 * time.Second)
	for got < 400 {
		select {
		case j := <-q:
			if seen[j.method] {
				t.Fatalf("%s sent twice", j.method)
			}
			seen[j.method] = true
			got++
			if got%7 == 0 {
				time.Sleep(time.Millisecond)
			}
		case <-timeout:
			t.Fatalf("only %d of 400 arrived", got)
		}
	}
	wg.Wait()
}

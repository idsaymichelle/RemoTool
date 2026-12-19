package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type tgSrv struct {
	mu    sync.Mutex
	names []string
	fn    func(method string, n int, w http.ResponseWriter)
	cnt   map[string]int
}

func (z *tgSrv) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	r.ParseForm()
	z.mu.Lock()
	z.names = append(z.names, m)
	if z.cnt == nil {
		z.cnt = map[string]int{}
	}
	z.cnt[m]++
	n := z.cnt[m]
	z.mu.Unlock()
	if z.fn != nil {
		z.fn(m, n, w)
		return
	}
	w.Write([]byte(`{"ok":true,"result":{"message_id":9}}`))
}

func tgUp(t *testing.T, z *tgSrv) {
	srv := httptest.NewServer(z)
	t.Cleanup(srv.Close)
	flushOutbox()
	api, owner, users = srv.URL+"/botT", 42, []int64{42}
	setToken("T")
}

func (z *tgSrv) count(m string) int {
	flushOutbox()
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.cnt[m]
}

func TestTgApi429ExtraSleep(t *testing.T) {
	z := &tgSrv{fn: func(m string, n int, w http.ResponseWriter) {
		w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many","parameters":{"retry_after":1}}`))
	}}
	tgUp(t, z)
	t0 := time.Now()
	r := apiCall("answerCallbackQuery", map[string]string{"callback_query_id": "x"})
	d := time.Since(t0)
	t.Logf("calls=%d elapsed=%v code=%d", z.cnt["answerCallbackQuery"], d, r.ErrorCode)
	if d > 2500*time.Millisecond {
		t.Fatalf("slept after the final 429 (%v for 3 calls)", d)
	}
}

func TestTgShowPanelDuplicateOn502(t *testing.T) {
	z := &tgSrv{fn: func(m string, n int, w http.ResponseWriter) {
		if m == "editMessageText" {
			w.WriteHeader(502)
			w.Write([]byte("<html>Bad Gateway</html>"))
			return
		}
		w.Write([]byte(`{"ok":true,"result":{"message_id":9}}`))
	}}
	tgUp(t, z)
	tgReset()
	handMu.Lock()
	showPanel(42, "more")
	handMu.Unlock()
	flushOutbox()
	time.Sleep(100 * time.Millisecond)
	handMu.Lock()
	panelMsg = 5
	panelChat = 42
	panelHash = 0
	showPanel(42, "term")
	handMu.Unlock()
	sent, dels := z.count("sendMessage"), z.count("deleteMessage")
	t.Logf("send=%d delete=%d", sent, dels)
	if sent >= 2 && dels == 0 {
		t.Fatalf("old panel orphaned, duplicate sent")
	}
	tgReset()
}

func TestTgHandMuHeldDuringEdit(t *testing.T) {
	z := &tgSrv{fn: func(m string, n int, w http.ResponseWriter) {
		if m == "editMessageText" {
			time.Sleep(1500 * time.Millisecond)
		}
		w.Write([]byte(`{"ok":true,"result":{"message_id":9}}`))
	}}
	tgUp(t, z)
	tgReset()
	handMu.Lock()
	showPanel(42, "more")
	handMu.Unlock()
	flushOutbox()
	time.Sleep(100 * time.Millisecond)
	handMu.Lock()
	panelMsg, panelChat = 5, 42
	handMu.Unlock()
	var u Update
	json.Unmarshal([]byte(`{"update_id":1,"callback_query":{"id":"c","from":{"id":42},"message":{"message_id":5,"chat":{"id":42}},"data":"p:term"}}`), &u)
	go handleUpdate(u)
	time.Sleep(300 * time.Millisecond)
	t0 := time.Now()
	handMu.Lock()
	d := time.Since(t0)
	handMu.Unlock()
	t.Logf("handMu waited %v", d)
	if d > 500*time.Millisecond {
		t.Fatalf("handMu held %v during network edit", d)
	}
	tgReset()
}

func TestTgBurstAndLeak(t *testing.T) {
	z := &tgSrv{}
	tgUp(t, z)
	initCommands()
	tgReset()
	flushOutbox()
	time.Sleep(200 * time.Millisecond)
	before := runtime.NumGoroutine()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		var u Update
		json.Unmarshal([]byte(`{"update_id":1,"callback_query":{"id":"c","from":{"id":42},"message":{"message_id":5,"chat":{"id":42}},"data":"p:more"}}`), &u)
		wg.Add(1)
		go func() { defer wg.Done(); handleUpdate(u) }()
	}
	wg.Wait()
	for i := 0; i < 200; i++ {
		editLater(42, int64(i%7+1), "x", "")
		post(42, "p", "")
		sendAsync(42, "p", "", false, func(int64) {})
		toast("c", "t")
	}
	time.Sleep(3 * time.Second)
	flushOutbox()
	time.Sleep(300 * time.Millisecond)
	apiClient.CloseIdleConnections()
	time.Sleep(100 * time.Millisecond)
	after := runtime.NumGoroutine()
	t.Logf("goroutines %d -> %d, sends=%d answers=%d", before, after, z.cnt["sendMessage"], z.cnt["answerCallbackQuery"])
	if after > before+3 {
		t.Fatalf("leak %d -> %d", before, after)
	}
	tgReset()
}

func TestTgSendFile429(t *testing.T) {
	var n atomic.Int32
	z := &tgSrv{fn: func(m string, _ int, w http.ResponseWriter) {
		if m == "sendPhoto" {
			if n.Add(1) == 1 {
				w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 1","parameters":{"retry_after":1}}`))
				return
			}
		}
		w.Write([]byte(`{"ok":true,"result":{"message_id":9}}`))
	}}
	tgUp(t, z)
	p := t.TempDir() + "/a.png"
	writeTmp(t, p)
	err := sendFile("sendPhoto", "photo", 42, p, "")
	t.Logf("err=%v calls=%d", err, n.Load())
	if err != nil {
		t.Fatalf("429 not retried: %v", err)
	}
}

func writeTmp(t *testing.T, p string) {
	if err := os.WriteFile(p, []byte("PNGDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func tgReset() {
	handMu.Lock()
	resetPanel(42)
	handMu.Unlock()
}

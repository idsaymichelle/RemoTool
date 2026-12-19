package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type trDoc struct {
	name, caption string
	sum           string
	data          []byte
}

type trFakeTG struct {
	mu       sync.Mutex
	docs     []trDoc
	attempts map[string]int
	failOnce string
	hang     bool
	started  chan struct{}
	files    map[string][]byte
}

func (f *trFakeTG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/file/"):
		f.mu.Lock()
		b := f.files[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
		f.mu.Unlock()
		w.Write(b)
	case strings.HasSuffix(r.URL.Path, "/getFile"):
		r.ParseForm()
		fmt.Fprintf(w, `{"ok":true,"result":{"file_path":%q}}`, r.Form.Get("file_id"))
	case strings.HasSuffix(r.URL.Path, "/sendDocument"):
		mr, err := r.MultipartReader()
		if err != nil {
			return
		}
		var d trDoc
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			if p.FormName() == "caption" {
				b, _ := io.ReadAll(p)
				d.caption = string(b)
			} else if p.FormName() == "document" {
				d.name = p.FileName()
				if f.hang {
					buf := make([]byte, 16<<10)
					for i := 0; ; i++ {
						if i == 4 {
							close(f.started)
						}
						if _, err := p.Read(buf); err != nil {
							return
						}
						time.Sleep(50 * time.Millisecond)
					}
				}
				d.data, _ = io.ReadAll(p)
				s := sha256.Sum256(d.data)
				d.sum = hex.EncodeToString(s[:])
			}
		}
		f.mu.Lock()
		f.docs = append(f.docs, d)
		f.attempts[d.name]++
		fail := d.name == f.failOnce && f.attempts[d.name] == 1
		f.mu.Unlock()
		if fail {
			w.Write([]byte(`{"ok":false,"error_code":400,"description":"boom"}`))
			return
		}
		w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	default:
		w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}
}

func trFake(t *testing.T) *trFakeTG {
	f := &trFakeTG{attempts: map[string]int{}, files: map[string][]byte{}, started: make(chan struct{})}
	srv := httptest.NewServer(f)
	panelDrain()
	api, fileBase, filesDir = srv.URL+"/botT", srv.URL+"/file/bot", t.TempDir()
	setToken("T")
	stage, oldRoot, old := t.TempDir(), trStageRoot, trPartSize
	trStageRoot = func() string { return stage }
	t.Cleanup(func() { flushOutbox(); srv.Close(); trPartSize = old; trStageRoot = oldRoot })
	return f
}

func trData(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestTrPure(t *testing.T) {
	if b := trBar(42, 20); b != "████████░░░░░░░░░░░░" {
		t.Fatal(b)
	}
	if trBar(150, 4) != "████" || trBar(-5, 4) != "░░░░" {
		t.Fatal("clamp")
	}
	if trEMA(0, 10, 1, 4) != 10 {
		t.Fatal("first sample")
	}
	if v := trEMA(10, 20, 4, 4); v < 16.3 || v > 16.4 {
		t.Fatal(v)
	}
	if _, ok := trETA(100, 10, 2*time.Second); ok {
		t.Fatal("eta before 3 s")
	}
	if d, ok := trETA(100, 10, 5*time.Second); !ok || d != 10*time.Second {
		t.Fatal(d, ok)
	}
	if trDur(65*time.Second) != "1 m 5 s" || trDur(9*time.Second) != "9 s" {
		t.Fatal("dur")
	}
}

func TestUploadPartsAndRetry(t *testing.T) {
	f := trFake(t)
	trPartSize = 1 << 20
	data := trData(5 << 19)
	p := filepath.Join(t.TempDir(), "x.bin")
	os.WriteFile(p, data, 0o644)
	f.failOnce = "x.bin.002"

	if err := sendFileProgress(42, p, ""); err == nil {
		t.Fatal("expected failure on part 2")
	}
	trMu.Lock()
	id := trSeq
	trMu.Unlock()
	if s := transferAction(42, "r", id); s != "Retrying…" {
		t.Fatal(s)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		trMu.Lock()
		_, alive := trReg[id]
		trMu.Unlock()
		if !alive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retry did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	flushOutbox()
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.attempts
	if a["x.bin.manifest.json"] != 1 || a["x.bin.001"] != 1 || a["x.bin.002"] != 2 || a["x.bin.003"] != 1 {
		t.Fatalf("resume wrong: %v", a)
	}
	var man trMan
	got := map[string]trDoc{}
	for _, d := range f.docs {
		got[d.name] = d
	}
	if err := json.Unmarshal(got["x.bin.manifest.json"].data, &man); err != nil {
		t.Fatal(err)
	}
	if man.V != 1 || man.Name != "x.bin" || man.Size != int64(len(data)) || man.Part != 1<<20 || man.SHA256 != sum(data) || len(man.Parts) != 3 {
		t.Fatalf("%+v", man)
	}
	var joined []byte
	for i, pi := range man.Parts {
		d := got[fmt.Sprintf("x.bin.%03d", i+1)]
		if d.sum != pi.SHA256 || int64(len(d.data)) != pi.Size {
			t.Fatalf("part %d mismatch", i+1)
		}
		joined = append(joined, d.data...)
	}
	if !bytes.Equal(joined, data) {
		t.Fatal("parts do not rebuild the file")
	}
	bat := got["assemble.bat"]
	if c := html.UnescapeString(bat.caption); !strings.Contains(c, "copy /b x.bin.001+x.bin.002+x.bin.003 x.bin") || !strings.Contains(c, "cat x.bin.[0-9][0-9][0-9] > x.bin") {
		t.Fatal(c)
	}
	if b := string(bat.data); !strings.Contains(b, `"x.bin.%n%"`) || !strings.Contains(b, "1003") || strings.Contains(b, "x.bin.001") {
		t.Fatal(b)
	}
	if ents, _ := os.ReadDir(trStageRoot()); len(ents) != 0 {
		t.Fatalf("resume record left after success: %v", ents)
	}
}

func TestCancelStopsFast(t *testing.T) {
	f := trFake(t)
	f.hang = true
	p := filepath.Join(t.TempDir(), "big.bin")
	os.WriteFile(p, trData(2<<20), 0o644)
	res := make(chan error, 1)
	go func() { res <- sendFileProgress(42, p, "") }()
	select {
	case <-f.started:
	case <-time.After(5 * time.Second):
		t.Fatal("upload never started")
	}
	trMu.Lock()
	id := trSeq
	trMu.Unlock()
	t0 := time.Now()
	transferAction(42, "c", id)
	select {
	case err := <-res:
		if err == nil || time.Since(t0) > 2*time.Second {
			t.Fatal(err, time.Since(t0))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not stop the upload")
	}
}

func TestIncomingAssemble(t *testing.T) {
	f := trFake(t)
	trPartSize = 1 << 20
	data := trData(5 << 19)
	src := filepath.Join(t.TempDir(), "f.bin")
	os.WriteFile(src, data, 0o644)
	fh, _ := os.Open(src)
	manB, err := trBuildMan(t.Context(), fh, "f.bin", int64(len(data)))
	fh.Close()
	if err != nil {
		t.Fatal(err)
	}
	f.files["p1"], f.files["p2"], f.files["p3"] = data[:1<<20], data[1<<20:2<<20], data[2<<20:]
	f.files["m"] = manB
	dir := t.TempDir()

	if incomingPart(42, "photo.jpg", "x", 10, dir) {
		t.Fatal("ordinary file taken")
	}
	if !incomingPart(42, "g.bin.001", "x", 25<<20, dir) {
		t.Fatal("oversize part not handled")
	}
	incomingPart(42, "f.bin.002", "p2", 1<<20, dir)
	incomingPart(42, "f.bin.003", "p3", 1<<19, dir)
	incomingPart(42, "f.bin.002", "p2", 1<<20, dir)
	incomingPart(42, "f.bin.manifest.json", "m", int64(len(manB)), dir)
	if _, err := os.Stat(filepath.Join(dir, "f.bin")); err == nil {
		t.Fatal("assembled too early")
	}
	incomingPart(42, "f.bin.001", "p1", 1<<20, dir)
	out, err := os.ReadFile(filepath.Join(dir, "f.bin"))
	if err != nil || !bytes.Equal(out, data) {
		t.Fatal("assembled file wrong", err)
	}
	if _, err := os.Stat(trStage(42, "f.bin")); err == nil {
		t.Fatal("stage not cleaned")
	}

	for _, mut := range []string{"part", "whole"} {
		var m trMan
		json.Unmarshal(manB, &m)
		if mut == "part" {
			m.Parts[1].SHA256 = strings.Repeat("0", 64)
		} else {
			m.SHA256 = strings.Repeat("0", 64)
		}
		bad, _ := json.Marshal(m)
		f.files["mb"] = bad
		d2 := t.TempDir()
		for i, id := range []string{"p1", "p2", "p3"} {
			incomingPart(42, fmt.Sprintf("f.bin.%03d", i+1), id, 1<<20, d2)
		}
		incomingPart(42, "f.bin.manifest.json", "mb", int64(len(bad)), d2)
		if ents, _ := os.ReadDir(d2); len(ents) != 0 {
			t.Fatalf("%s: output left behind: %v", mut, ents)
		}
		os.RemoveAll(trStage(42, "f.bin"))
		delete(trAsmMsg, trStage(42, "f.bin"))
	}
	flushOutbox()
}

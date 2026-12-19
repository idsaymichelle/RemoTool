package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTransferIdleWatchdog(t *testing.T) {
	ctx, idle, stop := trWithIdle(t.Context(), 60*time.Millisecond)
	defer stop()
	for i := 0; i < 5; i++ {
		time.Sleep(30 * time.Millisecond)
		if ctx.Err() != nil {
			t.Fatal("cancelled while data was flowing")
		}
		idle.touch()
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("stalled transfer never cancelled")
	}
	if !errors.Is(context.Cause(ctx), errTrIdle) || trErr(ctx, context.Canceled) != errTrIdle {
		t.Fatal("cause not reported")
	}
	c2, _, stop2 := trWithIdle(t.Context(), time.Minute)
	stop2()
	if trErr(c2, context.Canceled) != context.Canceled {
		t.Fatal("plain cancel remapped")
	}
}

func TestTransferDownloadStallAndErrors(t *testing.T) {
	block := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/botT/getFile", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch r.Form.Get("file_id") {
		case "big":
			w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: file is too big"}`))
		case "gone":
			w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: wrong file_id"}`))
		default:
			w.Write([]byte(`{"ok":true,"result":{"file_path":"stall"}}`))
		}
	})
	mux.HandleFunc("/file/botT/stall", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.Write([]byte("0123456789"))
		w.(http.Flusher).Flush()
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})
	srv := httptest.NewServer(mux)
	flushOutbox()
	oa, ob, ot, oi := api, fileBase, token, trIdleD
	defer func() { flushOutbox(); api, fileBase, trIdleD = oa, ob, oi; setToken(ot); srv.Close() }()
	defer close(block)
	api, fileBase, trIdleD = srv.URL+"/botT", srv.URL+"/file/bot", 300*time.Millisecond
	setToken("T")

	dst := filepath.Join(t.TempDir(), "x")
	t0 := time.Now()
	_, err := downloadToFile(t.Context(), "s", dst, nil)
	if err == nil || !strings.Contains(err.Error(), "no data") || time.Since(t0) > 5*time.Second {
		t.Fatalf("stall not cut: %v after %v", err, time.Since(t0))
	}
	if fileExists(dst) {
		t.Fatal("partial file left")
	}
	if _, err := downloadToFile(t.Context(), "big", dst, nil); err == nil || !strings.Contains(err.Error(), "20 MB") {
		t.Fatal(err)
	}
	if _, err := downloadToFile(t.Context(), "gone", dst, nil); err == nil || !strings.Contains(err.Error(), "wrong file_id") || strings.Contains(err.Error(), "20 MB") {
		t.Fatal(err)
	}
}

func TestTransferGetFileErr(t *testing.T) {
	for _, c := range []struct {
		r    apiResp
		want string
	}{
		{apiResp{Description: "Bad Request: file is too big"}, "20 MB"},
		{apiResp{Description: "Forbidden: bot was blocked"}, "bot was blocked"},
		{apiResp{}, "getFile"},
		{apiResp{OK: true}, "path"},
	} {
		if e := trGetFileErr(c.r); !strings.Contains(e.Error(), c.want) {
			t.Fatalf("%+v -> %v", c.r, e)
		}
	}
}

func TestTransferResumeStateRules(t *testing.T) {
	trFake(t)
	trPartSize = 1 << 20
	p := filepath.Join(t.TempDir(), "x.bin")
	os.WriteFile(p, trData(5<<19), 0o644)
	fi, _ := os.Stat(p)
	man, _ := trBuildMan(t.Context(), bytes.NewReader(trData(5<<19)), "x.bin", fi.Size())
	st := &trUpState{p, fi.Size(), fi.ModTime().UnixNano(), man, 2, time.Now().Unix()}
	if !trUpStateOK(st, p, fi, 3, time.Now()) {
		t.Fatal("valid state rejected")
	}
	bad := []func(s *trUpState){
		func(s *trUpState) { s.Size++ },
		func(s *trUpState) { s.MTime++ },
		func(s *trUpState) { s.Saved = time.Now().Add(-25 * time.Hour).Unix() },
		func(s *trUpState) { s.Next = 9 },
		func(s *trUpState) { s.Man = []byte("{") },
		func(s *trUpState) { s.Path = "other" },
	}
	for i, mut := range bad {
		c := *st
		mut(&c)
		if trUpStateOK(&c, p, fi, 3, time.Now()) {
			t.Fatalf("mutation %d accepted", i)
		}
	}
	if trUpStateOK(st, p, fi, 4, time.Now()) {
		t.Fatal("wrong part count accepted")
	}
}

func TestTransferResumeAcrossRestart(t *testing.T) {
	f := trFake(t)
	trPartSize = 1 << 20
	data := trData(5 << 19)
	p := filepath.Join(t.TempDir(), "x.bin")
	os.WriteFile(p, data, 0o644)
	f.failOnce = "x.bin.002"
	if err := sendFileProgress(42, p, ""); err == nil {
		t.Fatal("expected failure on part 2")
	}
	if ents, _ := os.ReadDir(trStageRoot()); len(ents) == 0 {
		t.Fatal("no resume record on disk after a failure")
	}
	if err := sendFileProgress(42, p, ""); err != nil {
		t.Fatal(err)
	}
	flushOutbox()
	f.mu.Lock()
	a := f.attempts
	f.mu.Unlock()
	if a["x.bin.manifest.json"] != 1 || a["x.bin.001"] != 1 || a["x.bin.002"] != 2 || a["x.bin.003"] != 1 || a["assemble.bat"] != 1 {
		t.Fatalf("resume wrong: %v", a)
	}
	if ents, _ := os.ReadDir(trStageRoot()); len(ents) != 0 {
		t.Fatalf("record not cleaned: %v", ents)
	}
}

func TestTransferFileChangedBeforeRetry(t *testing.T) {
	trFake(t)
	trPartSize = 1 << 20
	p := filepath.Join(t.TempDir(), "x.bin")
	os.WriteFile(p, trData(3<<20), 0o644)
	w := trUploadWork(42, p, "", 3<<20, 3)
	os.WriteFile(p, trData(3<<20+5), 0o644)
	err := w(t.Context(), &Transfer{chatID: 42})
	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatal(err)
	}
}

func TestTransferSweepStages(t *testing.T) {
	trFake(t)
	root := trStageRoot()
	mk := func(name string, dir bool, age time.Duration) string {
		p := filepath.Join(root, name)
		if dir {
			os.MkdirAll(p, 0o700)
		} else {
			os.WriteFile(p, []byte("x"), 0o600)
		}
		old := time.Now().Add(-age)
		os.Chtimes(p, old, old)
		return p
	}
	oldDir, newDir := mk("aaa", true, 8*24*time.Hour), mk("bbb", true, time.Hour)
	oldUp, newUp := mk("up-1.json", false, 25*time.Hour), mk("up-2.json", false, time.Hour)
	trSweepStages()
	if fileExists(oldDir) || fileExists(oldUp) || !fileExists(newDir) || !fileExists(newUp) {
		t.Fatal("sweep removed the wrong entries")
	}
}

func TestTransferIncomingNamesAndStaging(t *testing.T) {
	f := trFake(t)
	f.files["p"] = []byte("DATA")
	dir := t.TempDir()
	wf(t, dir+"/f.bin.part", "mine")
	incomingPart(42, "f.bin.001", "p", 4, dir)
	if err := joinParts(42, "f.bin", dir); err != nil {
		t.Fatal(err)
	}
	if rf(dir+"/f.bin") != "DATA" || rf(dir+"/f.bin.part") != "mine" {
		t.Fatal("join clobbered the user's .part or lost data")
	}
	if ents, _ := filepath.Glob(filepath.Join(dir, ".remotool-*")); len(ents) != 0 {
		t.Fatalf("temp file left: %v", ents)
	}
	incomingPart(42, `NUL.bin.001`, "p", 4, dir)
	if err := joinParts(42, "NUL.bin", dir); err != nil {
		t.Fatal(err)
	}
	if rf(dir+"/_NUL.bin") != "DATA" {
		ents, _ := os.ReadDir(dir)
		t.Fatalf("reserved name not sanitised: %v", ents)
	}
	if !strings.HasPrefix(trStage(42, "x"), trStageRoot()) || strings.HasPrefix(trStage(42, "x"), os.TempDir()+"/remotool") {
		t.Fatal("stage must live in the data dir")
	}
	flushOutbox()
}

func TestTransferSumLine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a")
	os.WriteFile(p, []byte("abc"), 0o644)
	if got, _ := trHashFile(context.Background(), p); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal(got)
	}
	if s := fmt.Sprint(trMB(3 << 19)); s != "1.5" {
		t.Fatal(s)
	}
}

func TestTransferRetryKeptAndStagePerChat(t *testing.T) {
	trFake(t)
	old := trFailKeep
	trFailKeep = 50 * time.Millisecond
	t.Cleanup(func() { trFailKeep = old })
	release := make(chan struct{})
	n := 0
	tr := trNew(42, "up", "x.bin", 10, func(ctx context.Context, _ *Transfer) error {
		if n++; n == 1 {
			return errors.New("boom")
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return errors.New("boom again")
	})
	tr.run()
	if s := transferAction(42, "r", tr.ID); s != "Retrying…" {
		t.Fatal(s)
	}
	time.Sleep(150 * time.Millisecond)
	trMu.Lock()
	_, alive := trReg[tr.ID]
	trMu.Unlock()
	close(release)
	if !alive {
		t.Fatal("restarted transfer was removed by the timer")
	}
	for i := 0; ; i++ {
		tr.mu.Lock()
		done := tr.fails == 2
		tr.mu.Unlock()
		if done {
			break
		}
		if i > 200 {
			t.Fatal("retry did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if trStage(42, "x") == trStage(43, "x") {
		t.Fatal("parts of different chats in one folder")
	}
}

func TestTransferUpStatePathPerChat(t *testing.T) {
	trFake(t)
	if trUpStatePath(1, "a", 1, 1) == trUpStatePath(2, "a", 1, 1) {
		t.Fatal("resume record shared between chats")
	}
}

func TestTrBigPieces(t *testing.T) {
	trFake(t)
	old := mtUploadPiece
	defer func() { mtUploadPiece = old }()
	type piece struct {
		name    string
		off, ln int64
	}
	var got []piece
	mtUploadPiece = func(_ context.Context, _ int64, _, name, _ string, off, ln int64, _ func(int64, int64)) error {
		got = append(got, piece{name, off, ln})
		return nil
	}
	size := int64(2*mtMaxFile + 5)
	oldStat := trStat
	defer func() { trStat = oldStat }()
	trStat = func(string) (os.FileInfo, error) { return fakeFI{size}, nil }
	tr := &Transfer{chatID: 1}
	if err := trBigPiecesWork("C:/x/big.bin", "", size, 0)(t.Context(), tr); err != nil {
		t.Fatal(err)
	}
	want := []piece{{"big.bin.001", 0, mtMaxFile}, {"big.bin.002", mtMaxFile, mtMaxFile}, {"big.bin.003", 2 * mtMaxFile, 5}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%v\nwant %v", got, want)
	}
}

type fakeFI struct{ n int64 }

func (f fakeFI) Name() string       { return "big.bin" }
func (f fakeFI) Size() int64        { return f.n }
func (f fakeFI) Mode() os.FileMode  { return 0 }
func (f fakeFI) ModTime() time.Time { return time.Unix(0, 0) }
func (f fakeFI) IsDir() bool        { return false }
func (f fakeFI) Sys() any           { return nil }

func TestTrBigPiecesResume(t *testing.T) {
	trFake(t)
	old, oldStat := mtUploadPiece, trStat
	defer func() { mtUploadPiece, trStat = old, oldStat }()
	size := int64(2*mtMaxFile + 5)
	trStat = func(string) (os.FileInfo, error) { return fakeFI{size}, nil }
	var names []string
	fail := true
	mtUploadPiece = func(_ context.Context, _ int64, _, name, _ string, _, _ int64, _ func(int64, int64)) error {
		if name == "big.bin.002" && fail {
			fail = false
			return errors.New("net")
		}
		names = append(names, name)
		return nil
	}
	w := trBigPiecesWork("C:/x/big.bin", "", size, 0)
	tr := &Transfer{chatID: 1}
	if w(t.Context(), tr) == nil {
		t.Fatal("want error")
	}
	if err := w(t.Context(), tr); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(names) != "[big.bin.001 big.bin.002 big.bin.003]" {
		t.Fatal(names)
	}
}

func TestTrBigPiecesCancelFirst(t *testing.T) {
	oldU, oldS := mtUploadPiece, trStat
	defer func() { mtUploadPiece, trStat = oldU, oldS }()
	size := int64(mtMaxFile + 5)
	trStat = func(string) (os.FileInfo, error) { return fakeFI{size}, nil }
	ctx, cancel := context.WithCancel(t.Context())
	mtUploadPiece = func(context.Context, int64, string, string, string, int64, int64, func(int64, int64)) error {
		cancel()
		return context.Canceled
	}
	err := trBigPiecesWork("C:/x/big.bin", "", size, 0)(ctx, &Transfer{chatID: 1})
	if !errors.Is(err, context.Canceled) || errors.Is(err, errBigFirst) {
		t.Fatal(err)
	}
}

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFfShaAndAsset(t *testing.T) {
	h := strings.Repeat("ab", 32)
	if ffShaFor(h+"\n", "") != h || ffShaFor("x\n"+h+"  dir/ffmpeg-master-latest-win64-gpl.zip\n", "ffmpeg-master-latest-win64-gpl.zip") != "" {
		t.Fatal("path names must not match a bare name")
	}
	if ffShaFor(strings.Repeat("cd", 32)+"  other.zip\n"+h+" *ffmpeg.zip\n", "ffmpeg.zip") != h {
		t.Fatal("named line")
	}
	u, sha, err := ffPickAsset([]byte(`{"assets":[{"name":"x.7z","browser_download_url":"https://github.com/a/x.7z","digest":"sha256:1"},{"name":"ffmpeg-9.1-essentials_build.zip","browser_download_url":"https://github.com/a/e.zip","digest":"sha256:`+h+`"}]}`), "essentials_build.zip")
	if err != nil || u != "https://github.com/a/e.zip" || sha != h {
		t.Fatal(u, sha, err)
	}
	if _, _, err := ffPickAsset([]byte(`{"assets":[{"name":"e_essentials_build.zip","browser_download_url":"https://evil.example/e.zip"}]}`), "essentials_build.zip"); err == nil {
		t.Fatal("only github.com downloads")
	}
	if got := stDlFormat("Download from A failed (HTTP 503). Trying B.", "Downloading ffmpeg from B", 25<<20, 100<<20); got != "Download from A failed (HTTP 503). Trying B.\nDownloading ffmpeg from B: 25% (25 of 100 MB)" {
		t.Fatal(got)
	}
}

func ffTestZip(t *testing.T) ([]byte, string) {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, _ := zw.Create("ffmpeg-x/bin/ffmpeg.exe")
	w.Write([]byte("MZ fake"))
	zw.Close()
	s := sha256.Sum256(b.Bytes())
	return b.Bytes(), hex.EncodeToString(s[:])
}

func TestFfDownloadFallbackAndCancel(t *testing.T) {
	z, sha := ffTestZip(t)
	var bad atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad.zip":
			bad.Add(1)
			w.WriteHeader(503)
		case "/good.zip":
			w.Write(z)
		case "/slow.zip":
			w.Header().Set("Content-Length", "100000")
			w.Write(z[:10])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	old := ffSources
	defer func() { ffSources = old }()
	src := func(name, path string) ffSrc {
		return ffSrc{name, func(context.Context) (string, string, error) { return srv.URL + path, sha, nil }}
	}
	ffSources = []ffSrc{src("A", "/bad.zip"), src("B", "/good.zip")}
	dst := filepath.Join(dataDir(), "ffmpeg.exe")
	os.Remove(dst)
	defer os.Remove(dst)
	if err := stDownloadFF(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "MZ fake" || bad.Load() != 3 {
		t.Fatal(string(b), bad.Load())
	}
	if l := stDlLine(); !strings.Contains(l, "Download from A failed (HTTP 503). Trying B.") {
		t.Fatal(l)
	}
	os.Remove(dst)
	ffSources = []ffSrc{src("S", "/slow.zip"), src("B", "/good.zip")}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	if err := stDownloadFF(ctx); err == nil || time.Since(start) > 5*time.Second {
		t.Fatal("cancel must stop at once and not fall through to the next source", err, time.Since(start))
	}
	if fileExists(dst) {
		t.Fatal("nothing must be installed after Cancel")
	}
}

package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

var (
	stDlDone, stDlTotal int64
	stDlNote            string
	stDlStep            string
)

var stDlStop context.CancelFunc

type stProgW struct {
	w    io.Writer
	bump func()
}

func (p stProgW) Write(b []byte) (int, error) {
	p.bump()
	n, err := p.w.Write(b)
	stMu.Lock()
	stDlDone += int64(n)
	stMu.Unlock()
	return n, err
}

func stDlLine() string {
	stMu.Lock()
	defer stMu.Unlock()
	return stDlFormat(stDlNote, stDlStep, stDlDone, stDlTotal)
}

func stDlFormat(note, step string, done, total int64) string {
	var lines []string
	if note != "" {
		lines = append(lines, note)
	}
	switch {
	case step == "":
	case total > 0:
		lines = append(lines, fmt.Sprintf("%s: %d%% (%d of %d MB)", step, min(done*100/total, 100), done>>20, total>>20))
	case done > 0:
		lines = append(lines, fmt.Sprintf("%s: %d MB", step, done>>20))
	default:
		lines = append(lines, step+"…")
	}
	return strings.Join(lines, "\n")
}

func stDlSet(note, step string) {
	stMu.Lock()
	if note != "" {
		stDlNote = note
	}
	stDlStep, stDlDone, stDlTotal = step, 0, 0
	stMu.Unlock()
}

type ffSrc struct {
	name    string
	resolve func(ctx context.Context) (url, sha string, err error)
}

const ffUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) RemoTool"

var ffHTTP = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 20 * time.Second}}

func ffGet(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ffUA)
	resp, err := ffHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func ffGetSmall(ctx context.Context, url string) ([]byte, error) {
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := ffGet(c, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

var ffSources = []ffSrc{
	{"GitHub (Gyan build)", func(ctx context.Context) (string, string, error) {
		b, err := ffGetSmall(ctx, "https://api.github.com/repos/GyanD/codexffmpeg/releases/latest")
		if err != nil {
			return "", "", err
		}
		return ffPickAsset(b, "essentials_build.zip")
	}},
	{"gyan.dev", func(ctx context.Context) (string, string, error) {
		const u = "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip"
		b, err := ffGetSmall(ctx, u+".sha256")
		if err != nil {
			return "", "", err
		}
		return u, ffShaFor(string(b), ""), nil
	}},
	{"GitHub (BtbN build)", func(ctx context.Context) (string, string, error) {
		const base = "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/"
		const name = "ffmpeg-master-latest-win64-gpl.zip"
		b, err := ffGetSmall(ctx, base+"checksums.sha256")
		if err != nil {
			return "", "", err
		}
		return base + name, ffShaFor(string(b), name), nil
	}},
}

func ffPickAsset(release []byte, suffix string) (string, string, error) {
	var r struct {
		Assets []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(release, &r); err != nil {
		return "", "", err
	}
	for _, a := range r.Assets {
		if strings.HasSuffix(a.Name, suffix) && strings.HasPrefix(a.URL, "https://github.com/") {
			return a.URL, strings.TrimPrefix(a.Digest, "sha256:"), nil
		}
	}
	return "", "", errors.New("no " + suffix + " in the latest release")
}

func ffShaFor(list, name string) string {
	for _, l := range strings.Split(list, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 || len(f[0]) != 64 {
			continue
		}
		if name == "" || (len(f) > 1 && strings.TrimPrefix(f[len(f)-1], "*") == name) {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

var errChecksum = errors.New("checksum mismatch: the download is damaged")

func ffRetry(ctx context.Context, fn func() error) error {
	var err error
	for i, wait := range []time.Duration{0, 2 * time.Second, 8 * time.Second} {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		if err = fn(); err == nil || ctx.Err() != nil || errors.Is(err, errChecksum) {
			return err
		}
	}
	return err
}

func stDownloadFF(ctx context.Context) error {
	stMu.Lock()
	stDlNote, stDlStep, stDlDone, stDlTotal = "", "", 0, 0
	stMu.Unlock()
	var fails []string
	for i, src := range ffSources {
		err := ffRetry(ctx, func() error { return ffFrom(ctx, src) })
		if err == nil || ctx.Err() != nil {
			return err
		}
		fails = append(fails, src.name+": "+err.Error())
		if i+1 < len(ffSources) {
			stDlSet("Download from "+src.name+" failed ("+trunc(err.Error(), 60)+"). Trying "+ffSources[i+1].name+".", "")
		}
	}
	return errors.New(strings.Join(fails, "; "))
}

func ffFrom(ctx context.Context, src ffSrc) error {
	stDlSet("", "Looking up ffmpeg on "+src.name)
	url, sha, err := src.resolve(ctx)
	if err != nil {
		return err
	}
	if len(sha) != 64 {
		return errors.New("no checksum published")
	}
	dir := dataDir()
	os.MkdirAll(dir, 0o700)
	tmp, err := os.CreateTemp(dir, "ffmpeg-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	dctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	stDlSet("", "Downloading ffmpeg from "+src.name)
	resp, err := ffGet(dctx, url)
	if err != nil {
		tmp.Close()
		return err
	}
	defer resp.Body.Close()
	stMu.Lock()
	stDlTotal = resp.ContentLength
	stMu.Unlock()
	h := sha256.New()
	var stalled atomic.Bool
	idle := time.AfterFunc(60*time.Second, func() { stalled.Store(true); cancel() })
	n, err := io.Copy(stProgW{io.MultiWriter(tmp, h), func() { idle.Reset(60 * time.Second) }}, io.LimitReader(resp.Body, 400<<20+1))
	if err == nil && n > 400<<20 {
		err = errors.New("the download is larger than expected")
	}
	idle.Stop()
	if e := tmp.Close(); err == nil {
		err = e
	}
	if stalled.Load() {
		err = errors.New("the download stopped for a minute: check the internet connection")
	}
	if err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(sha) {
		return errChecksum
	}
	stDlSet("", "Unpacking")
	return ffUnzip(tmp.Name(), filepath.Join(dir, "ffmpeg.exe"))
}

func ffUnzip(zipPath, dst string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), "/bin/ffmpeg.exe") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		part := dst + ".part"
		out, err := os.Create(part)
		if err == nil {
			_, err = io.Copy(out, rc)
			if e := out.Close(); err == nil {
				err = e
			}
		}
		rc.Close()
		if err == nil {
			err = os.Rename(part, dst)
		}
		if err != nil {
			os.Remove(part)
		}
		return err
	}
	return errors.New("ffmpeg.exe not found in the archive")
}

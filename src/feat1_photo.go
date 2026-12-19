package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type f1PhotoOffer struct {
	fileID, name string
	size         int64
	msg          int64
	seq          int
}

var (
	f1PhotoMu     sync.Mutex
	f1PhotoOffers = map[string]f1PhotoOffer{}
	f1PhotoSeq    int
	f1PhotoGet    = func(fileID, dst string) error {
		_, err := downloadToFile(context.Background(), fileID, dst, nil)
		return err
	}
	f1PhotoSet = clipSetImage
)

func init() { extButtons["ph"] = f1PhotoButton }

func f1PhotoCleanup() {
	m, _ := filepath.Glob(filepath.Join(filesDir, "photo-clip-*"))
	for _, p := range m {
		os.Remove(p)
	}
}

func photoOffer(chatID int64, fileID, name string, size int64) {
	f1PhotoMu.Lock()
	f1PhotoSeq++
	tok := strconv.Itoa(f1PhotoSeq)
	f1PhotoOffers[tok] = f1PhotoOffer{fileID: fileID, name: name, size: size, seq: f1PhotoSeq}
	for len(f1PhotoOffers) > 30 {
		oldK, oldS := "", f1PhotoSeq+1
		for k, o := range f1PhotoOffers {
			if o.seq < oldS {
				oldK, oldS = k, o.seq
			}
		}
		delete(f1PhotoOffers, oldK)
	}
	f1PhotoMu.Unlock()
	kb := kbJSON(kbRows{{btn("📋 Clipboard", "ph:cp:"+tok), btn("💾 Save", "ph:sv:"+tok), btn("✖ Cancel", "ph:x:"+tok)}})
	safeGo(func() {
		id := sendHold(chatID, "🖼 <b>Photo</b>: what to do with it?", kb)
		f1PhotoMu.Lock()
		if o, ok := f1PhotoOffers[tok]; ok {
			o.msg = id
			f1PhotoOffers[tok] = o
		}
		f1PhotoMu.Unlock()
	})
}

func f1PhotoButton(chatID int64, rest string) string {
	op, tok, _ := strings.Cut(rest, ":")
	f1PhotoMu.Lock()
	o, ok := f1PhotoOffers[tok]
	delete(f1PhotoOffers, tok)
	f1PhotoMu.Unlock()
	if !ok {
		return "this offer has expired"
	}
	if o.msg != 0 {
		delMsg(chatID, o.msg)
	}
	switch op {
	case "cp":
		safeGo(func() { clipFromPhoto(chatID, o.fileID) })
		return "downloading…"
	case "sv":
		fileOffer(chatID, incoming{fileID: o.fileID, name: o.name, size: o.size}, cwd)
		fileOfferFlush(chatID)
		return ""
	}
	panelFollow(chatID)
	return "ok"
}

func clipFromPhoto(chatID int64, fileID string) {
	post(chatID, f1PhotoToClip(fileID), "")
}

func f1PhotoToClip(fileID string) string {
	os.MkdirAll(filesDir, 0o700)
	p := filepath.Join(filesDir, "photo-clip-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	defer os.Remove(p)
	if err := f1PhotoGet(fileID, p); err != nil {
		return "Could not download: " + esc(err.Error())
	}
	if err := f1PhotoSet(p); err != nil {
		return "Could not put it in the clipboard: " + esc(err.Error())
	}
	return "📋 The picture is in the PC clipboard"
}

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var trPartSize int64 = 49 << 20

var (
	trSem    = make(chan struct{}, 2)
	trMu     sync.Mutex
	trReg    = map[int]*Transfer{}
	trSeq    int
	trClient = &http.Client{}

	trIdleD    = 90 * time.Second
	trWaitD    = 5 * time.Minute
	trFailKeep = time.Hour

	trStageRoot = func() string { return filepath.Join(dataDir(), "incoming") }
)

var errTrIdle = errors.New("no data for too long: the connection is stuck")

type trIdle struct {
	t *time.Timer
	d time.Duration
}

func (i *trIdle) touch()                   { i.t.Reset(i.d) }
func (i *trIdle) touchFor(d time.Duration) { i.t.Reset(d) }

func trWithIdle(parent context.Context, d time.Duration) (context.Context, *trIdle, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	i := &trIdle{d: d}
	i.t = time.AfterFunc(d, func() { cancel(errTrIdle) })
	return ctx, i, func() { i.t.Stop(); cancel(nil) }
}

func trErr(ctx context.Context, err error) error {
	if err != nil && errors.Is(context.Cause(ctx), errTrIdle) {
		return errTrIdle
	}
	return err
}

type Transfer struct {
	ID          int
	Kind, Name  string
	Total       int64
	Done        atomic.Int64
	Part, Parts int
	ctx         context.Context
	cancel      context.CancelFunc
	msgID       int64
	chatID      int64
	started     time.Time
	sum         string
	speed       float64
	waiting     atomic.Bool
	mu          sync.Mutex
	status      string
	state       string
	fails       int
	work        func(context.Context, *Transfer) error
}

func trBar(pct, width int) string {
	f := min(max(pct, 0), 100) * width / 100
	return strings.Repeat("█", f) + strings.Repeat("░", width-f)
}

func trEMA(prev, sample, dt, tau float64) float64 {
	if prev == 0 {
		return sample
	}
	return prev + (1-math.Exp(-dt/tau))*(sample-prev)
}

func trETA(remaining int64, speed float64, elapsed time.Duration) (time.Duration, bool) {
	if elapsed < 3*time.Second || speed <= 0 {
		return 0, false
	}
	return time.Duration(float64(remaining) / speed * float64(time.Second)), true
}

func trDur(d time.Duration) string {
	s := int(d.Seconds() + 0.5)
	if s < 60 {
		return fmt.Sprintf("%d s", s)
	}
	return fmt.Sprintf("%d m %d s", s/60, s%60)
}

func trMB(n int64) string { return fmt.Sprintf("%.1f", float64(n)/(1<<20)) }

type trCounter struct {
	ctx  context.Context
	r    io.Reader
	t    *Transfer
	n    int64
	size int64
	idle *trIdle
}

func (c *trCounter) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	k, err := c.r.Read(p)
	c.n += int64(k)
	if c.idle != nil && k > 0 {
		if c.size > 0 && c.n >= c.size {
			c.idle.touchFor(trWaitD)
		} else {
			c.idle.touch()
		}
	}
	if c.t != nil {
		c.t.Done.Add(int64(k))
		if c.size > 0 && c.n >= c.size {
			c.t.waiting.Store(true)
		}
	}
	return k, err
}

func trNew(chatID int64, kind, name string, total int64, work func(context.Context, *Transfer) error) *Transfer {
	trMu.Lock()
	defer trMu.Unlock()
	trSeq++
	t := &Transfer{ID: trSeq, Kind: kind, Name: name, Total: total, chatID: chatID, work: work, state: "run"}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	trReg[t.ID] = t
	return t
}

func (t *Transfer) setStatus(s string) {
	t.mu.Lock()
	t.status = s
	t.mu.Unlock()
}

func (t *Transfer) setPart(n, of int) {
	t.mu.Lock()
	t.Part, t.Parts = n, of
	t.mu.Unlock()
}

func (t *Transfer) render() (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	done := t.Done.Load()
	icon := "📤"
	if t.Kind == "down" {
		icon = "📥"
	}
	title := icon + " " + esc(t.Name)
	if t.Parts > 1 {
		if t.Part > 0 {
			title += fmt.Sprintf(", part %d/%d", t.Part, t.Parts)
		} else {
			title += ", manifest"
		}
	}
	pct := 0
	if t.Total > 0 {
		pct = int(done * 100 / t.Total)
	}
	line := fmt.Sprintf("%s / %s MB", trMB(done), trMB(t.Total))
	if t.speed > 0 {
		line += fmt.Sprintf(", %s MB/s", trMB(int64(t.speed)))
		if eta, ok := trETA(t.Total-done, t.speed, time.Since(t.started)); ok {
			line += ", ~" + trDur(eta)
		}
	}
	if t.waiting.Load() {
		line = "⏳ Telegram is processing…"
	}
	if t.status != "" {
		line = t.status
	}
	kb := kbJSON([][]map[string]string{{btn("⏹ Cancel", "tr:c:"+strconv.Itoa(t.ID))}})
	return fmt.Sprintf("%s\n%s  %d%%\n%s", title, trBar(pct, 20), pct, line), kb
}

func (t *Transfer) run() error {
	t.mu.Lock()
	ctx := t.ctx
	t.state, t.speed, t.started, t.status = "run", 0, time.Now(), "⏳ Queued…"
	t.mu.Unlock()
	t.waiting.Store(false)
	if t.msgID == 0 {
		text, kb := t.render()
		t.msgID = send(t.chatID, text, kb)
	}
	var err error
	select {
	case trSem <- struct{}{}:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err == nil {
		t.mu.Lock()
		t.status, t.started = "", time.Now()
		t.mu.Unlock()
		stop, fin := make(chan struct{}), make(chan struct{})
		safeGo(func() {
			defer close(fin)
			tk := time.NewTicker(500 * time.Millisecond)
			defer tk.Stop()
			last, lastN := time.Now(), t.Done.Load()
			for {
				select {
				case <-stop:
					return
				case now := <-tk.C:
					n, dt := t.Done.Load(), now.Sub(last).Seconds()
					t.mu.Lock()
					t.speed = trEMA(t.speed, float64(n-lastN)/dt, dt, 4)
					t.mu.Unlock()
					last, lastN = now, n
					text, kb := t.render()
					editLater(t.chatID, t.msgID, text, kb)
				}
			}
		})
		err = t.work(ctx, t)
		close(stop)
		<-fin
		<-trSem
	}
	t.finish(ctx, err)
	return err
}

func (t *Transfer) finish(ctx context.Context, err error) {
	t.mu.Lock()
	name := esc(t.Name)
	done := t.Done.Load()
	t.mu.Unlock()
	var text, kb string
	if err == nil {
		t.mu.Lock()
		t.state = "done"
		t.mu.Unlock()
		trMu.Lock()
		delete(trReg, t.ID)
		trMu.Unlock()
		text = fmt.Sprintf("✅ Sent: %s (%s)", name, human(float64(t.Total)))
	} else {
		t.mu.Lock()
		t.state = "failed"
		t.mu.Unlock()
		why := esc(scrub(err.Error()))
		trMu.Lock()
		if ctx.Err() != nil {
			why = "cancelled"
			delete(trReg, t.ID)
		} else {
			t.mu.Lock()
			t.fails++
			n, keep := t.fails, trFailKeep
			t.mu.Unlock()
			time.AfterFunc(keep, func() {
				trMu.Lock()
				defer trMu.Unlock()
				t.mu.Lock()
				stale := t.fails == n && t.state == "failed"
				t.mu.Unlock()
				if stale && trReg[t.ID] == t {
					delete(trReg, t.ID)
				}
			})
		}
		trMu.Unlock()
		text = fmt.Sprintf("❌ %s\nInterrupted at %s / %s\n\n%s", name, human(float64(done)), human(float64(t.Total)), why)
		kb = kbJSON([][]map[string]string{{btn("🔁 Retry", "tr:r:"+strconv.Itoa(t.ID))}})
	}
	if !edit(t.chatID, t.msgID, text, kb) {
		post(t.chatID, text, kb)
	}
}

func trCancelChat(chatID int64) {
	trMu.Lock()
	var ts []*Transfer
	for _, t := range trReg {
		if t.chatID == chatID {
			ts = append(ts, t)
		}
	}
	trMu.Unlock()
	for _, t := range ts {
		t.mu.Lock()
		if t.state == "run" && t.cancel != nil {
			t.cancel()
		}
		t.mu.Unlock()
	}
}

func transferAction(chatID int64, act string, id int) string {
	trMu.Lock()
	t := trReg[id]
	trMu.Unlock()
	if t == nil || t.chatID != chatID {
		return "This transfer is no longer active"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case act == "c" && t.state == "run":
		t.cancel()
		return "Cancelling…"
	case act == "r" && t.state == "failed":
		t.state = "run"
		t.ctx, t.cancel = context.WithCancel(context.Background())
		safeGo(func() { t.run() })
		return "Retrying…"
	}
	return "Nothing to do"
}

type trPartInfo struct {
	N      int    `json:"n"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type trMan struct {
	V      int          `json:"v"`
	Name   string       `json:"name"`
	Size   int64        `json:"size"`
	Part   int64        `json:"part"`
	SHA256 string       `json:"sha256"`
	Parts  []trPartInfo `json:"parts"`
}

func trBuildMan(ctx context.Context, f io.Reader, name string, size int64) ([]byte, error) {
	whole := sha256.New()
	m := trMan{V: 1, Name: name, Size: size, Part: trPartSize}
	src := &trCounter{ctx: ctx, r: f}
	for n, off := 1, int64(0); off < size; n, off = n+1, off+trPartSize {
		ln := min(trPartSize, size-off)
		h := sha256.New()
		if _, err := io.CopyN(io.MultiWriter(whole, h), src, ln); err != nil {
			return nil, err
		}
		m.Parts = append(m.Parts, trPartInfo{n, ln, hex.EncodeToString(h.Sum(nil))})
	}
	m.SHA256 = hex.EncodeToString(whole.Sum(nil))
	return json.Marshal(m)
}

func trAssembleHint(base string, n int) string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("%s.%03d", base, i+1)
	}
	win := "copy /b " + strings.Join(names, "+") + " " + base
	if len([]rune(win)) > 600 {
		win = fmt.Sprintf("copy /b %s.??? %s", base, base)
	}
	return fmt.Sprintf("Assemble the file.\n\nWindows: %s\n\nmacOS or Linux: cat %s.[0-9][0-9][0-9] > %s", win, base, base)
}

func trPost(ctx context.Context, chatID int64, name, caption string, body io.Reader) (apiResp, error) {
	pr, pw := io.Pipe()
	defer pr.Close()
	w := multipart.NewWriter(pw)
	go func() {
		w.WriteField("chat_id", i64(chatID))
		if caption != "" {
			w.WriteField("caption", caption)
			w.WriteField("parse_mode", "HTML")
		}
		part, err := w.CreateFormFile("document", name)
		if err == nil {
			_, err = io.Copy(part, body)
		}
		if err == nil {
			err = w.Close()
		}
		pw.CloseWithError(err)
	}()
	req, err := http.NewRequestWithContext(ctx, "POST", api+"/sendDocument", pr)
	if err != nil {
		return apiResp{}, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := trClient.Do(req)
	if err != nil {
		pr.CloseWithError(err)
		return apiResp{}, err
	}
	defer resp.Body.Close()
	var r apiResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return apiResp{}, fmt.Errorf("Telegram returned %s", resp.Status)
	}
	return r, nil
}

func trUpload(ctx context.Context, t *Transfer, name, caption string, size int64, open func() io.Reader, track bool) error {
	for try := 0; ; try++ {
		ictx, idle, stop := trWithIdle(ctx, trIdleD)
		cr := &trCounter{ctx: ictx, r: open(), size: size, idle: idle}
		if track {
			cr.t = t
			t.waiting.Store(false)
		}
		r, err := trPost(ictx, t.chatID, name, caption, cr)
		err = trErr(ictx, err)
		stop()
		if err == nil && r.OK {
			noteTop(t.chatID, msgIDOf(r))
			return nil
		}
		if track {
			t.Done.Add(-cr.n)
		}
		if err != nil {
			return err
		}
		if r.ErrorCode != 429 || try >= 3 {
			return fmt.Errorf("Telegram: %s", r.Description)
		}
		select {
		case <-time.After(time.Duration(max(r.Parameters.RetryAfter, 1)) * time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type trUpState struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
	Man   []byte `json:"man"`
	Next  int    `json:"next"`
	Saved int64  `json:"saved"`
}

func trUpStatePath(chatID int64, path string, size, mtime int64) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%d|%d|%d", chatID, path, size, mtime, trPartSize)))
	return filepath.Join(trStageRoot(), "up-"+hex.EncodeToString(h[:])[:12]+".json")
}

func trUpStateOK(st *trUpState, path string, fi os.FileInfo, n int, now time.Time) bool {
	if st.Path != path || st.Size != fi.Size() || st.MTime != fi.ModTime().UnixNano() || now.Sub(time.Unix(st.Saved, 0)) > 24*time.Hour {
		return false
	}
	var m trMan
	return st.Next >= 0 && st.Next <= n+1 && json.Unmarshal(st.Man, &m) == nil && m.V == 1 && len(m.Parts) == n && m.Size == st.Size
}

func trLoadUpState(chatID int64, path string, fi os.FileInfo, n int) *trUpState {
	b, err := readWithBackup(trUpStatePath(chatID, path, fi.Size(), fi.ModTime().UnixNano()))
	var st trUpState
	if err != nil || json.Unmarshal(b, &st) != nil || !trUpStateOK(&st, path, fi, n, time.Now()) {
		return nil
	}
	return &st
}

func trDropUpState(chatID int64, path string, fi os.FileInfo) {
	p := trUpStatePath(chatID, path, fi.Size(), fi.ModTime().UnixNano())
	os.Remove(p)
	os.Remove(p + ".bak")
}

func trSweepStages() {
	root := trStageRoot()
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil {
			continue
		}
		age := time.Since(fi.ModTime())
		if (e.IsDir() && age > 7*24*time.Hour) || (!e.IsDir() && age > 24*time.Hour) {
			os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

func trUploadWork(chatID int64, path, caption string, size int64, n int) func(context.Context, *Transfer) error {
	base := filepath.Base(path)
	multi := n > 1
	next, man := 1, []byte(nil)
	note := ""
	var mtime0 int64
	var fi0 os.FileInfo
	if fi, err := os.Stat(path); err == nil {
		fi0, mtime0 = fi, fi.ModTime().UnixNano()
	}
	if multi {
		next = 0
		if fi0 != nil {
			if st := trLoadUpState(chatID, path, fi0, n); st != nil {
				next, man = st.Next, st.Man
				note = fmt.Sprintf("↪ Resuming from part %d/%d", max(next, 1), n)
			}
		}
	}
	save := func() {
		if multi && man != nil && fi0 != nil {
			j, _ := json.Marshal(trUpState{path, size, mtime0, man, next, time.Now().Unix()})
			os.MkdirAll(trStageRoot(), 0o700)
			atomicWrite(trUpStatePath(chatID, path, size, mtime0), j, 0o600)
		}
	}
	return func(ctx context.Context, t *Transfer) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		if fi, err := f.Stat(); err != nil || fi.Size() != size || fi.ModTime().UnixNano() != mtime0 {
			return errors.New("the file changed since the transfer started: send it again")
		}
		if multi && man == nil {
			t.setStatus("🔎 Computing SHA-256…")
			man, err = trBuildMan(ctx, f, base, size)
			t.setStatus("")
			if err != nil {
				return err
			}
			save()
		}
		if multi {
			var m trMan
			if json.Unmarshal(man, &m) == nil {
				t.setSum(m.SHA256)
			}
		}
		t.Done.Store(min(int64(max(next-1, 0))*trPartSize, size))
		if note != "" {
			t.setStatus(note)
			note = ""
		}
		last := n
		if multi {
			last = n + 1
		}
		for next <= last {
			t.setPart(min(next, n), n)
			if next == 0 {
				err = trUpload(ctx, t, base+".manifest.json", "", int64(len(man)), func() io.Reader { return bytes.NewReader(man) }, false)
			} else if next > n {
				bat := joinBat(base, n)
				cap := esc("📦 Download all the parts and this file into one folder and run assemble.bat: you get " + base + ".\n\n" + trAssembleHint(base, n))
				if len([]rune(cap)) > 1024 {
					cap = "📦 Download all the parts and this file into one folder and run assemble.bat"
				}
				err = trUpload(ctx, t, "assemble.bat", cap, int64(len(bat)), func() io.Reader { return bytes.NewReader(bat) }, false)
			} else {
				off := int64(next-1) * trPartSize
				ln := min(trPartSize, size-off)
				name, cap := base, caption
				if multi {
					name, cap = fmt.Sprintf("%s.%03d", base, next), ""
				}
				err = trUpload(ctx, t, name, cap, ln, func() io.Reader { return io.NewSectionReader(f, off, ln) }, true)
			}
			if err != nil {
				if ctx.Err() != nil && fi0 != nil {
					trDropUpState(chatID, path, fi0)
				}
				return err
			}
			next++
			save()
			t.setStatus("")
		}
		if fi0 != nil {
			trDropUpState(chatID, path, fi0)
		}
		return nil
	}
}

func (t *Transfer) setSum(s string) {
	t.mu.Lock()
	t.sum = s
	t.mu.Unlock()
}

func trHashFile(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, &trCounter{ctx: ctx, r: f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sendFileProgress(chatID int64, path, caption string) error {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		sendText(chatID, "no such file: "+path)
		return errors.New("no file")
	}
	n := int(max(1, (fi.Size()+trPartSize-1)/trPartSize))
	if mtReady() && fi.Size() > mtMaxFile {
		flushOutbox()
		work := trBigPiecesWork(path, caption, fi.Size(), fi.ModTime().UnixNano())
		if n <= 999 {
			big, parts := work, false
			work = func(ctx context.Context, t *Transfer) error {
				if parts {
					return trUploadWork(chatID, path, caption, fi.Size(), n)(ctx, t)
				}
				err := big(ctx, t)
				if !errors.Is(err, errBigFirst) || ctx.Err() != nil {
					return err
				}
				logf("MTProto: %v — sending in parts", err)
				post(t.chatID, "ℹ️ Could not send it in big pieces.\nSending in parts, with assemble.bat.\n\n<i>"+esc(trunc(scrub(err.Error()), 160))+"</i>", "")
				t.Done.Store(0)
				parts = true
				return trUploadWork(chatID, path, caption, fi.Size(), n)(ctx, t)
			}
		}
		err := trNew(chatID, "up", filepath.Base(path), fi.Size(), work).run()
		if err == nil {
			panelFollowFile(chatID)
		}
		return err
	}
	if n > 999 {
		err := fmt.Errorf("%s — %s: more than 999 parts, pack it with /zip", filepath.Base(path), human(float64(fi.Size())))
		sendText(chatID, err.Error())
		return err
	}
	flushOutbox()
	work := trUploadWork(chatID, path, caption, fi.Size(), n)
	if n > 1 && mtReady() {
		split, parts := work, false
		work = func(ctx context.Context, t *Transfer) error {
			if parts {
				return split(ctx, t)
			}
			err := mtUpload(ctx, t.chatID, path, caption, func(done, _ int64) { t.Done.Store(done) })
			if err == nil || ctx.Err() != nil {
				return err
			}
			var se *mtSendError
			if errors.As(err, &se) {
				return fmt.Errorf("the send reply was lost: check the chat, the file may have arrived (%v)", se.err)
			}
			logf("MTProto: %v — sending in parts", err)
			post(t.chatID, "ℹ️ Could not send it as one file.\nSending in parts, with assemble.bat.\n\n<i>"+esc(trunc(scrub(err.Error()), 160))+"</i>", "")
			t.Done.Store(0)
			parts = true
			return split(ctx, t)
		}
	}
	err = trNew(chatID, "up", filepath.Base(path), fi.Size(), work).run()
	if err == nil {
		panelFollowFile(chatID)
	}
	return err
}

func trGetFileErr(r apiResp) error {
	d := strings.ToLower(r.Description)
	switch {
	case strings.Contains(d, "too big"):
		return errors.New("the file is over 20 MB: the Bot API does not serve such files")
	case r.Description != "":
		return errors.New("Telegram: " + r.Description)
	case !r.OK:
		return errors.New("no reply from Telegram to getFile (check the internet connection)")
	}
	return errors.New("Telegram did not return a file path")
}

func downloadToFile(ctx context.Context, fileID, dst string, t *Transfer) (int64, error) {
	r := apiCall("getFile", map[string]string{"file_id": fileID})
	var f struct {
		FilePath string `json:"file_path"`
	}
	json.Unmarshal(r.Result, &f)
	if !r.OK || f.FilePath == "" {
		return 0, trGetFileErr(r)
	}
	ictx, idle, stop := trWithIdle(ctx, trIdleD)
	defer stop()
	req, err := http.NewRequestWithContext(ictx, "GET", fileBase+token+"/"+f.FilePath, nil)
	if err != nil {
		return 0, errors.New(scrub(err.Error()))
	}
	resp, err := trClient.Do(req)
	if err != nil {
		return 0, errors.New(scrub(trErr(ictx, err).Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("Telegram returned %s", resp.Status)
	}
	out, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, &trCounter{ctx: ictx, r: resp.Body, t: t, idle: idle})
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && resp.ContentLength >= 0 && n != resp.ContentLength {
		err = fmt.Errorf("received %d of %d bytes", n, resp.ContentLength)
	}
	if err != nil {
		os.Remove(dst)
		return n, errors.New(scrub(trErr(ictx, err).Error()))
	}
	return n, nil
}

var (
	trAsmMu  sync.Mutex
	trAsmMsg = map[string]int64{}
	trPartRe = trPartName{}

	trSweepOnce sync.Once
)

func trStage(chatID int64, base string) string {
	h := sha256.Sum256([]byte(strconv.FormatInt(chatID, 10) + "\x00" + base))
	dir := filepath.Join(trStageRoot(), hex.EncodeToString(h[:])[:12])
	return dir
}

func incomingPart(chatID int64, name, fileID string, size int64, dir string) bool {
	name = safeFileName(name)
	base, leaf := "", ""
	if b, ok := strings.CutSuffix(name, ".manifest.json"); ok {
		base, leaf = b, "manifest.json"
	} else if m := trPartRe.FindStringSubmatch(name); m != nil && m[2] != "000" {
		base, leaf = m[1], m[2]
	}
	if base == "" || base == "." || base == ".." {
		return false
	}
	if size > 20<<20 && !mtReady() {
		post(chatID, fmt.Sprintf("\"%s\" (%s) is over 20 MB.\nSplit it into parts of at most 19 MB.", esc(name), human(float64(size))), "")
		return true
	}
	trSweepOnce.Do(trSweepStages)
	stage := trStage(chatID, base)
	err := os.MkdirAll(stage, 0o700)
	var tmp string
	if err == nil {
		var tf *os.File
		if tf, err = os.CreateTemp(stage, "dl-*.tmp"); err == nil {
			tmp = tf.Name()
			tf.Close()
			if size > 20<<20 {
				_, err = mtDownloadUI(chatID, incoming{name: name, fileID: fileID, size: size}, tmp)
			} else {
				_, err = downloadToFile(context.Background(), fileID, tmp, nil)
			}
		}
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(stage, leaf))
	}
	if err != nil {
		post(chatID, "could not accept \""+esc(name)+"\": "+esc(scrub(err.Error())), "")
		return true
	}
	trAsmMu.Lock()
	defer trAsmMu.Unlock()
	trAssemble(chatID, base, dir, false)
	return true
}

func joinParts(chatID int64, base, dir string) error {
	base = safeFileName(base)
	trAsmMu.Lock()
	defer trAsmMu.Unlock()
	if _, err := os.Stat(trStage(chatID, base)); err != nil {
		err := fmt.Errorf("parts %s.001… not found: send them first", base)
		post(chatID, esc(err.Error()), "")
		return err
	}
	return trAssemble(chatID, base, dir, true)
}

func trScan(stage string) (*trMan, map[int]int64) {
	have := map[int]int64{}
	var man *trMan
	if b, err := os.ReadFile(filepath.Join(stage, "manifest.json")); err == nil {
		var m trMan
		if json.Unmarshal(b, &m) == nil && m.V == 1 && len(m.Parts) > 0 && len(m.Parts) <= 999 {
			man = &m
		}
	}
	for n := 1; n <= 999; n++ {
		if fi, err := os.Stat(filepath.Join(stage, fmt.Sprintf("%03d", n))); err == nil {
			have[n] = fi.Size()
		}
	}
	return man, have
}

func trAssemble(chatID int64, base, dir string, force bool) error {
	stage := trStage(chatID, base)
	if _, err := os.Stat(stage); err != nil {
		return nil
	}
	man, have := trScan(stage)
	got, total := len(have), 0
	if man != nil {
		total, got = len(man.Parts), 0
		for i, p := range man.Parts {
			if s, ok := have[i+1]; ok && s == p.Size {
				got++
			}
		}
	}
	complete := man != nil && got == total
	if !complete && !force {
		text := fmt.Sprintf("📥 %s\nParts received: %d\n\nNo manifest yet.\nAfter the last part, send /join %s\n\n<i>Is this an ordinary file, not a part?\nSend it in a zip, and it will be saved as is.</i>", esc(base), got, esc(base))
		if man != nil {
			text = fmt.Sprintf("📥 %s\n%d/%d parts\n%s  %d%%", esc(base), got, total, trBar(got*100/total, 20), got*100/total)
		}
		if id := trAsmMsg[stage]; id != 0 {
			editLater(chatID, id, text, "")
		} else {
			trAsmMsg[stage] = send(chatID, text, "")
		}
		return nil
	}
	target, err := trJoin(base, dir, stage, man, have)
	text := "✅ Assembled: <code>" + esc(target) + "</code>"
	if err != nil {
		text = "❌ " + esc(base) + ": " + esc(scrub(err.Error()))
	} else {
		if fi, serr := os.Stat(target); serr == nil {
			text += fmt.Sprintf(" (%s)", human(float64(fi.Size())))
		}
		if man != nil {
			text += ", SHA-256 ✓ " + man.SHA256[:min(12, len(man.SHA256))] + "…"
		} else {
			text += ", without SHA-256 verification"
		}
		os.RemoveAll(stage)
	}
	if id := trAsmMsg[stage]; id == 0 || !edit(chatID, id, text, "") {
		post(chatID, text, "")
	}
	if err == nil {
		delete(trAsmMsg, stage)
	}
	return err
}

func trJoin(base, dir, stage string, man *trMan, have map[int]int64) (string, error) {
	k := len(have)
	if man != nil {
		k = len(man.Parts)
	}
	for i := 1; i <= k; i++ {
		if _, ok := have[i]; !ok {
			return "", fmt.Errorf("part %03d is missing", i)
		}
	}
	if k == 0 {
		return "", errors.New("no parts")
	}
	var target string
	for i := 0; ; i++ {
		target = filepath.Join(dir, base)
		if i > 0 {
			ext := filepath.Ext(base)
			target = filepath.Join(dir, strings.TrimSuffix(base, ext)+" ("+strconv.Itoa(i)+")"+ext)
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			f.Close()
			break
		}
		if !os.IsExist(err) || i > 999 {
			return "", err
		}
	}
	partPath := ""
	fail := func(err error) (string, error) {
		if partPath != "" {
			os.Remove(partPath)
		}
		os.Remove(target)
		return "", err
	}
	old, _ := filepath.Glob(filepath.Join(dir, ".remotool-*.part"))
	for _, p := range old {
		if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
			os.Remove(p)
		}
	}
	out, err := os.CreateTemp(dir, ".remotool-*.part")
	if err != nil {
		return fail(err)
	}
	partPath = out.Name()
	whole := sha256.New()
	for i := 1; i <= k; i++ {
		pf, err := os.Open(filepath.Join(stage, fmt.Sprintf("%03d", i)))
		if err != nil {
			out.Close()
			return fail(err)
		}
		ph := sha256.New()
		_, err = io.Copy(io.MultiWriter(out, whole, ph), pf)
		pf.Close()
		if err != nil {
			out.Close()
			return fail(err)
		}
		if man != nil && hex.EncodeToString(ph.Sum(nil)) != man.Parts[i-1].SHA256 {
			out.Close()
			os.Remove(filepath.Join(stage, fmt.Sprintf("%03d", i)))
			return fail(fmt.Errorf("part %03d is corrupted, send it again", i))
		}
	}
	if err := out.Close(); err != nil {
		return fail(err)
	}
	if man != nil && hex.EncodeToString(whole.Sum(nil)) != man.SHA256 {
		return fail(errors.New("the whole-file SHA-256 does not match"))
	}
	if err := os.Rename(partPath, target); err != nil {
		return fail(err)
	}
	return target, nil
}

type trPartName struct{}

func (trPartName) FindStringSubmatch(s string) []string {
	i := len(s) - 4
	if i < 1 || s[i] != '.' {
		return nil
	}
	for _, c := range s[i+1:] {
		if c < '0' || c > '9' {
			return nil
		}
	}
	return []string{s, s[:i], s[i+1:]}
}

var errBigFirst = errors.New("the first big piece could not be sent")

var mtUploadPiece = mtUploadRange

var trStat = os.Stat

func trBigPiecesWork(path, caption string, size, mtime int64) func(ctx context.Context, t *Transfer) error {
	base := filepath.Base(path)
	n := int((size + mtMaxFile - 1) / mtMaxFile)
	done := 0
	return func(ctx context.Context, t *Transfer) error {
		t.Done.Store(int64(done) * mtMaxFile)
		for i := done; i < n; i++ {
			if fi, err := trStat(path); err != nil || fi.Size() != size || fi.ModTime().UnixNano() != mtime {
				return errors.New("the file changed since the transfer started: send it again")
			}
			off := int64(i) * mtMaxFile
			ln := min(mtMaxFile, size-off)
			t.setPart(i+1, n)
			cap := ""
			if i == 0 {
				cap = caption
			}
			if err := mtUploadPiece(ctx, t.chatID, path, fmt.Sprintf("%s.%03d", base, i+1), cap, off, ln,
				func(done, _ int64) { t.Done.Store(off + done) }); err != nil {
				var se *mtSendError
				if done == 0 && !errors.As(err, &se) && ctx.Err() == nil {
					return fmt.Errorf("%w: %v", errBigFirst, err)
				}
				return err
			}
			done = i + 1
		}
		bat := joinBat(base, n)
		hint := esc("📦 Download all the parts and this file into one folder and run assemble.bat: you get " + base + ".\n\n" + trAssembleHint(base, n))
		if len([]rune(hint)) > 1024 {
			hint = "📦 Download all the parts and this file into one folder and run assemble.bat"
		}
		return trUpload(ctx, t, "assemble.bat", hint, int64(len(bat)), func() io.Reader { return bytes.NewReader(bat) }, false)
	}
}

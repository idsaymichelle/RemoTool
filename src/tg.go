package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

type Chat struct {
	ID int64 `json:"id"`
}

type Entity struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	Language string `json:"language"`
}

type FileObj struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	FileSize int64  `json:"file_size"`
	Duration int    `json:"duration,omitempty"`
}

type Message struct {
	PinnedMessage   *Message  `json:"pinned_message"`
	MessageID       int64     `json:"message_id"`
	Date            int64     `json:"date"`
	From            *User     `json:"from"`
	Chat            Chat      `json:"chat"`
	Text            string    `json:"text"`
	Caption         string    `json:"caption"`
	Entities        []Entity  `json:"entities"`
	CaptionEntities []Entity  `json:"caption_entities"`
	Document        *FileObj  `json:"document"`
	Video           *FileObj  `json:"video"`
	Animation       *FileObj  `json:"animation"`
	Audio           *FileObj  `json:"audio"`
	Voice           *FileObj  `json:"voice"`
	VideoNote       *FileObj  `json:"video_note"`
	Sticker         *FileObj  `json:"sticker"`
	Photo           []FileObj `json:"photo"`
	ReplyTo         *Message  `json:"reply_to_message"`
	ReplyMarkup     *struct {
		InlineKeyboard [][]struct {
			Text string `json:"text"`
			Data string `json:"callback_data"`
		} `json:"inline_keyboard"`
	} `json:"reply_markup"`
}

type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message"`
	EditedMessage *Message       `json:"edited_message"`
	CallbackQuery *CallbackQuery `json:"callback_query"`
}

type apiResp struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

var (
	httpClient = &http.Client{Timeout: 65 * time.Second}
	apiClient  = &http.Client{Timeout: 20 * time.Second}
)

func idempotent(method string) bool {
	return !strings.HasPrefix(method, "send") && method != "copyMessage" && method != "forwardMessage"
}

func notSent(err error) bool {
	var oe *net.OpError
	return errors.As(err, &oe) && oe.Op == "dial"
}

func apiCall(method string, params map[string]string) apiResp {
	form := url.Values{}
	for k, v := range params {
		if k != holdKey && k != edKey {
			form.Set(k, v)
		}
	}
	var r apiResp
	for attempt := 0; attempt < 3; attempt++ {
		c := apiClient
		if method == "getUpdates" {
			c = httpClient
		}
		ctx, cancel := context.WithCancel(context.Background())
		if method == "getUpdates" {
			pollCancel.Store(&cancel)
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", api+"/"+method, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := c.Do(req)
		if method == "getUpdates" {
			pollCancel.Store(nil)
		}
		if err != nil && ctx.Err() != nil {
			cancel()
			return apiResp{ErrorCode: -1, Description: "aborted"}
		}
		if err != nil {
			cancel()
			logf("api %s (attempt %d): %s", method, attempt+1, scrub(err.Error()))
			r = apiResp{Description: scrub(err.Error())}
			if !idempotent(method) && !notSent(err) {
				return r
			}
			if attempt < 2 {
				time.Sleep(2 * time.Second)
			}
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		r = apiResp{}
		if json.Unmarshal(body, &r) != nil {
			r = apiResp{ErrorCode: resp.StatusCode, Description: fmt.Sprintf("Telegram answered HTTP %d", resp.StatusCode)}
		}
		if ra := r.Parameters.RetryAfter; r.ErrorCode == 429 && ra > 0 && method != "getUpdates" && method != "answerCallbackQuery" && attempt < 2 {
			if ra > 30 {
				logf("api %s: 429, retry_after %d s: waiting %d", method, ra, min(ra, 60))
			}
			time.Sleep(time.Duration(min(ra, 60)) * time.Second)
			continue
		}
		if r.OK && strings.HasPrefix(method, "send") && method != "sendChatAction" {
			if id, err := strconv.ParseInt(params["chat_id"], 10, 64); err == nil {
				noteTop(id, msgIDOf(r))
				if params[holdKey] == "" {
					panelFollow(id)
				}
			}
		}
		return r
	}
	return r
}

var (
	chatTopMu sync.Mutex
	chatTop   = map[int64]int64{}
)

func noteTop(chatID, msgID int64) {
	if msgID == 0 {
		return
	}
	chatTopMu.Lock()
	if msgID > chatTop[chatID] {
		chatTop[chatID] = msgID
	}
	chatTopMu.Unlock()
}

func topOf(chatID int64) int64 {
	chatTopMu.Lock()
	defer chatTopMu.Unlock()
	return chatTop[chatID]
}

func i64(n int64) string { return strconv.FormatInt(n, 10) }

func msgIDOf(r apiResp) int64 {
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	json.Unmarshal(r.Result, &m)
	return m.MessageID
}

var scrubTok atomic.Value

func setToken(t string) {
	token = t
	scrubTok.Store(t)
}

func scrub(s string) string {
	if t, _ := scrubTok.Load().(string); t != "" {
		s = strings.ReplaceAll(s, t, "***")
	}
	return s
}

func kbJSON(rows [][]map[string]string) string {
	if rows == nil {
		return ""
	}
	clean := [][]map[string]string{}
	for _, row := range rows {
		var r []map[string]string
		for _, b := range row {
			if d, ok := b["callback_data"]; ok {
				b = maps.Clone(b)
				b["callback_data"] = pcTag(d)
			}
			if len(b["callback_data"]) <= 64 {
				r = append(r, b)
			} else {
				logf("button \"%s\" removed: callback_data %d bytes > 64", b["text"], len(b["callback_data"]))
			}
		}
		if len(r) > 0 {
			clean = append(clean, r)
		}
	}
	b, _ := json.Marshal(map[string]any{"inline_keyboard": clean})
	return string(b)
}

func btn(text, data string) map[string]string {
	return map[string]string{"text": text, "callback_data": data}
}

func btnStyle(text, data, style string) map[string]string {
	return map[string]string{"text": text, "callback_data": data, "style": style}
}

const noPreview = `{"is_disabled":true}`

type outJob struct {
	method string
	params map[string]string
	reply  chan apiResp
}

var (
	outQ, fastQ chan outJob
	outOnce     sync.Once
	outPending  atomic.Int64

	coalMu   sync.Mutex
	coalPend = map[coalKey]outJob{}
	coalLast = map[coalKey]time.Time{}
)

const editGap = 2 * time.Second

func startOutbox() {
	outOnce.Do(func() {
		outQ, fastQ = make(chan outJob, 1024), make(chan outJob, 256)
		worker := func(q chan outJob, count bool) {
			for j := range q {
				var r apiResp
				if j.method != "" && !edStale(j.params) {
					r = apiCall(j.method, j.params)
				} else if j.method != "" {
					r = apiResp{OK: true}
				}
				if count {
					outPending.Add(-1)
				}
				if j.reply != nil {
					j.reply <- r
				}
			}
		}
		safeGo(func() { worker(outQ, true) })
		safeGo(func() { worker(fastQ, false) })
		safeGo(coalesceLoop)
	})
}

func enqueue(q *chan outJob, method string, p map[string]string, wait bool) apiResp {
	reply := push(q, method, p, wait)
	if reply == nil {
		return apiResp{OK: true}
	}
	return <-reply
}

func push(q *chan outJob, method string, p map[string]string, wait bool) chan apiResp {
	startOutbox()
	j := outJob{method: method, params: p}
	if wait {
		j.reply = make(chan apiResp, 1)
	}
	if *q == outQ {
		outPending.Add(1)
	}
	ch := *q
	ovMu.Lock()
	if !ovRun[ch] {
		select {
		case ch <- j:
			ovMu.Unlock()
			return j.reply
		default:
		}
	}
	ovQ[ch] = append(ovQ[ch], j)
	start := !ovRun[ch]
	ovRun[ch] = true
	ovMu.Unlock()
	if start {
		safeGo(func() { ovDrain(ch) })
	}
	return j.reply
}

var (
	ovMu  sync.Mutex
	ovQ   = map[chan outJob][]outJob{}
	ovRun = map[chan outJob]bool{}
)

func ovDrain(ch chan outJob) {
	for {
		ovMu.Lock()
		l := ovQ[ch]
		if len(l) == 0 {
			delete(ovQ, ch)
			delete(ovRun, ch)
			ovMu.Unlock()
			return
		}
		j := l[0]
		ovQ[ch] = l[1:]
		ovMu.Unlock()
		ch <- j
	}
}

func flushOutbox() {
	enqueue(&outQ, "", nil, true)
	enqueue(&fastQ, "", nil, true)
}

var coalWake = make(chan struct{}, 1)

func coalesceLoop() {
	t := time.NewTimer(time.Hour)
	t.Stop()
	for {
		<-coalWake
		t.Reset(250 * time.Millisecond)
		<-t.C
		for {
			wait, more := coalFlush(time.Now())
			if !more {
				break
			}
			t.Reset(wait)
			<-t.C
		}
	}
}

func coalFlush(now time.Time) (time.Duration, bool) {
	coalMu.Lock()
	defer coalMu.Unlock()
	wait := editGap
	for id, j := range coalPend {
		if d := editGap - now.Sub(coalLast[id]); d > 0 {
			wait = min(wait, d)
			continue
		}
		push(&outQ, j.method, j.params, false)
		coalLast[id] = now
		delete(coalPend, id)
	}
	if len(coalLast) > 500 {
		for id, t := range coalLast {
			if now.Sub(t) > time.Minute {
				delete(coalLast, id)
			}
		}
	}
	return max(wait, 20*time.Millisecond), len(coalPend) > 0
}

func msgParams(chatID int64, html, kb string) map[string]string {
	p := map[string]string{"chat_id": i64(chatID), "parse_mode": "HTML", "text": html, "link_preview_options": noPreview}
	if kb != "" {
		p["reply_markup"] = kb
	}
	return p
}

func send(chatID int64, html, kb string) int64 {
	return msgIDOf(enqueue(&outQ, "sendMessage", msgParams(chatID, html, kb), true))
}

func post(chatID int64, html, kb string) {
	enqueue(&outQ, "sendMessage", msgParams(chatID, html, kb), false)
}

const holdKey = "_hold"

func postHold(chatID int64, html, kb string) {
	p := msgParams(chatID, html, kb)
	p[holdKey] = "1"
	enqueue(&outQ, "sendMessage", p, false)
}

func sendHold(chatID int64, html, kb string) int64 {
	p := msgParams(chatID, html, kb)
	p[holdKey] = "1"
	return msgIDOf(enqueue(&outQ, "sendMessage", p, true))
}

func sendAsync(chatID int64, html, kb string, protect bool, got func(id int64)) {
	sendAsyncR(chatID, html, kb, protect, func(r apiResp) { got(msgIDOf(r)) })
}

func sendAsyncR(chatID int64, html, kb string, protect bool, got func(r apiResp)) {
	p := msgParams(chatID, html, kb)
	reply := push(&outQ, "sendMessage", p, true)
	asyncWG.Add(1)
	safeGo(func() { defer asyncWG.Done(); got(<-reply) })
}

var asyncWG sync.WaitGroup

type coalKey struct{ chat, msg int64 }

func edit(chatID, id int64, html, kb string) bool {
	p := msgParams(chatID, html, kb)
	p["message_id"] = i64(id)
	coalMu.Lock()
	delete(coalPend, coalKey{chatID, id})
	reply := push(&outQ, "editMessageText", p, true)
	coalMu.Unlock()
	r := <-reply
	return r.OK || strings.Contains(r.Description, "not modified")
}

func editAsync(chatID, id int64, html, kb string, got func(apiResp)) {
	p := msgParams(chatID, html, kb)
	p["message_id"] = i64(id)
	edMu.Lock()
	edSeq++
	p[edKey] = strconv.FormatUint(edSeq, 10)
	edLast[p["chat_id"]+":"+p["message_id"]] = p[edKey]
	edMu.Unlock()
	coalMu.Lock()
	delete(coalPend, coalKey{chatID, id})
	reply := push(&outQ, "editMessageText", p, true)
	coalMu.Unlock()
	asyncWG.Add(1)
	safeGo(func() { defer asyncWG.Done(); got(<-reply) })
}

const edKey = "_ed"

var (
	edMu   sync.Mutex
	edSeq  uint64
	edLast = map[string]string{}
)

func edStale(p map[string]string) bool {
	n := p[edKey]
	if n == "" {
		return false
	}
	k := p["chat_id"] + ":" + p["message_id"]
	edMu.Lock()
	defer edMu.Unlock()
	if edLast[k] != n {
		return true
	}
	delete(edLast, k)
	return false
}

func editLater(chatID, id int64, html, kb string) {
	p := msgParams(chatID, html, kb)
	p["message_id"] = i64(id)
	coalMu.Lock()
	coalPend[coalKey{chatID, id}] = outJob{method: "editMessageText", params: p}
	coalMu.Unlock()
	startOutbox()
	select {
	case coalWake <- struct{}{}:
	default:
	}
}

func typing(chatID int64) {
	enqueue(&fastQ, "sendChatAction", map[string]string{"chat_id": i64(chatID), "action": "typing"}, false)
}

func toast(cbID, text string) {
	enqueue(&fastQ, "answerCallbackQuery", map[string]string{"callback_query_id": cbID, "text": text}, false)
}

const maxPre = 3500

func sendText(chatID int64, text string) {
	if strings.TrimSpace(text) == "" {
		text = "(empty output)"
	}
	if utf8.RuneCountInString(text) <= maxPre {
		post(chatID, "<pre>"+esc(text)+"</pre>", "")
		return
	}
	safeGo(func() {
		f, err := os.CreateTemp(filesDir, "output-*.txt")
		if err != nil {
			post(chatID, "error: "+esc(err.Error()), "")
			return
		}
		_, werr := f.WriteString(text)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(f.Name())
			post(chatID, "error: "+esc(werr.Error()), "")
			return
		}
		if sendFile("sendDocument", "document", chatID, f.Name(), "full output") == nil {
			os.Remove(f.Name())
		} else {
			tmpRemoveLater(f.Name())
		}
	})
}

const maxUpload = 50 << 20

var fileClient = &http.Client{Timeout: 10 * time.Minute}

func sendFile(method, field string, chatID int64, path, caption string) error {
	if method == "sendDocument" {
		return sendFileProgress(chatID, path, caption)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		sendText(chatID, "no such file: "+path)
		return errors.New("no file")
	}
	if fi.Size() > maxUpload {
		err := fmt.Errorf("%s — %s, over 50 MB: the Bot API will not send that much. Pack it with /zip or split the file",
			filepath.Base(path), human(float64(fi.Size())))
		sendText(chatID, err.Error())
		return err
	}
	flushOutbox()
	if method == "sendPhoto" && fi.Size() > 10<<20 {
		method, field = "sendDocument", "document"
	}
	once := func() (apiResp, error) {
		f, err := os.Open(path)
		if err != nil {
			return apiResp{}, err
		}
		defer f.Close()
		pr, pw := io.Pipe()
		w := multipart.NewWriter(pw)
		go func() {
			w.WriteField("chat_id", i64(chatID))
			if caption != "" {
				w.WriteField("caption", caption)
				w.WriteField("parse_mode", "HTML")
			}
			part, err := w.CreateFormFile(field, filepath.Base(path))
			if err == nil {
				_, err = io.Copy(part, f)
			}
			if err == nil {
				err = w.Close()
			}
			pw.CloseWithError(err)
		}()
		req, _ := http.NewRequest("POST", api+"/"+method, pr)
		req.Header.Set("Content-Type", w.FormDataContentType())
		resp, err := fileClient.Do(req)
		if err != nil {
			pr.CloseWithError(err)
			return apiResp{}, err
		}
		defer resp.Body.Close()
		var r apiResp
		body, _ := io.ReadAll(resp.Body)
		if json.Unmarshal(body, &r) != nil {
			r = apiResp{Description: fmt.Sprintf("Telegram answered HTTP %d", resp.StatusCode)}
		}
		if r.OK {
			noteTop(chatID, msgIDOf(r))
			panelFollow(chatID)
		}
		return r, nil
	}
	r, err := once()
	if err == nil && r.ErrorCode == 429 && r.Parameters.RetryAfter > 0 {
		time.Sleep(time.Duration(min(r.Parameters.RetryAfter, 60)) * time.Second)
		r, err = once()
	}
	if err != nil {
		sendText(chatID, "could not send the file: "+scrub(err.Error()))
		return err
	}
	if !r.OK {
		sendText(chatID, "Telegram rejected the file: "+r.Description)
		return errors.New(r.Description)
	}
	return nil
}

func downloadTelegramFile(fileID string) ([]byte, error) {
	r := apiCall("getFile", map[string]string{"file_id": fileID})
	var f struct {
		FilePath string `json:"file_path"`
	}
	json.Unmarshal(r.Result, &f)
	if f.FilePath == "" {
		return nil, errors.New("the file is unavailable (possibly >20 MB)")
	}
	resp, err := httpClient.Get(fileBase + token + "/" + f.FilePath)
	if err != nil {
		return nil, errors.New(scrub(err.Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Telegram returned %s", resp.Status)
	}
	return io.ReadAll(resp.Body)
}

var (
	logMu   sync.Mutex
	logRing []string
)

func logf(format string, a ...any) {
	line := time.Now().Format("01-02 15:04:05 ") + scrub(fmt.Sprintf(format, a...))
	logMu.Lock()
	logRing = append(logRing, line)
	if len(logRing) > 300 {
		logRing = logRing[len(logRing)-300:]
	}
	logMu.Unlock()
}

func lastLog(n int) string {
	logMu.Lock()
	defer logMu.Unlock()
	if n > len(logRing) {
		n = len(logRing)
	}
	if n == 0 {
		return "the log is empty"
	}
	return strings.Join(logRing[len(logRing)-n:], "\n")
}

func safeGo(fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logf("panic: %v", r)
			}
		}()
		fn()
	}()
}

func tmpRemoveLater(p string) { time.AfterFunc(30*time.Minute, func() { os.Remove(p) }) }

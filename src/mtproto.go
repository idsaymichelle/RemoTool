package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const mtLayer = 234

var (
	errMTFileRefExpired = errors.New("file reference expired: ask the sender to resend the file")
	errMTHomeChanged    = errors.New("mtproto: home DC changed, reconnecting")
	errMTPeerUnresolved = errors.New("mtproto: cannot resolve the chat peer (access_hash unknown)")
)

func mtReady() bool { return apiID != 0 && apiHash != "" }

type mtDCState struct {
	Key    []byte `json:"k"`
	Salt   int64  `json:"s"`
	Off    int64  `json:"o"`
	Authed bool   `json:"a"`
}

type mtStoreData struct {
	Tok  string             `json:"t"`
	Home int                `json:"h"`
	DC   map[int]*mtDCState `json:"d"`
}

type mtMgr struct {
	mu    sync.Mutex
	st    mtStoreData
	loded bool
	conns map[int]*mtConn
	locks map[int]*sync.Mutex
}

var mt mtMgr

func mtTokHash() string {
	h := sha256.Sum256([]byte("mt|" + token))
	return hex.EncodeToString(h[:8])
}

func mtStorePath() string { return filepath.Join(dataDir(), "mtproto.dat") }

func (m *mtMgr) load() {
	if m.loded {
		return
	}
	m.loded = true
	m.st = mtStoreData{DC: map[int]*mtDCState{}}
	if b, err := os.ReadFile(mtStorePath()); err == nil {
		var s mtStoreData
		if json.Unmarshal(cfgXor(b), &s) == nil && s.Tok == mtTokHash() && s.DC != nil {
			m.st = s
		}
	}
	m.st.Tok = mtTokHash()
	m.conns = map[int]*mtConn{}
	m.locks = map[int]*sync.Mutex{}
}

func (m *mtMgr) save() {
	j, _ := json.Marshal(m.st)
	atomicWrite(mtStorePath(), cfgXor(j), 0o600)
}

func (m *mtMgr) with(dc int, f func(s *mtDCState, st *mtStoreData)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	s := m.st.DC[dc]
	if s == nil {
		s = &mtDCState{}
		m.st.DC[dc] = s
	}
	f(s, &m.st)
	m.save()
}

func (m *mtMgr) dcLock(dc int) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	if m.locks[dc] == nil {
		m.locks[dc] = new(sync.Mutex)
	}
	return m.locks[dc]
}

func mtWrapInit(query []byte) []byte {
	var w tlWriter
	w.u32(0xda9b0d0d)
	w.i32(mtLayer)
	w.u32(0xc1cd5ea9)
	w.flags(0)
	w.i32(int32(apiID))
	w.str("RemoTool")
	w.str(runtime.GOOS)
	w.str("1.0")
	w.str("en")
	w.str("")
	w.str("en")
	w.raw(query)
	return w.b
}

func mtHelpGetConfig() []byte { var w tlWriter; w.u32(0xc4f9186b); return w.b }

const (
	mtKindMain  = 0
	mtKindMedia = 1
)

func (m *mtMgr) conn(ctx context.Context, dc int) (*mtConn, error) {
	return m.connK(ctx, dc, mtKindMain)
}

func (m *mtMgr) connK(ctx context.Context, dc, kind int) (*mtConn, error) {
	if kind != mtKindMain {
		if _, err := m.connK(ctx, dc, mtKindMain); err != nil {
			return nil, err
		}
	}
	slot := dc + kind*1000
	l := m.dcLock(slot)
	l.Lock()
	defer l.Unlock()
	m.mu.Lock()
	c := m.conns[slot]
	m.mu.Unlock()
	if c != nil && c.alive() {
		return c, nil
	}
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		c, err = m.connect(ctx, dc, attempt == 1 && kind == mtKindMain)
		var te mtTransportError
		if err == nil || !errors.As(err, &te) || attempt == 1 || kind != mtKindMain {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.conns[slot] = c
	m.mu.Unlock()
	return c, nil
}

func mtDialDC(ctx context.Context, dc int) (*mtTransport, error) {
	addrs := mtDCAddrs[dc]
	if len(addrs) == 0 {
		return nil, fmt.Errorf("mtproto: unknown DC %d", dc)
	}
	var err error
	for _, a := range addrs {
		var tr *mtTransport
		if tr, err = mtDial(ctx, net.JoinHostPort(a, "443")); err == nil {
			return tr, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, err
}

func (m *mtMgr) connect(ctx context.Context, dc int, fresh bool) (*mtConn, error) {
	tr, err := mtDialDC(ctx, dc)
	if err != nil {
		return nil, err
	}
	var s mtDCState
	m.with(dc, func(cur *mtDCState, _ *mtStoreData) { s = *cur })
	clk := &mtClock{off: s.Off}
	if fresh || len(s.Key) != 256 {
		res, err := mtHandshake(tr, clk, dc)
		if err != nil {
			tr.c.Close()
			return nil, err
		}
		s = mtDCState{Key: res.key[:], Salt: res.salt, Off: clk.offset()}
		m.with(dc, func(cur *mtDCState, _ *mtStoreData) { *cur = s })
	}
	c := mtNewConn(dc, tr, clk, s.Key, s.Salt, func(salt int64) {
		m.with(dc, func(cur *mtDCState, _ *mtStoreData) { cur.Salt = salt; cur.Off = clk.offset() })
	})
	ictx, icancel := context.WithTimeout(ctx, 30*time.Second)
	_, err = c.call(ictx, mtWrapInit(mtHelpGetConfig()))
	icancel()
	if err != nil {
		c.close(err)
		return nil, err
	}
	if !s.Authed {
		actx, cancel := context.WithTimeout(ctx, 60*time.Second)
		redirect, err := m.authorize(actx, c, dc)
		cancel()
		if err == nil && redirect != 0 {
			err = errMTHomeChanged
		}
		if err != nil {
			c.close(err)
			return nil, err
		}
		m.with(dc, func(cur *mtDCState, st *mtStoreData) { cur.Authed = true })
	}
	return c, nil
}

func (m *mtMgr) authorize(ctx context.Context, c *mtConn, dc int) (redirect int, err error) {
	var home int
	m.with(dc, func(_ *mtDCState, st *mtStoreData) { home = st.Home })
	if home == 0 || home == dc {
		var w tlWriter
		w.u32(0x67a3ff2c)
		w.i32(0)
		w.i32(int32(apiID))
		w.str(apiHash)
		w.str(token)
		_, err := c.call(ctx, w.b)
		var re *mtRPCError
		if errors.As(err, &re) {
			if n, ok := re.migrate(); ok {
				m.with(dc, func(_ *mtDCState, st *mtStoreData) { st.Home = n })
				return n, nil
			}
		}
		if err == nil {
			m.with(dc, func(_ *mtDCState, st *mtStoreData) { st.Home = dc })
		}
		return 0, err
	}
	hc, err := m.conn(ctx, home)
	if err != nil {
		return 0, err
	}
	var ex tlWriter
	ex.u32(0xe5bfffcd)
	ex.i32(int32(dc))
	res, err := hc.call(ctx, ex.b)
	if err != nil {
		return 0, err
	}
	r := &tlReader{b: res}
	if r.u32() != 0xb434e2b8 {
		return 0, errors.New("mtproto: bad exportedAuthorization")
	}
	id, data := r.i64(), r.bytes()
	if r.err != nil {
		return 0, r.err
	}
	var im tlWriter
	im.u32(0xa57a7dad)
	im.i64(id)
	im.bytes(data)
	_, err = c.call(ctx, im.b)
	return 0, err
}

func mtSleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (m *mtMgr) callDC(ctx context.Context, dc int, body []byte) ([]byte, error) {
	return m.callDCx(ctx, dc, body, true)
}

func (m *mtMgr) callDCx(ctx context.Context, dc int, body []byte, retryNet bool) ([]byte, error) {
	return m.callDCk(ctx, dc, mtKindMain, body, retryNet)
}

func (m *mtMgr) callDCk(ctx context.Context, dc, kind int, body []byte, retryNet bool) ([]byte, error) {
	var err error
	for try := 0; try < 5; try++ {
		var c *mtConn
		var res []byte
		if c, err = m.connK(ctx, dc, kind); err == nil {
			cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			res, err = c.call(cctx, body)
			cancel()
			if err == nil {
				return res, nil
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var re *mtRPCError
		if errors.As(err, &re) {
			if s, ok := re.wait(); ok {
				if !mtSleep(ctx, time.Duration(min(s, 300)+1)*time.Second) {
					return nil, ctx.Err()
				}
				continue
			}
			if re.Code == 401 && try < 2 {
				m.with(dc, func(s *mtDCState, _ *mtStoreData) { s.Authed = false })
				if c != nil {
					c.close(err)
				}
				continue
			}
			return nil, err
		}
		if !retryNet && !errors.Is(err, errMTHomeChanged) {
			return nil, err
		}
		var te mtTransportError
		if errors.As(err, &te) && te == -404 {
			m.with(dc, func(s *mtDCState, _ *mtStoreData) { *s = mtDCState{} })
		}
		if !mtSleep(ctx, time.Duration(try+1)*time.Second) {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

func (m *mtMgr) home(ctx context.Context) (int, error) {
	get := func() int {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.load()
		return m.st.Home
	}
	if h := get(); h != 0 {
		return h, nil
	}
	for try := 0; try < 2; try++ {
		if _, err := m.conn(ctx, 2); err != nil && !errors.Is(err, errMTHomeChanged) {
			return 0, err
		}
		if h := get(); h != 0 {
			return h, nil
		}
	}
	return 0, errors.New("mtproto: home DC unknown")
}

const (
	mtDownPart    = 1 << 20
	mtDownWorkers = 8
	mtUpWorkers   = 6
	mtStaleAfter  = 7 * 24 * time.Hour
)

var mtFetch = mtGetFilePart

type mtProgress struct {
	mu    sync.Mutex
	done  atomic.Int64
	total int64
	fn    func(done, total int64)
}

func (p *mtProgress) add(n int64) {
	d := p.done.Add(n)
	if p.fn != nil {
		p.mu.Lock()
		p.fn(d, p.total)
		p.mu.Unlock()
	}
}

type mtDLState struct {
	ID   int64  `json:"id"`
	Size int64  `json:"size"`
	Done []byte `json:"done"`
}

func mtBitGet(b []byte, i int64) bool { return b[i>>3]&(1<<(i&7)) != 0 }
func mtBitSet(b []byte, i int64)      { b[i>>3] |= 1 << (i & 7) }

func mtPartLen(size, i int64) int64 { return min(mtDownPart, size-i*mtDownPart) }

func mtLoadDL(stPath string, partSize int64, id, size int64) (done []byte, resumed bool) {
	n := (size + mtDownPart - 1) / mtDownPart
	fresh := make([]byte, (n+7)/8)
	b, err := os.ReadFile(stPath)
	var st mtDLState
	if err != nil || json.Unmarshal(b, &st) != nil || st.ID != id || st.Size != size || int64(len(st.Done)) != int64(len(fresh)) {
		return fresh, false
	}
	any := false
	for i := int64(0); i < n; i++ {
		if mtBitGet(st.Done, i) {
			if i*mtDownPart+mtPartLen(size, i) > partSize {
				st.Done[i>>3] &^= 1 << (i & 7)
				continue
			}
			any = true
		}
	}
	return st.Done, any
}

func mtResumePath(dir string, id int64) string {
	return filepath.Join(dir, fmt.Sprintf(".remotool-dl-%x", uint64(id)))
}

var mtActive sync.Map

func mtSweepStale(dir string) {
	for _, pat := range []string{".remotool-dl-*.part", ".remotool-dl-*.st"} {
		m, _ := filepath.Glob(filepath.Join(dir, pat))
		for _, f := range m {
			if fi, err := os.Stat(f); err == nil && time.Since(fi.ModTime()) > mtStaleAfter {
				os.Remove(f)
			}
		}
	}
}

func mtDownload(ctx context.Context, fileID string, size int64, dst string, progress func(done, total int64)) (err error) {
	fid, err := mtDecodeFileID(fileID)
	if err != nil {
		return err
	}
	loc := fid.location()
	base := mtResumePath(filepath.Dir(dst), fid.ID)
	if _, busy := mtActive.LoadOrStore(base, true); busy {
		return errors.New("this file is already being downloaded to this folder")
	}
	defer mtActive.Delete(base)
	part, stPath := base+".part", base+".st"
	resumable := size > 0
	nParts := int64(-1)
	var done []byte
	f, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	mtSweepStale(filepath.Dir(dst))
	resumed := false
	if resumable {
		nParts = (size + mtDownPart - 1) / mtDownPart
		fi, _ := f.Stat()
		done, resumed = mtLoadDL(stPath, fi.Size(), fid.ID, size)
	}
	if !resumed {
		f.Truncate(0)
	}
	var dmu, smu sync.Mutex
	saveState := func() {
		if !resumable {
			return
		}
		dmu.Lock()
		j, _ := json.Marshal(mtDLState{fid.ID, size, done})
		dmu.Unlock()
		if f.Sync() != nil {
			return
		}
		smu.Lock()
		atomicWrite(stPath, j, 0o600)
		os.Remove(stPath + ".bak")
		smu.Unlock()
	}
	defer func() {
		if err == nil {
			f.Close()
			os.Remove(stPath)
			return
		}
		if resumable && !errors.Is(err, errMTFileRefExpired) {
			saveState()
			f.Close()
			return
		}
		f.Close()
		os.Remove(part)
		os.Remove(stPath)
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var dc atomic.Int32
	dc.Store(int32(fid.DC))
	var next atomic.Int64
	var endIdx atomic.Int64
	endIdx.Store(-1)
	prog := &mtProgress{total: size, fn: progress}
	if resumed {
		var have int64
		for i := int64(0); i < nParts; i++ {
			if mtBitGet(done, i) {
				have += mtPartLen(size, i)
			}
		}
		prog.add(have)
	}
	var wg sync.WaitGroup
	var once sync.Once
	var firstErr error
	var sinceSave atomic.Int32
	fail := func(e error) { once.Do(func() { firstErr = e; cancel() }) }
	workers := mtDownWorkers
	if nParts >= 0 && nParts < int64(workers) {
		workers = int(max(nParts, 1))
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				i := next.Add(1) - 1
				if (nParts >= 0 && i >= nParts) || (endIdx.Load() >= 0 && i > endIdx.Load()) {
					return
				}
				if resumable {
					dmu.Lock()
					have := mtBitGet(done, i)
					dmu.Unlock()
					if have {
						continue
					}
				}
				off := i * mtDownPart
				data, e := mtFetch(ctx, &dc, loc, off)
				if e != nil {
					fail(e)
					return
				}
				want := int64(mtDownPart)
				if nParts >= 0 && i == nParts-1 {
					want = size - off
				}
				if nParts >= 0 && int64(len(data)) != want {
					fail(fmt.Errorf("mtproto: short part %d (%d of %d bytes)", i, len(data), want))
					return
				}
				if nParts < 0 && int64(len(data)) < mtDownPart {
					endIdx.Store(i)
				}
				if _, e := f.WriteAt(data, off); e != nil {
					fail(e)
					return
				}
				if resumable {
					dmu.Lock()
					mtBitSet(done, i)
					dmu.Unlock()
					if sinceSave.Add(1)%32 == 0 {
						saveState()
					}
				}
				prog.add(int64(len(data)))
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(part, dst)
}

func mtGetFilePart(ctx context.Context, dc *atomic.Int32, loc []byte, off int64) ([]byte, error) {
	var w tlWriter
	w.u32(0xbe5335be)
	w.flags(0)
	w.raw(loc)
	w.i64(off)
	w.i32(mtDownPart)
	for hop := 0; hop < 3; hop++ {
		res, err := mt.callDCk(ctx, int(dc.Load()), mtKindMedia, w.b, true)
		var re *mtRPCError
		if errors.As(err, &re) {
			if strings.HasPrefix(re.Msg, "FILE_REFERENCE") {
				return nil, errMTFileRefExpired
			}
			if n, ok := re.migrate(); ok {
				dc.Store(int32(n))
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		r := &tlReader{b: res}
		if r.u32() != 0x096a18d5 {
			return nil, errors.New("mtproto: unexpected upload.getFile result (CDN redirect?)")
		}
		r.u32()
		r.i32()
		data := r.bytes()
		return data, r.err
	}
	return nil, errors.New("mtproto: too many DC migrations")
}

const (
	mtUpPart   = 512 << 10
	mtBigLimit = 10 << 20
)

type mtSendError struct{ err error }

func (e *mtSendError) Error() string { return "sendMedia: " + e.err.Error() }
func (e *mtSendError) Unwrap() error { return e.err }

var mtHashCache sync.Map

func mtUserAccessHash(ctx context.Context, home int, userID int64) (int64, error) {
	if h, ok := mtHashCache.Load(userID); ok {
		return h.(int64), nil
	}
	var w tlWriter
	w.u32(0x0d91a548)
	w.u32(idVector)
	w.i32(1)
	w.u32(0xf21158c6)
	w.i64(userID)
	w.i64(0)
	res, err := mt.callDC(ctx, home, w.b)
	if err != nil {
		return 0, fmt.Errorf("%w: users.getUsers: %v", errMTPeerUnresolved, err)
	}
	r := &tlReader{b: res}
	if r.u32() != idVector || r.i32() < 1 {
		return 0, fmt.Errorf("%w: users.getUsers returned an empty list", errMTPeerUnresolved)
	}
	if r.u32() == 0xd3bc4b7a {
		return 0, fmt.Errorf("%w: userEmpty (the server does not know the user without an access_hash)", errMTPeerUnresolved)
	}
	fl := r.u32()
	r.u32()
	id := r.i64()
	if r.err != nil || id != userID || fl&1 == 0 {
		return 0, fmt.Errorf("%w: no access_hash in the reply", errMTPeerUnresolved)
	}
	h := r.i64()
	if r.err != nil || h == 0 {
		return 0, fmt.Errorf("%w: access_hash = 0", errMTPeerUnresolved)
	}
	mtHashCache.Store(userID, h)
	return h, nil
}

func mtUpload(ctx context.Context, chatID int64, path, caption string, progress func(done, total int64)) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	return mtUploadRange(ctx, chatID, path, filepath.Base(path), caption, 0, fi.Size(), progress)
}

const mtMaxFile = 4000 * mtUpPart

func mtUploadRange(ctx context.Context, chatID int64, path, name, caption string, off, size int64, progress func(done, total int64)) error {
	if chatID <= 0 {
		return errors.New("mtproto: only private chats are supported")
	}
	if size == 0 {
		return errors.New("mtproto: empty file")
	}
	if size > 4000*mtUpPart {
		return errors.New("mtproto: file is larger than 1.95 GB (Telegram allows 4000 parts)")
	}
	home, err := mt.home(ctx)
	if err != nil {
		return err
	}
	hash, err := mtUserAccessHash(ctx, home, chatID)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	big := size > mtBigLimit
	nParts := (size + mtUpPart - 1) / mtUpPart
	fileID := int64(binaryID(mtRandom(4)))<<32 | int64(binaryID(mtRandom(4)))
	prog := &mtProgress{total: size, fn: progress}
	var next atomic.Int64
	var wg sync.WaitGroup
	var once sync.Once
	var firstErr error
	fail := func(e error) { once.Do(func() { firstErr = e; cancel() }) }
	for w := 0; w < int(min(nParts, mtUpWorkers)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, mtUpPart)
			for ctx.Err() == nil {
				i := next.Add(1) - 1
				if i >= nParts {
					return
				}
				n, e := f.ReadAt(buf[:min(mtUpPart, size-i*mtUpPart)], off+i*mtUpPart)
				if e != nil && !(e == io.EOF && n > 0) {
					fail(e)
					return
				}
				var q tlWriter
				if big {
					q.u32(0xde7b673d)
					q.i64(fileID)
					q.i32(int32(i))
					q.i32(int32(nParts))
				} else {
					q.u32(0xb304a621)
					q.i64(fileID)
					q.i32(int32(i))
				}
				q.bytes(buf[:n])
				res, e := mt.callDCk(ctx, home, mtKindMedia, q.b, true)
				if e != nil {
					fail(e)
					return
				}
				if binaryID(res) != 0x997275b5 {
					fail(errors.New("mtproto: part rejected"))
					return
				}
				prog.add(int64(n))
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	mt2 := mime.TypeByExtension(filepath.Ext(name))
	if mt2 == "" {
		mt2 = "application/octet-stream"
	}
	var m tlWriter
	m.u32(0x330e77f)
	m.flags(0)
	m.u32(0xdde8a54c)
	m.i64(chatID)
	m.i64(hash)
	m.u32(0x037c9330)
	m.flags(1 << 4)
	if big {
		m.u32(0xfa4f0bb5)
		m.i64(fileID)
		m.i32(int32(nParts))
		m.str(name)
	} else {
		m.u32(0xf52ff27f)
		m.i64(fileID)
		m.i32(int32(nParts))
		m.str(name)
		m.str("")
	}
	m.str(mt2)
	m.u32(idVector)
	m.i32(1)
	m.u32(0x15590068)
	m.str(name)
	m.str(html.UnescapeString(caption))
	m.i64(int64(binaryID(mtRandom(4)))<<32 | int64(binaryID(mtRandom(4))))
	if _, err = mt.callDCx(ctx, home, m.b, false); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return &mtSendError{err}
	}
	return nil
}

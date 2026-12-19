package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func refIGE(key, iv, data []byte, enc bool) []byte {
	blk, _ := aes.NewCipher(key)
	out := make([]byte, len(data))
	x, y := append([]byte(nil), iv[:16]...), append([]byte(nil), iv[16:]...)
	if !enc {
		x, y = y, x
	}
	for i := 0; i < len(data); i += 16 {
		in := data[i : i+16]
		tmp := make([]byte, 16)
		for k := range tmp {
			tmp[k] = in[k] ^ x[k]
		}
		if enc {
			blk.Encrypt(tmp, tmp)
		} else {
			blk.Decrypt(tmp, tmp)
		}
		for k := range tmp {
			out[i+k] = tmp[k] ^ y[k]
		}
		x, y = append([]byte(nil), out[i:i+16]...), append([]byte(nil), in...)
	}
	return out
}

func TestMTIGEMatchesReference(t *testing.T) {
	for _, n := range []int{0, 16, 32, 1024, 1 << 16} {
		key, iv, pt := mtRandom(32), mtRandom(32), mtRandom(n)
		for _, enc := range []bool{true, false} {
			if !bytes.Equal(igeCrypt(key, iv, pt, enc), refIGE(key, iv, pt, enc)) {
				t.Fatalf("n=%d enc=%v differs from reference", n, enc)
			}
		}
	}
	key, iv, buf := mtRandom(32), mtRandom(32), mtRandom(1<<16)
	if a := testing.AllocsPerRun(5, func() { igeCrypt(key, iv, buf, true) }); a > 6 {
		t.Fatalf("%v allocations per call: a per-block allocation crept back", a)
	}
}

func TestMTBadMsgSeqno(t *testing.T) {
	var acks []int64
	c, ch, id := mtTestConn()
	c.seq = 5
	var bm tlWriter
	bm.u32(idBadMsgNotif)
	bm.i64(id)
	bm.i32(1)
	bm.i32(32)
	c.handle(9, 0, bm.b, &acks)
	if r := <-ch; !r.retry || c.seq != 69 {
		t.Fatalf("code 32: %+v seq=%d", r, c.seq)
	}
	c.pending[id] = ch
	bm.b = bm.b[:0]
	bm.u32(idBadMsgNotif)
	bm.i64(id)
	bm.i32(1)
	bm.i32(33)
	c.handle(9, 0, bm.b, &acks)
	r := <-ch
	if r.err == nil || r.retry || c.alive() {
		t.Fatalf("code 33: %+v alive=%v", r, c.alive())
	}
}

func TestMTReadLoopPingAndClose(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cs, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ss, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	old := mtReadIdle
	mtReadIdle = 150 * time.Millisecond
	ak := mtRandom(256)
	c := mtNewConn(2, &mtTransport{cs}, &mtClock{}, ak, 1, nil)
	mtReadIdle = old
	var pings atomic.Int32
	go func() {
		st := &mtTransport{ss}
		for {
			pkt, err := st.recv(5 * time.Second)
			if err != nil {
				return
			}
			mk := pkt[8:24]
			k, iv := mtKDF(ak, mk, 0)
			plain := igeCrypt(k, iv, pkt[24:], false)
			r := tlReader{b: plain}
			r.i64()
			r.i64()
			r.i64()
			r.i32()
			n := int(r.i32())
			if binaryID(r.b[:n]) == idPing {
				pings.Add(1)
			}
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	t0 := time.Now()
	_, err = c.call(ctx, []byte{1, 2, 3, 4})
	if !errors.Is(err, errMTReadIdle) || time.Since(t0) > 3*time.Second {
		t.Fatalf("call: %v after %v", err, time.Since(t0))
	}
	time.Sleep(50 * time.Millisecond)
	if pings.Load() < 1 || c.alive() {
		t.Fatalf("pings=%d alive=%v", pings.Load(), c.alive())
	}
}

func TestMTDownloadBitmap(t *testing.T) {
	b := make([]byte, 2)
	for _, i := range []int64{0, 7, 8, 15} {
		mtBitSet(b, i)
	}
	for i := int64(0); i < 16; i++ {
		want := i == 0 || i == 7 || i == 8 || i == 15
		if mtBitGet(b, i) != want {
			t.Fatalf("bit %d", i)
		}
	}
	if mtPartLen(2*mtDownPart+5, 2) != 5 || mtPartLen(2*mtDownPart+5, 1) != mtDownPart {
		t.Fatal("part length")
	}
	st := filepath.Join(t.TempDir(), "s.st")
	size := int64(3*mtDownPart + 10)
	done := make([]byte, 1)
	mtBitSet(done, 0)
	mtBitSet(done, 3)
	save := func(id, sz int64) {
		j, _ := json.Marshal(mtDLState{id, sz, done})
		os.WriteFile(st, j, 0o600)
	}
	save(7, size)
	if d, ok := mtLoadDL(st, size, 7, size); !ok || !mtBitGet(d, 0) || !mtBitGet(d, 3) {
		t.Fatal("valid state not loaded")
	}
	if _, ok := mtLoadDL(st, size, 8, size); ok {
		t.Fatal("other document id accepted")
	}
	if _, ok := mtLoadDL(st, size, 7, size+1); ok {
		t.Fatal("other size accepted")
	}
	if d, ok := mtLoadDL(st, mtDownPart, 7, size); !ok || mtBitGet(d, 3) || !mtBitGet(d, 0) {
		t.Fatal("part beyond the file length must be dropped")
	}
	if _, ok := mtLoadDL(st+"x", size, 7, size); ok {
		t.Fatal("missing state accepted")
	}
}

const mtTestFileID = "BAACAgIAAxkBAANAYZzjSkCVY7Ttrp2l92eCQzYYxVEAAkoRAAJIYKFIRionwJTz4kIiBA"

func mtPattern(off, n int64) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((off + int64(i)) * 7 / 3)
	}
	return b
}

func TestMTDownloadResumes(t *testing.T) {
	size := int64(5*mtDownPart + 123)
	var mu sync.Mutex
	fetched := map[int64]int{}
	failAt := int64(3)
	old := mtFetch
	defer func() { mtFetch = old }()
	mtFetch = func(ctx context.Context, dc *atomic.Int32, loc []byte, off int64) ([]byte, error) {
		mu.Lock()
		fetched[off/mtDownPart]++
		fail := off/mtDownPart == failAt
		mu.Unlock()
		if fail {
			return nil, errors.New("boom")
		}
		return mtPattern(off, min(mtDownPart, size-off)), nil
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, "big.bin.part")
	wf(t, filepath.Join(dir, "big.bin.part.part"), "user's own file")
	if err := mtDownload(t.Context(), mtTestFileID, size, dst, nil); err == nil {
		t.Fatal("first run must fail")
	}
	fid, _ := mtDecodeFileID(mtTestFileID)
	rp := mtResumePath(dir, fid.ID)
	if !fileExists(rp+".part") || !fileExists(rp+".st") {
		t.Fatal("interrupted download must keep its .part and state")
	}
	fi, _ := os.Stat(rp + ".part")
	done, resumed := mtLoadDL(rp+".st", fi.Size(), fid.ID, size)
	if !resumed || mtBitGet(done, 3) {
		t.Fatal("state must list finished parts but not the failed one")
	}
	have := map[int64]bool{}
	for i := int64(0); i < 6; i++ {
		have[i] = mtBitGet(done, i)
	}
	mu.Lock()
	clear(fetched)
	failAt = -1
	mu.Unlock()
	var first atomic.Int64
	dst = filepath.Join(dir, "big (1).bin.part")
	if err := mtDownload(t.Context(), mtTestFileID, size, dst, func(d, _ int64) { first.CompareAndSwap(0, d) }); err != nil {
		t.Fatal(err)
	}
	for i := int64(0); i < 6; i++ {
		if have[i] && fetched[i] != 0 {
			t.Fatalf("part %d was fetched again", i)
		}
		if !have[i] && fetched[i] != 1 {
			t.Fatalf("part %d fetched %d times", i, fetched[i])
		}
	}
	if first.Load() == 0 {
		t.Fatal("progress must start from the resumed bytes")
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, mtPattern(0, size)) {
		t.Fatal("resumed file differs")
	}
	if fileExists(rp+".part") || fileExists(rp+".st") || rf(filepath.Join(dir, "big.bin.part.part")) != "user's own file" {
		t.Fatal("resume files left after success, or a user file was touched")
	}
	mtActive.Store(rp, true)
	if err := mtDownload(t.Context(), mtTestFileID, size, dst, nil); err == nil {
		t.Fatal("concurrent download of one document accepted")
	}
	mtActive.Delete(rp)

	for _, c := range []struct {
		size int64
		err  error
	}{{0, errors.New("boom")}, {size, errMTFileRefExpired}} {
		mtFetch = func(context.Context, *atomic.Int32, []byte, int64) ([]byte, error) { return nil, c.err }
		d2 := filepath.Join(t.TempDir(), "x.part")
		rp2 := mtResumePath(filepath.Dir(d2), fid.ID)
		if mtDownload(t.Context(), mtTestFileID, c.size, d2, nil) == nil || fileExists(rp2+".part") || fileExists(rp2+".st") {
			t.Fatalf("size %d / %v: leftovers or no error", c.size, c.err)
		}
	}
}

func TestMTSendErrorNoFallbackMarker(t *testing.T) {
	base := errors.New("timeout")
	var e error = &mtSendError{base}
	var se *mtSendError
	if !errors.As(e, &se) || !errors.Is(e, base) || errors.Is(e, errMTPeerUnresolved) {
		t.Fatal("mtSendError must be recognisable and keep its cause")
	}
}

func TestMTSweepStale(t *testing.T) {
	d := t.TempDir()
	old, fresh := filepath.Join(d, ".remotool-dl-a.part"), filepath.Join(d, ".remotool-dl-b.st")
	mine := filepath.Join(d, "x.part.part")
	os.WriteFile(mine, []byte("x"), 0o600)
	os.Chtimes(mine, time.Now().Add(-30*24*time.Hour), time.Now().Add(-30*24*time.Hour))
	os.WriteFile(old, []byte("x"), 0o600)
	os.WriteFile(fresh, []byte("x"), 0o600)
	when := time.Now().Add(-8 * 24 * time.Hour)
	os.Chtimes(old, when, when)
	mtSweepStale(d)
	if fileExists(old) || !fileExists(fresh) || !fileExists(mine) {
		t.Fatal("sweep wrong")
	}
}

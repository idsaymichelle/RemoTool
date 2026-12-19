package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"errors"
	"math/big"
	"net"
	"testing"
	"time"
)

func unhex(s string) []byte { b, _ := hex.DecodeString(s); return b }

func TestMTTLRoundTrip(t *testing.T) {
	for _, n := range []int{0, 1, 3, 4, 253, 254, 255, 1000, 70000} {
		var w tlWriter
		w.u32(7)
		w.bytes(bytes.Repeat([]byte{0xab}, n))
		w.i64(-5)
		if len(w.b)%4 != 0 {
			t.Fatalf("n=%d: not 4-aligned", n)
		}
		r := tlReader{b: w.b}
		if r.u32() != 7 || len(r.bytes()) != n || r.i64() != -5 || r.err != nil || len(r.b) != 0 {
			t.Fatalf("n=%d: round trip failed (%v)", n, r.err)
		}
	}
	r := tlReader{b: []byte{1, 2}}
	r.i64()
	if r.err == nil {
		t.Fatal("truncated read must set error")
	}
}

func TestMTIGEAndKDFVectors(t *testing.T) {
	key := make([]byte, 32)
	iv := make([]byte, 32)
	pt := make([]byte, 48)
	for i := range key {
		key[i], iv[i] = byte(i), byte(100+i)
	}
	for i := range pt {
		pt[i] = byte(7 + i)
	}
	want := unhex("76a4ceedaff387700bb708980173cff7ff48e946d1ac32f9bc39f8902f0946f768fda2c1746cb14f8fbdff553fe6f588")
	ct := igeCrypt(key, iv, pt, true)
	if !bytes.Equal(ct, want) || !bytes.Equal(igeCrypt(key, iv, ct, false), pt) {
		t.Fatalf("IGE mismatch: %x", ct)
	}
	ak := make([]byte, 256)
	for i := range ak {
		ak[i] = byte((i*7 + 3) % 256)
	}
	mk := unhex("101112131415161718191a1b1c1d1e1f")
	for x, w := range map[int][2]string{
		0: {"ba3e6c943f16b5e42b95a8debbc6f01fc8012b7c35d1f6f5f00cc4ba11bd61b8", "7afb3022f36568b29315601211a494f6600db01b227e29262826a4e3a31b6e5b"},
		8: {"a645acf6da4b7f614735d6407d9a38b4f8de574ba7c972c6eec248e893b0239f", "ccfe1500b8bde7524312b68d0f857df473153ce732b03eaeab7f577325fb0df7"},
	} {
		k, v := mtKDF(ak, mk, x)
		if hex.EncodeToString(k) != w[0] || hex.EncodeToString(v) != w[1] {
			t.Fatalf("KDF x=%d mismatch", x)
		}
	}
	if hex.EncodeToString(mtMsgKey(ak, pt, 0)) != "05543ef64e9a9a2fccba716544d98e5c" ||
		hex.EncodeToString(mtMsgKey(ak, pt, 8)) != "032a6558ea8f60c4c82c61e98af94f88" {
		t.Fatal("msg_key mismatch")
	}
}

func mtServerEncrypt(ak []byte, salt, sid, msgID int64, seq int32, body []byte) []byte {
	var w tlWriter
	w.i64(salt)
	w.i64(sid)
	w.i64(msgID)
	w.i32(seq)
	w.i32(int32(len(body)))
	w.raw(body)
	w.raw(mtRandom(16 - len(w.b)%16 + 16))
	mk := mtMsgKey(ak, w.b, 8)
	k, iv := mtKDF(ak, mk, 8)
	id := sha1sum(ak)
	return append(append(append([]byte{}, id[12:20]...), mk...), igeCrypt(k, iv, w.b, true)...)
}

func TestMTEncryptDecrypt(t *testing.T) {
	ak := mtRandom(256)
	pkt := mtServerEncrypt(ak, 11, 22, 4, 3, []byte("hello world!"))
	salt, id, seq, body, err := mtDecryptMsg(ak, pkt, 22)
	if err != nil || salt != 11 || id != 4 || seq != 3 || string(body) != "hello world!" {
		t.Fatalf("decrypt: %v %v %v %q", salt, id, seq, err)
	}
	if _, _, _, _, err := mtDecryptMsg(ak, pkt, 23); err == nil {
		t.Fatal("wrong session id must fail")
	}
	pkt[len(pkt)-1] ^= 1
	if _, _, _, _, err := mtDecryptMsg(ak, pkt, 22); err == nil {
		t.Fatal("tampered packet must fail")
	}
	cp := mtEncryptMsg(ak, 1, 2, 8, 1, []byte("abc"))
	if (len(cp)-24)%16 != 0 || len(cp)-24 < 32+12 || len(cp)-24 > 32+12+1024+16 {
		t.Fatalf("bad client packet size %d", len(cp))
	}
}

func TestMTFactorPQ(t *testing.T) {
	if p, q, err := mtFactor(1724114033281923457); err != nil || p != 1229739323 || q != 1402015859 {
		t.Fatalf("docs sample: %d %d %v", p, q, err)
	}
	for _, pq := range []uint64{1329028433908661069, 2823941200939239473, 15, 21} {
		p, q, err := mtFactor(pq)
		if err != nil || p*q != pq || p > q || p < 2 {
			t.Fatalf("factor %d -> %d %d %v", pq, p, q, err)
		}
	}
	for _, pq := range []uint64{0, 1, 4, 8, 9, 97, 1000000007, 1<<63 - 25, 1229739323 * 1229739323} {
		done := make(chan error, 1)
		go func() { _, _, err := mtFactor(pq); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("pq %d must be rejected", pq)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("pq %d: factorisation did not stop", pq)
		}
	}
}

func TestMTMsgID(t *testing.T) {
	c := &mtClock{}
	var last int64
	for i := 0; i < 10000; i++ {
		id := c.newMsgID()
		if id%4 != 0 || id <= last {
			t.Fatalf("msg_id %d after %d", id, last)
		}
		last = id
	}
	if d := time.Now().Unix() - last>>32; d < -1 || d > 1 {
		t.Fatalf("msg_id time off by %ds", d)
	}
	c.setOffset(time.Now().Unix() + 100)
	if d := c.newMsgID()>>32 - time.Now().Unix(); d < 99 || d > 101 {
		t.Fatalf("offset not applied: %d", d)
	}
}

func TestMTRSAPad(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	k := mtRSAKey{priv.N, big.NewInt(int64(priv.E))}
	data := mtRandom(100)
	enc, err := mtRSAPad(data, k)
	if err != nil || len(enc) != 256 {
		t.Fatal(err, len(enc))
	}
	m := new(big.Int).Exp(new(big.Int).SetBytes(enc), priv.D, priv.N).FillBytes(make([]byte, 256))
	tempKey := make([]byte, 32)
	ah := sha256sum(m[32:])
	for i := range tempKey {
		tempKey[i] = m[i] ^ ah[i]
	}
	dec := igeCrypt(tempKey, make([]byte, 32), m[32:], false)
	rev := dec[:192]
	padded := make([]byte, 192)
	for i := range rev {
		padded[191-i] = rev[i]
	}
	if h := sha256sum(tempKey, padded); !bytes.Equal(h[:], dec[192:]) || !bytes.Equal(padded[:100], data) {
		t.Fatal("RSA_PAD decode mismatch")
	}
	if _, ok := mtServerKeys[-0x2f62e27a219b027b]; !ok {
		t.Fatal("production key fingerprint d09d1d85de64fd85 not matched")
	}
}

func TestMTCheckDH(t *testing.T) {
	p, _ := new(big.Int).SetString("c71caeb9c6b1c9048e6c522f70f13f73980d40238e3e21c14934d037563d930f48198a0aa7c14058229493d22530f4dbfa336f6e0ac925139543aed44cce7c3720fd51f69458705ac68cd4fe6b6b13abdc9746512969328454f18faf8c595f642477fe96bb2a941d5bcd1d4ac8cc49880708fa9b378e3c4f3a9060bee67cf9a4a4a695811051907e162753b56b0f6b410dba74d8a84b2a14b3144e0ef1284754fd17ed950d5965b4b9dd46582db1178d169c6bc465b0d6ff9ca3928fef5b9ae4e418fc15e83ebea0f87fa9ff5eed70050ded2849f47bf959d956850ce929851f0d8115f635b105ee2e4e15d04b2454bf6f4fadf034b10403119cd8e3b92fcc5b", 16)
	ga := new(big.Int).Rsh(p, 1)
	if err := mtCheckDH(3, p, ga); err != nil {
		t.Fatal(err)
	}
	if mtCheckDH(3, p, big.NewInt(5)) == nil {
		t.Fatal("small g_a must be rejected")
	}
	if mtCheckDH(2, p, ga) == nil {
		t.Fatal("g=2 invalid for this prime")
	}
	if mtCheckDH(3, new(big.Int).Add(p, big.NewInt(2)), ga) == nil {
		t.Fatal("non-safe prime must be rejected")
	}
}

func TestMTFileID(t *testing.T) {
	cases := []struct {
		id         string
		typ, dc    int
		fid, hash  int64
		thumb      byte
		isPhotoLoc bool
	}{
		{"CAACAgIAAxkBAAM6YZlDEHCmaTKrUhCIjxAPtPtjVx4AAicAA4dXjx6dGLyHwXVNcCIE", 8, 2, 2202074980139663399, 8092253579521038493, 0, false},
		{"BAACAgIAAxkBAANAYZzjSkCVY7Ttrp2l92eCQzYYxVEAAkoRAAJIYKFIRionwJTz4kIiBA", 4, 2, 5233570104335143242, 4819682371444353606, 0, false},
		{"CQACAgIAAxkBAANEYZzt3rDAw5CkHSU8RZA8AzTTsyMAAvACAAKoAAF4SjhQUd8y3lIoIgQ", 9, 2, 5366039677566452464, 2905629019683770424, 0, false},
		{"AgACAgIAAxkBAAM9YZqXG-B0WHEv7lFlQxOQDs6jrGQAAoa7MRvdfNlIhJa73cDxR0kBAAMCAAN4AAMiBA", 2, 2, 5249364129762884486, 5280454898771269252, 'x', true},
	}
	for _, c := range cases {
		f, err := mtDecodeFileID(c.id)
		if err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
		if f.Type != c.typ || f.DC != c.dc || f.ID != c.fid || f.Hash != c.hash || f.ThumbType != c.thumb || len(f.Ref) < 20 {
			t.Fatalf("%s: got %+v", c.id, f)
		}
		loc := f.location()
		want := uint32(idInputDocumentFileLocation)
		if c.isPhotoLoc {
			want = idInputPhotoFileLocation
		}
		if binaryID(loc) != want {
			t.Fatalf("%s: wrong location constructor %#x", c.id, binaryID(loc))
		}
	}
	for _, bad := range []string{"", "!!!", "AQADAgAD7a8xG75QcEkACAMAA2jAIuIW____cd7THMWjNdIiBA"} {
		if _, err := mtDecodeFileID(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
	if got := mtRLEDecode([]byte{1, 0, 3, 2, 0, 1}); !bytes.Equal(got, []byte{1, 0, 0, 0, 2, 0}) {
		t.Fatalf("RLE: %v", got)
	}
}

func mtTestConn() (*mtConn, chan mtResult, int64) {
	c := &mtConn{clk: &mtClock{}, pending: map[int64]chan mtResult{}, dead: make(chan struct{})}
	ch := make(chan mtResult, 1)
	c.pending[100] = ch
	return c, ch, 100
}

func TestMTServiceMessages(t *testing.T) {
	gz := func(p []byte) []byte {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		zw.Write(p)
		zw.Close()
		return b.Bytes()
	}
	c, ch, id := mtTestConn()
	var w tlWriter
	w.u32(idRPCResult)
	w.i64(id)
	w.u32(0x997275b5)
	var acks []int64
	c.handle(5, 1, w.b, &acks)
	if r := <-ch; r.err != nil || binaryID(r.data) != 0x997275b5 || len(acks) != 1 {
		t.Fatalf("rpc_result: %+v acks=%v", r, acks)
	}
	c, ch, id = mtTestConn()
	ch2 := make(chan mtResult, 1)
	c.pending[200] = ch2
	inner := tlWriter{}
	inner.u32(0x996a18d5)
	inner.raw(bytes.Repeat([]byte{9}, 64))
	var r1 tlWriter
	r1.u32(idRPCResult)
	r1.i64(id)
	r1.u32(idGzipPacked)
	r1.bytes(gz(inner.b))
	var r2 tlWriter
	r2.u32(idRPCResult)
	r2.i64(200)
	r2.u32(idRPCError)
	r2.i32(420)
	r2.str("FLOOD_WAIT_7")
	var cont tlWriter
	cont.u32(idMsgContainer)
	cont.i32(2)
	for i, b := range [][]byte{r1.b, r2.b} {
		cont.i64(int64(40 + i*4))
		cont.i32(1)
		cont.i32(int32(len(b)))
		cont.raw(b)
	}
	acks = nil
	c.handle(9, 0, cont.b, &acks)
	if r := <-ch; r.err != nil || !bytes.Equal(r.data, inner.b) {
		t.Fatalf("gzip result: %+v", r)
	}
	r := <-ch2
	var re *mtRPCError
	if !errors.As(r.err, &re) || re.Code != 420 {
		t.Fatalf("rpc_error: %+v", r)
	}
	if n, ok := re.wait(); !ok || n != 7 {
		t.Fatal("flood wait not parsed")
	}
	if len(acks) != 2 {
		t.Fatalf("container acks: %v", acks)
	}
	if n, ok := (&mtRPCError{303, "FILE_MIGRATE_4"}).migrate(); !ok || n != 4 {
		t.Fatal("migrate parse")
	}
	c, ch, id = mtTestConn()
	var bs tlWriter
	bs.u32(idBadServerSalt)
	bs.i64(id)
	bs.i32(1)
	bs.i32(48)
	bs.i64(777)
	c.handle(9, 0, bs.b, &acks)
	if r := <-ch; !r.retry || c.salt != 777 {
		t.Fatalf("bad_server_salt: %+v salt=%d", r, c.salt)
	}
	c.pending[id] = ch
	var bm tlWriter
	bm.u32(idBadMsgNotif)
	bm.i64(id)
	bm.i32(1)
	bm.i32(17)
	c.handle((time.Now().Unix()+500)<<32, 0, bm.b, &acks)
	if r := <-ch; !r.retry || c.clk.offset() < 499 {
		t.Fatalf("bad_msg: %+v off=%d", r, c.clk.offset())
	}
	c.pending[id] = ch
	var pg tlWriter
	pg.u32(idPong)
	pg.i64(id)
	pg.i64(42)
	c.handle(9, 0, pg.b, &acks)
	if r := <-ch; binaryID(r.data) != idPong {
		t.Fatal("pong not delivered")
	}
}

func TestMTStoreRoundTrip(t *testing.T) {
	var m mtMgr
	setToken("123:test")
	m.with(2, func(s *mtDCState, st *mtStoreData) { s.Key = mtRandom(256); s.Salt = 5; s.Authed = true; st.Home = 2 })
	var m2 mtMgr
	m2.mu.Lock()
	m2.load()
	got := m2.st
	m2.mu.Unlock()
	if got.Home != 2 || got.DC[2] == nil || got.DC[2].Salt != 5 || !got.DC[2].Authed {
		t.Fatalf("persisted state lost: %+v", got)
	}
	setToken("999:other")
	var m3 mtMgr
	m3.mu.Lock()
	m3.load()
	if len(m3.st.DC) != 0 {
		t.Fatal("state of another token must be ignored")
	}
	m3.mu.Unlock()
}

func TestMTReady(t *testing.T) {
	a, h := apiID, apiHash
	defer func() { apiID, apiHash = a, h }()
	apiID, apiHash = 0, ""
	if mtReady() {
		t.Fatal("must not be ready without credentials")
	}
	apiID, apiHash = 1, "x"
	if !mtReady() {
		t.Fatal("must be ready")
	}
}

func TestMTConnResendOnBadSalt(t *testing.T) {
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
	ak := mtRandom(256)
	c := mtNewConn(2, &mtTransport{cs}, &mtClock{}, ak, 1, nil)
	defer c.close(errMTConnClosed)
	go func() {
		st := &mtTransport{ss}
		defer ss.Close()
		calls := 0
		for {
			pkt, err := st.recv(5 * time.Second)
			if err != nil {
				return
			}
			mk := pkt[8:24]
			k, iv := mtKDF(ak, mk, 0)
			plain := igeCrypt(k, iv, pkt[24:], false)
			if !bytes.Equal(mtMsgKey(ak, plain, 0), mk) {
				t.Error("client msg_key invalid")
				return
			}
			r := tlReader{b: plain}
			salt, sid, msgID, seq, n := r.i64(), r.i64(), r.i64(), r.i32(), int(r.i32())
			body := r.b[:n]
			if binaryID(body) == idMsgsAck {
				continue
			}
			if msgID%4 != 0 || seq&1 != 1 {
				t.Errorf("bad client msg_id/seq: %d %d", msgID, seq)
			}
			var w tlWriter
			if calls++; calls == 1 {
				w.u32(idBadServerSalt)
				w.i64(msgID)
				w.i32(seq)
				w.i32(48)
				w.i64(0x1234)
			} else {
				if salt != 0x1234 {
					t.Errorf("resend must use the new salt, got %x", salt)
				}
				w.u32(idRPCResult)
				w.i64(msgID)
				w.raw(body[:4])
				w.raw([]byte("payload!"))
			}
			ss.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if st.send(mtServerEncrypt(ak, 0x1234, sid, int64(1000+calls*4)<<32, 1, w.b)) != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := c.call(ctx, []byte{1, 2, 3, 4})
	if err != nil || string(res[4:]) != "payload!" {
		t.Fatalf("call: %q %v", res, err)
	}
}

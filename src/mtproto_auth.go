package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"sync"
	"time"
)

var mtDCAddrs = map[int][]string{
	1: {"149.154.175.53", "149.154.175.52"},
	2: {"149.154.167.51", "149.154.167.41", "149.154.167.222"},
	3: {"149.154.175.100"},
	4: {"149.154.167.91", "149.154.166.120"},
	5: {"91.108.56.130", "91.108.56.191"},
}

type mtTransport struct{ c net.Conn }

func mtDial(ctx context.Context, addr string) (*mtTransport, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if _, err := c.Write([]byte{0xee, 0xee, 0xee, 0xee}); err != nil {
		c.Close()
		return nil, err
	}
	return &mtTransport{c}, nil
}

func (t *mtTransport) send(p []byte) error {
	t.c.SetWriteDeadline(time.Now().Add(30*time.Second + time.Duration(len(p)>>13)*time.Second))
	return writeAll(t.c, binary.LittleEndian.AppendUint32(make([]byte, 0, len(p)+4), uint32(len(p))), p)
}

func writeAll(c net.Conn, hdr, p []byte) error {
	_, err := (&net.Buffers{hdr, p}).WriteTo(c)
	return err
}

func (t *mtTransport) recv(timeout time.Duration) ([]byte, error) {
	if timeout > 0 {
		t.c.SetReadDeadline(time.Now().Add(timeout))
	} else {
		t.c.SetReadDeadline(time.Time{})
	}
	var h [4]byte
	if k, err := io.ReadFull(t.c, h[:]); err != nil {
		var ne net.Error
		if k == 0 && timeout > 0 && errors.As(err, &ne) && ne.Timeout() {
			return nil, errMTReadIdle
		}
		return nil, err
	}
	if timeout > 0 {
		t.c.SetReadDeadline(time.Now().Add(60 * time.Second))
	}
	n := binary.LittleEndian.Uint32(h[:]) &^ (1 << 31)
	if n < 4 || n > 32<<20 {
		return nil, fmt.Errorf("mtproto: bad frame length %d", n)
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(t.c, p); err != nil {
		return nil, err
	}
	if n == 4 {
		return nil, mtTransportError(int32(binary.LittleEndian.Uint32(p)))
	}
	return p, nil
}

var errMTReadIdle = errors.New("mtproto: the server is silent")

type mtTransportError int32

func (e mtTransportError) Error() string { return fmt.Sprintf("mtproto: transport error %d", int32(e)) }

type mtClock struct {
	mu   sync.Mutex
	last int64
	off  int64
}

func (c *mtClock) newMsgID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	id := (now.Unix()+c.off)<<32 | int64(uint64(now.Nanosecond())<<32/1e9)
	id &^= 3
	if id <= c.last {
		id = c.last + 4
	}
	c.last = id
	return id
}

func (c *mtClock) setOffset(serverTime int64) {
	c.mu.Lock()
	c.off = serverTime - time.Now().Unix()
	c.mu.Unlock()
}

func (c *mtClock) offset() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.off
}

func (t *mtTransport) plainCall(clk *mtClock, body []byte) (*tlReader, error) {
	var w tlWriter
	w.i64(0)
	w.i64(clk.newMsgID())
	w.i32(int32(len(body)))
	w.raw(body)
	if err := t.send(w.b); err != nil {
		return nil, err
	}
	p, err := t.recv(20 * time.Second)
	if err != nil {
		return nil, err
	}
	r := &tlReader{b: p}
	if r.i64() != 0 {
		return nil, errors.New("mtproto: unexpected encrypted reply during handshake")
	}
	r.i64()
	n := int(r.i32())
	if r.err != nil || n != len(r.b) {
		return nil, errMTBadPacket
	}
	return r, nil
}

const (
	idReqPQMulti    = 0xbe7e8ef1
	idResPQ         = 0x05162463
	idPQInnerDC     = 0xa9f55f95
	idReqDHParams   = 0xd712e4be
	idDHParamsOK    = 0xd0e8075c
	idDHInner       = 0xb5890dba
	idClientDHInner = 0x6643b654
	idSetClientDH   = 0xf5045f1f
	idDHGenOK       = 0x3bcbf734
	idVector        = 0x1cb5c415
)

func mtReqPQ(t *mtTransport, clk *mtClock, nonce []byte) (serverNonce []byte, pq uint64, fps []int64, err error) {
	var w tlWriter
	w.u32(idReqPQMulti)
	w.raw(nonce)
	r, err := t.plainCall(clk, w.b)
	if err != nil {
		return
	}
	if r.u32() != idResPQ || string(r.take(16)) != string(nonce) {
		return nil, 0, nil, errors.New("mtproto: bad resPQ")
	}
	serverNonce = r.raw(16)
	pqb := r.bytes()
	if r.u32() != idVector {
		return nil, 0, nil, errors.New("mtproto: bad fingerprint vector")
	}
	for n := r.i32(); n > 0 && r.err == nil; n-- {
		fps = append(fps, r.i64())
	}
	if r.err != nil || len(pqb) == 0 || len(pqb) > 8 {
		return nil, 0, nil, errors.New("mtproto: bad resPQ body")
	}
	pq = new(big.Int).SetBytes(pqb).Uint64()
	return
}

type mtAuthResult struct {
	key  [256]byte
	salt int64
}

func mtCheckDH(g int, p, ga *big.Int) error {
	if p.BitLen() != 2048 || !p.ProbablyPrime(20) || !new(big.Int).Rsh(p, 1).ProbablyPrime(20) {
		return errors.New("mtproto: dh_prime is not a safe 2048-bit prime")
	}
	pm := new(big.Int).Mod(p, big.NewInt(840)).Int64()
	ok := false
	switch g {
	case 2:
		ok = pm%8 == 7
	case 3:
		ok = pm%3 == 2
	case 4:
		ok = true
	case 5:
		ok = pm%5 == 1 || pm%5 == 4
	case 6:
		ok = pm%24 == 19 || pm%24 == 23
	case 7:
		ok = pm%7 == 3 || pm%7 == 5 || pm%7 == 6
	}
	if !ok {
		return errors.New("mtproto: bad generator g")
	}
	return mtCheckRange(ga, p)
}

func mtCheckRange(x, p *big.Int) error {
	lo := new(big.Int).Lsh(big.NewInt(1), 2048-64)
	hi := new(big.Int).Sub(p, lo)
	if x.Cmp(lo) <= 0 || x.Cmp(hi) >= 0 {
		return errors.New("mtproto: DH value out of safe range")
	}
	return nil
}

func mtTmpKeyIV(newNonce, serverNonce []byte) (key, iv []byte) {
	a := sha1sum(newNonce, serverNonce)
	b := sha1sum(serverNonce, newNonce)
	c := sha1sum(newNonce, newNonce)
	key = append(append([]byte{}, a[:]...), b[:12]...)
	iv = append(append(append([]byte{}, b[12:20]...), c[:]...), newNonce[:4]...)
	return
}

func mtHandshake(t *mtTransport, clk *mtClock, dc int) (res mtAuthResult, err error) {
	nonce := mtRandom(16)
	serverNonce, pq, fps, err := mtReqPQ(t, clk, nonce)
	if err != nil {
		return
	}
	var key mtRSAKey
	var fp int64
	for _, f := range fps {
		if k, ok := mtServerKeys[f]; ok {
			key, fp = k, f
			break
		}
	}
	if fp == 0 {
		return res, fmt.Errorf("mtproto: no known RSA key for server fingerprints %x", fps)
	}
	p, q, err := mtFactor(pq)
	if err != nil {
		return
	}
	newNonce := mtRandom(32)
	var in tlWriter
	in.u32(idPQInnerDC)
	in.bytes(new(big.Int).SetUint64(pq).Bytes())
	in.bytes(new(big.Int).SetUint64(p).Bytes())
	in.bytes(new(big.Int).SetUint64(q).Bytes())
	in.raw(nonce)
	in.raw(serverNonce)
	in.raw(newNonce)
	in.i32(int32(dc))
	enc, err := mtRSAPad(in.b, key)
	if err != nil {
		return
	}
	var w tlWriter
	w.u32(idReqDHParams)
	w.raw(nonce)
	w.raw(serverNonce)
	w.bytes(new(big.Int).SetUint64(p).Bytes())
	w.bytes(new(big.Int).SetUint64(q).Bytes())
	w.i64(fp)
	w.bytes(enc)
	r, err := t.plainCall(clk, w.b)
	if err != nil {
		return res, fmt.Errorf("req_DH_params: %w", err)
	}
	if r.u32() != idDHParamsOK || string(r.take(16)) != string(nonce) || string(r.take(16)) != string(serverNonce) {
		return res, errors.New("mtproto: server_DH_params_ok expected")
	}
	encAns := r.bytes()
	if r.err != nil || len(encAns) == 0 || len(encAns)%16 != 0 {
		return res, errMTBadPacket
	}
	tk, tiv := mtTmpKeyIV(newNonce, serverNonce)
	ans := igeCrypt(tk, tiv, encAns, false)
	if len(ans) < 32 {
		return res, errMTBadPacket
	}
	ar := &tlReader{b: ans[20:]}
	if ar.u32() != idDHInner || string(ar.take(16)) != string(nonce) || string(ar.take(16)) != string(serverNonce) {
		return res, errors.New("mtproto: bad server_DH_inner_data")
	}
	g := int(ar.i32())
	dhPrime := new(big.Int).SetBytes(ar.bytes())
	ga := new(big.Int).SetBytes(ar.bytes())
	serverTime := ar.i32()
	if ar.err != nil {
		return res, ar.err
	}
	used := len(ans) - 20 - len(ar.b)
	if h := sha1sum(ans[20 : 20+used]); string(h[:]) != string(ans[:20]) {
		return res, errors.New("mtproto: server_DH_inner_data hash mismatch")
	}
	if err = mtCheckDH(g, dhPrime, ga); err != nil {
		return
	}
	clk.setOffset(int64(uint32(serverTime)))

	bnum, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 2048))
	if err != nil {
		return
	}
	gb := new(big.Int).Exp(big.NewInt(int64(g)), bnum, dhPrime)
	if err = mtCheckRange(gb, dhPrime); err != nil {
		return
	}
	var ci tlWriter
	ci.u32(idClientDHInner)
	ci.raw(nonce)
	ci.raw(serverNonce)
	ci.i64(0)
	ci.bytes(gb.Bytes())
	h := sha1sum(ci.b)
	plain := append(h[:], ci.b...)
	for len(plain)%16 != 0 {
		plain = append(plain, mtRandom(1)...)
	}
	w = tlWriter{}
	w.u32(idSetClientDH)
	w.raw(nonce)
	w.raw(serverNonce)
	w.bytes(igeCrypt(tk, tiv, plain, true))
	r, err = t.plainCall(clk, w.b)
	if err != nil {
		return res, fmt.Errorf("set_client_DH_params: %w", err)
	}
	cid := r.u32()
	if string(r.take(16)) != string(nonce) || string(r.take(16)) != string(serverNonce) {
		return res, errors.New("mtproto: bad dh_gen nonces")
	}
	if cid != idDHGenOK {
		return res, fmt.Errorf("mtproto: DH exchange failed (%#x)", cid)
	}
	hash1 := r.raw(16)
	new(big.Int).Exp(ga, bnum, dhPrime).FillBytes(res.key[:])
	ah := sha1sum(res.key[:])
	want := sha1sum(newNonce, []byte{1}, ah[0:8])
	if string(want[4:20]) != string(hash1) {
		return res, errors.New("mtproto: new_nonce_hash1 mismatch")
	}
	var salt [8]byte
	for i := range salt {
		salt[i] = newNonce[i] ^ serverNonce[i]
	}
	res.salt = int64(binary.LittleEndian.Uint64(salt[:]))
	return res, nil
}

package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	idMsgContainer  = 0x73f1f8dc
	idRPCResult     = 0xf35c6d01
	idGzipPacked    = 0x3072cfa1
	idNewSession    = 0x9ec20908
	idRPCError      = 0x2144ca19
	idPong          = 0x347773c5
	idBadServerSalt = 0xedab447b
	idBadMsgNotif   = 0xa7eff811
	idMsgsAck       = 0x62d6b459
	idPing          = 0x7abe77ec

	mtIdleTimeout = 2 * time.Minute
)

var mtReadIdle = 20 * time.Second

type mtRPCError struct {
	Code int
	Msg  string
}

func (e *mtRPCError) Error() string { return fmt.Sprintf("telegram: %s (%d)", e.Msg, e.Code) }

func (e *mtRPCError) tail() (int, bool) {
	i := strings.LastIndexByte(e.Msg, '_')
	n, err := strconv.Atoi(e.Msg[i+1:])
	return n, i >= 0 && err == nil
}
func (e *mtRPCError) wait() (int, bool) {
	n, ok := e.tail()
	return n, ok && strings.Contains(e.Msg, "_WAIT_")
}
func (e *mtRPCError) migrate() (int, bool) {
	n, ok := e.tail()
	return n, ok && strings.Contains(e.Msg, "_MIGRATE_")
}

var errMTConnClosed = errors.New("mtproto: connection closed")

type mtResult struct {
	data  []byte
	err   error
	retry bool
}

type mtConn struct {
	dc        int
	tr        *mtTransport
	clk       *mtClock
	key       []byte
	sessionID int64
	onSalt    func(int64)
	readIdle  time.Duration

	wmu  sync.Mutex
	salt int64
	seq  int32

	mu      sync.Mutex
	pending map[int64]chan mtResult
	idle    *time.Timer
	dead    chan struct{}
	deadErr error
}

func mtNewConn(dc int, tr *mtTransport, clk *mtClock, key []byte, salt int64, onSalt func(int64)) *mtConn {
	c := &mtConn{dc: dc, tr: tr, clk: clk, key: key, salt: salt, onSalt: onSalt, readIdle: mtReadIdle,
		sessionID: int64(binary.LittleEndian.Uint64(mtRandom(8))),
		pending:   map[int64]chan mtResult{}, dead: make(chan struct{})}
	c.idle = time.AfterFunc(mtIdleTimeout, c.idleFire)
	go c.readLoop()
	return c
}

func (c *mtConn) alive() bool {
	select {
	case <-c.dead:
		return false
	default:
		return true
	}
}

func (c *mtConn) idleFire() {
	c.mu.Lock()
	busy := len(c.pending) > 0
	c.mu.Unlock()
	if busy {
		c.idle.Reset(mtIdleTimeout)
		return
	}
	c.close(errMTConnClosed)
}

func (c *mtConn) close(err error) {
	c.mu.Lock()
	select {
	case <-c.dead:
		c.mu.Unlock()
		return
	default:
	}
	c.deadErr = err
	close(c.dead)
	if c.idle != nil {
		c.idle.Stop()
	}
	for id, ch := range c.pending {
		ch <- mtResult{err: err}
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if c.tr != nil {
		c.tr.c.Close()
	}
}

func (c *mtConn) send(body []byte, content bool, ch chan mtResult) (int64, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	id := c.clk.newMsgID()
	seq := c.seq * 2
	if content {
		seq++
		c.seq++
	}
	c.mu.Lock()
	select {
	case <-c.dead:
		err := c.deadErr
		c.mu.Unlock()
		return 0, err
	default:
	}
	if ch != nil {
		c.pending[id] = ch
	}
	c.mu.Unlock()
	if err := c.tr.send(mtEncryptMsg(c.key, c.salt, c.sessionID, id, seq, body)); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		c.close(err)
		return 0, err
	}
	return id, nil
}

func (c *mtConn) call(ctx context.Context, body []byte) ([]byte, error) {
	for attempt := 0; attempt < 6; attempt++ {
		ch := make(chan mtResult, 1)
		id, err := c.send(body, true, ch)
		if err != nil {
			return nil, err
		}
		select {
		case r := <-ch:
			if r.retry {
				continue
			}
			c.idle.Reset(mtIdleTimeout)
			return r.data, r.err
		case <-ctx.Done():
			c.mu.Lock()
			delete(c.pending, id)
			c.mu.Unlock()
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("mtproto: too many resends")
}

func (c *mtConn) readLoop() {
	missed := 0
	for {
		pkt, err := c.tr.recv(c.readIdle)
		if errors.Is(err, errMTReadIdle) {
			c.mu.Lock()
			busy := len(c.pending) > 0
			c.mu.Unlock()
			if !busy {
				missed = 0
				continue
			}
			if missed++; missed > 1 {
				c.close(err)
				return
			}
			var w tlWriter
			w.u32(idPing)
			w.i64(int64(binaryID(mtRandom(4))))
			c.send(w.b, false, nil)
			continue
		}
		if err != nil {
			c.close(err)
			return
		}
		missed = 0
		_, msgID, seq, body, err := mtDecryptMsg(c.key, pkt, c.sessionID)
		if err != nil {
			c.close(err)
			return
		}
		var acks []int64
		c.handle(msgID, seq, body, &acks)
		if len(acks) > 0 {
			var w tlWriter
			w.u32(idMsgsAck)
			w.u32(idVector)
			w.i32(int32(len(acks)))
			for _, a := range acks {
				w.i64(a)
			}
			c.send(w.b, false, nil)
		}
	}
}

func (c *mtConn) deliver(id int64, r mtResult) {
	c.mu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if ch != nil {
		ch <- r
	}
}

func mtUngzip(p []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(p))
	if err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(zr, 64<<20))
	return out, err
}

func (c *mtConn) handle(msgID int64, seq int32, body []byte, acks *[]int64) {
	if seq&1 == 1 {
		*acks = append(*acks, msgID)
	}
	r := &tlReader{b: body}
	switch id := r.u32(); id {
	case idMsgContainer:
		for n := r.i32(); n > 0 && r.err == nil; n-- {
			mid, mseq, l := r.i64(), r.i32(), int(r.i32())
			if l < 0 || l > len(r.b) {
				return
			}
			c.handle(mid, mseq, r.take(l), acks)
		}
	case idGzipPacked:
		if raw, err := mtUngzip(r.bytes()); err == nil && r.err == nil {
			c.handle(msgID, seq, raw, acks)
		}
	case idRPCResult:
		req := r.i64()
		res := r.b
		if len(res) < 4 || r.err != nil {
			return
		}
		rr := &tlReader{b: res}
		switch rr.u32() {
		case idGzipPacked:
			raw, err := mtUngzip(rr.bytes())
			if err != nil {
				c.deliver(req, mtResult{err: err})
				return
			}
			res = raw
			rr = &tlReader{b: res}
			rr.u32()
		}
		if binaryID(res) == idRPCError {
			rr = &tlReader{b: res[4:]}
			code, msg := int(rr.i32()), rr.str()
			c.deliver(req, mtResult{err: &mtRPCError{code, msg}})
			return
		}
		c.deliver(req, mtResult{data: res})
	case idNewSession:
		r.i64()
		r.i64()
		if s := r.i64(); r.err == nil {
			c.setSalt(s)
		}
	case idBadServerSalt:
		bad, _, code, salt := r.i64(), r.i32(), r.i32(), r.i64()
		_ = code
		if r.err == nil {
			c.setSalt(salt)
			c.deliver(bad, mtResult{retry: true})
		}
	case idBadMsgNotif:
		bad, _, code := r.i64(), r.i32(), r.i32()
		if r.err != nil {
			return
		}
		switch code {
		case 16, 17:
			c.clk.setOffset(msgID >> 32)
			c.deliver(bad, mtResult{retry: true})
		case 32:
			c.wmu.Lock()
			c.seq += 64
			c.wmu.Unlock()
			c.deliver(bad, mtResult{retry: true})
		case 33:
			c.close(errors.New("mtproto: bad_msg_notification 33 (seqno too high)"))
		default:
			c.deliver(bad, mtResult{err: fmt.Errorf("mtproto: bad_msg_notification code %d", code)})
		}
	case idPong:
		req := r.i64()
		c.deliver(req, mtResult{data: body})
	}
}

func binaryID(p []byte) uint32 {
	if len(p) < 4 {
		return 0
	}
	return uint32(p[0]) | uint32(p[1])<<8 | uint32(p[2])<<16 | uint32(p[3])<<24
}

func (c *mtConn) setSalt(s int64) {
	c.wmu.Lock()
	c.salt = s
	c.wmu.Unlock()
	if c.onSalt != nil {
		c.onSalt(s)
	}
}

func (c *mtConn) ping(ctx context.Context) error {
	var w tlWriter
	w.u32(idPing)
	pid := int64(binaryID(mtRandom(4)))
	w.i64(pid)
	res, err := c.call(ctx, w.b)
	if err != nil {
		return err
	}
	r := &tlReader{b: res}
	if r.u32() != idPong || r.i64() == 0 || r.i64() != pid || r.err != nil {
		return errors.New("mtproto: bad pong")
	}
	return nil
}

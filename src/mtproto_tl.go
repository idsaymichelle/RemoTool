package main

import (
	"encoding/binary"
	"errors"
)

var errTLShort = errors.New("mtproto: truncated TL data")

type tlWriter struct{ b []byte }

func (w *tlWriter) u32(v uint32)   { w.b = binary.LittleEndian.AppendUint32(w.b, v) }
func (w *tlWriter) i32(v int32)    { w.u32(uint32(v)) }
func (w *tlWriter) i64(v int64)    { w.b = binary.LittleEndian.AppendUint64(w.b, uint64(v)) }
func (w *tlWriter) raw(p []byte)   { w.b = append(w.b, p...) }
func (w *tlWriter) str(s string)   { w.bytes([]byte(s)) }
func (w *tlWriter) flags(v uint32) { w.u32(v) }

func (w *tlWriter) bytes(p []byte) {
	n := len(p)
	if n < 254 {
		w.b = append(w.b, byte(n))
		n++
	} else {
		w.b = append(w.b, 254, byte(len(p)), byte(len(p)>>8), byte(len(p)>>16))
		n = len(p) + 4
	}
	w.b = append(w.b, p...)
	for ; n%4 != 0; n++ {
		w.b = append(w.b, 0)
	}
}

type tlReader struct {
	b   []byte
	err error
}

func (r *tlReader) take(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.b) {
		r.err = errTLShort
		return make([]byte, max(n, 0)&0xffff)
	}
	p := r.b[:n]
	r.b = r.b[n:]
	return p
}
func (r *tlReader) u32() uint32 { return binary.LittleEndian.Uint32(r.take(4)) }
func (r *tlReader) i32() int32  { return int32(r.u32()) }
func (r *tlReader) i64() int64  { return int64(binary.LittleEndian.Uint64(r.take(8))) }
func (r *tlReader) raw(n int) []byte {
	return append([]byte(nil), r.take(n)...)
}
func (r *tlReader) bytes() []byte {
	first := r.take(1)[0]
	n, hdr := int(first), 1
	if first == 254 {
		h := r.take(3)
		n, hdr = int(h[0])|int(h[1])<<8|int(h[2])<<16, 4
	} else if first == 255 {
		r.err = errTLShort
	}
	p := r.raw(n)
	r.take((4 - (hdr+n)%4) % 4)
	return p
}
func (r *tlReader) str() string { return string(r.bytes()) }

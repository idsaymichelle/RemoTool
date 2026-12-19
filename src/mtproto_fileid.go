package main

import (
	"encoding/base64"
	"errors"
	"fmt"
)

const (
	mtFTThumbnail = 0
	mtFTProfile   = 1
	mtFTPhoto     = 2
	mtFTLast      = 19
)

type mtFileID struct {
	Type      int
	DC        int
	ID        int64
	Hash      int64
	Ref       []byte
	ThumbType byte
	SrcType   int
}

func mtRLEDecode(s []byte) []byte {
	var out []byte
	for i := 0; i < len(s); i++ {
		if s[i] == 0 && i+1 < len(s) {
			for n := int(s[i+1]); n > 0; n-- {
				out = append(out, 0)
			}
			i++
			continue
		}
		out = append(out, s[i])
	}
	return out
}

func mtDecodeFileID(s string) (*mtFileID, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("file_id: %w", err)
	}
	d := mtRLEDecode(raw)
	if len(d) < 2 {
		return nil, errors.New("file_id: too short")
	}
	if v := d[len(d)-1]; v != 4 {
		return nil, fmt.Errorf("file_id: unsupported version %d", v)
	}
	sub := d[len(d)-2]
	r := &tlReader{b: d[:len(d)-1]}
	typ := r.u32()
	f := &mtFileID{Type: int(typ &^ (1<<24 | 1<<25)), DC: int(r.u32())}
	if typ&(1<<24) != 0 {
		return nil, errors.New("file_id: web location files are not downloadable via MTProto")
	}
	if typ&(1<<25) != 0 {
		f.Ref = r.bytes()
	}
	f.ID, f.Hash = r.i64(), r.i64()
	if r.err != nil {
		return nil, r.err
	}
	if f.Type >= mtFTLast {
		return nil, fmt.Errorf("file_id: unknown type %d", f.Type)
	}
	switch f.Type {
	case mtFTProfile:
		return nil, errors.New("file_id: profile photos are not supported")
	case mtFTPhoto, mtFTThumbnail:
		if sub < 32 {
			return nil, errors.New("file_id: legacy photo file_id is not supported")
		}
		if r.i32() != 1 {
			return nil, errors.New("file_id: unsupported photo size source")
		}
		f.SrcType = int(r.u32())
		f.ThumbType = byte(r.i32())
		if r.err != nil {
			return nil, r.err
		}
	}
	return f, nil
}

const (
	idInputDocumentFileLocation = 0xbad07584
	idInputPhotoFileLocation    = 0x40181ffe
)

func (f *mtFileID) location() []byte {
	var w tlWriter
	if f.Type == mtFTPhoto || (f.Type == mtFTThumbnail && f.SrcType == mtFTPhoto) {
		w.u32(idInputPhotoFileLocation)
	} else {
		w.u32(idInputDocumentFileLocation)
	}
	w.i64(f.ID)
	w.i64(f.Hash)
	w.bytes(f.Ref)
	if f.ThumbType != 0 {
		w.str(string([]byte{f.ThumbType}))
	} else {
		w.str("")
	}
	return w.b
}

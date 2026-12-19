package main

import (
	"crypto/aes"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"math/big"
	"math/bits"
)

func igeCrypt(key, iv, data []byte, encrypt bool) []byte {
	blk, err := aes.NewCipher(key)
	if err != nil || len(iv) != 32 || len(data)%16 != 0 {
		panic("mtproto: bad IGE parameters")
	}
	out := make([]byte, len(data))
	var x, y, tmp [16]byte
	copy(x[:], iv[:16])
	copy(y[:], iv[16:])
	if !encrypt {
		x, y = y, x
	}
	for i := 0; i < len(data); i += 16 {
		in := data[i : i+16]
		subtle.XORBytes(tmp[:], in, x[:])
		if encrypt {
			blk.Encrypt(tmp[:], tmp[:])
		} else {
			blk.Decrypt(tmp[:], tmp[:])
		}
		subtle.XORBytes(out[i:i+16], tmp[:], y[:])
		copy(x[:], out[i:i+16])
		copy(y[:], in)
	}
	return out
}

func sha256sum(parts ...[]byte) [32]byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	var o [32]byte
	h.Sum(o[:0])
	return o
}

func sha1sum(parts ...[]byte) [20]byte {
	h := sha1.New()
	for _, p := range parts {
		h.Write(p)
	}
	var o [20]byte
	h.Sum(o[:0])
	return o
}

func mtKDF(authKey, msgKey []byte, x int) (aesKey, aesIV []byte) {
	a := sha256sum(msgKey, authKey[x:x+36])
	b := sha256sum(authKey[40+x:40+x+36], msgKey)
	aesKey = append(append(append([]byte{}, a[0:8]...), b[8:24]...), a[24:32]...)
	aesIV = append(append(append([]byte{}, b[0:8]...), a[8:24]...), b[24:32]...)
	return
}

func mtMsgKey(authKey, padded []byte, x int) []byte {
	h := sha256sum(authKey[88+x:88+x+32], padded)
	return h[8:24]
}

func mtRandom(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func mtEncryptMsg(authKey []byte, salt, sessionID, msgID int64, seqNo int32, body []byte) []byte {
	var w tlWriter
	w.i64(salt)
	w.i64(sessionID)
	w.i64(msgID)
	w.i32(seqNo)
	w.i32(int32(len(body)))
	w.raw(body)
	pad := 12 + int(mtRandom(1)[0])%64
	for (len(w.b)+pad)%16 != 0 {
		pad++
	}
	w.raw(mtRandom(pad))
	mk := mtMsgKey(authKey, w.b, 0)
	k, iv := mtKDF(authKey, mk, 0)
	id := sha1sum(authKey)
	out := append([]byte{}, id[12:20]...)
	out = append(out, mk...)
	return append(out, igeCrypt(k, iv, w.b, true)...)
}

var errMTBadPacket = errors.New("mtproto: bad encrypted packet")

func mtDecryptMsg(authKey []byte, pkt []byte, sessionID int64) (salt, msgID int64, seqNo int32, body []byte, err error) {
	if len(pkt) < 24+32 || (len(pkt)-24)%16 != 0 {
		return 0, 0, 0, nil, errMTBadPacket
	}
	id := sha1sum(authKey)
	if string(pkt[:8]) != string(id[12:20]) {
		return 0, 0, 0, nil, errMTBadPacket
	}
	mk := pkt[8:24]
	k, iv := mtKDF(authKey, mk, 8)
	plain := igeCrypt(k, iv, pkt[24:], false)
	if subtle.ConstantTimeCompare(mtMsgKey(authKey, plain, 8), mk) != 1 {
		return 0, 0, 0, nil, errMTBadPacket
	}
	r := tlReader{b: plain}
	salt = r.i64()
	if r.i64() != sessionID {
		return 0, 0, 0, nil, errMTBadPacket
	}
	msgID = r.i64()
	seqNo = r.i32()
	n := int(r.i32())
	if r.err != nil || n < 0 || n > len(r.b) {
		return 0, 0, 0, nil, errMTBadPacket
	}
	return salt, msgID, seqNo, r.b[:n], nil
}

var errMTFactor = errors.New("mtproto: pq does not factor (bad server reply)")

const mtFactorMaxSteps = 1 << 23

func mtFactor(pq uint64) (p, q uint64, err error) {
	isPrime := func(v uint64) bool { return new(big.Int).SetUint64(v).ProbablyPrime(16) }
	if pq < 6 || isPrime(pq) {
		return 0, 0, errMTFactor
	}
	done := func(d uint64) (uint64, uint64, error) {
		p, q := d, pq/d
		if p > q {
			p, q = q, p
		}
		if p == q || p*q != pq || !isPrime(p) || !isPrime(q) {
			return 0, 0, errMTFactor
		}
		return p, q, nil
	}
	if pq%2 == 0 {
		return done(2)
	}
	mulmod := func(a, b, m uint64) uint64 {
		hi, lo := bits.Mul64(a, b)
		_, r := bits.Div64(hi%m, lo, m)
		return r
	}
	gcd := func(a, b uint64) uint64 {
		for b != 0 {
			a, b = b, a%b
		}
		return a
	}
	steps := 0
	for c := uint64(1); steps < mtFactorMaxSteps; c++ {
		x, y, d := uint64(2), uint64(2), uint64(1)
		f := func(v uint64) uint64 { return (mulmod(v, v, pq) + c) % pq }
		for d == 1 && steps < mtFactorMaxSteps {
			steps++
			x = f(x)
			y = f(f(y))
			if x > y {
				d = gcd(x-y, pq)
			} else {
				d = gcd(y-x, pq)
			}
		}
		if d != 1 && d != pq {
			return done(d)
		}
	}
	return 0, 0, errMTFactor
}

var mtRSAPEMs = []string{`-----BEGIN RSA PUBLIC KEY-----
MIIBCgKCAQEA6LszBcC1LGzyr992NzE0ieY+BSaOW622Aa9Bd4ZHLl+TuFQ4lo4g
5nKaMBwK/BIb9xUfg0Q29/2mgIR6Zr9krM7HjuIcCzFvDtr+L0GQjae9H0pRB2OO
62cECs5HKhT5DZ98K33vmWiLowc621dQuwKWSQKjWf50XYFw42h21P2KXUGyp2y/
+aEyZ+uVgLLQbRA1dEjSDZ2iGRy12Mk5gpYc397aYp438fsJoHIgJ2lgMv5h7WY9
t6N/byY9Nw9p21Og3AoXSL2q/2IJ1WRUhebgAdGVMlV1fkuOQoEzR7EdpqtQD9Cs
5+bfo3Nhmcyvk5ftB0WkJ9z6bNZ7yxrP8wIDAQAB
-----END RSA PUBLIC KEY-----`}

type mtRSAKey struct{ n, e *big.Int }

var mtServerKeys = func() map[int64]mtRSAKey {
	m := map[int64]mtRSAKey{}
	for _, s := range mtRSAPEMs {
		blk, _ := pem.Decode([]byte(s))
		pk, err := x509.ParsePKCS1PublicKey(blk.Bytes)
		if err != nil {
			panic(err)
		}
		k := mtRSAKey{pk.N, big.NewInt(int64(pk.E))}
		m[mtFingerprint(k)] = k
	}
	return m
}()

func mtFingerprint(k mtRSAKey) int64 {
	var w tlWriter
	w.bytes(k.n.Bytes())
	w.bytes(k.e.Bytes())
	h := sha1sum(w.b)
	return int64(binary.LittleEndian.Uint64(h[12:20]))
}

func mtRSAPad(data []byte, k mtRSAKey) ([]byte, error) {
	if len(data) > 144 {
		return nil, errors.New("mtproto: RSA_PAD data too long")
	}
	padded := append(append([]byte{}, data...), mtRandom(192-len(data))...)
	rev := make([]byte, 192)
	for i, b := range padded {
		rev[191-i] = b
	}
	var zeroIV [32]byte
	for {
		tempKey := mtRandom(32)
		h := sha256sum(tempKey, padded)
		aesEnc := igeCrypt(tempKey, zeroIV[:], append(append([]byte{}, rev...), h[:]...), true)
		ah := sha256sum(aesEnc)
		x := make([]byte, 32)
		subtle.XORBytes(x, tempKey, ah[:])
		m := new(big.Int).SetBytes(append(x, aesEnc...))
		if m.Cmp(k.n) >= 0 {
			continue
		}
		return new(big.Int).Exp(m, k.e, k.n).FillBytes(make([]byte, 256)), nil
	}
}

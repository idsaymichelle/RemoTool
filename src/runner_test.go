package main

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRunOutBufHeadTail(t *testing.T) {
	var b outBuf
	b.write([]byte("hello "))
	b.write([]byte("world"))
	if h, tl, d := b.parts(); string(h) != "hello world" || tl != nil || d != 0 {
		t.Fatal(string(h), tl, d)
	}
	if string(b.tailBytes(5)) != "world" {
		t.Fatal("tail of short stream")
	}
	var all bytes.Buffer
	chunk := []byte(strings.Repeat("0123456789abcdef", 1000))
	b = outBuf{}
	for i := 0; i < 100; i++ {
		c := append([]byte{byte('A' + i%26)}, chunk...)
		all.Write(c)
		b.write(c)
	}
	whole := all.Bytes()
	h, tl, d := b.parts()
	if int64(len(whole)) != b.total || len(h) != headMax || len(tl) != tailMax || d != b.total-headMax-tailMax {
		t.Fatalf("sizes %d %d %d total %d", len(h), len(tl), d, b.total)
	}
	if !bytes.Equal(h, whole[:headMax]) || !bytes.Equal(tl, whole[len(whole)-tailMax:]) {
		t.Fatal("head/tail content")
	}
	if !bytes.Equal(b.tailBytes(viewMax), whole[len(whole)-viewMax:]) {
		t.Fatal("view tail")
	}
	b = outBuf{}
	b.write(whole)
	h, tl, d = b.parts()
	if !bytes.Equal(h, whole[:headMax]) || !bytes.Equal(tl, whole[len(whole)-tailMax:]) || d != int64(len(whole)-headMax-tailMax) {
		t.Fatal("giant write")
	}
}

func TestRunExportUTF8(t *testing.T) {
	var b outBuf
	b.write([]byte(strings.Repeat("я", headMax/2+500)))
	b.write([]byte(strings.Repeat("ж", tailMax)))
	b.write([]byte("конец"))
	h, tl, d := b.parts()
	if d == 0 {
		t.Fatal("expected dropped bytes")
	}
	out := exportOf(h, tl, d)
	if !utf8.ValidString(out) || !strings.Contains(out, "skipped") || !strings.HasSuffix(out, "конец") || !strings.HasPrefix(out, "яяя") {
		t.Fatal("export broken", len(out))
	}
	if v := utf8Trim(b.tailBytes(1001), false); !utf8.Valid(v) {
		t.Fatal("view tail must start on a rune")
	}
}

func TestRunNoDropExportIsWhole(t *testing.T) {
	var b outBuf
	b.write([]byte("a\r\nb\n"))
	h, tl, d := b.parts()
	if exportOf(h, tl, d) != "a\nb\n" {
		t.Fatal("whole stream expected")
	}
}

func TestJobTimeoutStatus(t *testing.T) {
	j := &job{}
	stopJobWhy(j, true)
	if !j.stopped || !j.timedOut {
		t.Fatal("timeout flag")
	}
	j = &job{}
	stopJobWhy(j, false)
	stopJobWhy(j, true)
	if j.timedOut {
		t.Fatal("manual stop must not turn into a timeout")
	}
	j.done = true
	k := &job{done: true}
	stopJobWhy(k, true)
	if k.stopped {
		t.Fatal("finished job untouched")
	}
}

func TestExtractCodeUnknownFence(t *testing.T) {
	if l, c, ok := extractCode("```ruby\nputs 1\n```", nil); !ok || l != "ruby" || c != "puts 1\n" {
		t.Fatal(l, c, ok)
	}
	if _, _, ok := extractCode("```python\n```", nil); ok {
		t.Fatal("empty block must not run")
	}
	if l, _, ok := extractCode("```dir```", nil); !ok || l != "" {
		t.Fatal("one-line block keeps running as shell")
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestBackupSealOpen(t *testing.T) {
	plain := []byte(`{"remotool":1}`)
	blob, err := bkSeal(plain, "correct horse", 2000)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, plain) {
		t.Fatal("plaintext in the file")
	}
	got, err := bkOpen(blob, "correct horse")
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatal(err, got)
	}
	if _, err := bkOpen(blob, "wrong pass"); err != errBkOpen {
		t.Fatal("wrong password:", err)
	}
	for i := range blob {
		bad := bytes.Clone(blob)
		bad[i] ^= 1
		if _, err := bkOpen(bad, "correct horse"); err == nil {
			t.Fatal("tampered byte", i, "accepted")
		}
	}
	if _, err := bkOpen([]byte("hello"), "x"); err == nil || !strings.Contains(err.Error(), "not a RemoTool") {
		t.Fatal(err)
	}
	b2, _ := bkSeal(plain, "correct horse", 2000)
	if bytes.Equal(blob, b2) {
		t.Fatal("salt and nonce must be random")
	}
}

func TestBackupParse(t *testing.T) {
	p := bkPayload{rtExport: rtExport{RemoTool: 1, Exported: "2026-01-02T03:04:05Z", Favorites: map[string]string{"a": "b"}},
		Modules: map[string]json.RawMessage{"macros": json.RawMessage(`{"x":1}`)}, From: "Home"}
	plain, _ := json.Marshal(p)
	if !strings.Contains(string(plain), `"remotool":1`) || !strings.Contains(string(plain), `"favorites"`) {
		t.Fatal("embedded export must be flattened:", string(plain))
	}
	blob, _ := bkSeal(plain, "password1", 2000)
	got, err := bkParse(blob, "password1")
	if err != nil || got.Favorites["a"] != "b" || got.From != "Home" || string(got.Modules["macros"]) != `{"x":1}` {
		t.Fatal(err, got)
	}
	p.Modules = map[string]json.RawMessage{"users.extra": json.RawMessage(`[1]`)}
	plain, _ = json.Marshal(p)
	blob, _ = bkSeal(plain, "password1", 2000)
	if _, err := bkParse(blob, "password1"); err == nil {
		t.Fatal("users.extra accepted")
	}
	blob, _ = bkSeal([]byte(`{"remotool":9}`), "password1", 2000)
	if _, err := bkParse(blob, "password1"); err == nil {
		t.Fatal("foreign payload accepted")
	}
}

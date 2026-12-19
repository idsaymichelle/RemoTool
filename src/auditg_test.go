package main

import "testing"

func TestCkPingMsLocalized(t *testing.T) {
	for in, want := range map[string]int{
		"Reply from 1.1.1.1: bytes=32 time=14ms TTL=117":     14,
		"Ответ от 1.1.1.1: число байт=32 время=14мс TTL=117": 14,
		"Reply from 10.0.0.1: bytes=32 time<1ms TTL=64":      1,
		"Pinging timeserver.local with 32 bytes":             0,
	} {
		if got := ckPingMs(in); got != want {
			t.Errorf("%q: %d, want %d", in, got, want)
		}
	}
}

func TestAppsUninstallOwnerOnly(t *testing.T) {
	roleFixture(t)
	for _, d := range []string{"ap:pu:x", "ap:wun:k:1", "ap:wup:k:1", "ap:wua", "ph:cp:1"} {
		if allowedButton(11, d) || !allowedButton(1, d) {
			t.Errorf("%s must be owner-only", d)
		}
	}
	if !allowedButton(11, "ap:r:1") {
		t.Error("operator keeps Launch")
	}
}

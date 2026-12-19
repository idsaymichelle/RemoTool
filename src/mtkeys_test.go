package main

import "testing"

func TestMkEnvLines(t *testing.T) {
	old := "BOT_TOKEN=1:abc\r\nOWNER_ID=5\nAPI_ID=1\nAPI_HASH=x\n"
	if got := envLines(old, [][2]string{{"API_ID", "42"}, {"API_HASH", "ff"}}); got != "BOT_TOKEN=1:abc\nOWNER_ID=5\nAPI_ID=42\nAPI_HASH=ff\n" {
		t.Fatalf("%q", got)
	}
	if got := envLines(old, [][2]string{{"API_ID", ""}, {"API_HASH", ""}}); got != "BOT_TOKEN=1:abc\nOWNER_ID=5\n" {
		t.Fatalf("%q", got)
	}
	if got := envLines("", [][2]string{{"API_ID", "7"}, {"API_HASH", "aa"}}); got != "API_ID=7\nAPI_HASH=aa\n" {
		t.Fatalf("%q", got)
	}
}

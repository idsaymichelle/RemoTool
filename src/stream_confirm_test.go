package main

import "testing"

func TestStConfirmScreenBackKeepsSource(t *testing.T) {
	for _, src := range []string{"", "cam", "mic"} {
		_, rows := stConfirmScreen(src)
		last := rows[len(rows)-1]
		found := false
		for _, b := range last {
			if b["callback_data"] == "p:st:ok"+src {
				found = true
			}
		}
		if !found {
			t.Errorf("src %q: the refresh row does not keep st:ok%s: %v", src, src, last)
		}
	}
}

func TestStConfirmTestRunsTest(t *testing.T) {
	_, rows := stConfirmScreen("test")
	if rows[0][0]["callback_data"] != "st:usetest" {
		t.Fatal(rows[0])
	}
}

package main

import "testing"

func TestIsCode(t *testing.T) {
	for in, want := range map[string]bool{"123456": true, "000000": true, "+12345": false, "-12345": false, "12345": false, "1234567": false,
		"12 456": false, "١٢٣٤٥٦": false, "12345a": false, "": false} {
		if isCode(in) != want {
			t.Errorf("isCode(%q)", in)
		}
	}
}

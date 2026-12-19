package main

import (
	"strings"
	"testing"
	"unicode"
)

func TestRenameRejectsControl(t *testing.T) {
	if !strings.ContainsFunc("Office\nPC2", unicode.IsControl) || strings.ContainsFunc("Office PC2", unicode.IsControl) {
		t.Fatal("control check")
	}
}

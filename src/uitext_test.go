package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestUITextSafeForTelegram(t *testing.T) {
	style := regexp.MustCompile(`btnStyle\((?:[^()\n]|\([^()\n]*\))*,\s*"([a-z]+)"\)`)
	cmd := regexp.MustCompile(`[^\w\s<>:/.\\~%{(\[` + "`" + `'-]/[A-Za-z]`)
	lit := regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range style.FindAllStringSubmatch(string(b), -1) {
			if m[1] != "danger" && m[1] != "success" && m[1] != "primary" {
				t.Errorf("%s: button style %q is not one Telegram accepts", f, m[1])
			}
		}
		for _, s := range lit.FindAllString(string(b), -1) {
			if in := s[1 : len(s)-1]; !strings.Contains(in, "http") && cmd.MatchString(in) {
				t.Errorf("%s: text that Telegram shows as a command: %s", f, s)
			}
		}
	}
}

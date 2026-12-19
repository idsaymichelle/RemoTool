package main

import (
	"strings"
	"testing"
)

func TestDvAction(t *testing.T) {
	for in, want := range map[string]string{"": "status", "ON": "on", " off ": "off", "toggle": "toggle", "выкл": "off", "0": "off"} {
		if got, ok := dvAction(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	if _, ok := dvAction("junk"); ok {
		t.Error("junk must be rejected")
	}
}

func TestDvFilters(t *testing.T) {
	if !dvHidden("") || !dvHidden("WAN Miniport (IP)") || dvHidden("Intel Wi-Fi 6") {
		t.Error("dvHidden")
	}
	if !dvPhysical(`pci\ven_8086`) || dvPhysical(`ROOT\VMS_MP`) || dvPhysical(`SWD\X`) {
		t.Error("dvPhysical")
	}
}

func TestDvTexts(t *testing.T) {
	s := dvFormatList("Mice", []dvDevice{{Name: "A", Enabled: true}, {Name: "B"}, {Name: "C", Enabled: true, Problem: true}})
	if !strings.Contains(s, "🟢 A") || !strings.Contains(s, "⚪ B") || !strings.Contains(s, "⚠️ C") {
		t.Error(s)
	}
	if !strings.Contains(dvFormatList("X", nil), "no devices found") {
		t.Error("empty list")
	}
	if !strings.Contains(dvPrivacyText("camera", false), "Camera") || !strings.Contains(dvPrivacyText("microphone", true), "allowed") {
		t.Error("privacy")
	}
	if !strings.Contains(netRestoreGuide(), "netsh interface set interface") || !strings.Contains(netRestoreGuide(), "Step 1") {
		t.Error("guide")
	}
}

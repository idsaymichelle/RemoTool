package main

import (
	"testing"
)

func TestCamParseDevices(t *testing.T) {
	out := `[dshow @ 0000] "Integrated Camera" (video)
[dshow @ 0000]   Alternative name "@device_pnp_\\?\usb#vid"
[dshow @ 0000] "Microphone Array (Realtek(R) Audio)" (audio)
[dshow @ 0000]   Alternative name "@device_cm_{33D9A762}"
[dshow @ 0000] "OBS Virtual Camera" (video)
[dshow @ 0000] "USB Capture" (audio, video)
[dshow @ 0000] "Odd thing" (none)`
	v, a := camParseDevices(out)
	if len(v) != 3 || v[0] != "Integrated Camera" || v[2] != "USB Capture" || len(a) != 2 || a[0] != "Microphone Array (Realtek(R) Audio)" || a[1] != "USB Capture" {
		t.Fatal(v, a)
	}
	if camPick(v, 5) != "USB Capture" || camPick(nil, 0) != "" {
		t.Fatal("pick")
	}
}

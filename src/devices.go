package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type dvDevice struct {
	ID, Name, Class  string
	Enabled, Problem bool
}

var dvElevated = func() bool { return false }

const (
	dvOnlyWin   = "available on Windows only"
	dvNeedAdmin = "🔒 Turning Windows devices on and off requires administrator rights.\n\nWithout them these are available:\n• microphone, camera and microphone privacy\n• Wi-Fi."
	dvNA        = "not available on this PC yet"
)

func dvAction(arg string) (act string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "", "status", "статус":
		return "status", true
	case "on", "1", "вкл", "включить":
		return "on", true
	case "off", "0", "выкл", "выключить":
		return "off", true
	case "toggle", "переключить":
		return "toggle", true
	}
	return "status", false
}

const dvBadArg = "unknown parameter: use on, off or toggle"

func dvHidden(name string) bool {
	n := strings.ToLower(name)
	if n == "" {
		return true
	}
	for _, s := range []string{"miniport", "kernel debug", "teredo", "6to4", "isatap", "loopback"} {
		if strings.Contains(n, s) {
			return true
		}
	}
	return false
}

func dvPhysical(id string) bool {
	u := strings.ToUpper(id)
	for _, p := range []string{`PCI\`, `USB\`, `ACPI\`, `SD\`} {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	return false
}

func dvFormatList(title string, devs []dvDevice) string {
	if len(devs) == 0 {
		return title + ": no devices found"
	}
	var b strings.Builder
	b.WriteString(title + ":\n")
	for _, d := range devs {
		mark := "🟢"
		switch {
		case d.Problem:
			mark = "⚠️"
		case !d.Enabled:
			mark = "⚪"
		}
		b.WriteString(mark + " " + d.Name + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func dvPrivacyText(kind string, allow bool) string {
	name, icon := "microphone", "🎙"
	if kind == "camera" {
		name, icon = "camera", "📷"
	}
	s := " blocked"
	if allow {
		s = " allowed"
	}
	return icon + " " + strings.ToUpper(name[:1]) + name[1:] + " access for apps:" + s +
		"\n(blocking applies to apps: a program that is already running may keep recording)"
}

func dvMicText(muted bool) string {
	if muted {
		return "🎙 Microphone is muted"
	}
	return "🎙 Microphone is on"
}

var dvClassNames = map[string][]string{
	"net": {"net"}, "bt": {"bluetooth"}, "camera": {"camera"}, "image": {"image"},
	"kbd": {"keyboard"}, "mouse": {"mouse"}, "media": {"media"}, "audio": {"audioendpoint"},
}

func dvFromDm(all []dmDev, class string) []dvDevice {
	var res []dvDevice
	for _, d := range all {
		if !d.Present || dvHidden(d.Name) {
			continue
		}
		for _, n := range dvClassNames[class] {
			if strings.EqualFold(d.Class, n) {
				res = append(res, dvDevice{ID: d.ID, Name: d.Name, Class: class,
					Enabled: d.Started, Problem: d.Problem != 0 && d.Problem != dmProbDisabled})
				break
			}
		}
	}
	return res
}

func deviceList(class string) []dvDevice { return dvFromDm(dmDevices(true), class) }

func deviceToggle(id string, enable bool) string {
	if runtime.GOOS != "windows" {
		return dvOnlyWin
	}
	if !dvElevated() {
		return dvNeedAdmin
	}
	if !enable {
		d, ok := dvFindDm(id)
		if !ok {
			return "❌ Device not found"
		}
		if why := dmGuardOpt(dmDevices(false), d, true); why != "" {
			return why
		}
	}
	err := dmSetFn(id, enable)
	if err == nil {
		dmPatch(id, enable)
	}
	if err != nil {
		return "❌ Could not change the device: " + err.Error()
	}
	if enable {
		return "✅ Device turned on"
	}
	return "✅ Device turned off"
}

func dvFindDm(id string) (dmDev, bool) {
	for _, refresh := range []bool{false, true} {
		for _, d := range dmDevices(refresh) {
			if strings.EqualFold(d.ID, id) {
				return d, true
			}
		}
	}
	return dmDev{}, false
}

func bluetoothRadio(arg string) string {
	act, ok := dvAction(arg)
	if !ok {
		return dvBadArg
	}
	var radios []dvDevice
	for _, d := range deviceList("bt") {
		if dvPhysical(d.ID) {
			radios = append(radios, d)
		}
	}
	if len(radios) == 0 {
		return "Bluetooth adapter not found"
	}
	on := false
	for _, d := range radios {
		on = on || d.Enabled
	}
	if act == "status" {
		return dvFormatList("Bluetooth", radios)
	}
	if act == "toggle" {
		act = map[bool]string{true: "off", false: "on"}[on]
	}
	if !dvElevated() {
		return "🔒 Bluetooth is turned off as a Windows device, which requires administrator rights.\nManually: Settings > Bluetooth & devices."
	}
	res := ""
	for _, d := range radios {
		if d.Enabled == (act == "on") {
			continue
		}
		res += d.Name + ": " + deviceToggle(d.ID, act == "on") + "\n"
	}
	if res == "" {
		return "Bluetooth is already in the requested state"
	}
	return "Bluetooth:\n" + strings.TrimSpace(res)
}

type dvNetState struct {
	IDs  []string `json:"ids"`
	Wifi bool     `json:"wifi"`
	Air  bool     `json:"air,omitempty"`
	At   int64    `json:"at,omitempty"`
}

var (
	dvMu    sync.Mutex
	dvTimer *time.Timer
	dvSaved dvNetState
)

func dvStateFile() string { return filepath.Join(dataDir(), "netoff.json") }

func dvSave() {
	if b, err := json.Marshal(dvSaved); err == nil {
		if err := atomicWrite(dvStateFile(), b, 0o600); err != nil {
			logf("netoff.json: %v", err)
		}
	}
}

func dvDue(at int64, now time.Time) (time.Duration, bool) {
	d := time.Unix(at, 0).Sub(now)
	return d, d <= 0
}

func dvArm(d time.Duration) {
	if dvTimer != nil {
		dvTimer.Stop()
	}
	dvTimer = time.AfterFunc(d, func() { logf("netOn by timer: %s", netOn()) })
}

func netOffInit() {
	if runtime.GOOS != "windows" {
		return
	}
	dvMu.Lock()
	var s dvNetState
	if b, err := readWithBackup(dvStateFile()); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.At == 0 || (len(s.IDs) == 0 && !s.Wifi && !s.Air) {
		dvMu.Unlock()
		return
	}
	dvSaved = s
	d, due := dvDue(s.At, time.Now())
	if !due {
		dvArm(d)
	}
	dvMu.Unlock()
	if due {
		safeGo(func() { logf("netOn after restart: %s", netOn()) })
	}
}

func netOff(minutes int) string {
	if runtime.GOOS != "windows" {
		return dvOnlyWin
	}
	dvMu.Lock()
	defer dvMu.Unlock()
	var lines []string
	wasOn := wifiIsOn()
	if r := wifiRadio("off"); strings.HasPrefix(r, "✅") {
		dvSaved.Wifi = dvSaved.Wifi || wasOn
		lines = append(lines, "Wi-Fi turned off")
	} else {
		lines = append(lines, strings.ReplaceAll(wifiDisconnect(), "\n", " "))
	}
	if dvElevated() {
		for _, d := range deviceList("net") {
			if d.Enabled && dvPhysical(d.ID) && strings.HasPrefix(deviceToggle(d.ID, false), "✅") {
				dvSaved.IDs = append(dvSaved.IDs, d.ID)
				lines = append(lines, "adapter turned off: "+d.Name)
			}
		}
	} else {
		lines = append(lines, "Network adapters (cable) cannot be turned off without administrator rights.")
	}
	if dvTimer != nil {
		dvTimer.Stop()
		dvTimer = nil
	}
	dvSaved.At = 0
	if minutes > 0 {
		dvSaved.At = time.Now().Add(time.Duration(minutes) * time.Minute).Unix()
	}
	dvSave()
	tail := "\nTo restore: \"✅ Turn on\" or the manual guide \"📖 Guide\"."
	if minutes > 0 {
		dvArm(time.Duration(minutes) * time.Minute)
		tail = fmt.Sprintf("\nThe internet will come back by itself in %d min.", minutes)
	}
	return "🌐 Internet turned off:\n" + strings.Join(lines, "\n") + tail
}

var dvRadio = func(air bool, arg string) string {
	if air {
		return airplaneMode(arg)
	}
	return wifiRadio(arg)
}

func wifiIsOn() bool { return strings.Contains(wifiRadio("status"), ": on") }

func radioOff(air bool, minutes int) string {
	dvMu.Lock()
	defer dvMu.Unlock()
	arg := map[bool]string{true: "on", false: "off"}[air]
	wasOn := air || wifiIsOn()
	r := dvRadio(air, arg)
	if air && !strings.HasPrefix(r, "✈️ Airplane mode is on") || !air && !strings.HasPrefix(r, "✅") {
		return r
	}
	had := len(dvSaved.IDs) > 0 || dvSaved.Wifi || dvSaved.Air
	if air {
		dvSaved.Air = true
	} else if wasOn {
		dvSaved.Wifi = true
	}
	if had && dvSaved.At == 0 {
		dvSave()
		return r
	}
	dvSaved.At = max(dvSaved.At, time.Now().Add(time.Duration(minutes)*time.Minute).Unix())
	dvSave()
	d, _ := dvDue(dvSaved.At, time.Now())
	dvArm(d)
	return r + fmt.Sprintf("\nIt will come back by itself in %d min.", int((d+time.Minute-1)/time.Minute))
}

func netOn() string {
	if runtime.GOOS != "windows" {
		return dvOnlyWin
	}
	dvMu.Lock()
	defer dvMu.Unlock()
	if dvTimer != nil {
		dvTimer.Stop()
		dvTimer = nil
	}
	if len(dvSaved.IDs) == 0 && !dvSaved.Wifi && !dvSaved.Air {
		if b, err := readWithBackup(dvStateFile()); err == nil {
			json.Unmarshal(b, &dvSaved)
		}
	}
	if len(dvSaved.IDs) == 0 && !dvSaved.Wifi && !dvSaved.Air {
		return "The bot has not turned anything off.\n\n" + netRestoreGuide()
	}
	timed := dvSaved.At != 0
	var lines []string
	airFail, wifiFail := false, false
	if dvSaved.Air {
		r := dvRadio(true, "off")
		lines, airFail = append(lines, r), !strings.Contains(r, "Airplane mode is off")
	}
	if dvSaved.Wifi {
		r := wifiRadio("on")
		lines, wifiFail = append(lines, r), !strings.HasPrefix(r, "✅")
	}
	var failed []string
	for _, id := range dvSaved.IDs {
		r := deviceToggle(id, true)
		lines = append(lines, r)
		if !strings.HasPrefix(r, "✅") {
			failed = append(failed, id)
		}
	}
	dvSaved = dvNetState{}
	os.Remove(dvStateFile())
	os.Remove(dvStateFile() + ".bak")
	if len(failed) > 0 || airFail || wifiFail {
		dvSaved.IDs, dvSaved.Air, dvSaved.Wifi = failed, airFail, wifiFail
		if timed {
			dvSaved.At = time.Now().Add(10 * time.Minute).Unix()
			dvArm(10 * time.Minute)
		}
		dvSave()
		lines = append(lines, "Something is still off. Turn the internet on again once the bot has admin rights.")
	}
	return "🌐 Restoring the internet:\n" + strings.Join(lines, "\n")
}

func netRestoreGuide() string {
	return "When you need this: the bot turned the internet off and did not restore it by itself (\"Forever\" was chosen or the timer did not fire).\n" +
		"Follow the steps in order and check after each step whether the internet is back.\n\n" +
		"Step 1. The simplest.\n" +
		"• At the bottom right, next to the clock, click the network icon (globe, monitor or Wi-Fi).\n" +
		"• If the \"Airplane mode\" tile is highlighted, click it to turn it off.\n" +
		"• If the Wi-Fi tile is gray, click it to turn it on.\n\n" +
		"Step 2. Windows Settings.\n" +
		"• Press Win+I, then open \"Network & internet\". Wi-Fi or Ethernet opens.\n" +
		"• If it says \"Disabled\" next to it, click \"Enable\".\n\n" +
		"Step 3. The adapter was turned off as a device.\n" +
		"• Right-click \"Start\", then \"Device Manager\", and expand \"Network adapters\".\n" +
		"• Right-click the needed adapter (its name contains Wi-Fi, Ethernet, Realtek or Intel), then click \"Enable device\".\n" +
		"• If there is no such item but there is \"Disable device\", the adapter is already on.\n\n" +
		"Step 4. The command line.\n" +
		"• Press Win+R, type cmd, and press Ctrl+Shift+Enter (run as administrator).\n" +
		"• Enter: netsh interface show interface\n" +
		"• In the list, find the connection name (for example Ethernet or Wi-Fi) whose Admin State is \"Disabled\".\n" +
		"• Enter: netsh interface set interface \"Ethernet\" admin=enabled (replace Ethernet with your own name).\n\n" +
		"Step 5. If nothing helped: restart the PC. Adapters that the bot turned off turn on by themselves after a restart.\n\n" +
		"Step 6. Once the internet is back, the bot reconnects by itself. If it does not, close and start RemoTool again."
}

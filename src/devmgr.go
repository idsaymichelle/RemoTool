package main

import (
	"fmt"
	"hash/fnv"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const dmPageSize = 8

type dmDev struct {
	ID, Name, Class         string
	Present, Started        bool
	Problem                 uint32
	Provider, Version, Date string
}

const dmProbDisabled = 22

var (
	dmListFn   = dmEnumerate
	dmSetFn    = dmSetEnabled
	dmRescanFn = dmRescan
)

var dm struct {
	mu      sync.Mutex
	scan    sync.Mutex
	devs    []dmDev
	loaded  bool
	warming bool
	hidden  bool
	query   string
}

var dmAsync = runtime.GOOS == "windows"

func dmDevices(refresh bool) []dmDev {
	dm.mu.Lock()
	if !refresh && dm.loaded {
		d := dm.devs
		dm.mu.Unlock()
		return d
	}
	dm.mu.Unlock()
	dm.scan.Lock()
	defer dm.scan.Unlock()
	dm.mu.Lock()
	if !refresh && dm.loaded {
		d := dm.devs
		dm.mu.Unlock()
		return d
	}
	dm.mu.Unlock()
	devs := dmListFn(true)
	sort.SliceStable(devs, func(i, j int) bool {
		return strings.ToLower(devs[i].Name) < strings.ToLower(devs[j].Name)
	})
	dm.mu.Lock()
	dm.devs, dm.loaded = devs, true
	dm.mu.Unlock()
	return devs
}

func dmPatch(id string, enabled bool) {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	if !dm.loaded {
		return
	}
	devs := append([]dmDev(nil), dm.devs...)
	for i := range devs {
		if strings.EqualFold(devs[i].ID, id) {
			devs[i].Started = enabled
			devs[i].Problem = 0
			if !enabled {
				devs[i].Problem = dmProbDisabled
			}
		}
	}
	dm.devs = devs
}

func dmCached(done func()) ([]dmDev, bool) {
	dm.mu.Lock()
	if dm.loaded {
		d := dm.devs
		dm.mu.Unlock()
		return d, true
	}
	start := !dm.warming
	dm.warming = dm.warming || dmAsync
	dm.mu.Unlock()
	if !dmAsync {
		return dmDevices(false), true
	}
	if start {
		safeGo(func() {
			defer func() {
				dm.mu.Lock()
				dm.warming = false
				dm.mu.Unlock()
			}()
			dmDevices(false)
			if done != nil {
				done()
			}
		})
	}
	return nil, false
}

func dmHidden() bool { dm.mu.Lock(); defer dm.mu.Unlock(); return dm.hidden }

func dmSetHidden(v bool) { dm.mu.Lock(); dm.hidden = v; dm.mu.Unlock() }

func dmVisible(devs []dmDev, hidden bool) []dmDev {
	var r []dmDev
	for _, d := range devs {
		if d.Present || hidden {
			r = append(r, d)
		}
	}
	return r
}

func dmHasProblem(d dmDev) bool { return d.Present && d.Problem != 0 && d.Problem != dmProbDisabled }

func dmDisabled(d dmDev) bool { return d.Present && d.Problem == dmProbDisabled }

func dmProblems(devs []dmDev) []dmDev {
	var r []dmDev
	for _, d := range devs {
		if dmHasProblem(d) {
			r = append(r, d)
		}
	}
	return r
}

func dmHash(id string) string {
	h := fnv.New32a()
	h.Write([]byte(strings.ToUpper(id)))
	return fmt.Sprintf("%06x", h.Sum32()&0xffffff)
}

func dmFind(idx int, hash string) (dmDev, bool) {
	devs := dmDevices(false)
	if idx < 0 || idx >= len(devs) || dmHash(devs[idx].ID) != hash {
		return dmDev{}, false
	}
	return devs[idx], true
}

func dmIndexOf(id string) int {
	for i, d := range dmDevices(false) {
		if strings.EqualFold(d.ID, id) {
			return i
		}
	}
	return -1
}

var dmClassRu = map[string]string{
	"display": "Display adapters", "media": "Sound, video and game controllers", "net": "Network adapters", "usb": "USB controllers",
	"bluetooth": "Bluetooth", "keyboard": "Keyboards", "mouse": "Mice", "diskdrive": "Disk drives",
	"monitor": "Monitors", "camera": "Cameras", "image": "Imaging devices", "printqueue": "Print queues",
	"printer": "Printers", "hidclass": "Human Interface Devices", "system": "System devices",
	"processor": "Processors", "computer": "Computer", "scsiadapter": "Storage controllers",
	"hdc": "Disk controllers", "volume": "Volumes", "volumesnapshot": "Volume snapshots",
	"audioendpoint": "Audio inputs and outputs", "battery": "Batteries", "firmware": "Firmware",
	"softwarecomponent": "Software components", "softwaredevice": "Software devices",
	"ports": "Ports (COM and LPT)", "biometric": "Biometric devices", "securitydevices": "Security devices",
	"wpd": "Portable devices", "cdrom": "Optical drives", "sensor": "Sensors", "extension": "Extensions",
	"smartcardreader": "Smart card readers", "xboxcomposite": "Xbox", "usbdevice": "USB devices",
	"pcmcia": "PCMCIA cards", "1394": "IEEE 1394", "mtd": "Memory cards", "proximity": "Proximity devices",
}

func dmClassTitle(class string) string {
	if class == "" {
		return "Other devices"
	}
	if t, ok := dmClassRu[strings.ToLower(class)]; ok {
		return t
	}
	return class
}

func dmClassKey(class string) string {
	if class == "" {
		return "_"
	}
	return class
}

func dmClassFromKey(k string) string {
	if k == "_" {
		return ""
	}
	return k
}

type dmClassInfo struct {
	Class       string
	Title       string
	Count, Prob int
}

func dmClasses(devs []dmDev) []dmClassInfo {
	idx := map[string]int{}
	var r []dmClassInfo
	for _, d := range devs {
		k := strings.ToLower(d.Class)
		i, ok := idx[k]
		if !ok {
			i = len(r)
			idx[k] = i
			r = append(r, dmClassInfo{Class: d.Class, Title: dmClassTitle(d.Class)})
		}
		r[i].Count++
		if dmHasProblem(d) {
			r[i].Prob++
		}
	}
	sort.SliceStable(r, func(i, j int) bool {
		if (r[i].Class == "") != (r[j].Class == "") {
			return r[j].Class == ""
		}
		return r[i].Title < r[j].Title
	})
	return r
}

func dmInClass(devs []dmDev, class string) []dmDev {
	var r []dmDev
	for _, d := range devs {
		if strings.EqualFold(d.Class, class) {
			r = append(r, d)
		}
	}
	return r
}

func dmSearch(devs []dmDev, q string) []dmDev {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil
	}
	var r []dmDev
	for _, d := range devs {
		if strings.Contains(strings.ToLower(d.Name+"\n"+d.Class+"\n"+dmClassTitle(d.Class)+"\n"+d.ID+"\n"+d.Provider), q) {
			r = append(r, d)
		}
	}
	return r
}

func dmPage(n, page int) (from, to, pages, pg int) {
	pages = (n + dmPageSize - 1) / dmPageSize
	if pages == 0 {
		return 0, 0, 0, 0
	}
	pg = max(0, min(page, pages-1))
	return pg * dmPageSize, min(n, (pg+1)*dmPageSize), pages, pg
}

func dmProblemInfo(code uint32) (what, tryIt string) {
	switch code {
	case 1:
		return "the device is not configured", "tap \"Restart\" or reinstall the driver"
	case 3:
		return "not enough memory", "close unneeded programs and restart the PC"
	case 10:
		return "the device cannot start", "tap \"Restart\"; if that does not help, update the driver or restart the PC"
	case 12:
		return "resource conflict with another device", "restart the PC; on Windows 10/11 the conflict usually goes away by itself"
	case 14:
		return "a PC restart is needed", "restart the PC"
	case 18:
		return "the driver must be reinstalled", "remove the driver and install it again (manufacturer website)"
	case 19:
		return "registry settings error", "restart the PC; then reinstall the driver"
	case 21:
		return "the device is being removed", "wait a minute and refresh the list"
	case 22:
		return "turned off", "tap \"Turn on\""
	case 24:
		return "the device is missing or not working", "check the connection, then refresh the list"
	case 28:
		return "no driver installed", "install the driver from the manufacturer website or through Windows Update"
	case 31:
		return "the driver did not load", "tap \"Restart\"; if that does not help, reinstall the driver"
	case 39:
		return "the driver is corrupted or missing", "reinstall the driver"
	case 43:
		return "the device itself reported an error", "unplug it and plug it back in, tap \"Restart\""
	case 45:
		return "the device is not connected now", "connect it and refresh the list"
	case 52:
		return "the driver has no digital signature", "install a driver signed by the manufacturer"
	}
	return fmt.Sprintf("Windows error (code %d)", code), "tap \"Restart\" or restart the PC; you can look the code up on the internet"
}

func dmStatus(d dmDev) (text, hint string) {
	switch {
	case !d.Present:
		return "Not connected (hidden device)", "Windows remembers it, but it is not present now"
	case d.Problem == dmProbDisabled:
		return "Turned off", "tap \"Turn on\""
	case d.Problem != 0:
		w, h := dmProblemInfo(d.Problem)
		return fmt.Sprintf("Problem, code %d: %s", d.Problem, w), h
	}
	return "Working normally", ""
}

func dmMark(d dmDev) string {
	switch {
	case !d.Present:
		return "👻"
	case dmHasProblem(d):
		return "⚠️"
	case dmDisabled(d):
		return "⛔"
	}
	return "✅"
}

func dmShortID(id string) string {
	r := []rune(id)
	if len(r) <= 48 {
		return id
	}
	return string(r[:26]) + "…" + string(r[len(r)-20:])
}

func dmGuard(devs []dmDev, d dmDev) string { return dmGuardOpt(devs, d, false) }

func dmGuardOpt(devs []dmDev, d dmDev, allowNet bool) string {
	switch strings.ToLower(d.Class) {
	case "system", "computer", "processor", "diskdrive", "volume", "hdc", "scsiadapter", "firmware", "volumesnapshot":
		return "⛔ This is a system device (" + dmClassTitle(d.Class) + "): Windows may fail to start without it. The bot does not touch it. Turn it off manually in Device Manager if you are sure."
	case "keyboard", "mouse":
		if d.Present && d.Problem != dmProbDisabled && lastOfClass(devs, d) {
			what := map[string]string{"keyboard": "keyboard", "mouse": "mouse"}[strings.ToLower(d.Class)]
			return "⛔ This is the last enabled " + what + ": after turning it off there would be nothing to control the PC locally. Refused."
		}
	case "net":
		if !allowNet && dvPhysical(d.ID) && d.Present && d.Problem != dmProbDisabled {
			return "⛔ This is a network adapter: the bot may receive commands through it. If you turn off the wrong one, the connection is lost and can be restored only at the PC. The bot does not turn such adapters off.\nTo turn the internet off temporarily with an automatic restore, use \"📡 Network & radio\"."
		}
	}
	return ""
}

func lastOfClass(devs []dmDev, me dmDev) bool {
	for _, x := range devs {
		if strings.EqualFold(x.ID, me.ID) || !strings.EqualFold(x.Class, me.Class) || !x.Present || x.Problem == dmProbDisabled {
			continue
		}
		if strings.EqualFold(me.Class, "net") && !dvPhysical(x.ID) {
			continue
		}
		return false
	}
	return true
}

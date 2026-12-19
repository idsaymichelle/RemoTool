package main

import (
	"cmp"
	"context"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

var pcRepBusy atomic.Bool

var tagRe = regexp.MustCompile(`<[^>]*>`)

func plainHTML(s string) string { return html.UnescapeString(tagRe.ReplaceAllString(s, "")) }

func runTool(d time.Duration, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	c := exec.CommandContext(ctx, toolPath(name), args...)
	hideCmd(c)
	c.Env = childEnv()
	out, err := c.Output()
	s := strings.TrimSpace(strings.ReplaceAll(oemDecode(out), "\r\n", "\n"))
	if s == "" && err != nil {
		return "(not available: " + err.Error() + ")"
	}
	return s
}

func pcRepWait(d time.Duration, ready func() bool) {
	for end := time.Now().Add(d); !ready() && time.Now().Before(end); {
		time.Sleep(time.Second)
	}
}

func pcReportStart(chatID int64) string {
	if !pcRepBusy.CompareAndSwap(false, true) {
		return "The report is already being built"
	}
	post(chatID, "📄 Building the full PC report in the background. The file arrives as a new message.", "")
	safeGo(func() {
		defer pcRepBusy.Store(false)
		f := filepath.Join(filesDir, "PC-report-"+safeFileName(pcSelfName())+"-"+time.Now().Format("2006-01-02")+".txt")
		defer os.Remove(f)
		done := false
		defer func() {
			if !done {
				post(chatID, "❌ The PC report could not be built.", "")
			}
		}()
		if err := os.WriteFile(f, []byte(pcReport()), 0o600); err != nil {
			post(chatID, "❌ The report could not be saved: "+esc(err.Error()), "")
			done = true
			return
		}
		sendFile("sendDocument", "document", chatID, f, "📄 Full PC report: "+esc(pcSelfName()))
		done = true
	})
	return "Building the report"
}

func pcReport() string {
	var b strings.Builder
	sec := func(title string) { fmt.Fprintf(&b, "\n\n==================== %s ====================\n\n", title) }
	now := time.Now()
	s := sysSnapshot()
	host, _ := os.Hostname()
	fmt.Fprintf(&b, "PC REPORT: %s\nCreated: %s\n", pcSelfName(), now.Format("02.01.2006 15:04:05 MST"))

	sec("SUMMARY")
	fmt.Fprintf(&b, "Computer name:  %s\nUser:           %s\n", host, os.Getenv("USERNAME"))
	var wi wuInfo
	pcRepWait(90*time.Second, func() bool { _, _, ok := wuInfoGet(); return ok })
	if i, errT, ok := wuInfoGet(); ok && errT == "" {
		wi = i
		fmt.Fprintf(&b, "Windows:        %s, build %s\n", i.win(), i.build())
		if i.Inst > 0 {
			fmt.Fprintf(&b, "Installed on:   %s\n", time.Unix(i.Inst, 0).Format("02.01.2006"))
		}
	} else {
		fmt.Fprintf(&b, "Windows:        %s/%s\n", runtime.GOOS, runtime.GOARCH)
	}
	fmt.Fprintf(&b, "CPU cores:      %d\nCPU load:       %.0f%%\n", runtime.NumCPU(), s.CPUPercent)
	if s.MemTotal > 0 {
		fmt.Fprintf(&b, "RAM:            %s used of %s\n", human(float64(s.MemUsed)), human(float64(s.MemTotal)))
	}
	fmt.Fprintf(&b, "Uptime:         %s\nLocal IP:       %s\n", dur(int(s.UptimeSec)), localIP())
	if s.BatPercent >= 0 {
		fmt.Fprintf(&b, "Battery:        %d%%%s\n", s.BatPercent, map[bool]string{true: ", charging"}[s.BatCharging])
	}
	pcRepWait(15*time.Second, func() bool { ip, _ := infoSlow(); return ip != "" })
	if ip, gpu := infoSlow(); ip != "" || gpu != "" {
		if ip != "" {
			fmt.Fprintf(&b, "External IP:    %s\n", ip)
		}
		if gpu != "" {
			fmt.Fprintf(&b, "GPU:            %s\n", gpu)
		}
	}

	inv := invCollectFn()
	inv.Reboot = invPendingReboot()
	sec("HARDWARE")
	b.WriteString(plainHTML(invHardwareText(inv)))

	sec("DRIVES")
	for _, d := range fsDrives() {
		kind := "fixed"
		if d.Removable {
			kind = "USB / removable"
		}
		fmt.Fprintf(&b, "%-4s %-16s %s free of %s (%.0f%% used)\n", d.Root, kind, human(float64(d.Free)), human(float64(d.Total)), pct(d.Total-d.Free, d.Total))
	}

	sec("DEVICES (Device Manager)")
	devs := dmDevices(true)
	sort.SliceStable(devs, func(i, j int) bool {
		if devs[i].Class != devs[j].Class {
			return devs[i].Class < devs[j].Class
		}
		return devs[i].Name < devs[j].Name
	})
	cls := ""
	for _, d := range devs {
		if !d.Present || d.Name == "" {
			continue
		}
		if d.Class != cls {
			cls = d.Class
			fmt.Fprintf(&b, "\n[%s]\n", cls)
		}
		line := "  " + d.Name
		if d.Provider != "" || d.Version != "" {
			line += "  (driver " + strings.TrimSpace(d.Provider+" "+d.Version) + ")"
		}
		if d.Problem == dmProbDisabled {
			line += "  DISABLED"
		} else if d.Problem != 0 {
			line += fmt.Sprintf("  PROBLEM code %d", d.Problem)
		}
		b.WriteString(line + "\n")
	}

	sec("MONITORS")
	for i, m := range scrMonitors() {
		p := ""
		if m.Primary {
			p = ", main"
		}
		fmt.Fprintf(&b, "%d. %d×%d at (%d, %d)%s\n", i+1, m.W, m.H, m.X, m.Y, p)
	}

	sec("WINDOWS AND UPDATES")
	if wi.Bld != "" {
		fmt.Fprintf(&b, "PowerShell:     %s\n.NET Framework: %s\nEdge:           %s\nWebView2:       %s\n", wi.PS, cmp.Or(wuNetVer(wi.Net), "not found"), wi.Edge, wi.WV2)
	}
	b.WriteString("\n" + plainHTML(invHotfixText(inv, true)))
	if len(inv.Reboot) > 0 {
		b.WriteString("\nA restart is needed: " + strings.Join(inv.Reboot, ", ") + "\n")
	}

	sec("UPDATE HISTORY (Windows Update)")
	wuLoadHist()
	pcRepWait(90*time.Second, func() bool { wu.mu.Lock(); defer wu.mu.Unlock(); return !wu.histAt.IsZero() && !wu.histBusy })
	wu.mu.Lock()
	hs, herr := append([]wuHist(nil), wu.hist...), wu.histErr
	wu.mu.Unlock()
	if herr != "" {
		b.WriteString("Could not read: " + herr + "\n")
	}
	for _, h := range hs {
		res := map[int]string{1: "in progress", 2: "succeeded", 3: "succeeded with errors", 4: "failed", 5: "cancelled"}[h.Rc]
		if h.Op == 2 {
			res = "uninstall " + res
		}
		line := h.At.Local().Format("02.01.2006 15:04") + "  " + res
		if h.KB != "" {
			line += "  " + h.KB
		}
		line += "  " + h.Title
		if h.Rc >= 3 && h.Rc != 5 {
			if e := wuErrText(h.Hr, ""); e != "" {
				line += "  (" + e + ")"
			}
		}
		b.WriteString(line + "\n")
	}
	if len(hs) == 0 && herr == "" {
		b.WriteString("No entries.\n")
	}

	sec("SECURITY")
	pcRepWait(60*time.Second, func() bool { _, ok := syAVC.get("sec", 10*time.Minute, syFetchAV); return ok })
	if v, ok := syAVC.get("sec", 10*time.Minute, syFetchAV); ok {
		v.MP = syDefenderReg()
		b.WriteString(plainHTML(syRender(syAVLines(v, now))))
	}
	b.WriteString(plainHTML(syRender(append(syRegLines(now), syBitLockerLine()))))

	sec("ACCOUNTS")
	b.WriteString(plainHTML(invUsersText(inv)))
	sec("SHARED FOLDERS")
	b.WriteString(plainHTML(invSharesText(inv)))
	sec("CERTIFICATES")
	b.WriteString(plainHTML(invCertsText(inv, now, true)))

	sec("INSTALLED PROGRAMS")
	progs := apSortProgs(apProgsFn())
	fmt.Fprintf(&b, "%d programs\n\n", len(progs))
	for _, p := range progs {
		line := p.Name
		if p.Ver != "" {
			line += "  " + p.Ver
		}
		if p.Publisher != "" {
			line += "  (" + p.Publisher + ")"
		}
		if p.SizeKB > 0 {
			line += "  " + human(float64(p.SizeKB)*1024)
		}
		b.WriteString(line + "\n")
	}

	sec("RUNNING PROCESSES (by memory)")
	ps := listProcs()
	sort.Slice(ps, func(i, j int) bool { return ps[i].MemBytes > ps[j].MemBytes })
	fmt.Fprintf(&b, "%d processes\n\n", len(ps))
	for _, p := range ps {
		fmt.Fprintf(&b, "%7d  %8s  %s\n", p.PID, human(float64(p.MemBytes)), p.Name)
	}

	if runtime.GOOS == "windows" {
		sec("NETWORK (ipconfig /all)")
		b.WriteString(runTool(30*time.Second, "ipconfig", "/all"))
		sec("DRIVERS (driverquery)")
		b.WriteString(runTool(60*time.Second, "driverquery"))
		sec("WINDOWS SYSTEMINFO")
		b.WriteString(runTool(90*time.Second, "systeminfo"))
	}
	b.WriteString("\n\n— end of report —\n")
	return strings.ReplaceAll(b.String(), "\n", "\r\n")
}

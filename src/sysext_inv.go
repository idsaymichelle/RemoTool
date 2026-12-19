package main

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type invDIMM struct {
	Locator, Type, Vendor, Part string
	SizeMB                      uint32
	MHz                         int
}

type invSMBIOS struct {
	BIOSVendor, BIOSVersion, BIOSDate string
	Maker, Model, Serial              string
	BoardMaker, BoardModel            string
	CPU                               string
	CPUMHz                            int
	Slots                             []invDIMM
}

var invJunk = map[string]bool{"to be filled by o.e.m.": true, "default string": true, "system serial number": true,
	"not specified": true, "none": true, "n/a": true, "0": true, "unknown": true, "o.e.m.": true, "system product name": true,
	"system manufacturer": true, "system version": true, "base board serial number": true, "type1productconfigid": true}

func invClean(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if invJunk[strings.ToLower(s)] || strings.Trim(s, "0 ") == "" {
		return ""
	}
	return s
}

var invMemType = map[byte]string{0x12: "DDR", 0x13: "DDR2", 0x18: "DDR3", 0x1A: "DDR4", 0x1B: "LPDDR", 0x1C: "LPDDR2",
	0x1D: "LPDDR3", 0x1E: "LPDDR4", 0x22: "DDR5", 0x23: "LPDDR5"}

func invSMBIOSTable(raw []byte) []byte {
	if len(raw) < 8 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(raw[4:8]))
	if n < 0 || 8+n > len(raw) {
		return raw[8:]
	}
	return raw[8 : 8+n]
}

func invParseSMBIOS(t []byte) invSMBIOS {
	var r invSMBIOS
	le := binary.LittleEndian
	for i := 0; i+4 <= len(t); {
		typ, l := t[i], int(t[i+1])
		if l < 4 || i+l > len(t) || typ == 127 {
			break
		}
		f := t[i : i+l]
		j := i + l
		var strs []string
		if j+1 < len(t) && t[j] == 0 && t[j+1] == 0 {
			j += 2
		} else {
			for j < len(t) && t[j] != 0 {
				e := j
				for e < len(t) && t[e] != 0 {
					e++
				}
				strs = append(strs, string(t[j:e]))
				j = e + 1
			}
			j++
		}
		str := func(off int) string {
			if off >= len(f) {
				return ""
			}
			if n := int(f[off]); n > 0 && n <= len(strs) {
				return invClean(strs[n-1])
			}
			return ""
		}
		word := func(off int) int {
			if off+2 > len(f) {
				return 0
			}
			return int(le.Uint16(f[off:]))
		}
		switch typ {
		case 0:
			r.BIOSVendor, r.BIOSVersion, r.BIOSDate = str(4), str(5), str(8)
		case 1:
			r.Maker, r.Model, r.Serial = str(4), str(5), str(7)
		case 2:
			if r.BoardMaker == "" {
				r.BoardMaker, r.BoardModel = str(4), str(5)
			}
			if r.Serial == "" {
				r.Serial = str(7)
			}
		case 4:
			if name := str(0x10); name != "" && r.CPU == "" && (l <= 0x18 || f[0x18]&0x40 != 0) {
				r.CPU, r.CPUMHz = name, word(0x16)
			}
		case 17:
			if l < 0x15 {
				break
			}
			d := invDIMM{Locator: str(0x10)}
			switch sz := word(0x0C); {
			case sz == 0 || sz == 0xFFFF:
			case sz == 0x7FFF && l >= 0x20:
				d.SizeMB = le.Uint32(f[0x1C:]) & 0x7FFFFFFF
			case sz&0x8000 != 0:
				d.SizeMB = uint32(sz&0x7FFF) / 1024
			default:
				d.SizeMB = uint32(sz)
			}
			if d.SizeMB > 0 {
				d.Type = invMemType[f[0x12]]
				d.MHz = word(0x15)
				if c := word(0x20); l >= 0x22 && c > 0 {
					d.MHz = c
				}
				d.Vendor, d.Part = str(0x17), str(0x1A)
			}
			r.Slots = append(r.Slots, d)
		}
		i = j
	}
	return r
}

func invMB(mb uint32) string {
	if mb%1024 == 0 {
		return fmt.Sprintf("%d GB", mb/1024)
	}
	return fmt.Sprintf("%d MB", mb)
}

type invUser struct {
	Name            string
	Disabled, Admin bool
}

type invShare struct{ Name, Path, Remark string }

type invCert struct {
	Store, Name string
	NotAfter    time.Time
}

type invData struct {
	SM       invSMBIOS
	HaveSM   bool
	Users    []invUser
	Admins   []string
	UsersOK  bool
	Shares   []invShare
	SharesOK bool
	Certs    []invCert
	CertsOK  bool
	KBs      []invKB
	KBOK     bool
	Reboot   []string
}

var invCollectFn = invCollect

var invC syCache[invData]

func invMarkAdmins(users []invUser, members []string, host string) {
	set := map[string]bool{}
	for _, m := range members {
		dom, name, ok := strings.Cut(m, `\`)
		if ok && (strings.EqualFold(dom, host) || strings.EqualFold(dom, "MicrosoftAccount") || strings.EqualFold(dom, "AzureAD")) {
			set[strings.ToLower(name)] = true
		} else if !ok {
			set[strings.ToLower(m)] = true
		}
	}
	for i := range users {
		users[i].Admin = set[strings.ToLower(users[i].Name)]
	}
}

func invCertsExpiring(all []invCert, now time.Time, days int) []invCert {
	lim := now.AddDate(0, 0, days)
	var r []invCert
	for _, c := range all {
		if c.NotAfter.After(lim) || (c.Store == "ROOT" && c.NotAfter.Before(now)) {
			continue
		}
		r = append(r, c)
	}
	sort.SliceStable(r, func(i, j int) bool { return r[i].NotAfter.Before(r[j].NotAfter) })
	return r
}

func invKBs(names []string) []string {
	seen := map[int]bool{}
	var nums []int
	for _, n := range names {
		for i := 0; i+2 < len(n); i++ {
			if (n[i] != 'K' && n[i] != 'k') || (n[i+1] != 'B' && n[i+1] != 'b') {
				continue
			}
			j := i + 2
			for j < len(n) && n[j] >= '0' && n[j] <= '9' {
				j++
			}
			if v, err := strconv.Atoi(n[i+2 : j]); err == nil && j-i-2 >= 6 && !seen[v] {
				seen[v] = true
				nums = append(nums, v)
			}
			i = j - 1
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(nums)))
	out := make([]string, len(nums))
	for i, v := range nums {
		out[i] = "KB" + strconv.Itoa(v)
	}
	return out
}

type invPkg struct {
	Name  string
	State uint32
	At    time.Time
}

type invKB struct {
	KB    string
	State uint32
	At    time.Time
}

const (
	invStSuperseded = 0x50
	invStPending    = 0x60
	invStInstalled  = 0x70
)

func invKBMerge(pk []invPkg) []invKB {
	by := map[string]*invKB{}
	for _, p := range pk {
		ids := invKBs([]string{p.Name})
		if len(ids) == 0 && strings.Contains(strings.ToLower(p.Name), "rollupfix") {
			ids = []string{"Cumulative update"}
		}
		for _, id := range ids {
			k := by[id]
			if k == nil {
				k = &invKB{KB: id}
				by[id] = k
			}
			if p.State > k.State && p.State <= 0x80 {
				k.State = p.State
			}
			if p.At.After(k.At) {
				k.At = p.At
			}
		}
	}
	out := make([]invKB, 0, len(by))
	for _, k := range by {
		out = append(out, *k)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.After(out[j].At)
		}
		a, b := out[i].KB, out[j].KB
		if len(a) != len(b) {
			return len(a) > len(b)
		}
		return a > b
	})
	return out
}

func invPendingReboot() []string {
	var r []string
	if syRegKey(syWUKey + "RebootRequired") {
		r = append(r, "Windows Update")
	}
	if syRegKey(syCBSKey) {
		r = append(r, "component servicing")
	}
	if syRegHas(`SYSTEM\CurrentControlSet\Control\Session Manager`, "PendingFileRenameOperations") {
		r = append(r, "pending file rename")
	}
	return r
}

func invRows(nv []map[string]string) kbRows {
	return kbRows{
		{btn("💻 Hardware", "p:sy:inv"), btn("👤 Accounts", "p:sy:inv:u")},
		{btn("📁 Folders", "p:sy:inv:sh"), btn("🔐 Certs", "p:sy:inv:ce")},
		{btn("🩹 Patches", "p:sy:inv:hf"), btn("📄 Report", "sy:rep")},
		nv,
	}
}

func invScreen(page string) (string, kbRows) {
	page, _, _ = strings.Cut(page, ":")
	nv := nav("sy:inv")
	if page != "" {
		nv = nav("sy:inv:" + page)
	}
	head := "🧾 <b>Inventory</b>\n\n"
	d, ok := invC.get("inv", time.Minute, func() invData { d := invCollectFn(); d.Reboot = invPendingReboot(); return d })
	if !ok {
		return head + "<i>Collecting data...</i>", invRows(nv)
	}
	var body string
	switch page {
	case "u":
		body = invUsersText(d)
	case "sh":
		body = invSharesText(d)
	case "ce":
		body = invCertsText(d, time.Now(), false)
	case "hf":
		rows := invRows(nv)
		return head + invHotfixText(d, false), append(rows[:len(rows)-1:len(rows)-1], []map[string]string{btn("📜 Update history", "p:wu:h")}, nv)
	default:
		body = invHardwareText(d) + "\n" + invRebootText(d)
	}
	return head + body, invRows(nv)
}

func invLine(label, v string) string {
	if v == "" {
		return ""
	}
	return "• " + label + ": " + esc(v) + "\n"
}

func invHardwareText(d invData) string {
	if !d.HaveSM {
		return "Hardware: SMBIOS is not available on this PC.\n"
	}
	s := d.SM
	var b strings.Builder
	b.WriteString("<b>Computer</b>\n")
	b.WriteString(invLine("Manufacturer", s.Maker))
	b.WriteString(invLine("Model", s.Model))
	b.WriteString(invLine("Serial number", s.Serial))
	if s.BoardModel != "" {
		b.WriteString(invLine("Board", strings.TrimSpace(s.BoardMaker+" "+s.BoardModel)))
	}
	b.WriteString("\n<b>BIOS</b>\n")
	b.WriteString(invLine("Version", strings.TrimSpace(s.BIOSVendor+" "+s.BIOSVersion)))
	b.WriteString(invLine("Date", s.BIOSDate))
	b.WriteString("\n<b>Processor</b>\n")
	cpu := s.CPU
	if s.CPUMHz > 0 && cpu != "" {
		cpu += fmt.Sprintf(", %d MHz", s.CPUMHz)
	}
	b.WriteString(invLine("CPU", cpu))
	b.WriteString("\n<b>Memory</b>\n")
	b.WriteString(esc(invRAMText(s.Slots)))
	return b.String()
}

func invRAMText(slots []invDIMM) string {
	if len(slots) == 0 {
		return "slots not detected\n"
	}
	used, total := 0, uint32(0)
	var lines []string
	for _, s := range slots {
		if s.SizeMB == 0 {
			continue
		}
		used++
		total += s.SizeMB
		l := "• " + trunc(s.Locator, 12) + ": " + invMB(s.SizeMB)
		if s.Type != "" {
			l += " " + s.Type
		}
		if s.MHz > 0 {
			l += fmt.Sprintf(" %d MHz", s.MHz)
		}
		lines = append(lines, l)
	}
	out := fmt.Sprintf("slots %d, used %d, total %s\n", len(slots), used, invMB(total))
	return out + strings.Join(lines, "\n") + "\n"
}

func invRebootText(d invData) string {
	if len(d.Reboot) == 0 {
		return "🔄 Restart: not required ✅\n"
	}
	return "🔄 Restart: <b>required</b> (" + esc(strings.Join(d.Reboot, ", ")) + ") ⚠️\n"
}

func invUsersText(d invData) string {
	if !d.UsersOK {
		return "Could not read the accounts.\n"
	}
	var b strings.Builder
	b.WriteString("<b>Local users</b>\n")
	for _, u := range d.Users {
		l := "• " + trunc(u.Name, 24)
		if u.Admin {
			l += " 👑"
		}
		if u.Disabled {
			l += " ⛔"
		}
		b.WriteString(esc(l) + "\n")
	}
	b.WriteString("\n<b>Marks</b>\n• 👑 in the Administrators group\n• ⛔ account disabled\n")
	if len(d.Admins) > 0 {
		b.WriteString("\n<b>Administrators group</b>\n")
		for _, a := range d.Admins {
			b.WriteString("• " + esc(trunc(a, 32)) + "\n")
		}
	}
	return b.String()
}

func invSharesText(d invData) string {
	if !d.SharesOK {
		return "Could not read the shared folders.\n"
	}
	if len(d.Shares) == 0 {
		return "No shared folders (administrative shares such as C$ and ADMIN$ are not counted) ✅\n"
	}
	var b strings.Builder
	b.WriteString("<b>Shared folders</b>\n")
	for _, s := range d.Shares {
		b.WriteString("• <b>" + esc(s.Name) + "</b>")
		if s.Path != "" {
			b.WriteString("\n  " + esc(trunc(s.Path, 40)))
		}
		if s.Remark != "" {
			b.WriteString("\n  " + esc(trunc(s.Remark, 40)))
		}
		b.WriteString("\n")
	}
	b.WriteString("\nIf a folder is not needed, stop sharing it:\nFile Explorer > Properties > Sharing.\n")
	return b.String()
}

func invDaysLeft(t, now time.Time) int { return int(t.Sub(now).Hours() / 24) }

func invCertsText(d invData, now time.Time, full bool) string {
	if !d.CertsOK {
		return "Could not read the certificates.\n"
	}
	list := invCertsExpiring(d.Certs, now, 30)
	if full {
		list = append([]invCert(nil), d.Certs...)
		sort.SliceStable(list, func(i, j int) bool { return list[i].NotAfter.Before(list[j].NotAfter) })
		if len(list) == 0 {
			return "No certificates found.\n"
		}
	} else if len(list) == 0 {
		return "No certificates expire within the next 30 days ✅\n\n<i>Personal and root stores were checked.</i>\n"
	}
	var b strings.Builder
	b.WriteString(map[bool]string{true: "<b>All certificates, soonest expiry first</b>\n", false: "<b>Expiring within 30 days</b>\n"}[full])
	for i, c := range list {
		if i >= 15 && !full {
			fmt.Fprintf(&b, "... %d more\n", len(list)-15)
			break
		}
		n := invDaysLeft(c.NotAfter, now)
		when := fmt.Sprintf("⏳ in %d d", n)
		if full {
			when = c.NotAfter.Format("02.01.2006") + fmt.Sprintf(" (in %d d)", n)
		}
		if c.NotAfter.Before(now) {
			when = fmt.Sprintf("❌ expired %d d ago", -n)
		}
		name := c.Name
		if !full {
			name = trunc(name, 28)
		}
		b.WriteString(when + ", " + esc(name) + " (" + c.Store + ")\n")
	}
	return b.String()
}

func invHotfixText(d invData, full bool) string {
	if !d.KBOK {
		return "Could not read the update list.\n"
	}
	var inst, sup, pend int
	var last time.Time
	for _, k := range d.KBs {
		switch {
		case k.State >= invStInstalled:
			inst++
			if k.At.After(last) {
				last = k.At
			}
		case k.State == invStPending:
			pend++
		case k.State == invStSuperseded:
			sup++
		}
	}
	var b strings.Builder
	b.WriteString("🩹 <b>Patches</b>\n\n<b>Summary</b>\n")
	fmt.Fprintf(&b, "• Installed: %d\n• Replaced by newer ones: %d\n", inst, sup)
	if pend > 0 {
		fmt.Fprintf(&b, "• ⏳ Waiting for a restart: %d\n", pend)
	}
	if !last.IsZero() {
		b.WriteString("• Last installed: " + last.Format("02.01.2006") + "\n")
	}
	if len(d.Reboot) > 0 {
		b.WriteString("• 🔄 A restart is needed: " + esc(strings.Join(d.Reboot, ", ")) + "\n")
	}
	b.WriteString("\n<b>Newest first</b>\n<pre>")
	shown := 0
	for _, k := range d.KBs {
		if !full && (k.State < invStSuperseded || shown >= 15) {
			continue
		}
		shown++
		st := map[bool]string{true: "installed"}[k.State >= invStInstalled]
		if k.State < invStSuperseded {
			st = fmt.Sprintf("state 0x%x", k.State)
		}
		if k.State == invStPending {
			st = "after restart"
		} else if k.State == invStSuperseded {
			st = "replaced"
		}
		at := "—"
		if !k.At.IsZero() {
			at = k.At.Format("02.01.06")
		}
		fmt.Fprintf(&b, "%-17s %-8s %s\n", trunc(k.KB, 17), at, st)
	}
	if shown == 0 {
		b.WriteString("none found\n")
	}
	b.WriteString("</pre>\n")
	if !full {
		b.WriteString("Titles and results of each update are in \"📜 Update history\".\n")
	}
	return b.String()
}

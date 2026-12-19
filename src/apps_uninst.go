package main

import (
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

type apProg struct {
	Key, Name, Ver, Publisher string
	SizeKB                    uint32
	Quiet, Uninst             string
}

func (p apProg) id() string {
	h := fnv.New32a()
	h.Write([]byte(p.Key))
	return fmt.Sprintf("%08x", h.Sum32())
}

var (
	apProgs     []apProg
	apProgsAt   time.Time
	apProgsBusy bool
	apProgsFn   = apReadPrograms
	apRawRun    = apRunRaw
)

func apFindGUID(s string) string {
	const shape = "{xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx}"
	for i := 0; i+len(shape) <= len(s); i++ {
		ok := true
		for j := 0; j < len(shape) && ok; j++ {
			c := s[i+j]
			switch shape[j] {
			case 'x':
				ok = c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
			default:
				ok = c == shape[j]
			}
		}
		if ok {
			return s[i : i+len(shape)]
		}
	}
	return ""
}

func apProgFromValues(key string, v map[string]string, sizeKB uint32) (apProg, bool) {
	p := apProg{Key: key, Name: strings.TrimSpace(v["DisplayName"]), Ver: strings.TrimSpace(v["DisplayVersion"]),
		Publisher: strings.TrimSpace(v["Publisher"]), SizeKB: sizeKB,
		Quiet: strings.TrimSpace(v["QuietUninstallString"]), Uninst: strings.TrimSpace(v["UninstallString"])}
	if p.Name == "" || (p.Quiet == "" && p.Uninst == "") || v["SystemComponent"] == "1" || v["ParentKeyName"] != "" {
		return p, false
	}
	if rt := strings.ToLower(v["ReleaseType"]); rt == "update" || rt == "hotfix" || rt == "security update" {
		return p, false
	}
	return p, true
}

func apSortProgs(in []apProg) []apProg {
	seen := map[string]bool{}
	var out []apProg
	for _, p := range in {
		if k := strings.ToLower(p.Name + "|" + p.Ver); !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SizeKB != out[j].SizeKB {
			return out[i].SizeKB > out[j].SizeKB
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func apSize(kb uint32) string {
	switch {
	case kb == 0:
		return "—"
	case kb >= 1<<20:
		return fmt.Sprintf("%.1f GB", float64(kb)/(1<<20))
	case kb >= 1<<10:
		return fmt.Sprintf("%d MB", kb>>10)
	}
	return fmt.Sprintf("%d KB", kb)
}

func apSplitCmd(s string) (exe, rest string, ok bool) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `"`) {
		i := strings.IndexByte(s[1:], '"')
		if i < 0 {
			return "", "", false
		}
		exe, rest = s[1:1+i], strings.TrimSpace(s[2+i:])
	} else {
		l := strings.ToLower(s)
		if len(l) != len(s) {
			return "", "", false
		}
		i := strings.Index(l, ".exe")
		for i >= 0 && i+4 < len(s) && s[i+4] != ' ' {
			j := strings.Index(l[i+4:], ".exe")
			if j < 0 {
				i = -1
				break
			}
			i += 4 + j
		}
		if i < 0 {
			return "", "", false
		}
		exe, rest = s[:i+4], strings.TrimSpace(s[i+4:])
	}
	if exe == "" || !strings.HasSuffix(strings.ToLower(exe), ".exe") || strings.ContainsAny(exe, "\r\n\x00") {
		return "", "", false
	}
	return exe, rest, true
}

var apInnoName = regexp.MustCompile(`^unins\d+\.exe$`)

func apUninstPlan(p apProg) (exe, args string, ok bool) {
	for _, s := range []string{p.Quiet, p.Uninst} {
		if s == "" {
			continue
		}
		if strings.Contains(strings.ToLower(s), "msiexec") {
			if g := apFindGUID(s); g != "" {
				return sys32("msiexec"), "/x " + g + " /qn /norestart", true
			}
		}
		e, rest, ok := apSplitCmd(s)
		if !ok {
			continue
		}
		if s == p.Uninst && s != p.Quiet {
			base := strings.ToLower(e[strings.LastIndexAny(e, `\/`)+1:])
			switch {
			case apInnoName.MatchString(base):
				rest = "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART"
			case strings.HasPrefix(base, "uninst"):
				rest = "/S"
			default:
				continue
			}
		}
		if !strings.ContainsAny(e, `\/`) {
			e = sys32(strings.TrimSuffix(strings.ToLower(e), ".exe"))
		}
		return e, rest, true
	}
	return "", "", false
}

func apProgsAll() (list []apProg, loading bool) {
	apMu.Lock()
	defer apMu.Unlock()
	if time.Since(apProgsAt) > apTTL && !apProgsBusy {
		apProgsBusy = true
		safeGo(func() {
			res := apSortProgs(apProgsFn())
			apMu.Lock()
			apProgs, apProgsAt, apProgsBusy = res, time.Now(), false
			apMu.Unlock()
			handMu.Lock()
			defer handMu.Unlock()
			bgReady("ap.p", "ap")
		})
	}
	return apProgs, apProgsAt.IsZero()
}

func apProgByID(id string) (apProg, bool) {
	l, _ := apProgsAll()
	for _, p := range l {
		if p.id() == id {
			return p, true
		}
	}
	return apProg{}, false
}

func apProgScreen(page int) (string, kbRows) {
	l, loading := apProgsAll()
	if loading {
		bgLoading("ap.p", "ap:pg:0", "💾 <b>Programs and sizes</b>")
		return "💾 <b>Programs and sizes</b>" + bgWaitText, kbRows{apNav()}
	}
	var lb, cb []string
	var total uint64
	for _, p := range l {
		lb, cb = append(lb, p.Name+" — "+apSize(p.SizeKB)), append(cb, "p:ap:pc:"+p.id())
		total += uint64(p.SizeKB)
	}
	head := fmt.Sprintf("💾 <b>Programs and sizes</b>: %d, total ~%s\n\nSorted by size.\nTap one for its card and removal.", len(l), apSize(uint32(min(total, 1<<32-1))))
	if len(l) == 0 {
		head = "💾 <b>Programs and sizes</b>\n\nEmpty.\nThe registry could not be read."
	}
	return apList(head, lb, cb, page, "pg", nil)
}

func apProgCard(id string) (string, kbRows) {
	p, ok := apProgByID(id)
	if !ok {
		return "Program not found: the list was updated. Open it again.", kbRows{apNav()}
	}
	t := "💾 <b>" + esc(trunc(p.Name, 40)) + "</b>"
	if p.Ver != "" {
		t += "\nVersion: " + esc(trunc(p.Ver, 30))
	}
	if p.Publisher != "" {
		t += "\nPublisher: " + esc(trunc(p.Publisher, 30))
	}
	t += "\nSize: " + apSize(p.SizeKB)
	return t, kbRows{{btnStyle("🗑 Delete", "ap:pu:"+id, "danger")}, apNav()}
}

func apProgUninstall(chatID int64, id string) string {
	p, ok := apProgByID(id)
	if !ok {
		return "Program not found"
	}
	if _, _, ok := apUninstPlan(p); !ok {
		return "No silent uninstall command: the program's own uninstaller would open a window on the PC"
	}
	who := actor
	askConfirm(chatID, "delete the program \""+trunc(p.Name, 40)+"\" from this PC?\nThe program's files will be erased.", func() {
		auditf(who, "program removal "+trunc(p.Name, 40), "started")
		safeGo(func() {
			exe, args, _ := apUninstPlan(p)
			mid := send(chatID, "⏳ Deleting \""+esc(trunc(p.Name, 40))+"\"…\nIf a UAC prompt appears, confirm it on the PC.", "")
			code, err := 0, error(nil)
			if _, serr := os.Stat(exe); os.IsNotExist(serr) {
				err = errors.New("the uninstaller was not found: " + exe)
			} else {
				code, err = apRawRun(exe, args, 15*time.Minute)
			}
			res := "✅ Uninstall command completed"
			if err != nil {
				res = "❌ Failed: " + esc(trunc(err.Error(), 80))
			} else if code != 0 {
				res = fmt.Sprintf("❌ The uninstaller returned code %d (admin rights may be required)", code)
			}
			auditf(who, "program removal "+trunc(p.Name, 40), trunc(res, 40))
			if mid == 0 || !edit(chatID, mid, res, "") {
				post(chatID, res, "")
			}
			apMu.Lock()
			apProgsAt = time.Time{}
			apMu.Unlock()
		})
	})
	return ""
}

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

type apApp struct {
	Name  string
	Path  string
	Store bool
}

func (a apApp) id() string {
	h := fnv.New32a()
	h.Write([]byte(strconv.FormatBool(a.Store) + a.Path))
	return fmt.Sprintf("%08x", h.Sum32())
}

type apState struct {
	Recent []string `json:"r,omitempty"`
	Pins   []string `json:"p,omitempty"`
}

const (
	apTTL    = 10 * time.Minute
	apWgTTL  = 2 * time.Minute
	apFavMax = 8
)

var errNoWinget = errors.New("winget not found")

var (
	apMu        sync.Mutex
	apLnk       []apApp
	apLnkAt     time.Time
	apStoreL    []apApp
	apStoreAt   time.Time
	apStoreBusy bool
	apLnkBusy   bool
	apMerged    []apApp

	apQuery string

	apRoots    = apStartRoots
	apStoreFn  = apStoreApps
	apShell    = apShellOpen
	apStoreRun = apOpenStore
	apWGRun    = apRunWinget
)

func init() {
	extScreens["ap"] = apScreen
	extButtons["ap"] = apButton
}

func apRefresh() {
	apMu.Lock()
	apLnkAt, apStoreAt, apProgsAt, apMerged = time.Time{}, time.Time{}, time.Time{}, nil
	apMu.Unlock()
	apNames.Clear()
	for _, c := range apWg {
		if c.kind != "s" {
			c.at = time.Time{}
			c.gen++
		}
	}
}

var apSkipWords = []string{"uninstall", "удалить", "удаление", "readme", "read me", "help", "справка", "документаци",
	"documentation", "license", "лицензи", "website", "web site", "веб-сайт", "release notes", "manual", "руководство", "changelog"}

func apSkip(name string) bool {
	l := strings.ToLower(name)
	for _, w := range apSkipWords {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

func apWalk(roots []string) []apApp {
	var out []apApp
	seen := map[string]bool{}
	for _, r := range roots {
		filepath.WalkDir(r, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".lnk") {
				return nil
			}
			name := strings.TrimSuffix(d.Name(), filepath.Ext(p))
			if k := strings.ToLower(name); !apSkip(name) && !seen[k] {
				seen[k] = true
				out = append(out, apApp{Name: name, Path: p})
			}
			return nil
		})
	}
	return out
}

func apRefreshPanel() {
	handMu.Lock()
	defer handMu.Unlock()
	key := "ap.i"
	if apIndexing() {
		key = ""
	}
	bgReady(key, "ap")
}

func panelActor() int64 {
	if actor != 0 {
		return actor
	}
	return panelChat
}

func apIndexing() bool {
	apMu.Lock()
	defer apMu.Unlock()
	return apLnkAt.IsZero() || apStoreAt.IsZero()
}

func apAll() []apApp {
	apMu.Lock()
	defer apMu.Unlock()
	if time.Since(apLnkAt) > apTTL && !apLnkBusy {
		apLnkBusy = true
		safeGo(func() {
			res := apWalk(apRoots())
			apMu.Lock()
			apLnk, apLnkAt, apLnkBusy, apMerged = res, time.Now(), false, nil
			apMu.Unlock()
			apRefreshPanel()
		})
	}
	if time.Since(apStoreAt) > apTTL && !apStoreBusy {
		apStoreBusy = true
		safeGo(func() {
			res := apStoreFn()
			apMu.Lock()
			apStoreL, apStoreAt, apStoreBusy, apMerged = res, time.Now(), false, nil
			apMu.Unlock()
			apRefreshPanel()
		})
	}
	if apMerged == nil {
		seen := map[string]bool{}
		for _, a := range apLnk {
			seen[strings.ToLower(a.Name)] = true
		}
		m := append([]apApp(nil), apLnk...)
		for _, a := range apStoreL {
			if !seen[strings.ToLower(a.Name)] {
				m = append(m, a)
			}
		}
		sort.SliceStable(m, func(i, j int) bool { return strings.ToLower(m[i].Name) < strings.ToLower(m[j].Name) })
		apMerged = m
	}
	return apMerged
}

func apByID(id string) (apApp, bool) {
	for _, a := range apAll() {
		if a.id() == id {
			return a, true
		}
	}
	return apApp{}, false
}

var apTr = map[rune]string{'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh", 'з': "z", 'и': "i",
	'й': "y", 'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f",
	'х': "h", 'ц': "c", 'ч': "ch", 'ш': "sh", 'щ': "sch", 'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya"}

func apNorm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if t, ok := apTr[r]; ok {
			b.WriteString(t)
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

var apNames sync.Map

func apNameNorm(name string) string {
	if v, ok := apNames.Load(name); ok {
		return v.(string)
	}
	n := apNorm(name)
	apNames.Store(name, n)
	return n
}

func apLev(a, b string) int {
	x, y := []rune(a), []rune(b)
	prev := make([]int, len(y)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(x); i++ {
		cur := make([]int, len(y)+1)
		cur[0] = i
		for j := 1; j <= len(y); j++ {
			c := 1
			if x[i-1] == y[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev = cur
	}
	return prev[len(y)]
}

func apScore(name, q string) int {
	n, qq := apNameNorm(name), apNorm(q)
	if qq == "" || n == "" {
		return 0
	}
	nw, qw := strings.Fields(n), strings.Fields(qq)
	switch {
	case n == qq:
		return 100
	case strings.HasPrefix(n, qq):
		return 90
	}
	starts := func(w string) bool {
		for _, x := range nw {
			if strings.HasPrefix(x, w) {
				return true
			}
		}
		return false
	}
	all := true
	for _, w := range qw {
		all = all && starts(w)
	}
	if all {
		return 80
	}
	if strings.Contains(n, qq) {
		return 70
	}
	if strings.Contains(strings.ReplaceAll(n, " ", ""), strings.ReplaceAll(qq, " ", "")) {
		return 65
	}
	ini := ""
	for _, w := range nw {
		r, _ := utf8.DecodeRuneInString(w)
		ini += string(r)
	}
	if utf8.RuneCountInString(qq) >= 2 && strings.HasPrefix(ini, qq) {
		return 55
	}
	if len([]rune(qq)) >= 4 && len(qw) == 1 {
		for _, w := range nw {
			r := []rune(w)
			if apLev(qq, w) <= 1 || apLev(qq, string(r[:min(len(r), len([]rune(qq)))])) <= 1 {
				return 40
			}
		}
	}
	return 0
}

type apHit struct {
	App   apApp
	Score int
}

func apSearch(q string) []apHit {
	var hits []apHit
	for _, a := range apAll() {
		if s := apScore(a.Name, q); s > 0 {
			hits = append(hits, apHit{a, s})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return len(hits[i].App.Name) < len(hits[j].App.Name)
	})
	if len(hits) > 40 {
		hits = hits[:40]
	}
	return hits
}

var apFileExt = map[string]bool{"exe": true, "bat": true, "cmd": true, "com": false, "lnk": true, "msi": true, "txt": true, "log": true,
	"zip": true, "rar": true, "7z": true, "png": true, "jpg": true, "jpeg": true, "gif": true, "pdf": true, "doc": true, "docx": true,
	"xls": true, "xlsx": true, "ppt": true, "pptx": true, "mp3": true, "mp4": true, "ps1": true, "py": true, "json": true, "ini": true, "dll": true,
	"md": true, "csv": true, "html": true, "htm": true, "xml": true, "mkv": true, "avi": true, "mov": true, "wav": true, "flac": true, "ogg": true,
	"webp": true, "svg": true, "bmp": true, "rtf": true, "iso": true, "tar": true, "gz": true, "js": true, "ts": true, "go": true, "c": true, "cpp": true,
	"h": true, "java": true, "sh": true, "yml": true, "yaml": true, "toml": true, "cfg": true, "conf": true, "reg": true, "vbs": true, "sys": true, "db": true}

func apLooksLikeDomain(s string) bool {
	host, _, _ := strings.Cut(s, "/")
	host, _, _ = strings.Cut(host, "?")
	i := strings.LastIndexByte(host, '.')
	if i <= 0 || i == len(host)-1 || strings.ContainsAny(host, `\:`) {
		return false
	}
	tld := strings.ToLower(host[i+1:])
	for _, r := range tld {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return len(tld) >= 2 && !apFileExt[tld]
}

func apCleanURL(raw string) (string, error) {
	s := strings.Trim(strings.TrimSpace(raw), "<>")
	if s == "" || strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return "", errors.New("the link must not contain spaces or special characters")
	}
	if !strings.Contains(s, "://") {
		if !apLooksLikeDomain(s) {
			return "", errors.New("a link like https://example.com is required")
		}
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return "", errors.New("a link like https://example.com is required")
	}
	return u.String(), nil
}

func appOpenURL(chatID int64, raw string) {
	u, err := apCleanURL(raw)
	if err == nil {
		err = apShell(u)
	}
	if err != nil {
		post(chatID, "❌ "+esc(err.Error()), "")
		return
	}
	post(chatID, "🌐 Opened: <code>"+esc(trunc(u, 80))+"</code>", "")
}

func apLaunch(a apApp) error {
	var err error
	if a.Store {
		err = apStoreRun(a.Path)
	} else {
		err = apShell(a.Path)
	}
	if err == nil {
		var s apState
		stateGet("ap", &s)
		r := []string{a.id()}
		for _, x := range s.Recent {
			if x != a.id() && len(r) < apFavMax {
				r = append(r, x)
			}
		}
		s.Recent = r
		statePut("ap", s)
	}
	return err
}

func apFavs() []apApp {
	var s apState
	stateGet("ap", &s)
	var out []apApp
	seen := map[string]bool{}
	for _, id := range append(append([]string(nil), s.Pins...), s.Recent...) {
		if a, ok := apByID(id); ok && !seen[id] && len(out) < apFavMax {
			seen[id] = true
			out = append(out, a)
		}
	}
	return out
}

func apPinned(id string) bool {
	var s apState
	stateGet("ap", &s)
	for _, p := range s.Pins {
		if p == id {
			return true
		}
	}
	return false
}

func apTogglePin(id string) bool {
	var s apState
	stateGet("ap", &s)
	for i, p := range s.Pins {
		if p == id {
			s.Pins = append(s.Pins[:i:i], s.Pins[i+1:]...)
			statePut("ap", s)
			return false
		}
	}
	if len(s.Pins) >= apFavMax {
		return false
	}
	s.Pins = append(s.Pins, id)
	statePut("ap", s)
	return true
}

func appLaunchByName(chatID int64, q string) {
	hits := apSearch(q)
	if len(hits) == 0 && apIndexing() {
		post(chatID, "⏳ The app list is still being built.\nTry again once it is ready.", "")
		return
	}
	if len(hits) == 0 {
		post(chatID, "<b>Not found:</b> \""+esc(trunc(q, 30))+"\"\n\nTry another word, or open the list:\n• /start → 🚀 Apps", "")
		return
	}
	if t := hits[0]; t.Score >= 80 && (len(hits) == 1 || t.Score == 100 || t.Score-hits[1].Score >= 10) {
		if err := apLaunch(t.App); err != nil {
			post(chatID, "❌ Failed to launch: "+esc(err.Error()), "")
			return
		}
		post(chatID, "▶️ Launching: <b>"+esc(trunc(t.App.Name, 40))+"</b>", "")
		return
	}
	apQuery = q
	panelGo(chatID, "ap:f:0")
}

func apNav() []map[string]string {
	return []map[string]string{btn("◀ Back", "p:back"), btn("🔄", "ap:rf"), btn("🏠 Menu", "p:home")}
}

func apList(head string, labels, cbs []string, page int, pg string, extra kbRows) (string, kbRows) {
	pages, page := prPages(len(labels), page)
	var rows kbRows
	for i := page * prPerPage; i < min((page+1)*prPerPage, len(labels)); i++ {
		rows = append(rows, []map[string]string{btn(trunc(labels[i], 34), cbs[i])})
	}
	if pages > 1 {
		rows = append(rows, []map[string]string{btn("‹", fmt.Sprintf("p:ap:%s:%d", pg, max(page-1, 0))),
			btn(fmt.Sprintf("%d/%d", page+1, pages), "p:noop"), btn("›", fmt.Sprintf("p:ap:%s:%d", pg, min(page+1, pages-1)))})
	}
	rows = append(rows, extra...)
	rows = append(rows, apNav())
	if pages > 1 {
		head += fmt.Sprintf("\nPage %d of %d", page+1, pages)
	}
	return head, rows
}

func apIcon(a apApp) string {
	if a.Store {
		return "🛍 "
	}
	return "🖥 "
}

func apAppList(head string, apps []apApp, page int, pg string, extra kbRows) (string, kbRows) {
	var l, c []string
	for _, a := range apps {
		l, c = append(l, apIcon(a)+a.Name), append(c, "p:ap:c:"+a.id())
	}
	return apList(head, l, c, page, pg, extra)
}

func apScreen(arg string) (string, kbRows) {
	f := strings.Split(arg, ":")
	n := func(i int) int {
		if i < len(f) {
			v, _ := strconv.Atoi(f[i])
			return v
		}
		return 0
	}
	switch f[0] {
	case "l":
		all := apAll()
		if len(all) == 0 && apIndexing() {
			bgLoading("ap.i", "ap:l:0", "📋 <b>All apps</b>")
			return "📋 <b>All apps</b>" + bgWaitText, kbRows{apNav()}
		}
		t, r := apAppList(fmt.Sprintf("📋 <b>All apps</b> (%d)\n\nTap an app to open its card.", len(all)), all, n(1), "l", nil)
		return t, r
	case "f":
		hits := apSearch(apQuery)
		if len(hits) == 0 && apIndexing() {
			bgLoading("ap.i", "ap:f:0", "🔍 <b>Search</b>")
			return "🔍 <b>Search</b>" + bgWaitText, kbRows{apNav()}
		}
		var apps []apApp
		for _, h := range hits {
			apps = append(apps, h.App)
		}
		head := fmt.Sprintf("🔍 <b>\"%s\"</b>: %d found", esc(trunc(apQuery, 20)), len(apps))
		if len(apps) == 0 {
			head += "\n\nNothing similar.\nCheck the spelling or open \"📋 All\"."
		} else {
			head += "\n\nTap an app to open its card."
		}
		return apAppList(head, apps, n(1), "f", kbRows{{btn("🔍 Search again", "ap:s")}})
	case "fav":
		fv := apFavs()
		head := "⭐ <b>Frequent</b>\n\nTap an app to launch it right away.\nTo pin or unpin, use the app's card."
		if len(fv) == 0 {
			head = "⭐ <b>Frequent</b>\n\nNothing yet.\nLaunch an app and it will appear here."
		}
		var rows kbRows
		for _, a := range fv {
			rows = append(rows, []map[string]string{btn(trunc(apIcon(a)+a.Name, 34), "ap:r:"+a.id())})
		}
		return head, append(rows, apNav())
	case "c":
		return apCard(f[len(f)-1])
	case "pg":
		return apProgScreen(n(1))
	case "pc":
		return apProgCard(f[len(f)-1])
	case "w":
		return apWgHome()
	case "wl":
		if len(f) >= 3 {
			return apWgList(f[1], n(2))
		}
	case "wc":
		if len(f) >= 3 {
			return apWgCard(f[1], n(2))
		}
	}
	return "🚀 <b>Apps</b>\n\nStart any program on this PC.\n\n" +
		"• \"🔍 Find\": search by name.\n" +
		"• \"📋 All\": the full list.\n" +
		"• \"🌐 Link\": open a website in the browser (or send <code>/open site.com</code>).", kbRows{
		{btn("🔍 Find", "ap:s"), btn("📋 All", "p:ap:l:0")},
		{btn("⭐ Frequent", "p:ap:fav"), btn("🌐 Link", "ap:u")},
		{btn("📦 winget", "p:ap:w"), btn("🧺 Bundles", "p:bn")},
		{btn("🗑 Uninstall app", "p:ap:pg:0")},
		apNav(),
	}
}

func apCard(id string) (string, kbRows) {
	a, ok := apByID(id)
	if !ok {
		return "App not found: it may have been removed. Tap \"🔄\".", kbRows{apNav()}
	}
	kind := "shortcut"
	if a.Store {
		kind = "Store app"
	}
	pin := "📌 Pin"
	if apPinned(id) {
		pin = "📌 Unpin"
	}
	return fmt.Sprintf("%s<b>%s</b>\nType: %s\n<code>%s</code>", apIcon(a), esc(trunc(a.Name, 40)), kind, esc(trunc(a.Path, 60))),
		kbRows{{btn("▶️ Launch", "ap:r:"+id), btn(pin, "ap:pin:"+id)}, apNav()}
}

func apButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	switch act {
	case "s":
		askText(chatID, "What should I launch? Part of the app name.", "chrome", func(cid int64, t string) {
			apQuery = t
			panelGo(cid, "ap:f:0")
		})
	case "u":
		askText(chatID, "Send a link (http or https).", "https://example.com", func(cid int64, t string) { appOpenURL(cid, t) })
	case "r":
		a, ok := apByID(arg)
		if !ok {
			return "App not found"
		}
		if err := apLaunch(a); err != nil {
			return "Failed to launch: " + trunc(err.Error(), 100)
		}
		return "Launching: " + trunc(a.Name, 40)
	case "pin":
		if _, ok := apByID(arg); !ok {
			return "App not found"
		}
		was := apPinned(arg)
		pinned := apTogglePin(arg)
		showPanel(chatID, panelScreen)
		if was {
			return "Removed from frequent"
		}
		if !pinned {
			return fmt.Sprintf("Up to %d pins: unpin one first", apFavMax)
		}
		return "Pinned"
	case "pu":
		return apProgUninstall(chatID, arg)
	case "rf":
		apRefresh()
		sc := panelScreen
		if sc == "" {
			sc = "ap"
		}
		showPanel(chatID, sc)
		return "Refreshing…"
	default:
		return apWgButton(chatID, act, arg)
	}
	return ""
}

type wgRow struct{ Name, ID, Ver, Avail string }

type wgCache struct {
	kind string
	rows []wgRow
	at   time.Time
	err  string
	busy bool
	gen  int
}

var apWg = map[string]*wgCache{"l": {kind: "l"}, "u": {kind: "u"}, "s": {kind: "s"}}

func apWingetPathCtx(ctx context.Context) (string, error) {
	if p, err := apWingetFind(); err == nil {
		return p, nil
	}
	if apWingetRegister(ctx, false) {
		return apWingetFind()
	}
	return "", errNoWinget
}

var apWgReg struct {
	sync.Mutex
	at time.Time
}

func apWingetRegister(parent context.Context, download bool) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	apWgReg.Lock()
	if !apWgReg.at.IsZero() && time.Since(apWgReg.at) < 10*time.Minute {
		apWgReg.Unlock()
		return false
	}
	apWgReg.at = time.Now()
	apWgReg.Unlock()
	cancelled := func() bool {
		if parent.Err() == nil {
			return false
		}
		apWgReg.Lock()
		apWgReg.at = time.Time{}
		apWgReg.Unlock()
		return true
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command",
		"Add-AppxPackage -RegisterByFamilyName -MainPackage Microsoft.DesktopAppInstaller_8wekyb3d8bbwe")
	hideCmd(c)
	c.Cancel = func() error { killTree(c.Process.Pid); return nil }
	c.WaitDelay = 10 * time.Second
	c.Env = childEnv()
	c.Run()
	time.Sleep(2 * time.Second)
	if _, err := apWingetFind(); err == nil {
		return true
	}
	if cancelled() || !download {
		return false
	}
	ctx2, cancel2 := context.WithTimeout(parent, 30*time.Minute)
	defer cancel2()
	c = exec.CommandContext(ctx2, "powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", apWingetInstallPS)
	hideCmd(c)
	c.Cancel = func() error { killTree(c.Process.Pid); return nil }
	c.WaitDelay = 10 * time.Second
	c.Env = childEnv()
	c.Run()
	if cancelled() {
		return false
	}
	time.Sleep(2 * time.Second)
	return true
}

const apWingetInstallPS = `$ErrorActionPreference='Stop'; $ProgressPreference='SilentlyContinue'
$d = Join-Path $env:TEMP ('rt-winget-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force $d | Out-Null
try {
  $r = Invoke-RestMethod -UseBasicParsing 'https://api.github.com/repos/microsoft/winget-cli/releases/latest'
  $b = $r.assets | Where-Object { $_.name -like '*.msixbundle' } | Select-Object -First 1
  $z = $r.assets | Where-Object { $_.name -eq 'DesktopAppInstaller_Dependencies.zip' } | Select-Object -First 1
  $os = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
  $arch = if ($os -eq 'Arm64') { 'arm64' } elseif ($os -eq 'X64') { 'x64' } else { 'x86' }
  if ($z) {
    Invoke-WebRequest -UseBasicParsing $z.browser_download_url -OutFile "$d\deps.zip"
    Expand-Archive "$d\deps.zip" "$d\deps" -Force
    Get-ChildItem "$d\deps" -Recurse -Include *.appx,*.msix | Where-Object { $_.FullName -match "\\$arch\\" -or $_.Name -match "_$arch" } | ForEach-Object { try { Add-AppxPackage $_.FullName } catch {} }
  }
  Invoke-WebRequest -UseBasicParsing $b.browser_download_url -OutFile "$d\winget.msixbundle"
  Add-AppxPackage "$d\winget.msixbundle"
} finally { Remove-Item $d -Recurse -Force -ErrorAction SilentlyContinue }`

func apWingetFind() (string, error) {
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		p := filepath.Join(la, `Microsoft\WindowsApps\winget.exe`)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath("winget"); err == nil {
		return p, nil
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		if m, _ := filepath.Glob(filepath.Join(pf, `WindowsApps\Microsoft.DesktopAppInstaller_*_8wekyb3d8bbwe\winget.exe`)); len(m) > 0 {
			return m[len(m)-1], nil
		}
	}
	return "", errNoWinget
}

func apDecode(b []byte) string {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if utf8.Valid(b) {
		return string(b)
	}
	return oemDecode(b)
}

func apRunWinget(timeout time.Duration, args ...string) (string, error) {
	return apRunWingetCtx(context.Background(), timeout, args...)
}

func apRunWingetCtx(parent context.Context, timeout time.Duration, args ...string) (string, error) {
	p, err := apWingetPathCtx(parent)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	c := exec.CommandContext(ctx, p, apWingetArgs(args)...)
	c.Cancel = func() error { killTree(c.Process.Pid); return nil }
	c.WaitDelay = 10 * time.Second
	hideCmd(c)
	c.Env = childEnv()
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	if err := c.Start(); err != nil {
		return "", err
	}
	verb := ""
	if len(args) > 0 {
		verb = args[0]
	}
	wgRunning.Lock()
	wgRunning.m[c.Process.Pid] = verb
	wgRunning.Unlock()
	err = c.Wait()
	wgRunning.Lock()
	delete(wgRunning.m, c.Process.Pid)
	wgRunning.Unlock()
	return apDecode(buf.Bytes()), err
}

var wgRunning = struct {
	sync.Mutex
	m map[int]string
}{m: map[int]string{}}

func wgKillInstalls() {
	wgRunning.Lock()
	var pids []int
	for pid, v := range wgRunning.m {
		if v == "install" || v == "upgrade" {
			pids = append(pids, pid)
		}
	}
	wgRunning.Unlock()
	for _, pid := range pids {
		killTree(pid)
	}
}

func apWingetArgs(args []string) []string {
	if len(args) == 1 && args[0] == "--version" {
		return args
	}
	return append(args[:len(args):len(args)], "--accept-source-agreements", "--disable-interactivity")
}

const (
	wgNoInstaller = 0x8A150010
	wgNoApps      = 0x8A150014
	wgMultiple    = 0x8A150016
	wgNeedsAdmin  = 0x8A150019
	wgDownload    = 0x8A150008
	wgHash        = 0x8A150011
)

var wgReasons = map[uint32]string{
	wgNoInstaller: "no applicable installer",
	wgNoApps:      "nothing found",
	wgMultiple:    "several packages found: be more specific",
	wgNeedsAdmin:  "administrator rights required",
	wgDownload:    "download failed",
	wgHash:        "checksum mismatch",
}

func apExitCode(err error) (uint32, bool) {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return uint32(ee.ExitCode()), true
	}
	return 0, false
}

func apNoInstaller(err error, out string) bool {
	if c, ok := apExitCode(err); ok && c == wgNoInstaller {
		return true
	}
	l := strings.ToLower(out)
	return err != nil && (strings.Contains(l, "no applicable installer") || strings.Contains(l, "не найден подходящий установщик"))
}

func apWgFailText(err error, out string) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errNoWinget) {
		return apNoWingetText
	}
	var r string
	if c, ok := apExitCode(err); ok {
		r = wgReasons[c]
		if r == "" {
			r = fmt.Sprintf("code 0x%X", c)
		}
	} else {
		r = trunc(err.Error(), 60)
	}
	if tail := apTail(out, 4); tail != "" {
		r += "\n" + tail
	}
	return r
}

func apTruncMatches(rows []wgRow, id string) []wgRow {
	pre := strings.TrimSuffix(id, "…")
	var out []wgRow
	for _, r := range rows {
		if strings.HasPrefix(r.ID, pre) {
			out = append(out, r)
		}
	}
	return out
}

const apNoWingetText = "winget (Windows Package Manager) is not available on this PC, and RemoTool could not enable it automatically. It comes with Windows 10 1809+ and Windows 11; on older or trimmed-down Windows builds it is missing."

func apWidth(r rune) int {
	if r >= 0x1100 && (r <= 0x115F || (r >= 0x2E80 && r <= 0xA4CF) || (r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) || (r >= 0xFE30 && r <= 0xFE6F) || (r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) || r >= 0x20000) {
		return 2
	}
	return 1
}

func apParseWinget(out string, upgrade bool) []wgRow {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if i := strings.LastIndex(l, "\r"); i >= 0 {
			l = l[i+1:]
		}
		lines = append(lines, strings.TrimRight(l, " \t"))
	}
	var rows []wgRow
	for i := 1; i < len(lines); i++ {
		sep := strings.TrimSpace(lines[i])
		if len(sep) < 8 || strings.Trim(sep, "-") != "" {
			continue
		}
		var starts []int
		w, gap := 0, 2
		for _, r := range lines[i-1] {
			if r == ' ' {
				gap++
			} else {
				if gap >= 2 {
					starts = append(starts, w)
				}
				gap = 0
			}
			w += apWidth(r)
		}
		if len(starts) < 3 {
			continue
		}
		for _, l := range lines[i+1:] {
			if strings.TrimSpace(l) == "" {
				break
			}
			cols := make([]strings.Builder, len(starts))
			c, w := 0, 0
			for _, r := range l {
				for c+1 < len(starts) && w >= starts[c+1] {
					c++
				}
				cols[c].WriteRune(r)
				w += apWidth(r)
			}
			get := func(k int) string {
				if k < len(cols) {
					return strings.TrimSpace(cols[k].String())
				}
				return ""
			}
			id := get(1)
			if id == "" || strings.ContainsAny(id, " \t") || get(0) == "" {
				continue
			}
			r := wgRow{Name: get(0), ID: id, Ver: get(2)}
			if a := get(3); upgrade || (a != "" && (a[0] >= '0' && a[0] <= '9' || a[0] == '<' || a[0] == '>')) {
				r.Avail = a
			}
			rows = append(rows, r)
		}
		break
	}
	return rows
}

var apSpin = strings.NewReplacer("█", "", "▒", "", "░", "")

func apTail(out string, n int) string {
	var keep []string
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if i := strings.LastIndex(l, "\r"); i >= 0 {
			l = l[i+1:]
		}
		l = strings.TrimSpace(l)
		if strings.Trim(l, `-\|/ `) == "" || apSpin.Replace(l) != l {
			continue
		}
		keep = append(keep, trunc(l, 60))
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	return strings.Join(keep, "\n")
}

func apWgRows(kind string) (rows []wgRow, loading bool, errText string) {
	c := apWg[kind]
	if kind == "s" || time.Since(c.at) < apWgTTL {
		return c.rows, false, c.err
	}
	if !c.busy {
		c.busy = true
		gen := c.gen
		args := map[string][]string{"l": {"list"}, "u": {"upgrade"}}[kind]
		safeGo(func() {
			out, err := apWGRun(90*time.Second, args...)
			parsed := apParseWinget(out, kind == "u")
			sort.SliceStable(parsed, func(i, j int) bool { return strings.ToLower(parsed[i].Name) < strings.ToLower(parsed[j].Name) })
			handMu.Lock()
			defer handMu.Unlock()
			c.busy = false
			if c.gen != gen {
				bgReady("ap.w"+kind, "ap")
				return
			}
			c.rows, c.at, c.err = parsed, time.Now(), ""
			if code, _ := apExitCode(err); err != nil && len(parsed) == 0 && code != wgNoApps {
				c.err = apWgFailText(err, out)
			}
			bgReady("ap.w"+kind, "ap")
		})
	}
	return nil, true, ""
}

func apWgHome() (string, kbRows) {
	n := ""
	if c := apWg["u"]; !c.at.IsZero() && len(c.rows) > 0 {
		n = fmt.Sprintf(" (%d)", len(c.rows))
	}
	return "📦 <b>winget</b>\n\nInstall, update and remove programs.\n\nOperations run in the background.\nIf an installer needs administrator rights, the UAC prompt appears on the PC itself and cannot be confirmed from a phone.",
		kbRows{
			{btn("📋 Installed", "p:ap:wl:l:0")},
			{btn("⬆️ Updates"+n, "p:ap:wl:u:0")},
			{btn("⬆️ Update all", "ap:wua")},
			{btn("🛍 Update Store", "ap:wus")},
			{btn("🔎 Find & install", "ap:ws")},
			{btn("🧺 App bundles", "p:bn")},
			apNav(),
		}
}

var apWgTitle = map[string]string{"l": "📋 <b>Installed</b>", "u": "⬆️ <b>Updates</b>", "s": "🔎 <b>Found</b>"}

func apWgList(kind string, page int) (string, kbRows) {
	if apWg[kind] == nil {
		return apWgHome()
	}
	rows, loading, e := apWgRows(kind)
	if e != "" {
		retry := []map[string]string{btn("🔄 Try again", "ap:wr:"+kind)}
		switch {
		case e == apNoWingetText:
			return "📦 <b>winget is not on this PC</b>\n\nRemoTool tried to set it up by itself and could not.\n\nTap below to download and install it for this user.\n• Size: about 300 MB\n• Runs in the background, no windows on the PC",
				kbRows{{btn("⬇ Install winget", "ap:wg")}, apNav()}
		case strings.Contains(e, "killed") || strings.Contains(e, "deadline"):
			return "📦 <b>winget did not answer in time</b>\n\nIt may still be updating its catalog after the first start.\nTry again later.", kbRows{retry, apNav()}
		}
		return "📦 <b>winget reported an error</b>\n<pre>" + esc(trunc(e, 600)) + "</pre>", kbRows{retry, apNav()}
	}
	if loading {
		bgLoading("ap.w"+kind, "ap:wl:"+kind+":0", apWgTitle[kind])
		return apWgTitle[kind] + bgWaitText, kbRows{apNav()}
	}
	var l, c []string
	for i, r := range rows {
		s := r.Name
		if r.Avail != "" && kind == "u" {
			s += " → " + r.Avail
		}
		l, c = append(l, s), append(c, fmt.Sprintf("p:ap:wc:%s:%d", kind, i))
	}
	var extra kbRows
	switch kind {
	case "l":
		extra = kbRows{{btn(fmt.Sprintf("⬆️ Updates (%d)", len(apWg["u"].rows)), "p:ap:wl:u:0")}}
	case "u":
		extra = kbRows{{btn("⬆️ Update all", "ap:wua")}}
	}
	head := fmt.Sprintf("%s: %d\n\nTap an app to open its card.", apWgTitle[kind], len(rows))
	if len(rows) == 0 {
		head = apWgTitle[kind] + "\n\nEmpty."
	}
	return apList(head, l, c, page, "wl:"+kind, extra)
}

func apWgCard(kind string, i int) (string, kbRows) {
	c := apWg[kind]
	if c == nil || i < 0 || i >= len(c.rows) {
		return "The list is out of date. Open it again.", kbRows{apNav()}
	}
	r := c.rows[i]
	t := fmt.Sprintf("📦 <b>%s</b>\nID: <code>%s</code>\nVersion: %s", esc(trunc(r.Name, 40)), esc(trunc(r.ID, 50)), esc(r.Ver))
	if r.Avail != "" {
		t += "\nAvailable: " + esc(r.Avail)
	}
	idx := fmt.Sprintf("%s:%d", kind, i)
	var acts []map[string]string
	switch {
	case kind == "s":
		acts = append(acts, btn("⬇️ Install", "ap:wi:"+idx))
	default:
		if r.Avail != "" {
			acts = append(acts, btn("⬆️ Update", "ap:wup:"+idx))
		}
		acts = append(acts, btnStyle("🗑 Delete", "ap:wun:"+idx, "danger"))
	}
	return t, kbRows{acts, apNav()}
}

var apWgInstalling atomic.Bool

func apWgButton(chatID int64, act, arg string) string {
	switch act {
	case "wr":
		if c := apWg[arg]; c != nil {
			c.at, c.err = time.Time{}, ""
		}
		showPanel(chatID, panelScreen)
		return "Asking winget again"
	case "wg":
		if !apWgInstalling.CompareAndSwap(false, true) {
			return "winget is already being installed"
		}
		apWgReg.Lock()
		apWgReg.at = time.Time{}
		apWgReg.Unlock()
		post(chatID, "⬇ Installing winget in the background.\nThe bot will write here when it is done.", "")
		safeGo(func() {
			defer apWgInstalling.Store(false)
			apWingetRegister(context.Background(), true)
			if _, err := apWingetFind(); err != nil {
				post(chatID, "❌ winget could not be installed on this PC.\nOn Windows 10 LTSC and Windows Server it is often not supported.", "")
				return
			}
			handMu.Lock()
			for _, c := range apWg {
				c.at, c.err = time.Time{}, ""
			}
			handMu.Unlock()
			post(chatID, "✅ winget is installed. Open \"📦 winget\" again.", "")
		})
		return ""
	case "ws":
		askText(chatID, "What should I look for in winget? A program name.", "7zip", func(cid int64, t string) { apWgSearch(cid, t) })
		return ""
	case "wua":
		askConfirm(chatID, "update all programs via winget?", func() {
			apWgDo(chatID, "Updating all programs", []string{"upgrade", "--all", "--accept-package-agreements"}, false)
		})
		return ""
	case "wus":
		askConfirm(chatID, "update Microsoft Store apps via winget?", func() {
			apWgDo(chatID, "Updating Store apps", []string{"upgrade", "--all", "--source", "msstore", "--accept-package-agreements"}, false)
		})
		return ""
	case "wi", "wup", "wun":
		k, is, _ := strings.Cut(arg, ":")
		i, _ := strconv.Atoi(is)
		c := apWg[k]
		if c == nil || i < 0 || i >= len(c.rows) {
			return "The list is out of date"
		}
		r := c.rows[i]
		id, sel := r.ID, []string{"--id", r.ID, "-e"}
		if strings.HasSuffix(id, "…") {
			if m := apTruncMatches(c.rows, id); len(m) != 1 {
				var b strings.Builder
				for i, x := range m {
					if i < 6 {
						b.WriteString("• " + esc(trunc(x.Name, 30)) + "\n")
					}
				}
				post(chatID, "⚠️ The ID \""+esc(trunc(id, 40))+"\" is truncated and matches several programs.\nThe action was cancelled:\n\n"+b.String()+"\nFind the right one via \"🔎 Find & install\".", "")
				return "Ambiguous ID"
			}
			sel = []string{"--id", strings.TrimSuffix(id, "…")}
		}
		verb, q, args := "Installing", "install", append(append([]string{"install"}, sel...), "--accept-package-agreements")
		switch act {
		case "wup":
			verb, q, args = "Updating", "update", append(append([]string{"upgrade"}, sel...), "--accept-package-agreements")
		case "wun":
			verb, q, args = "Deleting", "delete", append([]string{"uninstall"}, sel...)
		}
		askConfirm(chatID, q+" "+trunc(r.Name, 40)+"?", func() { apWgDo(chatID, verb+" "+trunc(r.Name, 40), args, true) })
		return ""
	}
	return "unknown action"
}

func apWgSearch(chatID int64, q string) {
	apWgSearchWith(chatID, q, nil, func(rows []wgRow) {
		apWg["s"].rows, apWg["s"].err = rows, ""
		panelGo(chatID, "ap:wl:s:0")
	})
}

func apWgSearchWith(chatID int64, q string, keep func(wgRow) bool, found func([]wgRow)) {
	q = strings.TrimSpace(q)
	if q == "" || strings.HasPrefix(q, "-") {
		post(chatID, "Empty query. Type a program name.", "")
		return
	}
	safeGo(func() {
		id := send(chatID, "⏳ Searching for \""+esc(trunc(q, 30))+"\" in winget…", "")
		out, err := apWGRun(60*time.Second, "search", q)
		var rows []wgRow
		for _, r := range apParseWinget(out, false) {
			if (keep == nil || keep(r)) && len(rows) < 40 {
				rows = append(rows, r)
			}
		}
		code, _ := apExitCode(err)
		handMu.Lock()
		defer handMu.Unlock()
		if id != 0 {
			delMsg(chatID, id)
		}
		if errors.Is(err, errNoWinget) {
			post(chatID, "📦 "+esc(apNoWingetText), "")
			return
		}
		if len(rows) == 0 && err != nil && code != wgNoApps {
			post(chatID, "📦 winget: <pre>"+esc(trunc(apWgFailText(err, out), 500))+"</pre>", "")
			return
		}
		if len(rows) == 0 {
			post(chatID, "Nothing found in winget for \""+esc(trunc(q, 30))+"\".", "")
			return
		}
		found(rows)
	})
}

func apWgDo(chatID int64, title string, args []string, scoped bool) {
	who := actor
	auditf(who, "winget: "+trunc(title, 50), "started")
	safeGo(func() {
		id := send(chatID, "⏳ "+esc(title)+"…\nIf a UAC prompt appears, confirm it on the PC.", "")
		out, err := apRunScoped(20*time.Minute, args, scoped)
		res := "✅ Done"
		if f := apWgFailText(err, out); f != "" {
			res = "❌ Failed: " + esc(trunc(strings.SplitN(f, "\n", 2)[0], 80))
		}
		if tail := apTail(out, 6); tail != "" && !errors.Is(err, errNoWinget) {
			res += "\n<pre>" + esc(tail) + "</pre>"
		}
		auditf(who, "winget: "+trunc(title, 50), trunc(strings.SplitN(res, "\n", 2)[0], 50))
		if id == 0 || !edit(chatID, id, res, "") {
			post(chatID, res, "")
		}
		handMu.Lock()
		apRefresh()
		handMu.Unlock()
	})
}

func apRunScoped(timeout time.Duration, args []string, scoped bool) (string, error) {
	if !scoped || args[0] == "uninstall" {
		return apWGRun(timeout, args...)
	}
	out, err := apWGRun(timeout, append(append([]string(nil), args...), "--scope", "user")...)
	if apNoInstaller(err, out) {
		out, err = apWGRun(timeout, args...)
	}
	return out, err
}

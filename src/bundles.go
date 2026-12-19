package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type bnApp struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type bnBundle struct {
	Name string  `json:"name"`
	Desc string  `json:"desc,omitempty"`
	Apps []bnApp `json:"apps"`
}

type bnStore struct {
	Bundles []bnBundle `json:"bundles"`
}

const (
	bnMaxBundles = 20
	bnMaxApps    = 60
)

var bnBuiltin = []bnBundle{
	{"Basic", "Browser, archiver and media player", []bnApp{
		{"Google.Chrome", "Google Chrome"}, {"7zip.7zip", "7-Zip"}, {"VideoLAN.VLC", "VLC"}}},
	{"Messaging", "Messengers and video calls", []bnApp{
		{"Telegram.TelegramDesktop", "Telegram"}, {"Discord.Discord", "Discord"}}},
	{"Development", "Git, code editor, Python, Node.js", []bnApp{
		{"Git.Git", "Git"}, {"Microsoft.VisualStudioCode", "VS Code"}, {"Python.Python.3.12", "Python 3.12"},
		{"OpenJS.NodeJS.LTS", "Node.js LTS"}}},
	{"For gaming", "Game stores and voice chat", []bnApp{
		{"Valve.Steam", "Steam"}, {"EpicGames.EpicGamesLauncher", "Epic Games"}, {"Discord.Discord", "Discord"}}},
	{"Utilities", "File search, hardware info, archiver", []bnApp{
		{"voidtools.Everything", "Everything"}, {"CPUID.CPU-Z", "CPU-Z"}, {"7zip.7zip", "7-Zip"}}},
}

var (
	bnUser   []bnBundle
	bnLoaded bool
	bnSel    = map[string][]bool{}
	bnFound  []wgRow
	bnPick   = map[string]bool{}
	bnInst   struct {
		rows []wgRow
		at   time.Time
		busy bool
		err  string
		nowg bool
	}
)

func init() {
	extScreens["bn"] = bnScreen
	extButtons["bn"] = bnButton
}

func bnLoad() {
	if !bnLoaded {
		var s bnStore
		stateGet("bundles", &s)
		bnUser, bnLoaded = s.Bundles, true
	}
}

func bnSave() { statePut("bundles", bnStore{Bundles: bnUser}) }

func bnMayInstall(id int64) bool {
	r := roleOf(id)
	return id == 0 || r == roleOwner || r == roleOperator
}

func bnLookup(key string) (*bnBundle, int, bool) {
	if len(key) < 2 {
		return nil, 0, false
	}
	i, err := strconv.Atoi(key[1:])
	if err != nil || i < 0 {
		return nil, 0, false
	}
	bnLoad()
	switch key[0] {
	case 'b':
		if i < len(bnBuiltin) {
			return &bnBuiltin[i], i, true
		}
	case 'u':
		if i < len(bnUser) {
			return &bnUser[i], i, true
		}
	}
	return nil, 0, false
}

func bnValidID(id string) bool {
	if id == "" || len(id) > 100 || id[0] == '-' {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '+' || r == '-') {
			return false
		}
	}
	return true
}

func bnIsStore(id string) bool {
	if len(id) != 12 {
		return false
	}
	for _, r := range id {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func bnNameFromID(id string) string {
	if _, rest, ok := strings.Cut(id, "."); ok && rest != "" {
		return strings.ReplaceAll(rest, ".", " ")
	}
	return id
}

func (b *bnBundle) has(id string) bool {
	for _, a := range b.Apps {
		if strings.EqualFold(a.ID, id) {
			return true
		}
	}
	return false
}

func (b *bnBundle) add(a bnApp) bool {
	a.ID = strings.TrimSpace(a.ID)
	if !bnValidID(a.ID) || b.has(a.ID) || len(b.Apps) >= bnMaxApps {
		return false
	}
	if a.Name = strings.TrimSpace(a.Name); a.Name == "" {
		a.Name = bnNameFromID(a.ID)
	}
	a.Name = trunc(a.Name, 40)
	b.Apps = append(b.Apps, a)
	return true
}

type bnWgPkg struct{ PackageIdentifier string }
type bnWgDet struct{ Argument, Identifier, Name, Type string }
type bnWgSrc struct {
	Packages      []bnWgPkg
	SourceDetails *bnWgDet `json:",omitempty"`
}
type bnWgFile struct {
	Schema        string `json:"$schema"`
	CreationDate  string
	Sources       []bnWgSrc
	WinGetVersion string
}

func bnExport(b bnBundle) []byte {
	var wg, ms []bnWgPkg
	for _, a := range b.Apps {
		if bnIsStore(a.ID) {
			ms = append(ms, bnWgPkg{a.ID})
		} else {
			wg = append(wg, bnWgPkg{a.ID})
		}
	}
	f := bnWgFile{Schema: "https://aka.ms/winget-packages.schema.2.0.json", CreationDate: time.Now().UTC().Format("2006-01-02T15:04:05.000-00:00"), WinGetVersion: "1.6.0"}
	if len(wg) > 0 {
		f.Sources = append(f.Sources, bnWgSrc{wg, &bnWgDet{"https://cdn.winget.microsoft.com/cache", "Microsoft.Winget.Source_8wekyb3d8bbwe", "winget", "Microsoft.PreIndexed.Package"}})
	}
	if len(ms) > 0 {
		f.Sources = append(f.Sources, bnWgSrc{ms, &bnWgDet{"https://storeedgefd.dsx.mp.microsoft.com/v9.0", "StoreEdgeFD", "msstore", "Microsoft.Rest"}})
	}
	if f.Sources == nil {
		f.Sources = []bnWgSrc{}
	}
	out, _ := json.MarshalIndent(f, "", "  ")
	return out
}

func bnParseImport(data []byte) ([]bnApp, error) {
	data = []byte(strings.TrimPrefix(string(data), "\xef\xbb\xbf"))
	var f struct {
		Sources []struct {
			Packages []struct{ PackageIdentifier string }
		}
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, errors.New("this is not JSON")
	}
	if f.Sources == nil {
		return nil, errors.New("no Sources section: a file from winget export is required")
	}
	var tmp bnBundle
	for _, s := range f.Sources {
		for _, p := range s.Packages {
			tmp.add(bnApp{ID: p.PackageIdentifier})
		}
	}
	if len(tmp.Apps) == 0 {
		return nil, errors.New("the file contains no programs (PackageIdentifier)")
	}
	return tmp.Apps, nil
}

var bnReserved = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])$`)

func bnFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' || r < 32 {
			r = '_'
		}
		b.WriteRune(r)
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		s = trunc(s, 40)
		if base, _, _ := strings.Cut(s, "."); bnReserved.MatchString(base) {
			s = "_" + s
		}
		return s
	}
	return "bundle"
}

func bnExportSend(chatID int64, b bnBundle) {
	data := bnExport(b)
	safeGo(func() {
		dir, err := os.MkdirTemp(filesDir, "bundle-")
		if err != nil {
			post(chatID, "could not prepare the file: "+esc(err.Error()), "")
			return
		}
		defer os.RemoveAll(dir)
		p := filepath.Join(dir, bnFileName(b.Name)+".json")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			post(chatID, "could not prepare the file: "+esc(err.Error()), "")
			return
		}
		sendFile("sendDocument", "document", chatID, p, "📦 Bundle \""+esc(trunc(b.Name, 30))+"\"\n\nSend such a file with the caption /bundle to create a bundle.")
	})
}

func bnImportFile(chatID int64, f incoming) {
	if f.size > 1<<20 {
		post(chatID, "the file is larger than 1 MB, so it is not a bundle", "")
		return
	}
	data, err := downloadTelegramFile(f.fileID)
	if err != nil {
		post(chatID, "could not download: "+esc(err.Error()), "")
		return
	}
	apps, err := bnParseImport(data)
	if err != nil {
		post(chatID, "⚠️ Bundle not created: "+esc(err.Error()), "")
		return
	}
	name := strings.TrimSuffix(f.name, filepath.Ext(f.name))
	handMu.Lock()
	defer handMu.Unlock()
	if _, ok := bnCreate(chatID, name, apps); ok {
		post(chatID, fmt.Sprintf("✅ Programs imported: %d.\nThe bundle is now in the list.", len(apps)), "")
	}
}

func bnCreate(chatID int64, name string, apps []bnApp) (string, bool) {
	bnLoad()
	if name = trunc(strings.TrimSpace(name), 30); name == "" {
		name = "My bundle"
	}
	if len(bnUser) >= bnMaxBundles {
		post(chatID, fmt.Sprintf("You already have %d bundles, which is the maximum. Delete one you do not need.", bnMaxBundles), "")
		return "", false
	}
	nb := bnBundle{Name: name}
	for _, a := range apps {
		nb.add(a)
	}
	bnUser = append(bnUser, nb)
	bnSave()
	key := "u" + strconv.Itoa(len(bnUser)-1)
	panelGo(chatID, "bn:c:"+key)
	return key, true
}

func bnInstEnsure() bool {
	if !bnInst.at.IsZero() && time.Since(bnInst.at) < apWgTTL {
		return false
	}
	if !bnInst.busy {
		bnInst.busy = true
		safeGo(func() {
			out, err := apWGRun(90*time.Second, "list")
			rows := apParseWinget(out, false)
			sort.SliceStable(rows, func(i, j int) bool { return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name) })
			handMu.Lock()
			defer handMu.Unlock()
			bnInst.rows, bnInst.at, bnInst.busy, bnInst.err, bnInst.nowg = rows, time.Now(), false, "", errors.Is(err, errNoWinget)
			bnGen++
			if code, _ := apExitCode(err); err != nil && len(rows) == 0 && code != wgNoApps {
				bnInst.err = apWgFailText(err, out)
			}
			bgReady("bn.i", "bn")
		})
	}
	return true
}

func bnHas(rows []wgRow, id string) bool {
	for _, r := range rows {
		if strings.EqualFold(r.ID, id) || (strings.HasSuffix(r.ID, "…") && strings.HasPrefix(strings.ToLower(id), strings.ToLower(strings.TrimSuffix(r.ID, "…")))) {
			return true
		}
	}
	return false
}

func bnPickRows(b *bnBundle) []wgRow {
	var out []wgRow
	for _, r := range bnInst.rows {
		if bnValidID(r.ID) && !b.has(r.ID) {
			out = append(out, r)
		}
	}
	return out
}

var bnGen int

var bnUserGen int

const bnStale = "The list changed: open it again"

func bnSelDrop(key string) {
	bnGen++
	if key == "" {
		bnSel = map[string][]bool{}
	} else {
		delete(bnSel, key)
	}
}

func bnSelFor(key string, b *bnBundle) []bool {
	s := bnSel[key]
	if len(s) != len(b.Apps) {
		s = make([]bool, len(b.Apps))
		for i, a := range b.Apps {
			s[i] = !bnHas(bnInst.rows, a.ID)
		}
		bnSel[key] = s
		bnGen++
	}
	return s
}

func bnNav() []map[string]string {
	return []map[string]string{btn("◀ Back", "p:back"), btn("🔄", "bn:rf"), btn("🏠 Menu", "p:home")}
}

func bnScreen(arg string) (string, kbRows) {
	bnLoad()
	f := strings.Split(arg, ":")
	n := func(i int) int {
		if i < len(f) {
			v, _ := strconv.Atoi(f[i])
			return v
		}
		return 0
	}
	key := ""
	if len(f) > 1 {
		key = f[1]
	}
	switch f[0] {
	case "c":
		return bnCard(key, n(2))
	case "e":
		return bnEditScreen(key)
	case "i":
		return bnPickScreen(key, n(2))
	case "s":
		return bnFoundScreen(key, n(2))
	}
	var rows kbRows
	for i, b := range bnBuiltin {
		rows = append(rows, []map[string]string{btn(fmt.Sprintf("📦 %s (%d)", b.Name, len(b.Apps)), "p:bn:c:b"+strconv.Itoa(i))})
	}
	for i, b := range bnUser {
		rows = append(rows, []map[string]string{btn(trunc(fmt.Sprintf("👤 %s (%d)", b.Name, len(b.Apps)), 34), "p:bn:c:u"+strconv.Itoa(i))})
	}
	if bnMayInstall(panelActor()) {
		rows = append(rows, []map[string]string{btn("➕ New bundle", "bn:new")})
	}
	rows = append(rows, bnNav())
	t := "📦 <b>App bundles</b>\n\nInstall several programs in a row with winget.\n\n" +
		"<b>How</b>\n" +
		"1. Pick a bundle.\n" +
		"2. Mark what you need.\n" +
		"3. Tap \"Install\".\n\n" +
		"<b>Good to know</b>\n" +
		"• Programs go into your profile.\n" +
		"• Most need no UAC prompt.\n" +
		"• 🟢 means the program is already installed.\n" +
		"• Your own bundle: send a <code>winget export</code> .json file with the caption <code>/bundle</code>."
	if !bnMayInstall(panelActor()) {
		t += "\n👀 Your role is viewer."
	}
	return t, rows
}

func bnNote() string {
	t := "\nℹ️ <code>--scope user</code>\n\nThe program is installed for you only, without administrator rights.\nIf an installer needs them, the UAC window appears on the PC itself and cannot be confirmed from a phone."
	if !adminMode() && !isElevated() {
		t += "\nTurn on admin mode (/admin)."
	}
	return t
}

func bnCard(key string, page int) (string, kbRows) {
	b, _, ok := bnLookup(key)
	if !ok {
		return "Bundle not found: it may have been deleted.", kbRows{bnNav()}
	}
	own := key[0] == 'u'
	head := "📦 <b>" + esc(trunc(b.Name, 30)) + "</b>"
	if b.Desc != "" {
		head += "\n" + esc(b.Desc)
	}
	if bnInstEnsure() {
		return head + "\n⏳ checking what is already installed…", kbRows{bnNav()}
	}
	if bnInst.nowg {
		return head + "\n⚠️ " + esc(apNoWingetText) + "\nOr install \"App Installer\" via the browser: aka.ms/getwinget", kbRows{{btn("⬇ Install winget", "ap:wg")}, bnNav()}
	}
	if bnInst.err != "" {
		head += "\n⚠️ Cannot tell what is already installed (winget list): " + esc(trunc(strings.SplitN(bnInst.err, "\n", 2)[0], 80))
	}
	may := bnMayInstall(panelActor())
	sel := bnSelFor(key, b)
	pages, page := prPages(len(b.Apps), page)
	var rows kbRows
	for i := page * prPerPage; i < min((page+1)*prPerPage, len(b.Apps)); i++ {
		a := b.Apps[i]
		mark, label := "⬜ ", trunc(a.Name, 24)
		if sel[i] {
			mark = "✅ "
		}
		if bnHas(bnInst.rows, a.ID) {
			label += " 🟢 installed"
		}
		rows = append(rows, []map[string]string{btn(mark+label, fmt.Sprintf("bn:t:%s:%d:%d", key, i, bnGen))})
	}
	if len(b.Apps) == 0 {
		head += "\n\nEmpty for now.\nAdd programs via search or from the installed ones."
	} else {
		head += "\n\nMark programs with the buttons below.\n• ✅ means install\n• 🟢 means already installed"
	}
	if pages > 1 {
		rows = append(rows, []map[string]string{btn("‹", fmt.Sprintf("p:bn:c:%s:%d", key, max(page-1, 0))),
			btn(fmt.Sprintf("%d/%d", page+1, pages), "p:noop"), btn("›", fmt.Sprintf("p:bn:c:%s:%d", key, min(page+1, pages-1)))})
		head += fmt.Sprintf("\nPage %d of %d", page+1, pages)
	}
	if !may {
		for i := range rows {
			if strings.HasPrefix(rows[i][0]["callback_data"], "bn:t:") {
				rows[i] = []map[string]string{btn(strings.TrimLeft(rows[i][0]["text"], "✅⬜ "), "p:noop")}
			}
		}
		return head + "\n👀 Your role is viewer.", append(rows, bnNav())
	}
	cnt := 0
	for _, v := range sel {
		if v {
			cnt++
		}
	}
	if len(b.Apps) > 0 {
		rows = append(rows, []map[string]string{btn("☑ All", "bn:all:"+key+":1"), btn("⬜ Clear", "bn:all:"+key+":0")})
		rows = append(rows, []map[string]string{btn(fmt.Sprintf("▶ Install selected (%d)", cnt), "bn:go:"+key)})
	}
	if own {
		rows = append(rows, []map[string]string{btn("➕ Search", "bn:sr:"+key), btn("📥 Installed", "bn:pi:"+key)})
		rows = append(rows, []map[string]string{btn("✏️ Rename", "bn:rn:"+key), btn("✂️ Remove", "p:bn:e:"+key), btn("🗑 Bundle", "bn:del:"+key)})
		rows = append(rows, []map[string]string{btn("📤 Export", "bn:ex:"+key)})
	} else {
		rows = append(rows, []map[string]string{btn("📋 Copy", "bn:cp:"+key), btn("📤 Export", "bn:ex:"+key)})
	}
	rows = append(rows, bnNav())
	if j := bnCurrent(); j != nil {
		head += "\n⏳ Installing \"" + esc(trunc(j.title, 24)) + "\" right now.\nWait for it to finish, or stop it."
	}
	return head + "\n" + bnNote(), rows
}

func bnEditScreen(key string) (string, kbRows) {
	b, _, ok := bnLookup(key)
	if !ok || key[0] != 'u' {
		return "Bundle not found.", kbRows{bnNav()}
	}
	var rows kbRows
	for i, a := range b.Apps {
		rows = append(rows, []map[string]string{btn("❌ "+trunc(a.Name, 28), fmt.Sprintf("bn:rm:%s:%d:%d", key, i, bnGen))})
	}
	rows = append(rows, []map[string]string{btn("✔ Done", "bn:bk:"+key)}, bnNav())
	t := "✂️ <b>" + esc(trunc(b.Name, 30)) + "</b>\nTap a program to remove it from the bundle."
	if len(b.Apps) == 0 {
		t = "✂️ The bundle is empty."
	}
	return t, rows
}

func bnPickScreen(key string, page int) (string, kbRows) {
	b, _, ok := bnLookup(key)
	if !ok || key[0] != 'u' {
		return "Bundle not found.", kbRows{bnNav()}
	}
	if bnInstEnsure() {
		bgLoading("bn.i", "bn:i:"+key+":0", "📥 <b>From installed</b>")
		return "📥 <b>From installed</b>" + bgWaitText, kbRows{bnNav()}
	}
	list := bnPickRows(b)
	if len(list) == 0 {
		return "📥 <b>From installed</b>\n\nNo suitable programs.\nThe winget list is empty, or everything is already in the bundle.", kbRows{{btn("✔ Done", "bn:bk:"+key)}, bnNav()}
	}
	pages, page := prPages(len(list), page)
	var rows kbRows
	for i := page * prPerPage; i < min((page+1)*prPerPage, len(list)); i++ {
		mark := "⬜ "
		if bnPick[list[i].ID] {
			mark = "✅ "
		}
		rows = append(rows, []map[string]string{btn(mark+trunc(list[i].Name, 30), fmt.Sprintf("bn:pt:%s:%d:%d", key, i, bnGen))})
	}
	if pages > 1 {
		rows = append(rows, []map[string]string{btn("‹", fmt.Sprintf("p:bn:i:%s:%d", key, max(page-1, 0))),
			btn(fmt.Sprintf("%d/%d", page+1, pages), "p:noop"), btn("›", fmt.Sprintf("p:bn:i:%s:%d", key, min(page+1, pages-1)))})
	}
	cnt := 0
	for _, r := range list {
		if bnPick[r.ID] {
			cnt++
		}
	}
	rows = append(rows, []map[string]string{btn(fmt.Sprintf("✔ Add (%d)", cnt), fmt.Sprintf("bn:pd:%s:0:%d", key, bnGen))}, bnNav())
	return fmt.Sprintf("📥 <b>From installed</b> (%d)\n\nMark the programs to add to \"%s\".", len(list), esc(trunc(b.Name, 24))), rows
}

func bnFoundScreen(key string, page int) (string, kbRows) {
	b, _, ok := bnLookup(key)
	if !ok || key[0] != 'u' {
		return "Bundle not found.", kbRows{bnNav()}
	}
	pages, page := prPages(len(bnFound), page)
	var rows kbRows
	for i := page * prPerPage; i < min((page+1)*prPerPage, len(bnFound)); i++ {
		r := bnFound[i]
		mark := "＋ "
		if b.has(r.ID) {
			mark = "✔ "
		}
		rows = append(rows, []map[string]string{btn(trunc(mark+r.Name+" — "+r.ID, 34), fmt.Sprintf("bn:sa:%s:%d:%d", key, i, bnGen))})
	}
	if pages > 1 {
		rows = append(rows, []map[string]string{btn("‹", fmt.Sprintf("p:bn:s:%s:%d", key, max(page-1, 0))),
			btn(fmt.Sprintf("%d/%d", page+1, pages), "p:noop"), btn("›", fmt.Sprintf("p:bn:s:%s:%d", key, min(page+1, pages-1)))})
	}
	rows = append(rows, []map[string]string{btn("🔍 Search", "bn:sr:"+key), btn("✔ Done", "bn:bk:"+key)}, bnNav())
	return fmt.Sprintf("🔎 <b>Found: %d</b>\n\nTap \"＋\" to add to \"%s\".", len(bnFound), esc(trunc(b.Name, 24))), rows
}

func bnBack(chatID int64, screen string) {
	if n := len(panelStack); n > 0 && panelStack[n-1] == screen {
		panelStack = panelStack[:n-1]
	}
	showPanel(chatID, screen)
}

func bnButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	if act != "rf" && !bnMayInstall(actor) {
		return "⛔ No permission: bundles are installed by the owner and operators"
	}
	key, ix, _ := strings.Cut(arg, ":")
	ix, gen, _ := strings.Cut(ix, ":")
	i, _ := strconv.Atoi(ix)
	b, bi, ok := bnLookup(key)
	needB := act != "rf" && act != "new" && act != "x" && act != "rt" && act != "rb"
	if needB && !ok {
		return "Bundle not found"
	}
	own := ok && key[0] == 'u'
	stale := gen != strconv.Itoa(bnGen)
	ug := bnUserGen
	switch act {
	case "rf":
		bnInst.at = time.Time{}
		showPanel(chatID, panelScreen)
		return "Checking…"
	case "new":
		askText(chatID, "What should the bundle be called?", "My programs", func(cid int64, t string) { bnCreate(cid, t, nil) })
	case "t":
		s := bnSelFor(key, b)
		if i < 0 || i >= len(s) || gen != strconv.Itoa(bnGen) {
			return "The list is out of date: open the bundle again"
		}
		s[i] = !s[i]
		showPanel(chatID, panelScreen)
	case "all":
		s := bnSelFor(key, b)
		for j := range s {
			s[j] = ix == "1"
		}
		showPanel(chatID, panelScreen)
	case "go":
		if bnCurrent() != nil {
			return "An installation is already running"
		}
		if bnInst.nowg {
			return "winget not found"
		}
		var apps []bnApp
		var names []string
		for j, v := range bnSelFor(key, b) {
			if v {
				apps, names = append(apps, b.Apps[j]), append(names, b.Apps[j].Name)
			}
		}
		if len(apps) == 0 {
			return "Nothing selected"
		}
		title := b.Name
		askConfirm(chatID, fmt.Sprintf("install from bundle \"%s\": %s (%d)?\nThey are installed one by one, and you can stop with the button.",
			trunc(title, 24), trunc(strings.Join(names, ", "), 160), len(apps)), func() { bnStart(chatID, title, apps) })
	case "x":
		if j := bnCurrent(); j != nil {
			bnMu.Lock()
			j.stop = true
			bnMu.Unlock()
			safeGo(wgKillInstalls)
			bnPush(j)
			return "Stopped"
		}
		return "Nothing is running"
	case "rt":
		bnMu.Lock()
		var apps []bnApp
		title := ""
		if j := bnJobPtr; j != nil && j.done {
			title = j.title
			for _, it := range j.items {
				if it.St == bnFail || it.St == bnSkip {
					apps = append(apps, it.App)
				}
			}
		}
		bnMu.Unlock()
		if len(apps) == 0 {
			return "Nothing to repeat"
		}
		askConfirm(chatID, fmt.Sprintf("repeat %d from bundle \"%s\"?", len(apps), trunc(title, 24)), func() { bnStart(chatID, title, apps) })
	case "rb":
		powerConfirm(chatID, "reboot", "")
	case "sr":
		if !own {
			return "Only in your own bundle"
		}
		askText(chatID, "What should I look for in winget? A program name.", "7zip", func(cid int64, t string) { bnSearch(cid, key, t, ug) })
	case "sa":
		if !own || stale || i < 0 || i >= len(bnFound) {
			return bnStale
		}
		if b.has(bnFound[i].ID) {
			return "Already in the bundle"
		}
		if !b.add(bnApp{bnFound[i].ID, bnFound[i].Name}) {
			return fmt.Sprintf("Not added (maximum %d)", bnMaxApps)
		}
		bnSave()
		bnSelDrop(key)
		showPanel(chatID, panelScreen)
		return "Added: " + trunc(bnFound[i].Name, 30)
	case "pi":
		if !own {
			return "Only in your own bundle"
		}
		bnPick = map[string]bool{}
		bnGen++
		panelGo(chatID, "bn:i:"+key+":0")
	case "pt":
		list := bnPickRows(b)
		if !own || stale || i < 0 || i >= len(list) {
			return bnStale
		}
		bnPick[list[i].ID] = !bnPick[list[i].ID]
		showPanel(chatID, panelScreen)
	case "pd":
		if !own || stale {
			return bnStale
		}
		added := 0
		for _, r := range bnPickRows(b) {
			if bnPick[r.ID] && b.add(bnApp{r.ID, r.Name}) {
				added++
			}
		}
		bnPick = map[string]bool{}
		bnSave()
		bnSelDrop(key)
		bnBack(chatID, "bn:c:"+key)
		return fmt.Sprintf("Added: %d", added)
	case "bk":
		bnBack(chatID, "bn:c:"+key)
	case "rm":
		if !own || stale || i < 0 || i >= len(b.Apps) {
			return bnStale
		}
		b.Apps = append(b.Apps[:i:i], b.Apps[i+1:]...)
		bnSave()
		bnSelDrop(key)
		showPanel(chatID, panelScreen)
	case "rn":
		if !own {
			return "A built-in bundle cannot be renamed: make a copy with \"📋 Copy\""
		}
		askText(chatID, "New bundle name?", b.Name, func(cid int64, t string) {
			if bnUserGen != ug {
				post(cid, "⚠️ "+bnStale+": the bundle was not renamed.", "")
				return
			}
			if nb, _, ok := bnLookup(key); ok && key[0] == 'u' && strings.TrimSpace(t) != "" {
				nb.Name = trunc(strings.TrimSpace(t), 30)
				bnSave()
				showPanel(cid, panelScreen)
			}
		})
	case "del":
		if !own {
			return "A built-in bundle cannot be deleted"
		}
		askConfirm(chatID, "delete the bundle \""+trunc(b.Name, 30)+"\"?", func() {
			bnLoad()
			if bnUserGen != ug {
				post(chatID, "⚠️ "+bnStale+": the bundle was not deleted.", "")
				return
			}
			if bi < len(bnUser) {
				bnUser = append(bnUser[:bi:bi], bnUser[bi+1:]...)
				bnUserGen++
				bnSave()
			}
			bnSelDrop("")
			showPanel(chatID, "bn")
		})
	case "cp":
		bnCreate(chatID, b.Name+" (mine)", b.Apps)
	case "ex":
		bnExportSend(chatID, *b)
		return "Preparing the file…"
	default:
		return "unknown action"
	}
	return ""
}

func bnSearch(chatID int64, key, q string, ug int) {
	apWgSearchWith(chatID, q, func(r wgRow) bool { return bnValidID(r.ID) }, func(rows []wgRow) {
		if bnUserGen != ug {
			post(chatID, "⚠️ "+bnStale+".", "")
			return
		}
		bnFound = rows
		bnGen++
		panelGo(chatID, "bn:s:"+key+":0")
	})
}

const (
	bnWait = iota
	bnRun
	bnOK
	bnFail
	bnSkip
)

const (
	bnAlready    = 0x8A150061
	bnRebootA    = 0x8A150109
	bnRebootB    = 0x8A15010B
	bnNoElevate  = 0x8A150056
	bnInUseA     = 0x8A150101
	bnInUseB     = 0x8A150103
	bnInProgress = 0x8A150102
)

type bnItem struct {
	App       bnApp
	St        int
	Note, Why string
	Already   bool
}

type bnJob struct {
	chat, msg int64
	title     string
	items     []bnItem
	start     time.Time
	took      time.Duration
	stop      bool
	done      bool
	reboot    bool
	admin     bool
	who       int64
}

var (
	bnMu     sync.Mutex
	bnJobPtr *bnJob
)

func bnCurrent() *bnJob {
	bnMu.Lock()
	defer bnMu.Unlock()
	if bnJobPtr != nil && !bnJobPtr.done {
		return bnJobPtr
	}
	return nil
}

func bnClassify(code uint32, hasCode bool, err error, out string) (st int, short, why string, reboot bool) {
	if err == nil {
		return bnOK, "", "", false
	}
	if errors.Is(err, errNoWinget) {
		return bnFail, "no winget", apNoWingetText, false
	}
	if hasCode {
		switch code {
		case bnAlready:
			return bnOK, "already installed", "", false
		case bnRebootA, bnRebootB:
			return bnOK, "restart", "a PC restart is required", true
		case wgNoInstaller:
			return bnFail, "no installer", "no applicable installer for this system", false
		case bnNoElevate:
			return bnFail, "not as admin", "the installer refuses to run with administrator rights", false
		case bnInUseA, bnInUseB:
			return bnFail, "app in use", "close the program and try again", false
		case bnInProgress:
			return bnFail, "other install", "another installation is already running; wait for it to finish", false
		case wgNeedsAdmin:
			return bnFail, "need admin", "administrator rights are required: turn on admin mode (/admin)", false
		case wgDownload:
			return bnFail, "download failed", "the download failed: check the internet connection and try again", false
		case wgHash:
			return bnFail, "bad checksum", "the checksum of the downloaded file does not match", false
		case wgNoApps:
			return bnFail, "not found", "no such package in winget", false
		}
		return bnFail, fmt.Sprintf("code %X", code&0xFFFF), fmt.Sprintf("winget returned code 0x%X", code), false
	}
	return bnFail, "error", trunc(apWgFailText(err, out), 80), false
}

func bnArgs(a bnApp) []string {
	args := []string{"install", "--id", a.ID}
	if bnIsStore(a.ID) {
		args = append(args, "-s", "msstore")
	} else {
		args = append(args, "-e")
	}
	args = append(args, "--silent", "--accept-package-agreements")
	return args
}

func bnInstallOne(a bnApp) (st int, short, why string, reboot bool) {
	out, err := apRunScoped(20*time.Minute, bnArgs(a), !bnIsStore(a.ID))
	code, has := apExitCode(err)
	return bnClassify(code, has, err, out)
}

func bnStart(chatID int64, title string, apps []bnApp) {
	if !bnMayInstall(actor) {
		post(chatID, roleDeniedText, "")
		return
	}
	bnMu.Lock()
	if bnJobPtr != nil && !bnJobPtr.done {
		bnMu.Unlock()
		post(chatID, "An installation of a bundle is already running: wait for it to finish or stop it.", "")
		return
	}
	j := &bnJob{chat: chatID, title: title, start: time.Now(), who: actor}
	for _, a := range apps {
		j.items = append(j.items, bnItem{App: a})
	}
	bnJobPtr = j
	bnMu.Unlock()
	auditf(j.who, "bundle: "+trunc(title, 30), fmt.Sprintf("started, %d items", len(apps)))
	safeGo(func() { bnRunJob(j) })
}

func bnLine(it bnItem) string {
	icon := map[int]string{bnWait: "•", bnRun: "⏳", bnOK: "✔", bnFail: "✖", bnSkip: "⏭"}[it.St]
	l := icon + " " + trunc(it.App.Name, 12)
	if it.Note != "" {
		l += " " + trunc(it.Note, 15)
	}
	return l
}

func bnRender(j *bnJob) (string, kbRows) {
	done, ok, already, fail, skip := 0, 0, 0, 0, 0
	var pre []string
	for _, it := range j.items {
		pre = append(pre, esc(bnLine(it)))
		switch it.St {
		case bnOK:
			done++
			if it.Already {
				already++
			} else {
				ok++
			}
		case bnFail:
			done++
			fail++
		case bnSkip:
			done++
			skip++
		}
	}
	d := j.took
	if !j.done {
		d = time.Since(j.start)
	}
	head := fmt.Sprintf("📦 <b>%s</b>: %d of %d", esc(trunc(j.title, 24)), done, len(j.items))
	if j.done {
		head += map[bool]string{true: " ⚠️", false: " ✅"}[fail > 0 || skip > 0]
	}
	t := head + "\n<pre>" + strings.Join(pre, "\n") + "</pre>\n⏱ " + trDur(d)
	if !j.done {
		t += "\nIf a UAC prompt appears, confirm it on the PC."
		if j.stop {
			t += "\n⏹ Stopping…"
		}
		return t, kbRows{{btn("⏹ Stop", "bn:x")}}
	}
	t += fmt.Sprintf("\nInstalled: %d, already installed: %d, errors: %d", ok, already, fail)
	if skip > 0 {
		t += fmt.Sprintf(", skipped: %d", skip)
	}
	for _, it := range j.items {
		if it.St == bnFail && it.Why != "" {
			t += "\n✖ " + esc(trunc(it.App.Name, 24)) + ": " + esc(trunc(it.Why, 90))
		}
	}
	if j.reboot {
		t += "\n🔄 Some programs need a PC restart."
	}
	if j.admin {
		t += "\n💡 Administrator rights are required: turn on admin mode (/admin) and try again."
	}
	var rows kbRows
	if fail+skip > 0 {
		rows = append(rows, []map[string]string{btn(fmt.Sprintf("🔁 Retry failed (%d)", fail+skip), "bn:rt")})
	}
	if j.reboot {
		rows = append(rows, []map[string]string{btn("🔄 Restart PC", "bn:rb")})
	}
	return t, append(rows, []map[string]string{btn("📦 Bundles", "p:bn")})
}

func bnPush(j *bnJob) {
	bnMu.Lock()
	t, rows := bnRender(j)
	msg := j.msg
	bnMu.Unlock()
	if msg != 0 {
		editLater(j.chat, msg, t, kbJSON(rows))
	}
}

func bnRunJob(j *bnJob) {
	bnMu.Lock()
	t, rows := bnRender(j)
	bnMu.Unlock()
	id := send(j.chat, t, kbJSON(rows))
	bnMu.Lock()
	j.msg = id
	bnMu.Unlock()

	stopTick := progTicker(5*time.Second, func() { bnPush(j) })
	for i := range j.items {
		bnMu.Lock()
		stop := j.stop
		if stop {
			for k := i; k < len(j.items); k++ {
				j.items[k].St, j.items[k].Note = bnSkip, "stopped"
			}
		} else {
			j.items[i].St = bnRun
		}
		app := j.items[i].App
		bnMu.Unlock()
		if stop {
			break
		}
		bnPush(j)
		st, short, why, reboot := bnInstallOne(app)
		bnMu.Lock()
		if j.stop && st == bnFail {
			st, short, why = bnSkip, "stopped", ""
		}
		it := &j.items[i]
		it.St, it.Note, it.Why, it.Already = st, short, why, short == "already installed"
		j.reboot = j.reboot || reboot
		j.admin = j.admin || strings.Contains(why, "/admin")
		bnMu.Unlock()
	}
	stopTick()
	bnMu.Lock()
	j.done, j.took = true, time.Since(j.start)
	t, rows = bnRender(j)
	fails := 0
	for _, it := range j.items {
		if it.St == bnFail {
			fails++
		}
	}
	bnMu.Unlock()
	auditf(j.who, "bundle: "+trunc(j.title, 30), fmt.Sprintf("done, errors %d", fails))
	if j.msg == 0 || !edit(j.chat, j.msg, t, kbJSON(rows)) {
		post(j.chat, t, kbJSON(rows))
	}
	handMu.Lock()
	apRefresh()
	bnInst.at = time.Time{}
	bnSelDrop("")
	handMu.Unlock()
}

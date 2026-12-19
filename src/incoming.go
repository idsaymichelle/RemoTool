package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type fileOfferT struct {
	chat  int64
	files []incoming
	dir   string
	at    time.Time
}

var (
	fileOffers   = map[string]fileOfferT{}
	fileBatch    = map[int64]*fileOfferT{}
	fileOfferSeq int
)

const fiBatchGap = 1500 * time.Millisecond

var fiRunnable = map[string]bool{".exe": true, ".msi": true, ".py": true, ".ps1": true, ".bat": true, ".cmd": true, ".js": true}

var fiShellRuns = map[string]bool{".vbs": true, ".vbe": true, ".wsf": true, ".wsh": true, ".jse": true, ".hta": true, ".reg": true, ".lnk": true, ".url": true, ".scr": true, ".com": true, ".pif": true}

func fiRuns(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	_, code := langExt[ext]
	return fiRunnable[ext] || code
}

func fiShellRun(name string) bool { return fiShellRuns[strings.ToLower(filepath.Ext(name))] }

func fiOpenLabel(name string) string {
	if fiRuns(name) || fiShellRun(name) {
		return "▶ Run once, keep nothing"
	}
	return "👁 Open once, keep nothing"
}

func init() {
	extButtons["fo"] = fileOfferButton
	extButtons["rd"] = func(chatID int64, rest string) string {
		id, ok := strings.CutPrefix(rest, "d:")
		if !ok {
			return ""
		}
		askDel(chatID, cbMsg)
		safeGo(func() { roDelete(id) })
		return "Deleting"
	}
}

var (
	roDirs = map[string]string{}
	roSeq  int
)

func roDelete(id string) {
	handMu.Lock()
	dir := roDirs[id]
	delete(roDirs, id)
	handMu.Unlock()
	if dir == "" {
		return
	}
	for i := 0; i < 12; i++ {
		if os.RemoveAll(dir) == nil {
			if _, err := os.Stat(dir); os.IsNotExist(err) {
				return
			}
		}
		time.Sleep(5 * time.Second)
	}
}

func fileOffer(chatID int64, f incoming, dir string) {
	fuHintDrop(chatID)
	if f.size > 20<<20 && !mtReady() {
		post(chatID, fmt.Sprintf("\"%s\" (%s)\n\nTelegram does not let bots download files larger than 20 MB.\n\nTo receive it, do one of these:\n• Turn on 🛠 Settings → \"📦 Big files\" (free keys from my.telegram.org)\n• Send it in parts of up to 20 MB (7-Zip → \"Split to volumes\"), and the bot joins them itself.",
			esc(f.name), human(float64(f.size))), "")
		return
	}
	if b := fileBatch[chatID]; b != nil {
		b.files, b.at = append(b.files, f), time.Now()
		return
	}
	b := &fileOfferT{chat: chatID, files: []incoming{f}, dir: dir, at: time.Now()}
	fileBatch[chatID] = b
	var tick func()
	tick = func() {
		handMu.Lock()
		defer handMu.Unlock()
		if fileBatch[chatID] != b {
			return
		}
		if left := fiBatchGap - time.Since(b.at); left > 0 {
			time.AfterFunc(left, func() { safeGo(tick) })
			return
		}
		fileOfferFlush(chatID)
	}
	time.AfterFunc(fiBatchGap, func() { safeGo(tick) })
}

func fileOfferFlush(chatID int64) {
	b := fileBatch[chatID]
	if b == nil {
		return
	}
	delete(fileBatch, chatID)
	for k, o := range fileOffers {
		if time.Since(o.at) > time.Hour {
			delete(fileOffers, k)
		}
	}
	fileOfferSeq++
	id := strconv.FormatInt(time.Now().Unix()%100000, 36) + "." + strconv.Itoa(fileOfferSeq)
	b.at = time.Now()
	fileOffers[id] = *b
	label := filepath.Base(b.dir)
	if label == `\` || label == "/" || label == "." {
		label = b.dir
	}
	rows := kbRows{{btn("💾 Save here ("+trunc(label, 18)+")", "fo:s:"+id)},
		{btn("🖥 Desktop", "fo:p:desk:"+id), btn("⬇ Downloads", "fo:p:down:"+id), btn("📄 Documents", "fo:p:docs:"+id)},
		{btn("📁 Another folder…", "fo:d:"+id)}}
	if len(b.files) == 1 {
		rows = append(rows, []map[string]string{btn(fiOpenLabel(b.files[0].name), "fo:r:"+id)})
	}
	rows = append(rows, []map[string]string{btn("✖ Cancel", "fo:x:"+id)})
	var head string
	if len(b.files) == 1 {
		f := b.files[0]
		head = fmt.Sprintf("📥 <b>%s</b> (%s)\n\nWhere should it go?", esc(f.name), human(float64(f.size)))
	} else {
		var total int64
		var list strings.Builder
		for i, f := range b.files {
			total += f.size
			if i < 8 {
				list.WriteString("\n• " + esc(trunc(f.name, 40)))
			}
		}
		if n := len(b.files) - 8; n > 0 {
			fmt.Fprintf(&list, "\n• and %d more", n)
		}
		head = fmt.Sprintf("📥 <b>%d files</b> (%s)\n%s\n\nWhere should they go?", len(b.files), human(float64(total)), list.String())
	}
	postHold(chatID, head+"\nOpen folder: <code>"+esc(b.dir)+"</code>", kbJSON(rows))
}

func fileSaveAll(chatID int64, files []incoming, dir string) {
	defer filesRefreshIf(chatID, dir)
	if len(files) == 1 {
		saveIncoming(chatID, files[0], dir)
		return
	}
	var n int
	var total int64
	for _, f := range files {
		if _, size, ok := fetchIncoming(chatID, f, dir); ok {
			n, total = n+1, total+size
		}
	}
	post(chatID, fmt.Sprintf("✅ Saved %d of %d files (%s) to <code>%s</code>", n, len(files), human(float64(total)), esc(dir)), "")
}

func filesRefreshIf(chatID int64, dir string) {
	handMu.Lock()
	defer handMu.Unlock()
	if !samePath(dir, cwd) || panelChat != chatID || panelScreen != "files" {
		return
	}
	pg := browsePage
	if loadBrowse(cwd) == nil {
		browsePage = pg
		showPanel(chatID, "files")
	}
}

func fiKnownDir(key string) string {
	home, _ := os.UserHomeDir()
	name := map[string]string{"desk": "Desktop", "down": "Downloads", "docs": "Documents"}[key]
	if home == "" || name == "" {
		return ""
	}
	for _, d := range []string{filepath.Join(home, name), filepath.Join(home, "OneDrive", name)} {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
	}
	return ""
}

func fileOfferButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	key := ""
	if act == "p" {
		key, arg, _ = strings.Cut(arg, ":")
	}
	o, ok := fileOffers[arg]
	if !ok || o.chat != chatID || time.Since(o.at) > time.Hour {
		askDel(chatID, cbMsg)
		return "This offer is no longer valid: send the file again"
	}
	save := func(dir string) {
		delete(fileOffers, arg)
		askDel(chatID, cbMsg)
		safeGo(func() { fileSaveAll(chatID, o.files, dir) })
	}
	switch act {
	case "x":
		delete(fileOffers, arg)
		askDel(chatID, cbMsg)
		panelFollow(chatID)
		return "Cancelled"
	case "s":
		save(o.dir)
		return "Saving"
	case "p":
		dir := fiKnownDir(key)
		if dir == "" {
			return "That folder was not found on this PC"
		}
		save(dir)
		return "Saving"
	case "d":
		offerMsg := cbMsg
		what := esc(o.files[0].name)
		if len(o.files) > 1 {
			what = strconv.Itoa(len(o.files)) + " files"
		}
		askText(chatID, "Send the folder for <b>"+what+"</b>.\nFor example: <code>D:\\Downloads</code>\nA folder that does not exist is created.", "", func(c int64, t string) {
			dir := resolvePath(strings.Trim(strings.TrimSpace(t), `"`))
			if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
				askRetry(c, "❌ That is a file, not a folder.")
				return
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				askRetry(c, "❌ Cannot use that folder: "+esc(err.Error()))
				return
			}
			if _, live := fileOffers[arg]; !live {
				post(c, "This offer is no longer valid: send the file again", "")
				return
			}
			delete(fileOffers, arg)
			askDel(c, offerMsg)
			panelFollow(c)
			safeGo(func() { fileSaveAll(c, o.files, dir) })
		})
		return ""
	case "r":
		if len(o.files) != 1 {
			return ""
		}
		f, offerMsg := o.files[0], cbMsg
		q := "run " + f.name + " on the PC now? Its file is deleted when it exits."
		if fiShellRun(f.name) {
			q = "run " + f.name + " on the PC now? Windows starts it with its own program (a script, a registry import or a shortcut). The file is deleted within an hour."
		} else if !fiRuns(f.name) {
			q = "open " + f.name + " on the PC now, without saving it?"
		}
		askConfirm(chatID, q, func() {
			if _, live := fileOffers[arg]; !live {
				post(chatID, "This offer is no longer valid: send the file again", "")
				return
			}
			delete(fileOffers, arg)
			askDel(chatID, offerMsg)
			safeGo(func() { runOnce(chatID, f) })
		})
		return ""
	}
	return ""
}

func runOnce(chatID int64, f incoming) {
	if f.size > 20<<20 && !mtReady() {
		post(chatID, "The file is larger than 20 MB: turn on 🛠 Settings → \"📦 Big files\" first.", "")
		return
	}
	dir, err := os.MkdirTemp(dataDir(), "runonce-")
	if err != nil {
		post(chatID, "error: "+esc(err.Error()), "")
		return
	}
	path, _, ok := fetchIncoming(chatID, f, dir)
	if !ok {
		os.RemoveAll(dir)
		return
	}
	ext := strings.ToLower(filepath.Ext(path))
	if lang, script := langExt[ext]; script {
		code, err := os.ReadFile(path)
		os.RemoveAll(dir)
		if err != nil {
			post(chatID, "error: "+esc(err.Error()), "")
			return
		}
		handMu.Lock()
		startRun(chatID, 0, lang, string(code), "")
		handMu.Unlock()
		return
	}
	if ext != ".exe" && ext != ".msi" {
		if err := apShellOpen(path); err != nil {
			os.RemoveAll(dir)
			post(chatID, "❌ Could not open "+esc(f.name)+": "+esc(err.Error()), "")
			return
		}
		handMu.Lock()
		roSeq++
		id := strconv.FormatInt(time.Now().Unix()%1000000, 36) + strconv.Itoa(roSeq)
		roDirs[id] = dir
		handMu.Unlock()
		post(chatID, "👁 <b>"+esc(f.name)+"</b> is open on the PC.\nIts file is deleted in an hour, or now with the button.",
			kbJSON(kbRows{{btn("🗑 Delete now", "rd:d:"+id)}}))
		time.AfterFunc(time.Hour, func() { safeGo(func() { roDelete(id) }) })
		return
	}
	wait, err := roStart(path, dir)
	if err != nil {
		os.RemoveAll(dir)
		post(chatID, "❌ Could not start "+esc(f.name)+": "+esc(err.Error()), "")
		return
	}
	post(chatID, "▶ <b>"+esc(f.name)+"</b> started on the PC. Its file is deleted when it exits.", "")
	wait()
	gone := false
	for i := 0; i < 60 && !gone; i++ {
		os.RemoveAll(dir)
		_, err := os.Stat(dir)
		if gone = os.IsNotExist(err); !gone {
			time.Sleep(5 * time.Second)
		}
	}
	if gone {
		post(chatID, "⏹ "+esc(f.name)+" exited; its file was deleted.", "")
	} else {
		post(chatID, "⏹ "+esc(f.name)+" exited.\nIts file is still in use, so it is deleted at the next start of RemoTool.", "")
	}
}

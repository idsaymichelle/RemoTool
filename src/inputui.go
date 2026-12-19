package main

import (
	"fmt"
	"image"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	inFastPct   = 8.0
	inAccelWin  = 1500 * time.Millisecond
	inHoldMax   = 15 * time.Second
	macroPerPg  = 8
	inCropW     = 400
	inCropH     = 300
	inMacroHelp = "One command per line, # starts a comment:\n" +
		"key ctrl+c — a hotkey\n" +
		"type hello — type text (\\n is Enter)\n" +
		"wait 500 | 1s | 2.5s — a pause\n" +
		"click [left|right|middle|double]\n" +
		"move 50% 50% — cursor to a screen point\n" +
		"move +5% -2% — shift the cursor\n" +
		"scroll 3 — up, scroll -3 — down\n" +
		"down — hold the left button\n" +
		"up — release the left button\n" +
		"repeat 3 … end — repeat (up to 2 levels)\n" +
		"lock — lock the PC\n" +
		"At most 200 steps and 60 seconds."
	inMacroExample = "key win+r\nwait 500\ntype notepad\nkey enter"
)

var inStepPcts = map[byte]float64{'f': 0.5, 'n': 2, 'x': inFastPct}
var inDirs = map[string][2]int{"nw": {-1, -1}, "n": {0, -1}, "ne": {1, -1}, "w": {-1, 0}, "e": {1, 0}, "sw": {-1, 1}, "s": {0, 1}, "se": {1, 1}}

type inAccel struct {
	dir string
	n   int
	at  time.Time
}

func (a *inAccel) next(dir string, now time.Time) float64 {
	if dir == a.dir && now.Sub(a.at) <= inAccelWin {
		a.n++
	} else {
		a.n = 1
	}
	a.dir, a.at = dir, now
	switch {
	case a.n >= 5:
		return 2
	case a.n >= 3:
		return 1.5
	}
	return 1
}

func inStepPct(base, mult float64) float64 { return math.Min(base*mult, inFastPct) }

func inPx(pct float64, dim int) int { return max(1, int(math.Round(pct/100*float64(dim)))) }

type inRect struct{ X, Y, W, H float64 }

func (r inRect) cell(n int) inRect {
	w, h := r.W/3, r.H/3
	return inRect{r.X + float64(n%3)*w, r.Y + float64(n/3)*h, w, h}
}

func (r inRect) centre() (int, int) {
	return int(math.Round(r.X + r.W/2)), int(math.Round(r.Y + r.H/2))
}

func inCropRect(cx, cy, w, h, cw, ch int) image.Rectangle {
	cw, ch = min(cw, w), min(ch, h)
	x := max(0, min(cx-cw/2, w-cw))
	y := max(0, min(cy-ch/2, h-ch))
	return image.Rect(x, y, x+cw, y+ch)
}

var inPad struct {
	mu    sync.Mutex
	step  byte
	acc   inAccel
	held  bool
	timer *time.Timer
	gen   uint64
	mon   int
	gLvl  int
	gReg  inRect
}

func inStep() byte {
	if inPad.step == 0 {
		return 'n'
	}
	return inPad.step
}

func inPadRelease() bool { return inPadReleaseGen(0) }

func inPadReleaseGen(gen uint64) bool {
	inPad.mu.Lock()
	defer inPad.mu.Unlock()
	if !inPad.held || (gen != 0 && gen != inPad.gen) {
		return false
	}
	inPad.held = false
	if inPad.timer != nil {
		inPad.timer.Stop()
	}
	sysMouse("lup")
	return true
}

func inPadLeave() {
	if inPadRelease() {
		macroRecAdd("up")
	}
}

func inMonRow() []map[string]string {
	inPad.mu.Lock()
	mon := inPad.mon
	inPad.mu.Unlock()
	if n := len(scrMonitors()); n > 1 {
		return []map[string]string{btn("🖥 Monitor: "+scrMonName(mon, n), "in:mon")}
	}
	return nil
}

func inArea() (x, y, w, h int) {
	inPad.mu.Lock()
	mon := inPad.mon
	inPad.mu.Unlock()
	return scrArea(mon)
}

func inOK(res string) bool { return !macroFailed(res) }

func init() {
	extScreens["in"] = inScreen
	extButtons["in"] = inButton
	extButtons["mc"] = mcButton
}

func inRecRow() []map[string]string {
	if on, n, _ := macroRecState(); on {
		label := fmt.Sprintf("⏺ steps: %d", n)
		if macroRecFull() {
			label = "⏺ limit"
		}
		return []map[string]string{btn(label, "p:in:mc"), btnStyle("⏹ Save", "mc:save", "danger")}
	}
	return nil
}

func inWithRec(rows kbRows) kbRows {
	if r := inRecRow(); r != nil {
		return append(kbRows{r}, rows...)
	}
	return rows
}

func inScreen(arg string) (string, kbRows) {
	switch {
	case arg == "m":
		inPad.mu.Lock()
		inPad.gLvl = 0
		inPad.mu.Unlock()
		return inPadScreen()
	case arg == "g":
		return inGridScreen()
	case strings.HasPrefix(arg, "mc"):
		inPadLeave()
		return mcScreen(arg)
	}
	inPadLeave()
	return inMainScreen()
}

var inLast string

func inMainScreen() (string, kbRows) {
	last := inLast
	inLast = ""
	if last != "" {
		last = last + "\n\n"
	}
	text := last + "⌨️ <b>Input</b>\n\n" +
		"The buttons press keys in the window that is active on the PC now.\n\n" +
		"<b>Sections</b>\n" +
		"• \"🖱 Mouse\": the cursor and clicks.\n" +
		"• \"🎬 Macros\": ready-made key sequences.\n" +
		"• \"🪟 Windows\" (in the menu): pick another window first.\n\n" +
		"<b>Keys stuck?</b>\nIf Ctrl, Win or Alt stay pressed, tap \"🧹 Release\"."
	if fgElevated() {
		text += "\n\n🔒 An administrator window is active. Windows blocks typing into it unless \"🛡 Admin mode\" is on."
	}
	return text, inWithRec(kbRows{
		{btn("✏️ Text", "in:t"), btn("⌨️ Hotkey", "in:c")},
		{btn("Alt+Tab", "in:k:alt+tab"), btn("Win+D", "in:k:win+d"), btnStyle("Alt+F4", "in:k:alt+f4", "danger")},
		{btn("Enter", "in:k:enter"), btn("Esc", "in:k:esc"), btn("Space", "in:k:space"), btn("⌫", "in:k:backspace")},
		{btn("Ctrl+A", "in:k:ctrl+a"), btn("Ctrl+C", "in:k:ctrl+c"), btn("Ctrl+V", "in:k:ctrl+v"), btn("Ctrl+Z", "in:k:ctrl+z")},
		{btn("←", "in:k:left"), btn("↑", "in:k:up"), btn("↓", "in:k:down"), btn("→", "in:k:right")},
		{btn("🌐 Layout", "in:k:win+space"), btn("◀ Desktop", "in:k:ctrl+win+left"), btn("Desktop ▶", "in:k:ctrl+win+right")},
		{btn("Win+Tab", "in:k:win+tab"), btn("➕ Desktop", "in:k:ctrl+win+d"), btn("✖ Desktop", "in:k:ctrl+win+f4")},
		{btn("🖱 Mouse", "p:in:m"), btn("🎬 Macros", "p:in:mc")},
		{btn("🧹 Release", "in:rel")},
		nav("in"),
	})
}

func inPadScreen() (string, kbRows) {
	_, _, w, _ := inArea()
	inPad.mu.Lock()
	st, held := inStep(), inPad.held
	inPad.mu.Unlock()
	pct := inStepPcts[st]
	text := fmt.Sprintf("🖱 <b>Mouse</b>\n\n"+
		"• Arrows move the cursor. Step now: <b>%g%% ≈ %d px</b>. Pressing the same arrow again makes the step grow, up to \"Fast\".\n"+
		"• LMB, RMB and MMB: left, right and middle click. 2×: double click.\n"+
		"• ⇞ and ⇟ scroll.\n"+
		"• 📸 takes a snapshot around the cursor.\n"+
		"• Hold keeps the left button down for dragging. It lets go after %d s, or when you leave this screen.", pct, inPx(pct, w), int(inHoldMax.Seconds()))
	if held {
		text += "\n\n✊ <b>Left button held</b> — move the cursor and press \"Release\"."
	}
	mark := func(label string, b byte) string {
		if st == b {
			return "✓ " + label
		}
		return label
	}
	rows := kbRows{
		{btn("↖", "in:p:nw"), btn("↑", "in:p:n"), btn("↗", "in:p:ne"), btn("⇞", "in:w:3")},
		{btn("←", "in:p:w"), btn("⊙", "in:p:c"), btn("→", "in:p:e"), btn("⇟", "in:w:-3")},
		{btn("↙", "in:p:sw"), btn("↓", "in:p:s"), btn("↘", "in:p:se"), btn("📸", "in:cam")},
		{btn("LMB", "in:b:l"), btn("RMB", "in:b:r"), btn("2×", "in:b:d"), btn("MMB", "in:b:m")},
		{btn(mark("Fine", 'f'), "in:z:f"), btn(mark("Normal", 'n'), "in:z:n"), btn(mark("Fast", 'x'), "in:z:x")},
		{btn("✊ Hold", "in:h:1"), btn("✋ Release", "in:h:0")},
		nav("in:m"),
	}
	if r := inMonRow(); r != nil {
		rows = append(kbRows{rows[0], rows[1], rows[2], rows[3], rows[4], rows[5], r}, rows[6])
	}
	return text, inWithRec(rows)
}

func inGridScreen() (string, kbRows) {
	inPad.mu.Lock()
	lvl := inPad.gLvl
	inPad.mu.Unlock()
	head := "level 1 of 2: the whole screen is split into 9 parts"
	if lvl == 1 {
		head = "level 2 of 2: refine within the chosen part"
	}
	text := "🎯 <b>Grid</b>\n\n<b>What it is:</b> a quick cursor jump.\n\n<b>How:</b>\n• Tap a part of the screen; the arrow shows where it is.\n• The cursor moves to the center of that part, and the screen is split into 9 again.\n• A second tap refines the position.\n• To check the result, press \"📸\".\n\n<i>" + head + "</i>"
	rows := kbRows{
		{btn("↖", "in:g:0"), btn("↑", "in:g:1"), btn("↗", "in:g:2")},
		{btn("←", "in:g:3"), btn("⊙", "in:g:4"), btn("→", "in:g:5")},
		{btn("↙", "in:g:6"), btn("↓", "in:g:7"), btn("↘", "in:g:8")},
		{btn("↺ Restart", "in:g:r"), btn("📸", "in:cam"), btn("🖱 To mouse", "p:in:m")},
		nav("in:g"),
	}
	if r := inMonRow(); r != nil {
		rows = append(kbRows{rows[0], rows[1], rows[2], rows[3], r}, rows[4])
	}
	return text, inWithRec(rows)
}

func inRecordTo(x, y int) {
	ax, ay, aw, ah := scrArea(0)
	macroRecAdd(fmt.Sprintf("move %.2f%% %.2f%%", macroAbsPct(x-ax, aw), macroAbsPct(y-ay, ah)))
}

func inRecPct(pct float64, w, vw int) float64 { return pct * float64(w) / float64(max(vw, 1)) }

func inRecordMove(dx, dy int, pct float64) {
	macroRecAdd(fmt.Sprintf("move %+g%% %+g%%", float64(dx)*pct, float64(dy)*pct))
}

func inButton(chatID int64, rest string) string {
	wasFull := macroRecFull()
	res := inButton1(chatID, rest)
	if !wasFull && macroRecFull() {
		res = trunc(res+". The recording is full (200 steps or 60 s): save it", 190)
	}
	if on, _, _ := macroRecState(); on && panelChat == chatID && panelScreen != "" {
		showPanel(chatID, panelScreen)
	}
	return res
}

func inButton1(chatID int64, rest string) string {
	verb, arg, _ := strings.Cut(rest, ":")
	defer screenAfterAction(chatID)
	switch verb {
	case "mon":
		inPad.mu.Lock()
		inPad.mon = scrNext(inPad.mon, len(scrMonitors()))
		inPad.gLvl = 0
		inPad.mu.Unlock()
		if panelScreen == "in:g" {
			showPanel(chatID, "in:g")
		} else {
			showPanel(chatID, "in:m")
		}
		return "done"
	case "k":
		res := sysKey(arg)
		if inOK(res) {
			macroRecAdd("key " + arg)
		}
		return res
	case "t":
		askText(chatID, "Send the text to type into the active window on the PC.", "", func(c int64, t string) {
			res := sysType(t)
			if inOK(res) {
				macroRecAdd("type " + macroEscape.Replace(t))
				inLast = fmt.Sprintf("✅ Typed %d characters.", len([]rune(t)))
			} else {
				inLast = "❌ " + res
			}
			showPanel(c, "in")
		})
	case "c":
		askText(chatID, "Send the key combination to press on the PC.\n\n"+
			"<b>Format</b>\n"+
			"• Join keys with <code>+</code>; spaces are fine: <code>win+1</code> and <code>win + 1</code> work the same.\n"+
			"• Modifiers: <code>ctrl</code> (or <code>control</code>), <code>alt</code>, <code>shift</code>, <code>win</code>.\n"+
			"• Keys: letters, digits, <code>f1</code>–<code>f24</code>, <code>enter</code>, <code>esc</code>, <code>tab</code>, <code>space</code>, <code>delete</code>, <code>home</code>, <code>end</code>, arrows <code>left</code> <code>up</code> <code>right</code> <code>down</code>, <code>printscreen</code>.\n\n"+
			"<b>Examples</b>\n"+
			"• <code>ctrl+shift+esc</code> (Task Manager)\n"+
			"• <code>win+e</code> (Explorer)\n"+
			"• <code>alt+tab</code>\n"+
			"• <code>ctrl+alt+t</code>", "", func(c int64, t string) {
			t = strings.ReplaceAll(strings.ToLower(t), " ", "")
			if _, err := inParseCombo(t); err != nil {
				askRetry(c, "❌ "+esc(err.Error())+". Check the spelling and send it again.")
				return
			}
			res := sysKey(t)
			if inOK(res) {
				macroRecAdd("key " + t)
				inLast = "✅ Pressed " + esc(t) + "."
			} else {
				inLast = "❌ " + esc(res)
			}
			showPanel(c, "in")
		})
	case "rel":
		res := sysReleaseKeys()
		if inPadRelease() {
			macroRecAdd("up")
		}
		return res
	case "p":
		return inMove(arg)
	case "b":
		cmd, name := map[string]string{"l": "click", "r": "rclick", "d": "dclick", "m": "mclick"}[arg], map[string]string{"l": "left", "r": "right", "d": "double", "m": "middle"}[arg]
		if cmd == "" {
			return ""
		}
		res := sysMouse(cmd)
		if inOK(res) {
			macroRecAdd("click " + name)
		}
		return res
	case "w":
		n, err := strconv.Atoi(arg)
		if err != nil {
			return ""
		}
		res := sysMouse("scroll " + arg)
		if inOK(res) {
			macroRecAdd(fmt.Sprintf("scroll %d", n))
		}
		return res
	case "z":
		if len(arg) == 1 && inStepPcts[arg[0]] > 0 {
			inPad.mu.Lock()
			inPad.step = arg[0]
			inPad.mu.Unlock()
			showPanel(chatID, "in:m")
		}
	case "h":
		return inHold(chatID, arg == "1")
	case "g":
		return inGrid(chatID, arg)
	case "cam":
		return inCamera(chatID)
	}
	return ""
}

func inMove(dir string) string {
	vx, vy, w, vh := inArea()
	var res string
	var pct float64
	d := inDirs[dir]
	if dir == "c" {
		x, y := vx+w/2, vy+vh/2
		res = sysMouse(fmt.Sprintf("to %d %d", x, y))
		if inOK(res) {
			inRecordTo(x, y)
		}
		return res
	}
	if d == [2]int{} {
		return ""
	}
	inPad.mu.Lock()
	mult := inPad.acc.next(dir, time.Now())
	pct = inStepPct(inStepPcts[inStep()], mult)
	inPad.mu.Unlock()
	px := inPx(pct, w)
	res = sysMouse(fmt.Sprintf("move %d %d", d[0]*px, d[1]*px))
	if !inOK(res) {
		return res
	}
	_, _, vw, _ := scrArea(0)
	inRecordMove(d[0], d[1], inRecPct(pct, w, vw))
	if mult > 1 {
		return fmt.Sprintf("%g%% ≈ %d px (×%g)", pct, px, mult)
	}
	return fmt.Sprintf("%g%% ≈ %d px", pct, px)
}

func inHold(chatID int64, on bool) string {
	if !on {
		if inPadRelease() {
			macroRecAdd("up")
			showPanel(chatID, "in:m")
			return "released"
		}
		return "button is not held"
	}
	inPad.mu.Lock()
	if inPad.held {
		inPad.mu.Unlock()
		return "already held"
	}
	res := sysMouse("ldown")
	if inOK(res) {
		inPad.held = true
		inPad.gen++
		gen := inPad.gen
		inPad.timer = time.AfterFunc(inHoldMax, func() {
			if inPadReleaseGen(gen) {
				macroRecAdd("up")
				handMu.Lock()
				if panelScreen == "in:m" {
					showPanel(panelChat, "in:m")
				}
				handMu.Unlock()
			}
		})
	}
	inPad.mu.Unlock()
	if inOK(res) {
		macroRecAdd("down")
		showPanel(chatID, "in:m")
		return fmt.Sprintf("held (will release in %d s)", int(inHoldMax.Seconds()))
	}
	return res
}

func inGrid(chatID int64, arg string) string {
	if arg == "r" {
		inPad.mu.Lock()
		inPad.gLvl = 0
		inPad.mu.Unlock()
		showPanel(chatID, "in:g")
		return "restarted"
	}
	n, err := strconv.Atoi(arg)
	if err != nil || n < 0 || n > 8 {
		return ""
	}
	vx, vy, vw, vh := inArea()
	inPad.mu.Lock()
	reg := inRect{float64(vx), float64(vy), float64(vw), float64(vh)}
	if inPad.gLvl == 1 {
		reg = inPad.gReg
	}
	cell := reg.cell(n)
	x, y := cell.centre()
	res := sysMouse(fmt.Sprintf("to %d %d", x, y))
	if inOK(res) {
		if inPad.gLvl == 0 {
			inPad.gLvl, inPad.gReg = 1, cell
		} else {
			inPad.gLvl = 0
		}
	}
	inPad.mu.Unlock()
	if !inOK(res) {
		return res
	}
	inRecordTo(x, y)
	showPanel(chatID, "in:g")
	return fmt.Sprintf("cursor: %d, %d", x, y)
}

func inLiveRunning(chatID int64) bool {
	lvMu.Lock()
	defer lvMu.Unlock()
	return lvCur != nil && lvCur.chat == chatID && !lvCur.stopped
}

func inCamera(chatID int64) string {
	if inLiveRunning(chatID) {
		return "see \"Live screen\" — it will update"
	}
	safeGo(func() {
		if err := inSendCrop(chatID); err != nil {
			post(chatID, "snapshot failed: "+esc(err.Error()), "")
		}
	})
	return "snapshot…"
}

func inSendCrop(chatID int64) error {
	vx, vy, vw, vh := scrArea(0)
	cx, cy := vx+vw/2, vy+vh/2
	if x, y, ok := scrCursorPos(); ok {
		cx, cy = x, y
	}
	r := inCropRect(cx-vx, cy-vy, vw, vh, inCropW, inCropH)
	img, err := scrGrabArea(vx+r.Min.X, vy+r.Min.Y, r.Dx(), r.Dy(), r.Dx(), r.Dy(), true)
	if err != nil {
		return err
	}
	px, py := cx-vx-r.Min.X, cy-vy-r.Min.Y
	for d := -9; d <= 9; d++ {
		if d > -3 && d < 3 {
			continue
		}
		for _, p := range [][2]int{{px + d, py}, {px, py + d}} {
			if image.Pt(p[0], p[1]).In(img.Bounds()) {
				img.Pix[img.PixOffset(p[0], p[1])], img.Pix[img.PixOffset(p[0], p[1])+1], img.Pix[img.PixOffset(p[0], p[1])+2] = 255, 0, 0
			}
		}
	}
	p := shotPath(fmt.Sprintf("crop-%d.jpg", time.Now().UnixNano()))
	if err = scrSave(img, p); err == nil {
		sendFile("sendPhoto", "photo", chatID, p, "")
	}
	os.Remove(p)
	return err
}

func mcScreen(arg string) (string, kbRows) {
	f := strings.Split(arg, ":")
	s := macroLoad()
	if len(f) == 4 && f[1] == "c" {
		if i, err := strconv.Atoi(f[2]); err == nil && i >= 0 && i < len(s.Items) && f[3] == dmHash(s.Items[i].Name) {
			return mcCard(s.Items[i], i, arg)
		}
	}
	page := 0
	if len(f) == 3 && f[1] == "p" {
		page, _ = strconv.Atoi(f[2])
	}
	pages := max(1, (len(s.Items)+macroPerPg-1)/macroPerPg)
	page = max(0, min(page, pages-1))
	text := "🎬 <b>Macros</b>\n\n<b>What it is:</b> saved sequences of key presses, clicks and pauses. One tap instead of ten.\n\n" +
		"<b>How:</b>\n• Choose a macro to open its card with a run button.\n• \"➕ New\" lets you write one as text.\n• \"⏺ Record\" remembers the buttons you press in \"⌨️ Input\" and \"🖱 Mouse\", with pauses."
	var rows kbRows
	if name := macroRunning(); name != "" {
		text += "\n\n▶ Running now: <b>" + esc(name) + "</b>"
		rows = append(rows, []map[string]string{btnStyle("⏹ Stop", "mc:x", "danger")})
	}
	if len(s.Items) == 0 {
		text += "\n\n<i>Empty so far.</i>"
	}
	for i := page * macroPerPg; i < min(len(s.Items), (page+1)*macroPerPg); i++ {
		rows = append(rows, []map[string]string{btn("▶ "+trunc(s.Items[i].Name, 40), "p:in:mc:c:"+mcRef(s.Items[i], i))})
	}
	if pages > 1 {
		rows = append(rows, []map[string]string{
			btn("◀", "p:in:mc:p:"+strconv.Itoa(max(0, page-1))), btn(fmt.Sprintf("%d/%d", page+1, pages), "p:in:mc:p:"+strconv.Itoa(page)), btn("▶", "p:in:mc:p:"+strconv.Itoa(min(pages-1, page+1)))})
	}
	if on, n, _ := macroRecState(); on {
		text += fmt.Sprintf("\n\n⏺ <b>Recording</b> (steps: %d). Press buttons in \"⌨️ Input\" and \"🖱 Mouse\", then \"Save\".", n)
		rows = append(rows, []map[string]string{btnStyle("⏹ Save", "mc:save", "danger"), btn("✖ Cancel", "mc:cancel")},
			[]map[string]string{btn("⌨️ To input", "p:in")})
	} else {
		rows = append(rows, []map[string]string{btn("➕ New", "mc:n"), btn("⏺ Record", "mc:rec")})
	}
	return text, append(rows, nav("in:mc"))
}

func mcRef(m macroDef, i int) string { return strconv.Itoa(i) + ":" + dmHash(m.Name) }

func mcCard(m macroDef, i int, screen string) (string, kbRows) {
	info := ""
	if steps, err := macroParse(m.Body); err != nil {
		info = "\n❌ " + esc(err.Error())
	} else {
		info = fmt.Sprintf("\nSteps: %d, planned run time %.1f s", len(steps), macroCost(steps).Seconds())
	}
	text := "🎬 <b>" + esc(m.Name) + "</b>" + info + "\n<pre>" + esc(trunc(m.Body, 1500)) + "</pre>\n<i>▶️ runs everything on the PC.</i>\n<i>⏹ Stop interrupts between steps.</i>"
	idx := mcRef(m, i)
	rows := kbRows{}
	if macroRunning() != "" {
		rows = append(rows, []map[string]string{btnStyle("⏹ Stop", "mc:x", "danger")})
	}
	rows = append(rows,
		[]map[string]string{btn("▶️ Run", "mc:r:"+idx)},
		[]map[string]string{btn("✏️ Edit", "mc:e:"+idx), btnStyle("🗑 Delete", "mc:d:"+idx, "danger")},
		nav("in:"+screen))
	return text, rows
}

func mcAskName(chatID int64, prompt string, allowTaken bool, then func(c int64, name string)) {
	askText(chatID, prompt, "My macro", func(c int64, t string) {
		name := macroCleanName(t)
		if name == "" || (!allowTaken && macroIndex(macroLoad(), name) >= 0) {
			post(c, "The name is empty or already taken — send another.", "")
			mcAskName(c, prompt, allowTaken, then)
			return
		}
		then(c, name)
	})
}

func mcAskBody(chatID int64, prompt, placeholder string, then func(c int64, body string)) {
	askText(chatID, prompt, placeholder, func(c int64, t string) {
		if _, err := macroParse(t); err != nil {
			post(c, "❌ "+esc(err.Error())+"\nSend the corrected text in full.", "")
			mcAskBody(c, prompt, placeholder, then)
			return
		}
		then(c, t)
	})
}

func mcSaved(c int64, name, body string) {
	if err := macroPut(name, body); err != nil {
		post(c, "❌ "+esc(err.Error()), "")
		return
	}
	post(c, "✅ Macro \""+esc(name)+"\" saved.", "")
	showPanel(c, "in:mc")
}

func mcButton(chatID int64, rest string) string {
	verb, arg, _ := strings.Cut(rest, ":")
	s := macroLoad()
	idx := -1
	a, h, _ := strings.Cut(arg, ":")
	if i, err := strconv.Atoi(a); err == nil && i >= 0 && i < len(s.Items) && h == dmHash(s.Items[i].Name) {
		idx = i
	}
	switch verb {
	case "x":
		if macroStop() {
			return "stopping"
		}
		return "nothing is running"
	case "r":
		if idx < 0 {
			return "list changed — open it again"
		}
		m := s.Items[idx]
		safeGo(func() { macroRunDef(chatID, m) })
		return "▶ " + trunc(m.Name, 30)
	case "e":
		if idx < 0 {
			return "list changed — open it again"
		}
		m := s.Items[idx]
		mcAskBody(chatID, "Macro \""+esc(m.Name)+"\" is now:\n<pre>"+esc(trunc(m.Body, 1500))+"</pre>\nSend the new text in full.\n<pre>"+esc(inMacroHelp)+"</pre>",
			trunc(strings.ReplaceAll(m.Body, "\n", " ⏎ "), 60), func(c int64, body string) { mcSaved(c, m.Name, body) })
	case "d":
		if idx < 0 {
			return "list changed — open it again"
		}
		name := s.Items[idx].Name
		askConfirm(chatID, "delete macro \""+name+"\"?", func() {
			cur := macroLoad()
			if j := macroIndex(cur, name); j >= 0 {
				cur.Items = append(cur.Items[:j], cur.Items[j+1:]...)
				statePut("macros", cur)
			}
			showPanel(chatID, "in:mc")
		})
	case "n":
		mcAskName(chatID, "What should the new macro be called?", false, func(c int64, name string) {
			mcAskBody(c, "Macro text \""+esc(name)+"\":\n<pre>"+esc(inMacroHelp)+"</pre>\nExample:\n<pre>"+esc(inMacroExample)+"</pre>", "key ctrl+c",
				func(c int64, body string) { mcSaved(c, name, body) })
		})
	case "rec":
		macroRecStart()
		panelGo(chatID, "in")
		return "recording: press the buttons"
	case "cancel":
		macroRecStop()
		showPanel(chatID, "in:mc")
		return "recording cancelled"
	case "save":
		on, n, body := macroRecState()
		if !on || n == 0 {
			return "nothing recorded"
		}
		if _, err := macroParse(body); err != nil {
			return trunc("the recording is not valid: "+err.Error(), 190)
		}
		mcAskName(chatID, "What should the recorded macro be called ("+strconv.Itoa(n)+" steps)?", false, func(c int64, name string) {
			macroRecStop()
			mcSaved(c, name, body)
		})
	}
	return ""
}

package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type wizTG struct {
	base, token string
	client      *http.Client
}

var errWizNet = errors.New("cannot reach Telegram")

func (t wizTG) call(method string, p url.Values, out any) error {
	resp, err := t.client.PostForm(t.base+t.token+"/"+method, p)
	if err != nil {
		return errWizNet
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return fmt.Errorf("Telegram answered HTTP %d", resp.StatusCode)
	}
	if !r.OK {
		return errors.New(r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

func wizLink(t wizTG, code string, wait time.Duration) (int64, string, error) {
	deadline := time.Now().Add(wait)
	offset := 0
	for time.Now().Before(deadline) {
		var ups []struct {
			UpdateID int `json:"update_id"`
			Message  *struct {
				Text string `json:"text"`
				Chat struct {
					ID int64 `json:"id"`
				} `json:"chat"`
				From *struct {
					ID        int64  `json:"id"`
					FirstName string `json:"first_name"`
					Username  string `json:"username"`
					IsBot     bool   `json:"is_bot"`
				} `json:"from"`
			} `json:"message"`
		}
		poll := min(20, max(1, int(time.Until(deadline).Seconds())))
		err := t.call("getUpdates", url.Values{"offset": {strconv.Itoa(offset)}, "timeout": {strconv.Itoa(poll)}, "allowed_updates": {`["message"]`}}, &ups)
		if errors.Is(err, errWizNet) {
			wizSleep(3 * time.Second)
			continue
		}
		if err != nil {
			return 0, "", err
		}
		for _, u := range ups {
			offset = u.UpdateID + 1
			m := u.Message
			if m == nil || m.From == nil || m.From.IsBot || m.Chat.ID != m.From.ID {
				continue
			}
			f := strings.Fields(m.Text)
			if len(f) == 2 && (f[0] == "/start" || strings.HasPrefix(f[0], "/start@")) && f[1] == code || len(f) == 1 && f[0] == code {
				t.call("getUpdates", url.Values{"offset": {strconv.Itoa(offset)}, "timeout": {"0"}}, nil)
				t.call("sendMessage", url.Values{"chat_id": {strconv.FormatInt(m.From.ID, 10)}, "text": {"✅ Linked. Finish the setup on your PC."}}, nil)
				name := m.From.FirstName
				if m.From.Username != "" {
					name += " @" + m.From.Username
				}
				return m.From.ID, name, nil
			}
		}
	}
	return 0, "", errors.New("the code did not arrive in time")
}

var wizCodeHook, wizLastCode = (func() string)(nil), ""

func wizCode() string {
	if wizCodeHook != nil {
		return wizCodeHook()
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(900000))
	return strconv.FormatInt(n.Int64()+100000, 10)
}

var (
	wizSleep = time.Sleep
)

const (
	wizSteps  = 7
	wizLinkIn = 5 * time.Minute
)

func wizAll(s string, ok func(r rune) bool) bool {
	for _, r := range s {
		if !ok(r) {
			return false
		}
	}
	return s != ""
}

func wizDigit(r rune) bool { return r >= '0' && r <= '9' }

func wizValidToken(s string) bool {
	id, sec, ok := strings.Cut(s, ":")
	return ok && wizAll(id, wizDigit) && len(sec) >= 30 && wizAll(sec, func(r rune) bool {
		return wizDigit(r) || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-'
	})
}

func wizValidID(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && wizAll(s, wizDigit) && n > 0 && n <= 1<<31-1
}

func wizValidHash(s string) bool {
	return len(s) == 32 && wizAll(s, func(r rune) bool { return wizDigit(r) || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F' })
}

func wizBanner() []string {
	return strings.Split(strings.ReplaceAll(`    ____                     ______            __
   / __ \___  ____ ___  ____/_  __/___  ____  / /
  / /_/ / _ \/ __ ¤__ \/ __ \/ / / __ \/ __ \/ / 
 / _, _/  __/ / / / / / /_/ / / / /_/ / /_/ / /  
/_/ |_|\___/_/ /_/ /_/\____/_/  \____/\____/_/   `, "¤", "`"), "\n")
}

var errWizCanceled = errors.New("setup canceled")

func setupWizard(in io.Reader, out io.Writer, base string) (exeConfig, error) {
	c, _, err := setupWizardUI(newCliUI(in, out, cliCaps{}), base)
	return c, err
}

func setupWizardUI(u *cliUI, base string) (exeConfig, [][2]string, error) {
	return setupWizardCfg(u, base, nil)
}

var wizExeNow string

func setupWizardCfg(u *cliUI, base string, cur *exeConfig) (exeConfig, [][2]string, error) {
	u.banner(u.c("dim", "Remote control for your PC, right from Telegram"))
	u.sep()
	u.keys(fmt.Sprintf("Setup takes %d steps", wizSteps), "[Ctrl+C] cancel")
	t := wizTG{base: base, client: &http.Client{Timeout: 40 * time.Second}}
	cancel := func() (exeConfig, [][2]string, error) { return exeConfig{}, nil, errWizCanceled }

	u.step(1, wizSteps, "Connect your Telegram bot")
	u.panel("", "dim",
		"RemoTool needs its own Telegram bot. To create one:",
		"1. Open @BotFather in Telegram and send /newbot.",
		"2. Pick a name; BotFather replies with a token like 123456789:AAH...",
		"~Paste the token below (Ctrl+V or right-click). Each character shows as a dot.")
	keep, label := "", "Bot token"
	if cur != nil && wizValidToken(cur.Token) {
		keep, label = cur.Token, "Bot token (Enter = keep current)"
		t.token = keep
		var me struct {
			Username string `json:"username"`
		}
		if t.call("getMe", nil, &me) == nil && me.Username != "" {
			label = "Bot token (Enter = keep @" + me.Username + ")"
		}
	}
	var botName string
	for {
		tok, ok := u.ask(label, true)
		if !ok {
			return cancel()
		}
		if tok == "" && keep != "" {
			tok = keep
		}
		if !wizValidToken(tok) {
			u.settle(false, "That is not a bot token.")
			u.hint("Copy the whole line from BotFather: digits, a colon, then letters and digits.")
			continue
		}
		t.token = tok
		var me struct {
			Username string `json:"username"`
		}
		stop := u.spin(func() string { return "Checking the token with Telegram" }, true)
		err := t.call("getMe", nil, &me)
		if err == nil {
			t.call("deleteWebhook", nil, nil)
		}
		stop()
		if err != nil {
			if errors.Is(err, errWizNet) {
				u.settle(false, "Cannot reach Telegram. Check your internet connection.")
				if again, ok := u.yn("Try again?", true); !ok || !again {
					return cancel()
				}
				continue
			}
			u.settle(false, "Telegram rejected the token ("+err.Error()+").")
			u.hint("Open @BotFather, send /mybots, pick your bot and copy the API Token.")
			continue
		}
		botName = me.Username
		u.settle(true, fmt.Sprintf("Bot token  %s (%d chars)", strings.Repeat(u.g("*", "•"), 8), len(tok)))
		u.ok("Bot @" + botName + " found")
		break
	}
	c := exeConfig{Token: t.token}
	if cur != nil {
		c = *cur
		if cur.Token != t.token {
			c.Users = nil
		}
		c.Token = t.token
	}
	if cur == nil || cur.Token == "" {
		wizAutoSetMask(&c, 0)
	}

	u.step(2, wizSteps, "Link your Telegram account")
	u.panel("", "dim", "Only linked accounts can control this PC.")
	skipLink := false
	if n := len(c.Users); n > 0 {
		keepUsers, ok := u.yn(fmt.Sprintf("Keep the %d linked account(s)?", n), true)
		if !ok {
			return cancel()
		}
		if skipLink = keepUsers; !keepUsers {
			c.Users = nil
		}
	}
	var names []string
	code := wizCode()
	for first := true; ; first = false {
		if skipLink {
			skipLink = false
		} else {
			if !first {
				u.sep()
			}
			u.p("Open @%s in Telegram and send this message:", botName)
			u.sep()
			u.p("    %s", u.c("bold", u.c("cyan", "/start "+code)))
			u.sep()
			until := time.Now().Add(wizLinkIn)
			stop := u.spin(func() string {
				left := max(time.Until(until), 0)
				return u.c("dim", fmt.Sprintf("Waiting for /start %s, %02d:%02d left", code, int(left.Minutes()), int(left.Seconds())%60))
			}, true)
			id, name, err := wizLink(t, code, wizLinkIn)
			stop()
			if err != nil {
				u.bad(err.Error() + ".")
				switch {
				case strings.Contains(err.Error(), "Conflict"):
					u.hint("Another program (maybe RemoTool already running) uses this bot token. Close it in Task Manager, then try again.")
				case errors.Is(err, errWizNet):
					u.hint("Check your internet connection.")
				}
				if again, ok := u.yn("Try again?", true); !ok {
					return cancel()
				} else if again {
					continue
				}
				if len(c.Users) == 0 {
					return cancel()
				}
				break
			}
			code = wizCode()
			if slices.Contains(c.Users, id) {
				u.warn(name + " is already linked.")
			} else {
				c.Users = append(c.Users, id)
				names = append(names, name)
				u.ok(fmt.Sprintf("Linked: %s (id %d)", name, id))
			}
		}
		more, ok := u.yn("Add another account?", false)
		if !ok || !more {
			break
		}
	}

	u.step(3, wizSteps, "Large file support (optional)")
	large := true
	if c.ApiID != 0 {
		keepLarge, ok := u.yn("Keep large file support?", true)
		if !ok {
			return cancel()
		}
		if large = !keepLarge; large {
			c.ApiID, c.ApiHash = 0, ""
		}
	}
	if large {
		u.panel("", "dim",
			"*What you get",
			u.bu("Receive files up to 2 GB from Telegram (bots normally get 20 MB)."),
			u.bu("Large files go back as one file, not split parts."),
			"*If you skip",
			u.bu("Everything else works the same."),
			u.bu("Files sent from the PC still arrive (large ones are split, with a join script)."),
			u.bu("Files sent to the PC are limited to 20 MB by Telegram."),
			"",
			"~You can enable this later in the bot: Settings > Big files.",
			"",
			"*Get the free credentials (no hosting needed)",
			u.ar("Open https://my.telegram.org and log in with your phone number (the code arrives in the Telegram app)."),
			u.ar("Click \"Create and manage your API apps\"."),
			u.ar("Fill in any App title and Short name, set Platform: Desktop, then click \"Create application\"."),
			u.ar("Copy api_id and api_hash."),
			"",
			"~The bot itself logs in, not your personal account. Keep api_hash private, like the token.")
		if yes, ok := u.yn("Enable large file support?", false); !ok {
			return cancel()
		} else if yes {
			wizLargeFiles(u, &c)
		}
	}

	u.step(4, wizSteps, "Screen stream (optional)")
	stream := true
	if c.StreamKey != "" {
		keep, ok := u.yn("Keep the screen stream settings?", true)
		if !ok {
			return cancel()
		}
		if stream = !keep; stream {
			c.StreamURL, c.StreamKey = "", ""
		}
	}
	if stream {
		u.panel("", "dim",
			"*What you get",
			u.bu("Watch the PC screen live from anywhere, as a live stream in your private Telegram channel."),
			u.bu("Some delay; you control the PC with the bot's buttons."),
			"",
			"*How to get the server URL and key",
			u.ar("Create a private channel (only you in it)."),
			u.ar("In the channel open Live stream > Stream with..."),
			u.ar("Copy the Server URL (rtmps://...) and the Stream key."),
			"",
			"~Needs ffmpeg on the PC. The bot installs it with one tap.",
			"~You can add this later in the bot: /stream.")
		if yes, ok := u.yn("Set up the screen stream now?", false); !ok {
			return cancel()
		} else if yes {
			wizStream(u, &c)
		}
	}

	u.step(5, wizSteps, "Autostart")
	u.panel("", "dim",
		map[bool]string{true: "RemoTool can start with Windows, so the bot answers (and says the PC is on) as soon as the PC is on. All methods are off by default; switch on any of these:",
			false: "RemoTool can start with Windows, so the bot answers (and says the PC is on) as soon as the PC is on. Your current choice is kept; switch any method on or off:"}[cur == nil || cur.Token == ""],
		u.bu("Registry Run key: starts the bot when you sign in"),
		u.bu("Scheduled task: restarts the bot within a minute if it exits"),
		u.bu("Startup folder: a copy of the program in the Startup folder"),
		u.bu("Unlock trigger: starts the bot when you unlock the PC"),
		"",
		"~More methods mean a more reliable start. Only one copy ever runs.",
		"~Change this later in the bot: Settings > Autostart.")
	if !wizAutoPick(u, &c) {
		return cancel()
	}

	u.step(6, wizSteps, "Advanced options (optional)")
	u.panel("", "dim",
		"File name, install folder, PC name, autostart and admin mode.",
		"~Skip it to keep everything as it is.")
	if yes, ok := u.yn("Change advanced options?", false); !ok {
		return cancel()
	} else if yes && !wizAdvanced(u, &c, wizExeNow) {
		return cancel()
	}

	u.step(7, wizSteps, "Finish")
	acc := fmt.Sprint(len(c.Users))
	if len(names) > 0 {
		acc += " (" + strings.Join(names, ", ") + ")"
	}
	rows := [][2]string{{"Bot", "@" + botName}, {"Accounts", acc}}
	if c.ApiID != 0 {
		rows = append(rows, [2]string{"Large files", "on (up to 2 GB)"})
	} else {
		rows = append(rows, [2]string{"Large files", "off (20 MB limit)"})
	}
	if c.StreamKey != "" {
		rows = append(rows, [2]string{"Screen stream", "on"})
	} else {
		rows = append(rows, [2]string{"Screen stream", "off"})
	}
	rows = append(rows, [2]string{"Autostart", wizAutoShort(c)})
	if wizHasAdv(c) {
		rows = append(rows, wizAdvRows(c)...)
	}
	return c, rows, nil
}

var wizAutoNames = [4]string{
	"Registry Run key   starts the bot when you sign in",
	"Scheduled task     restarts the bot within a minute if it exits",
	"Startup folder     a copy of the program in the Startup folder",
	"Unlock trigger     starts the bot when you unlock the PC",
}

func wizAutoMaskOf(c exeConfig) asMask { return cfgAutoMask(&c) }

func wizAutoSetMask(c *exeConfig, m asMask) {
	m = asNormalize(m)
	c.AutoM, c.AutoLvl, c.NoAuto = int(m)+1, 0, m == 0
}

func wizAutoShort(c exeConfig) string {
	m := wizAutoMaskOf(c)
	var on []string
	for i, n := range []string{"Run key", "task", "Startup folder", "unlock"} {
		if m&asMethods[i].bit != 0 {
			on = append(on, n)
		}
	}
	if len(on) == 0 {
		return "off"
	}
	return strings.Join(on, ", ")
}

func wizAutoPick(u *cliUI, c *exeConfig) bool {
	m := wizAutoMaskOf(*c)
	for {
		opts := make([]string, 0, 5)
		for i, n := range wizAutoNames {
			mark := u.g("[ ]", "☐")
			if m&asMethods[i].bit != 0 {
				mark = u.g("[x]", "☑")
			}
			opts = append(opts, mark+" "+n)
		}
		opts = append(opts, "Done")
		i, ok := u.choose("Autostart methods (pick one to switch it on or off)", opts, len(opts)-1)
		if !ok {
			return false
		}
		if i == len(opts)-1 {
			wizAutoSetMask(c, m)
			return true
		}
		bit := asMethods[i].bit
		if m&bit != 0 {
			m &^= bit
			if bit == asTask {
				m &^= asUnlock
			}
		} else {
			m |= bit
			if bit == asUnlock {
				m |= asTask
			}
		}
	}
}

const wizDefName = "RemoTool.exe"

func wizValidExe(s string) bool {
	return len(s) > len(".exe") && len(s) <= 64 && strings.EqualFold(filepath.Ext(s), ".exe") && safeFileName(s) == s
}

func wizValidInstance(s string) bool {
	return len(s) <= 24 && wizAll(s, func(r rune) bool {
		return wizDigit(r) || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-'
	})
}

func wizHasAdv(c exeConfig) bool {
	return c.Name != "" || c.Install || c.PCName != "" || c.Instance != "" || c.Admin
}

func wizOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func wizOnOff(b bool) string { return map[bool]string{true: "on", false: "off"}[b] }

func wizAdvRows(c exeConfig) [][2]string {
	name := filepath.Base(cfgOutPath(wizOr(wizExeNow, wizDefName), c, cfgPrograms()))
	loc := "next to this file"
	if c.Install {
		loc = `%LOCALAPPDATA%\Programs\` + strings.TrimSuffix(name, filepath.Ext(name)) + `\`
	}
	return [][2]string{{"File name", name}, {"Location", loc}, {"PC name", wizOr(c.PCName, hostname()+" (hostname)")},
		{"Admin mode", wizOnOff(c.Admin)}}
}

func wizAdvanced(u *cliUI, c *exeConfig, exeNow string) bool {
	line := func(k, v string) string { return fmt.Sprintf("%-22s %s", k, v) }
	text := func(label string, valid func(string) bool, bad string, cur *string) bool {
		for {
			s, ok := u.ask(label+" (Enter = keep, - = clear)", false)
			switch {
			case !ok:
				return false
			case s == "-":
				*cur = ""
			case s != "" && !valid(s):
				u.settle(false, bad)
				continue
			case s != "":
				*cur = s
			}
			return true
		}
	}
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	exe := wizOr(exeNow, wizDefName)
	for {
		r := wizAdvRows(*c)
		loc := "keep it here"
		if c.Install {
			loc = "install for me"
		}
		opts := []string{line("File name", r[0][1]), line("Save location", loc), line("Name in the bot", r[2][1]),
			line("Autostart", wizAutoShort(*c)),
			line("Run as administrator", wizOnOff(c.Admin)),
			"Reset to defaults", "Done"}
		n, ok := u.choose("Change option", opts, len(opts)-1)
		if !ok {
			return false
		}
		in := true
		switch n {
		case 0:
			u.sep()
			u.hint("Name of the configured file you will run. This setup file stays as it is.")
			notSelf := func(s string) bool { return wizValidExe(s) && !strings.EqualFold(s, filepath.Base(exe)) }
			if in = text("File name", notSelf, "Use a plain name ending in .exe, for example MyPC.exe, other than the name of this setup file.", &c.Name); strings.EqualFold(c.Name, cfgBotName) {
				c.Name = ""
			}
		case 1:
			here, inst := *c, *c
			here.Install, inst.Install = false, true
			u.sep()
			u.hint("Install copies RemoTool to your Programs folder; autostart uses that copy and the downloaded file can be deleted.")
			var i int
			i, in = u.choose("Save location", []string{
				fmt.Sprintf("%-16s%s", "Keep it here", cfgOutPath(exe, here, cfgPrograms())),
				fmt.Sprintf("%-16s%s", "Install for me", cfgOutPath(exe, inst, cfgPrograms()))}, b2i(c.Install))
			c.Install = i == 1
		case 2:
			u.sep()
			u.hint("How this PC is listed in My PCs in the bot. Type - to use the Windows computer name.")
			in = text("Name in the bot", func(s string) bool { return utf8.RuneCountInString(s) <= 40 && !strings.ContainsAny(s, "<>&\x00\r\n") }, "Up to 40 characters, no < > &.", &c.PCName)
		case 3:
			in = wizAutoPick(u, c)
		case 4:
			u.sep()
			u.hint("Lets the bot control admin windows and install updates; Windows asks once (UAC) on first start.")
			var i int
			i, in = u.choose("Run as administrator", []string{"Off", "On"}, b2i(c.Admin))
			c.Admin = i == 1
		case 5:
			u.sep()
			yes, ok := u.yn("Reset the advanced options to defaults (autostart methods stay as they are)?", false)
			if in = ok; ok && yes {
				*c = exeConfig{Token: c.Token, Users: c.Users, Instance: c.Instance, ApiID: c.ApiID, ApiHash: c.ApiHash, StreamURL: c.StreamURL, StreamKey: c.StreamKey, NoAuto: c.NoAuto, AutoLvl: c.AutoLvl, AutoM: c.AutoM}
				u.ok("Advanced options reset to defaults. Autostart methods kept.")
			}
		default:
			return true
		}
		if !in {
			return false
		}
	}
}

func wizStream(u *cliUI, c *exeConfig) {
	u.hint("Press Enter on an empty line to skip.")
	for {
		s, ok := u.ask("Server URL", false)
		if !ok || s == "" {
			u.hint("Skipped: add it later in the bot with /stream.")
			return
		}
		if !stValidURL(s) {
			u.settle(false, "The server URL starts with rtmps:// or rtmp://. Copy it from the channel's live stream screen.")
			continue
		}
		c.StreamURL = s
		u.settle(true, "Server URL  "+s)
		break
	}
	for {
		s, ok := u.ask("Stream key", true)
		if !ok || s == "" {
			c.StreamURL = ""
			u.hint("Skipped: add it later in the bot with /stream.")
			return
		}
		if !stValidKey(s) {
			u.settle(false, "That does not look like a stream key. Copy it again from the same screen.")
			continue
		}
		c.StreamKey = s
		u.settle(true, fmt.Sprintf("Stream key  %s (%d chars)", strings.Repeat(u.g("*", "•"), 8), len(s)))
		u.ok("Screen stream configured")
		return
	}
}

func wizLargeFiles(u *cliUI, c *exeConfig) {
	u.hint("Press Enter on an empty line to skip.")
	for {
		s, ok := u.ask("api_id", false)
		if !ok || s == "" {
			u.hint("Skipped: large files stay at 20 MB.")
			return
		}
		if !wizValidID(s) {
			u.settle(false, "api_id is a number, for example 1234567.")
			continue
		}
		c.ApiID, _ = strconv.Atoi(s)
		u.settle(true, "api_id  "+s)
		break
	}
	for {
		s, ok := u.ask("api_hash", true)
		if !ok || s == "" {
			c.ApiID = 0
			u.hint("Skipped: large files stay at 20 MB.")
			return
		}
		if !wizValidHash(s) {
			u.settle(false, "api_hash is 32 characters, 0-9 and a-f. Copy it from the same page.")
			continue
		}
		c.ApiHash = strings.ToLower(s)
		u.settle(true, fmt.Sprintf("api_hash  %s (%d chars)", strings.Repeat(u.g("*", "•"), 8), len(s)))
		u.ok("Large file support configured")
		return
	}
}

func samePath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

func wizOverwriteOK(u *cliUI, dst, exeNow string) (overwrite, answered bool) {
	if !fileExists(dst) || cfgFromPath(dst) != nil {
		return true, true
	}
	return u.yn("Overwrite "+filepath.Base(dst)+"? It is not RemoTool.", false)
}

func runSetup() bool {
	in, out, done := setupConsole()
	defer done()
	u := newCliUI(in, out, cliDetect(out))
	defer u.guard()()
	exeNow, _ := os.Executable()
	wizExeNow = exeNow
	seed := cfgOpt()
	c, rows, err := setupWizardCfg(u, apiBase, &seed)
	if errors.Is(err, errWizCanceled) {
		return false
	}
	if err != nil {
		u.sep()
		u.bad("Setup did not finish: " + err.Error() + ".")
		u.closeIn(15 * time.Second)
		return false
	}
	dst := cfgOutPath(exeNow, c, cfgPrograms())
	over, answered := wizOverwriteOK(u, dst, exeNow)
	if !answered {
		return false
	}
	if !over {
		dst = wizFreeName(&c, exeNow)
		u.hint("Saving as " + filepath.Base(dst) + " instead.")
		for i, r := range rows {
			for _, nr := range wizAdvRows(c) {
				if r[0] == nr[0] && (nr[0] == "File name" || nr[0] == "Location") {
					rows[i] = nr
				}
			}
		}
	}
	users, cfgEmbedded = c.Users, true
	setToken(c.Token)
	apiID, apiHash = c.ApiID, c.ApiHash
	streamURL, streamKey = c.StreamURL, c.StreamKey
	applyConfig()
	secret := "bot token"
	parts := []string{"bot token"}
	if c.ApiHash != "" {
		parts = append(parts, "api_hash")
	}
	if c.StreamKey != "" {
		parts = append(parts, "stream key")
	}
	secret = parts[0]
	if n := len(parts); n > 1 {
		secret = strings.Join(parts[:n-1], ", ") + " and " + parts[n-1]
	}
	where := "RemoTool.exe"
	stop := u.spin(func() string { return "Saving the settings inside the exe" }, true)
	err = cfgWriteTo(c, exeNow, dst)
	stop()
	var note string
	if err == nil {
		if c.NoAuto && seed.Token != "" {
			asApply(0)
		}
		where = dst
		note = "Run " + filepath.Base(dst) + " to start the bot. Copy it to another PC and it works with the same bot. " + filepath.Base(exeNow) + " was not changed."
		u.ok("Settings saved inside " + dst)
	} else {
		where = filepath.Join(dataDir(), ".env")
		os.MkdirAll(dataDir(), 0o700)
		ids := make([]string, len(c.Users))
		for i, id := range c.Users {
			ids[i] = strconv.FormatInt(id, 10)
		}
		kv := [][2]string{{"BOT_TOKEN", c.Token}, {"OWNER_ID", strings.Join(ids, ",")}}
		if c.ApiID != 0 {
			kv = append(kv, [2]string{"API_ID", strconv.Itoa(c.ApiID)}, [2]string{"API_HASH", c.ApiHash})
		}
		if c.StreamURL != "" {
			kv = append(kv, [2]string{"STREAM_URL", c.StreamURL}, [2]string{"STREAM_KEY", c.StreamKey})
		}
		old, _ := os.ReadFile(where)
		if werr := os.WriteFile(where, []byte(envLines(string(old), kv)), 0o600); werr != nil {
			u.bad("Could not save the settings: " + err.Error() + "; " + werr.Error() + ".")
			u.closeIn(15 * time.Second)
			return false
		}
		for i, r := range rows {
			if r[0] == "Autostart" {
				rows = rows[:i]
				break
			}
		}
		u.warn("Could not change the exe (" + err.Error() + "). Settings saved to " + where + " instead. Advanced options and autostart were not saved: turn autostart on in the bot (Settings).")
	}
	rows = append(rows, [2]string{"Config saved to", where})
	if err == nil {
		rows = append(rows, [2]string{"Run this file", dst})
	}
	u.card("Setup complete", "green", rows)
	if note != "" {
		u.hint(note)
	}
	u.next(secret, where, err == nil)
	return true
}

func wizFreeName(c *exeConfig, exeNow string) string {
	name := cfgDefName(*c)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		c.Name = base + "-" + strconv.Itoa(i) + ext
		if dst := cfgOutPath(exeNow, *c, cfgPrograms()); !fileExists(dst) {
			return dst
		}
	}
}

func (u *cliUI) next(secret, where string, made bool) {
	u.sep()
	u.p("%s", u.c("bold", "Next steps"))
	if made {
		u.mark("cyan", u.g(">", "→"), "", "Start the configured file: the bot runs in the background, without a window.")
	} else {
		u.mark("cyan", u.g(">", "→"), "", "Start "+filepath.Base(wizExeNow)+" again: it reads the saved settings and runs in the background.")
	}
	u.p("%s", u.c("cyan", u.g(">", "→"))+" Then send /menu to your bot in Telegram.")
	u.mark("cyan", u.g(">", "→"), "", "To change settings later, use /menu "+u.g(">", "→")+" Settings in the bot.")
	w := u.g("[!]", "⚠") + " "
	u.panel("", "yellow",
		"^"+w+where+" now contains your "+secret+". Do not share it.",
		"^"+w+"If it leaks, send /revoke to @BotFather and set up a fresh RemoTool.exe with the new token.")
	u.hint("Updates and help: " + authorURL)
	u.closeIn(15 * time.Second)
}

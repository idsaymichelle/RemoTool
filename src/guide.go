package main

import (
	"strconv"
	"strings"
)

type guideTopic struct {
	ID, Label, Open string
	Pages           []string
}

const guideIntro = "📖 <b>Help</b>\n\n<b>RemoTool</b> is a Telegram bot that controls your Windows PC. " +
	"You send it a message from your phone and it acts on the computer: it shows the screen and system load, runs commands, " +
	"sends and receives files, and warns you about problems. It works only with your account and ignores messages from anyone else.\n\n" +
	"Choose a topic 👇"

func menuGridText() string {
	var b strings.Builder
	for _, r := range homeMenu {
		var l []string
		for _, it := range r {
			l = append(l, esc(it.Label))
		}
		b.WriteString(strings.Join(l, "   ") + "\n")
	}
	b.WriteString("\n<b>☰ More</b>\n")
	for _, sec := range moreMenu {
		var l []string
		for _, it := range sec.Items {
			l = append(l, esc(it.Label))
		}
		b.WriteString(strings.Join(l, "   ") + "\n")
	}
	return b.String()
}

var guideTopics = []guideTopic{
	{"start", "Start", "", []string{"<b>🚀 Getting started</b>\n\n" +
		"<b>You need</b>\n• A Windows 10 or 11 PC running <code>RemoTool.exe</code>\n• Telegram on your phone\n\n" +
		"<b>How to use it</b>\n" +
		"1. Send <code>/start</code> or tap \"🏠 Menu\". A menu with buttons appears.\n" +
		"2. Tap a section. Everything changes in one message, so the chat stays tidy.\n" +
		"3. \"◀ Back\" goes one step back.\n• \"🔄\" refreshes the screen.\n• \"🏠 Menu\" returns home.\n" +
		"4. To run a command, tap \"💻 Command\" and choose cmd or PowerShell. A plain message never runs by itself: the bot asks which shell to use.\n\n" +
		"<b>Examples</b>\n• \"📸 Screenshot\" shows the screen now\n• \"📊 Status\" shows processor and memory load\n• <code>ipconfig</code> runs on the PC\n\n" +
		"<b>Good to know</b>\nIf the PC is off, asleep or offline, the bot cannot answer. Turn on 🛠 Settings → 🚀 Autostart: then RemoTool starts with Windows and tells you the PC is on."}},
	{"menu", "Menu", "p:home", []string{"<b>🏠 Main menu</b>\n\n" +
		"The top line shows the PC name and its load. The buttons, most used first:\n\n" + menuGridText() + "\n" +
		"<b>🖥 My PCs</b>\nChooses the PC that every other section controls.\n\n" +
		"<b>🤖 Automation</b>\nOne list of everything the PC does by itself. See the topic \"Automation\".\n\n" +
		"<b>☰ More</b>\nThe other sections, including Help (the list above).\n\n" +
		"<b>Buttons under the input field</b>\n• 🏠 Menu, 💻 Command and, with several PCs, 🖥 My PCs\n• Always available\n• Turn them off in Settings → Options\n\n" +
		"<b>Good to know</b>\nIf a button is out of date, tap \"🏠 Menu\" or send <code>/menu</code>."}},
	{"screen", "Screenshot", "a:screen", []string{"<b>📸 Screenshot and screen</b>\n\n" +
		"<b>Screenshot</b>\n• \"📸 Screenshot\" or <code>/screen</code> sends the whole screen. With several monitors, the bot asks which one.\n" +
		"• One window: \"🪟 Windows\" → the window → \"📸 Screenshot\".\n• Or <code>/screen 3</code> (the number comes from <code>/win list</code>).\n\n" +
		"<b>📊 Status</b>\nShows CPU, memory, disks, network, battery, idle time and uptime. Below it: \"📈 Charts\", \"🔥 Top CPU\", \"🩺 Health\".\n\n" +
		"<b>Examples</b>\n• Is a download running? Screenshot the downloader.\n• PC is slow? Open Status, then \"🔥 Top CPU\".\n• <code>/graph cpu</code> shows a CPU graph.\n\n" +
		"<b>📺 Live screen</b>\nThree ways to watch:\n• \"🖼 Live picture\": one picture in the chat, replaced every 3, 5 or 10 seconds, even when nothing changed. There is no grid and no clicks on it. It stops by itself after a few minutes without taps.\n• \"📹 Record\": a video of the screen for the length you choose. Switch the PC sound and the microphone on or off.\n• \"📡 Channel\": live video in your Telegram channel (see \"Screen stream\").\n\n" +
		"<b>Good to know</b>\n• A window run as administrator can only be captured as a screenshot (needs \"🛡 Admin\").\n• <code>/rec</code> and <code>/cam</code> work when ffmpeg is installed on the PC."}},
	{"cmd", "Commands", "p:term", []string{"<b>💻 Commands: cmd and PowerShell</b>\n\n" +
		"<b>How</b>\n1. Tap \"💻 Command\", choose cmd or PowerShell, and send the code.\n" +
		"2. Or send a message. The bot asks which shell should run it.\n" +
		"3. The output arrives in one message. Buttons: \"⏹ Stop\", \"🔁 Run again\", \"📄 As file\".\n\n" +
		"<b>Examples</b>\n• <code>dir C:\\</code>\n• <code>Get-Process | Select -First 5</code> (PowerShell)\n• <code>/py print(2**10)</code> runs Python, if it is installed. It is not in the menu.\n\n" +
		"<b>Tips</b>\n• Edit a message with code and it runs again.\n• <code>cd folder</code>, then \"📁 Change the folder\", changes the working folder.\n" +
		"• Send a .ps1 or .bat file and a \"▶ Run\" button appears.\n• One run lasts 30 minutes at most (set in Options).\n" +
		"• Commands run with your own rights. Be careful with <code>del</code> and <code>format</code>.\n\n" +
		"<b>🖥 Terminal sessions</b> (\"💻 Command\" → \"🖥 Sessions\")\n• \"➕ cmd\" or \"➕ PowerShell\" opens a persistent window. Folder and variables are kept.\n" +
		"• While a terminal is attached, every message goes to it. \"🔌 Detach\" goes back to ordinary commands.\n" +
		"• \"📜 History\" repeats a command.\n• \"⛔ Interrupt\" stops a hung command.\n• \"↩ Reopen\" restores an old session.\n" +
		"• An unused terminal closes after 2 hours (Options → \"Close idle terminal\")."}},
	{"files", "Files", "p:files", []string{
		"<b>📁 Files (1/2)</b>\n\n" +
			"<b>Browse</b>\n• \"📁 Files\" is a file browser, 8 items per page.\n• Tap a folder to open it. \"📁 Up\" goes back.\n• A file opens a card: \"📥 Download\", \"📦 Zip\", \"👁 Open\" on the PC, \"▶ Run\" (scripts), \"🗑 Recycle\" (to the Recycle Bin).\n• A text file card shows its first lines.\n\n" +
			"<b>📊 Usage</b> (\"What uses disk space\")\nLists the largest folders and files in the open folder. Tap a folder to look deeper.\n\n" +
			"<b>Get a folder</b>\nOpen it and tap \"📥 Download\". It arrives as one zip, in parts if big.\n\n" +
			"<b>💽 Drives</b>\nUSB sticks and memory cards appear here like any disk.\n\n" +
			"<b>Send to the PC</b>\nSend the bot a file. It asks where to save it: the open folder, Desktop, Downloads, Documents or another folder. Or choose \"▶ Run once\" (programs, scripts) or \"👁 Open once\" (other files) to use it without keeping it.\n• Files sent together get one question.\n• Existing files are never overwritten.\n• Split parts are joined automatically.\n• A file's checksum: <code>/hash path</code>.\n\n" +
			"<b>Commands</b>\n<code>/ls</code> <code>/cd</code> <code>/get</code> <code>/find</code> <code>/zip</code> <code>/cat</code> <code>/du</code>",
		"<b>📁 Files (2/2): big files</b>\n\n" +
			"<b>Big files</b>\n• By default a bot can download files up to <b>20 MB</b>.\n• Open 🛠 Settings → \"📦 Big files\" to enable more. The keys are free at my.telegram.org.\n• Then files up to <b>2 GB</b> travel both ways in one piece, with progress.\n\n" +
			"<b>Dropped connection</b>\nA partly sent file is kept. Send it again and the bot resumes where it stopped.\n\n" +
			"<b>Without big files</b>\n• To the PC: send parts of up to 20 MB. The bot joins them.\n• From the PC: files over 49 MB arrive in parts plus <code>join.bat</code>.\n• Parts named <code>name.001</code>, <code>name.002</code> are joined automatically or with <code>/join name</code>.\n\n" +
			"<b>Tip</b>\nBefore freeing space, check \"📊 Usage\". One folder often takes most of it."}},
	{"win", "Windows", "p:win", []string{
		"<b>🪟 Windows</b>\n\n" +
			"<b>What it does</b>\nLists open windows. Tap one to open its card.\n\n" +
			"<b>Card buttons</b>\n• \"🎯 Focus\" brings it to the front\n• \"📸 Screenshot\" captures it\n• \"➖ Minimize\", \"⬜ Maximize\", \"↩️ Restore\"\n• \"✖ Close\" closes it at once, without asking. The program itself may ask about unsaved work.\n• \"◧ Left\" and \"◨ Right\" snap it to half of the screen\n• \"→ Screen 1…\" moves it to another monitor\n\n" +
			"<b>At the top</b>\n• \"🔀 Alt+Tab\"\n• \"🖥 Desktop\" (Win+D)\n\n" +
			"<b>Example</b>\n\"Windows\" → \"Notepad\" → \"🎯 Focus\", then \"⌨️ Input\" → \"✏️ Text\" → \"hello\".\n\n" +
			"<b>Good to know</b>\nWindows with a lock 🔒 run as administrator (Task Manager). Windows blocks control without those rights. Use Settings → \"🛡 Admin\".\n\n" +
			"<b>Commands</b>\n• <code>/win list</code>\n• <code>/win shot 3</code>",
		"<b>⌨️ Input</b>\n\n" +
			"<b>Typing</b>\n• \"✏️ Text\" types into the active window.\n• \"⌨️ Hotkey\" sends a combination, for example <code>ctrl+shift+esc</code>.\n• Presets: Alt+Tab, Win+D, Alt+F4, Enter, Esc, Ctrl+C, Ctrl+V, Ctrl+Z, Ctrl+S, arrow keys.\n• \"🌐 Layout\" switches the input language (Win+Space).\n\n" +
			"<b>Virtual desktops</b>\n• \"◀ Desktop\" and \"Desktop ▶\" switch to the next desktop.\n• \"➕ Desktop\" creates one.\n• \"✖ Desktop\" closes the current one.\n• Win+Tab opens the overview.\n\n" +
			"<b>Other</b>\n• \"🖱 Mouse\": see \"Mouse, macros\".\n• \"🧹 Release\" frees a stuck key.\n\n" +
			"<b>Commands</b>\n• <code>/type text</code>\n• <code>/key win+d</code>\n• <code>/mouse</code>"}},
	{"media", "Media", "p:media", []string{"<b>🎵 Media and player</b>\n\n" +
		"<b>What it does</b>\nControls music, video and volume on the PC, like the media keys of a keyboard.\n\n" +
		"<b>Buttons</b>\n• ⏮ previous, ⏯ pause or play, ⏭ next\n• 🔉 and 🔊 change the volume by 10\n• 🔇 mutes\n• \"✏️ Exact\" asks for a number from 0 to 100\n\n" +
		"<b>Commands</b>\n• <code>/vol 40</code> sets the volume\n• <code>/vol mute</code> mutes\n\n" +
		"<b>Good to know</b>\n• The buttons act on the player that receives the media keys (a browser, Spotify).\n• If \"⏭\" does nothing, that player has no next track. A single YouTube video is an example.\n\n" +
		"<b>🎧 Player</b> (inside \"🎵 Media\")\n• Send the bot music, a voice message or an audio file, then tap \"🎧 Open player\" under it. The player opens paused.\n• \"▶️ Play\" or \"⏸ Pause\" and \"💾 Save\" share one row.\n• Seek back or forward by 10 seconds.\n• Volume goes up or down by 10. The volume line is always shown.\n• When the track ends, the window stays. \"▶️ Play\" starts it again from the beginning.\n• The file is deleted afterwards, unless you saved it with \"💾 Save\".\n• Voice messages (OGG) play if Windows has the \"Web Media Extensions\" package."}},
	{"power", "Power", "p:power", []string{"<b>⚡ Power</b>\n\n" +
		"<b>What it does</b>\nLocks, sleeps, shuts down or restarts the PC, now or on a timer.\n\n" +
		"<b>Buttons</b>\n• \"🔒 Lock\" locks Windows.\n• \"😴 Sleep\" and \"🌙 Hibernate\" show only if the PC supports them.\n• \"🌑 Screen off\" turns the monitor off. The PC keeps running.\n• \"💡 Screen on\" turns it on.\n" +
		"• \"⏻ Shut down…\" and \"🔄 Restart…\" offer: \"Now\" (asks to confirm), 15 min, 30 min, 1 hour, 2 hours, \"🕐 At time\" (<code>23:40</code>) or \"✏️ Custom\" (for example <code>90</code> minutes).\n" +
		"• \"⏹ Cancel\" removes the timer.\n\n" +
		"<b>Examples</b>\n• Falling asleep to a film: \"Shut down…\" → \"1 hour\".\n• Leaving: \"Lock\".\n\n" +
		"<b>Good to know</b>\n• A timer can be up to 48 hours and survives a bot restart.\n• With several PCs, a shutdown, restart or sleep from the bot hands control to another PC at once.\n• A sleeping PC does not answer. The bot cannot wake it.\n\n" +
		"<b>Commands</b>\n<code>/lock</code> <code>/sleep</code> <code>/shutdown 30m</code> <code>/reboot</code> <code>/abort</code>"}},
	{"clip", "Clipboard", "p:clip", []string{"<b>📋 Clipboard</b>\n\n" +
		"<b>What it does</b>\nMoves text and pictures between the phone and the PC.\n\n" +
		"<b>How</b>\n• The screen shows what is copied on the PC and the 10 latest entries.\n• \"📤 1…10\" sends that entry to this chat: tap the block to copy it. Long text arrives as a .txt file.\n• \"✏️ Write\": send text and it lands in the PC clipboard. Then press Ctrl+V.\n" +
		"• \"🖼 Image\" sends the copied picture (PNG, DIB or a copied picture file).\n• \"📄 As file\" and \"🗑 Clear\" are also here.\n\n" +
		"<b>Photos from the phone</b>\nSend the bot a photo. It asks: put it into the PC clipboard (then press Ctrl+V) or save it as a file.\n\n" +
		"<b>Good to know</b>\n• The history keeps 100 entries.\n• Passwords from password managers are not stored or shown (\"🔒 hidden\").\n• To turn the history off: Settings → Options.\n• Quick use: <code>/clip text</code>"}},
	{"ps", "Tasks", "p:tk", []string{
		"<b>🧰 Task Manager (1/2)</b>\n\nTabs: Processes, Startup, Services, Network, Performance.\n\n" +
			"<b>Processes</b>\n• The list is paged. Identical processes are grouped (×5).\n• \"Sort\" orders by memory, CPU or name.\n• \"🔍 Search\" matches part of a name.\n• Tap a process for its card: path, memory, priority, I/O.\n\n" +
			"<b>On the card</b>\n• \"✖ End\" asks to confirm. Also \"✖ End all (N)\" and \"📂 Path\" (where the program file is).\n• \"⚖ Priority\" goes from low to high. A high priority can starve other programs.\n• \"⏸ Pause\" and \"▶ Resume\" freeze and unfreeze a program.\n" +
			"• \"🪟 Windows\" lists open windows. Tapping one ends that window's process.\n\n" +
			"<b>Commands</b>\n• <code>/ps chrome</code>\n• <code>/ps cpu</code>\n• <code>/kill chrome</code>\n• <code>/kill 1234</code>",
		"<b>🧰 Task Manager (2/2)</b>\n\n" +
			"<b>Startup apps</b>\nPrograms that start with Windows. \"⛔ Turn off\" and \"✅ Turn on\" keep the entry.\n\n" +
			"<b>Services</b>\n• They have a filter and search.\n• \"▶ Start\", \"⏹ Stop\", \"🔄 Restart\"\n• The <b>startup type</b>: automatic, manual or disabled\n• Needs \"🛡 Admin\"\n• Critical services are never touched.\n\n" +
			"<b>Network</b>\nShows which programs are connected where. Windows gives no per-program traffic without administrator rights, so an approximate I/O volume is shown.\n\n" +
			"<b>Performance</b>\nShows CPU, memory, disk and network load.\n\n" +
			"<b>Examples</b>\n• A browser hung: <code>/kill chrome</code>\n• PC is hot: \"Status\" → \"🔥 Top CPU\" → \"✖\"\n\n" +
			"<b>Caution</b>\nUnsaved data in a closed program is lost. Do not touch system processes."}},
	{"dev", "Devices", "p:dev", []string{"<b>🔌 Devices</b>\n\n" +
		"<b>What it does</b>\nTurns the microphone, camera, Wi-Fi, Bluetooth and network on and off. One tap switches a device. Another tap switches it back.\n\n" +
		"<b>🌐 Internet</b>\n• Disables the network for a set time (15 min, 1 hour…).\n• Without administrator rights it turns off the Wi-Fi radio. With them, all adapters.\n• ⚠️ Without internet the bot cannot get commands, so the network is restored automatically.\n• If something goes wrong, tap \"📖 Guide\" on the network screen.\n\n" +
		"<b>📋 All devices</b>\nWorks like Device Manager: classes, problem devices, turn on or off. The bot will not turn off physical network adapters. Virtual ones (VPN, virtual switches) can be turned off after a warning, and that may cut the bot off.\n\n" +
		"<b>Examples</b>\n• Laptop left at home: turn \"🎤 Microphone\" off.\n• Limit a child: \"🌐 Internet\" for 1 hour.\n\n" +
		"<b>Good to know</b>\n• Disabling needs \"🛡 Admin\".\n• Command: <code>/dev</code>"}},
	{"sc", "Automation", "p:builder", []string{
		"<b>🤖 Automation (1/3): the list</b>\n\n" +
			"The home button \"🤖 Automation\" is one list of everything the PC does by itself. Each item reads \"when → then\".\n\n" +
			"<b>What is in the list</b>\n• rules\n• checks (\"something wrong\")\n• timers\n• quick buttons\n• PC events\n\n" +
			"<b>How to read it</b>\n• ✅ is on, ⏸ is off.\n• Tap an item for its card: what it does, turn it on or off, run it, delete it.\n• A ⚡ PC event switches at once. \"PC turned on\" is always on.\n\n" +
			"<b>Buttons</b>\n• ▶ on top: your 📌 buttons, run at once\n• \"➕ New\": build an automation\n• \"⭐ Quick\": your one-tap commands\n• \"📦 Export\": move it all to another PC\n• \"⚙️ Checks\": pause all, the daily summary\n\n" +
			"<b>Examples</b>\n• Weekdays at 9:00: set volume to 30 and open the mail.\n• Window titled \"YouTube\": mute the sound.\n• A check fails: send me a screenshot.",
		"<b>🤖 Automation (2/3): new</b>\n\n" +
			"<b>How</b>\n1. \"➕ New\", then Step 1: when?\n2. Choose what to do (\"then?\"), in order.\n3. Give it a name and save.\n\n" +
			"<b>Step 1: when?</b>\n• \"⏰ Repeat\": every day, on weekdays, every hour, or your own schedule\n• \"⏳ Once later\": in 30 minutes, tomorrow\n• \"🔔 Something wrong\": a check watches the PC\n• \"⚡ PC event\"\n• \"📊 Load\"\n• \"🔋 Battery\"\n• \"🪟 Window\": a word in a window title\n• \"📂 New file\": in a folder\n• \"🚀 Bot start\"\n• \"🔗 If problem\": a check finds a problem and you want more than a message\n• \"📌 My button\": only when you tap it\n\n" +
			"<b>Then?</b>\nActions such as \"💬 Message me\". Several can follow in order.\n\n" +
			"<b>Safe check</b>\n\"🧪 Check\" on an item, or <code>/sc test id</code>, shows what it would do. Nothing runs.\n\n" +
			"<b>Missed schedule</b>\nIf the PC slept at the time, choose \"run the missed one\" when creating it.",
		"<b>🤖 Automation (3/3): details</b>\n\n" +
			"<b>Safety</b>\n• Actions marked ⚠️ are dangerous (shutdown, ending a process, keys, a command).\n• When an automation starts by itself, such an action waits for \"Yes\" or \"No\" in the chat.\n• One that fires over 6 times a minute is turned off.\n\n" +
			"<b>In an action's text</b>\n• <code>{{metric}}</code> is the load value\n• <code>{{text}}</code> is the event name\n• A window title from outside is never put into dangerous actions.\n\n" +
			"<b>Export and import</b>\n• \"📦 Export\" sends a .json file with the automations and options. It has no password.\n• Import: send the file. The bot shows what is inside first.\n• Imported ones arrive <b>turned off</b>. Turn them on yourself.\n• An encrypted copy is in Settings → \"💾 Backup\".\n\n" +
			"<b>In one line</b>\n• <code>/sc add at 9:00 on mon-fri → volume 30; open https://example.com</code>\n• <code>/sc list</code> <code>run</code> <code>test</code> <code>on</code> <code>off</code> <code>del</code> <code>show</code> <code>runs</code>"}},
	{"alerts", "Checks", "p:ck", []string{
		"<b>🔔 Something wrong (checks)</b>\n\n" +
			"<b>What it does</b>\nThe bot watches the PC and reports problems:\n• a disk filling up\n• a stopped service\n• a program not running\n• a website not opening\n• errors in the log\n• a script that returned an error\n• a pending restart\n• high load\n\n" +
			"<b>How</b>\n1. \"🤖 Automation\" → \"➕ New\" → \"🔔 Something wrong\". Or /checks.\n2. Choose what to watch and answer 2 to 4 questions with buttons.\n3. Tap \"Create\".\n4. A check is in the list like any item. Tap it: \"▶ Check now\", \"⏸ Pause\", \"✏️ Edit\", \"🗑 Delete\".\n\n" +
			"<b>An alert</b>\n• Comes after several failures in a row, not after a random spike.\n• When things recover: \"✅ Recovered\".\n• Buttons: \"🔕 1 h\", \"🔕 8 h\", \"✅ Ack\", \"🛠 Restart service\", \"📸 Screenshot\".\n• 🔴 notifies with sound, 🟡 is silent.\n• A check that flaps is reported as \"unstable\" once.\n• To do more than a message, make an automation with \"🔗 If problem\".\n\n" +
			"<b>All checks</b>\n\"⚙️ Checks\" in the list: pause all, the daily summary.",
		"<b>⚡ PC events</b>\n\n" +
			"<b>What it does</b>\nA message in the chat when something happens on a PC. The switches are per PC: each PC has its own set. To set another PC, switch to it in \"🖥 My PCs\".\n\n" +
			"<b>The events</b>\n• <b>PC turned on</b>: always on.\n• <b>Online and offline</b>: a message when a PC stops answering, and when it is back. Off by default. A per-PC switch that needs two or more PCs.\n• Lock, sign-in, wake-up\n• USB devices\n• Power and battery\n• Internet\n• Apps and updates\n\n" +
			"<b>Where</b>\nIn the Automation list, tap a ⚡ PC event: it switches at once.\n\n" +
			"<b>More than a message</b>\n\"➕ New\" → \"⚡ PC event\": choose your own text or actions."}},
	{"reg", "Registry", "p:rg:0", []string{"<b>🗂 Registry</b> (in \"☰ More\", or /reg path)\n\n" +
		"<b>What it does</b>\nView and change the Windows registry from your phone.\n\n" +
		"<b>How</b>\n1. Choose a root or a favorite (Autostart, Uninstall, Environment…). Or tap \"🔎 Go to\" and paste a path from regedit.\n2. 📁 marks keys. Values are listed below. Tap a value: \"✏️ Edit\", \"🗑 Delete\".\n3. \"➕ Value\", \"➕ Key\" and \"📤 Export\" are on the screen.\n• To import, send a .reg file with the caption <code>/reg import</code>.\n\n" +
		"<b>Safety</b>\n• Before every change the bot saves a copy of the key: \"↩️ Undo last\" and \"🗄 Backups\".\n• Writing to HKLM is only for the owner, in admin mode.\n• SAM, SECURITY and BCD are never touched."}},
	{"cam", "Cam & mic", "p:cam", []string{"<b>🎥 Cam &amp; mic</b>\n\n" +
		"<b>What it does</b>\nLook and listen through the PC's webcam and microphone. Needs ffmpeg (one button installs it).\n\n" +
		"<b>📷 Camera</b>\n• \"📸 Photo\": one picture now.\n• \"🎬 Clip\": a video of the set length.\n• \"⏱\" sets the clip length.\n• \"⚙️ Settings\": which camera, the quality, the sound and which microphone.\n• \"📡 Channel\": the camera live in your Telegram channel, with or without the microphone.\n\n" +
		"<b>🎙 Microphone</b>\n• \"🎙 Record\" records the set length at once and sends a voice message. \"⏹ Stop and send\" ends it early.\n• \"⏱\" sets the length.\n• \"⚙️ Settings\": which microphone (the Windows default is marked) and the quality.\n• \"📡 Listen live\": the microphone live in your channel.\n\n" +
		"<b>Good to know</b>\n• The channel uses the keys from 🛠 Settings → \"📡 Stream keys\".\n• The camera light is on while it records."}},
	{"st", "Stream", "p:st", []string{"<b>📡 Screen stream</b> (/stream)\n\n" +
		"<b>What it does</b>\nShows the PC screen with its sound live in your private Telegram channel, from anywhere. There is a short delay.\n\n" +
		"<b>One-time setup</b>\n1. Create a private channel.\n2. Channel profile → \"Live Stream\" → \"Start With…\" → \"Start Streaming\".\n3. In the running stream, open its settings (⚙) and copy the \"Server URL\" and the \"Stream Key\".\n4. In the bot: \"🔑 Enter URL and key\", or 🛠 Settings → \"📡 Stream keys\".\n5. If ffmpeg is missing, tap \"⬇ Install ffmpeg\". It shows progress, such as \"Downloading ffmpeg from GitHub: 37% (25 of 110 MB)\". It tries GitHub, gyan.dev and a second GitHub build, then winget. \"✖ Cancel\" stops it.\n\n" +
		"<b>Each time</b>\n• \"▶ Start\" in the bot, then start the live stream in the channel.\n• \"⏹ Stop\" ends it.\n• \"🧪 Test\": 8 seconds of the stream as a video here, with the same sound, and a check of the server.\n• The running screen updates by itself.\n\n" +
		"<b>Sound</b>\n• \"🔊 Sound on\" or \"🔇 Sound off\": what the PC plays. On by default.\n• \"🎙 Mic on\" or \"🎙 Mic off\": the default microphone. Off by default.\n\n" +
		"<b>Keys</b>\n• The first Start on a PC asks you to confirm keys that came from another PC.\n• \"🗑 Revoke\" forgets the keys on all your PCs. Also revoke the key in the stream settings in Telegram."}},
	{"wu", "Updates", "p:wu", []string{"<b>🔄 Updates and versions</b> (\"🧹 System\", or /updates)\n\n" +
		"<b>What it does</b>\nFinds and installs Windows updates. Shows the history, the Windows, .NET and Defender versions, and whether a restart is needed.\n\n" +
		"<b>How</b>\n1. \"🔍 Check for updates\". The search runs in the background.\n2. Select updates → \"⬇ Install\". Admin mode is required.\n3. After install: \"🔄 Restart now\" or \"⏰ In 1 h\" (can be cancelled).\n\n" +
		"<b>Good to know</b>\n\"Pause for 7 days\" may not work on some Windows versions."}},
	{"jobs", "Timers", "p:jobs", []string{"<b>⏱ Once later and repeating</b> (\"🤖 Automation\" → \"➕ New\" → \"⏳ Once later\" or \"⏰ Repeat\", or /jobs)\n\n" +
		"<b>What they are</b>\nA timer runs a command once later, or again and again. It stands in the Automation list like any item. The screen also shows commands running now.\n\n" +
		"<b>How to add</b>\n1. \"➕ New timer\".\n2. When: in 5 minutes, 30 minutes, 1 hour or 3 hours, tomorrow, every hour, every day, or \"✏️ Other time\" such as <code>45m</code> or <code>every 2h</code>.\n3. What: \"▶ Run a rule\" (one of your automations) or \"⌨️ A command\".\n\n" +
		"<b>In one line</b>\n• Once: <code>/at 5m command</code>\n• Repeating: <code>/every 1d /report</code>\n• Units: <code>30s</code>, <code>5m</code>, <code>2h</code>, <code>1d</code>\n• The minimum repeat is 1 minute.\n\n" +
		"<b>Examples</b>\n• <code>/at 30m /lock</code> locks in half an hour\n• <code>/every 1h /status</code> sends status every hour\n• <code>/unjob 3</code> deletes timer 3\n\n" +
		"<b>Good to know</b>\n• \"✖ Delete\" removes a timer. \"⏹ Stop\" ends a running command.\n• Timers survive a restart.\n• Timers missed while the PC slept run after it wakes.\n• For \"if…, then…\" make an automation."}},
	{"apps", "Apps", "p:ap", []string{"<b>🚀 Apps and links</b>\n\n" +
		"<b>What it does</b>\nLaunches any program on the PC and opens links.\n\n" +
		"<b>How</b>\n1. \"🔍 Find\": type part of a name. <i>tele</i> finds Telegram, <i>chro</i> finds Chrome.\n2. \"📋 All\" is an alphabetical list.\n3. \"⭐ Frequent\" lists the most recently launched.\n\n" +
		"<b>Commands</b>\n• <code>/app notepad</code> starts a program\n• <code>/open youtube.com</code> opens a link\n• \"🌐 Link\" also opens a link\n\n" +
		"<b>📦 winget</b>\nLists installed programs and updates (\"⬆️ Update all\"). Searches for and installs new ones. The installer may ask \"Allow changes?\" on the PC.\n\n" +
		"<b>🧺 Bundles</b> (/bundles)\nInstall several programs at once. Use ready-made bundles (Basic, Communication, Development, Games, Utilities) or your own. Tick programs → \"⬇️ Install\". Progress shows in one message."}},
	{"sys", "System", "p:sy", []string{"<b>🧹 System</b> (in \"☰ More\")\n\n" +
		"<b>🧹 Cleanup</b>\nShows sizes, then deletes old temporary files and empties the Recycle Bin. Items cannot be restored from it.\n\n" +
		"<b>👣 Traces</b>\nShows what RemoTool stores on the PC and how to clear it. It writes no logs to disk.\n\n" +
		"<b>🛡 Protection</b>\nShows antivirus, firewall, UAC, Secure Boot, Remote Desktop and whether the PC waits for a restart.\n• \"🔍 Scan\" runs a quick Defender scan.\n• \"⬇ Signatures\" updates Defender signatures.\n\n" +
		"<b>🕓 Sign-ins</b>\nOver 7 days: when the PC was turned on, slept and woke, and who signed in.\n\n" +
		"<b>🧾 Inventory</b>\nHardware and software: processor, memory, disks, graphics card, Windows version.\n• 🩹 Patches: each update with its install date and state.\n• 📄 Report: everything about the PC in one text file, sent to the chat.\n\n" +
		"<b>📜 Log</b>\nImportant Windows events (errors, crashes, restarts) with dates. Page with \"◀ Earlier\" and \"Later ▶\"."}},
	{"macro", "Macros", "p:in", []string{"<b>🖱 Mouse and 🎬 Macros</b>\n\n" +
		"<b>Mouse</b> (\"⌨️ Input\" → \"🖱 Mouse\")\n• The step is a share of the screen: \"Precise\" 0.5%, \"Normal\" 2%, \"Fast\" 8%.\n• Keep pressing one direction and the step grows.\n• \"✊ Hold\" and \"✋ Release\" drag.\n• \"📸\" captures the area around the cursor.\n• With several monitors, \"🖥 Monitor\" picks the one the mouse moves on.\n\n" +
		"<b>Macros</b>\nOne button runs a chain of actions. Each line is a step:\n<pre>key ctrl+c\nwait 500\ntype hello\nclick\nmove 50% 50%\nrepeat 3\n  key down\nend\nlock</pre>\n" +
		"<b>More</b>\n• \"⏺ Record\" remembers your presses in \"Input\", with pauses.\n• Add a macro to a scenario, or run it: <code>/macro name</code>\n• \"⏹ Stop\" is always there. Held keys are released at the end."}},
	{"auto", "Autostart", "p:as", []string{"<b>🚀 Autostart</b>\n\n" +
		"RemoTool starts with Windows in several ways. If one fails, another works. A second copy never starts.\n\n" +
		"<b>Methods</b>\n• an entry in the startup list (visible in Task Manager)\n• a Task Scheduler task that restarts the bot every minute if it closed\n• a copy of RemoTool in the Startup folder (updated automatically after /update)\n• a start when the PC is unlocked\n\n" +
		"<b>Good to know</b>\n• Each method is switched on or off separately.\n• Levels: Basic is the registry entry. Standard adds the Task Scheduler task. Maximum adds a copy of the program in the Startup folder (not a shortcut) and the start on unlock.\n• If you close RemoTool in Task Manager, the bot does not restart itself.\n• Some antivirus programs dislike several methods at once. Then keep only \"Registry\"."}},
	{"pcs", "My PCs", "p:pcs", []string{"<b>🖥 My PCs</b> (last row of the main menu)\n\n" +
		"<b>Why</b>\nOne bot controls several computers.\n\n" +
		"<b>How to connect</b>\nCopy the configured <code>RemoTool-Bot.exe</code> to each PC and run it.\n\n" +
		"<b>How it works</b>\n• The bot listens to one PC, the controlled one (▶️). The others wait.\n• 🟢 online, ⚪ offline with last-seen time.\n• Controlled and online PCs stay on top.\n• An invitation gives access only to the PC it was made on. An invited user sees only their PCs.\n• If another PC is controlled, the bot offers an invited user \"▶️ Control &lt;their PC&gt;\". The owner gets a message about it.\n• After a shutdown, restart or sleep from the bot, another PC takes control at once.\n\n" +
		"<b>Tap a PC for its card</b>\n• \"▶️ Control this PC\": control moves there.\n• \"✏️ Rename\": names are unique. Only the owner renames or removes PCs.\n• \"🗑 Remove…\": <b>Uninstall</b> removes RemoTool from that PC. An offline PC does it at its next start (\"↩️ Keep it\" cancels). <b>Forget only</b> drops an offline PC from the list. If it starts again, it returns.\n\n" +
		"<b>Tip</b>\nDo not delete the pinned \"🖥 RemoTool\" message. It holds the PC list."}},
	{"sec", "Security", "p:settings", []string{
		"<b>🔐 What protects you (1/2)</b>\n\n" +
			"<b>Protection</b>\n• The bot answers only its own users.\n• Dangerous actions need \"Yes\".\n• The token is not passed to programs the bot launches.\n• The log is kept in memory only.\n\n" +
			"<b>It does not protect against</b>\nA person at the PC itself, or someone who has your configured exe (it holds the token).",
		"<b>👥 Roles, lockdown, audit log (2/2)</b>\n\n" +
			"<b>Access</b> (\"🛠 Settings\" → \"👥 Access\", per PC)\nEach person has a card: role, which PCs they reach, \"📜 Their actions\", \"🗑 Remove\" with confirmation. \"🗑 Remove…\" lists people.\n\n<b>Roles</b>\n• <b>owner</b>: everything, including updates, import, uninstall and access\n• <b>operator</b>: ordinary PC control\n\n" +
			"<b>Invite</b>\nTap \"➕ Invite\". The person sends the bot a one-time code. The invitation is for this PC only.\n\n" +
			"<b>🔒 Lockdown</b> (<code>/lockdown</code>, owner only)\nRemoves all invited users from this PC and cancels the invitation. Use it if you suspect an unknown person has access.\n\n" +
			"<b>📜 Actions</b> (\"Access\" screen or <code>/audit</code>)\nShows who did what on this PC.\n• Pick a person, \"📋 Everything\" or \"⛔ Refused\". Pages.\n• \"📨 To chat\" sends each action to the chat too.\n• \"🗑 Clear the log\" empties it.\n• Kept in memory only, the last 1000. Each PC has its own."}},
	{"set", "Settings", "p:settings", []string{"<b>🛠 Settings</b>\n\n" +
		"• <b>Autostart</b>: RemoTool starts with Windows and recovers if closed\n" +
		"• <b>Admin mode</b>: administrator rights for admin windows, services and disabling devices. Windows asks \"Allow?\" on the PC and the bot restarts. The screen shows the change at once.\n" +
		"• <b>Options</b>: buttons under the input field, clipboard history, sampling interval, command time limit, default shell\n" +
		"• <b>Access</b>: users and roles\n• <b>Bot load</b>: the bot's own usage\n" +
		"• 📡 Stream keys and 📦 Big files: always for all your PCs, also ones added later.\n" +
		"• <b>Info</b>\n" +
		"• <b>💾 Backup</b>: \"📤 Create\" asks for a password (8 characters or more) and sends an encrypted <code>.rtbak</code> file. To restore, tap \"📥 Restore\" and send that file: the bot asks for the password and shows what is inside first.\n" +
		"• <b>Uninstall</b>: removes RemoTool from this PC (with confirmation), also the ffmpeg it downloaded. Your own programs and files stay.\n\n" +
		"<b>Export</b>\nA plain .json copy is in \"🤖 Automation\" → \"📦 Export\". PC events are switched in the Automation list.\n\n" +
		"<b>Check</b>\n• In the bot: <code>/selftest</code>\n• On the PC: <code>.\\RemoTool.exe --selftest --quiet</code> (in cmd, without <code>.\\</code>)\n• The report is saved next to it in RemoTool-selftest.txt."}},
	{"cmds", "Bot commands", "", []string{
		"<b>⌨️ Bot commands (1/2)</b>\n\nEverything works with buttons. Commands are a quick alternative.\n\n" +
			"<b>Code</b>\n<code>/py</code> <code>/pwsh</code> <code>/cmd</code> <code>/js</code> <code>/go</code> <code>/sh</code> code, <code>/stop</code>, <code>/jobs</code>\n\n" +
			"<b>Status</b>\n<code>/status</code> <code>/graph</code> <code>/health</code> <code>/ps</code> <code>/kill</code> <code>/info</code> <code>/report</code> <code>/usage</code> <code>/wifi</code> <code>/conns</code> <code>/apps</code> <code>/updates</code> <code>/selftest</code>\n\n" +
			"<b>Screen and input</b>\n<code>/screen</code> <code>/win</code> <code>/type</code> <code>/key</code> <code>/mouse</code> <code>/monitor off</code> <code>/rec</code> <code>/cam</code>\n\n" +
			"<b>Sound</b>\n<code>/media</code> <code>/vol 40</code>\n\n" +
			"<b>Power</b>\n<code>/power</code> <code>/lock</code> <code>/sleep</code> <code>/shutdown 30m</code> <code>/reboot</code> <code>/abort</code>\n\n" +
			"<b>Clipboard and misc</b>\n<code>/clip</code> <code>/open url</code> <code>/findpc</code>",
		"<b>⌨️ Bot commands (2/2)</b>\n\n" +
			"<b>Files</b>\n<code>/ls</code> <code>/cd</code> <code>/get</code> <code>/find</code> <code>/du</code> <code>/mkdir</code> <code>/rm</code> (to the Recycle Bin) <code>/mv</code> <code>/cp</code> <code>/zip</code> <code>/hash</code> <code>/cat</code> <code>/join</code>\n\n" +
			"<b>Automation</b>\n<code>/at</code> <code>/every</code> <code>/unjob</code> <code>/fav</code> <code>/history</code> <code>/again N</code> <code>/watch</code>\n\n" +
			"<b>Automations and checks</b>\n<code>/sc</code> <code>/build</code> <code>/alert</code> <code>/alerts</code> <code>/actions</code> <code>/do</code>\n\n" +
			"<b>Bot</b>\n<code>/menu</code> <code>/term</code> <code>/pcs</code> <code>/dev</code> <code>/set</code> <code>/admin on|off</code> <code>/autostart</code> <code>/export</code> <code>/import</code> <code>/restore</code> <code>/audit</code> <code>/lockdown</code> <code>/update</code> <code>/log</code> <code>/version</code> <code>/uninstall</code>\n\n" +
			"<b>Useful</b>\n• <code>/fav add name command</code> makes your own button in \"🤖 Automation\" → \"⭐ Quick\"\n• To update, send a new exe with the caption <code>/update</code>. The bot updates itself."}},
	{"faq", "FAQ", "", []string{"<b>❓ Frequently asked questions</b>\n\n" +
		"<b>The bot is silent.</b>\nThe PC is off, asleep or offline, or another PC is controlled. Open \"🖥 My PCs\".\n\n" +
		"<b>A file is not accepted.</b>\nOver 20 MB? Enable 🛠 Settings → \"📦 Big files\", or send it in parts.\n\n" +
		"<b>A window or keys do not respond.</b>\nFor a window run as administrator (🔒), enable Settings → \"🛡 Admin mode\".\n\n" +
		"<b>A button is out of date.</b>\nTap \"🏠 Menu\" or \"🔄\".\n\n" +
		"<b>\"⛔ no permission\".</b>\nYour role does not allow this. Ask the owner.\n\n" +
		"<b>A rule did not run.</b>\nIs it turned on (✅, not ⏸, in \"🤖 Automation\")? Check <code>/sc test id</code>. History: <code>/sc runs</code>.\n\n" +
		"<b>Something looks wrong.</b>\n<code>/selftest</code> checks the bot.\n\n" +
		"<b>How do I remove the bot from the PC?</b>\nSettings → \"🗑 Uninstall\"."}},
}

func init() { extScreens["g"] = guideScreen }

func guideFind(id string) *guideTopic {
	for i := range guideTopics {
		if guideTopics[i].ID == id {
			return &guideTopics[i]
		}
	}
	return nil
}

func guideScreen(arg string) (string, kbRows) {
	id, pg := arg, 0
	for i := 0; i < len(arg); i++ {
		if arg[i] == ':' {
			id = arg[:i]
			pg, _ = strconv.Atoi(arg[i+1:])
			pg--
		}
	}
	t := guideFind(id)
	if t == nil {
		var rows kbRows
		var row []map[string]string
		for _, g := range guideTopics {
			row = append(row, btn(g.Label, "p:g:"+g.ID))
			if len(row) == 2 {
				rows, row = append(rows, row), nil
			}
		}
		if row != nil {
			rows = append(rows, row)
		}
		return guideIntro, append(rows, nav("g"))
	}
	pg = min(max(pg, 0), len(t.Pages)-1)
	self := "g:" + t.ID
	if len(t.Pages) > 1 {
		self += ":" + strconv.Itoa(pg+1)
	}
	var rows kbRows
	if n := len(t.Pages); n > 1 {
		page := func(l string, to int) map[string]string { return btn(l, "p:g:"+t.ID+":"+strconv.Itoa(to)) }
		r := []map[string]string{}
		if pg > 0 {
			r = append(r, page("◀ "+strconv.Itoa(pg)+"/"+strconv.Itoa(n), pg))
		}
		if pg < n-1 {
			r = append(r, page(strconv.Itoa(pg+2)+"/"+strconv.Itoa(n)+" ▶", pg+2))
		}
		rows = append(rows, r)
	}
	last := []map[string]string{btn("📖 Topics", "p:g")}
	if t.Open != "" {
		last = append(last, btn("▶ Open", t.Open))
	}
	return t.Pages[pg], append(rows, last, nav(self))
}

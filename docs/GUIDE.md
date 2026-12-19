# RemoTool — guide

<!-- This file is generated from src/guide.go: GUIDE_DOC_WRITE=1 go test -run GuideDoc . -->

📖 **Help**

**RemoTool** is a Telegram bot that controls your Windows PC. You send it a message from your phone and it acts on the computer: it shows the screen and system load, runs commands, sends and receives files, and warns you about problems. It works only with your account and ignores messages from anyone else.

The same text is available in the bot: "☰ More" → "❓ Help"

## 🚀 Getting started

**You need**
- A Windows 10 or 11 PC running `RemoTool.exe`
- Telegram on your phone

**How to use it**
1. Send `/start` or tap "🏠 Menu". A menu with buttons appears.
2. Tap a section. Everything changes in one message, so the chat stays tidy.
3. "◀ Back" goes one step back.
- "🔄" refreshes the screen.
- "🏠 Menu" returns home.
4. To run a command, tap "💻 Command" and choose cmd or PowerShell. A plain message never runs by itself: the bot asks which shell to use.

**Examples**
- "📸 Screenshot" shows the screen now
- "📊 Status" shows processor and memory load
- `ipconfig` runs on the PC

**Good to know**
If the PC is off, asleep or offline, the bot cannot answer. Turn on 🛠 Settings → 🚀 Autostart: then RemoTool starts with Windows and tells you the PC is on.

## 🏠 Main menu

The top line shows the PC name and its load. The buttons, most used first:

📸 Screenshot   📺 Screen   🎥 Cam & mic
🪟 Windows   ⌨️ Input   🎵 Media
📁 Files   📋 Clipboard   🚀 Apps
💻 Command   🧰 Tasks   ⚡ Power
🤖 Automation   🛠 Settings   ☰ More
🖥 My PCs

**☰ More**
📊 Status   🔌 Devices   🧹 System   🔄 Updates
🗂 Registry   ❓ Help

**🖥 My PCs**
Chooses the PC that every other section controls.

**🤖 Automation**
One list of everything the PC does by itself. See the topic "Automation".

**☰ More**
The other sections, including Help (the list above).

**Buttons under the input field**
- 🏠 Menu, 💻 Command and, with several PCs, 🖥 My PCs
- Always available
- Turn them off in Settings → Options

**Good to know**
If a button is out of date, tap "🏠 Menu" or send `/menu`.

## 📸 Screenshot and screen

**Screenshot**
- "📸 Screenshot" or `/screen` sends the whole screen. With several monitors, the bot asks which one.
- One window: "🪟 Windows" → the window → "📸 Screenshot".
- Or `/screen 3` (the number comes from `/win list`).

**📊 Status**
Shows CPU, memory, disks, network, battery, idle time and uptime. Below it: "📈 Charts", "🔥 Top CPU", "🩺 Health".

**Examples**
- Is a download running? Screenshot the downloader.
- PC is slow? Open Status, then "🔥 Top CPU".
- `/graph cpu` shows a CPU graph.

**📺 Live screen**
Three ways to watch:
- "🖼 Live picture": one picture in the chat, replaced every 3, 5 or 10 seconds, even when nothing changed. There is no grid and no clicks on it. It stops by itself after a few minutes without taps.
- "📹 Record": a video of the screen for the length you choose. Switch the PC sound and the microphone on or off.
- "📡 Channel": live video in your Telegram channel (see "Screen stream").

**Good to know**
- A window run as administrator can only be captured as a screenshot (needs "🛡 Admin").
- `/rec` and `/cam` work when ffmpeg is installed on the PC.

## 💻 Commands: cmd and PowerShell

**How**
1. Tap "💻 Command", choose cmd or PowerShell, and send the code.
2. Or send a message. The bot asks which shell should run it.
3. The output arrives in one message. Buttons: "⏹ Stop", "🔁 Run again", "📄 As file".

**Examples**
- `dir C:\`
- `Get-Process | Select -First 5` (PowerShell)
- `/py print(2**10)` runs Python, if it is installed. It is not in the menu.

**Tips**
- Edit a message with code and it runs again.
- `cd folder`, then "📁 Change the folder", changes the working folder.
- Send a .ps1 or .bat file and a "▶ Run" button appears.
- One run lasts 30 minutes at most (set in Options).
- Commands run with your own rights. Be careful with `del` and `format`.

**🖥 Terminal sessions** ("💻 Command" → "🖥 Sessions")
- "➕ cmd" or "➕ PowerShell" opens a persistent window. Folder and variables are kept.
- While a terminal is attached, every message goes to it. "🔌 Detach" goes back to ordinary commands.
- "📜 History" repeats a command.
- "⛔ Interrupt" stops a hung command.
- "↩ Reopen" restores an old session.
- An unused terminal closes after 2 hours (Options → "Close idle terminal").

## 📁 Files (1/2)

**Browse**
- "📁 Files" is a file browser, 8 items per page.
- Tap a folder to open it. "📁 Up" goes back.
- A file opens a card: "📥 Download", "📦 Zip", "👁 Open" on the PC, "▶ Run" (scripts), "🗑 Recycle" (to the Recycle Bin).
- A text file card shows its first lines.

**📊 Usage** ("What uses disk space")
Lists the largest folders and files in the open folder. Tap a folder to look deeper.

**Get a folder**
Open it and tap "📥 Download". It arrives as one zip, in parts if big.

**💽 Drives**
USB sticks and memory cards appear here like any disk.

**Send to the PC**
Send the bot a file. It asks where to save it: the open folder, Desktop, Downloads, Documents or another folder. Or choose "▶ Run once" (programs, scripts) or "👁 Open once" (other files) to use it without keeping it.
- Files sent together get one question.
- Existing files are never overwritten.
- Split parts are joined automatically.
- A file's checksum: `/hash path`.

**Commands**
`/ls` `/cd` `/get` `/find` `/zip` `/cat` `/du`

## 📁 Files (2/2): big files

**Big files**
- By default a bot can download files up to **20 MB**.
- Open 🛠 Settings → "📦 Big files" to enable more. The keys are free at my.telegram.org.
- Then files up to **2 GB** travel both ways in one piece, with progress.

**Dropped connection**
A partly sent file is kept. Send it again and the bot resumes where it stopped.

**Without big files**
- To the PC: send parts of up to 20 MB. The bot joins them.
- From the PC: files over 49 MB arrive in parts plus `join.bat`.
- Parts named `name.001`, `name.002` are joined automatically or with `/join name`.

**Tip**
Before freeing space, check "📊 Usage". One folder often takes most of it.

## 🪟 Windows

**What it does**
Lists open windows. Tap one to open its card.

**Card buttons**
- "🎯 Focus" brings it to the front
- "📸 Screenshot" captures it
- "➖ Minimize", "⬜ Maximize", "↩️ Restore"
- "✖ Close" closes it at once, without asking. The program itself may ask about unsaved work.
- "◧ Left" and "◨ Right" snap it to half of the screen
- "→ Screen 1…" moves it to another monitor

**At the top**
- "🔀 Alt+Tab"
- "🖥 Desktop" (Win+D)

**Example**
"Windows" → "Notepad" → "🎯 Focus", then "⌨️ Input" → "✏️ Text" → "hello".

**Good to know**
Windows with a lock 🔒 run as administrator (Task Manager). Windows blocks control without those rights. Use Settings → "🛡 Admin".

**Commands**
- `/win list`
- `/win shot 3`

## ⌨️ Input

**Typing**
- "✏️ Text" types into the active window.
- "⌨️ Hotkey" sends a combination, for example `ctrl+shift+esc`.
- Presets: Alt+Tab, Win+D, Alt+F4, Enter, Esc, Ctrl+C, Ctrl+V, Ctrl+Z, Ctrl+S, arrow keys.
- "🌐 Layout" switches the input language (Win+Space).

**Virtual desktops**
- "◀ Desktop" and "Desktop ▶" switch to the next desktop.
- "➕ Desktop" creates one.
- "✖ Desktop" closes the current one.
- Win+Tab opens the overview.

**Other**
- "🖱 Mouse": see "Mouse, macros".
- "🧹 Release" frees a stuck key.

**Commands**
- `/type text`
- `/key win+d`
- `/mouse`

## 🎵 Media and player

**What it does**
Controls music, video and volume on the PC, like the media keys of a keyboard.

**Buttons**
- ⏮ previous, ⏯ pause or play, ⏭ next
- 🔉 and 🔊 change the volume by 10
- 🔇 mutes
- "✏️ Exact" asks for a number from 0 to 100

**Commands**
- `/vol 40` sets the volume
- `/vol mute` mutes

**Good to know**
- The buttons act on the player that receives the media keys (a browser, Spotify).
- If "⏭" does nothing, that player has no next track. A single YouTube video is an example.

**🎧 Player** (inside "🎵 Media")
- Send the bot music, a voice message or an audio file, then tap "🎧 Open player" under it. The player opens paused.
- "▶️ Play" or "⏸ Pause" and "💾 Save" share one row.
- Seek back or forward by 10 seconds.
- Volume goes up or down by 10. The volume line is always shown.
- When the track ends, the window stays. "▶️ Play" starts it again from the beginning.
- The file is deleted afterwards, unless you saved it with "💾 Save".
- Voice messages (OGG) play if Windows has the "Web Media Extensions" package.

## ⚡ Power

**What it does**
Locks, sleeps, shuts down or restarts the PC, now or on a timer.

**Buttons**
- "🔒 Lock" locks Windows.
- "😴 Sleep" and "🌙 Hibernate" show only if the PC supports them.
- "🌑 Screen off" turns the monitor off. The PC keeps running.
- "💡 Screen on" turns it on.
- "⏻ Shut down…" and "🔄 Restart…" offer: "Now" (asks to confirm), 15 min, 30 min, 1 hour, 2 hours, "🕐 At time" (`23:40`) or "✏️ Custom" (for example `90` minutes).
- "⏹ Cancel" removes the timer.

**Examples**
- Falling asleep to a film: "Shut down…" → "1 hour".
- Leaving: "Lock".

**Good to know**
- A timer can be up to 48 hours and survives a bot restart.
- With several PCs, a shutdown, restart or sleep from the bot hands control to another PC at once.
- A sleeping PC does not answer. The bot cannot wake it.

**Commands**
`/lock` `/sleep` `/shutdown 30m` `/reboot` `/abort`

## 📋 Clipboard

**What it does**
Moves text and pictures between the phone and the PC.

**How**
- The screen shows what is copied on the PC and the 10 latest entries.
- "📤 1…10" sends that entry to this chat: tap the block to copy it. Long text arrives as a .txt file.
- "✏️ Write": send text and it lands in the PC clipboard. Then press Ctrl+V.
- "🖼 Image" sends the copied picture (PNG, DIB or a copied picture file).
- "📄 As file" and "🗑 Clear" are also here.

**Photos from the phone**
Send the bot a photo. It asks: put it into the PC clipboard (then press Ctrl+V) or save it as a file.

**Good to know**
- The history keeps 100 entries.
- Passwords from password managers are not stored or shown ("🔒 hidden").
- To turn the history off: Settings → Options.
- Quick use: `/clip text`

## 🧰 Task Manager (1/2)

Tabs: Processes, Startup, Services, Network, Performance.

**Processes**
- The list is paged. Identical processes are grouped (×5).
- "Sort" orders by memory, CPU or name.
- "🔍 Search" matches part of a name.
- Tap a process for its card: path, memory, priority, I/O.

**On the card**
- "✖ End" asks to confirm. Also "✖ End all (N)" and "📂 Path" (where the program file is).
- "⚖ Priority" goes from low to high. A high priority can starve other programs.
- "⏸ Pause" and "▶ Resume" freeze and unfreeze a program.
- "🪟 Windows" lists open windows. Tapping one ends that window's process.

**Commands**
- `/ps chrome`
- `/ps cpu`
- `/kill chrome`
- `/kill 1234`

## 🧰 Task Manager (2/2)

**Startup apps**
Programs that start with Windows. "⛔ Turn off" and "✅ Turn on" keep the entry.

**Services**
- They have a filter and search.
- "▶ Start", "⏹ Stop", "🔄 Restart"
- The **startup type**: automatic, manual or disabled
- Needs "🛡 Admin"
- Critical services are never touched.

**Network**
Shows which programs are connected where. Windows gives no per-program traffic without administrator rights, so an approximate I/O volume is shown.

**Performance**
Shows CPU, memory, disk and network load.

**Examples**
- A browser hung: `/kill chrome`
- PC is hot: "Status" → "🔥 Top CPU" → "✖"

**Caution**
Unsaved data in a closed program is lost. Do not touch system processes.

## 🔌 Devices

**What it does**
Turns the microphone, camera, Wi-Fi, Bluetooth and network on and off. One tap switches a device. Another tap switches it back.

**🌐 Internet**
- Disables the network for a set time (15 min, 1 hour…).
- Without administrator rights it turns off the Wi-Fi radio. With them, all adapters.
- ⚠️ Without internet the bot cannot get commands, so the network is restored automatically.
- If something goes wrong, tap "📖 Guide" on the network screen.

**📋 All devices**
Works like Device Manager: classes, problem devices, turn on or off. The bot will not turn off physical network adapters. Virtual ones (VPN, virtual switches) can be turned off after a warning, and that may cut the bot off.

**Examples**
- Laptop left at home: turn "🎤 Microphone" off.
- Limit a child: "🌐 Internet" for 1 hour.

**Good to know**
- Disabling needs "🛡 Admin".
- Command: `/dev`

## 🤖 Automation (1/3): the list

The home button "🤖 Automation" is one list of everything the PC does by itself. Each item reads "when → then".

**What is in the list**
- rules
- checks ("something wrong")
- timers
- quick buttons
- PC events

**How to read it**
- ✅ is on, ⏸ is off.
- Tap an item for its card: what it does, turn it on or off, run it, delete it.
- A ⚡ PC event switches at once. "PC turned on" is always on.

**Buttons**
- ▶ on top: your 📌 buttons, run at once
- "➕ New": build an automation
- "⭐ Quick": your one-tap commands
- "📦 Export": move it all to another PC
- "⚙️ Checks": pause all, the daily summary

**Examples**
- Weekdays at 9:00: set volume to 30 and open the mail.
- Window titled "YouTube": mute the sound.
- A check fails: send me a screenshot.

## 🤖 Automation (2/3): new

**How**
1. "➕ New", then Step 1: when?
2. Choose what to do ("then?"), in order.
3. Give it a name and save.

**Step 1: when?**
- "⏰ Repeat": every day, on weekdays, every hour, or your own schedule
- "⏳ Once later": in 30 minutes, tomorrow
- "🔔 Something wrong": a check watches the PC
- "⚡ PC event"
- "📊 Load"
- "🔋 Battery"
- "🪟 Window": a word in a window title
- "📂 New file": in a folder
- "🚀 Bot start"
- "🔗 If problem": a check finds a problem and you want more than a message
- "📌 My button": only when you tap it

**Then?**
Actions such as "💬 Message me". Several can follow in order.

**Safe check**
"🧪 Check" on an item, or `/sc test id`, shows what it would do. Nothing runs.

**Missed schedule**
If the PC slept at the time, choose "run the missed one" when creating it.

## 🤖 Automation (3/3): details

**Safety**
- Actions marked ⚠️ are dangerous (shutdown, ending a process, keys, a command).
- When an automation starts by itself, such an action waits for "Yes" or "No" in the chat.
- One that fires over 6 times a minute is turned off.

**In an action's text**
- `{{metric}}` is the load value
- `{{text}}` is the event name
- A window title from outside is never put into dangerous actions.

**Export and import**
- "📦 Export" sends a .json file with the automations and options. It has no password.
- Import: send the file. The bot shows what is inside first.
- Imported ones arrive **turned off**. Turn them on yourself.
- An encrypted copy is in Settings → "💾 Backup".

**In one line**
- `/sc add at 9:00 on mon-fri → volume 30; open https://example.com`
- `/sc list` `run` `test` `on` `off` `del` `show` `runs`

## 🔔 Something wrong (checks)

**What it does**
The bot watches the PC and reports problems:
- a disk filling up
- a stopped service
- a program not running
- a website not opening
- errors in the log
- a script that returned an error
- a pending restart
- high load

**How**
1. "🤖 Automation" → "➕ New" → "🔔 Something wrong". Or /checks.
2. Choose what to watch and answer 2 to 4 questions with buttons.
3. Tap "Create".
4. A check is in the list like any item. Tap it: "▶ Check now", "⏸ Pause", "✏️ Edit", "🗑 Delete".

**An alert**
- Comes after several failures in a row, not after a random spike.
- When things recover: "✅ Recovered".
- Buttons: "🔕 1 h", "🔕 8 h", "✅ Ack", "🛠 Restart service", "📸 Screenshot".
- 🔴 notifies with sound, 🟡 is silent.
- A check that flaps is reported as "unstable" once.
- To do more than a message, make an automation with "🔗 If problem".

**All checks**
"⚙️ Checks" in the list: pause all, the daily summary.

## ⚡ PC events

**What it does**
A message in the chat when something happens on a PC. The switches are per PC: each PC has its own set. To set another PC, switch to it in "🖥 My PCs".

**The events**
- **PC turned on**: always on.
- **Online and offline**: a message when a PC stops answering, and when it is back. Off by default. A per-PC switch that needs two or more PCs.
- Lock, sign-in, wake-up
- USB devices
- Power and battery
- Internet
- Apps and updates

**Where**
In the Automation list, tap a ⚡ PC event: it switches at once.

**More than a message**
"➕ New" → "⚡ PC event": choose your own text or actions.

## 🗂 Registry (in "☰ More", or /reg path)

**What it does**
View and change the Windows registry from your phone.

**How**
1. Choose a root or a favorite (Autostart, Uninstall, Environment…). Or tap "🔎 Go to" and paste a path from regedit.
2. 📁 marks keys. Values are listed below. Tap a value: "✏️ Edit", "🗑 Delete".
3. "➕ Value", "➕ Key" and "📤 Export" are on the screen.
- To import, send a .reg file with the caption `/reg import`.

**Safety**
- Before every change the bot saves a copy of the key: "↩️ Undo last" and "🗄 Backups".
- Writing to HKLM is only for the owner, in admin mode.
- SAM, SECURITY and BCD are never touched.

## 🎥 Cam & mic

**What it does**
Look and listen through the PC's webcam and microphone. Needs ffmpeg (one button installs it).

**📷 Camera**
- "📸 Photo": one picture now.
- "🎬 Clip": a video of the set length.
- "⏱" sets the clip length.
- "⚙️ Settings": which camera, the quality, the sound and which microphone.
- "📡 Channel": the camera live in your Telegram channel, with or without the microphone.

**🎙 Microphone**
- "🎙 Record" records the set length at once and sends a voice message. "⏹ Stop and send" ends it early.
- "⏱" sets the length.
- "⚙️ Settings": which microphone (the Windows default is marked) and the quality.
- "📡 Listen live": the microphone live in your channel.

**Good to know**
- The channel uses the keys from 🛠 Settings → "📡 Stream keys".
- The camera light is on while it records.

## 📡 Screen stream (/stream)

**What it does**
Shows the PC screen with its sound live in your private Telegram channel, from anywhere. There is a short delay.

**One-time setup**
1. Create a private channel.
2. Channel profile → "Live Stream" → "Start With…" → "Start Streaming".
3. In the running stream, open its settings (⚙) and copy the "Server URL" and the "Stream Key".
4. In the bot: "🔑 Enter URL and key", or 🛠 Settings → "📡 Stream keys".
5. If ffmpeg is missing, tap "⬇ Install ffmpeg". It shows progress, such as "Downloading ffmpeg from GitHub: 37% (25 of 110 MB)". It tries GitHub, gyan.dev and a second GitHub build, then winget. "✖ Cancel" stops it.

**Each time**
- "▶ Start" in the bot, then start the live stream in the channel.
- "⏹ Stop" ends it.
- "🧪 Test": 8 seconds of the stream as a video here, with the same sound, and a check of the server.
- The running screen updates by itself.

**Sound**
- "🔊 Sound on" or "🔇 Sound off": what the PC plays. On by default.
- "🎙 Mic on" or "🎙 Mic off": the default microphone. Off by default.

**Keys**
- The first Start on a PC asks you to confirm keys that came from another PC.
- "🗑 Revoke" forgets the keys on all your PCs. Also revoke the key in the stream settings in Telegram.

## 🔄 Updates and versions ("🧹 System", or /updates)

**What it does**
Finds and installs Windows updates. Shows the history, the Windows, .NET and Defender versions, and whether a restart is needed.

**How**
1. "🔍 Check for updates". The search runs in the background.
2. Select updates → "⬇ Install". Admin mode is required.
3. After install: "🔄 Restart now" or "⏰ In 1 h" (can be cancelled).

**Good to know**
"Pause for 7 days" may not work on some Windows versions.

## ⏱ Once later and repeating ("🤖 Automation" → "➕ New" → "⏳ Once later" or "⏰ Repeat", or /jobs)

**What they are**
A timer runs a command once later, or again and again. It stands in the Automation list like any item. The screen also shows commands running now.

**How to add**
1. "➕ New timer".
2. When: in 5 minutes, 30 minutes, 1 hour or 3 hours, tomorrow, every hour, every day, or "✏️ Other time" such as `45m` or `every 2h`.
3. What: "▶ Run a rule" (one of your automations) or "⌨️ A command".

**In one line**
- Once: `/at 5m command`
- Repeating: `/every 1d /report`
- Units: `30s`, `5m`, `2h`, `1d`
- The minimum repeat is 1 minute.

**Examples**
- `/at 30m /lock` locks in half an hour
- `/every 1h /status` sends status every hour
- `/unjob 3` deletes timer 3

**Good to know**
- "✖ Delete" removes a timer. "⏹ Stop" ends a running command.
- Timers survive a restart.
- Timers missed while the PC slept run after it wakes.
- For "if…, then…" make an automation.

## 🚀 Apps and links

**What it does**
Launches any program on the PC and opens links.

**How**
1. "🔍 Find": type part of a name. _tele_ finds Telegram, _chro_ finds Chrome.
2. "📋 All" is an alphabetical list.
3. "⭐ Frequent" lists the most recently launched.

**Commands**
- `/app notepad` starts a program
- `/open youtube.com` opens a link
- "🌐 Link" also opens a link

**📦 winget**
Lists installed programs and updates ("⬆️ Update all"). Searches for and installs new ones. The installer may ask "Allow changes?" on the PC.

**🧺 Bundles** (/bundles)
Install several programs at once. Use ready-made bundles (Basic, Communication, Development, Games, Utilities) or your own. Tick programs → "⬇️ Install". Progress shows in one message.

## 🧹 System (in "☰ More")

**🧹 Cleanup**
Shows sizes, then deletes old temporary files and empties the Recycle Bin. Items cannot be restored from it.

**👣 Traces**
Shows what RemoTool stores on the PC and how to clear it. It writes no logs to disk.

**🛡 Protection**
Shows antivirus, firewall, UAC, Secure Boot, Remote Desktop and whether the PC waits for a restart.
- "🔍 Scan" runs a quick Defender scan.
- "⬇ Signatures" updates Defender signatures.

**🕓 Sign-ins**
Over 7 days: when the PC was turned on, slept and woke, and who signed in.

**🧾 Inventory**
Hardware and software: processor, memory, disks, graphics card, Windows version.
- 🩹 Patches: each update with its install date and state.
- 📄 Report: everything about the PC in one text file, sent to the chat.

**📜 Log**
Important Windows events (errors, crashes, restarts) with dates. Page with "◀ Earlier" and "Later ▶".

## 🖱 Mouse and 🎬 Macros

**Mouse** ("⌨️ Input" → "🖱 Mouse")
- The step is a share of the screen: "Precise" 0.5%, "Normal" 2%, "Fast" 8%.
- Keep pressing one direction and the step grows.
- "✊ Hold" and "✋ Release" drag.
- "📸" captures the area around the cursor.
- With several monitors, "🖥 Monitor" picks the one the mouse moves on.

**Macros**
One button runs a chain of actions. Each line is a step:

```
key ctrl+c
wait 500
type hello
click
move 50% 50%
repeat 3
  key down
end
lock
```

**More**
- "⏺ Record" remembers your presses in "Input", with pauses.
- Add a macro to a scenario, or run it: `/macro name`
- "⏹ Stop" is always there. Held keys are released at the end.

## 🚀 Autostart

RemoTool starts with Windows in several ways. If one fails, another works. A second copy never starts.

**Methods**
- an entry in the startup list (visible in Task Manager)
- a Task Scheduler task that restarts the bot every minute if it closed
- a copy of RemoTool in the Startup folder (updated automatically after /update)
- a start when the PC is unlocked

**Good to know**
- Each method is switched on or off separately.
- Levels: Basic is the registry entry. Standard adds the Task Scheduler task. Maximum adds a copy of the program in the Startup folder (not a shortcut) and the start on unlock.
- If you close RemoTool in Task Manager, the bot does not restart itself.
- Some antivirus programs dislike several methods at once. Then keep only "Registry".

## 🖥 My PCs (last row of the main menu)

**Why**
One bot controls several computers.

**How to connect**
Copy the configured `RemoTool-Bot.exe` to each PC and run it.

**How it works**
- The bot listens to one PC, the controlled one (▶️). The others wait.
- 🟢 online, ⚪ offline with last-seen time.
- Controlled and online PCs stay on top.
- An invitation gives access only to the PC it was made on. An invited user sees only their PCs.
- If another PC is controlled, the bot offers an invited user "▶️ Control <their PC>". The owner gets a message about it.
- After a shutdown, restart or sleep from the bot, another PC takes control at once.

**Tap a PC for its card**
- "▶️ Control this PC": control moves there.
- "✏️ Rename": names are unique. Only the owner renames or removes PCs.
- "🗑 Remove…": **Uninstall** removes RemoTool from that PC. An offline PC does it at its next start ("↩️ Keep it" cancels). **Forget only** drops an offline PC from the list. If it starts again, it returns.

**Tip**
Do not delete the pinned "🖥 RemoTool" message. It holds the PC list.

## 🔐 What protects you (1/2)

**Protection**
- The bot answers only its own users.
- Dangerous actions need "Yes".
- The token is not passed to programs the bot launches.
- The log is kept in memory only.

**It does not protect against**
A person at the PC itself, or someone who has your configured exe (it holds the token).

## 👥 Roles, lockdown, audit log (2/2)

**Access** ("🛠 Settings" → "👥 Access", per PC)
Each person has a card: role, which PCs they reach, "📜 Their actions", "🗑 Remove" with confirmation. "🗑 Remove…" lists people.

**Roles**
- **owner**: everything, including updates, import, uninstall and access
- **operator**: ordinary PC control

**Invite**
Tap "➕ Invite". The person sends the bot a one-time code. The invitation is for this PC only.

**🔒 Lockdown** (`/lockdown`, owner only)
Removes all invited users from this PC and cancels the invitation. Use it if you suspect an unknown person has access.

**📜 Actions** ("Access" screen or `/audit`)
Shows who did what on this PC.
- Pick a person, "📋 Everything" or "⛔ Refused". Pages.
- "📨 To chat" sends each action to the chat too.
- "🗑 Clear the log" empties it.
- Kept in memory only, the last 1000. Each PC has its own.

## 🛠 Settings

- **Autostart**: RemoTool starts with Windows and recovers if closed
- **Admin mode**: administrator rights for admin windows, services and disabling devices. Windows asks "Allow?" on the PC and the bot restarts. The screen shows the change at once.
- **Options**: buttons under the input field, clipboard history, sampling interval, command time limit, default shell
- **Access**: users and roles
- **Bot load**: the bot's own usage
- 📡 Stream keys and 📦 Big files: always for all your PCs, also ones added later.
- **Info**
- **💾 Backup**: "📤 Create" asks for a password (8 characters or more) and sends an encrypted `.rtbak` file. To restore, tap "📥 Restore" and send that file: the bot asks for the password and shows what is inside first.
- **Uninstall**: removes RemoTool from this PC (with confirmation), also the ffmpeg it downloaded. Your own programs and files stay.

**Export**
A plain .json copy is in "🤖 Automation" → "📦 Export". PC events are switched in the Automation list.

**Check**
- In the bot: `/selftest`
- On the PC: `.\RemoTool.exe --selftest --quiet` (in cmd, without `.\`)
- The report is saved next to it in RemoTool-selftest.txt.

## ⌨️ Bot commands (1/2)

Everything works with buttons. Commands are a quick alternative.

**Code**
`/py` `/pwsh` `/cmd` `/js` `/go` `/sh` code, `/stop`, `/jobs`

**Status**
`/status` `/graph` `/health` `/ps` `/kill` `/info` `/report` `/usage` `/wifi` `/conns` `/apps` `/updates` `/selftest`

**Screen and input**
`/screen` `/win` `/type` `/key` `/mouse` `/monitor off` `/rec` `/cam`

**Sound**
`/media` `/vol 40`

**Power**
`/power` `/lock` `/sleep` `/shutdown 30m` `/reboot` `/abort`

**Clipboard and misc**
`/clip` `/open url` `/findpc`

## ⌨️ Bot commands (2/2)

**Files**
`/ls` `/cd` `/get` `/find` `/du` `/mkdir` `/rm` (to the Recycle Bin) `/mv` `/cp` `/zip` `/hash` `/cat` `/join`

**Automation**
`/at` `/every` `/unjob` `/fav` `/history` `/again N` `/watch`

**Automations and checks**
`/sc` `/build` `/alert` `/alerts` `/actions` `/do`

**Bot**
`/menu` `/term` `/pcs` `/dev` `/set` `/admin on|off` `/autostart` `/export` `/import` `/restore` `/audit` `/lockdown` `/update` `/log` `/version` `/uninstall`

**Useful**
- `/fav add name command` makes your own button in "🤖 Automation" → "⭐ Quick"
- To update, send a new exe with the caption `/update`. The bot updates itself.

## ❓ Frequently asked questions

**The bot is silent.**
The PC is off, asleep or offline, or another PC is controlled. Open "🖥 My PCs".

**A file is not accepted.**
Over 20 MB? Enable 🛠 Settings → "📦 Big files", or send it in parts.

**A window or keys do not respond.**
For a window run as administrator (🔒), enable Settings → "🛡 Admin mode".

**A button is out of date.**
Tap "🏠 Menu" or "🔄".

**"⛔ no permission".**
Your role does not allow this. Ask the owner.

**A rule did not run.**
Is it turned on (✅, not ⏸, in "🤖 Automation")? Check `/sc test id`. History: `/sc runs`.

**Something looks wrong.**
`/selftest` checks the bot.

**How do I remove the bot from the PC?**
Settings → "🗑 Uninstall".

# RemoTool

Telegram Remote Administration Tool for Windows.

<p align="center">
  <img src="docs/media/phone.jpg" height="460" alt="RemoTool control panel in a Telegram chat">
  &nbsp;&nbsp;
  <img src="docs/media/setup.png" height="460" alt="RemoTool setup in the console">
</p>

RemoTool is a Telegram bot that runs on Windows 10 or 11 PC. You write to it from your phone, and it acts on the computer.

> **Use it only on computers you own or are allowed to manage.** RemoTool is made for open use on your own machines. It never tries to conceal itself from Windows or from anyone at the PC, and stealth features are out of scope for this project. See [Disclaimer](#disclaimer).

## What it can do

- **📸 Screen**
  - Screenshots, a live picture in the chat and screen recording.
  - A snapshot of one window.
- **💻 Commands**
  - cmd and PowerShell, with a terminal that keeps its session.
- **📁 Files**
  - Browse folders and send files both ways.
  - Files up to 2 GB when big files are turned on.
- **🪟 Windows and ⌨️ Input**
  - Focus, move or close windows.
  - Type text, press keys, move the mouse, run macros.
- **🧰 Tasks**
  - Processes, startup programs, services and network connections.
- **🚀 Apps**
  - Start programs and open links.
  - Install and update apps with winget.
- **🎵 Media, ⚡ Power, 📋 Clipboard, 🔌 Devices, 🗂 Registry, 🔄 Windows Update**
- **🎥 Camera and microphone**
  - Photos and clips.
  - A live stream to your private Telegram channel.
- **🤖 Automation**
  - Timers and rules.
  - Checks for disks, services and websites.
  - Messages about PC events.
- **🖥 Several PCs in one bot**
  - Switch between PCs with one button.
- **👥 Roles**
  - Owner and operator.
  - Invitations with a one-time code, an audit log and lockdown.

The full guide is [docs/GUIDE.md](docs/GUIDE.md).

## Getting started

1. Create a bot with [@BotFather](https://t.me/BotFather) and copy its token.
2. Download `RemoTool.exe` from [Releases](../../releases).
3. Run `RemoTool.exe`. A setup window asks for the token and links your Telegram account with a one-time code.
4. Send `/start` to your bot.

Setup writes the settings into a configured copy, `RemoTool-Bot.exe`, next to `RemoTool.exe`. In the advanced options you can install it for the current user under `%LOCALAPPDATA%\Programs` instead. Data is kept in `%LOCALAPPDATA%\RemoTool`.

**Keep the configured exe private.** It holds your Telegram ID and bot token. If it leaks, revoke the token in @BotFather (`/revoke`) and run setup again.

To add another PC, copy the configured exe to it and run it there.

## Requirements

- Windows 10 or 11, x64.
- Internet access to `api.telegram.org`.
- Optional: [ffmpeg](https://ffmpeg.org/) for streaming, recording and the camera. The bot can download it with one button.

## Privacy

- **Where it connects**
  - The Telegram Bot API, always.
  - Telegram's MTProto servers, if you turn on big files.
  - `1.1.1.1` and `8.8.8.8` (a TCP connect only), to tell "no internet" from "Telegram is down".
  - `api.ipify.org`, to show the PC's public IP on the Info screen.
  - GitHub and gyan.dev when you install ffmpeg.
  - The winget sources when you install apps, and GitHub if winget itself has to be installed.
  - The hosts and websites you add to checks.

- **What it keeps on the PC**
  - No analytics and no log files.
  - Commands you run are not saved to disk.
  - Settings, timers and rules are kept in `%LOCALAPPDATA%\RemoTool`.
  - Clipboard history is on by default. Turn it off in 🛠 Settings → Options.
  - Which apps were in front, and for how long, for the usage report.

## Building from source

You need Go (see `src/go.mod`). It uses the standard library only.

On macOS or Linux:

```bash
cd src
go run ./cmd/mkres -version 1.0.0
GOEXPERIMENT=nojsonv2 GOOS=windows GOARCH=amd64 go build -tags nethttpomithttp2 -trimpath -buildvcs=false -gcflags=all=-l -ldflags="-s -w -H windowsgui -X main.version=1.0.0" -o ../RemoTool.exe .
```

On Windows (PowerShell):

```powershell
cd src
go run ./cmd/mkres -version 1.0.0
$env:GOEXPERIMENT="nojsonv2"; $env:GOOS="windows"; $env:GOARCH="amd64"
go build -tags nethttpomithttp2 -trimpath -buildvcs=false -gcflags=all=-l -ldflags="-s -w -H windowsgui -X main.version=1.0.0" -o ..\RemoTool.exe .
```


## Antivirus warnings

Remote control tools built with Go are sometimes flagged by antivirus programs as false positives. Build the exe yourself from this source if you prefer.

## Disclaimer

RemoTool is meant for administering computers that you own, or that you have the owner's explicit permission to manage. Do not install or use it on any other computer.

- **Your responsibility.** You alone are responsible for how you use RemoTool. Make sure every use is lawful where you and the computer are, including laws on computer access, privacy, monitoring, and recording of screen, camera, microphone or clipboard. Tell the people who use a computer that it can be controlled remotely, and get their consent where the law requires it.
- **No misuse.** Using RemoTool to access a computer without permission, to spy on people, or to collect their data without their knowledge is not an intended use of this project and may be a crime.
- **No warranty.** RemoTool is provided "as is", without warranties or conditions of any kind, and you use it at your own risk. Commands, file operations, power actions, registry changes and similar features can cause data loss or make a system unusable.
- **No liability.** To the extent permitted by law, the authors and contributors are not liable for any damage, data loss, legal consequence or other harm that comes from using or misusing RemoTool. See sections 7 and 8 of the [license](LICENSE).
- **Not affiliated with Telegram.** RemoTool is an independent project. It is not made, endorsed or supported by Telegram. When you use it, you must also follow Telegram's terms of service.

## License

[Apache License 2.0](LICENSE)

package main

import (
	"strings"
	"time"
	"unicode/utf16"
)

var tsTaskName = `\RemoTool` + cfgInst() + `\Autostart`

var tsEsc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace

func tsTaskXML(user, exe, dir string, now time.Time, highest, unlock bool) []byte {
	u := tsEsc(user)
	level := "LeastPrivilege"
	if highest {
		level = "HighestAvailable"
	}
	unlockTrigger := ""
	if unlock {
		unlockTrigger = `
    <SessionStateChangeTrigger><Enabled>true</Enabled><StateChange>SessionUnlock</StateChange><UserId>` + u + `</UserId></SessionStateChangeTrigger>`
	}
	x := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.3" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>RemoTool — PC remote control through Telegram</Description></RegistrationInfo>
  <Triggers>
    <LogonTrigger><Enabled>true</Enabled><UserId>` + u + `</UserId><Delay>PT15S</Delay></LogonTrigger>
    <TimeTrigger><Enabled>true</Enabled><StartBoundary>` + now.Format("2006-01-02T15:04:05") + `</StartBoundary><Repetition><Interval>PT1M</Interval></Repetition></TimeTrigger>` + unlockTrigger + `
  </Triggers>
  <Principals><Principal id="Author"><UserId>` + u + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>` + level + `</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Hidden>true</Hidden>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RestartOnFailure><Interval>PT1M</Interval><Count>10</Count></RestartOnFailure>
    <IdleSettings><StopOnIdleEnd>false</StopOnIdleEnd></IdleSettings>
  </Settings>
  <Actions Context="Author"><Exec><Command>` + tsEsc(exe) + `</Command><Arguments>--task</Arguments><WorkingDirectory>` + tsEsc(dir) + `</WorkingDirectory></Exec></Actions>
</Task>
`
	u16 := utf16.Encode([]rune(x))
	out := make([]byte, 0, 2+2*len(u16))
	out = append(out, 0xFF, 0xFE)
	for _, c := range u16 {
		out = append(out, byte(c), byte(c>>8))
	}
	return out
}

func tsJoinUser(domain, user string) string {
	if user == "" {
		return ""
	}
	if domain == "" {
		return user
	}
	return domain + `\` + user
}

func tsUninstallBat(pid string, keepEnv, elevated, dataSeparate, dataIsOurs bool) string {
	sys := `%SystemRoot%\System32\`
	reg := `"` + sys + `reg.exe" delete `
	sa := `"HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\`
	l := []string{"@echo off", `cd /d "%TEMP%"`,
		":wait", `"` + sys + `tasklist.exe" /FI "PID eq ` + pid + `" 2>nul | "` + sys + `find.exe" "` + pid + `" >nul && ("` + sys + `ping.exe" -n 2 127.0.0.1 >nul & goto wait)`,
		reg + sa + `Run" /v RemoTool` + cfgInst() + ` /f >nul 2>&1`, reg + sa + `Run" /v tgremote /f >nul 2>&1`,
		reg + sa + `StartupFolder" /v RemoTool.lnk /f >nul 2>&1`,
		reg + sa + `StartupFolder" /v RemoTool` + cfgInst() + `.exe /f >nul 2>&1`,
		`del /f /q /a "%RT_EXE%" "%RT_EXE%.old*" "%RT_EXE%.bad" >nul 2>&1`,
		`rmdir /s /q "%RT_FILES%" >nul 2>&1`,
	}
	if elevated {
		l = append(l, `"`+sys+`netsh.exe" advfirewall firewall delete rule name=all program="%RT_EXE%" >nul 2>&1`)
	}
	ours := []string{"remotool.json", "remotool.json.tmp", "remotool.json.bak", "remotool.hist", "remotool.hist.tmp", "clipboard.json", "clipboard.json.tmp", "mtproto.dat", "mtproto.dat.tmp",
		"clipboard-history.txt", "netoff.json", "portable.txt", "remotool.log", "remotool.log.1", "tgremote.json", "tgremote_favorites.json", "tgremote.log", "update.state", "update.state.bak", "update.state.tmp", "remotool.pre-restore.json", "remotool.pre-restore.json.bak", "remotool.pre-restore.json.tmp",
		"starts.json", "starts.json.bak", "remotool.scruns", "regfav.json", "ffmpeg.exe.part", "RemoTool-selftest.txt", "netoff.json.bak", "mtproto.dat.bak", "remotool.hist.bak", "clipboard.json.bak",
		"remotool.json.*.tmp", "remotool.hist.*.tmp", "clipboard.json.*.tmp", "update.state.*.tmp", "netoff.json.*.tmp", "starts.json.*.tmp", "remotool.json.broken-*", "RemoTool.*.tmp"}
	if !keepEnv {
		ours = append(ours, ".env", ".env.example")
	}
	for _, d := range []string{"%RT_DIR%", "%RT_DATA%"} {
		for _, f := range ours {
			l = append(l, `del /f /q "`+d+`\`+f+`" >nul 2>&1`)
		}
	}
	if dataSeparate {
		l = append(l, `del /f /q "%RT_DATA%\ffmpeg-*.zip" >nul 2>&1`)
	}
	for _, sub := range []string{"regbak", "incoming"} {
		l = append(l, `rmdir /s /q "%RT_DATA%\`+sub+`" >nul 2>&1`)
	}
	l = append(l, `for /d %%D in ("%RT_DATA%\runonce-*") do rmdir /s /q "%%D" >nul 2>&1`)
	if dataSeparate {
		l = append(l, `del /f /q "%RT_DATA%\ffmpeg.exe" >nul 2>&1`)
	}
	if dataSeparate && !keepEnv && dataIsOurs {
		l = append(l, `rmdir /s /q "%RT_DATA%" >nul 2>&1`)
	} else if dataSeparate {
		l = append(l, `rmdir "%RT_DATA%" >nul 2>&1`)
	}
	return strings.Join(append(l, `rmdir "%RT_DIR%" >nul 2>&1`, `del /f /q "%~f0"`), "\r\n") + "\r\n"
}

func uninstallLeft(tasks []string, run, folder bool) string {
	var l []string
	for _, t := range tasks {
		l = append(l, "Task Scheduler job "+t)
	}
	if run {
		l = append(l, "autostart entry in the registry (Run)")
	}
	if folder {
		l = append(l, "shortcut in the Startup folder")
	}
	if len(l) == 0 {
		return ""
	}
	return "⚠️ NOT removed:\n• " + strings.Join(l, "\n• ") +
		"\n\nJobs created by a copy with administrator rights can only be removed as administrator.\nOpen a command prompt as administrator and run:\nschtasks /Delete /TN " + tsTaskName + " /F"
}

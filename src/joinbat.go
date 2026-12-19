package main

import (
	"fmt"
	"strings"
)

func joinBat(base string, parts int) []byte {
	q := func(s string) string { return `"` + strings.ReplaceAll(s, "%", "%%") + `"` }
	dst, tmp := q(base), q(base+".remotool.tmp")
	part0 := `"` + strings.ReplaceAll(base, "%", "%%") + `.%n%"`
	last := 1000 + parts
	lines := []string{
		"@echo off",
		"chcp 65001>nul",
		`cd /d "%~dp0"`,
		"if exist " + dst + " (echo That file already exists - delete or rename it and run this again.& pause& exit /b 1)",
		"set miss=",
		"set err=",
		fmt.Sprintf("for /l %%%%I in (1001,1,%d) do call :chk %%%%I", last),
		"if defined miss (echo Put all the parts in this folder and run this again.& pause& exit /b 1)",
		"if exist " + tmp + " del " + tmp,
		fmt.Sprintf("for /l %%%%I in (1001,1,%d) do call :add %%%%I", last),
		"if defined err (del " + tmp + "& echo Joining failed.& pause& exit /b 1)",
		"move " + tmp + " " + dst + ">nul",
		"if errorlevel 1 (echo Could not rename the result.) else (echo Done: the file is assembled.)",
		"pause",
		"exit /b 0",
		":chk",
		"set n=%1",
		"set n=%n:~1%",
		"if not exist " + part0 + " (echo Part number %n% not found& set miss=1)",
		"exit /b 0",
		":add",
		"if defined err exit /b 0",
		"set n=%1",
		"set n=%n:~1%",
		"if exist " + tmp + " (copy /b " + tmp + "+" + part0 + " " + tmp + ">nul) else (copy /b " + part0 + " " + tmp + ">nul)",
		"if errorlevel 1 set err=1",
		"exit /b 0",
	}
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}

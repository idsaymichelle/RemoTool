//go:build windows

package main

import (
	"bufio"
	"encoding/base64"
	"errors"
	"os/exec"
	"sync"
	"unicode/utf16"
)

const plSupported = true

const plScript = `$ErrorActionPreference='Stop'
$f=$env:REMOTOOL_TRACK
$ok=$false;$err='';$want='paused';$p=$null;$src=$null
try{
[void][Windows.Media.Playback.MediaPlayer,Windows.Media.Playback,ContentType=WindowsRuntime]
[void][Windows.Media.Core.MediaSource,Windows.Media.Core,ContentType=WindowsRuntime]
$p=New-Object Windows.Media.Playback.MediaPlayer
$p.AutoPlay=$false
$src=[Windows.Media.Core.MediaSource]::CreateFromUri([Uri]($f.Replace('%','%25').Replace('#','%23')))
$p.Source=$src
$ok=$true
}catch{$err=$_.Exception.Message}
function Set-Pos($s){$d=$p.PlaybackSession.NaturalDuration.TotalSeconds;if($s -lt 0){$s=0};if($d -gt 0 -and $s -gt $d){$s=$d};$p.PlaybackSession.Position=[TimeSpan]::FromSeconds($s)}
function Out-St{
$pos=0;$dur=0;$vol=0;$e=$err
if($ok){
try{$pos=[Math]::Round($p.PlaybackSession.Position.TotalSeconds,1);$dur=[Math]::Round($p.PlaybackSession.NaturalDuration.TotalSeconds,1);$vol=[int][Math]::Round($p.Volume*100)}catch{}
try{if([string]$src.State -eq 'Failed'){$e='media failed'}}catch{}
}
$s=$want
if($e){$s='error'}elseif($want -eq 'playing' -and $dur -gt 0 -and $pos -ge $dur-0.5){$s='ended'}
[Console]::Out.WriteLine((@{state=$s;pos=$pos;dur=$dur;vol=$vol;err=$e}|ConvertTo-Json -Compress))
}
if(-not $ok){Out-St;exit}
$run=$true
while($run){
$l=[Console]::In.ReadLine()
if($null -eq $l){break}
$a=$l.Trim().Split(' ')
try{
switch($a[0]){
'play'{$p.Play();$want='playing'}
'pause'{$p.Pause();$want='paused'}
'seek'{Set-Pos($p.PlaybackSession.Position.TotalSeconds+[double]$a[1])}
'vol'{$p.Volume=[double]$a[1]/100}
'status'{Out-St}
'stop'{$run=$false}
}
}catch{}
}
try{$p.Pause()}catch{}
try{$p.Dispose()}catch{}
`

func plSpawn(path string, onLine func(string), onExit func()) (func(string) error, func(), error) {
	u := utf16.Encode([]rune(plScript))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	cmd := exec.Command(sys32("powershell"), "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.Env = append(childEnv(), "REMOTOOL_TRACK="+path)
	hideCmd(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	q := make(chan string, 16)
	done := make(chan struct{})
	var once sync.Once
	go func() {
		for {
			select {
			case l := <-q:
				if _, err := in.Write([]byte(l)); err != nil {
					return
				}
			case <-done:
				return
			}
		}
	}()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stderr)
		for n := 0; sc.Scan(); n++ {
			if n < 20 {
				logf("player: %.200s", sc.Text())
			}
		}
	}()
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			onLine(sc.Text())
		}
		wg.Wait()
		cmd.Wait()
		once.Do(func() { close(done) })
		onExit()
	}()
	return func(s string) error {
			select {
			case q <- s:
				return nil
			default:
				return errors.New("the player queue is full")
			}
		},
		func() { once.Do(func() { close(done) }); in.Close(); cmd.Process.Kill() }, nil
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

func init() {
	extScreens["wu"] = wuScreen
	extButtons["wu"] = wuButton
}

var wuRunFn = wuRunOS

const (
	wuSearchCrit = "IsInstalled=0 and IsHidden=0 and Type='Software'"
	wuResPerPage = 8
	wuHistN      = 20
	wuHistPer    = 7
	wuInfoTTL    = 3 * time.Minute
	wuLabelMax   = 58
)

const wuPSHead = `$ErrorActionPreference='Stop'
[Console]::OutputEncoding=[Text.Encoding]::UTF8
function J($o){[Console]::Out.WriteLine(($o|ConvertTo-Json -Depth 3 -Compress))}
function HR($e){try{'0x{0:X8}' -f ([int]$e.Exception.HResult)}catch{'0x00000000'}}
`

const wuSearchPS = wuPSHead + `try{
$s=New-Object -ComObject Microsoft.Update.Session
$q=$s.CreateUpdateSearcher()
$r=$q.Search("` + wuSearchCrit + `")
foreach($u in $r.Updates){
$kb=@($u.KBArticleIDs)|Select-Object -First 1
J @{k='u';id=[string]$u.Identity.UpdateID;t=[string]$u.Title;kb=[string]$kb;sz=[int64]$u.MaxDownloadSize;drv=($u.Type -eq 2);opt=[bool]$u.BrowseOnly}
}
J @{k='done';n=[int]$r.Updates.Count}
}catch{J @{k='err';hr=(HR $_);msg=[string]$_.Exception.Message}}
`

const wuInstallPS = wuPSHead + `try{
$ids=@($env:WU_IDS -split ',' | ForEach-Object{$_.Trim().ToLower()} | Where-Object{$_})
$s=New-Object -ComObject Microsoft.Update.Session
$q=$s.CreateUpdateSearcher()
J @{k='phase';p='search'}
$r=$q.Search("` + wuSearchCrit + `")
$sel=@()
foreach($u in $r.Updates){if($ids -contains ([string]$u.Identity.UpdateID).ToLower()){$sel+=$u}}
$n=$sel.Count
if($n -eq 0){J @{k='err';hr='0x80240024';msg='no updates'};exit}
$ok=@();$i=0
foreach($u in $sel){
$i++;$id=[string]$u.Identity.UpdateID
J @{k='dl';i=$i;n=$n;id=$id;t=[string]$u.Title}
try{
if(-not $u.EulaAccepted){$u.AcceptEula()}
if(-not $u.IsDownloaded){
$c=New-Object -ComObject Microsoft.Update.UpdateColl;[void]$c.Add($u)
$d=$s.CreateUpdateDownloader();$d.Updates=$c;$dr=$d.Download()
if($dr.ResultCode -ne 2 -and $dr.ResultCode -ne 3){J @{k='res';id=$id;rc=4;hr=('0x{0:X8}' -f [int]$dr.HResult)};continue}
}
$ok+=$u
}catch{J @{k='res';id=$id;rc=4;hr=(HR $_);msg=[string]$_.Exception.Message}}
}
$rb=$false;$m=$ok.Count;$j=0
foreach($u in $ok){
$j++;$id=[string]$u.Identity.UpdateID
J @{k='in';i=$j;n=$m;id=$id;t=[string]$u.Title}
try{
$c=New-Object -ComObject Microsoft.Update.UpdateColl;[void]$c.Add($u)
$ins=$s.CreateUpdateInstaller();$ins.Updates=$c;$res=$ins.Install()
if($res.RebootRequired){$rb=$true}
J @{k='res';id=$id;rc=[int]$res.ResultCode;hr=('0x{0:X8}' -f [int]$res.HResult);rb=[bool]$res.RebootRequired}
}catch{J @{k='res';id=$id;rc=4;hr=(HR $_);msg=[string]$_.Exception.Message}}
}
J @{k='end';rb=$rb}
}catch{J @{k='err';hr=(HR $_);msg=[string]$_.Exception.Message}}
`

const wuHistPS = wuPSHead + `try{
$s=New-Object -ComObject Microsoft.Update.Session
$q=$s.CreateUpdateSearcher()
$t=[int]$q.GetTotalHistoryCount()
$n=[Math]::Min($t,[int]$env:WU_N)
if($n -gt 0){foreach($h in $q.QueryHistory(0,$n)){
J @{k='h';d=$h.Date.ToUniversalTime().ToString('o');t=[string]$h.Title;rc=[int]$h.ResultCode;hr=('0x{0:X8}' -f [int]$h.HResult);op=[int]$h.Operation}
}}
J @{k='done';n=$n}
}catch{J @{k='err';hr=(HR $_);msg=[string]$_.Exception.Message}}
`

const wuInfoPS = `$ErrorActionPreference='SilentlyContinue'
[Console]::OutputEncoding=[Text.Encoding]::UTF8
$c=Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'
$n=(Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\NET Framework Setup\NDP\v4\Full').Release
$d=Get-MpComputerStatus
$ux=Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\WindowsUpdate\UX\Settings'
$wv=(Get-ItemProperty 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}').pv
$eg=(Get-ItemProperty 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{56EB18F8-B008-4CBD-B6D2-8C97FE7E9062}').pv
$st=''
if($d -and $d.AntivirusSignatureLastUpdated){$st=$d.AntivirusSignatureLastUpdated.ToUniversalTime().ToString('o')}
$o=@{pn=[string]$c.ProductName;dv=[string]$c.DisplayVersion;bld=[string]$c.CurrentBuild;ubr=[string]$c.UBR;ed=[string]$c.EditionID;inst=[int64]$c.InstallDate;net=[int]$n;ps=$PSVersionTable.PSVersion.ToString();wv2=[string]$wv;edge=[string]$eg;pause=[string]$ux.PauseUpdatesExpiryTime
def=@{ok=[bool]$d;rt=[bool]$d.RealTimeProtectionEnabled;eng=[string]$d.AMEngineVersion;av=[string]$d.AMProductVersion;sig=[string]$d.AntivirusSignatureVersion;sigt=$st}}
[Console]::Out.WriteLine(($o|ConvertTo-Json -Depth 3 -Compress))
`

const wuPauseKey = `HKLM:\SOFTWARE\Microsoft\WindowsUpdate\UX\Settings`

const wuPausePS = wuPSHead + `try{
$k='` + wuPauseKey + `'
if(-not(Test-Path $k)){New-Item -Path $k -Force|Out-Null}
foreach($n in 'PauseUpdatesStartTime','PauseFeatureUpdatesStartTime','PauseQualityUpdatesStartTime'){Set-ItemProperty -Path $k -Name $n -Value $env:WU_START -Type String}
foreach($n in 'PauseUpdatesExpiryTime','PauseFeatureUpdatesEndTime','PauseQualityUpdatesEndTime'){Set-ItemProperty -Path $k -Name $n -Value $env:WU_END -Type String}
J @{k='ok'}
}catch{J @{k='err';hr=(HR $_);msg=[string]$_.Exception.Message}}
`

const wuResumePS = wuPSHead + `try{
$k='` + wuPauseKey + `'
foreach($n in 'PauseUpdatesStartTime','PauseUpdatesExpiryTime','PauseFeatureUpdatesStartTime','PauseFeatureUpdatesEndTime','PauseQualityUpdatesStartTime','PauseQualityUpdatesEndTime'){Remove-ItemProperty -Path $k -Name $n -ErrorAction SilentlyContinue}
J @{k='ok'}
}catch{J @{k='err';hr=(HR $_);msg=[string]$_.Exception.Message}}
`

type wuEv struct {
	K   string `json:"k"`
	ID  string `json:"id"`
	T   string `json:"t"`
	KB  string `json:"kb"`
	Sz  int64  `json:"sz"`
	Drv bool   `json:"drv"`
	Opt bool   `json:"opt"`
	Rb  bool   `json:"rb"`
	I   int    `json:"i"`
	N   int    `json:"n"`
	Rc  int    `json:"rc"`
	Hr  string `json:"hr"`
	Msg string `json:"msg"`
	P   string `json:"p"`
	D   string `json:"d"`
	Op  int    `json:"op"`
}

func wuParseLine(line string) (wuEv, bool) {
	line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
	if !strings.HasPrefix(line, "{") {
		return wuEv{}, false
	}
	var e wuEv
	if json.Unmarshal([]byte(line), &e) != nil || e.K == "" {
		return wuEv{}, false
	}
	return e, true
}

var (
	wuKBParen = regexp.MustCompile(`\s*\(KB\d{5,8}\)`)
	wuKBRe    = regexp.MustCompile(`KB(\d{5,8})`)
	wuArchRe  = regexp.MustCompile(`\s+(for|для)\s+(x64|x86|ARM64)(-based|-)?[^,()]*`)
	wuSpaceRe = regexp.MustCompile(`\s+`)
	wuGUIDRe  = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
)

func wuKBOf(kb, title string) string {
	if kb = strings.TrimSpace(kb); kb != "" && strings.Trim(kb, "0123456789") == "" {
		return "KB" + kb
	}
	if m := wuKBRe.FindString(title); m != "" {
		return m
	}
	return ""
}

func wuShortTitle(t string, n int) string {
	t = wuKBParen.ReplaceAllString(t, "")
	t = wuArchRe.ReplaceAllString(t, "")
	t = strings.TrimSpace(wuSpaceRe.ReplaceAllString(t, " "))
	return trunc(t, n)
}

func wuSize(b int64) string {
	switch {
	case b <= 0:
		return "? MB"
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%d MB", (b+(1<<19))>>20)
	default:
		return fmt.Sprintf("%d KB", max((b+512)>>10, 1))
	}
}

func wuClock(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func wuNetVer(rel int) string {
	for _, m := range [...]struct {
		min int
		v   string
	}{{533320, "4.8.1"}, {528040, "4.8"}, {461808, "4.7.2"}, {461308, "4.7.1"}, {460798, "4.7"},
		{394802, "4.6.2"}, {394254, "4.6.1"}, {393295, "4.6"}, {379893, "4.5.2"}, {378675, "4.5.1"}, {378389, "4.5"}} {
		if rel >= m.min {
			return m.v
		}
	}
	return ""
}

func wuIsWin11(build string) bool {
	n, _ := strconv.Atoi(strings.TrimSpace(build))
	return n >= 22000
}

func wuWinName(pn, dv, build, edition string) string {
	if pn = strings.TrimSpace(pn); pn == "" {
		pn = "Windows"
		if edition != "" {
			pn += " " + edition
		}
	}
	if wuIsWin11(build) {
		pn = strings.Replace(pn, "Windows 10", "Windows 11", 1)
	}
	if dv = strings.TrimSpace(dv); dv != "" {
		pn += " " + dv
	}
	return pn
}

func wuHRKey(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if v, err := strconv.ParseInt(s, 10, 64); err == nil && (v < 0 || strings.HasPrefix(s, "-")) {
		s = fmt.Sprintf("%08X", uint32(v))
	}
	s = strings.TrimPrefix(s, "0X")
	if len(s) < 8 && s != "" {
		s = strings.Repeat("0", 8-len(s)) + s
	}
	return s
}

var wuHRText = map[string]string{
	"80070005": "no administrator rights",
	"80240020": "nobody is signed in to Windows on the PC",
	"80246017": "the user has no rights to install",
	"8024000B": "cancelled",
	"80242014": "a restart is needed first",
	"80240024": "no applicable updates",
	"80240022": "the update is not available",
	"80072EE2": "cannot reach Microsoft",
	"80072EFD": "cannot reach Microsoft",
	"80072EE7": "cannot reach Microsoft",
	"80070BC9": "a restart is needed",
	"80073712": "Windows files are corrupted",
	"80070070": "not enough disk space",
	"8024402C": "could not reach the update server",
	"80244022": "the update server is busy",
	"800F0922": "could not update components",
	"80070643": "installer error",
	"80248007": "update files are missing",
	"80070422": "the Windows Update service is turned off",
}

func wuErrText(hr, msg string) string {
	k := wuHRKey(hr)
	if t := wuHRText[k]; t != "" {
		return t
	}
	if k == "" || k == "00000000" {
		return trunc(strings.TrimSpace(msg), 60)
	}
	return "code 0x" + k
}

func wuInstallEnv(ids []string) (map[string]string, error) {
	var ok []string
	seen := map[string]bool{}
	for _, id := range ids {
		if !wuGUIDRe.MatchString(id) {
			return nil, errors.New("invalid update id")
		}
		if l := strings.ToLower(id); !seen[l] {
			seen[l] = true
			ok = append(ok, l)
		}
	}
	if len(ok) == 0 {
		return nil, errors.New("nothing to install")
	}
	return map[string]string{"WU_IDS": strings.Join(ok, ",")}, nil
}

type wuUpd struct {
	ID, Title, KB string
	Size          int64
	Drv, Opt      bool
	Sel           bool
}

func wuLabel(u wuUpd) string {
	mark := "⬜ "
	if u.Sel {
		mark = "✅ "
	}
	suf := ""
	if u.KB != "" {
		suf = " (" + u.KB + ")"
	}
	suf += ", " + wuSize(u.Size)
	switch {
	case u.Drv:
		suf += ", driver"
	case u.Opt:
		suf += ", opt."
	}
	room := max(wuLabelMax-utf8.RuneCountInString(mark+suf), 12)
	return mark + wuShortTitle(u.Title, room) + suf
}

type wuHist struct {
	At       time.Time
	Title    string
	KB       string
	Rc, Op   int
	Hr       string
	ShortErr string
}

func wuHistLine(h wuHist) string {
	m := map[int]string{2: "✔", 3: "⚠️", 4: "✖", 5: "⏹"}[h.Rc]
	if m == "" {
		m = "▫️"
	}
	if h.Op == 2 {
		m += "↩"
	}
	s := h.At.Local().Format("02.01.06") + " " + m + " "
	if h.KB != "" {
		s += h.KB + ", "
	}
	s += wuShortTitle(h.Title, 30)
	if h.Rc >= 3 && h.Rc != 5 {
		if e := wuErrText(h.Hr, ""); e != "" {
			s += " — " + e
		}
	}
	return s
}

type wuInfo struct {
	PN    string `json:"pn"`
	DV    string `json:"dv"`
	Bld   string `json:"bld"`
	UBR   string `json:"ubr"`
	Ed    string `json:"ed"`
	Inst  int64  `json:"inst"`
	Net   int    `json:"net"`
	PS    string `json:"ps"`
	WV2   string `json:"wv2"`
	Edge  string `json:"edge"`
	Pause string `json:"pause"`
	Def   struct {
		OK   bool   `json:"ok"`
		RT   bool   `json:"rt"`
		Eng  string `json:"eng"`
		AV   string `json:"av"`
		Sig  string `json:"sig"`
		SigT string `json:"sigt"`
	} `json:"def"`
	Winget string `json:"-"`
}

func (i wuInfo) win() string {
	return wuWinName(i.PN, i.DV, i.Bld, i.Ed)
}

func (i wuInfo) build() string {
	if i.UBR != "" && i.UBR != "0" {
		return i.Bld + "." + i.UBR
	}
	return i.Bld
}

func (i wuInfo) paused(now time.Time) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(i.Pause))
	return t, err == nil && t.After(now)
}

type wuSaved struct {
	At  int64  `json:"at"`
	N   int    `json:"n"`
	Err string `json:"e,omitempty"`
}

type wuDoneT struct {
	Ok, Fail  int
	Lines     []string
	Reboot    bool
	ErrText   string
	Cancelled bool
}

var wu struct {
	mu       sync.Mutex
	busy     string
	phase    string
	cancel   context.CancelFunc
	res      []wuUpd
	gen      int
	haveRes  bool
	done     *wuDoneT
	info     *wuInfo
	infoAt   time.Time
	infoErr  string
	infoBusy bool
	hist     []wuHist
	histAt   time.Time
	histErr  string
	histBusy bool
}

func wuBegin(kind string) (context.Context, bool) {
	wu.mu.Lock()
	defer wu.mu.Unlock()
	if wu.busy != "" {
		return nil, false
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if kind == "install" {
		ctx, cancel = context.WithTimeout(context.Background(), 12*time.Hour)
	} else {
		ctx, cancel = context.WithTimeout(context.Background(), 3*time.Hour)
	}
	wu.busy, wu.phase, wu.cancel = kind, kind, cancel
	return ctx, true
}

func wuEnd() {
	wu.mu.Lock()
	if wu.cancel != nil {
		wu.cancel()
	}
	wu.busy, wu.phase, wu.cancel = "", "", nil
	wu.mu.Unlock()
}

func wuAdminHint() string {
	switch {
	case isElevated():
		return ""
	case adminMode():
		return "Admin mode is on, but the bot is running without admin rights: restart the bot (Settings → \"🛡 Admin\")."
	}
	return "Updates install only with administrator rights. Turn on Settings → \"🛡 Admin mode\"."
}

func wuViewer() bool { return roleOf(panelActor()) == roleViewer }

func wuRefreshPanel(key string) {
	handMu.Lock()
	defer handMu.Unlock()
	bgReady(key, "wu")
}

func wuAdopt(chatID, id int64, screen string) {
	handMu.Lock()
	old := actor
	actor = chatID
	text, rows := renderScreen(screen)
	actor = old
	handMu.Unlock()
	wuClaim(chatID, id, screen, text, kbJSON(rows))
}

func wuClaim(chatID, id int64, screen, text, kb string) {
	if id == 0 || !edit(chatID, id, text, kb) {
		if id = send(chatID, text, kb); id == 0 {
			return
		}
	}
	handMu.Lock()
	defer handMu.Unlock()
	if chatID != panelChat {
		panelStack = nil
	} else if !strings.HasPrefix(panelScreen, "wu") {
		panelPush(screen)
	}
	panelGen++
	panelMsg, panelChat, panelScreen, panelHash, panelPend, panelLate = id, chatID, screen, 0, false, ""
	panelOwn(chatID, id)
}

func progTicker(every time.Duration, f func()) (stop func()) {
	done, fin := make(chan struct{}), make(chan struct{})
	var once sync.Once
	safeGo(func() {
		defer close(fin)
		f()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				f()
			case <-done:
				return
			}
		}
	})
	return func() { once.Do(func() { close(done) }); <-fin }
}

func wuTicker(f func()) (stop func()) { return progTicker(2*time.Second, f) }

func wuLoadInfo() {
	wu.mu.Lock()
	if wu.infoBusy {
		wu.mu.Unlock()
		return
	}
	wu.infoBusy = true
	wu.mu.Unlock()
	safeGo(func() {
		var inf *wuInfo
		errT := ""
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		err := wuRunFn(ctx, wuInfoPS, nil, func(l string) {
			var x wuInfo
			if s := strings.TrimSpace(strings.TrimPrefix(l, "\ufeff")); strings.HasPrefix(s, "{") && json.Unmarshal([]byte(s), &x) == nil {
				inf = &x
			}
		})
		cancel()
		if inf != nil {
			inf.Winget = wuWingetVersion()
		} else if err != nil {
			errT = err.Error()
		} else {
			errT = "no data"
		}
		wu.mu.Lock()
		wu.info, wu.infoErr, wu.infoAt, wu.infoBusy = inf, errT, time.Now(), false
		wu.mu.Unlock()
		wuRefreshPanel("wu.i")
	})
}

func wuInfoGet() (inf wuInfo, errT string, ready bool) {
	wu.mu.Lock()
	cur, at, e, busy := wu.info, wu.infoAt, wu.infoErr, wu.infoBusy
	wu.mu.Unlock()
	if at.IsZero() || time.Since(at) > wuInfoTTL {
		wuLoadInfo()
		if cur == nil {
			return wuInfo{}, "", false
		}
	}
	if cur == nil {
		if busy {
			return wuInfo{}, "", false
		}
		return wuInfo{}, e, true
	}
	return *cur, "", true
}

func wuInfoReset() {
	wu.mu.Lock()
	wu.infoAt = time.Time{}
	wu.mu.Unlock()
}

func wuLoadHist() {
	wu.mu.Lock()
	if wu.histBusy {
		wu.mu.Unlock()
		return
	}
	wu.histBusy = true
	wu.mu.Unlock()
	safeGo(func() {
		var hs []wuHist
		errT := ""
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := wuRunFn(ctx, wuHistPS, map[string]string{"WU_N": strconv.Itoa(wuHistN)}, func(l string) {
			e, ok := wuParseLine(l)
			switch {
			case !ok:
			case e.K == "h":
				t, _ := time.Parse(time.RFC3339Nano, e.D)
				hs = append(hs, wuHist{At: t, Title: e.T, KB: wuKBOf("", e.T), Rc: e.Rc, Op: e.Op, Hr: e.Hr})
			case e.K == "err":
				errT = wuErrText(e.Hr, e.Msg)
			}
		})
		cancel()
		if err != nil && errT == "" {
			errT = err.Error()
		}
		wu.mu.Lock()
		wu.hist, wu.histErr, wu.histAt, wu.histBusy = hs, errT, time.Now(), false
		wu.mu.Unlock()
		wuRefreshPanel("wu.h")
	})
}

func wuWingetVersion() string {
	out, _ := apWGRun(15*time.Second, "--version")
	v := strings.TrimSpace(out)
	if v == "" || strings.ContainsAny(v, "\r\n ") {
		return ""
	}
	return v
}

func wuScreen(arg string) (string, kbRows) {
	sub, rest, _ := strings.Cut(arg, ":")
	switch sub {
	case "r":
		n, _ := strconv.Atoi(rest)
		return wuResScreen(n)
	case "h":
		n, _ := strconv.Atoi(rest)
		return wuHistScreen(n)
	case "v":
		return wuVerScreen()
	case "d":
		return wuDefScreen()
	case "done":
		return wuDoneScreen()
	}
	return wuMainScreen()
}

func wuPendingReboot() (state, why string) {
	r := invPendingReboot()
	var real []string
	maybe := false
	for _, s := range r {
		if s == "pending file rename" {
			maybe = true
		} else {
			real = append(real, s)
		}
	}
	switch {
	case len(real) > 0:
		return "yes", strings.Join(real, ", ")
	case maybe:
		return "maybe", "pending file rename"
	}
	return "no", ""
}

func wuMainScreen() (string, kbRows) {
	inf, errT, ready := wuInfoGet()
	var b strings.Builder
	switch {
	case ready && errT == "":
		b.WriteString("🪟 <b>" + esc(inf.win()))
		if inf.Bld != "" {
			b.WriteString(", build " + esc(inf.build()))
		}
		b.WriteString("</b>")
	case !ready:
		b.WriteString("🪟 <b>Windows updates</b>" + bgWaitText)
		bgLoading("wu.i", "wu", "🪟 <b>Windows updates</b>")
	default:
		b.WriteString("🪟 <b>Windows updates</b>\n<i>Could not read the version: " + esc(trunc(errT, 80)) + "</i>")
	}
	b.WriteString("\n\n<b>Status</b>")
	var sv wuSaved
	if stateGet("wu", &sv) && sv.At > 0 {
		at := time.Unix(sv.At, 0).Format("02.01 15:04")
		switch {
		case sv.Err != "":
			b.WriteString("\n🔍 Check " + at + ": ❌ " + esc(sv.Err))
		case sv.N == 0:
			b.WriteString("\n🔍 Check " + at + ": ✅ everything is up to date")
		default:
			b.WriteString(fmt.Sprintf("\n🔍 Check %s: %d found", at, sv.N))
		}
	} else {
		b.WriteString("\n🔍 Not checked yet. Tap \"Check\": it runs in the background.")
	}
	rbState, why := wuPendingReboot()
	switch rbState {
	case "yes":
		b.WriteString("\n♻️ Restart required (" + esc(why) + ")")
	case "maybe":
		b.WriteString("\n♻️ A restart may be required (" + esc(why) + ")")
	default:
		b.WriteString("\n♻️ No restart required")
	}
	pauseOn := false
	if ready {
		if t, ok := inf.paused(time.Now()); ok {
			pauseOn = true
			b.WriteString("\n⏸ Updates paused until " + t.Local().Format("02.01.2006"))
		}
	}
	if h := wuAdminHint(); h != "" && !wuViewer() {
		b.WriteString("\n\n🛡 " + esc(h))
	}
	if ready && errT == "" && !wuIsWin11(inf.Bld) && inf.Bld != "" && time.Now().After(time.Date(2025, 10, 14, 0, 0, 0, 0, time.UTC)) {
		b.WriteString("\n\nℹ️ Since 14 Oct 2025, Windows 10 no longer receives free security updates. Consider upgrading to Windows 11 or enrolling in the ESU program.")
	}
	var rows kbRows
	if !wuViewer() {
		wu.mu.Lock()
		have, n, busy := wu.haveRes, len(wu.res), wu.busy
		wu.mu.Unlock()
		if busy != "" {
			b.WriteString("\n\n⏳ An operation is in progress. See its message above.")
		}
		rows = append(rows, []map[string]string{btn("🔍 Check for updates", "wu:chk")})
		if have && n > 0 {
			rows = append(rows, []map[string]string{btn(fmt.Sprintf("📋 Found (%d)", n), "p:wu:r")})
		}
	}
	rows = append(rows,
		[]map[string]string{btn("📜 History", "p:wu:h"), btn("🧩 Versions", "p:wu:v")},
		[]map[string]string{btn("🛡 Defender", "p:wu:d"), btn("📦 Apps", "p:ap:wl:u:0")})
	if !wuViewer() {
		if pauseOn {
			rows = append(rows, []map[string]string{btn("▶ Resume updates", "wu:pr")})
		} else {
			rows = append(rows, []map[string]string{btn("⏸ Pause 7 days", "wu:pz")})
			b.WriteString("\n\n<i>Pausing edits undocumented registry keys and may not work on some Windows versions.</i>")
		}
		if rbState != "no" {
			rows = append(rows, []map[string]string{btn("🔄 Restart", "wu:rb")})
		}
	}
	return b.String(), append(rows, nav("wu"))
}

func wuSelCount() (n int, size int64) {
	for _, u := range wu.res {
		if u.Sel {
			n++
			size += u.Size
		}
	}
	return
}

func wuResScreen(page int) (string, kbRows) {
	wu.mu.Lock()
	defer wu.mu.Unlock()
	if !wu.haveRes {
		return "🔍 The update list has not been retrieved yet. Tap \"Check for updates\" on the main screen.", kbRows{{btn("🔍 Check", "wu:chk")}, nav("wu")}
	}
	if len(wu.res) == 0 {
		return "✅ <b>Everything is up to date.</b> There are no new Windows updates.", kbRows{nav("wu")}
	}
	pages, page := prPages(len(wu.res), page)
	sel, size := wuSelCount()
	var b strings.Builder
	fmt.Fprintf(&b, "🔍 <b>Found: %d</b>\nSelected: %d (≈ %s)", len(wu.res), sel, wuSize(size))
	var rows kbRows
	if wuViewer() {
		for _, u := range wu.res {
			b.WriteString("\n• " + esc(wuLabel(wuUpd{Title: u.Title, KB: u.KB, Size: u.Size, Drv: u.Drv, Opt: u.Opt})))
		}
		return b.String(), kbRows{nav("wu:r")}
	}
	b.WriteString("\n\nTap a row to select or clear it.")
	for i := page * wuResPerPage; i < min((page+1)*wuResPerPage, len(wu.res)); i++ {
		rows = append(rows, []map[string]string{btn(wuLabel(wu.res[i]), fmt.Sprintf("wu:t:%d:%d", i, wu.gen))})
	}
	if pages > 1 {
		rows = append(rows, []map[string]string{btn("‹", "p:wu:r:"+strconv.Itoa(max(page-1, 0))),
			btn(fmt.Sprintf("%d/%d", page+1, pages), "p:noop"), btn("›", "p:wu:r:"+strconv.Itoa(min(page+1, pages-1)))})
	}
	rows = append(rows, []map[string]string{btn("☑ All", "wu:sa"), btn("☐ None", "wu:sn")})
	if sel > 0 {
		rows = append(rows, []map[string]string{btnStyle(fmt.Sprintf("⬇ Install (%d)", sel), "wu:i", "primary")})
	}
	if h := wuAdminHint(); h != "" {
		b.WriteString("\n\n🛡 " + esc(h))
	}
	return b.String(), append(rows, nav("wu:r:"+strconv.Itoa(page)))
}

func wuHistScreen(page int) (string, kbRows) {
	wu.mu.Lock()
	hs, at, errT, busy := wu.hist, wu.histAt, wu.histErr, wu.histBusy
	wu.mu.Unlock()
	if at.IsZero() || time.Since(at) > 2*time.Minute {
		wuLoadHist()
		if at.IsZero() || busy {
			bgLoading("wu.h", "wu:h", "📜 <b>Update history</b>")
			return "📜 <b>Update history</b>" + bgWaitText, kbRows{nav("wu:h")}
		}
	}
	switch {
	case errT != "":
		return "📜 <b>Update history</b>\n❌ " + esc(trunc(errT, 100)), kbRows{nav("wu:h")}
	case len(hs) == 0:
		return "📜 <b>Update history</b>\nThe log is empty.", kbRows{nav("wu:h")}
	}
	return wuHistPage(hs, page)
}

func wuHistPage(hs []wuHist, page int) (string, kbRows) {
	pages := max((len(hs)+wuHistPer-1)/wuHistPer, 1)
	page = min(max(page, 0), pages-1)
	var b strings.Builder
	fmt.Fprintf(&b, "📜 <b>Update history</b> (last %d)\n\n<b>Marks</b>\n• ✔ done\n• ⚠️ with errors\n• ✖ failed\n• ⏹ cancelled\n• ↩ uninstalled", len(hs))
	for i := page * wuHistPer; i < min((page+1)*wuHistPer, len(hs)); i++ {
		b.WriteString("\n\n" + esc(wuHistLine(hs[i])))
	}
	var rows kbRows
	if pages > 1 {
		rows = append(rows, pagerRow("p:wu:h", page, pages))
	}
	return b.String(), append(rows, nav("wu:h:"+strconv.Itoa(page)))
}

func wuDefLine(i wuInfo, now time.Time) string {
	if !i.Def.OK {
		return "not found or unavailable"
	}
	s := "signatures " + esc(i.Def.Sig)
	if t, ok := syParseT(i.Def.SigT); ok {
		s += ", updated " + pcAgo(int64(now.Sub(t)/time.Second))
		if now.Sub(t) > 72*time.Hour {
			s += " ⚠️ long ago"
		}
	}
	return s
}

func wuLoading(title string, screen string) (string, kbRows) {
	bgLoading("wu.i", screen, title)
	return title + bgWaitText, kbRows{nav(screen)}
}

func wuVerScreen() (string, kbRows) {
	i, errT, ready := wuInfoGet()
	if !ready {
		return wuLoading("🧩 <b>Versions</b>", "wu:v")
	}
	if errT != "" {
		return "🧩 <b>Versions</b>\n❌ " + esc(trunc(errT, 100)), kbRows{nav("wu:v")}
	}
	var b strings.Builder
	b.WriteString("🧩 <b>Versions</b>\n\n<b>Windows:</b> " + esc(i.win()) + ", build " + esc(i.build()))
	if i.Inst > 0 {
		b.WriteString("\nInstalled: " + time.Unix(i.Inst, 0).Format("02.01.2006"))
	}
	if v := wuNetVer(i.Net); v != "" {
		b.WriteString("\n<b>.NET Framework:</b> " + v)
	}
	b.WriteString("\n<b>PowerShell:</b> " + esc(i.PS))
	b.WriteString("\n<b>Defender:</b> " + esc(i.Def.AV))
	if i.Def.Eng != "" {
		b.WriteString(", engine " + esc(i.Def.Eng))
	}
	b.WriteString("\n" + wuDefLine(i, time.Now()))
	b.WriteString("\n<b>RemoTool:</b> " + esc(version))
	if i.Winget != "" {
		b.WriteString("\n<b>winget:</b> " + esc(i.Winget))
	}
	if i.Edge != "" {
		b.WriteString("\n<b>Edge:</b> " + esc(i.Edge))
	}
	if i.WV2 != "" {
		b.WriteString("\n<b>WebView2:</b> " + esc(i.WV2))
	}
	var rows kbRows
	if !wuViewer() {
		rows = append(rows, []map[string]string{btn("🛡 Update signatures", "wu:sig")})
	}
	rows = append(rows, []map[string]string{btn("🧾 PC inventory", "p:sy:inv")})
	return b.String(), append(rows, nav("wu:v"))
}

func wuDefScreen() (string, kbRows) {
	i, errT, ready := wuInfoGet()
	if !ready {
		return wuLoading("🛡 <b>Defender</b>", "wu:d")
	}
	if errT != "" {
		return "🛡 <b>Defender</b>\n❌ " + esc(trunc(errT, 100)), kbRows{nav("wu:d")}
	}
	var b strings.Builder
	b.WriteString("🛡 <b>Defender</b>\n\n" + wuDefLine(i, time.Now()))
	if i.Def.OK {
		b.WriteString("\nEngine: " + esc(i.Def.Eng) + "\nClient: " + esc(i.Def.AV))
		b.WriteString("\nReal-time protection: " + map[bool]string{true: "on ✅", false: "off ⚠️"}[i.Def.RT])
	}
	var rows kbRows
	if !wuViewer() {
		rows = append(rows, []map[string]string{btn("🛡 Update signatures", "wu:sig")})
		if h := wuAdminHint(); h != "" {
			b.WriteString("\n\n🛡 " + esc(h))
		}
	}
	rows = append(rows, []map[string]string{btn("🛡 Windows security", "p:sy:sec")})
	return b.String(), append(rows, nav("wu:d"))
}

func wuDoneScreen() (string, kbRows) {
	wu.mu.Lock()
	d := wu.done
	wu.mu.Unlock()
	if d == nil {
		return "Nothing has been installed yet.", kbRows{nav("wu")}
	}
	var b strings.Builder
	switch {
	case d.ErrText != "":
		b.WriteString("❌ <b>Installation failed</b>\n" + esc(d.ErrText))
	case d.Cancelled:
		b.WriteString("⏹ <b>Stopped</b>")
	case d.Fail == 0:
		fmt.Fprintf(&b, "✅ <b>Done: %d installed</b>", d.Ok)
	default:
		fmt.Fprintf(&b, "⚠️ <b>%d installed, %d failed</b>", d.Ok, d.Fail)
	}
	for _, l := range d.Lines {
		b.WriteString("\n" + esc(l))
	}
	var rows kbRows
	if d.Reboot {
		b.WriteString("\n\n♻️ A restart is required for the updates to take effect.")
		if !wuViewer() {
			rows = append(rows,
				[]map[string]string{btnStyle("🔄 Restart now", "wu:rb", "danger")},
				[]map[string]string{btn("⏰ In 1 h", "wu:rb1"), btn("⏹ Cancel", "wu:rbx")})
		}
	}
	return b.String(), append(rows, nav("wu:done"))
}

func wuButton(chatID int64, rest string) string {
	act, arg, _ := strings.Cut(rest, ":")
	switch act {
	case "chk":
		wu.mu.Lock()
		busy := wu.busy
		wu.mu.Unlock()
		if busy != "" {
			return "Busy: wait for the current operation to finish"
		}
		who := wuActor()
		safeGo(func() { wuCheck(chatID, who) })
		return "Searching for updates..."
	case "stop":
		wu.mu.Lock()
		defer wu.mu.Unlock()
		if wu.busy == "" || wu.cancel == nil {
			return "Nothing to stop"
		}
		if wu.phase == "install" {
			return "The installation cannot be safely interrupted. Wait for it to finish"
		}
		wu.cancel()
		return "Stopping..."
	case "t", "sa", "sn":
		wu.mu.Lock()
		page := 0
		switch act {
		case "t":
			ix, gen, _ := strings.Cut(arg, ":")
			i, err := strconv.Atoi(ix)
			if err != nil || i < 0 || i >= len(wu.res) || gen != strconv.Itoa(wu.gen) {
				wu.mu.Unlock()
				return "The list is outdated. Run the check again"
			}
			wu.res[i].Sel = !wu.res[i].Sel
			page = i / wuResPerPage
		default:
			for i := range wu.res {
				wu.res[i].Sel = act == "sa"
			}
		}
		wu.mu.Unlock()
		showPanel(chatID, "wu:r:"+strconv.Itoa(page))
		return ""
	case "i":
		return wuInstallAsk(chatID)
	case "pz", "pr":
		return wuPause(chatID, act == "pz")
	case "sig":
		return wuSigStart(chatID)
	case "rb":
		powerConfirm(chatID, "reboot", "")
	case "rb1":
		powerConfirm(chatID, "reboot", "1h")
	case "rbx":
		return abortPower()
	}
	return ""
}

func wuNeedAdmin() string {
	if isElevated() {
		return ""
	}
	return "Administrator rights are required: Settings → \"🛡 Admin\""
}

func wuCheck(chatID, who int64) {
	ctx, ok := wuBegin("search")
	if !ok {
		return
	}
	defer wuEnd()
	stopKB := kbJSON(kbRows{{btn("⏹ Stop", "wu:stop")}})
	t0 := time.Now()
	id := send(chatID, "⏳ Searching for updates... 0:00", stopKB)
	stop := wuTicker(func() {
		editLater(chatID, id, "⏳ Searching for updates... "+wuClock(time.Since(t0))+"\n<i>Windows is querying Microsoft. It runs in the background.</i>", stopKB)
	})
	var ups []wuUpd
	errT := ""
	err := wuRunFn(ctx, wuSearchPS, nil, func(l string) {
		e, ok := wuParseLine(l)
		switch {
		case !ok:
		case e.K == "u":
			ups = append(ups, wuUpd{ID: e.ID, Title: e.T, KB: wuKBOf(e.KB, e.T), Size: e.Sz, Drv: e.Drv, Opt: e.Opt, Sel: !e.Drv && !e.Opt})
		case e.K == "err":
			errT = wuErrText(e.Hr, e.Msg)
		}
	})
	stop()
	if ctx.Err() == context.Canceled {
		wuFinish(chatID, id, "⏹ Search stopped.", kbRows{nav("wu")})
		return
	}
	if err != nil && errT == "" {
		errT = trunc(err.Error(), 80)
	}
	wu.mu.Lock()
	if errT == "" {
		wu.res, wu.haveRes = ups, true
		wu.gen++
	}
	wu.mu.Unlock()
	statePut("wu", wuSaved{At: time.Now().Unix(), N: len(ups), Err: errT})
	auditf(who, "updates: search", fmt.Sprintf("%d, %s", len(ups), errT))
	if errT != "" {
		wuFinish(chatID, id, "❌ <b>The check failed</b>\n"+esc(errT), kbRows{{btn("🔍 Retry", "wu:chk")}, nav("wu")})
		return
	}
	wuAdopt(chatID, id, "wu:r")
}

func wuActor() int64 { return actor }

func wuFinish(chatID, id int64, html string, rows kbRows) {
	wuClaim(chatID, id, "wu", html, kbJSON(rows))
}

func wuInstallAsk(chatID int64) string {
	if h := wuNeedAdmin(); h != "" {
		return h
	}
	return wuAskSelected(chatID)
}

func wuAskSelected(chatID int64) string {
	wu.mu.Lock()
	n, size := wuSelCount()
	busy := wu.busy
	var ids []string
	titles := map[string]string{}
	for _, u := range wu.res {
		if u.Sel {
			ids = append(ids, u.ID)
			titles[strings.ToLower(u.ID)] = wuShortTitle(u.Title, 28)
		}
	}
	wu.mu.Unlock()
	switch {
	case busy != "":
		return "Busy: wait for the current operation to finish"
	case n == 0:
		return "Select updates first"
	}
	askConfirm(chatID, fmt.Sprintf("Install %d %s (≈ %s)?\n\nThis can take a long time and will load the PC.\nThe installation cannot be stopped.\nA restart may be required: I will ask.",
		n, map[bool]string{true: "update", false: "updates"}[n == 1], wuSize(size)), func() { who := wuActor(); safeGo(func() { wuInstall(chatID, who, ids, titles) }) })
	return ""
}

func wuInstall(chatID, who int64, ids []string, titles map[string]string) {
	env, err := wuInstallEnv(ids)
	if err != nil {
		post(chatID, "❌ "+esc(err.Error()), "")
		return
	}
	ctx, ok := wuBegin("install")
	if !ok {
		post(chatID, "Busy: wait for the current operation to finish", "")
		return
	}
	wu.mu.Lock()
	wu.phase = "search"
	wu.mu.Unlock()
	defer wuEnd()
	auditf(who, "updates: install", strconv.Itoa(len(ids)))
	t0 := time.Now()
	var mu sync.Mutex
	phase, cur, num, tot := "search", "", 0, len(ids)
	var lines []string
	d := &wuDoneT{}
	render := func() (string, string) {
		mu.Lock()
		defer mu.Unlock()
		head := "⏳ Searching for updates..."
		kb := kbJSON(kbRows{{btn("⏹ Stop", "wu:stop")}})
		switch phase {
		case "download":
			head = fmt.Sprintf("⬇ Downloading %d/%d", num, tot)
		case "install":
			head = fmt.Sprintf("⚙️ Installing %d/%d", num, tot)
			kb = ""
		}
		t := head + ", " + wuClock(time.Since(t0))
		if cur != "" {
			t += "\n<i>" + esc(cur) + "</i>"
		}
		if phase == "install" {
			t += "\n⚠️ Do not turn off or restart the PC."
		}
		from := max(len(lines)-8, 0)
		for _, l := range lines[from:] {
			t += "\n" + esc(l)
		}
		return t, kb
	}
	id := send(chatID, "⏳ Starting...", "")
	stop := wuTicker(func() {
		t, kb := render()
		editLater(chatID, id, t, kb)
	})
	endSeen := false
	err = wuRunFn(ctx, wuInstallPS, env, func(l string) {
		e, ok := wuParseLine(l)
		if !ok {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch e.K {
		case "dl":
			phase, num, tot, cur = "download", e.I, e.N, wuShortTitle(e.T, 40)
			wu.mu.Lock()
			wu.phase = "download"
			wu.mu.Unlock()
		case "in":
			phase, num, tot, cur = "install", e.I, e.N, wuShortTitle(e.T, 40)
			wu.mu.Lock()
			wu.phase = "install"
			wu.mu.Unlock()
		case "res":
			name := titles[strings.ToLower(e.ID)]
			if name == "" {
				name = "update"
			}
			if e.Rc == 2 || e.Rc == 3 {
				d.Ok++
				lines = append(lines, "✔ "+name)
				wuDropInstalled(e.ID)
			} else {
				d.Fail++
				why := wuErrText(e.Hr, e.Msg)
				if why == "" {
					why = "failure"
				}
				lines = append(lines, "✖ "+name+" — "+trunc(why, 40))
			}
			if e.Rb {
				d.Reboot = true
			}
		case "end":
			endSeen = true
			d.Reboot = d.Reboot || e.Rb
		case "err":
			d.ErrText = wuErrText(e.Hr, e.Msg)
		}
	})
	stop()
	mu.Lock()
	d.Lines = append([]string(nil), lines...)
	if ctx.Err() == context.Canceled {
		d.Cancelled = true
	} else if err != nil && d.ErrText == "" && !endSeen {
		d.ErrText = trunc(err.Error(), 80)
	}
	mu.Unlock()
	wu.mu.Lock()
	wu.done = d
	wu.mu.Unlock()
	wuInfoReset()
	auditf(who, "updates: install", fmt.Sprintf("ok %d, errors %d", d.Ok, d.Fail))
	wuAdopt(chatID, id, "wu:done")
}

func wuDropInstalled(id string) {
	wu.mu.Lock()
	defer wu.mu.Unlock()
	for i, u := range wu.res {
		if strings.EqualFold(u.ID, id) {
			wu.res = append(wu.res[:i], wu.res[i+1:]...)
			wu.gen++
			return
		}
	}
}

func wuPause(chatID int64, on bool) string {
	if h := wuNeedAdmin(); h != "" {
		return h
	}
	env, script := map[string]string(nil), wuResumePS
	if on {
		now := time.Now().UTC()
		const f = "2006-01-02T15:04:05Z"
		env, script = map[string]string{"WU_START": now.Format(f), "WU_END": now.Add(7 * 24 * time.Hour).Format(f)}, wuPausePS
	}
	who := wuActor()
	safeGo(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		errT := ""
		err := wuRunFn(ctx, script, env, func(l string) {
			if e, ok := wuParseLine(l); ok && e.K == "err" {
				errT = wuErrText(e.Hr, e.Msg)
			}
		})
		if err != nil && errT == "" {
			errT = trunc(err.Error(), 80)
		}
		auditf(who, "updates: pause", map[bool]string{true: "on", false: "cleared"}[on]+" "+errT)
		wuInfoReset()
		if errT != "" {
			post(chatID, "❌ Failed: "+esc(errT), "")
		}
		wuRefreshPanel("")
	})
	return map[bool]string{true: "Pausing updates for 7 days...", false: "Resuming updates..."}[on]
}

func wuSigStart(chatID int64) string {
	if h := wuNeedAdmin(); h != "" {
		return h
	}
	if _, ok := wuBegin("sig"); !ok {
		return "Busy: wait for the current operation to finish"
	}
	safeGo(func() {
		defer wuEnd()
		id := send(chatID, "⏳ Updating Defender signatures...", "")
		code, out, err := syDefenderUpdate()
		res := "✅ <b>Defender signatures updated.</b>"
		if err != nil || code != 0 {
			res = "❌ <b>Could not update signatures</b>"
			if err != nil {
				res += "\n" + esc(trunc(err.Error(), 100))
			} else if t := strings.TrimSpace(out); t != "" {
				res += "\n<pre>" + esc(trunc(t, 300)) + "</pre>"
			}
		}
		wuInfoReset()
		wuFinish(chatID, id, res, kbRows{{btn("🛡 Defender", "p:wu:d")}, nav("wu")})
	})
	return "Updating..."
}

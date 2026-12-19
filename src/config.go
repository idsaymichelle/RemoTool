package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const cfgMagic = "RMTCFG1\x00"

type exeConfig struct {
	Token     string  `json:"t"`
	Users     []int64 `json:"u"`
	ApiID     int     `json:"ai,omitempty"`
	ApiHash   string  `json:"ah,omitempty"`
	StreamURL string  `json:"su,omitempty"`
	StreamKey string  `json:"sk,omitempty"`
	NoAuto    bool    `json:"na,omitempty"`

	Name     string `json:"n,omitempty"`
	Install  bool   `json:"in,omitempty"`
	PCName   string `json:"pn,omitempty"`
	Instance string `json:"ix,omitempty"`
	AutoLvl  int    `json:"al,omitempty"`
	AutoM    int    `json:"am,omitempty"`
	Admin    bool   `json:"ad,omitempty"`
}

var cfgKey = []byte("RemoTool/not-a-secret")

func cfgXor(b []byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[i] = b[i] ^ cfgKey[i%len(cfgKey)]
	}
	return out
}

func cfgPack(c exeConfig) []byte {
	j, _ := json.Marshal(c)
	b := cfgXor(j)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(j)))
	return append(b, cfgMagic...)
}

func cfgSplit(data []byte) ([]byte, *exeConfig) {
	n := len(data)
	if n < len(cfgMagic)+4 || string(data[n-len(cfgMagic):]) != cfgMagic {
		return data, nil
	}
	l := int(binary.LittleEndian.Uint32(data[n-len(cfgMagic)-4:]))
	start := n - len(cfgMagic) - 4 - l
	if l <= 0 || l > 1<<16 || start < 0 {
		return data, nil
	}
	var c exeConfig
	if json.Unmarshal(cfgXor(data[start:start+l]), &c) != nil {
		return data, nil
	}
	return data[:start], &c
}

var cfgExeFn = os.Executable

func cfgFromExe() *exeConfig {
	exe, err := cfgExeFn()
	if err != nil {
		return nil
	}
	return cfgFromPath(exe)
}

func cfgFromPath(exe string) *exeConfig {
	f, err := os.Open(exe)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	tail := min(fi.Size(), 70000)
	buf := make([]byte, tail)
	if _, err := f.ReadAt(buf, fi.Size()-tail); err != nil {
		return nil
	}
	_, c := cfgSplit(buf)
	return c
}

var (
	cfgEmbedded bool
	users       []int64
	apiID       int
	apiHash     string
	extraUsers  []int64
)

func parseIDs(s string) []int64 {
	var out []int64
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		if id, err := strconv.ParseInt(f, 10, 64); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	return out
}

func isUser(id int64) bool {
	if id == 0 {
		return false
	}
	for _, u := range users {
		if u == id {
			return true
		}
	}
	for _, u := range extraUsers {
		if u == id {
			return true
		}
	}
	return false
}

func cfgCarry(data []byte) []byte {
	prog, _ := cfgSplit(data)
	if !cfgEmbedded {
		return prog
	}
	return append(bytes.Clone(prog), cfgPack(cfgLiveSnap())...)
}

func cfgLiveSnap() exeConfig {
	c := cfgLiveBase()
	handMu.Lock()
	c.Token, c.Users, c.ApiID, c.ApiHash = token, append([]int64(nil), users...), apiID, apiHash
	c.StreamURL, c.StreamKey = streamURL, streamKey
	handMu.Unlock()
	return c
}

func cfgLiveBase() exeConfig {
	old := cfgFromExe()
	if exe, err := cfgExeFn(); old == nil && err == nil {
		old = cfgFromPath(exe + ".old")
	}
	var c exeConfig
	if old != nil {
		c = *old
	}
	return c
}

var (
	cfgOptOnce sync.Once
	cfgOptVal  exeConfig
)

func cfgOpt() exeConfig {
	cfgOptOnce.Do(func() {
		if c := cfgFromExe(); c != nil {
			cfgOptVal = *c
		}
	})
	return cfgOptVal
}

func cfgInst() string {
	if i := cfgOpt().Instance; i != "" {
		return "-" + i
	}
	return ""
}

func cfgPCName() string {
	if n := cfgOpt().PCName; n != "" {
		return n
	}
	return hostname()
}

func cfgAutoMask(c *exeConfig) asMask {
	switch {
	case c == nil:
		return 0
	case c.AutoM > 0:
		return asNormalize(asMask(c.AutoM - 1))
	case c.AutoLvl < 1 || c.AutoLvl > len(asLevels):
		if c != nil && c.NoAuto {
			return 0
		}
		return asAll
	case c.NoAuto:
		return 0
	}
	return asLevels[c.AutoLvl-1].mask
}

func cfgAutoSig(c *exeConfig) string {
	if c == nil {
		return ""
	}
	sig := fmt.Sprintf("%s|%s|%d|%t|%t", c.Name, c.Instance, c.AutoLvl, c.NoAuto, c.Install)
	if c.AutoM > 0 {
		sig += fmt.Sprintf("|%d", c.AutoM)
	}
	return sig
}

func cfgOutPath(exe string, c exeConfig, programs string) string {
	name := cfgDefName(c)
	dir := filepath.Dir(exe)
	if c.Install {
		dir = filepath.Join(programs, strings.TrimSuffix(name, filepath.Ext(name)))
	}
	if samePath(filepath.Join(dir, name), exe) {
		name = strings.TrimSuffix(name, filepath.Ext(name)) + "-2.exe"
	}
	return filepath.Join(dir, name)
}

func instPath(exe string, c exeConfig, programs string) string {
	name := cfgDefName(c)
	return filepath.Join(programs, strings.TrimSuffix(name, filepath.Ext(name)), name)
}

func cfgDefName(c exeConfig) string {
	if c.Name != "" {
		return c.Name
	}
	if c.Instance != "" {
		return "RemoTool-Bot-" + c.Instance + ".exe"
	}
	return cfgBotName
}

func instLegacyPath(c exeConfig, programs string) string {
	name := "RemoTool.exe"
	if c.Instance != "" {
		name = "RemoTool-" + c.Instance + ".exe"
	}
	return filepath.Join(programs, strings.TrimSuffix(name, filepath.Ext(name)), name)
}

const cfgBotName = "RemoTool-Bot.exe"

func cfgPrograms() string {
	d := os.Getenv("LOCALAPPDATA")
	if d == "" {
		if c, err := os.UserCacheDir(); err == nil {
			d = c
		}
	}
	return filepath.Join(d, "Programs")
}

func cfgWriteTo(c exeConfig, src, dst string) error {
	if c.Token == "" || len(c.Users) == 0 {
		return errors.New("no token or users")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	prog, _ := cfgSplit(data)
	pk := cfgPack(c)
	if len(pk) > 1<<16+len(cfgMagic)+4 {
		return errors.New("config too large (too many users)")
	}
	out := append(bytes.Clone(prog), pk...)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	old := dst + ".old"
	had := fileExists(dst)
	tmp := dst + ".new"
	if err := cfgWriteSynced(tmp, out); err != nil {
		os.Remove(tmp)
		return err
	}
	if had {
		if updLoad().Pending != "" && fileExists(old) {
			old += strconv.FormatInt(time.Now().Unix(), 10)
		} else if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
			old += strconv.FormatInt(time.Now().Unix(), 10)
		}
		if err := os.Rename(dst, old); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		if had {
			os.Rename(old, dst)
		}
		return err
	}
	if had && os.Remove(old) != nil {
		fileHide(old)
	}
	return nil
}

func cfgWriteSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func cfgStarter() {
	c := cfgOpt()
	sig := fmt.Sprintf("%t|0|", c.Admin)
	var prev string
	if stateGet("starter.sig", &prev) && prev == sig {
		return
	}
	statePut("starter.sig", sig)
	if c.Admin && !adminMode() {
		setSetting("admin.mode", "on")
		if !isElevated() {
			if relaunchAsAdmin() != nil {
				setSetting("admin.mode", "off")
			} else {
				exitBot()
			}
		}
	}
}

var cfgWriteMu sync.Mutex

func cfgKeysLoad() {
	var box string
	if !stateGet("cfg.keys", &box) {
		return
	}
	if k, ok := pcOpenKeys(box); ok && k.SV == 1 {
		handMu.Lock()
		apiID, apiHash, streamURL, streamKey = k.AI, k.AH, k.SU, k.SK
		handMu.Unlock()
	}
}

func cfgPersist() error {
	cfgWriteMu.Lock()
	defer cfgWriteMu.Unlock()
	handMu.Lock()
	id, hash, su, sk := apiID, apiHash, streamURL, streamKey
	handMu.Unlock()
	statePut("cfg.keys", pcSealKeys(pcKeys{SV: 1, SU: su, SK: sk, AI: id, AH: hash}))
	return nil
}

func envLines(old string, kv [][2]string) string {
	drop := map[string]bool{}
	for _, e := range kv {
		drop[e[0]] = true
	}
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(old, "\r\n", "\n"), "\n") {
		k, _, _ := strings.Cut(strings.TrimSpace(l), "=")
		if drop[strings.TrimSpace(k)] || (l == "" && len(out) == 0) {
			continue
		}
		out = append(out, l)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	for _, e := range kv {
		if e[1] != "" {
			out = append(out, e[0]+"="+e[1])
		}
	}
	return strings.Join(out, "\n") + "\n"
}

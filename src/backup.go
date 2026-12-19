package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	bkMagic     = "RMTBAK1\n"
	bkIter      = 600000
	bkMaxFile   = 4 << 20
	bkMinPass   = 8
	bkMinSecret = 12
	bkHdrLen    = len(bkMagic) + 4 + 16 + 12
	bkRestored  = "remotool.pre-restore.json"
)

var bkModules = []string{"macros", "watchdog", "ap", "checks"}

type bkPayload struct {
	rtExport
	Modules map[string]json.RawMessage `json:"modules,omitempty"`
	From    string                     `json:"from,omitempty"`
	Token   string                     `json:"token,omitempty"`
}

func bkSeal(plain []byte, pass string, iter int) ([]byte, error) {
	hdr := make([]byte, bkHdrLen)
	copy(hdr, bkMagic)
	binary.BigEndian.PutUint32(hdr[len(bkMagic):], uint32(iter))
	if _, err := rand.Read(hdr[len(bkMagic)+4:]); err != nil {
		return nil, err
	}
	g, err := bkGCM(pass, hdr)
	if err != nil {
		return nil, err
	}
	return g.Seal(hdr, hdr[len(hdr)-12:], plain, hdr[:len(hdr)-12]), nil
}

func bkGCM(pass string, hdr []byte) (cipher.AEAD, error) {
	iter := int(binary.BigEndian.Uint32(hdr[len(bkMagic):]))
	if iter < 1000 || iter > 3000000 {
		return nil, errors.New("corrupted header")
	}
	key, err := pbkdf2.Key(sha256.New, pass, hdr[len(bkMagic)+4:len(bkMagic)+20], iter, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

var errBkOpen = errors.New("wrong password or the file is corrupted")

func bkOpen(blob []byte, pass string) ([]byte, error) {
	if len(blob) < bkHdrLen+16 || string(blob[:len(bkMagic)]) != bkMagic {
		return nil, errors.New("this is not a RemoTool settings backup")
	}
	g, err := bkGCM(pass, blob[:bkHdrLen])
	if err != nil {
		return nil, err
	}
	plain, err := g.Open(nil, blob[bkHdrLen-12:bkHdrLen], blob[bkHdrLen:], blob[:bkHdrLen-12])
	if err != nil {
		return nil, errBkOpen
	}
	return plain, nil
}

func bkSnapshot(secrets bool) (*bkPayload, error) {
	scs, err := scenarioExport()
	if err != nil {
		return nil, err
	}
	from := pcSelfName()
	settingsMu.RLock()
	defer settingsMu.RUnlock()
	favs := make(map[string]string, len(st.Favorites))
	for k, v := range st.Favorites {
		favs[k] = v
	}
	p := &bkPayload{rtExport: rtExport{RemoTool: 1, Exported: time.Now().Format(time.RFC3339), Scenarios: scs,
		Alerts: st.Modules["alerts"], Favorites: favs, Timers: append([]schedJob(nil), st.Sched...)}, From: from}
	p.Settings = map[string]any{}
	for k, v := range st.Settings {
		p.Settings[k] = v
	}
	for _, k := range bkModules {
		if raw, ok := st.Modules[k]; ok {
			if p.Modules == nil {
				p.Modules = map[string]json.RawMessage{}
			}
			p.Modules[k] = raw
		}
	}
	if secrets {
		p.Token = token
	}
	return p, nil
}

func bkExport(chatID int64, pass string, secrets bool) {
	need := bkMinPass
	if secrets {
		need = bkMinSecret
	}
	if len([]rune(pass)) < need {
		askRetry(chatID, fmt.Sprintf("❌ The password is shorter than %d characters.", need))
		return
	}
	p, err := bkSnapshot(secrets)
	if err != nil {
		post(chatID, "backup: "+esc(err.Error()), "")
		return
	}
	safeGo(func() {
		plain, _ := json.Marshal(p)
		blob, err := bkSeal(plain, pass, bkIter)
		if err != nil {
			post(chatID, "backup: "+esc(err.Error()), "")
			return
		}
		f := filepath.Join(filesDir, "remotool-backup-"+time.Now().Format("20060102-150405")+".rtbak")
		os.MkdirAll(filesDir, 0o700)
		if err := os.WriteFile(f, blob, 0o600); err != nil {
			post(chatID, "backup: "+esc(err.Error()), "")
			return
		}
		defer os.Remove(f)
		cap := "💾 Settings backup (encrypted with a password). To restore: Settings → 💾 Backup → 📥 Restore, then send this file."
		if secrets {
			cap += "\nThe file contains the bot token: keep it as safe as a password."
		}
		sendFile("sendDocument", "document", chatID, f, cap)
	})
}

func bkRestoreFile(chatID int64, f incoming, pass string) {
	if f.size > bkMaxFile {
		post(chatID, "the file is over 4 MB: it is not a settings backup", "")
		return
	}
	data, err := downloadTelegramFile(f.fileID)
	if err != nil {
		post(chatID, "could not download: "+esc(err.Error()), "")
		return
	}
	if len(data) < bkHdrLen || string(data[:len(bkMagic)]) != bkMagic {
		post(chatID, "⚠️ This is not a RemoTool settings backup.", "")
		return
	}
	try := func(chatID int64, pass string) { safeGo(func() { bkRestoreOpen(chatID, data, pass) }) }
	if pass != "" {
		try(chatID, pass)
		return
	}
	handMu.Lock()
	askText(chatID, "Backup password", "Password", try)
	handMu.Unlock()
}

func bkParse(blob []byte, pass string) (*bkPayload, error) {
	plain, err := bkOpen(blob, pass)
	if err != nil {
		return nil, err
	}
	var p bkPayload
	if err := json.Unmarshal(plain, &p); err != nil {
		return nil, fmt.Errorf("contents: %v", err)
	}
	re, _ := json.Marshal(p.rtExport)
	e, err := parseImport(re)
	if err != nil {
		return nil, err
	}
	p.rtExport = *e
	for k, v := range p.Modules {
		if !bkAllowed(k) || len(v) > 1<<20 || !json.Valid(v) {
			return nil, fmt.Errorf("module %q was not accepted", k)
		}
	}
	if raw, ok := p.Modules["checks"]; ok {
		var s ckStore
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("checks: %v", err)
		}
		for i := range s.Checks {
			if err := ckValidate(s.Checks[i]); err != nil {
				return nil, fmt.Errorf("check %s: %v", ckTitle(s.Checks[i]), err)
			}
			ckSanitize(&s.Checks[i])
		}
		p.Modules["checks"], _ = json.Marshal(s)
	}
	if raw, ok := p.Modules["watchdog"]; ok {
		var l []f2Watch
		if json.Unmarshal(raw, &l) != nil {
			return nil, errors.New("app watchdog: invalid format")
		}
		for i := range l {
			l[i].Enabled = false
		}
		p.Modules["watchdog"], _ = json.Marshal(l)
	}
	if len(p.Alerts) > 0 {
		p.Alerts = alDisableSteps(p.Alerts)
	}
	return &p, nil
}

func bkAllowed(k string) bool {
	for _, m := range bkModules {
		if m == k {
			return true
		}
	}
	return false
}

func bkRestoreOpen(chatID int64, blob []byte, pass string) {
	p, err := bkParse(blob, pass)
	if err != nil {
		handMu.Lock()
		askText(chatID, "⚠️ "+esc(err.Error())+"\n\nSend the backup password again.", "Password", func(c int64, p string) {
			safeGo(func() { bkRestoreOpen(c, blob, p) })
		})
		handMu.Unlock()
		return
	}
	var nsc []json.RawMessage
	json.Unmarshal(p.Scenarios, &nsc)
	q := fmt.Sprintf("Restore the backup from %s (PC \"%s\"): scenarios %d, settings %d, favorites %d, macros and other modules %d? Matching items will be replaced; the current state will be saved.",
		strings.SplitN(p.Exported, "T", 2)[0], p.From, len(nsc), len(p.Settings), len(p.Favorites), len(p.Modules))
	if risk := importRisk(p.Scenarios); len(risk) > 0 {
		q += "\n\nThese run dangerous steps on their own (each time they ask for confirmation):\n• " + strings.Join(risk, "\n• ")
	}
	if len(p.Timers) > 10 {
		p.Timers = p.Timers[:10]
		q += "\n\nOnly the first 10 timers are restored."
	}
	if len(p.Timers) > 0 {
		var tl []string
		for _, j := range p.Timers {
			tl = append(tl, trunc(j.Cmd, 80))
		}
		q += "\n\n⚠️ These timers will run their commands by themselves after Yes:\n• " + strings.Join(tl, "\n• ")
	}
	handMu.Lock()
	defer handMu.Unlock()
	askConfirm(chatID, q, func() {
		post(chatID, bkApply(p), "")
	})
}

func bkApply(p *bkPayload) string {
	if cur, err := readWithBackup(stateFile()); err == nil {
		if err := atomicWrite(filepath.Join(dataDir(), bkRestored), cur, 0o600); err != nil {
			return "❌ could not save the current state; nothing was changed: " + esc(err.Error())
		}
	}
	var msgs []string
	if len(p.Scenarios) > 0 {
		if n, err := scenarioImport(p.Scenarios); err != nil {
			msgs = append(msgs, "scenarios: "+err.Error())
		} else {
			msgs = append(msgs, fmt.Sprintf("scenarios: %d (turned off; turn on with /sc on)", n))
		}
	}
	for k, v := range p.Settings {
		if k == "admin.mode" {
			continue
		}
		if _, err := setSetting(k, fmt.Sprint(v)); err != nil {
			msgs = append(msgs, err.Error())
		}
	}
	stMut(func() {
		for k, v := range p.Favorites {
			st.Favorites[k] = v
		}
		if st.Modules == nil {
			st.Modules = map[string]json.RawMessage{}
		}
		if len(p.Alerts) > 0 {
			st.Modules["alerts"] = p.Alerts
		}
		for k, v := range p.Modules {
			st.Modules[k] = v
		}
	})
	if len(p.Timers) > 0 {
		msgs = append(msgs, fmt.Sprintf("timers: %d added (ones already due are skipped)", timersMerge(p.Timers)))
	}
	if _, ok := p.Modules["checks"]; ok {
		ckLoad()
		ckKick()
	}
	if len(p.Alerts) > 0 {
		alertsReload()
	}
	saveState()
	out := "✅ backup restored\n" + esc(strings.Join(msgs, "\n")) + "\nPrevious state: " + bkRestored + "\nMacros and timers will be picked up after RemoTool restarts."
	if _, ok := p.Modules["checks"]; ok {
		out += "\nChecks with commands and the app watchdog from the backup are paused: turn on the ones you need manually."
	}
	if p.Token != "" && p.Token != token {
		out += "\nThe token in the file differs from the current one and was not applied."
	}
	return out
}

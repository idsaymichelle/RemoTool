package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSetupFixBigUsers(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.exe")
	os.WriteFile(src, []byte("MZ-prog"), 0o755)
	var us []int64
	for i := 0; i < 7000; i++ {
		us = append(us, 1000000000+int64(i))
	}
	if err := cfgWriteTo(exeConfig{Token: "1:T", Users: us}, src, src); err == nil {
		t.Fatal("an unreadable oversize config must be an error")
	}
	if b, _ := os.ReadFile(src); string(b) != "MZ-prog" {
		t.Fatal("exe must stay untouched")
	}
}

func TestSetupFixSaveClobbersRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "r.exe")
	os.WriteFile(exe, []byte("NEWBUILD"), 0o755)
	os.WriteFile(exe+".old", []byte("OLDGOOD"), 0o755)
	updSave(updState{Pending: "x", At: time.Now().Unix()})
	defer updSave(updState{})
	if err := cfgWriteTo(exeConfig{Token: "1:T", Users: []int64{1}}, exe, exe); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(exe + ".old")
	if !bytes.HasPrefix(b, []byte("OLDGOOD")) {
		t.Fatalf("rollback copy overwritten: %q", b)
	}
}

func TestSetupFixNameCollision(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "RemoTool.exe")
	os.WriteFile(src, []byte("MZ"), 0o755)
	other := filepath.Join(dir, "other.exe")
	os.WriteFile(other, []byte("FOREIGN"), 0o755)
	var out bytes.Buffer
	if ow, ans := wizOverwriteOK(newCliUI(strings.NewReader("\n"), &out, cliCaps{}), other, src); ow || !ans {
		t.Fatal("default answer must be No")
	}
	if ow, _ := wizOverwriteOK(newCliUI(strings.NewReader("y\n"), &out, cliCaps{}), other, src); !ow {
		t.Fatal("y must allow")
	}
	if ow, _ := wizOverwriteOK(newCliUI(strings.NewReader(""), &out, cliCaps{}), filepath.Join(dir, "new.exe"), src); !ow {
		t.Fatal("a free name needs no question")
	}
	if _, ans := wizOverwriteOK(newCliUI(strings.NewReader(""), &out, cliCaps{}), other, src); ans {
		t.Fatal("a closed console is no answer: the setup stops")
	}
	c := exeConfig{Name: "other.exe"}
	if p := wizFreeName(&c, src); filepath.Base(p) != "other-2.exe" || c.Name != "other-2.exe" {
		t.Fatal(p, c.Name)
	}
}

func TestSetupFixSchedStale(t *testing.T) {
	j := schedJob{Next: 1000, Cmd: "/shutdown"}
	if !schedStale(j, 1000+16*60) || schedStale(j, 1000+14*60) {
		t.Fatal("15 min threshold")
	}
	if schedStale(schedJob{Next: 1000, Cmd: "/report"}, 1000+3600) || !schedStale(schedJob{Next: 1000, Every: 60, Cmd: "/sleep"}, 1000+3600) {
		t.Fatal("only one-shot power commands skip")
	}
}

func TestSetupFixRunFilesCap(t *testing.T) {
	runFiles = map[string]string{}
	for i := 0; i < runFilesMax*2; i++ {
		runFileAdd("/nonexistent/x" + strconv.Itoa(i))
	}
	if len(runFiles) > runFilesMax {
		t.Fatal(len(runFiles))
	}
}

func TestSetupFixLongLine(t *testing.T) {
	srv, _ := wizServer(t)
	var out bytes.Buffer
	in := strings.Repeat("x", 70000) + "\n" + testTok + "\n\n\n\n\n\n"
	_, err := setupWizard(strings.NewReader(in), &out, srv.URL+"/bot")
	if err != nil {
		t.Fatalf("70 KB junk line cancels the whole wizard: %v", err)
	}
}

func TestSetupFixCRLF(t *testing.T) {
	srv, _ := wizServer(t)
	var out bytes.Buffer
	in := "  " + testTok + "  \r\n\r\n\r\n\r\n\r\n\r\n"
	c, err := setupWizard(strings.NewReader(in), &out, srv.URL+"/bot")
	if err != nil || c.Token != testTok {
		t.Fatalf("%v %+v\n%s", err, c, out.String())
	}
}

func TestSetupFixCtrlCEachStep(t *testing.T) {
	srv, _ := wizServer(t)
	full := testTok + "\n\n\n\n4\ny\n6\n"
	lines := strings.SplitAfter(full, "\n")
	for i := range lines {
		var out bytes.Buffer
		in := strings.Join(lines[:i], "")
		done := make(chan struct{})
		go func() { setupWizard(strings.NewReader(in), &out, srv.URL+"/bot"); close(done) }()
		<-done
	}
}

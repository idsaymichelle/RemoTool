//go:build windows

package main

import (
	"encoding/binary"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	procCreateFileW           = kernel32.NewProc("CreateFileW")
	procReadDirectoryChangesW = kernel32.NewProc("ReadDirectoryChangesW")
	procCancelIoEx            = kernel32.NewProc("CancelIoEx")
)

const (
	fileListDirectory       = 0x0001
	fileShareAll            = 0x0007
	openExisting            = 3
	fileFlagBackupSemantics = 0x02000000
	notifyFilter            = 0x5B
)

type winWatch struct {
	mu     sync.Mutex
	handle uintptr
	active bool
	path   string
	gen    int
	last   map[string]int64
	quiet  bool
}

var watcher = newWatch()

func newWatch() *winWatch { return &winWatch{last: map[string]int64{}} }

func watchActivePath() string {
	watcher.mu.Lock()
	defer watcher.mu.Unlock()
	if watcher.active {
		return watcher.path
	}
	return ""
}

func featWatchOn(arg string, quiet bool) string { return watcher.on(arg, quiet) }

func (watcher *winWatch) on(arg string, quiet bool) string {
	if arg == "off" {
		watcher.mu.Lock()
		h := watcher.handle
		was := watcher.active
		watcher.active = false
		watcher.handle = 0
		watcher.gen++
		watcher.last = map[string]int64{}
		watcher.mu.Unlock()
		if !was {
			return "watching is not on"
		}
		if h != 0 {
			procCancelIoEx.Call(h, 0)
			procCloseHandle.Call(h)
		}
		return "watching is off"
	}

	path := resolvePath(arg)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return "not a folder: " + path
	}

	watcher.mu.Lock()
	if watcher.handle != 0 {
		procCancelIoEx.Call(watcher.handle, 0)
		procCloseHandle.Call(watcher.handle)
		watcher.handle = 0
	}
	p16, _ := syscall.UTF16PtrFromString(path)
	h, _, _ := procCreateFileW.Call(
		uintptr(unsafe.Pointer(p16)),
		fileListDirectory, fileShareAll, 0, openExisting, fileFlagBackupSemantics, 0)
	if h == 0 || h == invalidHandle {
		watcher.active = false
		watcher.gen++
		watcher.mu.Unlock()
		return "could not open the folder for watching"
	}
	watcher.handle = h
	watcher.active = true
	watcher.path = path
	watcher.quiet = quiet
	watcher.gen++
	watcher.last = map[string]int64{}
	myGen := watcher.gen
	watcher.mu.Unlock()

	safeGo(func() { watchLoopWin(watcher, h, path, myGen) })
	return "watching: " + path + " (/watch off to stop)"
}

func watchLoopWin(watcher *winWatch, h uintptr, path string, myGen int) {
	buf := make([]byte, 64*1024)
	for {
		var bytesReturned uint32
		r, _, _ := procReadDirectoryChangesW.Call(
			h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 1, notifyFilter,
			uintptr(unsafe.Pointer(&bytesReturned)), 0, 0)
		watcher.mu.Lock()
		stillActive := watcher.active && watcher.gen == myGen
		watcher.mu.Unlock()
		if !stillActive {
			return
		}
		if r == 0 {
			watcher.mu.Lock()
			quiet := watcher.quiet
			mine := watcher.gen == myGen
			if mine {
				watcher.active, watcher.handle = false, 0
				watcher.gen++
			}
			watcher.mu.Unlock()
			if mine {
				procCloseHandle.Call(h)
			}
			if quiet {
				watchMu.Lock()
				for k, w := range watchScen {
					if w == folderWatch(watcher) {
						delete(watchScen, k)
					}
				}
				watchMu.Unlock()
				time.AfterFunc(30*time.Second, func() {
					watchMu.Lock()
					watchSyncLocked()
					watchMu.Unlock()
				})
				return
			}
			notify("📂 watching stopped: the folder is unavailable: " + path)
			return
		}
		parseChanges(watcher, buf[:bytesReturned], path)
	}
}

func parseChanges(watcher *winWatch, b []byte, base string) {
	off := 0
	now := time.Now().Unix()
	shown, more := 0, 0
	defer func() {
		if more > 0 {
			notify("📂 " + strconv.Itoa(more) + " more changes in " + base)
		}
	}()
	for off+12 <= len(b) {
		next := binary.LittleEndian.Uint32(b[off:])
		action := binary.LittleEndian.Uint32(b[off+4:])
		nameLen := binary.LittleEndian.Uint32(b[off+8:])
		start := off + 12
		if start+int(nameLen) > len(b) {
			break
		}
		u16 := make([]uint16, nameLen/2)
		for i := range u16 {
			u16[i] = binary.LittleEndian.Uint16(b[start+i*2:])
		}
		name := base + "\\" + syscall.UTF16ToString(u16)

		watcher.mu.Lock()
		if len(watcher.last) > 2000 {
			watcher.last = map[string]int64{}
		}
		key := name
		if action == 2 || action == 4 {
			key = "-" + name
		}
		recent := now-watcher.last[key] < 2
		watcher.last[key] = now
		quiet := watcher.quiet
		watcher.mu.Unlock()
		if !recent {
			if !quiet {
				if shown++; shown > 5 {
					more++
					quiet = true
				}
			}
			watchNote(base, name, action, quiet)
		}

		if next == 0 {
			break
		}
		off += int(next)
	}
}

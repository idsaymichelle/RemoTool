package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

func resolvePath(arg string) string {
	arg = strings.Trim(strings.TrimSpace(arg), `"`)
	if arg == "" {
		return cwd
	}
	if strings.HasPrefix(arg, "~") {
		arg = home() + arg[1:]
	}
	if filepath.IsAbs(arg) {
		return filepath.Clean(arg)
	}
	return filepath.Join(cwd, arg)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func getFile(chatID int64, a string) {
	p := resolvePath(a)
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		post(chatID, "file not found: <code>"+esc(p)+"</code>", "")
		return
	}
	apiCall("sendChatAction", map[string]string{"chat_id": i64(chatID), "action": "upload_document"})
	safeGo(func() { sendFile("sendDocument", "document", chatID, p, "") })
}

var findLimit = 20 * time.Second

var errFindStop = errors.New("stop")

func findFiles(dir, mask string, deadline time.Time, maxFound, maxScan int) (found []string, why string) {
	mask = strings.ToLower(mask)
	count, visits := 0, 0
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if visits++; visits%16 == 0 && time.Now().After(deadline) {
			why = "search timed out"
			return errFindStop
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if count++; count > maxScan {
			why = "too many files scanned"
			return errFindStop
		}
		if ok, _ := filepath.Match(mask, strings.ToLower(d.Name())); ok {
			if len(found) >= maxFound {
				why = "too many matches"
				return errFindStop
			}
			found = append(found, path)
		}
		return nil
	})
	return
}

func featFind(dir, mask string) string {
	if mask == "" {
		return "specify a pattern, e.g. /find *.txt"
	}
	if _, err := filepath.Match(mask, ""); err != nil {
		return "invalid pattern: " + mask
	}
	found, why := findFiles(dir, mask, time.Now().Add(findLimit), 200, 200000)
	mark := ""
	if why != "" {
		mark = "\n\n⚠ Truncated: " + why
	}
	if len(found) == 0 {
		return "nothing found" + mark
	}
	return fmt.Sprintf("found %d:\n%s%s", len(found), strings.Join(found, "\n"), mark)
}

func featMkdir(arg string) string {
	if arg == "" {
		return "specify a folder name"
	}
	if err := os.MkdirAll(resolvePath(arg), 0o755); err != nil {
		return "error: " + err.Error()
	}
	return "folder created: " + resolvePath(arg)
}

func featRm(p string) string {
	if p == "" || filepath.Dir(p) == p || strings.EqualFold(filepath.Clean(p), filepath.Clean(home())) || inDir(home(), p) {
		return "refused: this is a drive root or the home folder"
	}
	if err := recycle(p); err != nil {
		return "error: " + err.Error()
	}
	return "🗑 moved to the Recycle Bin: " + p
}

func splitArgs(s string) []string {
	if a, b, ok := strings.Cut(s, "->"); ok {
		return []string{strings.Trim(strings.TrimSpace(a), `"`), strings.Trim(strings.TrimSpace(b), `"`)}
	}
	return splitQuoted(s)
}

func splitQuoted(s string) []string {
	var out []string
	var cur strings.Builder
	inQ := false
	for _, r := range s {
		switch {
		case r == '"':
			inQ = !inQ
		case r == ' ' && !inQ:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func mvCmd(chatID int64, args string, cp bool) {
	parts := splitArgs(args)
	if len(parts) != 2 {
		post(chatID, `two paths are needed: /mv "C:\a b.txt" D:\ or /mv a.txt -> b.txt`, "")
		return
	}
	src, dst := resolvePath(parts[0]), resolvePath(parts[1])
	safeGo(func() { sendText(chatID, featMv(src, dst, cp)) })
}

func uniqueDst(dst string) string {
	ext := filepath.Ext(dst)
	stem := strings.TrimSuffix(dst, ext)
	for i := 0; i < 1000; i++ {
		c := dst
		if i > 0 {
			c = stem + " (" + strconv.Itoa(i) + ")" + ext
		}
		if _, err := os.Lstat(c); os.IsNotExist(err) {
			return c
		}
	}
	return dst + " (copy)"
}

var mvRename = os.Rename

func featMv(src, dst string, cp bool) string {
	si, err := os.Lstat(src)
	if err != nil {
		return "no such path: " + src
	}
	if di, err := os.Stat(dst); err == nil && di.IsDir() {
		dst = filepath.Join(dst, filepath.Base(src))
	}
	if si.IsDir() && inDir(dst, src) {
		return "refused: a folder cannot be placed inside itself"
	}
	if !cp && strings.EqualFold(filepath.Clean(src), filepath.Clean(dst)) {
		return "already here: " + src
	}
	final := uniqueDst(dst)
	note := ""
	if final != dst {
		note = "\n(the name is taken: not overwriting)"
	}
	if cp {
		if err := copyPath(src, final); err != nil {
			if si.IsDir() {
				os.RemoveAll(final)
			}
			return "error: " + err.Error()
		}
		return "copied to " + final + note
	}
	if err := mvRename(src, final); err != nil {
		if cerr := copyPath(src, final); cerr != nil {
			os.RemoveAll(final)
			return "error: " + err.Error() + "; copy: " + cerr.Error() + " (the source is kept)"
		}
		if rerr := os.RemoveAll(src); rerr != nil {
			return "copied to " + final + ", but the source was not deleted: " + rerr.Error()
		}
	}
	return "moved to " + final + note
}

func copyPath(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if info, err = os.Stat(src); err != nil || !info.IsDir() {
			return copyLink(src, dst)
		}
		if real, e := filepath.EvalSymlinks(src); e == nil {
			src = real
		}
	}
	if !info.IsDir() {
		return copyFileNew(src, dst)
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case d.Type().IsRegular():
			return copyFileNew(p, target)
		case d.Type()&fs.ModeSymlink != 0:
			to, e := os.Readlink(p)
			if e != nil {
				return e
			}
			return os.Symlink(to, target)
		}
		return fmt.Errorf("cannot copy %s (special file type)", p)
	})
}

func copyLink(src, dst string) error {
	if fi, err := os.Stat(src); err == nil && fi.Mode().IsRegular() {
		return copyFileNew(src, dst)
	}
	to, err := os.Readlink(src)
	if err != nil {
		return err
	}
	return os.Symlink(to, dst)
}

func copyFileNew(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

func featHash(p string) string {
	sum, size, err := sha256File(p)
	if err != nil {
		return "not a file: " + p
	}
	return fmt.Sprintf("%s\nsha256: %s\nsize: %s", filepath.Base(p), sum, human(float64(size)))
}

func decodeCP1251(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		switch {
		case c < 0x80:
			sb.WriteByte(c)
		case c >= 0xC0:
			sb.WriteRune(rune(c) - 0xC0 + 0x410)
		case c == 0xA8:
			sb.WriteRune(0x401)
		case c == 0xB8:
			sb.WriteRune(0x451)
		default:
			sb.WriteByte('?')
		}
	}
	return sb.String()
}

func headText(b []byte) (string, bool) {
	if len(b) >= 2 && (b[0] == 0xFF && b[1] == 0xFE || b[0] == 0xFE && b[1] == 0xFF) {
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			if b[0] == 0xFF {
				u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
			} else {
				u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
			}
		}
		return string(utf16.Decode(u)), true
	}
	ctl := 0
	for _, c := range b {
		if c == 0 {
			return "", false
		}
		if c < 32 && c != '\t' && c != '\n' && c != '\r' && c != '\f' && c != 0x1b {
			ctl++
		}
	}
	if ctl*10 > len(b) {
		return "", false
	}
	t := strings.TrimPrefix(string(b), "\xef\xbb\xbf")
	if !utf8.ValidString(t) {
		for k := 1; k <= 3 && k < len(t); k++ {
			if utf8.ValidString(t[:len(t)-k]) {
				return t[:len(t)-k], true
			}
		}
		return decodeCP1251([]byte(t)), true
	}
	return t, true
}

func featCat(arg string) string {
	p := resolvePath(arg)
	f, err := os.Open(p)
	if err != nil {
		return "not a file: " + p
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || fi.IsDir() {
		return "not a file: " + p
	}
	buf := make([]byte, 64*1024)
	n, _ := io.ReadFull(f, buf)
	txt, ok := headText(buf[:n])
	if !ok {
		return "binary file: use /get " + filepath.Base(p)
	}
	if s := strings.TrimRight(txt, "\n"); s != "" {
		return s
	}
	return "(empty)"
}

func filePreview(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 2048)
	n, _ := io.ReadFull(f, buf)
	txt, ok := headText(buf[:n])
	if !ok || strings.TrimSpace(txt) == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(txt, "\r", ""), "\n")
	var out []string
	for _, l := range lines {
		if len(out) == 8 {
			break
		}
		if r := []rune(l); len(r) > 32 {
			l = string(r[:31]) + "…"
		}
		out = append(out, strings.ReplaceAll(l, "\t", "  "))
	}
	if len(lines) > len(out) && out[len(out)-1] != "…" || n == len(buf) {
		out = append(out, "…")
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

type duNode struct {
	name       string
	size       int64
	files      int64
	dir        bool
	kids       []*duNode
	otherN     int
	otherSize  int64
	unreadable int
}

type duProg struct{ files, bytes atomic.Int64 }

func duTop(level int) int { return []int{7, 4, 3}[min(level, 2)] }

func duScan(ctx context.Context, dir string, level, depth int, p *duProg) *duNode {
	n := &duNode{name: filepath.Base(dir), dir: true}
	ents, err := os.ReadDir(dir)
	if err != nil {
		n.unreadable++
	}
	for _, e := range ents {
		if ctx.Err() != nil {
			break
		}
		if e.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			continue
		}
		var c *duNode
		if e.IsDir() {
			c = duScan(ctx, filepath.Join(dir, e.Name()), level+1, depth, p)
			c.name = e.Name()
		} else {
			c = &duNode{name: e.Name(), files: 1}
			if fi, err := e.Info(); err == nil {
				c.size = fi.Size()
			}
			p.files.Add(1)
			p.bytes.Add(c.size)
		}
		n.size += c.size
		n.files += c.files
		n.unreadable += c.unreadable
		if level < depth {
			n.kids = append(n.kids, c)
		}
	}
	if level < depth {
		sort.Slice(n.kids, func(i, j int) bool { return n.kids[i].size > n.kids[j].size })
		if top := duTop(level); len(n.kids) > top {
			for _, c := range n.kids[top:] {
				n.otherN++
				n.otherSize += c.size
			}
			n.kids = n.kids[:top]
		}
	}
	return n
}

func duRender(root *duNode) string {
	var sb strings.Builder
	var rec func(n *duNode, level int)
	rec = func(n *duNode, level int) {
		for _, c := range n.kids {
			pct := 0
			if n.size > 0 {
				pct = int(c.size * 100 / n.size)
			}
			name := c.name
			if c.dir {
				name += "/"
			}
			head := strings.Repeat(" ", level*2) + fmt.Sprintf("%6s ", human(float64(c.size))) + trBar(pct, 4) + " "
			room := max(32-len([]rune(head)), 4)
			if r := []rune(name); len(r) > room {
				name = string(r[:room-1]) + "…"
			}
			sb.WriteString(head + name + "\n")
			rec(c, level+1)
		}
		if n.otherN > 0 {
			fmt.Fprintf(&sb, "%s%6s  more: %d\n", strings.Repeat(" ", level*2), human(float64(n.otherSize)), n.otherN)
		}
	}
	rec(root, 0)
	return strings.TrimRight(sb.String(), "\n")
}

var duBusy atomic.Bool

func diskUsageUI(chatID int64, arg string) {
	root := resolvePath(arg)
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		post(chatID, "not a folder: <code>"+esc(root)+"</code>", "")
		return
	}
	if !duBusy.CompareAndSwap(false, true) {
		post(chatID, "already scanning another folder: wait", "")
		return
	}
	defer duBusy.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	msg := send(chatID, "📊 Scanning…\n\n<code>"+esc(trunc(root, 60))+"</code>", "")
	prog := &duProg{}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tk := time.NewTicker(2 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				editLater(chatID, msg, fmt.Sprintf("📊 Scanning…\n\nFiles: %d\nSize: %s", prog.files.Load(), human(float64(prog.bytes.Load()))), "")
			}
		}
	}()
	tree := duScan(ctx, root, 0, 2, prog)
	close(stop)
	wg.Wait()
	head := fmt.Sprintf("📊 <b>%s</b>\n\nThis folder: %s in %d files", esc(trunc(root, 40)), human(float64(tree.size)), tree.files)
	if d, ok := fsDriveOf(root); ok {
		head += "\nDrive " + esc(fsDriveLine(d))
	}
	if ctx.Err() != nil {
		head += "\n\n⚠ Incomplete: timed out"
	}
	if tree.unreadable > 0 {
		head += fmt.Sprintf("\n\nFolders without access: %d", tree.unreadable)
	}
	text := head + "\n<pre>" + esc(duRender(tree)) + "</pre>"
	if !edit(chatID, msg, text, "") {
		post(chatID, text, "")
	}
}

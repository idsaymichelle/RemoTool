package main

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func caseLabels(t *testing.T, file string, funcs ...string) map[string]map[string]bool {
	t.Helper()
	f, err := parser.ParseFile(gotoken.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]bool{}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		for _, name := range funcs {
			if fd.Name.Name != name {
				continue
			}
			set := map[string]bool{}
			ast.Inspect(fd, func(n ast.Node) bool {
				if cc, ok := n.(*ast.CaseClause); ok {
					for _, e := range cc.List {
						if bl, ok := e.(*ast.BasicLit); ok && bl.Kind == gotoken.STRING {
							if s, err := strconv.Unquote(bl.Value); err == nil {
								set[s] = true
							}
						}
					}
				}
				return true
			})
			out[name] = set
		}
	}
	return out
}

func TestEveryButtonHasHandler(t *testing.T) {
	cwd = t.TempDir()
	os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("x\n"), 0o600)
	if err := loadBrowse(cwd); err != nil {
		t.Fatal(err)
	}
	apIdleWait(t)
	oldAuth := authUser
	authUser = owner
	defer func() { authUser = oldAuth }()

	labels := caseLabels(t, "main.go", "onButton", "quickAction")
	kinds, quick := labels["onButton"], labels["quickAction"]
	if len(kinds) == 0 || len(quick) == 0 {
		t.Fatal("could not read onButton/quickAction case labels")
	}
	handMu.Lock()
	home, _ := renderScreen("home")
	handMu.Unlock()
	screenExists := func(s string) bool {
		if s == "home" || s == "back" || s == "" || s == "noop" || s == "up" ||
			strings.HasPrefix(s, "d:") || strings.HasPrefix(s, "pg:") || strings.HasPrefix(s, "f:") {
			return true
		}
		id, _, _ := strings.Cut(s, ":")
		if extScreens[id] != nil {
			return true
		}
		txt, _ := renderScreen(s)
		return txt != home
	}

	queue := []string{"home", "more", "settings", "files", "filecard"}
	seen := map[string]bool{}
	checked := 0
	for len(queue) > 0 && len(seen) < 400 {
		sc := queue[0]
		queue = queue[1:]
		if seen[sc] {
			continue
		}
		seen[sc] = true
		handMu.Lock()
		_, rows := renderScreen(sc)
		handMu.Unlock()
		for _, row := range rows {
			for _, b := range row {
				data := b["callback_data"]
				if data == "" {
					continue
				}
				checked++
				kind, rest, _ := strings.Cut(data, ":")
				switch {
				case extButtons[kind] != nil:
				case kind == "p":
					if !screenExists(rest) {
						t.Errorf("screen %q: button %q → unknown screen %q", sc, b["text"], rest)
					} else if !seen[rest] && rest != "back" && rest != "noop" && rest != "up" && !strings.Contains(rest, ":") || (!seen[rest] && strings.Count(rest, ":") > 0 && !strings.HasPrefix(rest, "d:") && !strings.HasPrefix(rest, "pg:") && !strings.HasPrefix(rest, "f:")) {
						queue = append(queue, rest)
					}
				case kind == "a":
					verb, _, _ := strings.Cut(rest, ":")
					if !quick[verb] {
						t.Errorf("screen %q: button %q → unknown quick action %q", sc, b["text"], verb)
					}
				case kinds[kind]:
				default:
					t.Errorf("screen %q: button %q → no handler for %q", sc, b["text"], data)
				}
			}
		}
	}
	if checked < 100 {
		t.Fatalf("only %d buttons checked — walk broken?", checked)
	}
	t.Logf("checked %d buttons on %d screens", checked, len(seen))
}

func apIdleWait(t *testing.T) {
	for i := 0; i < 500; i++ {
		apMu.Lock()
		busy := apLnkBusy || apStoreBusy || apProgsBusy
		apMu.Unlock()
		if !busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	handMu.Lock()
	handMu.Unlock()
	panelDrain()
}

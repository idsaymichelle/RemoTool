package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

var guideTag = regexp.MustCompile(`</?([a-z]+)[^>]*>`)

func guideHTMLOK(t *testing.T, name, s string) {
	var stack []string
	for _, m := range guideTag.FindAllStringSubmatch(s, -1) {
		switch m[1] {
		case "b", "i", "code", "pre", "blockquote":
		default:
			t.Errorf("%s: tag %s", name, m[1])
		}
		if strings.HasPrefix(m[0], "</") {
			if n := len(stack); n == 0 || stack[n-1] != m[1] {
				t.Errorf("%s: unpaired </%s>", name, m[1])
				return
			}
			stack = stack[:len(stack)-1]
		} else {
			stack = append(stack, m[1])
		}
	}
	if len(stack) > 0 {
		t.Errorf("%s: unclosed %v", name, stack)
	}
	plain := guideTag.ReplaceAllString(s, "")
	if strings.ContainsAny(plain, "<>") {
		t.Errorf("%s: bare < or > in text", name)
	}
	if regexp.MustCompile(`&[^a-z#]|&[a-z]+[^a-z;]`).MatchString(plain) {
		t.Errorf("%s: bare &", name)
	}
}

func guideCheckKB(t *testing.T, name string, rows kbRows, shared bool) {
	for _, row := range rows {
		for _, b := range row {
			if len(b["callback_data"]) > 64 {
				t.Errorf("%s: callback %q longer than 64", name, b["callback_data"])
			}
			if shared && len(row) > 1 && utf8.RuneCountInString(b["text"]) > 12 && !strings.HasPrefix(b["callback_data"], "p:back") && b["text"] != "🏠 Menu" {
				t.Errorf("%s: label %q longer than 12", name, b["text"])
			}
		}
	}
}

func TestGuideTopicsRender(t *testing.T) {
	text, rows := guideScreen("")
	if utf8.RuneCountInString(text) > 4096 {
		t.Fatal("topic list is too long")
	}
	guideCheckKB(t, "list", rows, true)
	reach := map[string]bool{}
	for _, row := range rows {
		for _, b := range row {
			if id, ok := strings.CutPrefix(b["callback_data"], "p:g:"); ok {
				reach[id] = true
			}
		}
	}
	if len(guideTopics) < 19 {
		t.Errorf("%d topics, need 19", len(guideTopics))
	}
	for _, g := range guideTopics {
		if !reach[g.ID] {
			t.Errorf("topic %s is unreachable from the list", g.ID)
		}
		if n := utf8.RuneCountInString(g.Label); n > 12 {
			t.Errorf("label %q is %d characters", g.Label, n)
		}
		for i := range g.Pages {
			arg := g.ID
			if len(g.Pages) > 1 {
				arg += ":" + string(rune('1'+i))
			}
			name := "g:" + arg
			tx, kb := renderScreen(name)
			if tx != g.Pages[i] {
				t.Errorf("%s: renderScreen did not reach the help", name)
			}
			if n := utf8.RuneCountInString(tx); n > 1500 || n < 100 {
				t.Errorf("%s: %d characters (need 100–1500)", name, n)
			}
			guideHTMLOK(t, name, tx)
			guideCheckKB(t, name, kb, true)
			hasList := false
			for _, row := range kb {
				for _, b := range row {
					hasList = hasList || b["callback_data"] == "p:g"
				}
			}
			if !hasList {
				t.Errorf("%s: no \"Topics\" button", name)
			}
		}
	}
	guideHTMLOK(t, "intro", guideIntro)
}

func TestGuidePreLines(t *testing.T) {
	re := regexp.MustCompile(`(?s)<pre>(.*?)</pre>`)
	for _, g := range guideTopics {
		for _, p := range g.Pages {
			for _, m := range re.FindAllStringSubmatch(p, -1) {
				for _, l := range strings.Split(m[1], "\n") {
					if utf8.RuneCountInString(l) > 32 {
						t.Errorf("%s: line in <pre> longer than 32: %q", g.ID, l)
					}
				}
			}
		}
	}
}

func TestGuideUnknownTopicIsList(t *testing.T) {
	a, _ := guideScreen("zzz")
	if a != guideIntro {
		t.Error("an unknown topic must open the list")
	}
}

func TestGuideMenuMatchesHome(t *testing.T) {
	var menu string
	for _, g := range guideTopics {
		if g.ID == "menu" {
			menu = g.Pages[0]
		}
	}
	if menu == "" {
		t.Fatal("no menu topic")
	}
	grid := menuGridText()
	if !strings.Contains(menu, grid) {
		t.Error("the menu grid in help is not from the table")
	}
	_, rows := renderScreen("home")
	if len(rows) != len(homeMenu) {
		t.Fatalf("rows on home %d, in table %d", len(rows), len(homeMenu))
	}
	for i, r := range rows {
		for j, b := range r {
			if it := homeMenu[i][j]; b["text"] != it.Label || b["callback_data"] != it.Data {
				t.Errorf("button %d/%d: %q != %q", i, j, b["text"], it.Label)
			}
			if !strings.Contains(grid, esc(b["text"])) {
				t.Errorf("help has no button %q", b["text"])
			}
		}
	}
	_, more := renderScreen("more")
	for _, sec := range moreMenu {
		for _, it := range sec.Items {
			if !strings.Contains(grid, it.Label) || !strings.Contains(kbJSON(more), it.Data) {
				t.Errorf("More: %q is not in help or not on screen", it.Label)
			}
		}
	}
}

func TestGuideNoRejected(t *testing.T) {
	for _, g := range guideTopics {
		for _, p := range g.Pages {
			for _, bad := range []string{"/say", "/keep", "proxy", "SAPI", "Keep awake"} {
				if strings.Contains(p, bad) {
					t.Errorf("%s: mentions a rejected feature %q", g.ID, bad)
				}
			}
		}
	}
}

var (
	mdCode = regexp.MustCompile(`(?s)<code>(.*?)</code>`)
	mdPre  = regexp.MustCompile(`(?s)<pre>(.*?)</pre>`)
)

func guideMarkdown() string {
	un := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
	conv := func(s string) string {
		s = mdPre.ReplaceAllString(s, "\n```\n$1\n```\n")
		s = mdCode.ReplaceAllStringFunc(s, func(m string) string {
			c := mdCode.FindStringSubmatch(m)[1]
			if strings.Contains(c, "`") {
				return "`` " + c + " ``"
			}
			return "`" + c + "`"
		})
		s = strings.NewReplacer("<b>", "**", "</b>", "**", "<i>", "_", "</i>", "_").Replace(s)
		return un.Replace(s)
	}
	var b strings.Builder
	b.WriteString("# RemoTool — guide\n\n<!-- This file is generated from src/guide.go: GUIDE_DOC_WRITE=1 go test -run GuideDoc . -->\n\n")
	b.WriteString(strings.TrimSpace(conv(strings.Replace(guideIntro, "Choose a topic 👇", "The same text is available in the bot: \"☰ More\" → \"❓ Help\"", 1))) + "\n")
	for _, g := range guideTopics {
		for _, p := range g.Pages {
			t := conv(p)
			title, body, _ := strings.Cut(t, "\n")
			title = strings.ReplaceAll(title, "**", "")
			b.WriteString("\n## " + title + "\n" + strings.ReplaceAll(body, "\n• ", "\n- ") + "\n")
		}
	}
	return b.String()
}

func TestGuideDoc(t *testing.T) {
	const path = "../docs/GUIDE.md"
	want := guideMarkdown()
	if os.Getenv("GUIDE_DOC_WRITE") != "" {
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Error("docs/GUIDE.md is out of date: GUIDE_DOC_WRITE=1 go test -run GuideDoc .")
	}
}

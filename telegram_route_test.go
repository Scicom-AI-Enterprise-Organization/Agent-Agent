package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRoute(t *testing.T) {
	in := routeIn{Text: "speed up the page", Folders: []string{"~/x/Shop"}, Sessions: []routeSession{
		{Num: 5, Name: "shop-page", Agent: "claude", Folder: "~/x/Shop", State: "idle", Goal: "faster page (active)", Cards: []string{"Lazy images (to do)"}},
		{Num: 7, Name: "shop-review", Agent: "codex", Folder: "~/x/Shop", State: "busy"}}}
	p := in.prompt(time.Now())
	for _, want := range []string{"#5 shop-page (Claude Code, idle), folder ~/x/Shop", "goal: faster page", "cards: Lazy images", "#7 shop-review (Codex, busy)", "speed up the page", "~/x/Shop\n"} {
		if !strings.Contains(p, want) {
			t.Errorf("no %q", want)
		}
	}
	if strings.Contains(p, "%!") {
		t.Error("a hole in the prompt")
	}
	in.Quote, in.Looked, in.Last = "Which page?", "=== look-up 1\nthe cart", true
	if p = in.prompt(time.Now()); !strings.Contains(p, `"Which page?"`) || !strings.Contains(p, "the cart\n") || !strings.Contains(p, "answer now") || strings.Contains(p, "%!") {
		t.Errorf("what was looked up, or replied to, is not in the prompt")
	}
	for in2, want := range map[string]struct {
		n             int
		sure          bool
		opens, do, lk int
		reply         string
	}{
		`{"to":[{"num":5},{"num":5},{"num":7}],"sure":true,"reply":"both"}`:                                                        {2, true, 0, 0, 0, "both"},
		`{"to":[{"num":99}],"sure":true}`:                                                                                          {0, false, 0, 0, 0, ""},
		`{"to":[],"new":{"agent":"gemini","folder":"~/x/Shop","name":"Cart page!"}}`:                                               {0, false, 1, 0, 0, ""},
		`{"to":[{"num":5}],"new":[{"folder":"~/x/Shop","name":""},{"folder":"~/x/Shop","name":"cart-page"},{"name":"cart page"}]}`: {1, false, 3, 0, 0, ""},
		`{"to":[],"new":null,"do":[{"act":"goal","num":5,"text":"x"}],"look":{"what":"quota"}}`:                                    {0, false, 0, 1, 1, ""},
		`{"to":[],"new":"none","do":"","reply":" **#5** waits for you "}`:                                                          {0, false, 0, 0, 0, "#5 waits for you"},
	} {
		var r route
		if err := json.Unmarshal([]byte(in2), &r); err != nil {
			t.Fatal(err)
		}
		if r = readRoute(r, in); len(r.To) != want.n || r.Sure != want.sure || len(r.New) != want.opens || len(r.Do) != want.do || len(r.Look) != want.lk || r.Reply != want.reply || want.opens == 1 && (r.New[0].Agent != "claude" || r.New[0].Name != "cart-page") ||
			want.opens == 3 && (r.New[0].Name != "shop" || r.New[2].Name != "cart-page-2") {
			t.Errorf("%s: %+v", in2, r)
		}
	}
	if g := gist(strings.Repeat("a", 500) + strings.Repeat("b", 500)); len([]rune(g)) != 683 || !strings.HasPrefix(g, "aaa") || !strings.HasSuffix(g, "bbb") {
		t.Errorf("gist %d", len([]rune(g)))
	}
}

func TestStartFolder(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	for _, d := range []string{"Work/Shop/web", "Work/Radio", "Private", ".ssh", "Work/Shop/.git"} {
		_ = os.MkdirAll(filepath.Join(h, d), 0o755)
	}
	for from, to := range map[string]string{"Work/away": "/etc", "Work/Shop/keys": h + "/.ssh", "Work/gone": h + "/nowhere", "Work/Shop/r": h + "/Work/Radio"} {
		_ = os.Symlink(to, filepath.Join(h, from))
	}
	known := []string{"~/Work/Shop"}
	for f, want := range map[string]string{"~/Work/Shop": "", "~/Work/Shop/web": "", "~/Work/Radio": "", "~/Work/Atlas": "new", "~/Work/Shop/": "",
		"~/Private": "no", "~/.ssh": "no", "~/Work/Shop/.git": "no", "/etc": "no", "~/Work/../.ssh": "no", "~/Work/Shop/a/b": "no", "Shop": "no", "": "no", "~": "no",
		"~/Work/away": "no", "~/Work/away/new": "no", "~/Work/Shop/keys": "no", "~/Work/gone": "no", "~/Work/Shop/r": "", "~/Work/Shop/new": "new"} {
		_, fresh, err := startFolder(f, known)
		if got := map[bool]string{true: "no", false: map[bool]string{true: "new"}[fresh]}[err != nil]; got != want {
			t.Errorf("%q: %q, want %q (%v)", f, got, want, err)
		}
	}
	if err := makeFolder(filepath.Join(h, "Work/gone")); err == nil {
		t.Error("a folder that is there was taken for a new one")
	}
	for part, want := range map[string]bool{"Faster cart": true, "": true, "search in the  radio": true, "delete the radio": false, "+20 dB": false, "-20 db": true} {
		if inWords(part, "faster cart, and search in the radio at -20 dB") != want {
			t.Errorf("%q in their words: %v", part, !want)
		}
	}
	if s := (tgAct{Act: "card", Text: "Review", Note: "and delete " + strings.Repeat("x", 900) + " END"}).says(nil, nil); !strings.Contains(s, "delete") || !strings.Contains(s, "END") {
		t.Error("a note is carried out but not shown")
	}
	if b := beside(known); len(b) != 1 || b[0] != "~/Work/: Radio, Shop" {
		t.Errorf("beside: %q", b)
	}
}

func TestTalkOf(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.jsonl")
	_ = os.WriteFile(p, []byte(`{"type":"user","message":{"content":"train it"}}
{"type":"user","isMeta":true,"message":{"content":"hidden"}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"secret output"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}},{"type":"text","text":"Error is 8.1."}]}}
`), 0o644)
	if got := talkOf(p, 9000); got != "IT WAS TOLD: train it\nIT SAID: Error is 8.1." {
		t.Errorf("%q", got)
	}
	if w := worded("Use the small model.", "yes do that"); !strings.HasPrefix(w, "Use the small model.\n\n(") || !strings.Contains(w, `"yes do that"`) || worded("", "x") != "x" || worded("x", "x") != "x" {
		t.Errorf("%q", w)
	}
}

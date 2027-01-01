package main

import (
	"encoding/json"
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
	for in2, want := range map[string]struct {
		n         int
		sure, new bool
		reply     string
	}{
		`{"to":[{"num":5},{"num":5},{"num":7}],"sure":true,"reply":"both"}`:         {2, true, false, ""},
		`{"to":[{"num":99}],"sure":true}`:                                           {0, false, false, ""},
		`{"to":[],"new":{"agent":"gemini","folder":"~/x/Shop","name":"a"}}`:         {0, false, true, ""},
		`{"to":[],"new":{"agent":"claude","folder":"/etc","name":"a"}}`:             {0, false, false, ""},
		`{"to":[{"num":5}],"new":{"agent":"claude","folder":"~/x/Shop","name":""}}`: {1, false, false, ""},
		`{"to":[],"reply":" **#5** waits for you "}`:                                {0, false, false, "#5 waits for you"},
	} {
		var r route
		if err := json.Unmarshal([]byte(in2), &r); err != nil {
			t.Fatal(err)
		}
		if r = readRoute(r, in); len(r.To) != want.n || r.Sure != want.sure || (r.New != nil) != want.new || r.Reply != want.reply || want.new && r.New.Agent != "claude" {
			t.Errorf("%s: %+v", in2, r)
		}
	}
	if g := gist(strings.Repeat("a", 500) + strings.Repeat("b", 500)); len([]rune(g)) != 683 || !strings.HasPrefix(g, "aaa") || !strings.HasSuffix(g, "bbb") {
		t.Errorf("gist %d", len([]rune(g)))
	}
}

package main

import (
	"strings"
	"testing"
)

func TestAddressed(t *testing.T) {
	live := []*Session{
		{ID: "a", Num: 5, Name: "tiny-tts-vocoder", Cwd: "/x/Tiny-Voice"}, {ID: "b", Num: 2, Name: "podcast-download", Cwd: "/x/Tiny-Speech"},
		{ID: "c", Num: 86, Name: "tts-postprocess", Cwd: "/x/Plain-TTS"}, {ID: "d", Num: 8, Name: "label", Cwd: "/x/label"},
		{ID: "e", Num: 98, Name: "interview-review", Cwd: "/x/recorder", Aliases: []string{"recorder-old"}},
	}
	for _, c := range []struct{ text, to, body string }{
		{"For tiny tts, add streaming mode", "a", "For tiny tts, add streaming mode"},
		{"for tiny tts add streaming mode", "a", "for tiny tts add streaming mode"},
		{"tiny tts: add streaming", "a", "tiny tts: add streaming"},
		{"#2 are u downloading", "b", "are u downloading"},
		{"For #2", "b", ""}, {"#5", "a", ""}, {"@5 go", "a", "go"}, {"5: go", "a", "go"}, {"for tiny tts", "a", ""},
		{"podcast-download: stop", "b", "stop"}, {"Podcast-Download stop it", "b", "stop it"}, {"@label fix it", "d", "fix it"}, {"label: fix it", "d", "fix it"},
		{"recorder-old: hi", "e", "hi"},
		{"for tts, faster", "a c", "for tts, faster"},
		{"label the new speakers", "", "label the new speakers"},
		{"to review the results takes an hour", "", "to review the results takes an hour"},
		{"for now, stop", "", "for now, stop"},
		{"Is it downloading?", "", "Is it downloading?"},
		{"#77 hello", "", "#77 hello"},
		{"note: use port 8091", "", "note: use port 8091"},
	} {
		to, body, all := addressed(c.text, live)
		var ids []string
		for _, x := range to {
			ids = append(ids, x.ID)
		}
		if got := strings.Join(ids, " "); got != c.to || body != c.body || all {
			t.Errorf("addressed(%q) = %q %q, want %q %q", c.text, got, body, c.to, c.body)
		}
	}
	if to, body, all := addressed("all: stop", live); !all || body != "stop" || to != nil {
		t.Error("all: is not for everybody")
	}
	if l := likely("is the podcast downloading?", live, nil, "d"); l[0].ID != "b" || l[1].ID != "d" {
		t.Errorf("likely: %s, %s", l[0].Name, l[1].Name)
	}
}

func TestTGParts(t *testing.T) {
	long := strings.Repeat(strings.Repeat("x", 99)+"\n", 90) // 9000
	p := tgParts(long, 3)
	if len(p) != 3 || strings.Join(p, "\n") != long || len(tgParts("hi", 3)) != 1 || len(tgParts(long+long, 3)) != 3 {
		t.Errorf("%d parts", len(p))
	}
}

package main

import (
	"fmt"
	"testing"
	"time"
)

func TestPointIDs(t *testing.T) {
	for in, want := range map[string]string{"": "[]", "14": "[14]", "14, #15 16": "[14 15 16]", "14,x": "!", "-3": "!", "0": "!"} {
		got, err := pointIDs(in)
		s := fmt.Sprint(got)
		if err != nil {
			s = "!"
		}
		if s != want {
			t.Errorf("%q: %s, want %s", in, s, want)
		}
	}
}

func TestFrictionEvent(t *testing.T) {
	for _, c := range [][3]string{
		{"same_file", "src/a, b.py, also changed by lamp", "src/a, b.py|[lamp]"},
		{"same_file", "odd", "|[]"},
		{"claim_wait", "gpu-7:2-3 (held by lamp, chair)", "gpu-7:2-3|[lamp chair]"},
		{"claim_wait", "odd", "|[]"},
	} {
		what, others := frictionEvent(c[0], c[1])
		if got := fmt.Sprintf("%s|%v", what, others); got != c[2] {
			t.Errorf("%s: %s, want %s", c[1], got, c[2])
		}
	}
}

func TestRefusals(t *testing.T) {
	at := time.Now()
	ms := []said{{1, at, "codex", ""}, {2, at, "claude", ""}}
	var r reading
	for _, x := range []struct {
		by, what string
		msg      int64
	}{{"codex", "no release", 1}, {"codex", "twice", 1}, {"codex", "not its message", 2}, {"claude", "", 2}, {"claude", "no such message", 9}} {
		r.Refused = append(r.Refused, struct {
			By   string `json:"by"`
			What string `json:"what"`
			Msg  int64  `json:"msg"`
		}{x.by, x.what, x.msg})
	}
	if got := r.refusals(ms); len(got) != 1 || got[0].What != "no release" || got[0].By != "codex" {
		t.Errorf("%+v", got)
	}
}

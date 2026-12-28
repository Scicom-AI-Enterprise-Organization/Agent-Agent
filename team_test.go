package main

import (
	"testing"
	"time"
)

func TestLeastBusy(t *testing.T) {
	now := time.Now()
	soon := now.Add(time.Hour)
	a, b, c := &Session{ID: "a", Num: 1, Status: "idle"}, &Session{ID: "b", Num: 2, Status: "idle"}, &Session{ID: "c", Num: 3, Status: "busy"}
	list := []*Session{c, b, a}
	for _, x := range []struct {
		what  string
		loads map[string]load
		want  string
	}{
		{"all free: the lowest number", nil, "a"},
		{"between equals the one written to last", map[string]load{"b": {last: now}}, "b"},
		{"a card counts for more than having been written to", map[string]load{"b": {last: now, cards: 1}}, "a"},
		{"one that works, with nothing else to do, before an idle one with a card", map[string]load{"a": {cards: 1}, "b": {mail: 1}}, "c"},
	} {
		if got := leastBusy(list, x.loads); got.ID != x.want {
			t.Errorf("%s: got %s, want %s", x.what, got.ID, x.want)
		}
	}
	a.Status, b.LimitedUntil = "waiting", &soon
	if got := leastBusy(list, map[string]load{"c": {cards: 3}}); got.ID != "c" {
		t.Errorf("not one at a permission prompt or at its usage limit: got %s", got.ID)
	}
	if leastBusy(nil, nil) != nil {
		t.Error("nobody there")
	}
}

func TestLeadOf(t *testing.T) {
	at := func(id, agent string, min int) *Session {
		return &Session{ID: id, Agent: agent, CreatedAt: time.Now().Add(-time.Duration(min) * time.Minute)}
	}
	x1, x2, c1, c2 := at("x1", "codex", 90), at("x2", "codex", 80), at("c1", "claude", 30), at("c2", "claude", 50)
	is := func(want string, team ...*Session) {
		t.Helper()
		got := ""
		if o := leadOf(team); o != nil {
			got = o.ID
		}
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	is("", c1, x1)                         // a pair
	is("c2", x1, x2, c1, c2)               // the Claude Code session there longest
	is("x1", x2, x1, at("x3", "codex", 5)) // no Claude Code: whoever is there longest
	x2.Lead = true
	is("x2", x1, x2, c1, c2) // the user's choice
	is("x2", c1, x2)         // also for a pair
}

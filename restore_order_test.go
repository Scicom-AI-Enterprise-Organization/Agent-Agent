package main

import (
	"strings"
	"testing"
)

func TestRestoreOrder(t *testing.T) {
	list := []*Session{
		{Name: "b-codex", Cwd: "/p/b", Agent: "codex", Num: 1}, {Name: "a-codex", Cwd: "/p/a", Agent: "codex", Num: 2},
		{Name: "b-claude2", Cwd: "/p/b", Agent: "claude", Num: 9}, {Name: "a-claude", Cwd: "/p/a", Agent: "claude", Num: 7},
		{Name: "b-claude1", Cwd: "/p/b", Agent: "claude", Num: 3},
	}
	restoreOrder(list)
	var got []string
	for _, s := range list {
		got = append(got, s.Name)
	}
	if g := strings.Join(got, " "); g != "a-claude a-codex b-claude1 b-claude2 b-codex" {
		t.Error(g)
	}
}

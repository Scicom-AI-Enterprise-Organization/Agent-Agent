package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWaiters(t *testing.T) {
	var w waiters
	if w.wake("a", "x") {
		t.Fatal("woke a session with no waiter")
	}
	old := w.add("a", 1)
	now := w.add("a", 2)
	if _, ok := <-old.ch; ok {
		t.Fatal("the older waiter was not sent home")
	}
	if w.add("a", 1) != nil {
		t.Fatal("an older waiter that reconnects took the place of the newer one")
	}
	w.remove("a", old) // the older one leaving must not take the newer one along
	if !w.wake("a", "hello") || <-now.ch != "hello" {
		t.Fatal("the waiter did not get the text")
	}
	if w.wake("a", "again") {
		t.Fatal("a waiter was used twice")
	}
	x := w.add("a", 3)
	w.drop("a")
	if _, ok := <-x.ch; ok {
		t.Fatal("drop did not send it home")
	}
}

func TestInteractive(t *testing.T) {
	for _, c := range []struct {
		args, entry, tty string
		want             bool
	}{
		{"claude --resume abc", "cli", "/dev/ttys001", true},
		{"claude", "", "/dev/ttys001", true},
		{"claude -p hello", "", "/dev/ttys001", false},
		{"claude --model haiku --print", "cli", "/dev/ttys001", false},
		{"claude", "sdk-cli", "/dev/ttys001", false},
		{"claude", "cli", "", false},
	} {
		if got := interactive(c.args, c.entry, c.tty); got != c.want {
			t.Errorf("%q %q %q: %v", c.args, c.entry, c.tty, got)
		}
	}
}

func TestIsHookWake(t *testing.T) {
	wake := "<task-notification>\n<summary>Stop hook feedback</summary>\n</task-notification>\n<system-reminder>\nStop hook blocking error from command \"Stop\": [agent-agent] You have 1 new message(s).\n</system-reminder>"
	if !isHookWake(wake) {
		t.Error("our own wake-up was not recognised")
	}
	if isHookWake("<task-notification>\n<task-id>b1</task-id>\n<summary>[agent-agent] tests finished</summary>\n</task-notification>") {
		t.Error("a background job was taken for a wake-up")
	}
	if isHookWake(strings.ReplaceAll(wake, fromAA, "lint:")) {
		t.Error("somebody else's hook was taken for ours")
	}
}

func TestWaitHookInstalled(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	for i := 0; i < 2; i++ { // installing again must not add it twice
		if _, err := editHooks(p, "/x/bin/agent-agent", true); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(p)
	var r struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command     string
				AsyncRewake bool
			}
		}
	}
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	for ev, groups := range r.Hooks {
		n := 0
		for _, g := range groups {
			for _, h := range g.Hooks {
				if strings.HasSuffix(h.Command, " hook --wait") && h.AsyncRewake {
					n++
				}
			}
		}
		want := 0
		if ev == "Stop" || ev == "SessionStart" {
			want = 1
		}
		if n != want {
			t.Errorf("%s: %d waiters, want %d", ev, n, want)
		}
	}
	if _, err := editHooks(p, "/x/bin/agent-agent", false); err != nil {
		t.Fatal(err)
	}
	if b, _ = os.ReadFile(p); strings.Contains(string(b), "agent-agent") {
		t.Errorf("left behind after removal: %s", b)
	}
}

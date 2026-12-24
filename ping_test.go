package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRawSSH(t *testing.T) {
	for cmd, want := range map[string]bool{
		"ssh lab1 uptime": true,
		"cd /tmp && ssh -p 2222 -i k root@10.0.0.5 'ls'":    true,
		"for i in 1 2; do ssh lab$i uptime; done":           true,
		"timeout 20 ssh lab1 uptime":                        true,
		"claude-ping exec 'ls ~/.ssh'":                      false,
		"ssh -T git@github.com":                             false,
		"ssh -G lab1":                                       false,
		"ssh-keygen -t ed25519":                             false,
		"grep -rn 'ssh ' docs":                              false,
		"git commit -m 'reconnect when ssh drops the line'": false,
	} {
		if rawSSH(cmd) != want {
			t.Errorf("rawSSH(%q) = %v", cmd, !want)
		}
	}
}

func TestBoxAt(t *testing.T) {
	s := &Server{}
	s.gpus.boxes = []gpuBox{{Name: "lab1", SSH: []string{"-i", "k", "-p", "2222", "root@10.0.0.5"}}, {Name: "lab2", SSH: []string{"10.0.0.5"}}, {Name: "lab3"}}
	for _, c := range []struct{ host, port, want string }{
		{"10.0.0.5", "2222", "lab1"}, {"10.0.0.5", "", "lab2"}, {"10.0.0.9", "22", ""}, {"lab7", "", "lab7"}, {"", "", ""},
	} {
		if got := s.boxAt(c.host, c.port); got != c.want {
			t.Errorf("boxAt(%q, %q) = %q, want %q", c.host, c.port, got, c.want)
		}
	}
	if u := usedResource("CUDA_VISIBLE_DEVICES=2 python x.py", ""); u.host != "" || u.name != "gpu-<box>:2" {
		t.Errorf("a box without a name: %+v", u)
	}
}

func TestLinkCommands(t *testing.T) {
	dir, bin := t.TempDir(), "/opt/aa/agent-agent"
	quiet := func(string, ...any) {}
	linkCommands(dir, bin, quiet)
	linkCommands(dir, bin, quiet)
	ping := filepath.Join(dir, "claude-ping")
	if !linksTo(ping, bin) || !linksTo(filepath.Join(dir, "agent-agent"), bin) {
		t.Fatal("not linked")
	}
	unlinkCommands(dir, bin)
	if _, err := os.Lstat(ping); err == nil {
		t.Error("claude-ping still there after uninstall")
	}
	if err := os.WriteFile(ping, []byte("mine"), 0o755); err != nil { // somebody else's claude-ping
		t.Fatal(err)
	}
	linkCommands(dir, bin, quiet)
	unlinkCommands(dir, bin)
	if b, _ := os.ReadFile(ping); string(b) != "mine" {
		t.Error("another claude-ping was replaced")
	}
}

package ping

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func exitWith(code string) error { return exec.Command("sh", "-c", "exit "+code).Run() }

func TestRetryOnlyWhenTheConnectionFails(t *testing.T) {
	defer func(d time.Duration) { retryDelay = d }(retryDelay)
	retryDelay = time.Millisecond
	for _, c := range []struct {
		code string
		runs int
	}{{"0", 1}, {"1", 1}, {"130", 1}, {"255", 3}} {
		n := 0
		err := retry("x", func() error { n++; return exitWith(c.code) })
		if n != c.runs || (err == nil) != (c.code == "0") {
			t.Errorf("exit %s: ran %d times, err %v; want %d runs", c.code, n, err, c.runs)
		}
	}
	if dropped(errors.New("other")) {
		t.Error("an error that is not ssh's is taken for a dropped connection")
	}
}

func TestDriverLeavesUnsetFieldsToSSH(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	d, err := newDriver(Config{Host: "lab1"})
	if err != nil {
		t.Fatal(err)
	}
	opts := " " + strings.Join(d.sshOpts, " ")
	if d.hostspec != "lab1" || strings.Contains(opts, " -p ") || strings.Contains(opts, " -i ") {
		t.Errorf("alias: %s %s", d.hostspec, opts)
	}
	d, _ = newDriver(Config{Host: "10.0.0.5", Port: "2222", User: "root", Key: "/k"})
	if opts = strings.Join(d.sshOpts, " "); d.hostspec != "root@10.0.0.5" || !strings.HasPrefix(opts, "-p 2222 -i /k ") {
		t.Errorf("full: %s %s", d.hostspec, opts)
	}
}

func TestTarget(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("claude-ping.json", `{"host":"10.0.0.5","port":2222}`)
	write("claude-ping-lab2.json", `{"host":"10.0.0.6","port":"2223"}`)
	for _, c := range []struct{ cmd, cwd, host, port string }{
		{"claude-ping exec 'nvidia-smi'", dir, "10.0.0.5", "2222"},
		{"cd " + dir + " && claude-ping gpu", "/", "10.0.0.5", "2222"},
		{"CLAUDE_PING_CONFIG=claude-ping-lab2.json claude-ping gpu", dir, "10.0.0.6", "2223"},
		{"PING_HOST=lab3 claude-ping gpu", "/", "lab3", ""},
		{"claude-ping gpu", "/", "", ""},
	} {
		if h, p := Target(c.cmd, c.cwd); h != c.host || p != c.port {
			t.Errorf("Target(%q) = %q %q, want %q %q", c.cmd, h, p, c.host, c.port)
		}
	}
	for cmd, want := range map[string]bool{"claude-ping exec ls": true, "cd x && ./claude-ping gpu": true, "agent-agent ping gpu": true,
		"cat claude-ping.json": false, "ls claude-ping": false} {
		if Used(cmd) != want {
			t.Errorf("Used(%q) = %v", cmd, !want)
		}
	}
}

func TestClosedPipeDoesNotRunTheCommandAgain(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude-ping")
	if out, err := exec.Command("go", "build", "-o", bin, "../cmd/claude-ping").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	// Like ssh: exits 255 when it cannot write its output.
	fake := "#!/bin/sh\necho run >> " + dir + "/runs\ntrap '' PIPE\nyes 2>/dev/null\nexit 255\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", bin+" exec x | head -1")
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "PING_HOST=lab1", "HOME="+dir)
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "y\n" {
		t.Errorf("%v: %q", err, out)
	}
	time.Sleep(2500 * time.Millisecond) // a retry would come after 2 s
	if b := mustRead(t, dir+"/runs"); b != "run\n" && b != "run" {
		t.Errorf("ran more than once: %q", b)
	}
}

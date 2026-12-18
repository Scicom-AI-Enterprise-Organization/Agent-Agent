package main

// Running on a Linux machine (a GPU box, a server): the same supervisor, pointed at the
// same Postgres as the laptop. There is no menu bar and no VS Code extension here;
// sessions run in tmux, and that is how they are typed into and reopened.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func isLinux() bool { return runtime.GOOS == "linux" }

// linuxBootTime reads the boot time from /proc/stat ("btime 1796523111").
func linuxBootTime() int64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "btime ") {
			n, _ := strconv.ParseInt(strings.TrimSpace(line[6:]), 10, 64)
			return n
		}
	}
	return 0
}

// procCwd is the working directory of a process.
func procCwd(pid int) string {
	if isLinux() {
		p, _ := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
		return p
	}
	out, _ := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output()
	cwd := ""
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "n") {
			cwd = l[1:]
		}
	}
	return cwd
}

// tmuxPaneOf finds the tmux pane a process runs in, by its terminal. This is how a session
// that never told us its pane (found by the scan, not by a hook) can still be typed into.
func tmuxPaneOf(pid int) string {
	tty := ttyOf(pid)
	if tty == "" {
		return ""
	}
	out, err := exec.Command("tmux", "list-panes", "-a", "-F", "#{pane_tty} #{pane_id}").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if t, id, ok := strings.Cut(strings.TrimSpace(line), " "); ok && t == tty {
			return id
		}
	}
	return ""
}

// tmuxOpen starts a detached tmux session running a restore launcher.
func tmuxOpen(sess *Session, launcher string) error {
	name := "aa-" + filepath.Base(sess.Cwd) + "-" + sess.ID[:min(6, len(sess.ID))]
	name = strings.Map(func(r rune) rune {
		if r == '.' || r == ':' || r == ' ' {
			return '-'
		}
		return r
	}, name)
	args := []string{"new-session", "-d", "-s", name}
	if st, err := os.Stat(sess.Cwd); err == nil && st.IsDir() {
		args = append(args, "-c", sess.Cwd)
	}
	if out, err := exec.Command("tmux", append(args, launcher)...).CombinedOutput(); err != nil {
		return fmt.Errorf("tmux: %v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

const systemdUnit = `[Unit]
Description=Agent-Agent supervisor for Claude Code sessions
After=network-online.target

[Service]
ExecStart=%s serve
Restart=always
RestartSec=5
Environment=PATH=%s

[Install]
WantedBy=default.target
`

// installLinux: binary, settings, database tables, hooks, MCP tools, and a systemd user
// service that keeps the supervisor running.
func installLinux(cfg Config, args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	dsn := fs.String("dsn", "", "Postgres connection string of the database shared with your other machines")
	judge := fs.String("judge", "", "claude (ask a small model if the goal is done) or none")
	machine := fs.String("machine", "", "this machine's name on the dashboard (default: its hostname)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	fmt.Println("Installing Agent-Agent on", cfg.Machine)

	binDir := filepath.Join(cfg.Home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	bin := filepath.Join(binDir, "agent-agent")
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, _ = filepath.EvalSymlinks(self); self != bin {
		if err := copyFile(self, bin, 0o755); err != nil {
			return err
		}
	}
	if dir := filepath.Join(home, ".local", "bin"); dirExists(dir) {
		link := filepath.Join(dir, "agent-agent")
		_ = os.Remove(link)
		_ = os.Symlink(bin, link)
	}
	step("binary: %s", bin)

	have := readKV(filepath.Join(cfg.Home, "env"))
	kv := map[string]string{}
	if *dsn != "" {
		kv["AA_DSN"] = *dsn
	} else if have["AA_DSN"] == "" && os.Getenv("AA_DSN") == "" {
		kv["AA_DSN"] = guessDSN()
	}
	if *judge != "" {
		kv["AA_JUDGE"] = *judge
	}
	if *machine != "" {
		kv["AA_MACHINE"] = *machine
	}
	if have["AA_TARGET"] == "" {
		kv["AA_TARGET"] = "tmux"
	}
	if have["AA_DIGEST_AT"] == "" {
		kv["AA_DIGEST_AT"] = "" // one digest is enough: the laptop writes it
	}
	if err := saveSettings(cfg.Home, kv); err != nil {
		return err
	}
	cfg = loadConfig()
	step("settings: %s (this machine is %q)", filepath.Join(cfg.Home, "env"), cfg.Machine)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := ensureDatabase(ctx, cfg.DSN); err != nil {
		return fmt.Errorf("postgres (%s): %w\n  pass the shared database with --dsn 'postgres://user:pass@host:5432/agent_agent'", maskDSN(cfg.DSN), err)
	}
	st, err := openStore(ctx, cfg.DSN, cfg.Machine)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	st.Close()
	step("postgres: %s", maskDSN(cfg.DSN))

	if changed, err := editHooks(filepath.Join(home, ".claude", "settings.json"), bin, true); err != nil {
		return fmt.Errorf("hooks: %w", err)
	} else if changed {
		step("hooks added to ~/.claude/settings.json")
	} else {
		step("hooks already in ~/.claude/settings.json")
	}

	claude := claudeBin()
	_ = exec.Command(claude, "mcp", "remove", "--scope", "user", "agent-agent").Run()
	if out, err := exec.Command(claude, "mcp", "add", "--scope", "user", "agent-agent", "--", bin, "mcp").CombinedOutput(); err != nil {
		step("MCP: could not register (%s). Run: claude mcp add --scope user agent-agent -- %s mcp", strings.TrimSpace(string(out)), bin)
	} else {
		step("MCP tools registered (user scope)")
	}
	installCodex(bin, step)

	path := strings.Join([]string{filepath.Join(home, ".local", "bin"), "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}, ":")
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	started := false
	if err := os.MkdirAll(unitDir, 0o755); err == nil {
		unit := filepath.Join(unitDir, "agent-agent.service")
		if err := os.WriteFile(unit, []byte(fmt.Sprintf(systemdUnit, bin, path)), 0o644); err == nil {
			_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
			if exec.Command("systemctl", "--user", "enable", "--now", "agent-agent.service").Run() == nil {
				_ = exec.Command("systemctl", "--user", "restart", "agent-agent.service").Run()
				started = true
				step("supervisor running as a systemd user service (agent-agent.service)")
				if exec.Command("loginctl", "enable-linger", os.Getenv("USER")).Run() != nil {
					step("to keep it running while you are logged out: sudo loginctl enable-linger %s", os.Getenv("USER"))
				}
			}
		}
	}
	if !started { // no systemd for this user (a container, an old box): run it detached
		_ = exec.Command("pkill", "-f", bin+" serve").Run()
		logf, _ := os.OpenFile(filepath.Join(cfg.Home, "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		cmd := exec.Command("setsid", bin, "serve")
		cmd.Stdout, cmd.Stderr = logf, logf
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("could not start the supervisor: %w", err)
		}
		step("supervisor started (no systemd user session here, so it will not come back after a reboot: run `%s serve` from your own startup)", bin)
	}
	fmt.Printf("\nDone. %s now reports to the shared database; its sessions show up on your dashboard.\n", cfg.Machine)
	fmt.Println("Run claude inside tmux on this machine: that is how the supervisor types into a session.")
	return nil
}

func uninstallLinux(cfg Config) error {
	home, _ := os.UserHomeDir()
	_ = exec.Command("systemctl", "--user", "disable", "--now", "agent-agent.service").Run()
	_ = os.Remove(filepath.Join(home, ".config", "systemd", "user", "agent-agent.service"))
	_ = exec.Command("pkill", "-f", filepath.Join(cfg.Home, "bin", "agent-agent")+" serve").Run()
	if _, err := editHooks(filepath.Join(home, ".claude", "settings.json"), filepath.Join(cfg.Home, "bin", "agent-agent"), false); err != nil {
		fmt.Println("hooks:", err)
	}
	_ = exec.Command(claudeBin(), "mcp", "remove", "--scope", "user", "agent-agent").Run()
	uninstallCodex(filepath.Join(cfg.Home, "bin", "agent-agent"))
	_ = os.Remove(filepath.Join(home, ".local", "bin", "agent-agent"))
	fmt.Printf("Removed the service, hooks and MCP server. Kept %s and the database.\n", cfg.Home)
	return nil
}

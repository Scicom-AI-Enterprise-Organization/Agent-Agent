package main

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Home       string        // ~/.agent-agent
	DSN        string        // Postgres connection string
	Addr       string        // daemon listen address (loopback only)
	Judge      string        // "claude" (ask a small model whether the goal is done) or "none"
	JudgeModel string        // model alias for the judge
	InferModel string        // model alias for suggesting a goal from a session's history
	MaxNudges  int           // Stop-hook continues per goal before it is marked stalled
	MaxWakes   int           // watchdog wakes in a row (no human prompt) before stalled
	IdleWake   time.Duration // idle this long with an active goal -> watchdog wakes it
	Recheck    time.Duration // after a "waiting on a job" stop, check back after this long
	MsgWake    time.Duration // idle this long with unread messages -> watchdog wakes it
	Tick       time.Duration // watchdog period
	Restore    bool          // reopen sessions after a reboot
	Target     string        // where restores open: vscode | terminal
	Workspace  string        // VS Code workspace to open before restoring
	AutoResume bool          // type ResumeText into sessions that died on a network error
	ResumeText string
}

// settingKeys are the keys the dashboard may write to ~/.agent-agent/env.
var settingKeys = []string{"AA_JUDGE", "AA_JUDGE_MODEL", "AA_INFER_MODEL", "AA_MAX_NUDGES", "AA_MAX_WAKES", "AA_IDLE_WAKE",
	"AA_RECHECK", "AA_MSG_WAKE", "AA_RESTORE", "AA_TARGET", "AA_VSCODE_WORKSPACE", "AA_AUTO_RESUME", "AA_RESUME_TEXT"}

// saveSettings rewrites the given keys in ~/.agent-agent/env and keeps every other line.
func saveSettings(dir string, kv map[string]string) error {
	path := filepath.Join(dir, "env")
	var lines []string
	if b, err := os.ReadFile(path); err == nil {
		for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
			k, _, _ := strings.Cut(strings.TrimSpace(l), "=")
			if _, replaced := kv[strings.TrimSpace(k)]; !replaced {
				lines = append(lines, l)
			}
		}
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		lines = append(lines, k+"="+strings.ReplaceAll(kv[k], "\n", " "))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadConfig reads ~/.agent-agent/env (KEY=VALUE lines), then lets the environment override it.
func loadConfig() Config {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".agent-agent")
	file := map[string]string{}
	if f, err := os.Open(filepath.Join(dir, "env")); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if k, v, ok := strings.Cut(line, "="); ok {
				file[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
		f.Close()
	}
	get := func(k, def string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		if v, ok := file[k]; ok && v != "" {
			return v
		}
		return def
	}
	num := func(k string, def int) int {
		if n, err := strconv.Atoi(get(k, "")); err == nil {
			return n
		}
		return def
	}
	dur := func(k string, def time.Duration) time.Duration {
		if d, err := time.ParseDuration(get(k, "")); err == nil {
			return d
		}
		return def
	}
	return Config{
		Home:       dir,
		DSN:        get("AA_DSN", "postgres:///agent_agent?host=/tmp"),
		Addr:       get("AA_ADDR", "127.0.0.1:7717"),
		Judge:      get("AA_JUDGE", "claude"),
		JudgeModel: get("AA_JUDGE_MODEL", "haiku"),
		InferModel: get("AA_INFER_MODEL", "sonnet"),
		MaxNudges:  num("AA_MAX_NUDGES", 25),
		MaxWakes:   num("AA_MAX_WAKES", 12),
		IdleWake:   dur("AA_IDLE_WAKE", 15*time.Minute),
		Recheck:    dur("AA_RECHECK", 10*time.Minute),
		MsgWake:    dur("AA_MSG_WAKE", 20*time.Second),
		Tick:       dur("AA_TICK", 15*time.Second),
		Restore:    get("AA_RESTORE", "1") != "0",
		Target:     get("AA_TARGET", "terminal"),
		Workspace:  get("AA_VSCODE_WORKSPACE", ""),
		AutoResume: get("AA_AUTO_RESUME", "1") != "0",
		ResumeText: get("AA_RESUME_TEXT", "update"),
	}
}

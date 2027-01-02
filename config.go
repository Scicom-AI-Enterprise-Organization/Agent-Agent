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
	MaxWakes   int           // watchdog wakes in a row that the session never picked up, before stalled
	IdleWake   time.Duration // idle this long with an active goal -> watchdog wakes it
	Recheck    time.Duration // after a "waiting on a job" stop, check back after this long (when nothing better is known)
	SmartWake  bool          // work out from the session itself when to check back and what to say then
	WakeMax    time.Duration // never leave a waiting session unchecked longer than this
	MsgWake    time.Duration // idle this long with unread messages -> watchdog wakes it
	RuleCheck  time.Duration // read a session against the rules at most this often; 0: only when asked
	PointAsk   time.Duration // put to Claude Code what Codex raised and it did not answer for this long; 0: never
	PairRead   time.Duration // read what a Claude Code and a Codex wrote to each other at most this often; 0: only when asked
	SwapAt     int           // an account is low once a window of its limits is this full, in percent
	TypeQuiet  time.Duration // no key pressed in its terminal for this long -> nobody is typing there
	Tick       time.Duration // watchdog period
	Restore    bool          // reopen sessions after a reboot
	Target     string        // where restores open: vscode | terminal
	Workspace  string        // VS Code workspace to open before restoring
	AutoResume bool          // type ResumeText into sessions that died on a network error
	ResumeText string
	Machine    string        // this machine's name in a database shared by several supervisors
	CheckTime  time.Duration // how long a goal's check command may run
	BackupAt   string        // "12:00": when the database is backed up; empty = never
	BackupDir  string        // where a second copy goes; empty = nowhere
	MemLimit   float64       // GB one program of an agent may take when memory runs short; 0 = no guard (memguard.go)
	BackupKeep int           // how many are kept in each place
	CodexTrim  bool          // keep Codex logs small by themselves (trim.go)
	CodexKeep  int           // days until an untouched Codex conversation is deleted; 0 = never
	DigestAt   string        // "08:00": when the daily digest is written; empty = never
	TGToken    string        // Telegram bot token; empty = Telegram off
	TGChat     string        // the chat the bot talks to (set by pairing)
	TGNotify   string        // which notifications go to Telegram
	TGModel    string        // what answers in Telegram
	TGAPI      string        // API base, overridable for tests
}

func defaultTarget() string {
	if isLinux() {
		return "tmux"
	}
	return "terminal"
}

func hostName() string {
	h, _ := os.Hostname()
	h = strings.TrimSuffix(h, ".local")
	if i := strings.Index(h, "."); i > 0 {
		h = h[:i]
	}
	if h == "" {
		h = "local"
	}
	return strings.ToLower(h)
}

// settingKeys are the keys the dashboard may write to ~/.agent-agent/env.
var settingKeys = []string{"AA_JUDGE", "AA_JUDGE_MODEL", "AA_INFER_MODEL", "AA_MAX_NUDGES", "AA_MAX_WAKES", "AA_IDLE_WAKE",
	"AA_RECHECK", "AA_SMART_WAKE", "AA_WAKE_MAX", "AA_MSG_WAKE", "AA_RESTORE", "AA_TARGET", "AA_VSCODE_WORKSPACE", "AA_AUTO_RESUME", "AA_RESUME_TEXT",
	"AA_CHECK_TIMEOUT", "AA_DIGEST_AT", "AA_TELEGRAM_TOKEN", "AA_TELEGRAM_CHAT", "AA_TELEGRAM_NOTIFY", "AA_TELEGRAM_MODEL", "AA_RULE_CHECK", "AA_PAIR_READ", "AA_POINT_ASK", "AA_SWAP_AT",
	"AA_BACKUP_AT", "AA_BACKUP_DIR", "AA_BACKUP_KEEP", "AA_CODEX_TRIM", "AA_CODEX_KEEP", "AA_MEM_LIMIT"}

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
	// getRaw: like get, but a key that is present and empty stays empty (it means "off")
	getRaw := func(k, def string) string {
		if v, ok := os.LookupEnv(k); ok {
			return v
		}
		if v, ok := file[k]; ok {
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
		SmartWake:  get("AA_SMART_WAKE", "1") != "0",
		WakeMax:    dur("AA_WAKE_MAX", 2*time.Hour),
		MsgWake:    dur("AA_MSG_WAKE", 20*time.Second),
		RuleCheck:  dur("AA_RULE_CHECK", 3*time.Hour),
		PairRead:   dur("AA_PAIR_READ", time.Hour),
		PointAsk:   dur("AA_POINT_ASK", 2*time.Hour),
		SwapAt:     num("AA_SWAP_AT", 90),
		TypeQuiet:  dur("AA_TYPE_QUIET", time.Minute),
		Tick:       dur("AA_TICK", 15*time.Second),
		Restore:    get("AA_RESTORE", "1") != "0",
		Target:     get("AA_TARGET", defaultTarget()),
		Workspace:  get("AA_VSCODE_WORKSPACE", ""),
		AutoResume: get("AA_AUTO_RESUME", "1") != "0",
		ResumeText: get("AA_RESUME_TEXT", "update"),
		Machine:    get("AA_MACHINE", hostName()),
		CheckTime:  dur("AA_CHECK_TIMEOUT", 2*time.Minute),
		DigestAt:   getRaw("AA_DIGEST_AT", "08:00"),
		BackupAt:   getRaw("AA_BACKUP_AT", "12:00"),
		BackupDir:  get("AA_BACKUP_DIR", ""),
		MemLimit:   memLimit(get("AA_MEM_LIMIT", "6")),
		BackupKeep: num("AA_BACKUP_KEEP", 14),
		CodexTrim:  get("AA_CODEX_TRIM", "1") != "0",
		CodexKeep:  num("AA_CODEX_KEEP", 30),
		TGToken:    get("AA_TELEGRAM_TOKEN", ""),
		TGChat:     get("AA_TELEGRAM_CHAT", ""),
		TGNotify:   get("AA_TELEGRAM_NOTIFY", "blocked,stalled,done,permission,limited,swap,memory,dead,digest"),
		TGModel:    get("AA_TELEGRAM_MODEL", "sonnet"), // on real messages it chose better than haiku, and as fast
		TGAPI:      get("AA_TELEGRAM_API", "https://api.telegram.org"),
	}
}

// memLimit: a number of GB. What is not one keeps the guard on: it must not go off by a typing error.
func memLimit(v string) float64 {
	if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 {
		return n
	}
	return 6
}

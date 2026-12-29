package main

// startagent.go: opens a new Claude Code or Codex session from the dashboard or the CLI, in the
// place chosen in Settings (VS Code, Terminal, tmux), on the model and effort asked for.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type startWant struct {
	Agent, Cwd, Model, Effort, Name, Prompt string
	Yolo                                    bool // never asks for permission
}

var (
	effortRe  = regexp.MustCompile(`^[a-z]{2,20}$`)
	startHead = fromAA + " You are connected to the other sessions now. Read what you were told at the start about who works in this folder. Do nothing else until you are given work: say only that you are ready, and stop."
)

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// checkName: a session name is one word, and not one that means something else.
func checkName(name string) error {
	if name == "" || strings.ContainsAny(name, " \t\n") || name == "all" || name == "user" || numRe.MatchString(name) || strings.HasPrefix(name, "#") {
		return errors.New("name must be one word (dashes are fine), not 'all', 'user' or a number")
	}
	return nil
}

// startArgs is the command line of the new session. id is Claude Code's session id; Codex picks its own.
func startArgs(w startWant, id string) []string {
	var args []string
	if w.Agent == "codex" {
		if w.Model != "" {
			args = append(args, "-m", w.Model)
		}
		if w.Effort != "" {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", w.Effort))
		}
		if w.Yolo {
			args = append(args, codexYolo)
		}
		if w.Prompt == "" {
			w.Prompt = startHead // Codex runs no hook, and so joins nothing, before its first prompt
		}
	} else {
		args = append(args, "--session-id", id)
		if w.Model != "" {
			args = append(args, "--model", w.Model)
		}
		if w.Effort != "" {
			args = append(args, "--effort", w.Effort)
		}
		if w.Yolo {
			args = append(args, "--permission-mode", "bypassPermissions")
		}
	}
	if w.Prompt != "" {
		args = append(args, "--", w.Prompt)
	}
	return args
}

func (s *Server) startAgent(ctx context.Context, w startWant) (string, error) {
	cfg := s.c()
	label, bin := "Claude Code", ""
	switch w.Agent {
	case "claude":
		bin = claudeBin()
		if w.Effort != "" && !validEffort(w.Effort) {
			return "", fmt.Errorf("effort %q: use %s", w.Effort, strings.Join(efforts, ", "))
		}
	case "codex":
		label, bin = "Codex", codexBin()
		if err := codexEffort(w.Model, w.Effort); err != nil {
			return "", err
		}
	default:
		return "", errors.New("start claude or codex")
	}
	if _, err := exec.LookPath(bin); bin == "" || err != nil {
		return "", fmt.Errorf("%s is not installed on this computer", label)
	}
	if w.Model != "" && !modelRe.MatchString(w.Model) {
		return "", fmt.Errorf("model %q is not a model name", w.Model)
	}
	if w.Cwd == "~" || strings.HasPrefix(w.Cwd, "~/") {
		h, _ := homeDir()
		w.Cwd = h + w.Cwd[1:]
	}
	if !filepath.IsAbs(w.Cwd) {
		return "", errors.New("give the whole path of the folder, starting with / or ~")
	}
	w.Cwd = filepath.Clean(w.Cwd)
	if fi, err := os.Stat(w.Cwd); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("there is no folder %s", home(w.Cwd))
	}
	if w.Name != "" {
		if err := checkName(w.Name); err != nil {
			return "", err
		}
		var clash bool
		_ = s.st.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE name=$1 AND status NOT IN ('ended','dead'))`, w.Name).Scan(&clash)
		if clash {
			return "", fmt.Errorf("name %q is taken by another live session", w.Name)
		}
	}
	id := newUUID()
	runDir := filepath.Join(cfg.Home, "run")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return "", err
	}
	launcher, pidFile := filepath.Join(runDir, id+".sh"), filepath.Join(runDir, id+".pid")
	var b strings.Builder
	b.WriteString("#!/bin/bash -l\n")
	fmt.Fprintf(&b, "rm -f %s\ncd %s || exit 1\n", shq(launcher), shq(w.Cwd))
	fmt.Fprintf(&b, "echo $$ > %s\n", shq(pidFile)) // exec keeps the pid: how the new session is recognised
	b.WriteString("exec " + shq(bin))
	for _, a := range startArgs(w, id) {
		b.WriteString(" " + shq(a))
	}
	b.WriteString("\n")
	if err := os.WriteFile(launcher, []byte(b.String()), 0o700); err != nil {
		return "", err
	}
	tab := w.Name
	if tab == "" {
		tab = w.Agent + ": " + filepath.Base(w.Cwd)
	}
	where, err := openTerminal(cfg, id, w.Cwd, launcher, tab, false)
	if err != nil {
		_ = os.Remove(launcher)
		return "", err
	}
	if cfg.Target == "vscode" {
		bringVSCode()
	}
	go s.awaitStart(context.WithoutCancel(ctx), w, id, pidFile)
	on := strings.TrimSpace(w.Model + " " + w.Effort)
	if on != "" {
		on = " on " + on
	}
	return fmt.Sprintf("Starting %s%s in %s, in %s.", label, on, home(w.Cwd), where), nil
}

// awaitStart waits for the new session to report in, gives it its name and puts the start on record.
func (s *Server) awaitStart(ctx context.Context, w startWant, id, pidFile string) {
	defer os.Remove(pidFile)
	since := time.Now()
	for time.Since(since) < 15*time.Minute { // it may first ask whether the folder is trusted
		time.Sleep(time.Second)
		sid := ""
		if w.Agent == "claude" {
			_ = s.st.db.QueryRow(ctx, `SELECT id FROM sessions WHERE id=$1`, id).Scan(&sid)
		} else if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			_ = s.st.db.QueryRow(ctx, `SELECT id FROM sessions WHERE agent='codex' AND machine=$1 AND pid=$2 AND pid>0 AND created_at>=$3
				ORDER BY created_at DESC LIMIT 1`, s.st.Machine, pid, since.Add(-time.Second)).Scan(&sid)
		}
		if sid == "" {
			continue
		}
		if w.Name != "" {
			if err := s.st.Rename(ctx, sid, w.Name); err != nil {
				log.Printf("start: name %s: %v", w.Name, err)
			}
		}
		s.st.Event(ctx, sid, "started", strings.TrimSpace("by you, on "+orText(w.Model, "the default model")+" "+w.Effort))
		return
	}
	log.Printf("start: the new %s session in %s did not report in", w.Agent, w.Cwd)
}

func orText(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// openTerminal runs a launcher script in a new terminal, in the place chosen in Settings.
func openTerminal(cfg Config, id, cwd, launcher, name string, busy bool) (string, error) {
	switch cfg.Target {
	case "tmux":
		return "a detached tmux session (tmux ls)", tmuxOpen(&Session{ID: id, Cwd: cwd}, launcher)
	case "vscode":
		dir := filepath.Join(cfg.Home, "pending")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		job, _ := json.Marshal(map[string]any{"sid": id, "cwd": cwd, "launcher": launcher, "busy": busy, "name": name})
		tmp := filepath.Join(dir, "."+id+".tmp")
		if err := os.WriteFile(tmp, job, 0o644); err != nil {
			return "", err
		}
		old, _ := filepath.Glob(filepath.Join(dir, "*"+id+".json"))
		for _, f := range old {
			_ = os.Remove(f)
		}
		// VS Code takes them by name: the time in front keeps the order when it opens later than they were written
		return "a VS Code terminal", os.Rename(tmp, filepath.Join(dir, fmt.Sprintf("%d-%s.json", time.Now().UnixNano(), id)))
	}
	script := fmt.Sprintf(`tell application "Terminal" to do script %s`, asQuote(shq(launcher)))
	if out, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
		return "", fmt.Errorf("Terminal: %v %s", err, strings.TrimSpace(string(out)))
	}
	return "a Terminal window", nil
}

func bringVSCode() {
	if os.Getenv("AA_TEST_NO_OPEN") == "" {
		_ = exec.Command("open", "-a", "Visual Studio Code").Run()
	}
}

type codexModel struct {
	Slug    string   `json:"slug"`
	Name    string   `json:"name"`
	Default string   `json:"default"` // effort
	Efforts []string `json:"efforts"`
}

// codexModels is Codex's own list of what this account can use, as it last fetched it.
func codexModels() []codexModel {
	b, err := os.ReadFile(filepath.Join(codexHome(), "models_cache.json"))
	if err != nil {
		return nil
	}
	var d struct {
		Models []struct {
			Slug       string `json:"slug"`
			Name       string `json:"display_name"`
			Visibility string `json:"visibility"`
			Default    string `json:"default_reasoning_level"`
			Levels     []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
		} `json:"models"`
	}
	if json.Unmarshal(b, &d) != nil {
		return nil
	}
	var out []codexModel
	for _, m := range d.Models {
		if m.Visibility != "list" || !modelRe.MatchString(m.Slug) {
			continue
		}
		c := codexModel{Slug: m.Slug, Name: orText(m.Name, m.Slug), Default: m.Default}
		for _, l := range m.Levels {
			c.Efforts = append(c.Efforts, l.Effort)
		}
		out = append(out, c)
	}
	return out
}

func codexEffort(model, effort string) error {
	if effort == "" {
		return nil
	}
	if !effortRe.MatchString(effort) {
		return fmt.Errorf("effort %q is not one Codex knows", effort)
	}
	for _, m := range codexModels() {
		if m.Slug == model && len(m.Efforts) > 0 && !strings.Contains(" "+strings.Join(m.Efforts, " ")+" ", " "+effort+" ") {
			return fmt.Errorf("effort %q: %s takes %s", effort, m.Name, strings.Join(m.Efforts, ", "))
		}
	}
	return nil
}

// handleStart tells the dialog what there is to choose from.
func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	folders, yolo := []string{}, map[string]bool{}
	rows, err := s.st.db.Query(ctx, `SELECT cwd, agent, mode FROM sessions WHERE machine=$1 AND cwd<>'' ORDER BY last_seen DESC NULLS LAST LIMIT 300`, s.st.Machine)
	if err == nil {
		seen := map[string]bool{}
		for rows.Next() {
			var cwd, agent, mode string
			if rows.Scan(&cwd, &agent, &mode) != nil {
				continue
			}
			if _, had := yolo[agent]; !had { // as the last one was
				yolo[agent] = mode == "bypassPermissions"
			}
			if fi, err := os.Stat(cwd); !seen[cwd] && len(folders) < 12 && err == nil && fi.IsDir() {
				folders = append(folders, home(cwd))
			}
			seen[cwd] = true
		}
		rows.Close()
	}
	_, noClaude := exec.LookPath(claudeBin())
	writeJSON(w, map[string]any{"target": s.c().Target, "folders": folders, "yolo": yolo, "claude": noClaude == nil, "codex": codexBin() != "", "codex_models": codexModels()})
}

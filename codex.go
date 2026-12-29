package main

// Codex CLI sessions. Codex reads Claude Code style hooks (same events, same JSON in and out), so
// they go through the same /hook handler. What differs:
//   - Interactive Codex runs its threads in one shared background server (`codex app-server`).
//     Hooks and MCP servers are started by that server, not under the terminal, so the terminal
//     (the `codex` TUI process) is found by the session's folder.
//   - Transcripts are Codex rollouts (~/.codex/sessions/…/rollout-*.jsonl), read here.
//   - Reopening is `codex resume <id>`; a session with no terminal found is woken with
//     `codex queue --thread <id> --message … --resume`.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The Codex hook events we listen to. PermissionRequest stands in for Claude's Notification.
var codexHookEvents = []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "PermissionRequest", "Stop", "SessionEnd"}

const codexYolo = "--dangerously-bypass-approvals-and-sandbox"

func codexBin() string {
	if p, err := exec.LookPath("codex"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{home + "/.local/bin/codex", "/opt/homebrew/bin/codex", "/usr/local/bin/codex"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func codexHome() string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// codexKind tells the codex processes apart: the interactive TUI (a session's terminal), the
// shared background server, and the rest (exec runs, MCP, sandbox helpers).
func codexKind(pid int, p procInfo) string {
	if filepath.Base(p.Comm) != "codex" {
		if b := filepath.Base(p.Comm); b != "node" || !strings.Contains(psArgs(pid), "codex") {
			return ""
		}
	}
	return codexKindOf(psArgs(pid))
}

func codexKindOf(args string) string {
	a := " " + args + " "
	switch {
	case strings.Contains(a, " app-server"), strings.Contains(a, "code-mode-host"):
		return "server"
	case strings.Contains(a, " exec "), strings.Contains(a, " e "), strings.Contains(a, " mcp"), strings.Contains(a, " queue "),
		strings.Contains(a, " sandbox "), strings.Contains(a, " review "), strings.Contains(a, " login"):
		return "other"
	}
	return "tui"
}

// agentAncestor walks up from pid to the agent that runs it: a claude process, a codex TUI or
// exec run (its pid), or the shared codex server (pid 0: the session is found by its folder).
func agentAncestor(pid int) (int, string) {
	for i := 0; pid > 1 && i < 12; i++ {
		p, ok := psInfo(pid)
		if !ok {
			return 0, ""
		}
		if isClaudeProc(pid, p) {
			return pid, "claude"
		}
		switch codexKind(pid, p) {
		case "server":
			return 0, "codex"
		case "tui", "other":
			return pid, "codex"
		}
		pid = p.PPID
	}
	return 0, ""
}

// codexAlive: the pid exists and is still a codex terminal or exec run (guards against pid reuse).
func codexAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	p, ok := psInfo(pid)
	if !ok {
		return false
	}
	k := codexKind(pid, p)
	return k == "tui" || k == "other"
}

// agentAlive: the session's own process is still running.
func agentAlive(s *Session) bool {
	if s.Agent == "codex" {
		return codexAlive(s.PID)
	}
	return claudeAlive(s.PID)
}

// inDir: dir is top or below it. A Codex session's folder moves along with its commands.
func inDir(dir, top string) bool {
	if sameDir(dir, top) {
		return true
	}
	rel, err := filepath.Rel(top, dir)
	return err == nil && top != "" && dir != "" && rel != ".." && !strings.HasPrefix(rel, "../")
}

func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// codexProc is one running codex process. What it is does not change, so each is looked at once:
// there can be a hundred `codex exec` runs, and every session's terminal is searched for among them.
type codexProc struct {
	args, kind, cwd, resumed string // cwd, start and resumed (the session it was opened to continue): terminals only
	start                    time.Time
}

var codexSeen struct {
	mu sync.Mutex
	m  map[int]codexProc
}

func codexProcs() map[int]codexProc {
	out, err := exec.Command("pgrep", "-x", "codex").Output()
	if err != nil {
		return nil
	}
	all, _ := exec.Command("ps", "-axo", "pid=,args=").Output()
	args := map[int]string{}
	for _, l := range strings.Split(string(all), "\n") {
		pid, rest, _ := strings.Cut(strings.TrimSpace(l), " ")
		if n, err := strconv.Atoi(pid); err == nil {
			args[n] = strings.TrimSpace(rest)
		}
	}
	codexSeen.mu.Lock()
	defer codexSeen.mu.Unlock()
	now, list := map[int]codexProc{}, map[int]codexProc{}
	for _, f := range strings.Fields(string(out)) {
		pid, _ := strconv.Atoi(f)
		a, ok := args[pid]
		if pid <= 1 || !ok {
			continue
		}
		p, had := codexSeen.m[pid]
		if !had || p.args != a {
			p = codexProc{args: a, kind: codexKindOf(a)}
			if p.kind == "tui" {
				p.cwd, p.start = procCwd(pid), procStart(pid)
				if m := codexResumeRe.FindStringSubmatch(" " + a); m != nil {
					p.resumed = m[1]
				}
			}
		}
		list[pid] = p
		if p.kind != "tui" || p.cwd != "" && !p.start.IsZero() { // else look again
			now[pid] = p
		}
	}
	codexSeen.m = now
	return list
}

// codexTUIs lists the running codex terminals in a folder, newest first.
func codexTUIs(cwd string) []int {
	all := codexProcs()
	var pids []int
	for pid, p := range all {
		if p.kind == "tui" && sameDir(p.cwd, cwd) {
			pids = append(pids, pid)
		}
	}
	sort.Slice(pids, func(i, j int) bool {
		a, b := all[pids[i]].start, all[pids[j]].start
		return a.After(b) || a.Equal(b) && pids[i] > pids[j]
	})
	return pids
}

// codexTerminal finds the terminal of a Codex session reported by the shared server: a codex
// TUI in the session's folder that no other live session has. Newest first, since a session
// reports in as soon as its terminal starts.
func (s *Server) codexTerminal(ctx context.Context, id, cwd string) int {
	return s.codexTerminalAfter(ctx, id, cwd, time.Time{}, false)
}

// A Codex session whose terminal closed (SessionEnd) and that was then given a terminal started
// in its folder: most likely `codex resume`, but its own hooks have not said so yet.
func provisional(s *Session) bool {
	return s.LastEvent == "SessionEnd" || s.LastEvent == "codex-reattach"
}

// codexTerminalAfter: as codexTerminal, only terminals started after `after`. A terminal held
// provisionally is free for a session whose own hook just arrived (strict=false); with strict, a
// terminal anyone holds is skipped. A terminal started with `codex resume <id>` says whose it is: it
// goes to that session whoever holds it, and to no other for as long as that session is open.
func (s *Server) codexTerminalAfter(ctx context.Context, id, cwd string, after time.Time, strict bool) int {
	taken, open := map[int]bool{}, map[string]bool{}
	if list, err := s.st.SessionsMine(ctx); err == nil {
		for _, o := range list {
			if o.ID != id && o.Agent == "codex" && o.PID > 0 && (strict || !provisional(o)) {
				taken[o.PID] = true
			}
			open[o.ID] = o.ID != id && o.Status != "ended" && o.Status != "dead" && o.LastEvent != "SessionEnd"
		}
	}
	tuis := codexTUIs(cwd)
	for _, pid := range tuis {
		if codexResumed(pid) == id && (after.IsZero() || !procStart(pid).Before(after.Add(-2*time.Second))) {
			_ = s.st.Exec(ctx, `UPDATE sessions SET pid=0 WHERE agent='codex' AND pid=$1 AND id<>$2`, pid, id)
			return pid
		}
	}
	for _, pid := range tuis {
		if taken[pid] || open[codexResumed(pid)] || (!after.IsZero() && procStart(pid).Before(after.Add(-2*time.Second))) {
			continue
		}
		if !strict {
			// it is this session's now: a session that only held it provisionally lets go
			_ = s.st.Exec(ctx, `UPDATE sessions SET pid=0 WHERE agent='codex' AND pid=$1 AND id<>$2`, pid, id)
		}
		return pid
	}
	return 0
}

// codexResumed: the session a terminal was started to continue, "" when it was started without one.
func codexResumed(pid int) string {
	if m := codexResumeRe.FindStringSubmatch(" " + psArgs(pid)); m != nil {
		return m[1]
	}
	return ""
}

// codexMode reads the approval mode a codex terminal was started with.
func codexMode(pid int) string {
	a := " " + psArgs(pid) + " "
	if strings.Contains(a, " --yolo ") || strings.Contains(a, " "+codexYolo+" ") {
		return "bypassPermissions"
	}
	return ""
}

// codexQueue wakes a session that has no terminal we can type into: Codex queues the message
// on the thread and resumes it on the shared server.
func codexQueue(s *Session, text string) error {
	bin := codexBin()
	if bin == "" {
		return errors.New("codex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "queue", "--thread", s.ID, "--message", text, "--resume")
	cmd.Dir = s.Cwd
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("codex queue: %v %s", err, head(strings.TrimSpace(string(out)), 200))
	}
	return nil
}

// ---- rollouts ----

func isCodexRollout(path string) bool {
	return strings.HasPrefix(filepath.Base(path), "rollout-") || strings.Contains(path, "/.codex/sessions/")
}

// codexSource: what started a thread, from the first line of its rollout: "cli" or "vscode" for a
// terminal, "exec" for a one-off run; "" when it does not say.
func codexSource(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	line, _ := bufio.NewReaderSize(io.LimitReader(f, 8<<20), 1<<16).ReadBytes('\n')
	var l struct {
		Payload struct {
			Source any `json:"source"`
		} `json:"payload"`
	}
	_ = json.Unmarshal(line, &l)
	src, _ := l.Payload.Source.(string) // a subagent's is an object
	return src
}

type rolloutLine struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Message          string `json:"message"`
		LastAgentMessage string `json:"last_agent_message"`
		Error            *struct {
			Message string   `json:"message"`
			Info    codexErr `json:"codex_error_info"`
		} `json:"error"`
	} `json:"payload"`
}

// codexErr is why a turn failed. Codex writes a plain word ("usage_limit_exceeded"), or for a
// failed request an object: {"response_too_many_failed_attempts":{"http_status_code":429}}.
type codexErr struct {
	Kind string
	HTTP int // 0 when it got no answer at all
}

func (c *codexErr) UnmarshalJSON(b []byte) error {
	*c = codexErr{}
	if json.Unmarshal(b, &c.Kind) == nil {
		return nil
	}
	var o map[string]json.RawMessage
	if json.Unmarshal(b, &o) != nil {
		return nil // a form we do not know must not hide that the turn failed
	}
	for k, v := range o {
		var d struct {
			HTTP int `json:"http_status_code"`
		}
		_ = json.Unmarshal(v, &d)
		c.Kind, c.HTTP = k, d.HTTP
	}
	return nil
}

// class is the error in the words Claude Code uses, which limited and retryable go by.
func (c codexErr) class(message string) string {
	request := strings.HasPrefix(c.Kind, "response_") || c.Kind == "http_connection_failed"
	switch {
	case strings.Contains(c.Kind, "usage_limit") || strings.Contains(c.Kind, "rate_limit"):
		return "rate_limit"
	case c.HTTP == 429 || tooManyRe.MatchString(message):
		return tooManyErr
	case c.Kind == "server_overloaded" || c.Kind == "internal_server_error" || request && (c.HTTP == 0 || c.HTTP >= 500):
		return "server_error"
	case request:
		return "invalid_request" // 400, 401, 403: the same again would fail the same way
	}
	return c.Kind
}

func (l rolloutLine) text() string {
	var b strings.Builder
	for _, c := range l.Payload.Content {
		if c.Type == "input_text" || c.Type == "output_text" || c.Type == "text" {
			b.WriteString(c.Text)
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// codexHistory is readHistory for a rollout: what the person typed, and the agent's last message.
func codexHistory(path, resumeText string) (history, error) {
	var h history
	f, err := os.Open(path)
	if err != nil {
		return h, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	user, compacted := []byte(`"role":"user"`), []byte(`"type":"compacted"`)
	for sc.Scan() {
		line := sc.Bytes()
		if !containsBytes(line, user) && !containsBytes(line, compacted) {
			continue
		}
		var l rolloutLine
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		if l.Type == "compacted" {
			// earlier prompts were folded into the compaction: keep its summary when it has one
			if m := strings.TrimSpace(l.Payload.Message); m != "" {
				h.Summary = m
			}
			continue
		}
		if l.Type != "response_item" || l.Payload.Type != "message" || l.Payload.Role != "user" {
			continue
		}
		t := l.text()
		if !humanPrompt(t, resumeText) {
			continue // <environment_context>, AGENTS.md and the like start with "<"
		}
		h.Total++
		h.Prompts = append(h.Prompts, t)
	}
	if err := sc.Err(); err != nil {
		return h, err
	}
	h.Last = codexLastAssistant(path)
	return h, nil
}

func containsBytes(b, sub []byte) bool { return strings.Contains(string(b), string(sub)) }

// tailLines calls fn on each line of the last 512 KB of a file.
func tailLines(path string, fn func([]byte)) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	const window = 512 << 10
	if st, err := f.Stat(); err == nil && st.Size() > window {
		_, _ = f.Seek(st.Size()-window, io.SeekStart)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		fn(sc.Bytes())
	}
	return true
}

// codexLastAssistant: the newest assistant text in a rollout.
func codexLastAssistant(path string) string {
	last := ""
	tailLines(path, func(b []byte) {
		var l rolloutLine
		if json.Unmarshal(b, &l) != nil || l.Type != "response_item" || l.Payload.Type != "message" || l.Payload.Role != "assistant" {
			return
		}
		if t := l.text(); t != "" {
			last = t
		}
	})
	return last
}

// codexLastTurn is lastTurn for a rollout: the newest prompt or finished turn. A turn that
// ended on an error comes back as an API error, the way Claude Code writes one.
func codexLastTurn(path string) (lastEntry, bool) {
	var last lastEntry
	found := false
	tailLines(path, func(b []byte) {
		var l rolloutLine
		if json.Unmarshal(b, &l) != nil {
			return
		}
		switch {
		case l.Type == "response_item" && l.Payload.Type == "message" && l.Payload.Role == "user" && humanPrompt(l.text(), ""):
			last, found = lastEntry{Type: "user", Timestamp: l.Timestamp}, true
		case l.Type == "event_msg" && l.Payload.Type == "task_started":
			// whatever started it, an earlier error is behind it: a resume text is no human prompt
			last, found = lastEntry{Type: "user", Timestamp: l.Timestamp}, true
		case l.Type == "event_msg" && l.Payload.Type == "task_complete":
			e := lastEntry{Type: "assistant", Timestamp: l.Timestamp}
			if l.Payload.Error != nil {
				e.IsAPIErr = true
				e.Error = l.Payload.Error.Info.class(l.Payload.Error.Message)
				e.Message.Content, _ = json.Marshal(l.Payload.Error.Message)
			}
			last, found = e, true
		}
	})
	return last, found
}

// ---- install ----

// installCodex adds our hooks to ~/.codex/hooks.json and registers the MCP tools with Codex.
// Codex asks once, the next time a Codex session starts, whether to trust the new hooks.
func installCodex(bin string, step func(string, ...any)) {
	codex := codexBin()
	if codex == "" {
		return
	}
	path := filepath.Join(codexHome(), "hooks.json")
	if changed, err := editHooksFor(path, bin, true, codexHookEvents, " --agent codex"); err != nil {
		step("Codex hooks: %v", err)
	} else if changed {
		step("Codex hooks added to %s. Codex asks you to trust them when a Codex session next starts", home(path))
	} else {
		step("Codex hooks already in %s", home(path))
	}
	secs := codexAskSecs // registering again starts our entry afresh: a timeout the user set is put back
	if b, err := os.ReadFile(codexConfigPath()); err == nil && codexToolSecs(string(b)) > 0 {
		secs = codexToolSecs(string(b))
	}
	_ = exec.Command(codex, "mcp", "remove", "agent-agent").Run()
	if out, err := exec.Command(codex, "mcp", "add", "agent-agent", "--", bin, "mcp").CombinedOutput(); err != nil {
		step("Codex MCP: could not register (%s). Run: codex mcp add agent-agent -- %s mcp", strings.TrimSpace(string(out)), bin)
	} else {
		step("Codex MCP tools registered")
		if err := setCodexToolSecs(secs); err != nil { // without it an ask from Codex waits 45 s at most
			step("Codex MCP: could not set the tool timeout (%v). Add tool_timeout_sec = %d under [mcp_servers.agent-agent] in %s", err, codexAskSecs, home(codexConfigPath()))
		}
	}
}

func uninstallCodex(bin string) {
	codex := codexBin()
	if codex == "" {
		return
	}
	if _, err := editHooksFor(filepath.Join(codexHome(), "hooks.json"), bin, false, codexHookEvents, " --agent codex"); err != nil {
		fmt.Println("Codex hooks:", err)
	}
	_ = exec.Command(codex, "mcp", "remove", "agent-agent").Run()
}

func home(p string) string {
	h, _ := os.UserHomeDir()
	if h != "" && strings.HasPrefix(p, h) {
		return "~" + strings.TrimPrefix(p, h)
	}
	return p
}

// codexHookTarget fills in the terminal of a Codex session when the shared server ran the hook:
// kept from before while that terminal lives, otherwise looked up by folder.
func (s *Server) codexHookTarget(ctx context.Context, req *hookReq, in hookIn) {
	if req.PID > 0 {
		return // an exec run, or a terminal running its own threads
	}
	if old, _ := s.st.Session(ctx, in.SessionID); old != nil && old.PID > 0 && codexAlive(old.PID) {
		req.PID = old.PID
		return
	}
	if pid := s.codexTerminal(ctx, in.SessionID, in.Cwd); pid > 0 {
		req.PID, req.Host = pid, hostApp(pid)
	}
}

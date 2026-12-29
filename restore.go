package main

// What used to be continue-claude-code (csr): reopen sessions after a reboot, pick up
// claude processes the hooks never reported, and resume sessions that died on a network error.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	goneGrace    = 5 * time.Minute  // process missing this long (same boot) -> exited
	restoreGrace = 15 * time.Minute // a restore that never reported back -> exited
	maxResumes   = 5
)

var bootRe = regexp.MustCompile(`sec = (\d+)`)

// bootTime is kern.boottime's seconds: a stable id for "this boot".
func bootTime() int64 {
	if isLinux() {
		return linuxBootTime()
	}
	out, err := exec.Command("sysctl", "-n", "kern.boottime").Output()
	if err != nil {
		return 0
	}
	if m := bootRe.FindSubmatch(out); m != nil {
		n, _ := strconv.ParseInt(string(m[1]), 10, 64)
		return n
	}
	return 0
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// sessionRunning: is some process already running this session id (`claude --resume <id>`,
// `codex resume <id>`)?
func sessionRunning(id string) bool {
	return exec.Command("pgrep", "-f", "--", "resume[ =]"+id).Run() == nil
}

func apiUp() bool {
	c := &http.Client{Timeout: 4 * time.Second}
	resp, err := c.Get("https://api.anthropic.com")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

// lifecycle is the part of the sweep that decides alive / gone / restore. It returns the
// sessions that are alive right now (the only ones the rest of the sweep may type into).
func (s *Server) lifecycle(ctx context.Context, list []*Session) []*Session {
	st, cfg, now, boot := s.st, s.c(), time.Now(), bootTime()
	var alive, restore []*Session
	for _, sess := range list {
		if sess.Agent == "codex" && !agentAlive(sess) && sess.Boot == boot && sess.Status != "restoring" {
			if sess.LastEvent == "SessionEnd" && sess.GoneSince != nil {
				// its terminal closed: a codex started in its folder since then is most likely
				// `codex resume` of it, which tells nobody until its first prompt
				if pid := s.codexTerminalAfter(ctx, sess.ID, sess.Cwd, *sess.GoneSince, true); pid > 0 {
					_ = st.Exec(ctx, `UPDATE sessions SET pid=$2, gone_since=NULL, last_event='codex-reattach',
						host=COALESCE(NULLIF($3,''), host) WHERE id=$1`, sess.ID, pid, hostApp(pid))
					st.Event(ctx, sess.ID, "revived", fmt.Sprintf("codex terminal found again (pid %d)", pid))
					sess.PID, sess.GoneSince = pid, nil
				}
			} else if !provisional(sess) {
				// its terminal was not found when it reported in, or was replaced: look again
				if pid := s.codexTerminal(ctx, sess.ID, sess.Cwd); pid > 0 {
					_ = st.Exec(ctx, `UPDATE sessions SET pid=$2, host=COALESCE(NULLIF($3,''), host) WHERE id=$1`, sess.ID, pid, hostApp(pid))
					sess.PID = pid
				}
			}
		}
		if sess.Agent == "codex" && sess.Status == "restoring" && sess.GoneSince != nil && !(sess.PID > 0 && agentAlive(sess)) {
			// Codex says nothing until its next prompt, but the terminal it was reopened in names it
			for _, pid := range codexTUIs(sess.Cwd) {
				if codexResumed(pid) == sess.ID && !procStart(pid).Before(sess.GoneSince.Add(-2*time.Second)) {
					_ = st.Exec(ctx, `UPDATE sessions SET pid=0 WHERE agent='codex' AND pid=$1 AND id<>$2`, pid, sess.ID)
					_ = st.Exec(ctx, `UPDATE sessions SET pid=$2, idle_since=now(), host=COALESCE(NULLIF($3,''), host) WHERE id=$1`, sess.ID, pid, hostApp(pid))
					st.Event(ctx, sess.ID, "revived", fmt.Sprintf("its terminal is open again (pid %d)", pid))
					sess.PID = pid
					break
				}
			}
		}
		if sess.PID > 0 && agentAlive(sess) {
			if sess.Boot != boot || sess.GoneSince != nil || sess.Status == "restoring" {
				expr := "status"
				if sess.Status == "restoring" {
					expr = "'idle'"
				}
				_ = st.Exec(ctx, `UPDATE sessions SET boot=$2, gone_since=NULL, status=`+expr+` WHERE id=$1`, sess.ID, boot)
			}
			alive = append(alive, sess)
			continue
		}
		switch {
		case sess.Status == "restoring":
			if sess.GoneSince != nil && now.Sub(*sess.GoneSince) > restoreGrace {
				_ = st.SetStatus(ctx, sess.ID, "dead")
				st.Event(ctx, sess.ID, "dead", "restore never reported back")
			}
		case sess.Boot != 0 && boot != 0 && sess.Boot != boot:
			// it was open when the machine went down
			if cfg.Restore && !sessionRunning(sess.ID) {
				restore = append(restore, sess)
			} else {
				_ = st.SetStatus(ctx, sess.ID, "dead")
				st.Event(ctx, sess.ID, "dead", "not reopened after restart")
			}
		case sess.GoneSince == nil:
			_ = st.Exec(ctx, `UPDATE sessions SET gone_since=now() WHERE id=$1`, sess.ID)
		case now.Sub(*sess.GoneSince) > goneGrace:
			_ = st.SetStatus(ctx, sess.ID, "dead")
			st.Event(ctx, sess.ID, "dead", fmt.Sprintf("pid %d gone", sess.PID))
			if g, _ := st.ActiveGoal(ctx, sess.ID); g != nil {
				st.Notify(ctx, sess.ID, "dead", sess.Name+" exited with its goal unfinished",
					"Goal: "+head(g.Text, 300)+"\nReopen it from the dashboard and it picks the goal up again.")
			}
		}
	}
	if len(restore) > 0 && s.busy.TryLock() {
		// mark first so the next sweep doesn't queue them again
		for _, sess := range restore {
			_ = st.Exec(ctx, `UPDATE sessions SET status='restoring', boot=$2, gone_since=now() WHERE id=$1`, sess.ID, boot)
		}
		go func() {
			defer s.busy.Unlock()
			s.restoreAll(context.Background(), restore)
		}()
	}
	return alive
}

// restoreOrder: folder by folder, in each Claude Code first and then Codex, the oldest first.
func restoreOrder(list []*Session) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Cwd != b.Cwd {
			return a.Cwd < b.Cwd
		}
		if x, y := a.Agent == "codex", b.Agent == "codex"; x != y {
			return y
		}
		return a.Num < b.Num
	})
}

func (s *Server) restoreAll(ctx context.Context, list []*Session) {
	restoreOrder(list)
	cfg := s.c()
	for i := 0; i < 24 && !apiUp(); i++ { // wait up to ~2 min for the network
		time.Sleep(5 * time.Second)
	}
	if cfg.Target == "terminal" {
		_ = exec.Command("open", "-a", "Terminal").Run()
		time.Sleep(2 * time.Second)
	}
	for _, sess := range list {
		if err := s.reopen(ctx, sess, sess.Status == "busy", "after restart"); err != nil {
			log.Printf("restore %s: %v", sess.Name, err)
			s.st.Event(ctx, sess.ID, "restore_failed", err.Error())
		}
		time.Sleep(time.Second)
	}
	if cfg.Target == "vscode" {
		args := []string{"-a", "Visual Studio Code"}
		if cfg.Workspace != "" {
			args = append(args, cfg.Workspace)
		}
		_ = exec.Command("open", args...).Run()
	}
}

// reopen starts `claude --resume` for a session in the configured place (VS Code or Terminal).
func (s *Server) reopen(ctx context.Context, sess *Session, wasBusy bool, why string, extra ...string) error {
	cfg := s.c()
	if sessionRunning(sess.ID) || (sess.PID > 0 && agentAlive(sess)) {
		return fmt.Errorf("already running")
	}
	self, err := os.Executable()
	if err != nil {
		self = "agent-agent"
	}
	prog, args := "claude", []string{"--resume", sess.ID}
	switch {
	case sess.Agent == "codex":
		prog, args = "codex", []string{"resume", sess.ID}
		if sess.Mode == "bypassPermissions" {
			args = append(args, codexYolo)
		}
	case sess.Mode == "acceptEdits", sess.Mode == "auto", sess.Mode == "bypassPermissions", sess.Mode == "dontAsk", sess.Mode == "plan":
		args = append(args, "--permission-mode", sess.Mode)
	}
	if sess.Agent != "codex" {
		args = append(args, extra...)
	}
	if wasBusy {
		args = append(args, "The laptop restarted while you were working on this. Continue where you left off.")
	}
	runDir := filepath.Join(cfg.Home, "run")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return err
	}
	launcher := filepath.Join(runDir, sess.ID+".sh")
	var b strings.Builder
	b.WriteString("#!/bin/bash -l\n")
	fmt.Fprintf(&b, "cd %s || cd ~\n", shq(sess.Cwd))
	fmt.Fprintf(&b, "rm -f %s\n", shq(launcher))
	// last check at launch time: never open a second copy of a running session
	fmt.Fprintf(&b, "if %s live %s; then echo 'session %s is already running, not reopening'; exit 0; fi\n", shq(self), shq(sess.ID), sess.ID)
	b.WriteString("exec " + prog)
	for _, a := range args {
		b.WriteString(" " + shq(a))
	}
	b.WriteString("\n")
	if err := os.WriteFile(launcher, []byte(b.String()), 0o755); err != nil {
		return err
	}
	_ = s.st.Exec(ctx, `UPDATE sessions SET status='restoring', boot=$2, gone_since=now() WHERE id=$1`, sess.ID, bootTime())
	where := "Terminal"
	if cfg.Target == "tmux" {
		where = "tmux"
		if err := tmuxOpen(sess, launcher); err != nil {
			return err
		}
	} else if cfg.Target == "vscode" {
		where = "VS Code"
		dir := filepath.Join(cfg.Home, "pending")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		job, _ := json.Marshal(map[string]any{"sid": sess.ID, "cwd": sess.Cwd, "launcher": launcher,
			"busy": wasBusy, "name": termName(cfg, sess, prog)})
		tmp := filepath.Join(dir, "."+sess.ID+".tmp")
		if err := os.WriteFile(tmp, job, 0o644); err != nil {
			return err
		}
		if old, _ := filepath.Glob(filepath.Join(dir, "*"+sess.ID+".json")); len(old) > 0 {
			for _, f := range old {
				_ = os.Remove(f)
			}
		}
		// VS Code takes them by name: the time in front keeps the order when it opens later than they were written
		if err := os.Rename(tmp, filepath.Join(dir, fmt.Sprintf("%d-%s.json", time.Now().UnixNano(), sess.ID))); err != nil {
			return err
		}
	} else {
		script := fmt.Sprintf(`tell application "Terminal" to do script %s`, asQuote(shq(launcher)))
		if out, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
			return fmt.Errorf("Terminal: %v %s", err, strings.TrimSpace(string(out)))
		}
	}
	detail := why + ", in " + where
	if wasBusy {
		detail += " (was busy)"
	}
	s.st.Event(ctx, sess.ID, "restored", detail)
	return nil
}

// ---- scan: claude processes the hooks never reported (started before install) ----

var (
	resumeRe = regexp.MustCompile(`--resume[= ]([0-9a-f]{8}-[0-9a-f-]{27})`)
	modeRe   = regexp.MustCompile(`--permission-mode[= ]([A-Za-z]+)`)
	nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)
)

func (s *Server) scan(ctx context.Context) {
	out, err := exec.Command("pgrep", "-x", "claude").Output()
	if err != nil {
		return
	}
	home, _ := os.UserHomeDir()
	for _, f := range strings.Fields(string(out)) {
		pid, _ := strconv.Atoi(f)
		if pid <= 1 {
			continue
		}
		if known, _ := s.st.SessionByPID(ctx, pid); known != nil {
			continue
		}
		args := psArgs(pid)
		if strings.Contains(args, " -p") || strings.Contains(args, "--print") || strings.Contains(args, " mcp") {
			continue // headless helpers (our own judge included), not sessions
		}
		cwd := procCwd(pid)
		if cwd == "" {
			continue
		}
		pdir := filepath.Join(home, ".claude", "projects", nonAlnum.ReplaceAllString(cwd, "-"))
		id := ""
		if m := resumeRe.FindStringSubmatch(args); m != nil {
			id = m[1]
		} else {
			id = s.newestTranscript(ctx, pdir, procStart(pid))
		}
		if id == "" {
			continue
		}
		if old, _ := s.st.Session(ctx, id); old != nil && old.PID > 0 && old.PID != pid && claudeAlive(old.PID) {
			continue // that session already belongs to another live process
		}
		mode := ""
		if strings.Contains(args, "--dangerously-skip-permissions") {
			mode = "bypassPermissions"
		}
		if m := modeRe.FindStringSubmatch(args); m != nil {
			mode = m[1]
		}
		sess, _, err := s.st.Touch(ctx, touch{ID: id, Cwd: cwd, Transcript: filepath.Join(pdir, id+".jsonl"),
			Event: "scan", PID: pid, Mode: mode, Host: hostApp(pid), Boot: bootTime()})
		if err == nil {
			// no hook told us what it is doing: a transcript written in the last 2 minutes means mid-turn
			if info, e := os.Stat(sess.Transcript); e == nil && time.Since(info.ModTime()) < 2*time.Minute {
				_ = s.st.SetStatus(ctx, sess.ID, "busy")
			}
			s.st.Event(ctx, sess.ID, "start", fmt.Sprintf("found running (pid %d)", pid))
		}
	}
}

// ---- Codex terminals before their first prompt ----
//
// Codex writes nothing (no rollout, no hook) until its first prompt, so a new Codex terminal
// has no session to show. It is listed as pending instead, by its folder, until it reports in.
// The same goes for a terminal whose conversation closed and that nobody typed in since.

type pendingTerm struct {
	PID     int       `json:"pid"`
	Cwd     string    `json:"cwd"`
	Started time.Time `json:"started"`
	Host    string    `json:"host"`
	Agent   string    `json:"agent"`
}

func (s *Server) scanCodex(ctx context.Context) {
	var list []pendingTerm
	var servers []int
	for pid, p := range codexProcs() {
		if p.kind == "server" {
			servers = append(servers, pid)
		}
		if p.kind != "tui" {
			continue
		}
		if known, _ := s.st.SessionByPID(ctx, pid); known != nil && known.GoneSince == nil && known.Status != "dead" && known.Status != "ended" {
			continue
		}
		if p.cwd == "" {
			continue
		}
		list = append(list, pendingTerm{PID: pid, Cwd: p.cwd, Started: p.start, Host: hostApp(pid), Agent: "codex"})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Started.After(list[j].Started) })
	list = s.reattachCodex(ctx, list, servers)
	s.pendMu.Lock()
	s.pending = list
	s.pendMu.Unlock()
}

var codexResumeRe = regexp.MustCompile(` resume (?:.* )?([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?: |$)`)

// reattachCodex gives terminals back to the sessions they show, and returns the rest. Codex says
// nothing when a conversation is opened again, only at its next prompt. Two things tell all the same:
// the terminal was started with `codex resume <id>` after the session was last heard of, or Codex's
// server went away under the terminals (its update, a crash) and the one started since has the
// session's log open: the terminal connected again by itself.
func (s *Server) reattachCodex(ctx context.Context, list []pendingTerm, servers []int) []pendingTerm {
	if len(list) == 0 {
		return list
	}
	closed, err := s.st.ClosedCodex(ctx)
	if err != nil || len(closed) == 0 {
		return list
	}
	give := map[int]*Session{}
	named := map[int]bool{} // terminals that say which session they are
	taken := func(id string) bool {
		for _, c := range give {
			if c.ID == id {
				return true
			}
		}
		return false
	}
	for _, t := range list {
		m := codexResumeRe.FindStringSubmatch(" " + psArgs(t.PID))
		if m == nil {
			continue
		}
		for _, c := range closed {
			if c.ID == m[1] && t.Started.After(c.LastSeen) && !taken(c.ID) {
				give[t.PID], named[t.PID] = c, true
			}
		}
	}
	for _, srv := range servers {
		since := procStart(srv)
		var open map[string]bool
		for _, c := range closed {
			if since.IsZero() || !since.After(c.LastSeen) || c.Transcript == "" || taken(c.ID) {
				continue // a server from before it closed may still hold its log for a while
			}
			if open == nil {
				open = openBy(srv)
			}
			if !open[realPath(c.Transcript)] {
				continue
			}
			// only when there is no doubt which terminal and which session: one of each in the folder
			var terms []int
			for _, t := range list {
				if !named[t.PID] && t.Started.Before(c.LastSeen) && sameDir(t.Cwd, c.Cwd) {
					terms = append(terms, t.PID)
				}
			}
			rivals := 0
			for _, o := range closed {
				if o.ID != c.ID && sameDir(o.Cwd, c.Cwd) && open[realPath(o.Transcript)] && !taken(o.ID) {
					rivals++
				}
			}
			if len(terms) == 1 && rivals == 0 && give[terms[0]] == nil {
				give[terms[0]] = c
			}
		}
	}
	rest := []pendingTerm{}
	for _, t := range list {
		c := give[t.PID]
		if c == nil || s.st.Exec(ctx, `UPDATE sessions SET pid=$2, boot=$3, gone_since=NULL, status='idle', idle_since=now(),
			last_event='codex-reattach', host=COALESCE(NULLIF($4,''), host) WHERE id=$1`, c.ID, t.PID, bootTime(), t.Host) != nil {
			rest = append(rest, t)
			continue
		}
		s.st.Event(ctx, c.ID, "revived", fmt.Sprintf("its codex terminal has it open again (pid %d)", t.PID))
	}
	return rest
}

// pendingTerms: the Codex terminals still waiting for their first prompt, minus any a session
// has claimed since the last scan.
func (s *Server) pendingTerms(held map[int]bool) []pendingTerm {
	s.pendMu.Lock()
	defer s.pendMu.Unlock()
	out := []pendingTerm{}
	for _, p := range s.pending {
		if !held[p.PID] {
			out = append(out, p)
		}
	}
	return out
}

func procStart(pid int) time.Time {
	out, _ := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	t, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006", strings.Join(strings.Fields(string(out)), " "), time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

// newestTranscript: the newest transcript in a project folder written since the process
// started and not already tracked.
func (s *Server) newestTranscript(ctx context.Context, pdir string, since time.Time) string {
	entries, err := os.ReadDir(pdir)
	if err != nil || since.IsZero() {
		return ""
	}
	best, bestT := "", since
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().Before(bestT) {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".jsonl")
		if known, _ := s.st.Session(ctx, id); known != nil && known.Status != "dead" && known.Status != "ended" {
			continue
		}
		best, bestT = id, info.ModTime()
	}
	return best
}

// ---- auto-resume after a network error ----

type lastEntry struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	IsAPIErr  bool      `json:"isApiErrorMessage"`
	Error     string    `json:"error"`
	APIError  string    `json:"apiError"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// lastTurn returns the newest user/assistant entry of a transcript.
func lastTurn(path string) (lastEntry, bool) {
	if isCodexRollout(path) {
		return codexLastTurn(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return lastEntry{}, false
	}
	defer f.Close()
	const window = 512 << 10
	if st, err := f.Stat(); err == nil && st.Size() > window {
		_, _ = f.Seek(st.Size()-window, io.SeekStart)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	var last lastEntry
	found := false
	for sc.Scan() {
		var e lastEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil && (e.Type == "user" || e.Type == "assistant") {
			last, found = e, true
		}
	}
	return last, found
}

var netErrRe = regexp.MustCompile(`(?i)reach the API|ENOTFOUND|EAI_AGAIN|ECONNREFUSED|ECONNRESET|ETIMEDOUT|EHOSTUNREACH|ENETUNREACH|socket|network|connection|timed out|fetch failed|overloaded|internal server|disconnected|error sending request`)

// retryable: network / transient failures only. Auth, billing, rate limits and bad requests
// are not worth typing "update" at.
func retryable(e lastEntry) bool {
	switch e.Error {
	case "authentication_failed", "oauth_org_not_allowed", "account_on_hold", "verification_required",
		"billing_error", "rate_limit", "invalid_request", "model_not_found", "max_output_tokens", "cloud_credential_error":
		return false
	}
	a := e.APIError
	if a == "connection_failed" || strings.Contains(a, "timeout") || strings.Contains(a, "network") || strings.Contains(a, "connection") {
		return true
	}
	if e.Error == "server_error" || e.Error == "overloaded" {
		return true
	}
	return netErrRe.Match(e.Message.Content)
}

// autoResume types ResumeText into live sessions whose last transcript entry is a network
// error, once the API is reachable again. Read from the transcript, because no Stop hook
// fires for these errors.
func (s *Server) autoResume(ctx context.Context, alive []*Session) {
	cfg := s.c()
	if !cfg.AutoResume {
		return
	}
	now := time.Now()
	up := 0 // 0 unknown, 1 up, 2 down
	for _, sess := range alive {
		if s.transcriptOf(ctx, sess) == "" {
			continue
		}
		last, ok := lastTurn(sess.Transcript)
		if !ok || !last.IsAPIErr || !retryable(last) {
			if sess.ResumeTries > 0 {
				_ = s.st.Exec(ctx, `UPDATE sessions SET resume_tries=0, resume_at=NULL WHERE id=$1`, sess.ID)
			}
			continue
		}
		if info, err := os.Stat(sess.Transcript); err != nil || now.Sub(info.ModTime()) < 20*time.Second {
			continue // let a blip settle
		}
		if sess.ResumeAt != nil && now.Sub(*sess.ResumeAt) < 90*time.Second {
			continue // give the last attempt time to land
		}
		if sess.ResumeTries >= maxResumes {
			if sess.ResumeTries == maxResumes {
				_ = s.st.Exec(ctx, `UPDATE sessions SET resume_tries=resume_tries+1 WHERE id=$1`, sess.ID)
				s.st.Event(ctx, sess.ID, "stop_failure", fmt.Sprintf("gave up resuming after %d attempts", maxResumes))
			}
			continue
		}
		if s.typing(sess) {
			continue
		}
		if up == 0 {
			up = 2
			if apiUp() {
				up = 1
			}
		}
		if up != 1 {
			return // still offline, try next sweep
		}
		_ = s.st.Exec(ctx, `UPDATE sessions SET resume_tries=resume_tries+1, resume_at=now(), last_wake=now() WHERE id=$1`, sess.ID)
		if err := s.typeIn(sess, cfg.ResumeText); err != nil {
			s.st.Event(ctx, sess.ID, "wake_failed", "resume: "+err.Error())
			continue
		}
		s.st.Event(ctx, sess.ID, "resumed", fmt.Sprintf("API reachable again, typed %q (attempt %d)", cfg.ResumeText, sess.ResumeTries+1))
	}
}

// termName: what a reopened VS Code terminal is called.
func termName(cfg Config, sess *Session, prog string) string {
	if sess.Name != "" {
		return sess.Name
	}
	return prog + ": " + filepath.Base(sess.Cwd)
}

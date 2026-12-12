package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Server struct {
	mu      sync.RWMutex
	cfg     Config
	st      *Store
	started time.Time
	busy    sync.Mutex // one restore pass at a time
	ticks   int
}

// c returns the current config (the dashboard can change settings while we run).
func (s *Server) c() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Server) reload() {
	cfg := loadConfig()
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
}

func runServe(cfg Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var st *Store
	var err error
	for i := 0; ; i++ { // Postgres may still be starting at login
		st, err = openStore(ctx, cfg.DSN)
		if err == nil {
			break
		}
		log.Printf("postgres not ready (%v), retrying", err)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(min(i+1, 10)) * time.Second):
		}
	}
	defer st.Close()
	s := &Server{cfg: cfg, st: st, started: time.Now()}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if err := st.db.Ping(r.Context()); err != nil {
			http.Error(w, err.Error(), 503)
			return
		}
		fmt.Fprintln(w, "ok agent-agent", version)
	})
	mux.HandleFunc("POST /hook", s.handleHook)
	mux.HandleFunc("POST /op", s.handleOp)
	s.routes(mux)

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: localOnly(mux), ReadHeaderTimeout: 5 * time.Second}
	go s.watchdog(ctx)
	go func() { <-ctx.Done(); srv.Shutdown(context.Background()) }()
	log.Printf("agent-agent %s listening on %s (judge=%s)", version, cfg.Addr, cfg.Judge)
	if err := srv.Serve(ln); err != http.ErrServerClosed {
		return err
	}
	return nil
}

// ---------------- hooks ----------------

type hookReq struct {
	Input json.RawMessage `json:"input"`
	PID   int             `json:"pid"`
	Pane  string          `json:"pane"`
	Host  string          `json:"host"`
}

type hookIn struct {
	SessionID        string `json:"session_id"`
	TranscriptPath   string `json:"transcript_path"`
	Cwd              string `json:"cwd"`
	Event            string `json:"hook_event_name"`
	Source           string `json:"source"`
	Prompt           string `json:"prompt"`
	StopHookActive   bool   `json:"stop_hook_active"`
	LastAssistant    string `json:"last_assistant_message"`
	Message          string `json:"message"`
	NotificationType string `json:"notification_type"`
	Reason           string `json:"reason"`
	PermissionMode   string `json:"permission_mode"`
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func addContext(event, text string) map[string]any {
	if text == "" {
		return map[string]any{}
	}
	return map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": event, "additionalContext": text}}
}

func block(reason string) map[string]any {
	return map[string]any{"decision": "block", "reason": reason}
}

func (s *Server) handleHook(w http.ResponseWriter, r *http.Request) {
	var req hookReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var in hookIn
	if err := json.Unmarshal(req.Input, &in); err != nil || in.SessionID == "" {
		writeJSON(w, map[string]any{})
		return
	}
	out, err := s.hook(r.Context(), req, in)
	if err != nil {
		log.Printf("hook %s %s: %v", in.Event, in.SessionID, err)
		out = map[string]any{}
	}
	writeJSON(w, out)
}

var goalPrefix = regexp.MustCompile(`(?is)^\s*goal\s*:\s*(.+?)\s*$`)

const fromAA = "[agent-agent]"

func (s *Server) hook(ctx context.Context, req hookReq, in hookIn) (map[string]any, error) {
	st := s.st
	sess, revived, err := st.Touch(ctx, touch{ID: in.SessionID, Cwd: in.Cwd, Transcript: in.TranscriptPath,
		Pane: req.Pane, Event: in.Event, PID: req.PID, Mode: in.PermissionMode, Host: req.Host, Boot: bootTime()})
	if err != nil {
		return nil, err
	}
	if revived {
		st.Event(ctx, sess.ID, "revived", in.Source)
	}

	switch in.Event {
	case "SessionStart":
		st.Event(ctx, sess.ID, "start", in.Source)
		_ = st.SetStatus(ctx, sess.ID, "idle")
		return addContext(in.Event, s.intro(ctx, sess)+s.inbox(ctx, sess)), nil

	case "UserPromptSubmit":
		_ = st.SetStatus(ctx, sess.ID, "busy")
		_ = st.Exec(ctx, `UPDATE sessions SET tools_since_stop=0, empty_stops=0 WHERE id=$1`, sess.ID)
		var extra []string
		p := strings.TrimSpace(in.Prompt)
		human := !strings.HasPrefix(p, fromAA) && p != s.c().ResumeText &&
			!strings.HasPrefix(p, "The laptop restarted while you were working")
		if human {
			// a human is engaged: reset the "in a row" counters, and re-open a goal that
			// was waiting on them
			_ = st.Exec(ctx, `UPDATE sessions SET wakes=0 WHERE id=$1`, sess.ID)
			_ = st.Exec(ctx, `UPDATE goals SET nudges=0 WHERE session_id=$1 AND status='active'`, sess.ID)
			if m := goalPrefix.FindStringSubmatch(in.Prompt); m != nil {
				extra = append(extra, s.goalFromPrompt(ctx, sess, m[1]))
			} else if g, _ := st.ReopenGoal(ctx, sess.ID); g != nil {
				st.Event(ctx, sess.ID, "goal_reopened", head(g.Text, 120))
				extra = append(extra, fmt.Sprintf("%s Your goal is active again: %s\nKeep working until it is done.",
					fromAA, g.Text))
			}
		}
		if !human && strings.HasPrefix(p, fromAA) {
			if g, _ := st.ActiveGoal(ctx, sess.ID); g != nil {
				extra = append(extra, goalBrief(g))
			}
		}
		if t := s.inbox(ctx, sess); t != "" {
			extra = append(extra, t)
		}
		return addContext(in.Event, strings.Join(extra, "\n\n")), nil

	case "PostToolUse", "PostToolUseFailure":
		_ = st.Exec(ctx, `UPDATE sessions SET tools_since_stop=tools_since_stop+1,
			status=CASE WHEN status IN ('idle','waiting') THEN 'busy' ELSE status END, idle_since=NULL
			WHERE id=$1`, sess.ID)
		return addContext("PostToolUse", s.inbox(ctx, sess)), nil

	case "Notification":
		nt := in.NotificationType
		if nt == "permission_prompt" || (nt == "" && strings.Contains(strings.ToLower(in.Message), "permission")) {
			_ = st.SetStatus(ctx, sess.ID, "waiting")
		} else if nt == "idle_prompt" {
			_ = st.SetStatus(ctx, sess.ID, "idle")
		}
		return map[string]any{}, nil

	case "Stop":
		return s.onStop(ctx, sess, in)

	case "StopFailure":
		_ = st.SetStatus(ctx, sess.ID, "idle")
		st.Event(ctx, sess.ID, "stop_failure", head(in.Message, 200))
		return map[string]any{}, nil

	case "SessionEnd":
		// Deliberate exits are closed for good. Anything else (terminal killed, shutdown,
		// reboot) is left for the watchdog: it restores it after a reboot, or marks it
		// exited once the process has been gone for a while.
		switch in.Reason {
		case "clear", "logout", "prompt_input_exit":
			_ = st.SetStatus(ctx, sess.ID, "ended")
		default:
			_ = st.Exec(ctx, `UPDATE sessions SET gone_since=now() WHERE id=$1`, sess.ID)
		}
		st.Event(ctx, sess.ID, "end", in.Reason)
		return map[string]any{}, nil
	}
	return map[string]any{}, nil
}

func (s *Server) goalFromPrompt(ctx context.Context, sess *Session, text string) string {
	switch strings.ToLower(strings.Trim(text, " .!")) {
	case "off", "cancel", "none", "stop", "clear":
		if g, _ := s.st.FinishGoal(ctx, sess.ID, "cancelled", "cancelled by user"); g != nil {
			s.st.Event(ctx, sess.ID, "goal_cancelled", head(g.Text, 120))
			return fromAA + " Goal cancelled. You won't be kept working on it."
		}
		return fromAA + " There was no active goal."
	case "done":
		if g, _ := s.st.FinishGoal(ctx, sess.ID, "done", "marked done by user"); g != nil {
			s.st.Event(ctx, sess.ID, "goal_done", "by user")
		}
		return fromAA + " Goal marked done."
	case "", "?", "status":
		if g, _ := s.st.ActiveGoal(ctx, sess.ID); g != nil {
			return fmt.Sprintf("%s Active goal (nudge %d/%d): %s", fromAA, g.Nudges, g.MaxNudges, g.Text)
		}
		return fromAA + " No active goal."
	}
	g, err := s.st.SetGoal(ctx, sess.ID, text, s.c().MaxNudges)
	if err != nil {
		return fromAA + " Could not save the goal: " + err.Error()
	}
	s.st.Event(ctx, sess.ID, "goal_set", head(g.Text, 200))
	return goalBrief(g)
}

// goalBrief tells a session what its goal is and how the supervision works.
func goalBrief(g *Goal) string {
	return fmt.Sprintf(`%s Your goal for this session: %s

agent-agent will keep you working until it is done: when you stop, it checks the goal and sends you back to work if it isn't finished. So don't stop to ask "should I continue?". Continue. When the goal is fully done and verified, call the agent-agent goal_done tool with the evidence. Call goal_blocked only if you need something only the human can give (a decision, a credential, approval for something risky). If you are waiting on a long job, say so and stop: you will be woken later to check on it. Use goal_progress to record milestones.`, fromAA, g.Text)
}

func (s *Server) onStop(ctx context.Context, sess *Session, in hookIn) (map[string]any, error) {
	st := s.st
	// 1. undelivered messages always come first
	if t := s.inbox(ctx, sess); t != "" {
		_ = st.SetStatus(ctx, sess.ID, "busy")
		return block(t), nil
	}
	tools := sess.ToolsSinceStop
	_ = st.Exec(ctx, `UPDATE sessions SET tools_since_stop=0 WHERE id=$1`, sess.ID)

	g, err := st.ActiveGoal(ctx, sess.ID)
	if err != nil || g == nil {
		_ = st.SetStatus(ctx, sess.ID, "idle")
		return map[string]any{}, err
	}
	idle := func() (map[string]any, error) {
		_ = st.SetStatus(ctx, sess.ID, "idle")
		return map[string]any{}, nil
	}
	if g.Nudges >= g.MaxNudges {
		s.finish(ctx, sess, "stalled", fmt.Sprintf("hit %d nudges without finishing", g.MaxNudges))
		return idle()
	}
	if in.StopHookActive && tools == 0 {
		var n int
		_ = st.db.QueryRow(ctx, `UPDATE sessions SET empty_stops=empty_stops+1 WHERE id=$1 RETURNING empty_stops`,
			sess.ID).Scan(&n)
		if n >= 3 {
			s.finish(ctx, sess, "stalled", "stopped 3 times in a row without using any tool")
			return idle()
		}
	} else if tools > 0 {
		_ = st.Exec(ctx, `UPDATE sessions SET empty_stops=0 WHERE id=$1`, sess.ID)
	}

	last := in.LastAssistant
	if last == "" {
		last = lastAssistantText(s.transcriptOf(ctx, sess))
	}
	v := Verdict{Verdict: "continue", Reason: "the goal has not been marked done"}
	if s.c().Judge == "claude" {
		if jv, err := judge(ctx, s.cfg, g, last); err != nil {
			log.Printf("judge %s: %v", sess.Name, err)
			st.Event(ctx, sess.ID, "judge_error", head(err.Error(), 300))
		} else {
			v = jv
		}
	}
	st.Event(ctx, sess.ID, "verdict", v.Verdict+": "+head(v.Reason, 200))

	switch v.Verdict {
	case "done":
		s.finish(ctx, sess, "done", v.Reason)
		return idle()
	case "needs_user":
		s.finish(ctx, sess, "blocked", v.Reason)
		return idle()
	case "waiting":
		_ = st.Exec(ctx, `UPDATE goals SET recheck_at=now() + $2::interval, updated_at=now() WHERE id=$1`,
			g.ID, fmt.Sprintf("%d seconds", int(s.c().Recheck.Seconds())))
		return idle()
	}
	_ = st.Exec(ctx, `UPDATE goals SET nudges=nudges+1, recheck_at=NULL, updated_at=now() WHERE id=$1`, g.ID)
	_ = st.SetStatus(ctx, sess.ID, "busy")
	st.Event(ctx, sess.ID, "nudge", fmt.Sprintf("%d/%d", g.Nudges+1, g.MaxNudges))
	msg := fmt.Sprintf("%s Not done yet, keep going (nudge %d/%d).\nGoal: %s\nWhy it isn't done: %s",
		fromAA, g.Nudges+1, g.MaxNudges, g.Text, orNone(v.Reason))
	if v.Next != "" {
		msg += "\nNext step: " + v.Next
	}
	msg += "\nDon't ask whether to continue: continue. When it's fully done and verified, call the agent-agent goal_done tool with evidence. If you need something only the human can give, call goal_blocked with the question."
	return block(msg), nil
}

// finish closes the active goal, logs it and tells the human.
func (s *Server) finish(ctx context.Context, sess *Session, status, why string) {
	g, _ := s.st.FinishGoal(ctx, sess.ID, status, why)
	if g == nil {
		return
	}
	s.st.Event(ctx, sess.ID, "goal_"+status, head(why, 300))
	icon := map[string]string{"done": "✅", "blocked": "✋", "stalled": "⚠️"}[status]
	notify("agent-agent: "+sess.Name, fmt.Sprintf("%s %s: %s", icon, status, why))
}

func (s *Server) intro(ctx context.Context, sess *Session) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s This Claude Code session is registered with agent-agent as `%s`. agent-agent relays messages "+
		"between Claude Code sessions and keeps sessions working until their goal is done. Use the agent-agent MCP "+
		"tools: sessions, send (to a session name or \"all\"), inbox, goal_set, goal_progress, goal_done, goal_blocked.",
		fromAA, sess.Name)
	if others, err := s.st.Sessions(ctx, false); err == nil {
		var names []string
		for _, o := range others {
			if o.ID != sess.ID && len(names) < 12 {
				names = append(names, o.Name)
			}
		}
		if len(names) > 0 {
			fmt.Fprintf(&b, " Other live sessions: %s.", strings.Join(names, ", "))
		}
	}
	if g, _ := s.st.ActiveGoal(ctx, sess.ID); g != nil {
		fmt.Fprintf(&b, "\nActive goal for this session (keep working until it is done): %s", g.Text)
		if g.Note != "" {
			fmt.Fprintf(&b, "\nProgress notes so far: %s", tail(g.Note, 1500))
		}
	}
	return b.String()
}

// inbox takes the session's unread messages and formats them for injection.
func (s *Server) inbox(ctx context.Context, sess *Session) string {
	msgs, err := s.st.TakeUnread(ctx, sess.ID)
	if err != nil || len(msgs) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d new message(s) relayed to you (`%s`):\n", fromAA, len(msgs), sess.Name)
	for _, m := range msgs {
		fmt.Fprintf(&b, "\n--- from %s, %s ago ---\n%s\n", m.FromName, ago(m.CreatedAt), m.Body)
	}
	b.WriteString("\nAct on them. To reply, call the agent-agent send tool with to=<sender name>.")
	s.st.Event(ctx, sess.ID, "delivered", fmt.Sprintf("%d message(s)", len(msgs)))
	return b.String()
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

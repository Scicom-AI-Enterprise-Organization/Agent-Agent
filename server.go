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
	"sync/atomic"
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
	gpus    gpuWatch      // the GPU boxes in boxes.json and what runs on them (gpus.go)
	tgWoke  chan struct{} // a message from Telegram waits to be read
	arrived sync.Map      // by launch: the session that reported in from it
	tgNames sync.Map      // names of sessions that are opening from the chat
	tgPair  string        // code that pairs a Telegram chat with this supervisor
	tgBot   string        // the bot's username, once the token has been checked
	tgErr   string        // last Telegram error, shown on the settings page
	lastDay string        // day of the last housekeeping pass

	deciding sync.Map          // sessions whose idle check is running (see decideIdle)
	folder   folderState       // what sessions sharing a folder should hear about each other (folder.go)
	limTries map[string]int    // usage limit: resumes typed since the limit was first seen (stall.go)
	limAcct  map[string]string // usage limit: the Claude account in use when it was last tried
	limMsg   map[string]string // usage limit: the limit message the session is parked on
	refused  map[string]refusals

	wants  sync.Map // session id -> runWant: model, effort or compaction for when it stops (runmodel.go)
	runSet sync.Map // session id -> runWant: what a restart set, until its transcript shows it

	pendMu  sync.Mutex
	pending []pendingTerm // Codex terminals with no session yet (restore.go)

	lnMu   sync.Mutex // the listener can move between loopback and all interfaces while we run
	ln     net.Listener
	lnAddr string
	srv    *http.Server
	devMu  sync.Mutex // paired devices and the pairing in progress (phone.go)
	devs   []*device
	devAt  time.Time
	pair   *pairing

	ruleBusy sync.Map     // sessions being read against the rules (rulecheck.go)
	ruleWait sync.Map     // …and the ones in line for it
	ruleOne  sync.Mutex   // checks nobody asked for run one at a time
	ruleNext time.Time    // …and not before this, after one failed
	ruleErr  atomic.Value // why the last one failed
	pairBusy sync.Map     // pairs of Claude Code and Codex being read (pairs.go)
	pairWait sync.Map     // …and the ones in line for it
	pairNext atomic.Int64 // not before this, in unix seconds
	pairErr  atomic.Value // why the last one failed
	ruleGo   sync.Map     // sessions told since their last prompt that a rule answers their question (asks.go)
	swap     swapWatch    // how fast the accounts in use fill up (swap.go)
	swapMu   sync.Mutex
	swapBusy atomic.Bool
	cx       codexAccounts // the Codex accounts (codexacct.go)
	trimMu   sync.Mutex    // Codex logs are trimmed one run at a time (trim.go)
	trimming atomic.Bool   // and one is under way from the sweep
	store    storage       // what Claude and Codex keep on disk (storage.go)

	partnerMu sync.Map // folder and kind -> the lock of its partner without a terminal (direct.go)
	teams     teamState
	leadMu    sync.Mutex
	backups   backupState
	partnerUp sync.Map // …the ones running right now
	owedSaid  sync.Map // questions a session was reminded to answer

	waits waiters         // hooks waiting to wake their session (wakeup.go)
	quit  <-chan struct{} // closed when the supervisor stops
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
		st, err = openStore(ctx, cfg.DSN, cfg.Machine)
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
	s := &Server{cfg: cfg, st: st, started: time.Now(), quit: ctx.Done(), tgWoke: make(chan struct{}, 1)}
	_ = st.Exec(ctx, `UPDATE sessions SET status='ended', pid=0 WHERE status NOT IN ('ended','dead') AND machine=$2 AND cwd ~ $1`, throwaway, st.Machine)

	s.loadBoxes(ctx)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if err := st.db.Ping(r.Context()); err != nil {
			http.Error(w, err.Error(), 503)
			return
		}
		fmt.Fprintln(w, "ok agent-agent", version)
	})
	mux.HandleFunc("POST /hook", s.handleHook)
	mux.HandleFunc("POST /wait", s.handleWait)
	mux.HandleFunc("POST /op", s.handleOp)
	s.routes(mux)

	s.srv = &http.Server{Handler: s.guard(mux), ReadHeaderTimeout: 5 * time.Second}
	if err := s.setListen(cfg.Addr); err != nil {
		return err
	}
	go s.watchdog(ctx)
	go s.commands(ctx)
	go s.runWants(ctx)
	go s.memGuard(ctx)
	go s.telegram(ctx)
	log.Printf("agent-agent %s on %s (judge=%s)", version, cfg.Addr, cfg.Judge)
	<-ctx.Done()
	// what is under way gets a moment to finish, but not the minutes an ask can take: nobody else is
	// answered meanwhile
	end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.srv.Shutdown(end); err != nil {
		return s.srv.Close()
	}
	return nil
}

// ---------------- hooks ----------------

type hookReq struct {
	Input json.RawMessage `json:"input"`
	PID   int             `json:"pid"`
	Pane  string          `json:"pane"`
	Host  string          `json:"host"`
	Agent string          `json:"agent"` // "codex" for Codex; empty for Claude Code
}

type hookIn struct {
	SessionID        string          `json:"session_id"`
	TranscriptPath   string          `json:"transcript_path"`
	Cwd              string          `json:"cwd"`
	Event            string          `json:"hook_event_name"`
	Source           string          `json:"source"`
	Prompt           string          `json:"prompt"`
	StopHookActive   bool            `json:"stop_hook_active"`
	LastAssistant    string          `json:"last_assistant_message"`
	Message          string          `json:"message"`
	NotificationType string          `json:"notification_type"`
	Reason           string          `json:"reason"`
	PermissionMode   string          `json:"permission_mode"`
	ToolName         string          `json:"tool_name"`
	ToolInput        json.RawMessage `json:"tool_input"`
	AgentID          string          `json:"agent_id"` // set inside a subagent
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

// throwaway is a folder a script made with mkdtemp for one short run. A job that asks Codex about
// thousands of items starts one there each time: none of them is an agent anybody works with.
const throwaway = `^(/private)?(/var/folders/[^/]+/[^/]+/T|/tmp)/tmp[a-z0-9_]{8}$`

var reThrowaway = regexp.MustCompile(throwaway)

var goalPrefix = regexp.MustCompile(`(?is)^\s*goal\s*:\s*(.+?)\s*$`)

const fromAA = "[agent-agent]"

func (s *Server) hook(ctx context.Context, req hookReq, in hookIn) (map[string]any, error) {
	if reThrowaway.MatchString(in.Cwd) {
		return map[string]any{}, nil
	}
	st := s.st
	mode := in.PermissionMode
	if req.Agent == "codex" {
		s.codexHookTarget(ctx, &req, in)
		if m := codexMode(req.PID); m != "" && req.PID > 0 {
			mode = m
		} else if mode == "default" {
			mode = ""
		}
	}
	sess, revived, err := st.Touch(ctx, touch{ID: in.SessionID, Cwd: in.Cwd, Transcript: in.TranscriptPath,
		Pane: req.Pane, Event: in.Event, PID: req.PID, Mode: mode, Host: req.Host, Boot: bootTime(), Agent: req.Agent, Source: in.Source})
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
		s.mateStarted(ctx, sess, in.Source)
		return addContext(in.Event, s.intro(ctx, sess)+s.inbox(ctx, sess)), nil

	case "UserPromptSubmit":
		_ = st.SetStatus(ctx, sess.ID, "busy")
		// any prompt that lands, ours included, shows the session is answering: only wake-ups it
		// never picks up count toward MaxWakes. A session that checks on a long job every ten
		// minutes is waiting, not stalled.
		_ = st.Exec(ctx, `UPDATE sessions SET tools_since_stop=0, empty_stops=0, wakes=0 WHERE id=$1`, sess.ID)
		s.ruleGo.Delete(sess.ID)
		var extra []string
		p := strings.TrimSpace(in.Prompt)
		// a finished background job arrives as a prompt too: the session is working again, so a
		// paused goal is looked at again, but nobody answered anything
		ours := strings.HasPrefix(p, fromAA) || isHookWake(p)
		job := strings.HasPrefix(p, "<task-notification>") && !ours
		if job {
			if g, _ := st.ReopenGoal(ctx, sess.ID); g != nil {
				st.Event(ctx, sess.ID, "goal_reopened", "a background job finished")
			}
		}
		human := !job && !ours && p != s.c().ResumeText &&
			!strings.HasPrefix(p, "The laptop restarted while you were working")
		if job { // what it says when the job ends is part of the answer
			_ = st.Exec(ctx, `UPDATE messages SET tg=1 WHERE to_session=$1 AND tg=2 AND created_at > now()-interval '24 hours'`, sess.ID)
		} else if human {
			_ = st.Exec(ctx, `UPDATE messages SET tg=3 WHERE to_session=$1 AND tg=2`, sess.ID)
		}
		if human {
			// a human is engaged: reset the nudge count, and re-open a goal that was waiting
			// on them
			_ = st.Exec(ctx, `UPDATE goals SET nudges=0 WHERE session_id=$1 AND status='active'`, sess.ID)
			if m := goalPrefix.FindStringSubmatch(in.Prompt); m != nil {
				extra = append(extra, s.goalFromPrompt(ctx, sess, m[1]))
			} else if g, _ := st.ReopenGoal(ctx, sess.ID); g != nil {
				st.Event(ctx, sess.ID, "goal_reopened", "you answered in the session")
				_ = st.AddNote(ctx, g.ID, time.Now().Format("01-02 15:04")+" the user answered: "+head(oneLine(p), 300))
				extra = append(extra, fmt.Sprintf("%s Your goal is active again: %s\nKeep working until it is done.",
					fromAA, g.Text))
			}
		}
		if ours {
			if g, _ := st.ActiveGoal(ctx, sess.ID); g != nil {
				extra = append(extra, goalBrief(g))
			}
		}
		if t := s.rulesNews(ctx, sess); t != "" {
			extra = append(extra, t)
		}
		if t := s.inbox(ctx, sess); t != "" {
			extra = append(extra, t)
		}
		return addContext(in.Event, strings.Join(extra, "\n\n")), nil

	case "PostToolUse", "PostToolUseFailure":
		_ = st.Exec(ctx, `UPDATE sessions SET tools_since_stop=tools_since_stop+1,
			status=CASE WHEN status IN ('idle','waiting') THEN 'busy' ELSE status END, idle_since=NULL
			WHERE id=$1`, sess.ID)
		var extra []string
		if w := s.edited(ctx, sess, editedPaths(in.Cwd, in.ToolName, in.ToolInput)); w != "" {
			extra = append(extra, w)
		}
		if w := s.unclaimedUse(ctx, sess, in.ToolName, in.ToolInput); w != "" {
			extra = append(extra, w)
		}
		if w := s.plainSSH(sess, in.ToolName, in.ToolInput); w != "" {
			extra = append(extra, w)
		}
		if in.AgentID == "" { // a subagent would read them in place of the session
			if t := s.rulesNews(ctx, sess); t != "" {
				extra = append(extra, t)
			}
			if t := s.inbox(ctx, sess); t != "" {
				extra = append(extra, t)
			}
		}
		return addContext("PostToolUse", strings.Join(extra, "\n\n")), nil

	case "PermissionRequest": // Codex asks to approve something: answered in its terminal, never here
		_ = st.SetStatus(ctx, sess.ID, "waiting")
		return map[string]any{}, nil

	case "Notification":
		nt := in.NotificationType
		if nt == "permission_prompt" || (nt == "" && strings.Contains(strings.ToLower(in.Message), "permission")) {
			_ = st.SetStatus(ctx, sess.ID, "waiting")
		} else if nt == "idle_prompt" {
			_ = st.SetStatus(ctx, sess.ID, "idle")
		}
		return map[string]any{}, nil

	case "Stop":
		s.tgAnswer(ctx, sess, in.LastAssistant)
		return s.onStop(ctx, sess, in)

	case "StopFailure":
		_ = st.SetStatus(ctx, sess.ID, "idle")
		st.Event(ctx, sess.ID, "stop_failure", head(in.Message, 200))
		return map[string]any{}, nil

	case "SessionEnd":
		s.waits.drop(sess.ID)
		// Deliberate exits are closed for good. Anything else (terminal killed, shutdown,
		// reboot) is left for the watchdog: it restores it after a reboot, or marks it
		// exited once the process has been gone for a while.
		switch {
		case sess.Agent == "codex" && codexSource(sess.Transcript) == "exec":
			// a one-off `codex exec`: over when it ends, and nobody to write to
			_ = st.Exec(ctx, `UPDATE sessions SET pid=0 WHERE id=$1`, sess.ID)
			_ = st.SetStatus(ctx, sess.ID, "ended")
		case sess.Agent == "codex":
			// Codex always says "other": quit, a new thread in the same terminal, or a crash. Let
			// go of the terminal (a new thread there claims it), and let the watchdog decide.
			_ = st.Exec(ctx, `UPDATE sessions SET gone_since=now(), pid=0 WHERE id=$1`, sess.ID)
		case in.Reason == "clear", in.Reason == "logout", in.Reason == "prompt_input_exit":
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
	case "pause", "hold":
		if g, _ := s.st.PauseGoal(ctx, sess.ID); g != nil {
			s.st.Event(ctx, sess.ID, "goal_paused", "typed in the session")
			return fromAA + " Goal paused. You are not pushed, checked or woken for it until the human resumes it (`goal: resume`)."
		}
		return fromAA + " There was no goal to pause."
	case "resume", "unpause", "continue":
		if g, _ := s.st.ResumeGoal(ctx, sess.ID); g != nil {
			s.st.Event(ctx, sess.ID, "goal_resumed", "typed in the session")
			return goalBrief(g)
		}
		return fromAA + " There was no paused goal."
	case "", "?", "status":
		if g, _ := s.st.PausedGoal(ctx, sess.ID); g != nil {
			return fromAA + " Your goal is paused: " + g.Text
		}
		if g, _ := s.st.ActiveGoal(ctx, sess.ID); g != nil {
			out := fmt.Sprintf("%s Active goal (nudge %d/%d): %s", fromAA, g.Nudges, g.MaxNudges, g.Text)
			if g.CheckCmd != "" {
				out += "\nChecked with: " + g.CheckCmd
			}
			return out
		}
		return fromAA + " No active goal."
	}
	goal, check := splitCheck(text)
	g, err := s.st.SetGoal(ctx, sess.ID, goal, check, s.c().MaxNudges)
	if err != nil {
		return fromAA + " Could not save the goal: " + err.Error()
	}
	s.st.Event(ctx, sess.ID, "goal_set", head(g.Text, 200))
	s.tellMates(ctx, sess, "is now working on: "+head(oneLine(g.Text), 300))
	return goalBrief(g)
}

// goalBrief tells a session what its goal is and how the supervision works.
func goalBrief(g *Goal) string {
	text := g.Text
	if g.CheckCmd != "" {
		text += "\n\nThis goal is verified by a command, run in this folder each time you stop: `" + g.CheckCmd +
			"`. The goal is done exactly when it exits 0, so run it yourself before you stop."
	}
	return fmt.Sprintf(`%s Your goal for this session: %s

agent-agent will keep you working until it is done: when you stop, it checks the goal and sends you back to work if it isn't finished. So don't stop to ask "should I continue?". Continue. When the goal is fully done and verified, call the agent-agent goal_done tool with the evidence. Call goal_blocked only if you need something only the human can give (a decision, a credential, approval for something risky). If you are waiting on a long job, say what you are waiting for and roughly how long it will take, then stop: you will be woken around then to check on it. Use goal_progress to record milestones.`, fromAA, text)
}

func (s *Server) onStop(ctx context.Context, sess *Session, in hookIn) (map[string]any, error) {
	st, cfg := s.st, s.c()
	// 1. undelivered messages always come first; notes sent to everybody wait for its next turn
	if st.ForMe(ctx, sess.ID) > 0 || s.hasNotes(sess.ID) {
		if t := s.inbox(ctx, sess); t != "" {
			_ = st.SetStatus(ctx, sess.ID, "busy")
			return block(t), nil
		}
	}
	if t := s.owed(ctx, sess); t != "" { // somebody still waits inside a tool call for its answer
		_ = st.SetStatus(ctx, sess.ID, "busy")
		return block(t), nil
	}
	if t := s.ruleAnswers(ctx, sess, in); t != "" { // it asked for a go-ahead the user's rules give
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

	// 2. a goal with a check command is done exactly when the command passes
	checkOut := ""
	if g.CheckCmd != "" {
		ok, out := s.check(ctx, sess, g)
		if ok {
			s.finish(ctx, sess, "done", "check passed: "+g.CheckCmd)
			return idle()
		}
		checkOut = out
	}

	// 3. limits: stop pushing a session that is going nowhere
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

	// 4. ask the judge
	last := in.LastAssistant
	if last == "" {
		last = lastAssistantText(s.transcriptOf(ctx, sess))
	}
	v := Verdict{Verdict: "continue", Reason: "the goal has not been marked done"}
	if checkOut != "" {
		v.Reason = "the check command still fails"
	}
	if cfg.Judge == "claude" {
		if jv, err := judge(ctx, s.judgeCfg(sess), g, judgeIn{Last: last, Earlier: s.earlierVerdicts(ctx, g), CheckOut: checkOut}); err != nil {
			log.Printf("judge %s: %v", sess.Name, err)
			st.Event(ctx, sess.ID, "judge_error", head(err.Error(), 300))
		} else {
			v = jv
		}
	}
	if cur, _ := st.ActiveGoal(ctx, sess.ID); cur == nil || cur.ID != g.ID {
		return idle() // paused, dropped or replaced while the judge was reading: nothing to act on
	}
	if v.Verdict == "done" && g.CheckCmd != "" { // the command outranks the opinion
		v.Verdict, v.Reason = "continue", "the check command still fails"
	}
	st.Event(ctx, sess.ID, "verdict", v.Verdict+": "+head(v.Reason, 200))

	switch v.Verdict {
	case "done":
		s.finish(ctx, sess, "done", v.Reason)
		return idle()
	case "needs_user":
		s.finishAsk(ctx, sess, v.Reason, last)
		return idle()
	case "waiting":
		s.waitFor(ctx, sess, g, v)
		return idle()
	}

	// 5. continue. Is it going round in circles? The same message as last time, or the
	//    judge seeing the same failure again, both count.
	sig := sigOf(last)
	stuck := 0
	if v.Stuck || (sig != "" && sig == g.LastSig) {
		stuck = g.Stuck + 1
	}
	if stuck >= 4 {
		_ = st.Exec(ctx, `UPDATE goals SET stuck=$2, last_sig=$3 WHERE id=$1`, g.ID, stuck, sig)
		s.finish(ctx, sess, "stalled", "going in circles: "+orNone(v.Reason))
		return idle()
	}
	_ = st.Exec(ctx, `UPDATE goals SET nudges=nudges+1, recheck_at=NULL, wake_msg='', stuck=$2, last_sig=$3, updated_at=now() WHERE id=$1`,
		g.ID, stuck, sig)
	_ = st.SetStatus(ctx, sess.ID, "busy")
	st.Event(ctx, sess.ID, "nudge", fmt.Sprintf("%d/%d", g.Nudges+1, g.MaxNudges))
	msg := fmt.Sprintf("%s Not done yet, keep going (nudge %d/%d).\nGoal: %s\nWhy it isn't done: %s",
		fromAA, g.Nudges+1, g.MaxNudges, g.Text, orNone(v.Reason))
	if checkOut != "" {
		msg += fmt.Sprintf("\nThe goal is checked with `%s`, which just failed:\n%s", g.CheckCmd, tail(checkOut, 700))
	}
	if stuck >= 2 {
		st.Event(ctx, sess.ID, "stuck", fmt.Sprintf("%d checks with no progress", stuck))
		msg += fmt.Sprintf("\nYou have now stopped %d times in the same place. Do NOT retry what you have been trying. Write down what you tried and why it failed, then take a different approach. If there is no other approach you can take yourself, call goal_blocked and say exactly what you need.", stuck+1)
	}
	if v.Next != "" {
		msg += "\nNext step: " + v.Next
	}
	msg += "\nDon't ask whether to continue: continue. When it's fully done and verified, call the agent-agent goal_done tool with evidence. If you need something only the human can give, call goal_blocked with the question."
	return block(msg), nil
}

// finish closes the active goal, logs it and tells the human.
func (s *Server) finish(ctx context.Context, sess *Session, status, why string) {
	s.finishWith(ctx, sess, status, why, "")
}

// finishAsk pauses the goal because the session needs the human, and passes on what the
// session actually said so the question can be answered from a phone.
func (s *Server) finishAsk(ctx context.Context, sess *Session, why, lastMessage string) {
	s.finishWith(ctx, sess, "blocked", why, lastMessage)
}

func (s *Server) finishWith(ctx context.Context, sess *Session, status, why, lastMessage string) {
	g, _ := s.st.FinishGoal(ctx, sess.ID, status, why)
	if g == nil {
		return
	}
	s.st.Event(ctx, sess.ID, "goal_"+status, head(why, 300))
	if status == "done" {
		s.tellMates(ctx, sess, "finished its goal: "+head(oneLine(g.Text), 300)+". Its changes are in; read the files again before you build on them.")
	}
	title := map[string]string{"done": sess.Name + " finished its goal", "blocked": sess.Name + " needs you",
		"stalled": sess.Name + " stalled"}[status]
	if title == "" {
		return // cancelled by the human: they know
	}
	if s.mine(sess) {
		icon := map[string]string{"done": "✅", "blocked": "✋", "stalled": "⚠️"}[status]
		notify(icon+" "+title, why, "http://"+dialAddr(s.c().Addr)+"/session.html?id="+sess.ID)
	}
	body := why
	if status != "blocked" {
		body = "Goal: " + head(g.Text, 300) + "\n" + why
	} else if m := strings.TrimSpace(lastMessage); m != "" && !strings.Contains(m, why) {
		body = why + "\n\nIts last message:\n" + tail(m, 1500)
	}
	s.st.Notify(ctx, sess.ID, status, title, body)
}

func (s *Server) intro(ctx context.Context, sess *Session) string {
	var b strings.Builder
	kind := "Claude Code"
	if sess.Agent == "codex" {
		kind = "Codex"
	}
	fmt.Fprintf(&b, "%s This %s session is registered with agent-agent as `%s`, agent #%d (others can address you by either). agent-agent relays messages "+
		"between Claude Code and Codex sessions and keeps sessions working until their goal is done. Use the agent-agent MCP "+
		"tools: sessions, send (to a session name or \"all\"), ask, inbox, goal_set, goal_progress, goal_done, goal_blocked. "+
		"ask sends a question, a review or a piece of work and hands you the answer inside the same tool call, so you do not stop and wait: use it "+
		"whenever you need the answer to go on. ask to=%s reaches the %s session in your folder, and starts one in the background when none is open. "+
		"quota says how much of Claude's and of Codex's usage limits is used: look before you give the other kind a lot of work, or when a rule depends on it (`agent-agent quota` in the shell does the same). "+
		"Claim every shared resource before you use it, and release it when you are done, so every session can see who uses "+
		"what: GPUs (gpu-<box>:<ids>, e.g. gpu-1024:4-6), whole nodes, ports, staging boxes, and rate-limited outside services "+
		"such as YouTube downloads (youtube). claim with shared=true when others may use it at the same time; if it is taken, "+
		"claim with queue=true to wait in line, or ask the holder with send. resources lists what is claimed. "+
		"Links and services with a cap on speed or requests are shared by all sessions: claim them with shared=true and rate=<your share, e.g. 4 MB/s up or "+
		"3 requests/s>, keep within what is left, and claim again when your rate changes. When the user or a measurement gives such a cap, record it with limit_set. "+
		"There is a board shared by all sessions: board_set / board_get for facts another session may need (an endpoint, "+
		"a path, a result). The board also has a task kanban: task_add a card per "+
		"piece of work, task_update it to doing when you start and done when it is finished, task_list to see where things stand.",
		fromAA, kind, sess.Name, sess.Num, otherKind(sess), map[string]string{"codex": "Codex", "claude": "Claude Code"}[otherKind(sess)])
	if n := s.c().MemLimit; n > 0 && memTotal() > 0 {
		fmt.Fprintf(&b, " This computer has %d GB of memory for all sessions together: run nothing here that may take more than a few GB (opening or replaying huge files, models, big datasets), "+
			"use a small sample or a remote box. A program of yours that takes over %g GB when memory runs short is paused and then ended.", memTotal()>>30, n)
	}
	b.WriteString(" For anything on a remote box, always use claude-ping (a command on your PATH), never plain ssh or tail -f: " + pingHowTo)
	if locks, _ := s.st.Locks(ctx); len(locks) > 0 {
		b.WriteString(" Claimed right now: ")
		for i, l := range locks {
			if i > 0 {
				b.WriteString("; ")
			}
			fmt.Fprintf(&b, "%s by %s until %s", l.Resource, l.Holder, l.ExpiresAt.Local().Format("15:04"))
		}
		b.WriteString(".")
	}
	if limits, _ := s.st.limits(ctx); len(limits) > 0 {
		b.WriteString(" Limits over all sessions together: ")
		for i, l := range limits {
			if i > 0 {
				b.WriteString("; ")
			}
			fmt.Fprintf(&b, "%s at most %s", l.Resource, l.rate())
		}
		b.WriteString(".")
	}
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
	b.WriteString(s.matesIntro(ctx, sess))
	b.WriteString(s.rulesIntro(ctx, sess))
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
	notes := strings.Join(s.takeNotes(sess.ID), "\n")
	msgs, err := s.st.TakeUnread(ctx, sess.ID)
	if err != nil || len(msgs) == 0 {
		return notes
	}
	var b strings.Builder
	if notes != "" {
		b.WriteString(notes + "\n\n")
	}
	fmt.Fprintf(&b, "%s %d new message(s) relayed to you (`%s`, #%d):\n", fromAA, len(msgs), sess.Name, sess.Num)
	direct, phone, other := 0, false, false
	var asks []string
	for _, m := range msgs {
		from := m.FromName
		if m.FromNum > 0 {
			from = fmt.Sprintf("#%d %s", m.FromNum, m.FromName)
		}
		if m.FYI {
			from += " to every session, for information"
		} else {
			direct++
			other = other || m.FromAgent != "" && (m.FromAgent == "codex") != (sess.Agent == "codex")
		}
		if m.Phone {
			from, phone = "the user, on their phone", true
		}
		if m.WaitUntil != nil && time.Until(*m.WaitUntil) > 5*time.Second {
			// it sits inside its tool call until then: the answer goes into its running turn
			asks = append(asks, fmt.Sprintf("#%d", m.FromNum))
			fmt.Fprintf(&b, "\n--- %s ASKS, and holds its turn open for your answer for another %s ---\n%s\n", from,
				shortDur(time.Until(*m.WaitUntil).Round(10*time.Second)), m.Body)
			continue
		}
		fmt.Fprintf(&b, "\n--- from %s, %s ago ---\n%s\n", from, ago(m.CreatedAt), m.Body)
	}
	if len(asks) > 0 {
		fmt.Fprintf(&b, "\nAnswer %s FIRST, before anything else you were doing: one send to that number, complete in itself. It is waiting inside a tool call "+
			"and gets your answer in the same turn; when the answer needs longer than it waits, say so now and send the rest when you have it. Then carry on.",
			strings.Join(asks, " and "))
	}
	if direct > len(asks) {
		b.WriteString("\nAct on them. To reply, call the agent-agent send tool with to=<sender name or #number>; reply only when the sender needs an answer, not to acknowledge.")
		if other {
			b.WriteString(" " + tellBack)
		}
	} else if direct == 0 {
		b.WriteString("\nNothing to do unless it changes your own work: do not reply, and carry on.")
	}
	if phone {
		b.WriteString("\nThe user reads your answer on their phone: the last thing you say before you stop is sent to them there. " +
			"Make it short and complete in itself, in plain text, without tables. If you leave a background job running, say so; what you say when it ends is sent too.")
	}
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

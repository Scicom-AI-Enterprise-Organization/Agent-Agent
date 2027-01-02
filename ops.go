package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// opReq is one call from the MCP server (inside a session) or the CLI (the human).
type opReq struct {
	Op      string            `json:"op"`
	PID     int               `json:"pid"`     // claude (or codex) pid of the calling session (MCP)
	Agent   string            `json:"agent"`   // "codex" for a Codex session
	Cwd     string            `json:"cwd"`     // Codex: the session's folder, when pid is unknown
	Threads []string          `json:"threads"` // Codex: the thread that calls, by id
	Session string            `json:"session"` // explicit session id (optional)
	Args    map[string]string `json:"args"`
}

type opResp struct {
	OK   bool   `json:"ok"`
	Text string `json:"text"`
}

func (s *Server) handleOp(w http.ResponseWriter, r *http.Request) {
	var req opReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	text, err := s.op(r.Context(), req)
	if err != nil {
		writeJSON(w, opResp{OK: false, Text: err.Error()})
		return
	}
	writeJSON(w, opResp{OK: true, Text: text})
}

// fromSession: the op comes from a session's MCP tools (not the dashboard or the CLI). A Codex
// session on the shared Codex server has no pid of its own: it is known by its thread, or by its
// folder when an older Codex does not say which thread it is.
func (r opReq) fromSession() bool {
	return r.PID > 0 || r.Session != "" || (r.Agent == "codex" && (r.Cwd != "" || len(r.Threads) > 0))
}

// closedNote warns that a message went to a session whose program has closed, and names the ones
// running in its folder: the sender most likely means one of those.
func (s *Server) closedNote(ctx context.Context, t *Session, from string) string {
	if t.GoneSince == nil && t.Status != "dead" && t.Status != "ended" {
		return ""
	}
	out := fmt.Sprintf("\nBut #%d %s has closed: it reads this only if it is opened again.", t.Num, t.Name)
	live, _ := s.st.Sessions(ctx, false)
	var near []string
	for _, o := range live {
		if o.ID != t.ID && o.ID != from && o.GoneSince == nil && o.Machine == t.Machine && o.Agent == t.Agent && sameDir(o.Cwd, t.Cwd) {
			near = append(near, fmt.Sprintf("#%d %s", o.Num, o.Name))
		}
	}
	if len(near) > 0 {
		out += " Running in its folder now: " + strings.Join(near, ", ") + ". Send it there if that is who you mean."
	}
	return out
}

// caller finds the session making an MCP call.
func (s *Server) caller(ctx context.Context, req opReq) (*Session, error) {
	if req.Session != "" {
		if ss, err := s.st.Resolve(ctx, req.Session); err == nil {
			return ss[0], nil
		}
	}
	for _, id := range req.Threads {
		if sess, err := s.st.Session(ctx, id); err == nil && sess != nil {
			return sess, nil
		}
	}
	if req.PID > 0 {
		sess, err := s.st.SessionByPID(ctx, req.PID)
		if err != nil {
			return nil, err
		}
		if sess != nil {
			return sess, nil
		}
	}
	if req.Agent == "codex" && req.Cwd != "" && len(req.Threads) == 0 {
		// the shared Codex server runs every session's MCP server: without a thread, tell them
		// apart by folder. Never when it named one we do not know: that would be somebody else.
		if list, err := s.st.SessionsMine(ctx); err == nil {
			var below []*Session
			var here []*Session
			for _, o := range list {
				if o.Agent != "codex" || o.GoneSince != nil {
					continue
				}
				if sameDir(o.Cwd, req.Cwd) {
					here = append(here, o)
					continue
				}
				if inDir(o.Cwd, req.Cwd) {
					below = append(below, o)
				}
			}
			switch { // with more than one it would be a guess, and one would speak in the other's name
			case len(here) == 1:
				return here[0], nil
			case len(here) > 1:
				return nil, fmt.Errorf("%d Codex sessions are open in this folder and Codex did not say which one you are: "+
					"run `agent-agent` in your shell instead of the tool, or have the user update Codex", len(here))
			}
			if len(below) == 1 {
				return below[0], nil
			}
		}
	}
	return nil, fmt.Errorf("agent-agent doesn't know this session yet (its hooks haven't reported in). " +
		"Run `agent-agent install`, then send any prompt in this session")
}

func (s *Server) op(ctx context.Context, req opReq) (string, error) {
	st, a := s.st, req.Args
	if a == nil {
		a = map[string]string{}
	}
	switch req.Op {

	// ---- tools for sessions (MCP) ----
	case "whoami":
		me, err := s.caller(ctx, req)
		if err != nil {
			return "", err
		}
		return s.describe(ctx, me), nil

	case "sessions":
		var me *Session
		if req.fromSession() {
			me, _ = s.caller(ctx, req)
		}
		return s.table(ctx, a["all"] == "true", me)

	case "send":
		from, fromName := "user", "user"
		if req.fromSession() {
			me, err := s.caller(ctx, req)
			if err != nil {
				return "", err
			}
			from, fromName = me.ID, me.Name
		}
		body := strings.TrimSpace(a["message"])
		if body == "" {
			return "", fmt.Errorf("message is empty")
		}
		targets, err := st.Resolve(ctx, a["to"])
		if err != nil {
			return "", err
		}
		var to []*Session
		var names []string
		for _, t := range targets {
			if t.ID != from {
				to = append(to, t)
				names = append(names, t.Name)
			}
		}
		if len(to) == 0 {
			return "", fmt.Errorf("no recipients (you can't message yourself)")
		}
		fyi := from != "user" && (a["to"] == "all" || a["to"] == "*")
		if from == "user" && a["via"] == "telegram" && len(to) == 1 {
			var id int64
			err = st.db.QueryRow(ctx, `INSERT INTO messages (from_session, from_name, to_session, body, tg) VALUES ('user','user',$1,$2,1) RETURNING id`, to[0].ID, body).Scan(&id)
			a["id"] = strconv.FormatInt(id, 10) // for the chat, which may have to take it back
		} else if from != "user" && !fyi {
			for _, t := range to { // what a session sends another may be the answer that one waits for
				if err = st.sendTo(ctx, from, fromName, t.ID, body); err != nil {
					break
				}
			}
		} else {
			err = st.send(ctx, from, fromName, to, body, fyi)
		}
		if err != nil {
			return "", err
		}
		for _, t := range to {
			st.Event(ctx, t.ID, "message", "from "+fromName+": "+head(body, 120))
			if from == "user" {
				if g, _ := st.ReopenGoal(ctx, t.ID); g != nil {
					st.Event(ctx, t.ID, "goal_reopened", "you answered")
					_ = st.AddNote(ctx, g.ID, time.Now().Format("01-02 15:04")+" the user answered: "+head(oneLine(body), 300))
				}
			}
		}
		if fyi {
			return fmt.Sprintf("Queued for %s, for information: each reads it the next time it is at work, and no idle session is woken. Send to a name when you need somebody to act or answer.",
				strings.Join(names, ", ")), nil
		}
		out := fmt.Sprintf("Queued for %s. Busy sessions get it after their next tool call; idle ones are woken up.",
			strings.Join(names, ", "))
		for _, t := range to {
			out += s.closedNote(ctx, t, from)
		}
		return out, nil

	case "ask": // send, and wait in the tool call for the answer (direct.go)
		return s.askOp(ctx, req)

	case "inbox":
		me, err := s.caller(ctx, req)
		if err != nil {
			return "", err
		}
		if t := s.inbox(ctx, me); t != "" {
			return t, nil
		}
		return "No unread messages.", nil

	case "quota": // how much of Claude's and Codex's limits is used (quota.go)
		return s.quotaOp(ctx, a["agent"])

	case "model_set": // one agent changes what another, or itself, runs on
		me, err := s.caller(ctx, req)
		if err != nil {
			return "", err
		}
		to := me
		if n := strings.TrimSpace(a["session"]); n != "" && n != "me" {
			ss, err := st.Resolve(ctx, n)
			if err != nil {
				return "", err
			}
			if len(ss) != 1 {
				return "", errors.New("name one session")
			}
			to = ss[0]
		}
		w := runWant{Model: strings.TrimSpace(a["model"]), Effort: strings.ToLower(strings.TrimSpace(a["effort"])), By: fmt.Sprintf("#%d %s", me.Num, me.Name)}
		if w.Model != "" && !modelRe.MatchString(w.Model) {
			return "", fmt.Errorf("model %q is not a model name", w.Model)
		}
		return s.setRun(ctx, to, w)

	case "goal_set":
		me, err := s.target(ctx, req, a)
		if err != nil {
			return "", err
		}
		text := strings.TrimSpace(a["goal"])
		if text == "" {
			return "", fmt.Errorf("goal is empty")
		}
		max := s.c().MaxNudges
		if n, err := strconv.Atoi(a["max_nudges"]); err == nil && n > 0 {
			max = n
		}
		check := strings.TrimSpace(a["check"])
		if check == "" {
			text, check = splitCheck(text)
		}
		g, err := st.SetGoal(ctx, me.ID, text, check, max)
		if err != nil {
			return "", err
		}
		st.Event(ctx, me.ID, "goal_set", head(text, 200))
		s.tellMates(ctx, me, "is now working on: "+head(oneLine(g.Text), 300))
		if req.PID == 0 && me.Status == "idle" { // set by the human: start it now
			if _, err := s.typeInto(ctx, me, fromAA+" The user gave this session a goal (attached). Pick it up and keep going until it is done."); errors.Is(err, errTyping) {
				_ = st.Exec(ctx, `UPDATE goals SET recheck_at=now() WHERE id=$1`, g.ID) // the watchdog starts it once the keyboard is quiet
			}
		}
		out := fmt.Sprintf("Goal #%d set for %s (up to %d nudges): %s", g.ID, me.Name, g.MaxNudges, g.Text)
		if g.CheckCmd != "" {
			out += "\nDone when this exits 0: " + g.CheckCmd
		}
		return out, nil

	case "board_set", "board_get", "board_delete", "claim", "release", "resources", "cancel_wait", "limit_set", "limit_remove":
		var me *Session
		if req.fromSession() {
			var err error
			if me, err = s.caller(ctx, req); err != nil {
				return "", err
			}
		}
		return s.boardOp(ctx, req.Op, me, a)

	case "storage_clear": // clear what Claude Code and Codex no longer need on disk
		return s.storageClear(ctx, a["what"])

	case "points": // what the other kind of agent raised about this session's work, and what came of it
		if !req.fromSession() {
			return "", errors.New("points is a session's command: your view of them is the Claude and Codex page")
		}
		me, err := s.caller(ctx, req)
		if err != nil {
			return "", err
		}
		return s.pointsOp(ctx, me, a)

	case "pairs_read": // read what Claude Code and Codex wrote to each other
		return s.readPairsNow(ctx)

	case "rules_check": // read what sessions did against the rules
		list, err := st.SessionsMine(ctx)
		if err != nil {
			return "", err
		}
		if to := a["session"]; to != "" && to != "all" {
			if list, err = st.Resolve(ctx, to); err != nil {
				return "", err
			}
		}
		s.checkRulesNow(ctx, list)
		return fmt.Sprintf("Checking %d session(s) against the rules.", len(list)), nil

	case "rules", "rule_add", "rule_set", "rule_remove":
		var me *Session
		if req.fromSession() {
			var err error
			if me, err = s.caller(ctx, req); err != nil {
				return "", err
			}
		}
		return s.ruleOp(ctx, req.Op, me, a)

	case "task_add", "task_update", "task_delete", "task_list":
		var me *Session
		if req.fromSession() {
			var err error
			if me, err = s.caller(ctx, req); err != nil {
				return "", err
			}
		}
		return s.taskOp(ctx, req.Op, me, a)

	case "notify_test": // prove the path to the phone works
		cfg := s.c()
		if cfg.TGToken == "" || cfg.TGChat == "" {
			return "", fmt.Errorf("Telegram is not connected and paired yet (Settings → Telegram)")
		}
		st.Notify(ctx, "", "test", "Test from Agent-Agent",
			"Sent from "+st.Machine+" at "+time.Now().Format("15:04")+". If you can read this, notifications reach your phone.")
		return "Test message queued. It arrives within a few seconds.", nil

	case "digest": // the last 24 hours, written now (nothing is stored or sent)
		d, err := s.buildDigest(ctx, time.Now().Add(-24*time.Hour), time.Now())
		if err != nil {
			return "", err
		}
		if a["format"] == "json" {
			b, _ := json.Marshal(d)
			return string(b), nil
		}
		return d.Text, nil

	case "goal_suggest": // read the session's history and propose its goal (sets nothing)
		spec := a["session"]
		if spec == "" {
			me, err := s.caller(ctx, req)
			if err != nil {
				return "", err
			}
			spec = me.ID
		}
		list, err := st.Resolve(ctx, spec)
		if err != nil {
			return "", err
		}
		var alive []*Session
		for _, x := range list {
			if x.Status != "dead" && x.Status != "ended" || len(list) == 1 {
				alive = append(alive, x)
			}
		}
		b, _ := json.Marshal(s.suggestGoals(ctx, alive))
		return string(b), nil

	case "account_switch": // switch the Claude account, on a person's request only
		if req.fromSession() {
			return "", errors.New("only the user changes accounts: ask them to press Switch on the dashboard")
		}
		return s.switchAccount(ctx, a["to"])

	case "codex_switch": // the same for Codex
		if req.fromSession() {
			return "", errors.New("only the user changes accounts: ask them to press Switch on the dashboard")
		}
		return s.codexSwitch(ctx, strings.TrimSpace(a["to"]), a["force"] == "1")

	case "codex_accounts":
		s.codexRefresh(ctx, true)
		return s.codexTable(), nil

	case "codex_prepare": // a folder to log in to another account in
		return s.codexPrepare(ctx)

	case "codex_added":
		return s.codexAdded(ctx, a["dir"])

	case "codex_remove":
		if req.fromSession() {
			return "", errors.New("only the user removes accounts")
		}
		return s.codexRemove(ctx, strings.TrimSpace(a["account"]))

	case "message_draft": // write out a message from the human's note (sends nothing)
		d, err := s.draftMessage(ctx, a["to"], a["note"])
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(d)
		return string(b), nil

	case "goal_progress":
		me, err := s.caller(ctx, req)
		if err != nil {
			return "", err
		}
		g, err := st.ActiveGoal(ctx, me.ID)
		if err != nil || g == nil {
			return "", fmt.Errorf("no active goal")
		}
		note := time.Now().Format("01-02 15:04") + " " + strings.TrimSpace(a["note"])
		if err := st.AddNote(ctx, g.ID, note); err != nil {
			return "", err
		}
		st.Event(ctx, me.ID, "progress", head(a["note"], 200))
		return "Noted. Keep going.", nil

	case "goal_done", "goal_blocked", "goal_cancel":
		me, err := s.target(ctx, req, a)
		if err != nil {
			return "", err
		}
		status := map[string]string{"goal_done": "done", "goal_blocked": "blocked", "goal_cancel": "cancelled"}[req.Op]
		why := strings.TrimSpace(a["evidence"] + a["reason"])
		g, _ := st.ActiveGoal(ctx, me.ID)
		if g == nil && status != "blocked" {
			g, _ = st.PausedGoal(ctx, me.ID) // one on hold can still be marked done or dropped
		}
		if g == nil {
			return "No active goal.", nil
		}
		// A session cannot declare a checked goal done: the command decides. (You can, from
		// the dashboard or the CLI.)
		if status == "done" && g.CheckCmd != "" && (req.PID > 0 || req.Agent == "codex" && req.Cwd != "") && a["session"] == "" {
			if ok, out := s.check(ctx, me, g); !ok {
				return "", fmt.Errorf("not marked done: this goal is checked with `%s`, and it fails:\n%s\nFix that first.", g.CheckCmd, tail(out, 800))
			}
			why = strings.TrimSpace("check passed: " + g.CheckCmd + ". " + why)
		}
		if status == "blocked" {
			s.finishAsk(ctx, me, orNone(why), "")
		} else {
			s.finish(ctx, me, status, orNone(why))
		}
		switch status {
		case "done":
			return "Goal marked done. Nice work.", nil
		case "blocked":
			return "Goal paused and the human has been notified. Ask your question clearly in your reply, then stop. " +
				"The goal resumes when the human answers.", nil
		}
		return "Goal cancelled.", nil

	// Hold and release, by the human: a paused goal is not checked, the session is not pushed
	// or woken for it, and nothing but goal_resume brings it back.
	case "goal_pause", "goal_resume":
		me, err := s.target(ctx, req, a)
		if err != nil {
			return "", err
		}
		by := orNone(strings.TrimSpace(a["reason"]))
		if req.Op == "goal_pause" {
			g, err := st.PauseGoal(ctx, me.ID)
			if err != nil {
				return "", err
			}
			if g == nil {
				if p, _ := st.PausedGoal(ctx, me.ID); p != nil {
					return me.Name + "'s goal is already paused.", nil
				}
				return "", fmt.Errorf("%s has no goal to pause", me.Name)
			}
			st.Event(ctx, me.ID, "goal_paused", by)
			return fmt.Sprintf("Paused %s's goal. It is not checked, pushed or woken for it until you resume it. "+
				"Whatever it is doing right now, it finishes.", me.Name), nil
		}
		g, err := st.ResumeGoal(ctx, me.ID)
		if err != nil {
			return "", err
		}
		if g == nil {
			return "", fmt.Errorf("%s has no paused goal", me.Name)
		}
		st.Event(ctx, me.ID, "goal_resumed", by)
		if me.Status == "idle" { // sitting at its prompt: have the watchdog wake it now, not in a quarter of an hour
			_ = st.Exec(ctx, `UPDATE goals SET recheck_at=now(), wake_msg='' WHERE id=$1`, g.ID)
			return fmt.Sprintf("Resumed %s's goal: %s\nIt is idle, so it is woken in a moment.", me.Name, head(g.Text, 200)), nil
		}
		return fmt.Sprintf("Resumed %s's goal: %s\nIt is checked again the next time it stops.", me.Name, head(g.Text, 200)), nil

	case "backup", "backup_restore": // the user's: a restore replaces everything every session wrote
		if req.fromSession() {
			return "", errors.New("backups are the user's: in Settings, or with `agent-agent backup` in their own terminal")
		}
		if req.Op == "backup_restore" {
			return s.restoreBackup(ctx, a["file"])
		}
		l, err := s.backup(ctx)
		if err != nil {
			return "", err
		}
		out := fmt.Sprintf("Backed up: %s (%.1f MB).", l.File, float64(l.Bytes)/1e6)
		if l.CopyErr != "" {
			return "", fmt.Errorf("%s The second copy failed: %s", out, l.CopyErr)
		} else if l.CopyTo != "" {
			out += " A second copy is in " + l.CopyTo + "."
		}
		return out, nil

	case "codex_start": // a Codex terminal nobody has typed in yet
		if req.fromSession() {
			return "", errors.New("the user starts it: from the dashboard, or by typing in it")
		}
		pid, _ := strconv.Atoi(a["pid"])
		return s.startCodex(ctx, pid)

	case "start": // a new session, where Settings says terminals open
		if req.fromSession() {
			return "", errors.New("the user starts new sessions, on the dashboard: tell them what you need one for. For a question or a piece of work, ask to=codex or to=claude starts a partner by itself")
		}
		return s.startAgent(ctx, startWant{Agent: orText(strings.ToLower(a["agent"]), "claude"), Cwd: strings.TrimSpace(a["cwd"]), Model: strings.TrimSpace(a["model"]),
			Effort: strings.ToLower(strings.TrimSpace(a["effort"])), Name: strings.TrimSpace(a["name"]), Prompt: strings.TrimSpace(a["prompt"]), Yolo: a["yolo"] == "true"})

	case "lead": // who splits the work in a folder with several sessions: the user's choice
		if req.fromSession() {
			return "", errors.New("the user chooses who leads in a folder, on the dashboard: tell them why you think it should change")
		}
		sess, err := s.target(ctx, req, a)
		if err != nil {
			return "", err
		}
		return s.setLead(ctx, sess, a["on"] != "false")

	case "rename": // the user names sessions, on the dashboard or with the CLI; a session never names itself
		if req.fromSession() {
			return "", errors.New("the user names sessions, on the dashboard: carry on under the name you have")
		}
		me, err := s.target(ctx, req, a)
		if err != nil {
			return "", err
		}
		name := strings.TrimSpace(a["name"])
		if err := checkName(name); err != nil {
			return "", err
		}
		if err := st.Rename(ctx, me.ID, name); err != nil {
			return "", err
		}
		st.Event(ctx, me.ID, "renamed", me.Name+" -> "+name)
		out := fmt.Sprintf("#%d %s is now `%s`.", me.Num, me.Name, name)
		s.tellMates(ctx, me, fmt.Sprintf("is now called `%s` (#%d)", name, me.Num))
		if a["terminal"] != "false" && me.Status != "dead" && me.Status != "ended" {
			me.Name = name
			if _, err := s.titleTerm(ctx, me); err != nil {
				out += " Its terminal tab was not renamed: " + err.Error()
			} else {
				out += " Its terminal tab is named after it."
			}
		}
		return out, nil

	case "terminal_title": // name terminal tabs after their sessions: one, or every live one
		if req.fromSession() {
			return "", errors.New("the user names terminal tabs, on the dashboard")
		}
		var list []*Session
		if a["session"] == "all" {
			all, err := st.Sessions(ctx, false)
			if err != nil {
				return "", err
			}
			list = all
		} else {
			l, err := st.Resolve(ctx, a["session"])
			if err != nil {
				return "", err
			}
			list = l
		}
		var done, failed []string
		for _, x := range list {
			if _, err := s.titleTerm(ctx, x); err != nil {
				failed = append(failed, x.Name+" ("+err.Error()+")")
			} else {
				done = append(done, x.Name)
			}
		}
		if len(done) == 0 && len(failed) > 0 {
			return "", fmt.Errorf("no terminal was named: %s", strings.Join(failed, "; "))
		}
		out := fmt.Sprintf("Named %d terminal tab%s after %s.", len(done), map[bool]string{true: "", false: "s"}[len(done) == 1], map[bool]string{true: "its session", false: "their sessions"}[len(done) == 1])
		if len(failed) > 0 {
			out += " Not named: " + strings.Join(failed, "; ") + "."
		}
		return out, nil

	// ---- human-only (CLI, dashboard, menu bar) ----
	case "judge_model": // which model checks goals, decides when to wake and writes the wake-ups
		m := strings.TrimSpace(a["model"])
		if m == "default" {
			m = ""
		}
		if m != "" && !modelRe.MatchString(m) {
			return "", fmt.Errorf("%q does not look like a model: use %s, or a full model id", m, strings.Join(judgeModels, ", "))
		}
		if a["session"] == "all" { // the default for every session, and nobody keeps a choice of their own
			if m == "" {
				return "", fmt.Errorf("name the model every session should be checked by")
			}
			if err := saveSettings(s.c().Home, map[string]string{"AA_JUDGE_MODEL": m}); err != nil {
				return "", err
			}
			s.reload()
			tag, err := st.db.Exec(ctx, `UPDATE sessions SET judge_model='' WHERE judge_model<>''`)
			if err != nil {
				return "", err
			}
			st.Event(ctx, "", "judge_model", "every session: "+m)
			out := "Every session is now checked by " + m + "."
			if n := tag.RowsAffected(); n > 0 {
				out += fmt.Sprintf(" That includes the %d that had a model of their own.", n)
			}
			if got := s.c().JudgeModel; got != m {
				out += " But AA_JUDGE_MODEL=" + got + " is set in the supervisor's environment and wins over the settings file."
			}
			return out, nil
		}
		if a["session"] == "" {
			return "", fmt.Errorf("name a session, or all")
		}
		ss, err := st.Resolve(ctx, a["session"])
		if err != nil {
			return "", err
		}
		if err := st.Exec(ctx, `UPDATE sessions SET judge_model=$2 WHERE id=$1`, ss[0].ID, m); err != nil {
			return "", err
		}
		if m == "" {
			st.Event(ctx, ss[0].ID, "judge_model", "back to the default ("+s.c().JudgeModel+")")
			return fmt.Sprintf("%s is checked by the default model again (%s).", ss[0].Name, s.c().JudgeModel), nil
		}
		st.Event(ctx, ss[0].ID, "judge_model", m)
		return fmt.Sprintf("%s is now checked by %s.", ss[0].Name, m), nil

	case "ping":
		return "pong", nil

	case "live": // is this session running right now?
		ss, err := st.Resolve(ctx, a["session"])
		if err != nil {
			return "", err
		}
		if ss[0].PID > 0 && agentAlive(ss[0]) && ss[0].Status != "restoring" {
			return "running", nil
		}
		return "", fmt.Errorf("not running")

	case "resume":
		ss, err := st.Resolve(ctx, a["session"])
		if err != nil {
			return "", err
		}
		if !s.mine(ss[0]) {
			return s.remote(ctx, ss[0], "resume", "")
		}
		if err := s.reopen(ctx, ss[0], false, "reopened by you"); err != nil {
			return "", err
		}
		where := "a Terminal window"
		if s.c().Target == "tmux" {
			where = "a detached tmux session (tmux ls)"
		} else if s.c().Target == "vscode" {
			where = "a VS Code terminal"
			bringVSCode()
		}
		return "Reopening " + ss[0].Name + " in " + where + ".", nil

	case "run_set": // model, effort, compaction, from the dashboard and the CLI
		ss, err := st.Resolve(ctx, a["session"])
		if err != nil {
			return "", err
		}
		w := runWant{Model: strings.TrimSpace(a["model"]), Effort: strings.ToLower(strings.TrimSpace(a["effort"])),
			Compact: a["compact"] == "true" || a["compact"] == "1", Focus: a["focus"]}
		if w.Model != "" && !modelRe.MatchString(w.Model) {
			return "", fmt.Errorf("model %q: use opus, sonnet, haiku, fable or a full model id", w.Model)
		}
		return s.setRun(ctx, ss[0], w)

	case "wake":
		ss, err := st.Resolve(ctx, a["to"])
		if err != nil {
			return "", err
		}
		text := a["text"]
		if text == "" {
			text = fromAA + " Check on your goal / messages and continue."
		}
		out, err := s.typeInto(ctx, ss[0], text)
		if err != nil {
			return "", err
		}
		st.Event(ctx, ss[0].ID, "wake", "manual: "+head(text, 120))
		return out, nil

	case "log":
		sid := ""
		if a["session"] != "" {
			ss, err := st.Resolve(ctx, a["session"])
			if err != nil {
				return "", err
			}
			sid = ss[0].ID
		}
		n, _ := strconv.Atoi(a["n"])
		if n <= 0 {
			n = 40
		}
		evs, err := st.Events(ctx, sid, n)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		for _, e := range evs {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.At.Local().Format("01-02 15:04:05"), e.Name, e.Kind, e.D)
		}
		tw.Flush()
		return b.String(), nil
	}
	return "", fmt.Errorf("unknown op %q", req.Op)
}

// target: the session named in args["session"] (CLI), else the caller (MCP).
func (s *Server) target(ctx context.Context, req opReq, a map[string]string) (*Session, error) {
	if a["session"] != "" {
		ss, err := s.st.Resolve(ctx, a["session"])
		if err != nil {
			return nil, err
		}
		return ss[0], nil
	}
	return s.caller(ctx, req)
}

func (s *Server) describe(ctx context.Context, me *Session) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are `%s`, agent #%d (session %s, %s).\n", me.Name, me.Num, me.ID, me.Cwd)
	if g, _ := s.st.ActiveGoal(ctx, me.ID); g != nil {
		fmt.Fprintf(&b, "Active goal (nudge %d/%d): %s\n", g.Nudges, g.MaxNudges, g.Text)
		if g.CheckCmd != "" {
			fmt.Fprintf(&b, "Done when this exits 0: %s\n", g.CheckCmd)
		}
		if g.Note != "" {
			fmt.Fprintf(&b, "Progress notes:\n%s\n", g.Note)
		}
	} else if g, _ := s.st.LastGoal(ctx, me.ID); g != nil && g.Status == "paused" {
		fmt.Fprintf(&b, "Your goal is paused by the human, so you are not pushed to work on it: %s\n", head(g.Text, 200))
	} else if g != nil {
		fmt.Fprintf(&b, "No active goal (last one %s: %s)\n", g.Status, head(g.Text, 200))
	} else {
		b.WriteString("No goal.\n")
	}
	if ts := s.st.myTasks(ctx, me.ID); len(ts) > 0 {
		b.WriteString("Your tasks on the board:\n")
		for _, t := range ts {
			fmt.Fprintf(&b, "  %s: %s\n", taskCols[t.Status], taskLine(t))
		}
	}
	fmt.Fprintf(&b, "Unread messages: %d\n", s.st.UnreadCount(ctx, me.ID))
	for _, o := range s.mates(ctx, me) {
		fmt.Fprintf(&b, "Same folder: %s. Coordinate file changes with it (send).\n", mateLine(ctx, s.st, o))
	}
	return b.String()
}

func (s *Server) table(ctx context.Context, all bool, me *Session) (string, error) {
	list, err := s.st.Sessions(ctx, all)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "No sessions.", nil
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tSTATUS\tSINCE\tUNREAD\tGOAL\tFOLDER")
	for _, x := range list {
		name := x.Name
		if me != nil && x.ID == me.ID {
			name += " (you)"
		}
		since := ago(x.LastSeen)
		if x.Status == "idle" && x.IdleSince != nil {
			since = ago(*x.IdleSince)
		}
		goal := "-"
		if g, _ := s.st.ActiveGoal(ctx, x.ID); g != nil {
			goal = fmt.Sprintf("[%d/%d] %s", g.Nudges, g.MaxNudges, head(g.Text, 60))
			if g.RecheckAt != nil {
				goal = "[waiting, check " + g.RecheckAt.Local().Format("15:04") + "] " + head(g.Text, 44)
			}
		} else if g, _ := s.st.LastGoal(ctx, x.ID); g != nil && g.Status != "replaced" {
			goal = fmt.Sprintf("(%s) %s", g.Status, head(g.Text, 55))
		}
		fmt.Fprintf(tw, "#%d\t%s\t%s\t%s\t%d\t%s\t%s\n", x.Num, name, x.Status, since, s.st.UnreadCount(ctx, x.ID), goal, shortPath(x.Cwd))
	}
	tw.Flush()
	return b.String(), nil
}

func shortPath(p string) string {
	if h, err := homeDir(); err == nil && strings.HasPrefix(p, h) {
		return "~" + p[len(h):]
	}
	return p
}

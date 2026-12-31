package main

// The direct line between sessions. With `send` a message is left, the sender stops or goes on, and
// the answer comes back turns later: a question and its answer cost three turns and two wake-ups.
// With `ask` the caller's tool call stays open until the other one answers, so the answer lands in
// the turn that asked. An ask wakes an idle session at once.
//
// Asked of "codex" or "claude", it goes to the session of that kind working in the caller's folder.
// When none is open there, a partner is started without a terminal (`codex exec`, `claude -p`) and
// kept: the next ask carries on in the same conversation. A partner may do what its asker may, never
// more.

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

const directSchema = `
-- a question whose sender holds its turn open for the answer, and the message that answered it
ALTER TABLE messages ADD COLUMN IF NOT EXISTS asked boolean NOT NULL DEFAULT false;
ALTER TABLE messages ADD COLUMN IF NOT EXISTS answers bigint NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN IF NOT EXISTS wait_until timestamptz;
ALTER TABLE messages ADD COLUMN IF NOT EXISTS partner boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS messages_asked ON messages(from_session, to_session, id) WHERE asked;
CREATE INDEX IF NOT EXISTS messages_answers ON messages(answers) WHERE answers > 0;
-- partners started without a terminal: one of each kind per folder
CREATE TABLE IF NOT EXISTS partners (
  machine     text NOT NULL,
  cwd         text NOT NULL,
  agent       text NOT NULL,
  session_id  text NOT NULL,
  by_session  text NOT NULL DEFAULT '',
  at          timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (machine, cwd, agent)
);
`

const (
	askMin     = 5 * time.Second // nothing answers faster
	askQuiet   = 2 * time.Second // idle this long with a question waiting: woken (messages wait AA_MSG_WAKE)
	askPoll    = 300 * time.Millisecond
	askClaude0 = 5 * time.Minute  // how long a Claude Code session waits when it does not say
	askCodex0  = 45 * time.Second // Codex ends a tool call after 60 s unless its config says otherwise
	askMax     = 30 * time.Minute
	askOpen    = 30 * time.Minute // a question older than this is no longer waited for
	partnerMax = 45 * time.Minute // one run of a partner
)

// askFor reads how long the caller wants to wait. A Codex session cannot wait longer than its own
// tool timeout (limit, in seconds, from its config; 60 when it has none), or the answer would be
// handed to nobody.
func askFor(arg, agent, limit string) time.Duration {
	d, top := askClaude0, askMax
	if agent == "codex" {
		top = askCodex0
		if n, _ := strconv.Atoi(limit); n > 0 {
			top = min(askMax, time.Duration(n-10)*time.Second)
		}
		d = min(top, askClaude0)
	}
	if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(arg), "s"))); err == nil && n > 0 {
		d = time.Duration(n) * time.Second
	}
	return max(askMin, min(d, top))
}

// otherKind: who "partner" means for this session.
func otherKind(sess *Session) string {
	if sess.Agent == "codex" {
		return "claude"
	}
	return "codex"
}

// askKind reads a recipient given as a kind of agent, not a name. "" when it is a name.
func askKind(to string, me *Session) string {
	switch strings.ToLower(strings.TrimSpace(to)) {
	case "codex":
		return "codex"
	case "claude", "claude-code", "claude code":
		return "claude"
	case "partner", "pair", "the other":
		return otherKind(me)
	}
	return ""
}

func live(o *Session) bool {
	return o.GoneSince == nil && o.Status != "dead" && o.Status != "ended"
}

// AskedOf: does somebody hold its turn open for this session's answer?
func (st *Store) AskedOf(ctx context.Context, id string) bool {
	var ok bool
	_ = st.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE to_session=$1 AND delivered_at IS NULL AND asked
		AND created_at > now() - $2::interval)`, id, pgInterval(askOpen)).Scan(&ok)
	return ok
}

func pgInterval(d time.Duration) string { return fmt.Sprintf("%d seconds", int(d.Seconds())) }

// unanswered: the newest question one session asked another that has no answer yet.
const unanswered = `SELECT q.id FROM messages q WHERE q.from_session=$1 AND q.to_session=$2 AND q.asked
	AND q.created_at > now() - $3::interval AND NOT EXISTS (SELECT 1 FROM messages a WHERE a.answers=q.id AND a.answers > 0)
	ORDER BY q.id DESC LIMIT 1`

// waiting: the question one session holds its turn open for right now, asked of another.
const waiting = `SELECT coalesce((SELECT q.id FROM messages q WHERE q.from_session=$1 AND q.to_session=$2 AND q.asked AND q.wait_until > now()
	AND NOT EXISTS (SELECT 1 FROM messages a WHERE a.answers=q.id AND a.answers > 0) ORDER BY q.id DESC LIMIT 1), 0)`

// sendTo leaves a message from one session for another. When the other has a question open for
// this one, the message is on record as its answer: an ask hands back that, and nothing else the
// session happens to send meanwhile (a card it gives away, a resource it lets go of).
func (st *Store) sendTo(ctx context.Context, fromID, fromName, to, body string) error {
	return st.Exec(ctx, `INSERT INTO messages (from_session, from_name, to_session, body, answers)
		VALUES ($1,$2,$3,$4, coalesce((`+strings.NewReplacer("$1", "$3", "$2", "$1", "$3", "$5").Replace(unanswered)+`), 0))`,
		fromID, fromName, to, body, pgInterval(askOpen))
}

// takeAnswer hands over the answer to a question and marks it read. late: it was read already.
func (st *Store) takeAnswer(ctx context.Context, q int64) (text string, late bool) {
	rows, err := st.db.Query(ctx, `UPDATE messages SET delivered_at=now() WHERE answers=$1 AND answers > 0 AND delivered_at IS NULL RETURNING id, body`, q)
	if err != nil {
		return "", false
	}
	type one struct {
		id   int64
		body string
	}
	var got []one
	for rows.Next() {
		var m one
		if rows.Scan(&m.id, &m.body) == nil {
			got = append(got, m)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return "", false
	}
	if len(got) == 0 {
		var n int
		_ = st.db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE answers=$1 AND answers > 0 AND delivered_at IS NOT NULL`, q).Scan(&n)
		return "", n > 0
	}
	sort.Slice(got, func(i, j int) bool { return got[i].id < got[j].id })
	var parts []string
	for _, m := range got {
		parts = append(parts, m.body)
	}
	return strings.Join(parts, "\n\n"), false
}

// isPartner: a session started without a terminal to answer questions.
func (st *Store) isPartner(ctx context.Context, id string) bool {
	var ok bool
	_ = st.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partners WHERE session_id=$1)`, id).Scan(&ok)
	return ok
}

// askOp is the ask tool.
func (s *Server) askOp(ctx context.Context, req opReq) (string, error) {
	st, a := s.st, req.Args
	if !req.fromSession() {
		return "", errors.New("ask is a session's tool: from the dashboard or the command line, use send")
	}
	me, err := s.caller(ctx, req)
	if err != nil {
		return "", err
	}
	if !live(me) {
		return "", errors.New("this session has closed: only a running session can ask")
	}
	body := strings.TrimSpace(a["message"])
	if body == "" {
		return "", errors.New("message is empty: say what you ask, complete in itself")
	}
	wait := askFor(a["wait"], me.Agent, a["_limit"])
	if a["_partner"] != "" || st.partnerOf(ctx, me.ID) != "" {
		return "", errors.New("you are answering a question right now, and whoever asked it waits inside its tool call for your last message. " +
			"Put what you need to know into that answer: it will come back to you")
	}
	var t *Session
	kind := askKind(a["to"], me)
	if kind == "" {
		list, err := st.Resolve(ctx, a["to"])
		if err != nil {
			return "", err
		}
		if len(list) != 1 || a["to"] == "all" || a["to"] == "*" {
			return "", errors.New("ask one session: its name or #number, or codex / claude for the one in your folder")
		}
		if t = list[0]; st.isPartner(ctx, t.ID) {
			if !sameDir(t.Cwd, me.Cwd) {
				return "", fmt.Errorf("%s is the partner of the sessions in %s and answers only them. Ask to=%s for one in your own folder", t.Tag(), home(t.Cwd), t.Agent)
			}
			kind, t = t.Agent, nil // its questions go through the supervisor, one at a time
		}
	}
	chosen := func() {}
	if kind != "" {
		s.teams.mu.Lock() // until the question is on record: two at once must not both go to the same one
		chosen = sync.OnceFunc(s.teams.mu.Unlock)
		defer chosen()
		if t = s.pick(ctx, me, kind); t == nil {
			chosen()
			return s.partnerAsk(ctx, me, kind, body, wait)
		}
	}
	if t.ID == me.ID {
		return "", errors.New("you cannot ask yourself")
	}
	if !live(t) {
		return "", fmt.Errorf("#%d %s has closed, so nobody would answer. Ask to=%s for a partner in your folder, or send it a message it reads when it is opened again",
			t.Num, t.Name, otherKind(me))
	}
	// One at a time between two sessions, decided under a lock on the pair: two that ask each other
	// at the same moment, also through two supervisors, must not both end up waiting.
	tx, err := st.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	pair := me.ID + "|" + t.ID
	if t.ID < me.ID {
		pair = t.ID + "|" + me.ID
	}
	var mine, theirs, q int64
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, pair); err != nil {
		return "", err
	}
	if err := tx.QueryRow(ctx, `SELECT (`+waiting+`), (`+strings.NewReplacer("$1", "$2", "$2", "$1").Replace(waiting)+`)`, me.ID, t.ID).Scan(&mine, &theirs); err != nil {
		return "", err
	}
	if mine != 0 {
		return "", fmt.Errorf("you already hold a turn open for %s's answer to an earlier question. One question at a time: put both into one", t.Tag())
	}
	if theirs != 0 {
		// it waits inside its own ask for me: this is my answer, or we would both wait for nothing
		if _, err := tx.Exec(ctx, `INSERT INTO messages (from_session, from_name, to_session, body, answers) VALUES ($1,$2,$3,$4,$5)`, me.ID, me.Name, t.ID, body, theirs); err != nil {
			return "", err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", err
		}
		st.Event(ctx, t.ID, "message", "from "+me.Name+": "+head(body, 120))
		return fmt.Sprintf("%s holds its turn open for your answer to its own question, so this went to it as your answer. What it says next reaches you as a message.", t.Tag()), nil
	}
	if err := tx.QueryRow(ctx, `INSERT INTO messages (from_session, from_name, to_session, body, asked, wait_until)
		VALUES ($1,$2,$3,$4,true, now() + $5::interval) RETURNING id`, me.ID, me.Name, t.ID, body, pgInterval(wait)).Scan(&q); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	chosen()
	// however this ends, nobody waits any more: an answer after that is an ordinary message
	defer func() {
		_ = st.Exec(context.WithoutCancel(ctx), `UPDATE messages SET wait_until=now() WHERE id=$1 AND wait_until > now()`, q)
	}()
	st.Event(ctx, t.ID, "message", "from "+me.Name+" (waits for the answer): "+head(body, 120))
	st.Event(ctx, me.ID, "ask", fmt.Sprintf("%s: %s", t.Name, head(body, 120)))
	start := time.Now()
	tick := time.NewTicker(askPoll)
	defer tick.Stop()
	for n := 0; ; n++ {
		if text, late := st.takeAnswer(ctx, q); text != "" || late {
			if ctx.Err() != nil && !late { // the caller went away while it was taken: it goes to its inbox
				_ = st.Exec(context.WithoutCancel(ctx), `UPDATE messages SET delivered_at=NULL WHERE answers=$1 AND answers > 0`, q)
				return "", ctx.Err()
			}
			st.Event(ctx, me.ID, "answer", fmt.Sprintf("%s, after %s", t.Name, shortDur(time.Since(start).Round(time.Second))))
			if late {
				return fmt.Sprintf("%s answered; its message reached you already with another tool call's result (above).", t.Tag()), nil
			}
			out := fmt.Sprintf("%s answers (%s):\n\n%s", t.Tag(), shortDur(time.Since(start).Round(time.Second)), text)
			if (t.Agent == "codex") != (me.Agent == "codex") {
				out += fmt.Sprintf("\n\n%s %s", fromAA, tellBack)
			}
			return out, nil
		}
		if n%3 == 0 { // about once a second: is it sitting idle with the question unread?
			s.askWake(ctx, t.ID)
		}
		if time.Since(start) >= wait {
			break
		}
		select {
		case <-ctx.Done(): // the caller went away: what comes is left for its inbox
			return "", ctx.Err()
		case <-tick.C:
		}
	}
	state := "is still working on it"
	if cur, _ := st.Session(ctx, t.ID); cur != nil {
		switch {
		case !live(cur):
			state = "has closed"
		case cur.Status == "waiting":
			state = "is waiting at a permission prompt in its terminal"
		case cur.Status == "idle" && st.AskedOf(ctx, cur.ID):
			state = "has not picked the question up (somebody may be typing in its terminal)"
		case cur.Status == "idle":
			state = "read the question and stopped without answering"
		}
	}
	return fmt.Sprintf("No answer from %s in %s: it %s. The question stays with it, and its answer reaches you as a normal message. "+
		"Do not wait idle: carry on with what does not depend on it.", t.Tag(), shortDur(wait), state), nil
}

// askWake wakes a session of this machine that sits idle with a question waiting.
func (s *Server) askWake(ctx context.Context, id string) {
	sess, err := s.st.Session(ctx, id)
	if err != nil || sess == nil || !s.mine(sess) || sess.PID <= 0 || !agentAlive(sess) || sess.Boot != bootTime() || !s.wakeable(sess) {
		return
	}
	s.mail(ctx, sess)
}

// owed: questions this session read in the turn that just ended and did not answer. Said once each.
func (s *Server) owed(ctx context.Context, sess *Session) string {
	rows, err := s.st.db.Query(ctx, `SELECT q.id, q.from_name, coalesce(f.num, 0) FROM messages q LEFT JOIN sessions f ON f.id=q.from_session
		WHERE q.to_session=$1 AND q.asked AND q.delivered_at IS NOT NULL AND q.wait_until > now()
		AND NOT EXISTS (SELECT 1 FROM messages a WHERE a.answers=q.id AND a.answers > 0) ORDER BY q.id`, sess.ID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	s.owedSaid.Range(func(k, at any) bool { // a question is waited for askMax at the longest
		if time.Since(at.(time.Time)) > 2*askMax {
			s.owedSaid.Delete(k)
		}
		return true
	})
	var who []string
	for rows.Next() {
		var id int64
		var name string
		var num int
		if rows.Scan(&id, &name, &num) != nil {
			continue
		}
		if _, said := s.owedSaid.LoadOrStore(id, time.Now()); !said {
			who = append(who, fmt.Sprintf("#%d `%s`", num, name))
		}
	}
	if len(who) == 0 {
		return ""
	}
	return fmt.Sprintf("%s %s asked you something and still holds its turn open for your answer. Answer now with the send tool (to=its #number), "+
		"in one message complete in itself, even when the answer is \"not yet, because ...\". Then stop.", fromAA, strings.Join(who, " and "))
}

// directStats: how fast the questions asked in a window got their answers.
type directStats struct {
	Asked   int     `json:"asked"`
	Buckets []int   `json:"buckets"`  // answered within 30 s, 2 min, 10 min, 30 min, or later
	Open    int     `json:"open"`     // no answer (yet)
	Median  float64 `json:"median_s"` // -1: none was answered
	Partner int     `json:"partner"`  // answered by a partner without a terminal
}

var directEdges = []float64{30, 120, 600, 1800}

func (st *Store) directStats(ctx context.Context, since, until time.Time) (directStats, error) {
	out := directStats{Buckets: make([]int, len(directEdges)+1)}
	rows, err := st.db.Query(ctx, `SELECT extract(epoch FROM a.created_at - q.created_at)::float8, q.partner
		FROM messages q LEFT JOIN LATERAL (SELECT created_at FROM messages a WHERE a.answers=q.id AND a.answers > 0 ORDER BY a.id LIMIT 1) a ON true
		WHERE q.asked AND q.created_at BETWEEN $1 AND $2`, since, until)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var took []float64
	for rows.Next() {
		var secs *float64
		var partner bool
		if err := rows.Scan(&secs, &partner); err != nil {
			return out, err
		}
		out.Asked++
		if secs == nil {
			out.Open++
			continue
		}
		out.Buckets[bucketOf(directEdges, *secs)]++
		took = append(took, *secs)
		if partner {
			out.Partner++
		}
	}
	out.Median = median(took)
	return out, rows.Err()
}

// ---------------- partners without a terminal ----------------

// partnerOf: the session a partner without a terminal is answering right now ("" for any other session).
func (st *Store) partnerOf(ctx context.Context, id string) string {
	var by string
	_ = st.db.QueryRow(ctx, `SELECT by_session FROM partners WHERE session_id=$1 AND machine=$2`, id, st.Machine).Scan(&by)
	return by
}

// partnerMode: what a partner may do, from what its asker may right now. Never more than the asker,
// and only reading when that is not known. A Codex session's record can be an older run's, so its
// own process is asked.
func partnerMode(asker *Session) string {
	mode := asker.Mode
	if asker.Agent == "codex" {
		mode = ""
		if codexAlive(asker.PID) {
			mode = codexMode(asker.PID)
		}
	}
	switch mode {
	case "bypassPermissions":
		return "all"
	case "acceptEdits":
		return "edit"
	}
	return "read"
}

// partnerCmd builds the run: a new conversation, or the one kept from before (thread).
func partnerCmd(ctx context.Context, kind, mode, cwd, thread, last string) (*exec.Cmd, error) {
	var cmd *exec.Cmd
	if kind == "codex" {
		bin := codexBin()
		if bin == "" {
			return nil, errors.New("codex is not installed on this machine")
		}
		args := []string{"exec"}
		if thread != "" {
			args = append(args, "resume", thread)
		}
		args = append(args, "-c", `mcp_servers.agent-agent.env.AA_PARTNER="1"`) // Codex hands its tools only what its config names
		switch mode {
		case "all":
			args = append(args, codexYolo)
		case "edit":
			args = append(args, "-c", `sandbox_mode="workspace-write"`, "-c", `approval_policy="never"`)
		default:
			args = append(args, "-c", `sandbox_mode="read-only"`, "-c", `approval_policy="never"`)
		}
		cmd = exec.CommandContext(ctx, bin, append(args, "--skip-git-repo-check", "--json", "-o", last, "-")...)
	} else {
		args := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode",
			map[string]string{"all": "bypassPermissions", "edit": "acceptEdits"}[mode]}
		if mode == "read" {
			args[len(args)-1] = "plan"
		}
		if thread != "" {
			args = append(args, "--resume", thread)
		}
		cmd = exec.CommandContext(ctx, claudeBin(), args...)
	}
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "AA_PARTNER=1") // its ask tool refuses: a partner does not start partners
	if p := loginPath(ctx); p != "" {              // the supervisor's own PATH is launchd's: too short for what a partner runs
		cmd.Env = append(cmd.Env, "PATH="+p)
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd, nil
}

// partnerLine reads one line a partner prints: the conversation's id when it starts, and for
// Claude Code the answer when it ends (Codex writes its own to a file), or why it failed.
func partnerLine(kind string, line []byte) (thread, answer string, failed bool) {
	var l struct {
		Type     string `json:"type"`
		Subtype  string `json:"subtype"`
		ThreadID string `json:"thread_id"`
		Session  string `json:"session_id"`
		Result   string `json:"result"`
		IsError  bool   `json:"is_error"`
		Error    struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &l) != nil {
		return
	}
	if kind == "codex" {
		if l.Type == "thread.started" {
			thread = l.ThreadID
		}
		if l.Type == "turn.failed" {
			answer, failed = l.Error.Message, true
		}
		return
	}
	switch l.Type {
	case "system":
		if l.Subtype == "init" {
			thread = l.Session
		}
	case "result":
		thread, answer, failed = l.Session, l.Result, l.IsError
	}
	return
}

// partnerRetries: how often a question is taken up again after a 429, over about half an hour.
const partnerRetries = 5

func partnerPrompt(asker *Session, kind, mode, body string) string {
	may := map[string]string{
		"all":  "You may read, run and change anything it could.",
		"edit": "You may read and run things and change files in this folder.",
		"read": "You may read and run things, but not change files: where a change is needed, give it as a patch in your answer.",
	}[mode]
	return fmt.Sprintf("%s You are the %s partner of `%s` (#%d, %s), working in the same folder %s. It asks you the following and holds its turn open "+
		"until you finish. %s You share its files: do not undo its changes. Your LAST message goes back to it as your answer, so make that complete "+
		"in itself and short: what you found or did, which files you changed, and what it should check. Do not use the ask or send tools for the answer.\n\n%s",
		fromAA, map[string]string{"codex": "Codex", "claude": "Claude Code"}[kind], asker.Name, asker.Num, agentKind(asker), home(asker.Cwd), may, body)
}

// partnerJob is one question a partner is working on. The asker gives up waiting at most once, the
// run finishes at most once, and whichever is first decides how the answer travels.
type partnerJob struct {
	mu       sync.Mutex
	done     bool
	gaveUp   bool
	finished chan string
}

func (j *partnerJob) giveUp() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.done {
		return false
	}
	j.gaveUp = true
	return true
}

// finish reports whether the asker still waits for it.
func (j *partnerJob) finish() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.done = true
	return !j.gaveUp
}

// partnerAsk asks the partner of this kind in the asker's folder, starting one when there is none.
func (s *Server) partnerAsk(ctx context.Context, me *Session, kind, body string, wait time.Duration) (string, error) {
	if me.Cwd == "" || !s.mine(me) {
		return "", errors.New("a partner works in your folder on your machine, and agent-agent does not know yours")
	}
	if h, _ := os.UserHomeDir(); sameDir(me.Cwd, h) {
		return "", errors.New("a partner is for a project folder, not the home folder: ask a session by name")
	}
	name := map[string]string{"codex": "Codex", "claude": "Claude Code"}[kind]
	job := &partnerJob{finished: make(chan string, 1)}
	start := time.Now()
	s.st.Event(ctx, me.ID, "ask", fmt.Sprintf("a %s partner: %s", name, head(body, 120)))
	go s.partnerRun(context.WithoutCancel(ctx), me, kind, body, job)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	var text string
	select {
	case text = <-job.finished:
	case <-ctx.Done():
		if job.giveUp() {
			return "", ctx.Err()
		}
		text = <-job.finished
	case <-timer.C:
		if job.giveUp() {
			return fmt.Sprintf("Your %s partner is still working on it after %s. Its answer reaches you as a normal message when it is done. "+
				"Do not wait idle: carry on with what does not depend on it.", name, shortDur(wait)), nil
		}
		text = <-job.finished
	}
	out := fmt.Sprintf("Your %s partner answers (%s):\n\n%s", name, shortDur(time.Since(start).Round(time.Second)), text)
	if kind == otherKind(me) {
		var num int
		_ = s.st.db.QueryRow(ctx, `SELECT coalesce(x.num, 0) FROM partners p JOIN sessions x ON x.id=p.session_id WHERE p.machine=$1 AND p.cwd=$2 AND p.agent=$3`,
			s.st.Machine, realPath(me.Cwd), kind).Scan(&num)
		if num > 0 {
			out += fmt.Sprintf("\n\n%s It is #%d. %s", fromAA, num, tellBack)
		}
	}
	return out, nil
}

// partnerRun runs one question through the folder's partner, one at a time per folder and kind, and
// records the question and the answer as messages between the two sessions.
func (s *Server) partnerRun(ctx context.Context, me *Session, kind, body string, job *partnerJob) {
	st := s.st
	ctx, cancel := context.WithTimeout(ctx, partnerMax+5*time.Minute) // the whole of it, waiting in line included
	defer cancel()
	cwd, name := realPath(me.Cwd), map[string]string{"codex": "Codex", "claude": "Claude Code"}[kind]
	// deliver hands the answer to the asker if it still waits, and otherwise leaves it as a message
	deliver := func(partner *Session, q int64, answer string, ok bool) {
		waits := job.finish()
		var err error
		switch {
		case partner != nil && q != 0:
			// a run that failed is no answer to the question; read already when the asker still waits
			_, err = st.db.Exec(ctx, `INSERT INTO messages (from_session, from_name, to_session, body, answers, delivered_at)
				VALUES ($1,$2,$3,$4, CASE WHEN $6 THEN $5::bigint ELSE 0 END, CASE WHEN $7 THEN now() END)`, partner.ID, partner.Name, me.ID, answer, q, ok, waits)
			if ok {
				st.Event(ctx, me.ID, "answer", fmt.Sprintf("%s, a partner without a terminal", partner.Name))
			}
		case !waits:
			err = errors.New("no session to come from")
		}
		if err != nil && !waits { // nobody holds a turn open for it, and it is not on record: say it as the supervisor
			_ = st.Send(context.WithoutCancel(ctx), aaSender, aaSender, []*Session{me}, fmt.Sprintf("Your %s partner answers:\n\n%s", name, answer))
		}
		job.finished <- answer
	}
	lock, _ := s.partnerMu.LoadOrStore(kind+"|"+cwd, make(chan struct{}, 1))
	select {
	case lock.(chan struct{}) <- struct{}{}:
		defer func() { <-lock.(chan struct{}) }()
	case <-ctx.Done():
		deliver(nil, 0, fmt.Sprintf("The %s partner of this folder was busy with earlier questions for %s and never got to yours.", name, shortDur(partnerMax)), false)
		return
	}
	s.partnerUp.Store(kind+"|"+cwd, true)
	defer s.partnerUp.Delete(kind + "|" + cwd)

	var thread string
	_ = st.db.QueryRow(ctx, `SELECT session_id FROM partners WHERE machine=$1 AND cwd=$2 AND agent=$3`, st.Machine, cwd, kind).Scan(&thread)
	if thread != "" { // known before it starts: its own ask is refused from its first moment
		_ = st.Exec(ctx, `UPDATE partners SET by_session=$2 WHERE session_id=$1 AND machine=$3`, thread, me.ID, st.Machine)
	}
	mode := partnerMode(me)
	var q int64
	var partner *Session
	// the question is on record as soon as the conversation has an id
	began := func(id string) {
		if id == "" || q != 0 {
			return
		}
		thread = id
		partner, _, _ = st.Touch(ctx, touch{ID: id, Cwd: cwd, Event: "partner", Agent: kind, Boot: bootTime()})
		if partner == nil {
			return
		}
		if !partner.Named {
			if err := st.Rename(ctx, id, st.uniqueName(ctx, strings.TrimRight(cwd, "/")+"-"+kind+"-partner")); err == nil {
				partner, _ = st.Session(ctx, id)
			}
		}
		_ = st.Exec(ctx, `INSERT INTO partners (machine, cwd, agent, session_id, by_session) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (machine, cwd, agent) DO UPDATE SET session_id=excluded.session_id, by_session=excluded.by_session, at=now()`,
			st.Machine, cwd, kind, id, me.ID)
		_ = st.db.QueryRow(ctx, `INSERT INTO messages (from_session, from_name, to_session, body, asked, partner, delivered_at)
			VALUES ($1,$2,$3,$4,true,true,now()) RETURNING id`, me.ID, me.Name, id, body).Scan(&q)
	}
	run := func(resume, prompt string) (string, error) {
		rctx, cancel := context.WithTimeout(ctx, partnerMax)
		defer cancel()
		last := filepath.Join(os.TempDir(), fmt.Sprintf("aa-partner-%d-%d.txt", os.Getpid(), time.Now().UnixNano()))
		defer os.Remove(last)
		cmd, err := partnerCmd(rctx, kind, mode, cwd, resume, last)
		if err != nil {
			return "", err
		}
		cmd.Stdin = strings.NewReader(prompt)
		out, err := cmd.StdoutPipe()
		if err != nil {
			return "", err
		}
		var errb strings.Builder
		cmd.Stderr = &errb
		if err := cmd.Start(); err != nil {
			return "", err
		}
		answer, failed := "", false
		r := bufio.NewReaderSize(out, 1<<16)
		for {
			line, rerr := r.ReadBytes('\n')
			if id, a, f := partnerLine(kind, line); id != "" || a != "" {
				began(id)
				if a != "" {
					answer, failed = a, f
				}
			}
			if rerr != nil {
				break
			}
		}
		_, _ = io.Copy(io.Discard, out)
		werr := cmd.Wait()
		if b, err := os.ReadFile(last); err == nil && strings.TrimSpace(string(b)) != "" && !failed {
			answer = string(b)
		}
		answer = strings.TrimSpace(answer)
		switch {
		case rctx.Err() != nil:
			return answer, fmt.Errorf("it did not finish in %s and was stopped", shortDur(partnerMax))
		case werr != nil && answer == "":
			return "", fmt.Errorf("%v: %s", werr, tail(strings.TrimSpace(errb.String()), 400))
		case failed:
			return "", errors.New(head(answer, 600))
		case answer == "":
			return "", errors.New("it ended without saying anything")
		}
		return answer, nil
	}
	question := partnerPrompt(me, kind, mode, body)
	answer, err := run(thread, question)
	// refused for too many requests: the same conversation goes on when it may
	for tries := 0; tries < partnerRetries && err != nil && tooManyRe.MatchString(err.Error()) && ctx.Err() == nil; tries++ {
		at := retryAt(err.Error(), time.Now(), tries)
		st.Event(ctx, me.ID, "limited", fmt.Sprintf("its %s partner got 429 Too Many Requests, trying again at %s", name, stamp(at, time.Now())))
		select {
		case <-time.After(time.Until(at)):
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		if q == 0 { // refused before the question was on record
			answer, err = run(thread, question)
		} else {
			answer, err = run(thread, tooManyText+" Your last message is still the answer to the question you were asked.")
		}
	}
	if err != nil && thread != "" && q == 0 && ctx.Err() == nil && !tooManyRe.MatchString(err.Error()) { // the conversation kept from before is gone: start a new one
		_ = st.Exec(ctx, `UPDATE partners SET by_session='' WHERE session_id=$1 AND machine=$2`, thread, st.Machine)
		thread = ""
		answer, err = run("", question)
	}
	if q == 0 && err == nil { // it never said which conversation it is: the one that was asked for
		began(thread)
	}
	if err != nil {
		st.Event(ctx, me.ID, "ask_failed", kind+" partner: "+head(err.Error(), 200))
		answer = strings.TrimSpace(fmt.Sprintf("The %s partner could not answer: %v\n\n%s", name, err, answer))
	}
	if thread != "" {
		// over until it is asked again: nobody types into it, and nothing wakes it
		_ = st.Exec(context.WithoutCancel(ctx), `UPDATE partners SET by_session='' WHERE session_id=$1 AND machine=$2`, thread, st.Machine)
		_ = st.Exec(context.WithoutCancel(ctx), `UPDATE sessions SET status='ended', pid=0, idle_since=now() WHERE id=$1
			AND EXISTS (SELECT 1 FROM partners WHERE session_id=$1)`, thread)
	}
	deliver(partner, q, answer, err == nil)
}

// ---------------- Codex's tool timeout ----------------

// ourToolSecs finds our entry in Codex's config: its header's line (-1: not there, or more than
// once), and its tool timeout (0: not set). set says that the key is there in any form, also one
// this does not read, so that it is never written twice.
func ourToolSecs(config string) (header, secs int, set bool) {
	header = -1
	in, headers := false, 0
	for i, l := range strings.Split(config, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			if in = l == "[mcp_servers.agent-agent]"; in {
				header = i
				headers++
			}
			continue
		}
		if k, v, ok := strings.Cut(l, "="); in && ok && strings.TrimSpace(k) == "tool_timeout_sec" {
			v, _, _ = strings.Cut(v, "#") // a comment after the number
			n, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
			secs, set = int(n), true
		}
	}
	if headers != 1 {
		header = -1
	}
	return
}

// codexToolSecs reads how long Codex lets one of our tool calls run (0: not set, Codex's own 60 s).
func codexToolSecs(config string) int {
	_, secs, _ := ourToolSecs(config)
	return secs
}

// withToolSecs gives our entry in Codex's config a tool timeout when it has none, so that an ask can
// wait for its answer. The rest of the file is left as it is.
func withToolSecs(config string, secs int) (string, bool) {
	header, _, set := ourToolSecs(config)
	if set || header < 0 || secs <= 0 {
		return config, false
	}
	lines := strings.Split(config, "\n")
	out := append([]string{}, lines[:header+1]...)
	out = append(out, fmt.Sprintf("tool_timeout_sec = %d", secs))
	return strings.Join(append(out, lines[header+1:]...), "\n"), true
}

const codexAskSecs = 900 // what install sets

func codexConfigPath() string { return filepath.Join(codexHome(), "config.toml") }

// setCodexToolSecs is the install step.
func setCodexToolSecs(secs int) error {
	path := codexConfigPath()
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	out, changed := withToolSecs(string(b), secs)
	if !changed {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp := path + ".agent-agent"
	if err := os.WriteFile(tmp, []byte(out), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// partnerStart: is this session a partner without a terminal that is just being started? Its row in
// partners is written a moment after its first hook.
func (s *Server) partnerStart(ctx context.Context, sess *Session) bool {
	if s.st.partnerOf(ctx, sess.ID) != "" {
		return true
	}
	_, up := s.partnerUp.Load(sess.Agent + "|" + realPath(sess.Cwd))
	return up && time.Since(sess.CreatedAt) < time.Minute
}

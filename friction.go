package main

// Where Claude Code and Codex get in each other's way, and points nobody answers.
//
// A review is not a question, so whoever gets one tends to fix what it says and move on without a
// word: the other one never learns what became of it, and raises it again. So a session is told to
// report back when it is handed one; what still has no answer after AA_POINT_ASK is put to it once,
// and `points` settles a point by its number, without waking the one who raised it.
//
// Friction is counted from what is on record: points that were wrong, flat refusals (pairs.go reads
// them from the messages), a file both changed, and waiting for something the other has claimed.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	pointAge   = 72 * time.Hour // older ones are history
	pointEvery = 6 * time.Hour  // between two lists to one session
	pointIdle  = 24 * time.Hour // a session nobody used for this long is left alone
	pointMax   = 12             // of one list
)

// tellBack goes with everything one kind of agent says to the other.
const tellBack = "If it points out faults or doubts in your work, do not settle them silently: when you have dealt with them, tell it in ONE send what came of each: " +
	"fixed (what changed), wrong (why) or later. That is not an acknowledgement; it asks for no reply."

// openPoint is a point about a session's work that has no answer.
type openPoint struct {
	ID         int64
	Kind, What string
	Msg        int64
	From       string
	Num        int
}

func pointLines(ps []openPoint) string {
	var b strings.Builder
	for _, p := range ps {
		fmt.Fprintf(&b, "%d. (%s, from #%d %s, message %d) %s\n", p.ID, p.Kind, p.Num, p.From, p.Msg, p.What)
	}
	return b.String()
}

// about: the points raised by the other kind about this session's work. $1 is the session.
const about = `((p.by_agent='codex' AND p.claude=$1) OR (p.by_agent<>'codex' AND p.codex=$1))`

func (st *Store) openPoints(ctx context.Context, id, more string, args ...any) ([]openPoint, error) {
	rows, err := st.db.Query(ctx, `SELECT p.id, p.kind, p.what, p.msg, x.name, coalesce(x.num, 0) FROM points p
		JOIN sessions x ON x.id = CASE WHEN p.by_agent='codex' THEN p.codex ELSE p.claude END
		WHERE `+about+` AND `+more, append([]any{id}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []openPoint
	for rows.Next() {
		var p openPoint
		if err := rows.Scan(&p.ID, &p.Kind, &p.What, &p.Msg, &p.From, &p.Num); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// pointIDs reads "1471, #1472 1473".
func pointIDs(s string) ([]int64, error) {
	var out []int64
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '#' }) {
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("%q is not the number of a point: `points` lists them", f)
		}
		out = append(out, n)
	}
	return out, nil
}

// pointsOp lists the points about the caller's work that have no answer, or settles some.
func (s *Server) pointsOp(ctx context.Context, me *Session, a map[string]string) (string, error) {
	ids, err := pointIDs(a["ids"])
	if err != nil {
		return "", err
	}
	if len(ids) == 0 {
		if a["result"] != "" {
			return "", errors.New("which points? Give their numbers")
		}
		ps, err := s.st.openPoints(ctx, me.ID, `p.outcome='open' ORDER BY p.id DESC LIMIT 60`)
		if err != nil {
			return "", err
		}
		if len(ps) == 0 {
			return "Every point raised about your work has an answer.", nil
		}
		return fmt.Sprintf("%d point(s) about your work without an answer, newest first:\n%s", len(ps), pointLines(ps)), nil
	}
	text := head(oneLine(a["text"]), 200)
	outcome := map[string]string{"fixed": "right", "wrong": "wrong", "later": "later"}[strings.ToLower(strings.TrimSpace(a["result"]))]
	if outcome == "" {
		return "", errors.New("result is fixed, wrong or later")
	}
	if text == "" && outcome != "later" {
		return "", errors.New("say what changed (fixed) or why it is not so (wrong)")
	}
	changed, note := "", text
	if outcome == "right" {
		changed, note = text, ""
	}
	rows, err := s.st.db.Query(ctx, `UPDATE points p SET outcome=$3, checked=false, changed=$4, note=$5, effect='', reply=0
		WHERE `+about+` AND p.id=ANY($2) AND p.outcome IN ('open','later')
		RETURNING p.id, p.what, CASE WHEN p.by_agent='codex' THEN p.codex ELSE p.claude END`, me.ID, ids, outcome, changed, note)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	told, n := map[string][]string{}, 0
	for rows.Next() {
		var id int64
		var what, by string
		if err := rows.Scan(&id, &what, &by); err != nil {
			return "", err
		}
		told[by] = append(told[by], what)
		n++
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if n == 0 {
		return "", errors.New("none of these is an open point about your work: `points` lists them")
	}
	word := map[string]string{"right": "fixed", "wrong": "not so", "later": "for later"}[outcome]
	for by, what := range told { // it reads this with its next tool call or prompt, and is not woken for it
		l := fmt.Sprintf("%s `%s` settled what you raised about its work (%s): %s.", fromAA, me.Name, word, strings.Join(what, "; "))
		if text != "" {
			l += " It says: " + text
		}
		s.note(by, l)
	}
	out := fmt.Sprintf("%d point(s) recorded as %s.", n, word)
	if n < len(ids) {
		out += fmt.Sprintf(" The other %d had an answer already, or are not about your work.", len(ids)-n)
	}
	return out, nil
}

// pointsDue puts to each Claude Code session, once, the faults Codex found that it never answered.
// Only when all it wrote to that Codex has been read: the answer may be in there.
func (s *Server) pointsDue(ctx context.Context, alive []*Session) {
	after := s.c().PointAsk
	if after <= 0 {
		return
	}
	for _, sess := range alive {
		if sess.Agent == "codex" || !live(sess) || !s.mine(sess) || sess.LimitedUntil != nil ||
			(sess.IdleSince != nil && time.Since(*sess.IdleSince) > pointIdle) {
			continue
		}
		ps, err := s.st.openPoints(ctx, sess.ID, `p.by_agent='codex' AND p.outcome='open' AND p.kind<>'idea' AND p.asked_at IS NULL
			AND p.at > now() - $2::interval AND p.at < now() - $3::interval
			AND NOT EXISTS (SELECT 1 FROM points q WHERE q.claude=$1 AND q.asked_at > now() - $4::interval)
			AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.from_session=p.claude AND m.to_session=p.codex AND NOT m.fyi
				AND m.id > coalesce((SELECT upto FROM pair_reads r WHERE r.claude=p.claude AND r.codex=p.codex), 0))
			ORDER BY p.kind='bug' DESC, p.id LIMIT $5`, pgInterval(pointAge), pgInterval(after), pgInterval(pointEvery), pointMax)
		if err != nil || len(ps) == 0 {
			continue
		}
		var ids []int64
		for _, p := range ps {
			ids = append(ids, p.ID)
		}
		if s.st.Exec(ctx, `UPDATE points SET asked_at=now() WHERE id=ANY($1)`, ids) != nil {
			continue // it would be asked again and again
		}
		_ = s.st.Send(ctx, "", "agent-agent", []*Session{sess}, fmt.Sprintf("Codex raised %d point(s) about your work that have no answer on record. It cannot tell what is fixed and what was missed, and may raise them again.\n%s"+
			"Look at each one, put right what is right, then record what came of it, several numbers at once if they share an answer:\n"+
			"  agent-agent points answer <number,number> fixed|wrong|later \"<what changed, or why>\"\n"+
			"If you fixed it long ago, just record that. `later` is a fine answer for what belongs to paused work or needs the user: do not start paused work for this. "+
			"Codex is told without being woken, so send it nothing about these. "+
			"When they are settled, go on with the next step you had planned, if you had one and it waits for nothing: do not end your turn by naming it.", len(ps), pointLines(ps)))
		s.st.Event(ctx, sess.ID, "points_asked", fmt.Sprintf("%d point(s) from Codex without an answer", len(ps)))
	}
}

// refusal is a message in which one flatly turned down what the other proposed or concluded.
type refusal struct {
	By   string
	What string
	Msg  int64
	At   time.Time
}

// refusals keeps those that the messages bear out.
func (r reading) refusals(ms []said) []refusal {
	by := map[int64]said{}
	for _, m := range ms {
		by[m.ID] = m
	}
	var out []refusal
	seen := map[int64]bool{}
	for _, x := range r.Refused {
		m, ok := by[x.Msg]
		what := head(oneLine(x.What), 200)
		if !ok || m.By != x.By || what == "" || seen[x.Msg] {
			continue
		}
		seen[x.Msg] = true
		out = append(out, refusal{By: x.By, What: what, Msg: x.Msg, At: m.At})
	}
	return out
}

// friction is one time they got in each other's way. Points that were wrong are not here: the page
// has them already.
type friction struct {
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"` // refused | file | wait
	By       string    `json:"by"`   // claude | codex: who refused, changed the file second, or waited
	Claude   string    `json:"claude"`
	Codex    string    `json:"codex"`
	ClaudeAs string    `json:"claude_name"`
	CodexAs  string    `json:"codex_name"`
	Folder   string    `json:"folder"`
	What     string    `json:"what"`
	Msg      int64     `json:"msg"`
}

// frictionEvent takes apart what is on record of a file both changed or a wait for a claim:
// "a.py, also changed by NAME", "gpu-7:3 (held by NAME, NAME)".
func frictionEvent(kind, detail string) (what string, others []string) {
	if kind == "same_file" {
		if i := strings.LastIndex(detail, ", also changed by "); i > 0 {
			return detail[:i], []string{detail[i+len(", also changed by "):]}
		}
		return "", nil
	}
	i := strings.LastIndex(detail, " (held by ")
	if i < 1 {
		return "", nil
	}
	return detail[:i], strings.Split(strings.TrimSuffix(detail[i+len(" (held by "):], ")"), ", ")
}

func (st *Store) Friction(ctx context.Context) ([]friction, error) {
	type who struct{ id, name, agent, cwd string }
	ids, names := map[string]who{}, map[string]who{}
	rows, err := st.db.Query(ctx, `SELECT id, name, agent, cwd, aliases FROM sessions WHERE machine=$1 ORDER BY last_seen`, st.Machine)
	if err != nil {
		return nil, err
	}
	type old struct {
		name string
		w    who
	}
	var olds []old
	for rows.Next() {
		var w who
		var was []string
		if err := rows.Scan(&w.id, &w.name, &w.agent, &w.cwd, &was); err != nil {
			rows.Close()
			return nil, err
		}
		if w.agent != "codex" {
			w.agent = "claude"
		}
		ids[w.id], names[w.name] = w, w // the one seen last has the name
		for _, a := range was {
			olds = append(olds, old{a, w})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, o := range olds {
		if _, taken := names[o.name]; !taken {
			names[o.name] = o.w
		}
	}
	out := []friction{}
	add := func(at time.Time, kind string, a, b who, what string, msg int64) {
		if a.id == "" || b.id == "" || a.agent == b.agent {
			return
		}
		f := friction{At: at, Kind: kind, By: a.agent, What: what, Msg: msg}
		if a.agent == "codex" {
			a, b = b, a
		}
		f.Claude, f.ClaudeAs, f.Codex, f.CodexAs, f.Folder = a.id, a.name, b.id, b.name, a.cwd
		out = append(out, f)
	}
	rows, err = st.db.Query(ctx, `SELECT at, claude, codex, by_agent, what, msg, '' FROM refusals
		UNION ALL SELECT created_at, session_id, '', '', detail, 0, kind FROM events WHERE kind IN ('same_file','claim_wait') AND session_id IS NOT NULL
		ORDER BY 1 DESC LIMIT 3000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var at time.Time
		var a, b, by, what, kind string
		var msg int64
		if err := rows.Scan(&at, &a, &b, &by, &what, &msg, &kind); err != nil {
			return nil, err
		}
		if kind == "" {
			if by == "codex" {
				a, b = b, a
			}
			add(at, "refused", ids[a], ids[b], what, msg)
			continue
		}
		thing, others := frictionEvent(kind, what)
		for _, o := range others {
			add(at, map[string]string{"same_file": "file", "claim_wait": "wait"}[kind], ids[a], names[o], thing, 0)
		}
	}
	return out, rows.Err()
}

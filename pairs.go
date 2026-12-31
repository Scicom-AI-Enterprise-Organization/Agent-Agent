package main

// How much Claude Code and Codex improve each other's work, and how often each is right. When one
// of each writes to the other, a model reads their messages and lists the points one raised about
// the other's work, and what came of each: right, wrong, or no answer yet, and what was changed.
// Points without an answer are shown to it again with the next messages, which may settle them.
// It reads a pair when it has been quiet for a while, at most once per AA_PAIR_READ, or on request.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

const pairSchema = `
-- what Claude Code and Codex said about each other's work, and what came of it
CREATE TABLE IF NOT EXISTS points (
  id          bigserial PRIMARY KEY,
  claude      text NOT NULL,
  codex       text NOT NULL,
  folder      text NOT NULL DEFAULT '',
  by_agent    text NOT NULL,
  kind        text NOT NULL,
  what        text NOT NULL,
  outcome     text NOT NULL,
  checked     boolean NOT NULL DEFAULT false,
  changed     text NOT NULL DEFAULT '',
  effect      text NOT NULL DEFAULT '',
  msg         bigint NOT NULL,
  reply       bigint NOT NULL DEFAULT 0,
  at          timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS points_pair ON points(claude, codex);
-- faults one planted to see whether the other finds them
CREATE TABLE IF NOT EXISTS point_tests (
  claude  text NOT NULL,
  codex   text NOT NULL,
  folder  text NOT NULL DEFAULT '',
  who     text NOT NULL,
  passed  int NOT NULL,
  total   int NOT NULL,
  msg     bigint NOT NULL,
  at      timestamptz NOT NULL,
  PRIMARY KEY (claude, codex, who, msg)
);
ALTER TABLE points ADD COLUMN IF NOT EXISTS note     text NOT NULL DEFAULT '';  -- why it is wrong or waits, by the one it is about
ALTER TABLE points ADD COLUMN IF NOT EXISTS asked_at timestamptz;               -- put to the one it is about, for want of an answer
-- one flatly turned down what the other proposed or concluded
CREATE TABLE IF NOT EXISTS refusals (
  claude    text NOT NULL,
  codex     text NOT NULL,
  by_agent  text NOT NULL,
  what      text NOT NULL,
  msg       bigint PRIMARY KEY,
  at        timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS pair_reads (
  claude  text NOT NULL,
  codex   text NOT NULL,
  upto    bigint NOT NULL,
  at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (claude, codex)
);
`

const (
	pairMin   = 4                // fewer messages than this are a question and an answer, not a review
	pairBody  = 3000             // of each message
	pairChunk = 80000            // of one reading
	pairOpen  = 80               // unanswered points shown again
	pairQuiet = 10 * time.Minute // no message for this long: they have finished talking
)

// pair is one Claude Code and one Codex session that write to each other.
type pair struct {
	Claude   string     `json:"claude"`
	Codex    string     `json:"codex"`
	ClaudeAs string     `json:"claude_name"`
	CodexAs  string     `json:"codex_name"`
	Folder   string     `json:"folder"`
	Messages int        `json:"messages"`
	Unread   int        `json:"unread"` // not read for points yet
	Last     time.Time  `json:"last"`
	ReadAt   *time.Time `json:"read_at"`
	upto     int64
}

func (p pair) key() string { return p.Claude + " " + p.Codex }

type point struct {
	ID      int64     `json:"id"`
	Claude  string    `json:"claude"`
	Codex   string    `json:"codex"`
	Folder  string    `json:"folder"`
	By      string    `json:"by"`      // claude | codex: who raised it, about the other's work
	Kind    string    `json:"kind"`    // bug | claim | quality | idea
	What    string    `json:"what"`    //
	Outcome string    `json:"outcome"` // right | partly | wrong | later | open
	Checked bool      `json:"checked"` // tested by the other, not only agreed with
	Changed string    `json:"changed"`
	Effect  string    `json:"effect"`
	Note    string    `json:"note"` // of the one it is about: why it is wrong, or waits
	Msg     int64     `json:"msg"`
	Reply   int64     `json:"reply"`
	At      time.Time `json:"at"`
}

type pointTest struct {
	Claude string    `json:"claude"`
	Codex  string    `json:"codex"`
	Folder string    `json:"folder"`
	Who    string    `json:"who"`
	Passed int       `json:"passed"`
	Total  int       `json:"total"`
	Msg    int64     `json:"msg"`
	At     time.Time `json:"at"`
}

// pairTalk is every message between a Claude Code and a Codex session, notes for information left out.
const pairTalk = `SELECT m.id, m.created_at, m.body, f.agent AS by_agent,
	CASE WHEN f.agent='codex' THEN t.id ELSE f.id END AS claude,
	CASE WHEN f.agent='codex' THEN f.id ELSE t.id END AS codex
	FROM messages m JOIN sessions f ON f.id=m.from_session JOIN sessions t ON t.id=m.to_session
	WHERE NOT m.fyi AND (f.agent='codex') <> (t.agent='codex')`

// Pairs lists the pairs whose Claude Code runs on this machine and where both have written.
func (st *Store) Pairs(ctx context.Context) ([]pair, error) {
	rows, err := st.db.Query(ctx, `WITH talk AS (`+pairTalk+`)
		SELECT k.claude, k.codex, c.name, x.name, c.cwd, count(*), count(*) FILTER (WHERE k.id > COALESCE(r.upto, 0)), max(k.created_at), r.at, COALESCE(r.upto, 0)
		FROM talk k JOIN sessions c ON c.id=k.claude JOIN sessions x ON x.id=k.codex LEFT JOIN pair_reads r ON r.claude=k.claude AND r.codex=k.codex
		WHERE c.machine=$1 GROUP BY k.claude, k.codex, c.name, x.name, c.cwd, r.at, r.upto
		HAVING count(*) >= $2 AND count(DISTINCT k.by_agent) = 2 ORDER BY max(k.created_at) DESC`, st.Machine, pairMin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []pair{}
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.Claude, &p.Codex, &p.ClaudeAs, &p.CodexAs, &p.Folder, &p.Messages, &p.Unread, &p.Last, &p.ReadAt, &p.upto); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// said is one message of a pair.
type said struct {
	ID   int64
	At   time.Time
	By   string
	Body string
}

// pairLog writes messages out for the model, as many whole ones as fit, and says how many.
func pairLog(ms []said) (string, int) {
	var b strings.Builder
	for i, m := range ms {
		who := "CLAUDE"
		if m.By == "codex" {
			who = "CODEX"
		}
		l := fmt.Sprintf("#%d %s %s: %s\n", m.ID, m.At.Local().Format("01-02 15:04"), who, head(oneLine(m.Body), pairBody))
		if i > 0 && b.Len()+len(l) > pairChunk {
			return b.String(), i
		}
		b.WriteString(l)
	}
	return b.String(), len(ms)
}

// reading is what the model answers.
type reading struct {
	New []struct {
		By      string `json:"by"`
		Kind    string `json:"kind"`
		What    string `json:"what"`
		Outcome string `json:"outcome"`
		Checked bool   `json:"checked"`
		Changed string `json:"changed"`
		Effect  string `json:"effect"`
		Msg     int64  `json:"msg"`
		Reply   int64  `json:"reply"`
	} `json:"new"`
	Settled []struct {
		ID      int64  `json:"id"`
		Outcome string `json:"outcome"`
		Checked bool   `json:"checked"`
		Changed string `json:"changed"`
		Effect  string `json:"effect"`
		Reply   int64  `json:"reply"`
	} `json:"settled"`
	Tests []struct {
		Who    string `json:"who"`
		Passed int    `json:"passed"`
		Total  int    `json:"total"`
		Msg    int64  `json:"msg"`
	} `json:"tests"`
	Refused []struct {
		By   string `json:"by"`
		What string `json:"what"`
		Msg  int64  `json:"msg"`
	} `json:"refused"`
}

// settle holds an outcome against the messages: only an answer of the other one can call a point
// right, or a withdrawal of its own call it wrong. Anything else leaves it open.
func (p *point) settle(outcome string, checked bool, changed, effect string, reply int64, by map[int64]said) {
	p.Outcome, p.Checked, p.Changed, p.Effect, p.Reply = "open", false, "", "", 0
	r, ok := by[reply]
	if !ok || reply <= p.Msg || (r.By == p.By && outcome != "wrong") {
		return
	}
	switch outcome {
	case "right", "partly":
		p.Changed = head(oneLine(changed), 200)
	case "wrong":
	default:
		return
	}
	p.Outcome, p.Checked, p.Effect, p.Reply = outcome, checked, head(oneLine(effect), 160), reply
}

// sift keeps what the messages bear out: points by the one who wrote the message they are from,
// answers to points that were open, tests with sound numbers.
func (r reading) sift(p pair, ms []said, open []point) (fresh, settled []point, tests []pointTest) {
	by := map[int64]said{}
	for _, m := range ms {
		by[m.ID] = m
	}
	seen := map[string]bool{}
	for _, n := range r.New {
		m, ok := by[n.Msg]
		what := head(oneLine(n.What), 240)
		id := fmt.Sprint(n.Msg, strings.ToLower(what))
		if !ok || m.By != n.By || what == "" || seen[id] {
			continue
		}
		seen[id] = true
		switch n.Kind {
		case "bug", "claim", "quality", "idea":
		default:
			n.Kind = "idea"
		}
		x := point{Claude: p.Claude, Codex: p.Codex, Folder: p.Folder, By: n.By, Kind: n.Kind, What: what, Msg: n.Msg, At: m.At}
		x.settle(n.Outcome, n.Checked, n.Changed, n.Effect, n.Reply, by)
		fresh = append(fresh, x)
	}
	was := map[int64]point{}
	for _, o := range open {
		was[o.ID] = o
	}
	for _, n := range r.Settled {
		x, ok := was[n.ID]
		if !ok {
			continue
		}
		if x.settle(n.Outcome, n.Checked, n.Changed, n.Effect, n.Reply, by); x.Outcome != "open" {
			settled = append(settled, x)
			delete(was, n.ID)
		}
	}
	for _, t := range r.Tests {
		m, ok := by[t.Msg]
		if !ok || (t.Who != "claude" && t.Who != "codex") || m.By == t.Who || t.Total < 1 || t.Passed < 0 || t.Passed > t.Total {
			continue // nobody marks its own test
		}
		tests = append(tests, pointTest{Claude: p.Claude, Codex: p.Codex, Folder: p.Folder, Who: t.Who, Passed: t.Passed, Total: t.Total, Msg: t.Msg, At: m.At})
	}
	return
}

const pointCols = `id, claude, codex, folder, by_agent, kind, what, outcome, checked, changed, effect, note, msg, reply, at`

func (st *Store) points(ctx context.Context, where string, args ...any) ([]point, error) {
	rows, err := st.db.Query(ctx, `SELECT `+pointCols+` FROM points `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []point{}
	for rows.Next() {
		var p point
		if err := rows.Scan(&p.ID, &p.Claude, &p.Codex, &p.Folder, &p.By, &p.Kind, &p.What, &p.Outcome, &p.Checked, &p.Changed, &p.Effect, &p.Note, &p.Msg, &p.Reply, &p.At); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// readPair reads what a pair wrote since it was last read, in as many goes as it needs.
func (s *Server) readPair(ctx context.Context, p pair) error {
	if _, running := s.pairBusy.LoadOrStore(p.key(), true); running {
		return nil
	}
	defer s.pairBusy.Delete(p.key())
	for {
		// from the record, not from p: another reading may have finished since p was listed
		rows, err := s.st.db.Query(ctx, `WITH talk AS (`+pairTalk+`) SELECT id, created_at, by_agent, body FROM talk
			WHERE claude=$1 AND codex=$2 AND id > COALESCE((SELECT upto FROM pair_reads WHERE claude=$1 AND codex=$2), 0) ORDER BY id LIMIT 400`, p.Claude, p.Codex)
		if err != nil {
			return err
		}
		var ms []said
		for rows.Next() {
			var m said
			if err := rows.Scan(&m.ID, &m.At, &m.By, &m.Body); err != nil {
				rows.Close()
				return err
			}
			if m.By != "codex" {
				m.By = "claude"
			}
			ms = append(ms, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ms) == 0 {
			return nil
		}
		text, n := pairLog(ms)
		ms = ms[:n]
		open, err := s.st.points(ctx, `WHERE claude=$1 AND codex=$2 AND outcome IN ('open','later') ORDER BY id DESC LIMIT $3`, p.Claude, p.Codex, pairOpen)
		if err != nil {
			return err
		}
		var b strings.Builder
		for _, o := range open {
			fmt.Fprintf(&b, "%d. (%s, #%d) %s\n", o.ID, o.By, o.Msg, o.What)
		}
		if b.Len() == 0 {
			b.WriteString("(none)")
		}
		var v reading
		if err := askClaude(ctx, s.c().InferModel, strings.NewReplacer("@@OPEN", b.String(), "@@LOG", text).Replace(pairPrompt), 8*time.Minute, &v); err != nil {
			return err
		}
		fresh, settled, tests := v.sift(p, ms, open)
		tx, err := s.st.db.Begin(ctx)
		if err != nil {
			return err
		}
		keep := func(sql string, args ...any) {
			if err == nil {
				_, err = tx.Exec(ctx, sql, args...)
			}
		}
		for _, x := range fresh {
			keep(`INSERT INTO points (claude, codex, folder, by_agent, kind, what, outcome, checked, changed, effect, msg, reply, at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, x.Claude, x.Codex, x.Folder, x.By, x.Kind, x.What, x.Outcome, x.Checked, x.Changed, x.Effect, x.Msg, x.Reply, x.At)
		}
		for _, x := range settled {
			keep(`UPDATE points SET outcome=$2, checked=$3, changed=$4, effect=$5, reply=$6, note='' WHERE id=$1 AND outcome IN ('open','later')`, x.ID, x.Outcome, x.Checked, x.Changed, x.Effect, x.Reply)
		}
		for _, t := range tests {
			keep(`INSERT INTO point_tests (claude, codex, folder, who, passed, total, msg, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`,
				t.Claude, t.Codex, t.Folder, t.Who, t.Passed, t.Total, t.Msg, t.At)
		}
		for _, r := range v.refusals(ms) {
			keep(`INSERT INTO refusals (claude, codex, by_agent, what, msg, at) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, p.Claude, p.Codex, r.By, r.What, r.Msg, r.At)
		}
		keep(`INSERT INTO pair_reads (claude, codex, upto) VALUES ($1,$2,$3) ON CONFLICT (claude, codex) DO UPDATE SET upto=excluded.upto, at=now()`, p.Claude, p.Codex, ms[len(ms)-1].ID)
		if err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
}

// readPairs reads the given pairs, two at a time, and returns at once.
func (s *Server) readPairs(ctx context.Context, list []pair) {
	ctx = context.WithoutCancel(ctx)
	sem := make(chan struct{}, 2)
	for _, p := range list {
		if _, waiting := s.pairWait.LoadOrStore(p.key(), true); waiting {
			continue
		}
		go func(p pair) {
			sem <- struct{}{}
			defer func() { <-sem; s.pairWait.Delete(p.key()) }()
			if err := s.readPair(ctx, p); err != nil {
				log.Printf("reading %s and %s: %v", p.ClaudeAs, p.CodexAs, err)
				s.pairErr.Store(p.ClaudeAs + " and " + p.CodexAs + ": " + head(err.Error(), 200))
				s.pairNext.Store(time.Now().Add(30 * time.Minute).Unix()) // a usage limit or no network: not every minute
				return
			}
			s.pairErr.Store("")
		}(p)
	}
}

// pairsDue reads the pairs that have finished talking since they were last read.
func (s *Server) pairsDue(ctx context.Context) {
	cfg, now := s.c(), time.Now()
	if cfg.PairRead <= 0 || cfg.Judge != "claude" || now.Unix() < s.pairNext.Load() {
		return
	}
	s.pairNext.Store(now.Add(5 * cfg.Tick).Unix()) // the list is not worth asking for at every sweep
	list, err := s.st.Pairs(ctx)
	if err != nil {
		return
	}
	var due []pair
	for _, p := range list {
		if p.Unread > 0 && (p.ReadAt == nil || now.Sub(*p.ReadAt) > cfg.PairRead) &&
			(now.Sub(p.Last) > pairQuiet || p.Unread >= 40) { // some never stop
			due = append(due, p)
		}
	}
	s.readPairs(ctx, due)
}

// readPairsNow is the page's Read now button.
func (s *Server) readPairsNow(ctx context.Context) (string, error) {
	if s.c().Judge != "claude" {
		return "", fmt.Errorf("reading their messages needs AA_JUDGE=claude")
	}
	list, err := s.st.Pairs(ctx)
	if err != nil {
		return "", err
	}
	var due []pair
	for _, p := range list {
		if p.Unread > 0 {
			due = append(due, p)
		}
	}
	if len(due) == 0 {
		return "Every message is read already.", nil
	}
	s.pairErr.Store("")
	s.readPairs(ctx, due)
	return fmt.Sprintf("Reading what %d pair(s) wrote to each other.", len(due)), nil
}

// GET /api/pairs : the pairs, the points they raised about each other's work, and the hidden tests.
func (s *Server) handlePairs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func(err error) { http.Error(w, err.Error(), http.StatusServiceUnavailable) }
	list, err := s.st.Pairs(ctx)
	if err != nil {
		fail(err)
		return
	}
	points, err := s.st.points(ctx, `ORDER BY at DESC, id DESC LIMIT 5000`)
	if err != nil {
		fail(err)
		return
	}
	rows, err := s.st.db.Query(ctx, `SELECT claude, codex, folder, who, passed, total, msg, at FROM point_tests ORDER BY at`)
	if err != nil {
		fail(err)
		return
	}
	defer rows.Close()
	tests := []pointTest{}
	for rows.Next() {
		var t pointTest
		if err := rows.Scan(&t.Claude, &t.Codex, &t.Folder, &t.Who, &t.Passed, &t.Total, &t.Msg, &t.At); err != nil {
			fail(err)
			return
		}
		tests = append(tests, t)
	}
	fr, err := s.st.Friction(ctx)
	if err != nil {
		fail(err)
		return
	}
	busy := 0
	s.pairWait.Range(func(any, any) bool { busy++; return true })
	e, _ := s.pairErr.Load().(string)
	writeJSON(w, map[string]any{"pairs": list, "points": points, "tests": tests, "friction": fr, "busy": busy, "error": e, "every": shortDur(s.c().PairRead), "can": s.c().Judge == "claude"})
}

// GET /api/pairmsg?id=1&id=2 : the messages a point is from.
func (s *Server) handlePairMsg(w http.ResponseWriter, r *http.Request) {
	ids := []int64{}
	for _, v := range r.URL.Query()["id"] {
		if n := atoi(v); n > 0 && len(ids) < 10 {
			ids = append(ids, int64(n))
		}
	}
	rows, err := s.st.db.Query(r.Context(), `SELECT id, from_name, body, created_at FROM messages WHERE id = ANY($1) ORDER BY id`, ids)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var from, body string
		var at time.Time
		if err := rows.Scan(&id, &from, &body, &at); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		out = append(out, map[string]any{"id": id, "from": from, "body": body, "at": at})
	}
	writeJSON(w, out)
}

const pairPrompt = `Two AI coding agents work in the same folder: CLAUDE (Claude Code) and CODEX. They write to each other. From their messages, list every POINT one of them raised about the other's work, and what came of it, so that their user can see how much each improved the other's work and how often it was right.

A POINT is one concrete thing about the OTHER one's work that could make it better or shows it is wrong:
- "bug": a mistake in code, data or method
- "claim": a wrong or unsupported number, statement or conclusion
- "quality": a fault heard or seen in what was made (a clip, a page, a text)
- "idea": advice on what to do or try next
Not points: saying what one will do, sending or confirming files, thanks, asking for work, ratings and counts by themselves, reports on one's own work, a mistake one finds in one's OWN work.
Take together what is one point (the same fault in five clips is one point). Points in a long review count one by one, but only those worth acting on.

outcome, from what the OTHER one answered or did later. The one who raised it cannot settle it:
- "right": it checked it and found it true, or accepted it and acted on it
- "partly": true in part, or true but without the effect it was said to have
- "wrong": it checked it and it was not so, or trying it made nothing better, or the one who raised it took it back
- "open": no answer about it in the messages. Thanks in general is no answer.
checked: true only when the other one tested or measured it, not when it just agreed.
changed: what was changed in the work because of it, at most 15 words; "" when nothing was, or it is only planned.
effect: the measured difference it made, with the numbers as written, at most 12 words; "" when none is given. Never work out or guess a number.

Also list the hidden TESTS: when one says how the other did on things planted with a known right answer, such as a fault put in on purpose, a clean one among bad ones, or two that are the same ("you caught all 4 controls"), give how many it got right of how many. Only when both numbers are clear. Giving the same mark twice is not a test, nor is which version it liked better.

Also list the REFUSALS: a message in which one flatly turns down what the other proposed, did or concluded, and holds against it ("I disagree with releasing it", "I will not do it that way"). Not a refusal: naming a fault, a correction the other can just make, a result that came out badly, being asked to agree or disagree, declining because of a limit or a rule. They are rare; most readings have none.

POINTS STILL OPEN from earlier messages (settle them if these messages do):
@@OPEN

MESSAGES, oldest first:
"""
@@LOG
"""

Reply with ONLY one JSON object, no prose:
{"new":[{"by":"claude|codex","kind":"bug|claim|quality|idea","what":"<the point, plain words, at most 20>","outcome":"right|partly|wrong|open","checked":true|false,"changed":"","effect":"","msg":<number of the message that raised it>,"reply":<number of the message that settled it, or 0>}],
"settled":[{"id":<number of an open point>,"outcome":"right|partly|wrong","checked":true|false,"changed":"","effect":"","reply":<message number>}],
"tests":[{"who":"claude|codex","passed":<n>,"total":<n>,"msg":<message number>}],
"refused":[{"by":"claude|codex","what":"<what it turned down and why, at most 25 words>","msg":<message number>}]}
When you are not sure that something is a point, leave it out; when you are not sure how it ended, it is open.`

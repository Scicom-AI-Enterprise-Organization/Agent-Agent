package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
  id               text PRIMARY KEY,
  name             text NOT NULL,
  cwd              text NOT NULL DEFAULT '',
  transcript       text NOT NULL DEFAULT '',
  pid              int  NOT NULL DEFAULT 0,
  tmux_pane        text NOT NULL DEFAULT '',
  status           text NOT NULL DEFAULT 'idle',   -- busy | idle | waiting | restoring | ended | dead
  last_event       text NOT NULL DEFAULT '',
  last_seen        timestamptz NOT NULL DEFAULT now(),
  idle_since       timestamptz,
  tools_since_stop int  NOT NULL DEFAULT 0,
  empty_stops      int  NOT NULL DEFAULT 0,
  wakes            int  NOT NULL DEFAULT 0,
  last_wake        timestamptz,
  mode             text NOT NULL DEFAULT '',       -- permission mode, kept for restores
  host             text NOT NULL DEFAULT '',       -- vscode | terminal | iterm | tmux
  boot             bigint NOT NULL DEFAULT 0,      -- kern.boottime when last seen alive
  gone_since       timestamptz,                    -- process missing since (grace before 'dead')
  resume_tries     int  NOT NULL DEFAULT 0,        -- auto-resume attempts after a network error
  resume_at        timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS sessions_pid ON sessions(pid);

CREATE TABLE IF NOT EXISTS goals (
  id          bigserial PRIMARY KEY,
  session_id  text NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  text        text NOT NULL,
  status      text NOT NULL DEFAULT 'active',  -- active | paused | done | blocked | stalled | cancelled | replaced
  nudges      int  NOT NULL DEFAULT 0,
  max_nudges  int  NOT NULL,
  note        text NOT NULL DEFAULT '',
  recheck_at  timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS goals_one_active ON goals(session_id) WHERE status = 'active';

CREATE TABLE IF NOT EXISTS messages (
  id            bigserial PRIMARY KEY,
  from_session  text NOT NULL,             -- session id, or 'user'
  from_name     text NOT NULL,
  to_session    text NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  body          text NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  delivered_at  timestamptz
);
CREATE INDEX IF NOT EXISTS messages_unread ON messages(to_session) WHERE delivered_at IS NULL;

CREATE TABLE IF NOT EXISTS events (
  id          bigserial PRIMARY KEY,
  session_id  text,
  kind        text NOT NULL,
  detail      text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS events_session ON events(session_id, id);
`

// schema2: everything added after the first release. Columns are added in place so an
// existing database upgrades on the next start.
const schema2 = `
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS machine       text NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS limited_until timestamptz;   -- usage limit: leave alone until then
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS limited_by    text NOT NULL DEFAULT '';  -- too_many_requests: a 429; '' = a usage limit
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS judge_model   text NOT NULL DEFAULT '';  -- its own model for checks and wake-ups; '' = the default
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS agent         text NOT NULL DEFAULT 'claude'; -- claude | codex
ALTER TABLE goals    ADD COLUMN IF NOT EXISTS check_cmd text NOT NULL DEFAULT '';  -- exit 0 = the goal is done
ALTER TABLE goals    ADD COLUMN IF NOT EXISTS check_ok  boolean;
ALTER TABLE goals    ADD COLUMN IF NOT EXISTS check_out text NOT NULL DEFAULT '';
ALTER TABLE goals    ADD COLUMN IF NOT EXISTS check_at  timestamptz;
ALTER TABLE goals    ADD COLUMN IF NOT EXISTS stuck     int  NOT NULL DEFAULT 0;   -- stops in a row with no progress
ALTER TABLE goals    ADD COLUMN IF NOT EXISTS last_sig  text NOT NULL DEFAULT '';
ALTER TABLE goals    ADD COLUMN IF NOT EXISTS wake_msg  text NOT NULL DEFAULT '';   -- what to say at recheck_at

-- every supervisor that shares this database
CREATE TABLE IF NOT EXISTS machines (
  name     text PRIMARY KEY,
  os       text NOT NULL DEFAULT '',
  version  text NOT NULL DEFAULT '',
  seen_at  timestamptz NOT NULL DEFAULT now()
);

-- things only a session's own machine can do (type into its terminal, reopen it)
CREATE TABLE IF NOT EXISTS commands (
  id          bigserial PRIMARY KEY,
  machine     text NOT NULL,
  session_id  text NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  kind        text NOT NULL,           -- wake | resume
  text        text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  done_at     timestamptz,
  result      text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS commands_todo ON commands(machine) WHERE done_at IS NULL;

-- the shared board: facts any session may need
CREATE TABLE IF NOT EXISTS board (
  key         text PRIMARY KEY,
  value       text NOT NULL,
  by_name     text NOT NULL DEFAULT '',
  updated_at  timestamptz NOT NULL DEFAULT now()
);

-- claims on shared resources (a GPU, a port, a staging box)
CREATE TABLE IF NOT EXISTS locks (
  resource    text PRIMARY KEY,
  session_id  text NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  holder      text NOT NULL,
  note        text NOT NULL DEFAULT '',
  claimed_at  timestamptz NOT NULL DEFAULT now(),
  expires_at  timestamptz NOT NULL
);

-- one row per live session per minute: what the metrics page is drawn from
CREATE TABLE IF NOT EXISTS samples (
  at          timestamptz NOT NULL,
  session_id  text NOT NULL,
  machine     text NOT NULL DEFAULT '',
  status      text NOT NULL,
  has_goal    boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS samples_at ON samples(at);
CREATE INDEX IF NOT EXISTS samples_session ON samples(session_id, at);

-- things worth telling the human; the supervisor that has Telegram delivers them
CREATE TABLE IF NOT EXISTS notifications (
  id             bigserial PRIMARY KEY,
  session_id     text,
  kind           text NOT NULL,        -- blocked | stalled | done | permission | limited | dead | digest
  title          text NOT NULL,
  body           text NOT NULL DEFAULT '',
  created_at     timestamptz NOT NULL DEFAULT now(),
  tg_sent_at     timestamptz,
  tg_message_id  bigint
);
CREATE INDEX IF NOT EXISTS notifications_todo ON notifications(id) WHERE tg_sent_at IS NULL;

CREATE TABLE IF NOT EXISTS digests (
  day         date PRIMARY KEY,
  created_at  timestamptz NOT NULL DEFAULT now(),
  body        jsonb,
  text        text NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS kv (key text PRIMARY KEY, value text NOT NULL);
-- every agent has a short number (#17) to address it by, kept across /clear in the same terminal;
-- named is false while its name only says which folder it started in; aliases are its old names
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS num     int;
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS named   boolean NOT NULL DEFAULT false;
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS aliases text[]  NOT NULL DEFAULT '{}';
CREATE SEQUENCE IF NOT EXISTS sessions_num_seq;
DO $$ DECLARE r record; BEGIN
  IF EXISTS (SELECT 1 FROM sessions WHERE num IS NULL) THEN
    -- the live ones first, so the agents running now get the small numbers
    FOR r IN SELECT id FROM sessions WHERE num IS NULL ORDER BY (status IN ('ended','dead')), created_at, id LOOP
      UPDATE sessions SET num = nextval('sessions_num_seq') WHERE id = r.id AND num IS NULL;
    END LOOP;
    UPDATE sessions SET named = true WHERE id IN (SELECT session_id FROM events WHERE kind = 'renamed');
  END IF;
END $$;
ALTER TABLE sessions ALTER COLUMN num SET DEFAULT nextval('sessions_num_seq');
CREATE UNIQUE INDEX IF NOT EXISTS sessions_num ON sessions(num);
-- a note from one session to everybody: read when the session is at work anyway, never a reason to wake it
ALTER TABLE messages ADD COLUMN IF NOT EXISTS fyi boolean NOT NULL DEFAULT false;
-- a message from Telegram: 1 its answer goes back there, 2 answered (a background job that ends
-- makes it 1 again), 3 the human went on at the computer
ALTER TABLE messages ADD COLUMN IF NOT EXISTS tg smallint NOT NULL DEFAULT 0;
-- which session a message in the Telegram chat is about, or the text that waits for a "who is that for?"
CREATE TABLE IF NOT EXISTS tg_links (
  message_id  bigint PRIMARY KEY,
  session_id  text NOT NULL DEFAULT '',
  text        text NOT NULL DEFAULT '',
  done        boolean NOT NULL DEFAULT false,
  at          timestamptz NOT NULL DEFAULT now()
);
-- the new session that was offered for it: {"agent","folder","name"}
ALTER TABLE tg_links ADD COLUMN IF NOT EXISTS start text NOT NULL DEFAULT '';
-- and the very message it became (sent), and your own message in the chat (src): for taking it back
ALTER TABLE tg_links ADD COLUMN IF NOT EXISTS sent bigint NOT NULL DEFAULT 0;
ALTER TABLE tg_links ADD COLUMN IF NOT EXISTS src bigint NOT NULL DEFAULT 0;
-- the conversation in Telegram: what you wrote, and what was answered or done ('me').
-- state: 1 waits to be read, 2 is being carried out, 0 done
CREATE TABLE IF NOT EXISTS tg_chat (
  id          bigserial PRIMARY KEY,
  at          timestamptz NOT NULL DEFAULT now(),
  chat        text NOT NULL DEFAULT '',
  who         text NOT NULL,
  session_id  text NOT NULL DEFAULT '',
  text        text NOT NULL,
  msg         bigint NOT NULL DEFAULT 0,
  asked       bigint NOT NULL DEFAULT 0,
  quote       text NOT NULL DEFAULT '',
  state       smallint NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS tg_chat_at ON tg_chat(at);
-- a claim can be shared, and several sessions can then hold one resource
ALTER TABLE locks ADD COLUMN IF NOT EXISTS shared boolean NOT NULL DEFAULT false;
DO $$ BEGIN
  IF (SELECT array_length(conkey, 1) FROM pg_constraint WHERE conname='locks_pkey') = 1 THEN
    ALTER TABLE locks DROP CONSTRAINT locks_pkey;
    ALTER TABLE locks ADD PRIMARY KEY (resource, session_id);
  END IF;
END $$;
-- sessions waiting in line for a resource another one holds
CREATE TABLE IF NOT EXISTS lock_requests (
  id          bigserial PRIMARY KEY,
  resource    text NOT NULL,
  session_id  text NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  minutes     int  NOT NULL DEFAULT 60,
  note        text NOT NULL DEFAULT '',
  shared      boolean NOT NULL DEFAULT false,
  created_at  timestamptz NOT NULL DEFAULT now()
);
-- how much of it a session uses (4 MB/s up, 3 requests/s), and the limit over all sessions
ALTER TABLE locks ADD COLUMN IF NOT EXISTS rate text NOT NULL DEFAULT '';
ALTER TABLE lock_requests ADD COLUMN IF NOT EXISTS rate text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS limits (
  resource    text NOT NULL,
  unit        text NOT NULL,
  what        text NOT NULL DEFAULT '',
  amount      double precision NOT NULL,
  note        text NOT NULL DEFAULT '',
  by_name     text NOT NULL DEFAULT '',
  updated_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (resource, unit, what)
);
-- what the user wants of every session, and which version of it each session has read
CREATE TABLE IF NOT EXISTS rules (
  id          bigserial PRIMARY KEY,
  text        text NOT NULL,
  by_name     text NOT NULL DEFAULT '',
  updated_at  timestamptz NOT NULL DEFAULT now()
);
-- '' is every agent; claude or codex, only those ever get it
ALTER TABLE rules ADD COLUMN IF NOT EXISTS agent text NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS rules text NOT NULL DEFAULT '';
-- whether it followed them, and how far its work has been read for that
CREATE TABLE IF NOT EXISTS rule_checks (
  session_id  text NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  rule_id     bigint NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
  verdict     text NOT NULL,
  why         text NOT NULL DEFAULT '',
  at          timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (session_id, rule_id)
);
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS rules_checked timestamptz;
-- the user made it the lead of its folder (team.go)
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS lead boolean NOT NULL DEFAULT false;
-- a button under it on Telegram: its text, a line break, what a tap sends back
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS button text NOT NULL DEFAULT '';
-- the kanban on the board: pieces of work, which column they are in and who is on them
CREATE TABLE IF NOT EXISTS tasks (
  id          bigserial PRIMARY KEY,
  title       text NOT NULL,
  note        text NOT NULL DEFAULT '',
  status      text NOT NULL DEFAULT 'todo',   -- todo | doing | blocked | done
  session_id  text REFERENCES sessions(id) ON DELETE SET NULL,  -- who is on it
  folder      text NOT NULL DEFAULT '',
  by_name     text NOT NULL DEFAULT '',
  by_session  text REFERENCES sessions(id) ON DELETE SET NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  done_at     timestamptz
);
CREATE INDEX IF NOT EXISTS tasks_session ON tasks(session_id) WHERE status <> 'done';
-- phones and other devices allowed to open a machine's dashboard; only a hash of the key is kept
CREATE TABLE IF NOT EXISTS devices (
  id          bigserial PRIMARY KEY,
  machine     text NOT NULL,
  name        text NOT NULL DEFAULT '',
  token_hash  text NOT NULL UNIQUE,
  created_at  timestamptz NOT NULL DEFAULT now(),
  last_seen   timestamptz NOT NULL DEFAULT now()
);
-- how full the account in use was, every few minutes: the Metrics page draws how fast the limits fill
CREATE TABLE IF NOT EXISTS usage_samples (
  at       timestamptz NOT NULL,
  machine  text NOT NULL DEFAULT '',
  agent    text NOT NULL,           -- claude | codex
  account  text NOT NULL DEFAULT '',
  win      text NOT NULL,           -- 5 h | 7 days
  pct      real NOT NULL
);
CREATE INDEX IF NOT EXISTS usage_samples_at ON usage_samples(at);
-- Cumulative readings. A quiet session writes nothing until its next turn.
CREATE TABLE IF NOT EXISTS token_samples (
  at          timestamptz NOT NULL,
  session_id  text NOT NULL,
  machine     text NOT NULL,
  agent       text NOT NULL,
  model       text NOT NULL,
  input       bigint NOT NULL,
  cached      bigint NOT NULL,
  cache_write bigint NOT NULL,
  output      bigint NOT NULL,
  ctx         bigint NOT NULL,
  ctx_max     bigint NOT NULL,
  PRIMARY KEY (session_id, at)
);
CREATE INDEX IF NOT EXISTS token_samples_at ON token_samples(at);
-- Reading a rollout again after a restart must not repeat its compactions.
CREATE UNIQUE INDEX IF NOT EXISTS events_codex_compacted ON events(session_id, created_at)
  WHERE kind='compacted' AND detail='codex';

CREATE TABLE IF NOT EXISTS gpu_samples (
  at        timestamptz NOT NULL,
  box       text NOT NULL,
  gpu       int NOT NULL,
  util      int NOT NULL,
  mem_used  int NOT NULL,
  mem_total int NOT NULL,
  holder    text NOT NULL,
  PRIMARY KEY (at, box, gpu)
);

-- Keep the moves even when the card goes away.
CREATE TABLE IF NOT EXISTS task_moves (
  id          bigserial PRIMARY KEY,
  task_id     bigint NOT NULL,
  at          timestamptz NOT NULL DEFAULT now(),
  from_status text NOT NULL,
  to_status   text NOT NULL,
  by_name     text NOT NULL,
  title       text NOT NULL,
  folder      text NOT NULL
);
CREATE INDEX IF NOT EXISTS task_moves_task ON task_moves(task_id, at, id);
-- For finished cards only the start and finish are known. Assume they began in To do.
WITH missing AS (
  SELECT * FROM tasks t WHERE NOT EXISTS (SELECT 1 FROM task_moves m WHERE m.task_id=t.id)
)
INSERT INTO task_moves (task_id, at, from_status, to_status, by_name, title, folder)
  SELECT id, created_at, '', CASE WHEN status='done' AND done_at IS NOT NULL THEN 'todo' ELSE status END,
    by_name, title, folder FROM missing
  UNION ALL
  SELECT id, done_at, 'todo', 'done', by_name, title, folder FROM missing WHERE status='done' AND done_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS rule_verdicts (
  at         timestamptz NOT NULL,
  rule_id    bigint NOT NULL,
  session_id text NOT NULL,
  agent      text NOT NULL,
  verdict    text NOT NULL
);
CREATE INDEX IF NOT EXISTS rule_verdicts_latest ON rule_verdicts(rule_id, session_id, at DESC);
CREATE INDEX IF NOT EXISTS rule_verdicts_at ON rule_verdicts(at);
`

type Store struct {
	db      *pgxpool.Pool
	Machine string // this supervisor's name; it only acts on sessions of its own machine
}

type Session struct {
	ID, Name, Cwd, Transcript string
	PID                       int
	Pane, Status, LastEvent   string
	LastSeen                  time.Time
	IdleSince                 *time.Time
	ToolsSinceStop            int
	EmptyStops                int
	Wakes                     int
	LastWake                  *time.Time
	Mode, Host                string
	Boot                      int64
	GoneSince                 *time.Time
	ResumeTries               int
	ResumeAt                  *time.Time
	CreatedAt                 time.Time
	Machine                   string
	LimitedUntil              *time.Time
	LimitedBy                 string   // tooManyErr: a 429 that passes in a minute; "" = a usage limit
	JudgeModel                string   // its own model for checks and wake-ups; empty = Config.JudgeModel
	Agent                     string   // claude (Claude Code) or codex (Codex CLI)
	Num                       int      // its short number: #17
	Named                     bool     // false while the name only says which folder it started in
	Aliases                   []string // names it had before, still reachable by them
	Lead                      bool     // the user made it the lead of its folder
}

// Tag is how an agent is shown and addressed: "#17 search-index".
func (s *Session) Tag() string {
	if s.Num > 0 {
		return fmt.Sprintf("#%d %s", s.Num, s.Name)
	}
	return s.Name
}

type Goal struct {
	ID                int64
	SessionID, Text   string
	Status            string
	Nudges, MaxNudges int
	Note              string
	RecheckAt         *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
	CheckCmd          string
	CheckOK           *bool
	CheckOut          string
	CheckAt           *time.Time
	Stuck             int
	LastSig           string
	WakeMsg           string // what the session is told when RecheckAt comes; empty = the fixed line
}

type Message struct {
	ID        int64
	FromNum   int
	FromAgent string // claude | codex; "" when no session sent it
	FromName  string
	Body      string
	CreatedAt time.Time
	FYI       bool       // sent to everybody by a session
	Phone     bool       // the human wrote it in Telegram
	WaitUntil *time.Time // a question: its sender holds its turn open for the answer until then (direct.go)
}

const sessionCols = `id, name, cwd, transcript, pid, tmux_pane, status, last_event, last_seen,
  idle_since, tools_since_stop, empty_stops, wakes, last_wake, mode, host, boot, gone_since,
  resume_tries, resume_at, created_at, machine, limited_until, limited_by, judge_model, agent, coalesce(num, 0), named, aliases, lead`

func scanSession(r pgx.Row) (*Session, error) {
	var s Session
	err := r.Scan(&s.ID, &s.Name, &s.Cwd, &s.Transcript, &s.PID, &s.Pane, &s.Status, &s.LastEvent,
		&s.LastSeen, &s.IdleSince, &s.ToolsSinceStop, &s.EmptyStops, &s.Wakes, &s.LastWake,
		&s.Mode, &s.Host, &s.Boot, &s.GoneSince, &s.ResumeTries, &s.ResumeAt, &s.CreatedAt,
		&s.Machine, &s.LimitedUntil, &s.LimitedBy, &s.JudgeModel, &s.Agent, &s.Num, &s.Named, &s.Aliases, &s.Lead)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

const goalCols = `id, session_id, text, status, nudges, max_nudges, note, recheck_at, created_at, updated_at,
  check_cmd, check_ok, check_out, check_at, stuck, last_sig, wake_msg`

func scanGoal(r pgx.Row) (*Goal, error) {
	var g Goal
	err := r.Scan(&g.ID, &g.SessionID, &g.Text, &g.Status, &g.Nudges, &g.MaxNudges, &g.Note,
		&g.RecheckAt, &g.CreatedAt, &g.UpdatedAt,
		&g.CheckCmd, &g.CheckOK, &g.CheckOut, &g.CheckAt, &g.Stuck, &g.LastSig, &g.WakeMsg)
	if err != nil {
		return nil, err
	}
	return &g, nil
}

func openStore(ctx context.Context, dsn, machine string) (*Store, error) {
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(ctx); err != nil {
		db.Close()
		return nil, err
	}
	for _, q := range []string{schema, schema2, pairSchema, directSchema} {
		if _, err := db.Exec(ctx, q); err != nil {
			db.Close()
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}
	// sessions from before machines were recorded belong to whoever upgrades first
	_, _ = db.Exec(ctx, `UPDATE sessions SET machine=$1 WHERE machine=''`, machine)
	return &Store{db: db, Machine: machine}, nil
}

func (st *Store) Close() { st.db.Close() }

// ---- sessions ----

func (st *Store) Session(ctx context.Context, id string) (*Session, error) {
	s, err := scanSession(st.db.QueryRow(ctx, `SELECT `+sessionCols+` FROM sessions WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return s, err
}

// SessionByPID returns the newest non-ended session run by that claude process
// (after /clear the same process gets a new session id; the newest one wins).
func (st *Store) SessionByPID(ctx context.Context, pid int) (*Session, error) {
	s, err := scanSession(st.db.QueryRow(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE pid=$1 AND machine=$2 AND status NOT IN ('ended','dead') ORDER BY last_seen DESC LIMIT 1`, pid, st.Machine))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return s, err
}

func (st *Store) Sessions(ctx context.Context, all bool) ([]*Session, error) {
	q := `SELECT ` + sessionCols + ` FROM sessions`
	if !all {
		q += ` WHERE status NOT IN ('ended','dead')`
	}
	q += ` ORDER BY last_seen DESC`
	if all {
		q += ` LIMIT 200`
	}
	rows, err := st.db.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// uniqueName picks a name for a new session: the folder name, suffixed if a live session has it.
func (st *Store) uniqueName(ctx context.Context, cwd string) string {
	base := strings.ToLower(filepath.Base(cwd))
	if base == "" || base == "." || base == "/" {
		base = "session"
	}
	taken := map[string]bool{}
	rows, err := st.db.Query(ctx, `SELECT name FROM sessions WHERE status NOT IN ('ended','dead')
		AND (name=$1::text OR name LIKE $1::text || '-%')`, base)
	if err == nil {
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				taken[n] = true
			}
		}
		rows.Close()
	}
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s-%d", base, i); !taken[n] {
			return n
		}
	}
}

type touch struct {
	ID, Cwd, Transcript, Pane, Event string
	Mode, Host                       string
	Agent                            string // claude (default) or codex
	Source                           string // SessionStart's source: startup, resume, clear, compact
	PID                              int
	Boot                             int64
}

// nameDir: the folder a new session is named after. Codex sessions get "-codex", so one next
// to a Claude Code session in the same folder reads "search-codex", not "search-2".
func nameDir(t touch) string {
	if t.Agent == "codex" {
		return strings.TrimRight(t.Cwd, "/") + "-codex"
	}
	return t.Cwd
}

// Touch creates or refreshes a session from a hook call. New sessions get a unique name;
// a session coming back (resume) keeps its name unless a live session took it meanwhile.
func (st *Store) Touch(ctx context.Context, t touch) (*Session, bool, error) {
	old, err := st.Session(ctx, t.ID)
	if err != nil {
		return nil, false, err
	}
	if old == nil {
		prev := st.sameTerminal(ctx, t)
		name := st.uniqueName(ctx, nameDir(t))
		if prev != nil {
			name = prev.Name
		}
		s, err := scanSession(st.db.QueryRow(ctx, `INSERT INTO sessions
			(id, name, cwd, transcript, pid, tmux_pane, last_event, status, idle_since, mode, host, boot, machine, agent)
			VALUES ($1,$2,$3,$4,$5,$6,$7,'idle',now(),$8,$9,$10,$11,COALESCE(NULLIF($12::text,''),'claude'))
			ON CONFLICT (id) DO UPDATE SET last_seen=now()
			RETURNING `+sessionCols, t.ID, name, t.Cwd, t.Transcript, t.PID, t.Pane, t.Event, t.Mode, t.Host, t.Boot, st.Machine, t.Agent))
		if err == nil && prev != nil {
			s = st.inherit(ctx, s, prev)
		}
		return s, false, err
	}
	revived := old.Status == "ended" || old.Status == "dead"
	name := old.Name
	if revived {
		var clash bool
		_ = st.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE name=$1 AND id<>$2
			AND status NOT IN ('ended','dead'))`, name, t.ID).Scan(&clash)
		if clash {
			name = st.uniqueName(ctx, nameDir(t))
		}
	}
	s, err := scanSession(st.db.QueryRow(ctx, `UPDATE sessions SET
		name=$2,
		cwd=COALESCE(NULLIF($3::text,''), cwd),
		transcript=COALESCE(NULLIF($4::text,''), transcript),
		pid=CASE WHEN $5::int > 0 THEN $5::int ELSE pid END,
		tmux_pane=$6,
		last_event=$7,
		last_seen=now(),
		mode=COALESCE(NULLIF($8::text,''), mode),
		host=COALESCE(NULLIF($9::text,''), host),
		boot=CASE WHEN $10::bigint > 0 THEN $10::bigint ELSE boot END,
		gone_since=NULL,
		machine=$11,
		agent=COALESCE(NULLIF($12::text,''), agent),
		status=CASE WHEN status IN ('ended','dead','restoring') THEN 'idle' ELSE status END
		WHERE id=$1 RETURNING `+sessionCols, t.ID, name, t.Cwd, t.Transcript, t.PID, t.Pane, t.Event, t.Mode, t.Host, t.Boot, st.Machine, t.Agent))
	return s, revived, err
}

// sameTerminal: the conversation this one replaces in the same terminal (/clear starts a new
// session in the same claude process), so the agent keeps its name and number.
func (st *Store) sameTerminal(ctx context.Context, t touch) *Session {
	if t.PID <= 0 || t.Source != "clear" {
		return nil
	}
	s, err := scanSession(st.db.QueryRow(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE machine=$1 AND pid=$2 AND id<>$3 AND status IN ('ended','dead') AND agent=COALESCE(NULLIF($4::text,''),'claude')
		AND last_seen > now() - interval '10 minutes'
		AND NOT EXISTS (SELECT 1 FROM sessions o WHERE o.name=sessions.name AND o.status NOT IN ('ended','dead') AND o.id<>$3)
		ORDER BY last_seen DESC LIMIT 1`, st.Machine, t.PID, t.ID, t.Agent))
	if err != nil {
		return nil
	}
	return s
}

// inherit moves an agent's number, naming and old names from the conversation it left to the new one.
func (st *Store) inherit(ctx context.Context, s, prev *Session) *Session {
	tx, err := st.db.Begin(ctx)
	if err != nil {
		return s
	}
	defer tx.Rollback(ctx)
	// swap the numbers: the new conversation is the agent, the old one keeps a number of its own
	if _, err := tx.Exec(ctx, `UPDATE sessions SET num=-num WHERE id=$1`, prev.ID); err != nil {
		return s
	}
	if _, err := tx.Exec(ctx, `UPDATE sessions SET num=$2, named=$3, aliases=$4, lead=$5 WHERE id=$1`, s.ID, prev.Num, prev.Named, prev.Aliases, prev.Lead); err != nil {
		return s
	}
	if _, err := tx.Exec(ctx, `UPDATE sessions SET num=$2, lead=false WHERE id=$1`, prev.ID, s.Num); err != nil {
		return s
	}
	// its cards too, and the news about the ones it gave out
	if _, err := tx.Exec(ctx, `UPDATE tasks SET session_id=CASE WHEN session_id=$2 THEN $1 ELSE session_id END,
		by_session=CASE WHEN by_session=$2 THEN $1 ELSE by_session END WHERE status <> 'done' AND $2 IN (session_id, by_session)`, s.ID, prev.ID); err != nil {
		return s
	}
	if tx.Commit(ctx) != nil {
		return s
	}
	s.Num, s.Named, s.Aliases, s.Lead = prev.Num, prev.Named, prev.Aliases, prev.Lead
	st.Event(ctx, s.ID, "renamed", fmt.Sprintf("carries on as #%d %s after a new conversation in the same terminal", s.Num, s.Name))
	return s
}

func (st *Store) SetStatus(ctx context.Context, id, status string) error {
	_, err := st.db.Exec(ctx, `UPDATE sessions SET status=$2::text,
		idle_since = CASE WHEN $2::text='idle' THEN COALESCE(CASE WHEN status='idle' THEN idle_since END, now()) ELSE NULL END
		WHERE id=$1`, id, status)
	return err
}

func (st *Store) Rename(ctx context.Context, id, name string) error {
	var clash bool
	if err := st.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE name=$1 AND id<>$2
		AND status NOT IN ('ended','dead'))`, name, id).Scan(&clash); err != nil {
		return err
	}
	if clash {
		return fmt.Errorf("name %q is taken by another live session", name)
	}
	_, err := st.db.Exec(ctx, `UPDATE sessions SET named=true,
		aliases = CASE WHEN name=$2 OR name = ANY(aliases) THEN array_remove(aliases, $2) ELSE (array_remove(aliases, $2) || name)[greatest(1, cardinality(aliases)-3):] END,
		name=$2 WHERE id=$1`, id, name)
	return err
}

func (st *Store) Exec(ctx context.Context, q string, args ...any) error {
	_, err := st.db.Exec(ctx, q, args...)
	return err
}

// Resolve finds sessions by name (live first), then by id prefix. "all"/"*" = every live session.
func (st *Store) Resolve(ctx context.Context, spec string) ([]*Session, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, errors.New("no session given")
	}
	live, err := st.Sessions(ctx, false)
	if err != nil {
		return nil, err
	}
	if spec == "all" || spec == "*" {
		return live, nil
	}
	for _, s := range live {
		if s.Name == spec || s.ID == spec {
			return []*Session{s}, nil
		}
	}
	if m := numRe.FindStringSubmatch(spec); m != nil { // #17, or 17
		if s, err := scanSession(st.db.QueryRow(ctx, `SELECT `+sessionCols+` FROM sessions WHERE num=$1`, m[1])); err == nil {
			return []*Session{s}, nil
		}
		if strings.HasPrefix(spec, "#") {
			return nil, fmt.Errorf("no agent is #%s", m[1])
		}
	}
	for _, s := range live { // a name it had before
		for _, a := range s.Aliases {
			if a == spec {
				return []*Session{s}, nil
			}
		}
	}
	rows, err := st.db.Query(ctx, `SELECT `+sessionCols+` FROM sessions WHERE name=$1::text OR id LIKE $1::text || '%'
		ORDER BY (status NOT IN ('ended','dead')) DESC, last_seen DESC`, spec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no session matches %q", spec)
	}
	if len(out) > 1 && out[0].Name != spec && len(spec) < 36 {
		return nil, fmt.Errorf("%q matches %d sessions; use a longer id prefix", spec, len(out))
	}
	return out[:1], nil
}

var numRe = regexp.MustCompile(`^#?(\d{1,6})$`)

// SessionsMine: the live sessions this supervisor is responsible for.
func (st *Store) SessionsMine(ctx context.Context) ([]*Session, error) {
	rows, err := st.db.Query(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE machine=$1 AND status NOT IN ('ended','dead') ORDER BY last_seen DESC`, st.Machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ClosedCodex: Codex sessions of the last month whose terminal closed or is not known, latest first.
func (st *Store) ClosedCodex(ctx context.Context) ([]*Session, error) {
	rows, err := st.db.Query(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE machine=$1 AND agent='codex' AND pid=0 AND status <> 'ended' AND last_event='SessionEnd'
		AND last_seen > now() - interval '30 days' ORDER BY last_seen DESC`, st.Machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Notify records something worth telling the human. The supervisor that has Telegram
// configured delivers it, whichever machine it happened on.
func (st *Store) Notify(ctx context.Context, sessionID, kind, title, body string) {
	st.NotifyButton(ctx, sessionID, kind, title, body, "")
}

func (st *Store) NotifyButton(ctx context.Context, sessionID, kind, title, body, button string) {
	var sid any
	if sessionID != "" {
		sid = sessionID
	}
	_, _ = st.db.Exec(ctx, `INSERT INTO notifications (session_id, kind, title, body, button) VALUES ($1,$2,$3,$4,$5)`,
		sid, kind, title, body, button)
}

func (st *Store) KV(ctx context.Context, key string) string {
	var v string
	_ = st.db.QueryRow(ctx, `SELECT value FROM kv WHERE key=$1`, key).Scan(&v)
	return v
}

func (st *Store) SetKV(ctx context.Context, key, value string) {
	_, _ = st.db.Exec(ctx, `INSERT INTO kv (key, value) VALUES ($1,$2)
		ON CONFLICT (key) DO UPDATE SET value=excluded.value`, key, value)
}

// ---- goals ----

func (st *Store) ActiveGoal(ctx context.Context, sessionID string) (*Goal, error) {
	g, err := scanGoal(st.db.QueryRow(ctx, `SELECT `+goalCols+` FROM goals
		WHERE session_id=$1 AND status='active'`, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return g, err
}

func (st *Store) LastGoal(ctx context.Context, sessionID string) (*Goal, error) {
	g, err := scanGoal(st.db.QueryRow(ctx, `SELECT `+goalCols+` FROM goals
		WHERE session_id=$1 ORDER BY id DESC LIMIT 1`, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return g, err
}

func (st *Store) SetGoal(ctx context.Context, sessionID, text, check string, maxNudges int) (*Goal, error) {
	tx, err := st.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE goals SET status='replaced', updated_at=now()
		WHERE session_id=$1 AND status IN ('active','paused')`, sessionID); err != nil {
		return nil, err
	}
	g, err := scanGoal(tx.QueryRow(ctx, `INSERT INTO goals (session_id, text, max_nudges, check_cmd)
		VALUES ($1,$2,$3,$4) RETURNING `+goalCols, sessionID, text, maxNudges, check))
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE sessions SET empty_stops=0, wakes=0 WHERE id=$1`, sessionID); err != nil {
		return nil, err
	}
	return g, tx.Commit(ctx)
}

// FinishGoal moves the active goal to a final status (done, blocked, stalled, cancelled).
// A goal the human put on hold can still be marked done or dropped.
func (st *Store) FinishGoal(ctx context.Context, sessionID, status, note string) (*Goal, error) {
	g, err := scanGoal(st.db.QueryRow(ctx, `UPDATE goals SET status=$2::text,
		note = CASE WHEN $3::text='' THEN note ELSE btrim(note || E'\n' || $3::text, E' \n') END, updated_at=now()
		WHERE session_id=$1 AND (status='active' OR (status='paused' AND $2::text IN ('done','cancelled')))
		RETURNING `+goalCols, sessionID, status, note))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return g, err
}

// ReopenGoal re-activates the latest blocked/stalled goal (e.g. after the human replies).
// A paused goal is not touched: only ResumeGoal brings that one back.
func (st *Store) ReopenGoal(ctx context.Context, sessionID string) (*Goal, error) {
	return st.reactivate(ctx, sessionID, []string{"blocked", "stalled"})
}

// PauseGoal puts the session's goal on hold. Nothing checks it, pushes the session or wakes
// it for the goal, and no prompt or finished job re-opens it, until ResumeGoal.
func (st *Store) PauseGoal(ctx context.Context, sessionID string) (*Goal, error) {
	g, err := scanGoal(st.db.QueryRow(ctx, `UPDATE goals SET status='paused', recheck_at=NULL, wake_msg='', updated_at=now()
		WHERE id = (SELECT id FROM goals WHERE session_id=$1 ORDER BY id DESC LIMIT 1)
		AND status IN ('active','blocked','stalled') RETURNING `+goalCols, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return g, err
}

// PausedGoal is the goal on hold, if the session's latest goal is.
func (st *Store) PausedGoal(ctx context.Context, sessionID string) (*Goal, error) {
	g, err := st.LastGoal(ctx, sessionID)
	if err != nil || g == nil || g.Status != "paused" {
		return nil, err
	}
	return g, nil
}

// ResumeGoal takes a paused goal off hold.
func (st *Store) ResumeGoal(ctx context.Context, sessionID string) (*Goal, error) {
	return st.reactivate(ctx, sessionID, []string{"paused"})
}

func (st *Store) reactivate(ctx context.Context, sessionID string, from []string) (*Goal, error) {
	g, err := scanGoal(st.db.QueryRow(ctx, `UPDATE goals SET status='active', nudges=0, stuck=0, recheck_at=NULL, wake_msg='',
		updated_at=now() WHERE id = (SELECT id FROM goals WHERE session_id=$1 ORDER BY id DESC LIMIT 1)
		AND status = ANY($2)
		AND NOT EXISTS (SELECT 1 FROM goals WHERE session_id=$1 AND status='active')
		RETURNING `+goalCols, sessionID, from))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err == nil { // a fresh start: the counts that stalled it do not carry over
		_ = st.Exec(ctx, `UPDATE sessions SET wakes=0, empty_stops=0 WHERE id=$1`, sessionID)
	}
	return g, err
}

func (st *Store) AddNote(ctx context.Context, goalID int64, note string) error {
	return st.Exec(ctx, `UPDATE goals SET note=btrim(note || E'\n' || $2, E' \n'), updated_at=now() WHERE id=$1`,
		goalID, note)
}

// ---- messages ----

func (st *Store) Send(ctx context.Context, fromID, fromName string, to []*Session, body string) error {
	return st.send(ctx, fromID, fromName, to, body, false)
}

func (st *Store) send(ctx context.Context, fromID, fromName string, to []*Session, body string, fyi bool) error {
	for _, s := range to {
		if err := st.Exec(ctx, `INSERT INTO messages (from_session, from_name, to_session, body, fyi)
			VALUES ($1,$2,$3,$4,$5)`, fromID, fromName, s.ID, body, fyi); err != nil {
			return err
		}
	}
	return nil
}

// TakeUnread returns unread messages and marks them delivered.
func (st *Store) TakeUnread(ctx context.Context, sessionID string) ([]Message, error) {
	// not the answer to a question this session still holds a turn open for: its ask hands that over
	rows, err := st.db.Query(ctx, `UPDATE messages m SET delivered_at=now()
		WHERE to_session=$1 AND delivered_at IS NULL
		AND NOT (answers > 0 AND EXISTS (SELECT 1 FROM messages q WHERE q.id=m.answers AND q.wait_until > now()))
		RETURNING id, coalesce((SELECT num FROM sessions WHERE id=from_session), 0), coalesce((SELECT agent FROM sessions WHERE id=from_session), ''), from_name, body, created_at, fyi, tg>0,
			CASE WHEN asked THEN wait_until END`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.FromNum, &m.FromAgent, &m.FromName, &m.Body, &m.CreatedAt, &m.FYI, &m.Phone, &m.WaitUntil); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	// RETURNING order is not guaranteed
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].ID < out[j-1].ID; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out, rows.Err()
}

func (st *Store) UnreadCount(ctx context.Context, sessionID string) int {
	var n int
	_ = st.db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE to_session=$1 AND delivered_at IS NULL`,
		sessionID).Scan(&n)
	return n
}

// ForMe counts the unread messages that were sent to this session itself: the ones worth waking it for.
func (st *Store) ForMe(ctx context.Context, sessionID string) int {
	var n int
	_ = st.db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE to_session=$1 AND delivered_at IS NULL AND NOT fyi`,
		sessionID).Scan(&n)
	return n
}

// IdleWithMail: the sessions here that sit at their prompt with unread messages.
func (st *Store) IdleWithMail(ctx context.Context) ([]*Session, error) {
	rows, err := st.db.Query(ctx, `SELECT `+sessionCols+` FROM sessions WHERE machine=$1 AND status='idle' AND pid>0
		AND EXISTS (SELECT 1 FROM messages m WHERE m.to_session=sessions.id AND m.delivered_at IS NULL AND NOT m.fyi)`, st.Machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MailWakes: how often a session was woken for its messages since it stopped, or since the user
// last wrote to it, without stirring.
func (st *Store) MailWakes(ctx context.Context, id string) int {
	var n int
	_ = st.db.QueryRow(ctx, `SELECT count(*) FROM events e JOIN sessions s ON s.id=e.session_id
		WHERE e.session_id=$1 AND e.kind='wake' AND e.detail='messages' AND e.created_at > GREATEST(s.idle_since,
			(SELECT max(created_at) FROM messages WHERE to_session=$1 AND delivered_at IS NULL AND from_session='user'))`, id).Scan(&n)
	return n
}

// FromUser: is there an unread message the user sent to this session themselves?
func (st *Store) FromUser(ctx context.Context, sessionID string) bool {
	var ok bool
	_ = st.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE to_session=$1 AND delivered_at IS NULL AND from_session='user')`,
		sessionID).Scan(&ok)
	return ok
}

// ---- events ----

func (st *Store) Event(ctx context.Context, sessionID, kind, detail string) {
	var sid any
	if sessionID != "" {
		sid = sessionID
	}
	_, _ = st.db.Exec(ctx, `INSERT INTO events (session_id, kind, detail) VALUES ($1,$2,$3)`, sid, kind, detail)
}

type EventRow struct {
	At            time.Time
	Name, Kind, D string
}

func (st *Store) Events(ctx context.Context, sessionID string, n int) ([]EventRow, error) {
	rows, err := st.db.Query(ctx, `SELECT e.created_at, COALESCE(s.name,'-'), e.kind, e.detail
		FROM events e LEFT JOIN sessions s ON s.id=e.session_id
		WHERE ($1::text='' OR e.session_id=$1::text) ORDER BY e.id DESC LIMIT $2`, sessionID, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventRow
	for rows.Next() {
		var e EventRow
		if err := rows.Scan(&e.At, &e.Name, &e.Kind, &e.D); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

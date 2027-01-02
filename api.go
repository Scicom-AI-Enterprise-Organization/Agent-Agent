package main

// The dashboard: the pages in redesign/ are embedded and served as they are. The only
// difference from opening them from disk is /assets/data.js, which here is the live client.

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed redesign
var webFS embed.FS

const liveDataJS = `/* Agent-Agent dashboard: live data source (served by the daemon in place of the mock). */
(function () {
  const json = async (r) => { if (r.status === 401) { location.replace("/login.html"); throw new Error("not signed in"); } if (!r.ok) throw new Error((await r.text()) || r.statusText); return r.json(); };
  window.AA = {
    live: true,
    state: () => fetch("/api/state", { cache: "no-store", signal: AbortSignal.timeout(20000) }).then(json),
    goalnote: (id) => fetch("/api/goalnote?id=" + id, { cache: "no-store" }).then(json),
    op: (op, args) => fetch("/op", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ op, args: args || {} }) }).then(json),
    saveSettings: (kv) => fetch("/api/settings", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(kv) }).then(json),
    metrics: (range) => fetch("/api/metrics?range=" + encodeURIComponent(range), { cache: "no-store" }).then(json),
    events: (q) => fetch("/api/events?" + new URLSearchParams(q), { cache: "no-store" }).then(json),
    eventhist: (q) => fetch("/api/eventhist?" + new URLSearchParams(q), { cache: "no-store" }).then(json),
    usage: (range) => fetch("/api/usage?range=" + encodeURIComponent(range), { cache: "no-store" }).then(json),
    backup: () => fetch("/api/backup", { cache: "no-store" }).then(json),
    history: (range) => fetch("/api/history?range=" + encodeURIComponent(range), { cache: "no-store" }).then(json),
    sprint: (weeks, folder) => fetch("/api/sprint?weeks=" + encodeURIComponent(weeks) + "&folder=" + encodeURIComponent(folder || ""), { cache: "no-store" }).then(json),
    me: () => fetch("/api/me", { cache: "no-store" }).then(json),
    phone: (action, id) => fetch("/api/phone", action ? { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ action, id: id || 0 }) } : { cache: "no-store" }).then(json),
    logout: () => fetch("/api/logout", { method: "POST" }).then(json),
    timeline: (session, days) => fetch("/api/timeline?session=" + encodeURIComponent(session) + "&days=" + days, { cache: "no-store" }).then(json),
    goalview: (range) => fetch("/api/goalview?range=" + encodeURIComponent(range), { cache: "no-store" }).then(json),
    msgstats: (days) => fetch("/api/msgstats?days=" + days, { cache: "no-store" }).then(json),
    storage: (again) => fetch("/api/storage" + (again ? "?again=1" : ""), { cache: "no-store" }).then(json),
    resview: () => fetch("/api/resview", { cache: "no-store" }).then(json),
    gpus: () => fetch("/api/gpus", { cache: "no-store" }).then(json),
    pulse: () => fetch("/api/pulse", { cache: "no-store" }).then(json),
    messages: (q) => fetch("/api/messages?" + new URLSearchParams(q), { cache: "no-store" }).then(json),
    startinfo: () => fetch("/api/start", { cache: "no-store" }).then(json),
    pairs: () => fetch("/api/pairs", { cache: "no-store" }).then(json),
    pairmsg: (ids) => fetch("/api/pairmsg?" + ids.map((i) => "id=" + i).join("&"), { cache: "no-store" }).then(json),
    accounts: (fresh) => fetch("/api/accounts" + (fresh ? "?fresh=1" : ""), { cache: "no-store" }).then(json),
  };
})();
`

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("GET /api/goalnote", func(w http.ResponseWriter, r *http.Request) { // all of it: the state carries the newest part
		id, _ := strconv.Atoi(r.URL.Query().Get("id"))
		var note string
		if err := s.st.db.QueryRow(r.Context(), `SELECT note FROM goals WHERE id=$1`, id).Scan(&note); err != nil {
			http.Error(w, "no such goal", http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]string{"note": note})
	})
	mux.HandleFunc("POST /api/settings", s.handleSettings)
	mux.HandleFunc("GET /api/metrics", s.handleMetrics)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("GET /api/eventhist", s.handleEventHist)
	mux.HandleFunc("GET /api/usage", s.handleUsage)
	mux.HandleFunc("GET /api/history", s.handleHistory)
	mux.HandleFunc("GET /api/backup", s.handleBackup)
	mux.HandleFunc("GET /api/sprint", s.handleSprint)
	mux.HandleFunc("GET /api/phone", s.handlePhone)
	mux.HandleFunc("POST /api/phone", s.handlePhone)
	mux.HandleFunc("GET /api/storage", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.storageView(r.Context(), r.URL.Query().Get("again") != ""))
	})
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		// the page asks who it is: this machine, or a paired device
		out := map[string]any{"local": fromThisMachine(r)}
		if d := s.deviceOf(r); d != nil {
			out["device"] = d.Name
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /api/timeline", s.handleTimeline)
	mux.HandleFunc("GET /api/goalview", s.handleGoalView)
	mux.HandleFunc("GET /api/msgstats", s.handleMsgStats)
	mux.HandleFunc("GET /api/resview", s.handleResView)
	mux.HandleFunc("GET /api/gpus", s.handleGPUs)
	mux.HandleFunc("GET /api/pulse", s.handlePulse)
	mux.HandleFunc("GET /api/messages", s.handleMessages)
	mux.HandleFunc("GET /api/accounts", s.handleAccounts)
	mux.HandleFunc("GET /api/start", s.handleStart)
	mux.HandleFunc("GET /api/pairs", s.handlePairs)
	mux.HandleFunc("GET /api/pairmsg", s.handlePairMsg)
	mux.HandleFunc("GET /assets/data.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(liveDataJS))
	})
	sub, _ := fs.Sub(webFS, "redesign")
	files := http.FileServer(http.FS(sub))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

type goalJSON struct {
	ID        int64      `json:"id"`
	SessionID string     `json:"session_id,omitempty"`
	Session   string     `json:"session,omitempty"`
	Text      string     `json:"text"`
	Status    string     `json:"status"`
	Nudges    int        `json:"nudges"`
	MaxNudges int        `json:"max_nudges"`
	Note      string     `json:"note"`
	RecheckAt *time.Time `json:"recheck_at"`
	WakeMsg   string     `json:"wake_msg"` // what it is told at recheck_at
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	Check     string     `json:"check"`
	CheckOK   *bool      `json:"check_ok"`
	CheckOut  string     `json:"check_out"`
	CheckAt   *time.Time `json:"check_at"`
	Stuck     int        `json:"stuck"`
}

func toGoalJSON(g *Goal) *goalJSON {
	if g == nil {
		return nil
	}
	return &goalJSON{ID: g.ID, SessionID: g.SessionID, Text: g.Text, Status: g.Status, Nudges: g.Nudges,
		MaxNudges: g.MaxNudges, Note: g.Note, RecheckAt: g.RecheckAt, WakeMsg: g.WakeMsg, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt}
}

// latestJSON is the newest thing known about a session's progress: what the last check of
// its goal concluded, or the last note it recorded itself.
type latestJSON struct {
	Kind   string    `json:"kind"`
	Detail string    `json:"detail"`
	At     time.Time `json:"at"`
}

type sessionJSON struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Cwd       string      `json:"cwd"`
	PID       int         `json:"pid"`
	Status    string      `json:"status"`
	Mode      string      `json:"mode"`
	Host      string      `json:"host"`
	LastSeen  time.Time   `json:"last_seen"`
	IdleSince *time.Time  `json:"idle_since"`
	Unread    int         `json:"unread"`
	Wakes     int         `json:"wakes"`
	Machine   string      `json:"machine"`
	Model     string      `json:"judge_model"` // its own model for checks and wake-ups; "" = the default
	Agent     string      `json:"agent"`       // claude | codex
	Num       int         `json:"num"`         // #17
	Named     bool        `json:"named"`       // false: the name only says which folder
	Aliases   []string    `json:"aliases"`     // old names, still reachable
	Limited   *time.Time  `json:"limited_until"`
	LimitedBy string      `json:"limited_by,omitempty"` // too_many_requests; "" = a usage limit
	RunModel  string      `json:"model,omitempty"`      // the model its last turn ran on
	Effort    string      `json:"effort,omitempty"`     // and its effort
	RunQueued string      `json:"run_queued,omitempty"` // a change waiting for it to stop
	Latest    *latestJSON `json:"latest"`
	Goal      *goalJSON   `json:"goal"`
	LastGoal  *goalJSON   `json:"last_goal,omitempty"`
	Lead      string      `json:"lead,omitempty"` // leads its folder: "you" chose it, or "auto"
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	out, err := s.state(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

// newest: a note longer than n characters, of which only the end was read, begins with a whole line. Goals that run for
// weeks gather hundreds of kilobytes of progress, and this answer is asked for every few seconds.
func newest(note string, n int) string {
	if len([]rune(note)) <= n {
		return note
	}
	if _, rest, ok := strings.Cut(note, "\n"); ok {
		note = rest
	}
	return "…\n" + note
}

func (s *Server) state(ctx context.Context) (map[string]any, error) {
	st, cfg := s.st, s.c()
	db := st.db

	// goals (newest 300), indexed by session for the active / last one
	goals := []*goalJSON{}
	active, last := map[string]*goalJSON{}, map[string]*goalJSON{}
	rows, err := db.Query(ctx, `SELECT g.id, g.session_id, s.name, g.text, g.status, g.nudges, g.max_nudges,
		right(g.note, 4001), g.recheck_at, g.created_at, g.updated_at, g.check_cmd, g.check_ok, g.check_out, g.check_at, g.stuck, g.wake_msg
		FROM goals g JOIN sessions s ON s.id=g.session_id ORDER BY g.id DESC LIMIT 300`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		g := &goalJSON{}
		if err := rows.Scan(&g.ID, &g.SessionID, &g.Session, &g.Text, &g.Status, &g.Nudges, &g.MaxNudges,
			&g.Note, &g.RecheckAt, &g.CreatedAt, &g.UpdatedAt, &g.Check, &g.CheckOK, &g.CheckOut, &g.CheckAt, &g.Stuck, &g.WakeMsg); err != nil {
			rows.Close()
			return nil, err
		}
		g.Note = newest(g.Note, 4000)
		goals = append(goals, g)
		if g.Status == "active" {
			active[g.SessionID] = g
		}
		if _, ok := last[g.SessionID]; !ok {
			last[g.SessionID] = g
		}
	}
	rows.Close()

	unread := map[string]int{}
	rows, err = db.Query(ctx, `SELECT to_session, count(*) FROM messages WHERE delivered_at IS NULL GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var n int
		_ = rows.Scan(&id, &n)
		unread[id] = n
	}
	rows.Close()

	latest := map[string]*latestJSON{}
	rows, err = db.Query(ctx, `SELECT DISTINCT ON (session_id) session_id, kind, detail, created_at FROM events
		WHERE session_id IS NOT NULL AND kind IN ('verdict','progress','goal_blocked','goal_stalled','goal_done','goal_reopened','goal_paused','goal_resumed','limited')
		AND created_at > now() - interval '14 days' ORDER BY session_id, id DESC`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		l := &latestJSON{}
		if err := rows.Scan(&id, &l.Kind, &l.Detail, &l.At); err != nil {
			rows.Close()
			return nil, err
		}
		latest[id] = l
	}
	rows.Close()

	// live sessions, plus exited ones from the last 7 days
	sessions, listed := []sessionJSON{}, []*Session{}
	srows, err := db.Query(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE (status NOT IN ('ended','dead') OR last_seen > now() - interval '7 days') AND cwd !~ '`+throwaway+`'
		ORDER BY (status IN ('ended','dead')), name LIMIT 300`)
	if err != nil {
		return nil, err
	}
	for srows.Next() {
		x, err := scanSession(srows)
		if err != nil {
			srows.Close()
			return nil, err
		}
		j := sessionJSON{ID: x.ID, Name: x.Name, Cwd: x.Cwd, PID: x.PID, Status: x.Status, Mode: x.Mode, Host: x.Host,
			LastSeen: x.LastSeen, IdleSince: x.IdleSince, Unread: unread[x.ID], Wakes: x.Wakes, Goal: active[x.ID],
			Machine: x.Machine, Limited: x.LimitedUntil, LimitedBy: x.LimitedBy, Latest: latest[x.ID], Model: x.JudgeModel, Agent: x.Agent,
			Num: x.Num, Named: x.Named, Aliases: x.Aliases}
		if j.Goal == nil {
			j.LastGoal = last[x.ID]
		}
		if x.Status == "dead" || x.Status == "ended" {
			j.PID = 0
		} else if s.mine(x) {
			j.RunModel, j.Effort = s.runOf(x)
			if v, ok := s.wants.Load(x.ID); ok {
				j.RunQueued = v.(runWant).String()
			}
		}
		sessions = append(sessions, j)
		listed = append(listed, x)
	}
	srows.Close()
	leads := s.leads(ctx, listed)
	for i := range sessions {
		sessions[i].Lead = leads[sessions[i].ID]
	}
	held := map[int]bool{}
	for _, j := range sessions {
		if j.PID > 0 {
			held[j.PID] = true
		}
	}

	type msgJSON struct {
		ID          int64      `json:"id"`
		From        string     `json:"from"`
		To          string     `json:"to"`
		FromID      string     `json:"from_id"`
		ToID        string     `json:"to_id"`
		Body        string     `json:"body"`
		CreatedAt   time.Time  `json:"created_at"`
		DeliveredAt *time.Time `json:"delivered_at"`
	}
	messages := []msgJSON{}
	rows, err = db.Query(ctx, `SELECT m.id, m.from_name, s.name, m.from_session, m.to_session, m.body, m.created_at, m.delivered_at
		FROM messages m JOIN sessions s ON s.id=m.to_session ORDER BY m.id DESC LIMIT 300`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var m msgJSON
		if err := rows.Scan(&m.ID, &m.From, &m.To, &m.FromID, &m.ToID, &m.Body, &m.CreatedAt, &m.DeliveredAt); err != nil {
			rows.Close()
			return nil, err
		}
		messages = append(messages, m)
	}
	rows.Close()

	type evJSON struct {
		ID        int64     `json:"id"`
		At        time.Time `json:"at"`
		SessionID string    `json:"session_id"`
		Session   string    `json:"session"`
		Kind      string    `json:"kind"`
		Detail    string    `json:"detail"`
	}
	events := []evJSON{}
	rows, err = db.Query(ctx, `SELECT e.id, e.created_at, COALESCE(e.session_id,''), COALESCE(s.name,''), e.kind, e.detail
		FROM events e LEFT JOIN sessions s ON s.id=e.session_id ORDER BY e.created_at DESC, e.id DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e evJSON
		if err := rows.Scan(&e.ID, &e.At, &e.SessionID, &e.Session, &e.Kind, &e.Detail); err != nil {
			rows.Close()
			return nil, err
		}
		events = append(events, e)
	}
	rows.Close()

	var nudges, wakes, msgs24, done7 int
	_ = db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM events WHERE kind='nudge' AND created_at > now() - interval '24 hours'),
		(SELECT count(*) FROM events WHERE kind='wake' AND created_at > now() - interval '24 hours'),
		(SELECT count(*) FROM messages WHERE created_at > now() - interval '24 hours'),
		(SELECT count(*) FROM goals WHERE status='done' AND updated_at > now() - interval '7 days')`).
		Scan(&nudges, &wakes, &msgs24, &done7)

	facts, err := st.Facts(ctx)
	if err != nil {
		return nil, err
	}
	tasks, err := st.Tasks(ctx)
	if err != nil {
		return nil, err
	}
	locks, err := st.Locks(ctx)
	if err != nil {
		return nil, err
	}
	limits, err := st.limits(ctx)
	if err != nil {
		return nil, err
	}
	rules, err := st.Rules(ctx)
	if err != nil {
		return nil, err
	}
	ruleChecks, err := st.RuleChecks(ctx, "")
	if err != nil {
		return nil, err
	}
	behind := []string{} // live sessions that have not read the rules as they are now
	if rows, err := st.db.Query(ctx, `SELECT id FROM sessions WHERE status NOT IN ('ended','dead') AND rules <> CASE agent WHEN 'codex' THEN $2 ELSE $1 END`,
		rulesMark(rulesFor(rules, "claude")), rulesMark(rulesFor(rules, "codex"))); err == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				behind = append(behind, id)
			}
		}
		rows.Close()
	}
	waiting, err := st.LockRequests(ctx)
	if err != nil {
		return nil, err
	}

	type machineJSON struct {
		Name    string    `json:"name"`
		OS      string    `json:"os"`
		Version string    `json:"version"`
		SeenAt  time.Time `json:"seen_at"`
		Up      bool      `json:"up"`
		Self    bool      `json:"self"`
	}
	machines := []machineJSON{}
	rows, err = db.Query(ctx, `SELECT name, os, version, seen_at FROM machines
		WHERE seen_at > now() - interval '14 days' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var m machineJSON
		if err := rows.Scan(&m.Name, &m.OS, &m.Version, &m.SeenAt); err != nil {
			rows.Close()
			return nil, err
		}
		m.Up, m.Self = time.Since(m.SeenAt) < 2*time.Minute, m.Name == st.Machine
		machines = append(machines, m)
	}
	rows.Close()

	type digestJSON struct {
		Day  string          `json:"day"`
		At   time.Time       `json:"created_at"`
		Body json.RawMessage `json:"body"`
	}
	digests := []digestJSON{}
	rows, err = db.Query(ctx, `SELECT to_char(day, 'YYYY-MM-DD'), created_at, body FROM digests
		WHERE body IS NOT NULL ORDER BY day DESC LIMIT 14`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d digestJSON
		if err := rows.Scan(&d.Day, &d.At, &d.Body); err != nil {
			rows.Close()
			return nil, err
		}
		digests = append(digests, d)
	}
	rows.Close()

	hooks, mcp, ext := installState()
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	host, _ := os.Hostname()
	settings := map[string]string{
		"AA_JUDGE": cfg.Judge, "AA_JUDGE_MODEL": cfg.JudgeModel,
		"AA_MAX_NUDGES": itoa(cfg.MaxNudges), "AA_MAX_WAKES": itoa(cfg.MaxWakes),
		"AA_IDLE_WAKE": shortDur(cfg.IdleWake), "AA_RECHECK": shortDur(cfg.Recheck), "AA_MSG_WAKE": shortDur(cfg.MsgWake), "AA_RULE_CHECK": shortDur(cfg.RuleCheck), "AA_PAIR_READ": shortDur(cfg.PairRead), "AA_POINT_ASK": shortDur(cfg.PointAsk),
		"AA_SMART_WAKE": bool01(cfg.SmartWake), "AA_WAKE_MAX": shortDur(cfg.WakeMax),
		"AA_RESTORE": bool01(cfg.Restore), "AA_TARGET": cfg.Target, "AA_VSCODE_WORKSPACE": cfg.Workspace,
		"AA_AUTO_RESUME": bool01(cfg.AutoResume), "AA_RESUME_TEXT": cfg.ResumeText,
		"AA_CHECK_TIMEOUT": shortDur(cfg.CheckTime), "AA_DIGEST_AT": cfg.DigestAt,
		"AA_BACKUP_AT": cfg.BackupAt, "AA_BACKUP_DIR": cfg.BackupDir, "AA_BACKUP_KEEP": itoa(cfg.BackupKeep), "AA_MEM_LIMIT": strconv.FormatFloat(cfg.MemLimit, 'f', -1, 64),
		"AA_CODEX_TRIM": bool01(cfg.CodexTrim), "AA_CODEX_KEEP": itoa(cfg.CodexKeep),
		"AA_TELEGRAM_NOTIFY": cfg.TGNotify, "AA_TELEGRAM_MODEL": cfg.TGModel, "AA_INFER_MODEL": cfg.InferModel, "AA_SWAP_AT": itoa(cfg.SwapAt),
	}
	return map[string]any{
		"daemon": map[string]any{"version": version, "addr": cfg.Addr, "postgres": true, "dsn": maskDSN(cfg.DSN),
			"started": s.started, "hooks": hooks, "mcp": mcp, "extension": ext, "machine": st.Machine},
		"machines": machines, "board": facts, "tasks": tasks, "locks": locks, "limits": shareOut(limits, locks), "rules": rules, "rules_unread": behind, "rule_checks": ruleChecks, "rule_check": s.ruleState(), "waiting": waiting, "digests": digests, "telegram": s.tgStatus(),
		"user":     map[string]string{"name": name, "host": strings.TrimSuffix(host, ".local")},
		"settings": settings,
		"sessions": sessions, "pending": s.pendingTerms(held), "goals": goals, "messages": messages, "events": events,
		"stats": map[string]int{"nudges_24h": nudges, "wakes_24h": wakes, "messages_24h": msgs24, "goals_done_7d": done7},
	}, nil
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var in map[string]string
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, opResp{OK: false, Text: err.Error()})
		return
	}
	kv := map[string]string{}
	for _, k := range settingKeys {
		v, ok := in[k]
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "AA_IDLE_WAKE", "AA_RECHECK", "AA_MSG_WAKE":
			if d, err := time.ParseDuration(v); err != nil || d < 5*time.Second {
				writeJSON(w, opResp{OK: false, Text: k + ": use a duration like 15m or 1h"})
				return
			}
		case "AA_RULE_CHECK", "AA_PAIR_READ":
			if d, err := time.ParseDuration(v); err != nil || (d != 0 && d < 10*time.Minute) {
				writeJSON(w, opResp{OK: false, Text: k + ": use 0 (only when asked) or 10m and up, like 3h"})
				return
			}
		case "AA_POINT_ASK":
			if d, err := time.ParseDuration(v); err != nil || (d != 0 && d < 10*time.Minute) {
				writeJSON(w, opResp{OK: false, Text: k + ": use 0 (never) or 10m and up, like 2h"})
				return
			}
		case "AA_WAKE_MAX":
			if d, err := time.ParseDuration(v); err != nil || d < time.Minute {
				writeJSON(w, opResp{OK: false, Text: k + ": use a duration of a minute or more, like 2h"})
				return
			}
		case "AA_MAX_NUDGES", "AA_MAX_WAKES":
			if n := atoi(v); n < 1 || n > 500 {
				writeJSON(w, opResp{OK: false, Text: k + ": use a number from 1 to 500"})
				return
			}
		case "AA_SWAP_AT":
			if n := atoi(v); n < 50 || n > 99 {
				writeJSON(w, opResp{OK: false, Text: "when an account is low: use a percentage from 50 to 99"})
				return
			}
		case "AA_TARGET":
			if v != "vscode" && v != "terminal" && v != "tmux" {
				writeJSON(w, opResp{OK: false, Text: "target must be vscode, terminal or tmux"})
				return
			}
		case "AA_JUDGE_MODEL", "AA_INFER_MODEL", "AA_TELEGRAM_MODEL":
			if !modelRe.MatchString(v) {
				writeJSON(w, opResp{OK: false, Text: k + ": use haiku, sonnet, opus, fable or a full model id"})
				return
			}
		case "AA_JUDGE":
			if v != "claude" && v != "none" {
				writeJSON(w, opResp{OK: false, Text: "judge must be claude or none"})
				return
			}
		case "AA_CHECK_TIMEOUT":
			if d, err := time.ParseDuration(v); err != nil || d < 5*time.Second || d > 4*time.Minute {
				writeJSON(w, opResp{OK: false, Text: "check timeout: between 5s and 4m (a session waits for it each time it stops)"})
				return
			}
		case "AA_DIGEST_AT":
			if v != "" {
				if _, err := time.Parse("15:04", v); err != nil {
					writeJSON(w, opResp{OK: false, Text: "digest time: use 24-hour HH:MM, like 08:00"})
					return
				}
			}
		case "AA_BACKUP_AT":
			if v != "" {
				if _, err := time.Parse("15:04", v); err != nil {
					writeJSON(w, opResp{OK: false, Text: "backup time: use 24-hour HH:MM, like 12:00"})
					return
				}
			}
		case "AA_MEM_LIMIT":
			if n, err := strconv.ParseFloat(v, 64); err != nil || n != 0 && !(n >= 1 && n <= 512) {
				writeJSON(w, opResp{OK: false, Text: "memory for one program: 1 GB or more, or 0 for no limit"})
				return
			}
		case "AA_BACKUP_KEEP":
			if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 365 {
				writeJSON(w, opResp{OK: false, Text: "keep between 1 and 365 backups"})
				return
			}
		case "AA_CODEX_KEEP":
			if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 3650 || n > 0 && n < 3 {
				writeJSON(w, opResp{OK: false, Text: "delete old conversations: after 3 days or more, or 0 for never"})
				return
			}
		case "AA_BACKUP_DIR":
			dir, err := backupDirOK(v)
			if err != nil {
				writeJSON(w, opResp{OK: false, Text: err.Error()})
				return
			}
			v = dir
		case "AA_TELEGRAM_TOKEN":
			if v != "" && !tgTokenRe.MatchString(v) {
				writeJSON(w, opResp{OK: false, Text: "that does not look like a bot token (123456789:AA…). Copy it from @BotFather."})
				return
			}
			kv["AA_TELEGRAM_CHAT"] = "" // a new bot, or none: pair again
		case "AA_TELEGRAM_CHAT":
			if v != "" { // the chat is only ever set by pairing
				continue
			}
		}
		kv[k] = v
	}
	if err := saveSettings(s.c().Home, kv); err != nil {
		writeJSON(w, opResp{OK: false, Text: err.Error()})
		return
	}
	s.reload()
	writeJSON(w, opResp{OK: true, Text: "Saved"})
}

var tgTokenRe = regexp.MustCompile(`^\d{6,}:[A-Za-z0-9_-]{30,}$`)

// installState reports whether the hooks, the MCP server and the VS Code extension are in place.
func installState() (hooks, mcp, ext bool) {
	home, _ := os.UserHomeDir()
	if b, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json")); err == nil {
		hooks = strings.Contains(string(b), "agent-agent hook") || strings.Contains(string(b), "agent-agent\" hook")
	}
	if b, err := os.ReadFile(filepath.Join(home, ".claude.json")); err == nil {
		var c struct {
			MCP map[string]json.RawMessage `json:"mcpServers"`
		}
		if json.Unmarshal(b, &c) == nil {
			_, mcp = c.MCP["agent-agent"]
		}
	}
	if m, _ := filepath.Glob(filepath.Join(home, ".vscode", "extensions", "*agent-agent*")); len(m) > 0 {
		ext = true
	}
	return
}

var dsnPassword = regexp.MustCompile(`(?i)(\bpassword\s*=\s*)('(?:[^'\\]|\\.)*'|[^\s&]+)`)

func maskDSN(dsn string) string {
	dsn = dsnPassword.ReplaceAllString(dsn, "${1}••••")
	if i := strings.Index(dsn, "://"); i >= 0 {
		rest := dsn[i+3:]
		if at := strings.Index(rest, "@"); at >= 0 {
			cred := rest[:at]
			if c := strings.Index(cred, ":"); c >= 0 {
				return dsn[:i+3] + cred[:c] + ":••••" + rest[at:]
			}
		}
	}
	return dsn
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
func atoi(s string) int {
	n := 0
	if json.Unmarshal([]byte(s), &n) != nil {
		return -1
	}
	return n
}
func bool01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
func shortDur(d time.Duration) string {
	s := d.String() // "15m0s", "1h0m0s", "20s"
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// openDashboard opens the dashboard in the default browser.
func openDashboard(cfg Config) error {
	return exec.Command("open", "http://"+dialAddr(cfg.Addr)+"/").Run()
}

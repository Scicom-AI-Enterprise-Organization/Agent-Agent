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
	"strings"
	"time"
)

//go:embed redesign
var webFS embed.FS

const liveDataJS = `/* Agent-Agent dashboard: live data source (served by the daemon in place of the mock). */
(function () {
  const json = async (r) => { if (!r.ok) throw new Error((await r.text()) || r.statusText); return r.json(); };
  window.AA = {
    live: true,
    state: () => fetch("/api/state", { cache: "no-store" }).then(json),
    op: (op, args) => fetch("/op", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ op, args: args || {} }) }).then(json),
    saveSettings: (kv) => fetch("/api/settings", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(kv) }).then(json),
  };
})();
`

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("POST /api/settings", s.handleSettings)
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

// localOnly rejects requests a web page on another origin could have made the browser send
// (DNS rebinding, cross-site POST): this API can type into terminals.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if i := strings.LastIndex(host, ":"); i >= 0 {
			host = host[:i]
		}
		if host != "127.0.0.1" && host != "localhost" && host != "[::1]" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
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
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func toGoalJSON(g *Goal) *goalJSON {
	if g == nil {
		return nil
	}
	return &goalJSON{ID: g.ID, SessionID: g.SessionID, Text: g.Text, Status: g.Status, Nudges: g.Nudges,
		MaxNudges: g.MaxNudges, Note: g.Note, RecheckAt: g.RecheckAt, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt}
}

type sessionJSON struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Cwd       string     `json:"cwd"`
	PID       int        `json:"pid"`
	Status    string     `json:"status"`
	Mode      string     `json:"mode"`
	Host      string     `json:"host"`
	LastSeen  time.Time  `json:"last_seen"`
	IdleSince *time.Time `json:"idle_since"`
	Unread    int        `json:"unread"`
	Wakes     int        `json:"wakes"`
	Goal      *goalJSON  `json:"goal"`
	LastGoal  *goalJSON  `json:"last_goal,omitempty"`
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

func (s *Server) state(ctx context.Context) (map[string]any, error) {
	st, cfg := s.st, s.c()
	db := st.db

	// goals (newest 300), indexed by session for the active / last one
	goals := []*goalJSON{}
	active, last := map[string]*goalJSON{}, map[string]*goalJSON{}
	rows, err := db.Query(ctx, `SELECT g.id, g.session_id, s.name, g.text, g.status, g.nudges, g.max_nudges,
		g.note, g.recheck_at, g.created_at, g.updated_at
		FROM goals g JOIN sessions s ON s.id=g.session_id ORDER BY g.id DESC LIMIT 300`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		g := &goalJSON{}
		if err := rows.Scan(&g.ID, &g.SessionID, &g.Session, &g.Text, &g.Status, &g.Nudges, &g.MaxNudges,
			&g.Note, &g.RecheckAt, &g.CreatedAt, &g.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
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

	// live sessions, plus exited ones from the last 7 days
	sessions := []sessionJSON{}
	srows, err := db.Query(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE status NOT IN ('ended','dead') OR last_seen > now() - interval '7 days'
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
			LastSeen: x.LastSeen, IdleSince: x.IdleSince, Unread: unread[x.ID], Wakes: x.Wakes, Goal: active[x.ID]}
		if j.Goal == nil {
			j.LastGoal = last[x.ID]
		}
		if x.Status == "dead" || x.Status == "ended" {
			j.PID = 0
		}
		sessions = append(sessions, j)
	}
	srows.Close()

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
		FROM events e LEFT JOIN sessions s ON s.id=e.session_id ORDER BY e.id DESC LIMIT 500`)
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

	hooks, mcp, ext := installState()
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	host, _ := os.Hostname()
	settings := map[string]string{
		"AA_JUDGE": cfg.Judge, "AA_JUDGE_MODEL": cfg.JudgeModel,
		"AA_MAX_NUDGES": itoa(cfg.MaxNudges), "AA_MAX_WAKES": itoa(cfg.MaxWakes),
		"AA_IDLE_WAKE": shortDur(cfg.IdleWake), "AA_RECHECK": shortDur(cfg.Recheck), "AA_MSG_WAKE": shortDur(cfg.MsgWake),
		"AA_RESTORE": bool01(cfg.Restore), "AA_TARGET": cfg.Target, "AA_VSCODE_WORKSPACE": cfg.Workspace,
		"AA_AUTO_RESUME": bool01(cfg.AutoResume), "AA_RESUME_TEXT": cfg.ResumeText,
	}
	return map[string]any{
		"daemon": map[string]any{"version": version, "addr": cfg.Addr, "postgres": true, "dsn": maskDSN(cfg.DSN),
			"started": s.started, "hooks": hooks, "mcp": mcp, "extension": ext},
		"user":     map[string]string{"name": name, "host": strings.TrimSuffix(host, ".local")},
		"settings": settings,
		"sessions": sessions, "goals": goals, "messages": messages, "events": events,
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
		case "AA_MAX_NUDGES", "AA_MAX_WAKES":
			if n := atoi(v); n < 1 || n > 500 {
				writeJSON(w, opResp{OK: false, Text: k + ": use a number from 1 to 500"})
				return
			}
		case "AA_TARGET":
			if v != "vscode" && v != "terminal" {
				writeJSON(w, opResp{OK: false, Text: "target must be vscode or terminal"})
				return
			}
		case "AA_JUDGE":
			if v != "claude" && v != "none" {
				writeJSON(w, opResp{OK: false, Text: "judge must be claude or none"})
				return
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

func maskDSN(dsn string) string {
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
	return exec.Command("open", "http://"+cfg.Addr+"/").Run()
}

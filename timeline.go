package main

// Two reads for the session page: its event log a page at a time, and its working hours.

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

type eventJSON struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	SessionID string    `json:"session_id"`
	Session   string    `json:"session"`
	Kind      string    `json:"kind"`
	Detail    string    `json:"detail"`
}

// GET /api/events?session=<id>&offset=0&limit=20 : newest first. Without a session, everything.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	ctx, db, q := r.Context(), s.st.db, r.URL.Query()
	sid := q.Get("session")
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 20
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	fail := func(err error) { http.Error(w, err.Error(), http.StatusServiceUnavailable) }
	// kinds: only these kinds of event (comma separated). q: text in the session name, the kind or the detail.
	var kinds []string
	for _, k := range strings.Split(q.Get("kinds"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			kinds = append(kinds, k)
		}
	}
	text := strings.ToLower(strings.TrimSpace(q.Get("q")))
	const where = ` FROM events e LEFT JOIN sessions s ON s.id=e.session_id
		WHERE ($1::text = '' OR e.session_id = $1::text)
		AND ($2::text = '' OR position($2::text in lower(COALESCE(s.name,'supervisor') || ' ' || e.kind || ' ' || replace(e.kind,'_',' ') || ' ' || e.detail)) > 0)`
	// how many of each kind match the session and the text: the page's filter chips, and the total
	counts, all := map[string]int{}, 0
	crow, err := db.Query(ctx, `SELECT e.kind, count(*)`+where+` GROUP BY e.kind`, sid, text)
	if err != nil {
		fail(err)
		return
	}
	for crow.Next() {
		var k string
		var n int
		if err := crow.Scan(&k, &n); err != nil {
			crow.Close()
			fail(err)
			return
		}
		counts[k] = n
		all += n
	}
	crow.Close()
	total := all
	if kinds != nil {
		total = 0
		for _, k := range kinds {
			total += counts[k]
		}
	}
	rows, err := db.Query(ctx, `SELECT e.id, e.created_at, COALESCE(e.session_id,''), COALESCE(s.name,''), e.kind, e.detail`+where+`
		AND ($3::text[] IS NULL OR e.kind = ANY($3))
		ORDER BY e.created_at DESC, e.id DESC LIMIT $4 OFFSET $5`, sid, text, kinds, limit, offset)
	if err != nil {
		fail(err)
		return
	}
	defer rows.Close()
	events := []eventJSON{}
	for rows.Next() {
		var e eventJSON
		if err := rows.Scan(&e.ID, &e.At, &e.SessionID, &e.Session, &e.Kind, &e.Detail); err != nil {
			fail(err)
			return
		}
		events = append(events, e)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"total": total, "all": all, "kinds": counts, "offset": offset, "limit": limit, "events": events})
}

type hoursRun struct {
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
	State string    `json:"state"` // working | idle_goal | held | idle
}

// sampleState turns one minute's sample into the state the page draws.
func sampleState(status string, hasGoal bool) string {
	switch {
	case status == "busy":
		return "working"
	case status == "waiting" || status == "limited":
		return "held"
	case hasGoal:
		return "idle_goal"
	}
	return "idle"
}

// hoursRuns joins a session's one-minute samples into stretches of one state. A gap in the
// samples (the session or the supervisor was not running) ends a stretch and is left blank.
func hoursRuns(at []time.Time, state []string) []hoursRun {
	runs := []hoursRun{}
	for i, t := range at {
		if n := len(runs); n > 0 {
			last := &runs[n-1]
			if !t.After(last.To.Add(-time.Minute)) { // the same minute twice
				continue
			}
			if state[i] == last.State && t.Sub(last.To) <= 90*time.Second {
				last.To = t.Add(time.Minute)
				continue
			}
		}
		runs = append(runs, hoursRun{From: t, To: t.Add(time.Minute), State: state[i]})
	}
	return runs
}

// GET /api/timeline?session=<id>&days=7 : what the session was doing, minute by minute.
func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	ctx, db, q := r.Context(), s.st.db, r.URL.Query()
	sid := q.Get("session")
	days, _ := strconv.Atoi(q.Get("days"))
	if days < 1 || days > 31 {
		days = 7
	}
	now := time.Now()
	d := now.AddDate(0, 0, -(days - 1))
	since := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, now.Location()) // local midnight
	fail := func(err error) { http.Error(w, err.Error(), http.StatusServiceUnavailable) }
	rows, err := db.Query(ctx, `SELECT at, status, has_goal FROM samples WHERE session_id=$1 AND at >= $2 ORDER BY at`, sid, since)
	if err != nil {
		fail(err)
		return
	}
	var at []time.Time
	var state []string
	for rows.Next() {
		var t time.Time
		var status string
		var goal bool
		if err := rows.Scan(&t, &status, &goal); err != nil {
			rows.Close()
			fail(err)
			return
		}
		at, state = append(at, t), append(state, sampleState(status, goal))
	}
	rows.Close()
	var first *time.Time
	_ = db.QueryRow(ctx, `SELECT min(at) FROM samples WHERE session_id=$1`, sid).Scan(&first)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"session": sid, "days": days, "since": since, "until": now,
		"first_sample": first, "runs": hoursRuns(at, state)})
}

package main

// Two reads for the session page: its event log a page at a time, and its working hours.

import (
	"net/http"
	"strconv"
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
	var total int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM events WHERE ($1::text = '' OR session_id = $1::text)`, sid).Scan(&total); err != nil {
		fail(err)
		return
	}
	rows, err := db.Query(ctx, `SELECT e.id, e.created_at, COALESCE(e.session_id,''), COALESCE(s.name,''), e.kind, e.detail
		FROM events e LEFT JOIN sessions s ON s.id=e.session_id
		WHERE ($1::text = '' OR e.session_id = $1::text)
		ORDER BY e.created_at DESC, e.id DESC LIMIT $2 OFFSET $3`, sid, limit, offset)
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
	writeJSON(w, map[string]any{"total": total, "offset": offset, "limit": limit, "events": events})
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

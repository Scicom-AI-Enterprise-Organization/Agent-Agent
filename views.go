package main

// Two reads behind the charts on the Goals and Messages pages. Both only read.

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type goalMark struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"` // nudge | wake
	Detail string    `json:"detail"`
}

// goalView is one goal's stretch of the window: what its session was doing while the goal was
// open, each time the supervisor pushed it, and where the time went since the goal was set.
type goalView struct {
	ID         int64      `json:"id"`
	SessionID  string     `json:"session_id"`
	From       time.Time  `json:"from"` // the part of the window the goal was open in
	To         time.Time  `json:"to"`
	Runs       []hoursRun `json:"runs"`
	Marks      []goalMark `json:"marks"`
	WorkingMin int        `json:"working_min"` // these three: since the goal was set
	IdleMin    int        `json:"idle_min"`
	HeldMin    int        `json:"held_min"`
	Nudges     int        `json:"nudges"`
	Wakes      int        `json:"wakes"`
	Checks     int        `json:"checks"`
}

// GET /api/goalview?range=24h|7d : a lane per goal that is open, or was closed inside the window.
func (s *Server) handleGoalView(w http.ResponseWriter, r *http.Request) {
	ctx, db := r.Context(), s.st.db
	rng, span := "24h", 24*time.Hour
	if r.URL.Query().Get("range") == "7d" {
		rng, span = "7d", 7*24*time.Hour
	}
	now := time.Now()
	since := now.Add(-span)
	fail := func(err error) { http.Error(w, err.Error(), http.StatusServiceUnavailable) }

	type row struct {
		id               int64
		sid, status      string
		created, updated time.Time
		next             *time.Time // when the session's next goal was set, if it has one
	}
	var goals []row
	rows, err := db.Query(ctx, `SELECT g.id, g.session_id, g.status, g.created_at, g.updated_at,
		(SELECT min(n.created_at) FROM goals n WHERE n.session_id = g.session_id AND n.id > g.id)
		FROM goals g
		WHERE g.status IN ('active','paused','blocked','stalled') OR (g.status IN ('done','cancelled') AND g.updated_at >= $1)
		ORDER BY g.id DESC LIMIT 60`, since)
	if err != nil {
		fail(err)
		return
	}
	for rows.Next() {
		var g row
		if err := rows.Scan(&g.id, &g.sid, &g.status, &g.created, &g.updated, &g.next); err != nil {
			rows.Close()
			fail(err)
			return
		}
		goals = append(goals, g)
	}
	rows.Close()

	out := []goalView{}
	for _, g := range goals {
		end := now // an open goal runs to now; a closed one to when it was closed
		if g.status == "done" || g.status == "cancelled" {
			end = g.updated
		}
		if g.next != nil && g.next.Before(end) { // the session moved on to another goal
			end = *g.next
		}
		if !end.After(since) {
			continue
		}
		spent := end // the time counted for it stops when it was paused, blocked or given up on
		if g.status != "active" && g.updated.Before(spent) {
			spent = g.updated
		}
		v := goalView{ID: g.id, SessionID: g.sid, From: g.created, To: end, Runs: []hoursRun{}, Marks: []goalMark{}}
		if v.From.Before(since) {
			v.From = since
		}
		// since it was set: where the time went, and how often it was pushed and checked
		_ = db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='busy'),
			count(*) FILTER (WHERE status='idle'), count(*) FILTER (WHERE status IN ('waiting','limited'))
			FROM samples WHERE session_id=$1 AND at >= $2 AND at < $3`, g.sid, g.created, spent).Scan(&v.WorkingMin, &v.IdleMin, &v.HeldMin)
		_ = db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind='nudge'), count(*) FILTER (WHERE kind='wake'),
			count(*) FILTER (WHERE kind='verdict')
			FROM events WHERE session_id=$1 AND created_at >= $2 AND created_at < $3`, g.sid, g.created, spent).Scan(&v.Nudges, &v.Wakes, &v.Checks)

		srows, err := db.Query(ctx, `SELECT at, status, has_goal FROM samples WHERE session_id=$1 AND at >= $2 AND at < $3 ORDER BY at`, g.sid, v.From, end)
		if err != nil {
			fail(err)
			return
		}
		var at []time.Time
		var state []string
		for srows.Next() {
			var t time.Time
			var status string
			var has bool
			if err := srows.Scan(&t, &status, &has); err != nil {
				srows.Close()
				fail(err)
				return
			}
			at, state = append(at, t), append(state, sampleState(status, has))
		}
		srows.Close()
		v.Runs = hoursRuns(at, state)

		erows, err := db.Query(ctx, `SELECT created_at, kind, detail FROM events
			WHERE session_id=$1 AND kind IN ('nudge','wake') AND created_at >= $2 AND created_at < $3 ORDER BY id`, g.sid, v.From, end)
		if err != nil {
			fail(err)
			return
		}
		for erows.Next() {
			var m goalMark
			if err := erows.Scan(&m.At, &m.Kind, &m.Detail); err != nil {
				erows.Close()
				fail(err)
				return
			}
			m.Detail = head(oneLine(m.Detail), 160)
			v.Marks = append(v.Marks, m)
		}
		erows.Close()
		out = append(out, v)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"range": rng, "since": since, "until": now, "goals": out})
}

type msgDay struct {
	T      time.Time `json:"t"`
	You    int       `json:"you"`    // sent by the human
	Agents int       `json:"agents"` // sent by one session to another
}

type msgPair struct {
	From   string `json:"from"`
	To     string `json:"to"`
	N      int    `json:"n"`
	Unread int    `json:"unread"`
}

// readSteps are the upper ends, in seconds, of the "read after" bars: under 10 s, under a minute,
// under 10 minutes, under an hour, and longer.
var readSteps = []float64{10, 60, 600, 3600}

// GET /api/msgstats?days=14 : messages a day, who writes to whom, and how fast they are read.
func (s *Server) handleMsgStats(w http.ResponseWriter, r *http.Request) {
	ctx, db := r.Context(), s.st.db
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days != 7 && days != 30 {
		days = 14
	}
	now := time.Now()
	d := now.AddDate(0, 0, -(days - 1))
	since := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, now.Location()) // local midnight
	fail := func(err error) { http.Error(w, err.Error(), http.StatusServiceUnavailable) }

	rows, err := db.Query(ctx, `SELECT m.created_at, m.from_session = 'user', m.from_name, COALESCE(t.name, m.to_session),
		m.delivered_at IS NULL, COALESCE(extract(epoch FROM m.delivered_at - m.created_at), -1)::float8
		FROM messages m LEFT JOIN sessions t ON t.id = m.to_session WHERE m.created_at >= $1 ORDER BY m.id`, since)
	if err != nil {
		fail(err)
		return
	}
	byDay, pairs := map[string]*msgDay{}, map[[2]string]*msgPair{}
	var waits []float64
	reads := make([]int, len(readSteps)+1) // how long messages waited to be read, by readSteps
	total, unread, you := 0, 0, 0
	for rows.Next() {
		var at time.Time
		var fromYou, pending bool
		var from, to string
		var wait float64
		if err := rows.Scan(&at, &fromYou, &from, &to, &pending, &wait); err != nil {
			rows.Close()
			fail(err)
			return
		}
		at = at.In(now.Location())
		key := at.Format("2006-01-02")
		b := byDay[key]
		if b == nil {
			b = &msgDay{}
			byDay[key] = b
		}
		if fromYou {
			from = "you"
			b.You++
			you++
		} else {
			b.Agents++
		}
		p := pairs[[2]string{from, to}]
		if p == nil {
			p = &msgPair{From: from, To: to}
			pairs[[2]string{from, to}] = p
		}
		p.N++
		total++
		if pending {
			p.Unread++
			unread++
		} else if wait >= 0 {
			waits = append(waits, wait)
			i := 0
			for i < len(readSteps) && wait >= readSteps[i] {
				i++
			}
			reads[i]++
		}
	}
	rows.Close()

	series := []msgDay{}
	for t := since; !t.After(now); t = t.AddDate(0, 0, 1) {
		b := msgDay{T: t}
		if f := byDay[t.Format("2006-01-02")]; f != nil {
			b.You, b.Agents = f.You, f.Agents
		}
		series = append(series, b)
	}
	list := []msgPair{}
	for _, p := range pairs {
		list = append(list, *p)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].N != list[j].N {
			return list[i].N > list[j].N
		}
		return list[i].From+list[i].To < list[j].From+list[j].To
	})
	median := -1.0 // seconds from sent to read; -1 when nothing was read in the window
	if len(waits) > 0 {
		sort.Float64s(waits)
		median = waits[len(waits)/2]
		if len(waits)%2 == 0 {
			median = (waits[len(waits)/2-1] + waits[len(waits)/2]) / 2
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"days": days, "since": since, "until": now, "by_day": series, "pairs": list, "reads": reads,
		"totals": map[string]any{"messages": total, "unread": unread, "from_you": you, "between": total - you, "median_read_sec": median}})
}

type msgRow struct {
	ID          int64      `json:"id"`
	From        string     `json:"from"`
	To          string     `json:"to"`
	FromID      string     `json:"from_id"`
	ToID        string     `json:"to_id"`
	Body        string     `json:"body"`
	CreatedAt   time.Time  `json:"created_at"`
	DeliveredAt *time.Time `json:"delivered_at"`
}

type nameCount struct {
	Name string `json:"name"`
	N    int    `json:"n"`
}

// GET /api/messages?from=&to=&q=&show=all|pending|you|agents&offset=0&limit=25 : the message
// list a page at a time, newest first. from is a session name or "you"; to is a session name.
// counts are per show filter (under from, to and q), for the page's chips; senders and
// recipients list every name there is, for the pickers.
func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	ctx, db, q := r.Context(), s.st.db, r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 25
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	from, to := strings.TrimSpace(q.Get("from")), strings.TrimSpace(q.Get("to"))
	text := strings.ToLower(strings.TrimSpace(q.Get("q")))
	show := q.Get("show")
	fail := func(err error) { http.Error(w, err.Error(), http.StatusServiceUnavailable) }
	const base = ` FROM messages m LEFT JOIN sessions t ON t.id = m.to_session`
	const sender = `CASE WHEN m.from_session = 'user' THEN 'you' ELSE m.from_name END`
	const recip = `COALESCE(t.name, m.to_session)`
	// both: a line between two names, whichever way each message went
	both := q.Get("both") == "1" && from != "" && to != ""
	const where = ` WHERE ((($1::text = '' OR ` + sender + ` = $1::text) AND ($2::text = '' OR ` + recip + ` = $2::text))
			OR ($4::bool AND ` + sender + ` = $2::text AND ` + recip + ` = $1::text))
		AND ($3::text = '' OR position($3::text in lower(m.body || ' ' || m.from_name || ' ' || ` + recip + `)) > 0)`
	counts := map[string]int{}
	var all, pending, you int
	if err := db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE m.delivered_at IS NULL),
		count(*) FILTER (WHERE m.from_session = 'user')`+base+where, from, to, text, both).Scan(&all, &pending, &you); err != nil {
		fail(err)
		return
	}
	counts["all"], counts["pending"], counts["you"], counts["agents"] = all, pending, you, all-you
	total, ok := counts[show]
	if !ok {
		show, total = "all", all
	}
	rows, err := db.Query(ctx, `SELECT m.id, `+sender+`, `+recip+`, m.from_session, m.to_session, m.body, m.created_at, m.delivered_at`+
		base+where+` AND ($5::text = 'all' OR ($5::text = 'pending' AND m.delivered_at IS NULL)
		OR ($5::text = 'you' AND m.from_session = 'user') OR ($5::text = 'agents' AND m.from_session <> 'user'))
		ORDER BY m.id DESC LIMIT $6 OFFSET $7`, from, to, text, both, show, limit, offset)
	if err != nil {
		fail(err)
		return
	}
	list := []msgRow{}
	for rows.Next() {
		var m msgRow
		if err := rows.Scan(&m.ID, &m.From, &m.To, &m.FromID, &m.ToID, &m.Body, &m.CreatedAt, &m.DeliveredAt); err != nil {
			rows.Close()
			fail(err)
			return
		}
		if m.FromID == "user" {
			m.From = "user" // the list's own spelling for "you", as in /api/state
		}
		list = append(list, m)
	}
	rows.Close()
	names := func(col string) ([]nameCount, error) {
		out := []nameCount{}
		rs, err := db.Query(ctx, `SELECT `+col+`, count(*)`+base+` GROUP BY 1 ORDER BY 2 DESC, 1`)
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		for rs.Next() {
			var n nameCount
			if err := rs.Scan(&n.Name, &n.N); err != nil {
				return nil, err
			}
			out = append(out, n)
		}
		return out, rs.Err()
	}
	senders, err := names(sender)
	if err != nil {
		fail(err)
		return
	}
	recipients, err := names(recip)
	if err != nil {
		fail(err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"total": total, "counts": counts, "offset": offset, "limit": limit, "messages": list,
		"senders": senders, "recipients": recipients})
}

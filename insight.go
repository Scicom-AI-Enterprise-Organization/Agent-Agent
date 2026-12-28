package main

// More numbers for the charts: at which hours the sessions work, what got in their way, how long
// goals took and how long sessions waited for an answer (Metrics), events over time (Activity),
// and how full the accounts in use were (Metrics).

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"
)

// ---- at which hours the work happens ----

type hourCell struct {
	T       time.Time `json:"t"`       // the hour, in this machine's time zone
	Minutes int       `json:"minutes"` // minutes of it that were sampled
	Working int       `json:"working"` // minutes of work, all sessions added up
}

func zoneOffset(now time.Time) int64 {
	_, off := now.Zone()
	return int64(off)
}

func (s *Server) workHours(ctx context.Context, since, now time.Time) ([]hourCell, error) {
	off := zoneOffset(now)
	rows, err := s.st.db.Query(ctx, `SELECT (floor((extract(epoch FROM at) + $2::bigint) / 3600))::bigint,
		count(DISTINCT date_trunc('minute', at)), count(*) FILTER (WHERE status='busy')
		FROM samples WHERE at >= $1 GROUP BY 1 ORDER BY 1`, since, off)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []hourCell{}
	for rows.Next() {
		var h int64
		var c hourCell
		if err := rows.Scan(&h, &c.Minutes, &c.Working); err != nil {
			return nil, err
		}
		c.T = time.Unix(h*3600-off, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ---- what got in the way ----

// troubleKind files an event under what went wrong, or "" when nothing did.
func troubleKind(kind, detail string) string {
	switch kind {
	case "limited":
		if strings.HasPrefix(detail, "hit") { // "still at its usage limit" is the same one again
			return "limit"
		}
	case "stop_failure":
		return "error"
	case "dead":
		return "died"
	case "wake_failed":
		return "wake"
	case "goal_stalled":
		return "stalled"
	case "judge_error", "restore_failed", "restart_failed", "telegram_failed":
		return "other"
	}
	return ""
}

var troubleKinds = []string{"limit", "error", "died", "wake", "stalled", "other"}

type troubleBucket struct {
	T time.Time      `json:"t"`
	V map[string]int `json:"v"`
}

// ---- how long finished goals took, and how many nudges they needed ----

var (
	doneMinEdges   = []float64{15, 60, 180, 480, 1440} // under 15 min, to 1 h, to 3 h, to 8 h, to a day, longer
	doneNudgeEdges = []float64{1, 3, 6, 11, 21}        // 0, 1-2, 3-5, 6-10, 11-20, more
	askMinEdges    = []float64{5, 30, 120, 480}        // under 5 min, to 30 min, to 2 h, to 8 h, longer
)

// bucketOf: which of len(edges)+1 buckets v falls in; an edge belongs to the bucket above it.
func bucketOf(edges []float64, v float64) int {
	for i, e := range edges {
		if v < e {
			return i
		}
	}
	return len(edges)
}

func median(v []float64) float64 {
	n := len(v)
	if n == 0 {
		return -1
	}
	sort.Float64s(v)
	if n%2 == 0 {
		return (v[n/2-1] + v[n/2]) / 2
	}
	return v[n/2]
}

// ---- how long sessions waited for the user ----

type askEvent struct {
	sid, kind string
	at        time.Time
}

type askStats struct {
	Buckets   []int   `json:"buckets"`    // answered ones, by how long they waited
	Open      int     `json:"open"`       // not answered yet
	MedianMin float64 `json:"median_min"` // of the answered ones; -1 when none
	WaitedMin int     `json:"waited_min"` // minutes of waiting, the open ones up to now
}

// askWaits pairs each "needs you" with what ended it: the user's answer, or a goal that was set,
// closed, dropped or resumed. evs is ordered by time. stillAsking: sessions whose goal waits for
// the user right now; one that asked and has no such goal any more ended some other way and is
// left out.
func askWaits(evs []askEvent, stillAsking map[string]bool, now time.Time) askStats {
	out := askStats{Buckets: make([]int, len(askMinEdges)+1)}
	asked := map[string]time.Time{}
	var mins []float64
	var waited float64
	for _, e := range evs {
		if e.kind == "goal_blocked" {
			if _, ok := asked[e.sid]; !ok {
				asked[e.sid] = e.at
			}
			continue
		}
		if t, ok := asked[e.sid]; ok {
			m := e.at.Sub(t).Minutes()
			mins = append(mins, m)
			waited += m
			out.Buckets[bucketOf(askMinEdges, m)]++
			delete(asked, e.sid)
		}
	}
	for sid, t := range asked {
		if stillAsking[sid] {
			out.Open++
			waited += now.Sub(t).Minutes()
		}
	}
	out.MedianMin, out.WaitedMin = median(mins), int(waited+0.5)
	return out
}

func (s *Server) askStats(ctx context.Context, since, now time.Time) (askStats, error) {
	rows, err := s.st.db.Query(ctx, `SELECT session_id, kind, created_at FROM events
		WHERE created_at >= $1 AND session_id IS NOT NULL
		AND kind IN ('goal_blocked','goal_reopened','goal_set','goal_done','goal_cancelled','goal_resumed')
		ORDER BY created_at, id`, since)
	if err != nil {
		return askStats{}, err
	}
	var evs []askEvent
	for rows.Next() {
		var e askEvent
		if err := rows.Scan(&e.sid, &e.kind, &e.at); err != nil {
			rows.Close()
			return askStats{}, err
		}
		evs = append(evs, e)
	}
	rows.Close()
	still := map[string]bool{}
	rows, err = s.st.db.Query(ctx, `SELECT DISTINCT ON (session_id) session_id, status FROM goals ORDER BY session_id, id DESC`)
	if err != nil {
		return askStats{}, err
	}
	for rows.Next() {
		var sid, status string
		if err := rows.Scan(&sid, &status); err != nil {
			rows.Close()
			return askStats{}, err
		}
		still[sid] = status == "blocked"
	}
	rows.Close()
	return askWaits(evs, still, now), nil
}

// ---- events over time, for the Activity page ----

type histBucket struct {
	T     time.Time      `json:"t"`
	Kinds map[string]int `json:"kinds"`
}

// GET /api/eventhist?range=24h|7d|30d&q=<text>&session=<id> : how many events of each kind, per
// hour (24h) or per day, in this machine's time zone. The same text search as /api/events.
func (s *Server) handleEventHist(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	rng, span, step := q.Get("range"), 24*time.Hour, int64(3600)
	switch rng {
	case "7d":
		span, step = 7*24*time.Hour, 86400
	case "30d":
		span, step = 30*24*time.Hour, 86400
	default:
		rng = "24h"
	}
	now := time.Now()
	off := zoneOffset(now)
	first := (now.Add(-span).Unix()+off)/step + 1 // the oldest bucket that is whole
	since := time.Unix(first*step-off, 0)
	text := strings.ToLower(strings.TrimSpace(q.Get("q")))
	rows, err := s.st.db.Query(ctx, `SELECT (floor((extract(epoch FROM e.created_at) + $4::bigint) / $5::bigint))::bigint, e.kind, count(*)
		FROM events e LEFT JOIN sessions s ON s.id=e.session_id
		WHERE e.created_at >= $3 AND ($1::text = '' OR e.session_id = $1::text)
		AND ($2::text = '' OR position($2::text in lower(COALESCE(s.name,'supervisor') || ' ' || e.kind || ' ' || replace(e.kind,'_',' ') || ' ' || e.detail)) > 0)
		GROUP BY 1, 2`, q.Get("session"), text, since, off, step)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	found := map[int64]map[string]int{}
	for rows.Next() {
		var b int64
		var kind string
		var n int
		if err := rows.Scan(&b, &kind, &n); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if found[b] == nil {
			found[b] = map[string]int{}
		}
		found[b][kind] = n
	}
	buckets := []histBucket{}
	for b := first; b*step-off <= now.Unix(); b++ {
		k := found[b]
		if k == nil {
			k = map[string]int{}
		}
		buckets = append(buckets, histBucket{T: time.Unix(b*step-off, 0), Kinds: k})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"range": rng, "since": since, "until": now, "step_min": step / 60, "buckets": buckets})
}

// ---- how full the accounts in use were ----

const (
	usageEvery = 5 * time.Minute
	usageKeep  = "35 days"
)

// recordUsage notes how full the account in use is, for Claude and for Codex, every few minutes.
// Only the windows that count for every model: the 5 hours and the week.
func (s *Server) recordUsage(ctx context.Context, now time.Time, lists map[string][]acctUse) {
	s.swapMu.Lock()
	due := now.Sub(s.swap.usageAt) >= usageEvery
	if due {
		s.swap.usageAt = now
	}
	s.swapMu.Unlock()
	if !due {
		return
	}
	for agent, list := range lists {
		for _, a := range list {
			if !a.Active {
				continue
			}
			for _, w := range a.live(now, "") {
				_ = s.st.Exec(ctx, `INSERT INTO usage_samples (at, machine, agent, account, win, pct) VALUES ($1,$2,$3,$4,$5,$6)`,
					now, s.st.Machine, agent, a.Name, w.Label, w.Pct)
			}
		}
	}
	_ = s.st.Exec(ctx, `DELETE FROM usage_samples WHERE at < now() - interval '`+usageKeep+`'`)
}

type usagePoint struct {
	T       time.Time `json:"t"`
	Pct     float64   `json:"pct"`
	Account string    `json:"account"`
}

type usageSeries struct {
	Agent  string       `json:"agent"`
	Win    string       `json:"win"`
	Peak   bool         `json:"peak"` // each point is the highest of its day
	Points []usagePoint `json:"points"`
}

// thinUsage keeps one reading of every step, so a week is not two thousand points a line: the
// last one, or with peak the highest. off: seconds east of UTC, so a step of a day is a local day.
func thinUsage(pts []usagePoint, step time.Duration, peak bool, off int64) []usagePoint {
	if step <= usageEvery {
		return pts
	}
	out := []usagePoint{}
	var cur int64
	for _, p := range pts {
		b := (p.T.Unix() + off) / int64(step.Seconds())
		if n := len(out); n > 0 && b == cur {
			if !peak || p.Pct >= out[n-1].Pct {
				out[n-1] = p
			}
			continue
		}
		cur = b
		out = append(out, p)
	}
	return out
}

// GET /api/usage?range=24h|7d|30d : how full the 5-hour and weekly limits of the account in use
// were, a line per agent and window, as read on this machine. Over 30 days the 5 hours fill and
// empty a hundred times, so that line is each day's highest reading ("peak": true).
func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rng, span, step := r.URL.Query().Get("range"), 24*time.Hour, usageEvery
	switch rng {
	case "7d":
		span, step = 7*24*time.Hour, 30*time.Minute
	case "30d":
		span, step = 30*24*time.Hour, 2*time.Hour
	default:
		rng = "24h"
	}
	now := time.Now()
	since := now.Add(-span)
	rows, err := s.st.db.Query(ctx, `SELECT agent, win, at, pct, account FROM usage_samples
		WHERE at >= $1 AND machine = $2 ORDER BY at`, since, s.st.Machine)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	by := map[string]*usageSeries{}
	var keys []string
	for rows.Next() {
		var agent, win string
		var p usagePoint
		if err := rows.Scan(&agent, &win, &p.T, &p.Pct, &p.Account); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		k := agent + "\x00" + win
		if by[k] == nil {
			by[k] = &usageSeries{Agent: agent, Win: win}
			keys = append(keys, k)
		}
		by[k].Points = append(by[k].Points, p)
	}
	sort.Strings(keys)
	series := []*usageSeries{}
	for _, k := range keys {
		x := by[k]
		if x.Peak = rng == "30d" && x.Win == "5 h"; x.Peak {
			x.Points = thinUsage(x.Points, 24*time.Hour, true, zoneOffset(now))
		} else {
			x.Points = thinUsage(x.Points, step, false, 0)
		}
		series = append(series, x)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"range": rng, "since": since, "until": now, "low_at": s.c().SwapAt,
		"every_min": int(usageEvery.Minutes()), "series": series})
}

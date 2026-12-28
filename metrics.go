package main

// Numbers for the Metrics page: how much the sessions worked, how much pushing it took,
// and how goals ended. Drawn from `samples` (one row per live session per minute) and
// `events`.

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

type actBucket struct {
	T        time.Time `json:"t"`
	Minutes  int       `json:"minutes"` // minutes with samples in this bucket; 0 = the supervisor was off
	Working  float64   `json:"working"`
	IdleGoal float64   `json:"idle_goal"`
	Waiting  float64   `json:"waiting"`
	Limited  float64   `json:"limited"`
	Idle     float64   `json:"idle"`
}

type pushBucket struct {
	T      time.Time `json:"t"`
	Nudges int       `json:"nudges"`
	Wakes  int       `json:"wakes"`
}

type sessionMetric struct {
	SessionID  string `json:"session_id"`
	Name       string `json:"name"`
	Machine    string `json:"machine"`
	Cwd        string `json:"cwd"`
	Agent      string `json:"agent"`
	WorkingMin int    `json:"working_min"`
	IdleGoal   int    `json:"idle_goal_min"`
	Nudges     int    `json:"nudges"`
	Wakes      int    `json:"wakes"`
	Done       int    `json:"done"`
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	ctx, db := r.Context(), s.st.db
	rng := r.URL.Query().Get("range")
	span, actStep, pushStep := 24*time.Hour, 30*time.Minute, time.Hour
	switch rng {
	case "7d":
		span, actStep, pushStep = 7*24*time.Hour, 3*time.Hour, 24*time.Hour
	case "30d":
		span, actStep, pushStep = 30*24*time.Hour, 12*time.Hour, 24*time.Hour
	default:
		rng = "24h"
	}
	now := time.Now()
	since := now.Add(-span)
	fail := func(err error) { http.Error(w, err.Error(), http.StatusServiceUnavailable) }

	// activity: average number of sessions in each state, per bucket
	step := int64(actStep.Seconds())
	found := map[int64]actBucket{}
	rows, err := db.Query(ctx, `SELECT (floor(extract(epoch FROM at) / $1::bigint))::bigint * $1::bigint,
		count(DISTINCT at),
		count(*) FILTER (WHERE status='busy'),
		count(*) FILTER (WHERE status='idle' AND has_goal),
		count(*) FILTER (WHERE status='waiting'),
		count(*) FILTER (WHERE status='limited'),
		count(*) FILTER (WHERE status='idle' AND NOT has_goal)
		FROM samples WHERE at >= $2 GROUP BY 1`, step, since)
	if err != nil {
		fail(err)
		return
	}
	for rows.Next() {
		var b int64
		var mins, busy, idleGoal, waiting, lim, idle int
		if err := rows.Scan(&b, &mins, &busy, &idleGoal, &waiting, &lim, &idle); err != nil {
			rows.Close()
			fail(err)
			return
		}
		m := float64(max(mins, 1))
		found[b] = actBucket{Minutes: mins, Working: float64(busy) / m, IdleGoal: float64(idleGoal) / m,
			Waiting: float64(waiting) / m, Limited: float64(lim) / m, Idle: float64(idle) / m}
	}
	rows.Close()
	activity := []actBucket{}
	for b := since.Unix() / step * step; b <= now.Unix(); b += step {
		x := found[b]
		x.T = time.Unix(b, 0)
		activity = append(activity, x)
	}

	// pushes, verdicts and checks come from the event log; bucketed in local time
	trunc := func(t time.Time) time.Time {
		t = t.Local()
		if pushStep >= 24*time.Hour {
			return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
		}
		return t.Truncate(time.Hour)
	}
	pmap := map[time.Time]*pushBucket{}
	pushes := []*pushBucket{}
	tmap := map[time.Time]*troubleBucket{} // what went wrong, on the same clock
	trouble := []*troubleBucket{}
	troubleAll := map[string]int{}
	for _, k := range troubleKinds {
		troubleAll[k] = 0
	}
	for t := trunc(since); !t.After(now); {
		b := &pushBucket{T: t}
		pmap[t] = b
		pushes = append(pushes, b)
		tb := &troubleBucket{T: t, V: map[string]int{}}
		tmap[t] = tb
		trouble = append(trouble, tb)
		if pushStep >= 24*time.Hour {
			t = t.AddDate(0, 0, 1)
		} else {
			t = t.Add(time.Hour)
		}
	}
	verdicts := map[string]int{"continue": 0, "done": 0, "waiting": 0, "needs_user": 0}
	per := map[string]*sessionMetric{}
	sm := func(id string) *sessionMetric {
		if per[id] == nil {
			per[id] = &sessionMetric{SessionID: id}
		}
		return per[id]
	}
	var nudges, wakes, checksPass, checksAll int
	rows, err = db.Query(ctx, `SELECT COALESCE(session_id,''), kind, detail, created_at FROM events
		WHERE kind IN ('nudge','wake','verdict','check','limited','stop_failure','dead','wake_failed','goal_stalled',
			'judge_error','restore_failed','restart_failed','telegram_failed') AND created_at >= $1`, since)
	if err != nil {
		fail(err)
		return
	}
	for rows.Next() {
		var sid, kind, detail string
		var at time.Time
		if err := rows.Scan(&sid, &kind, &detail, &at); err != nil {
			rows.Close()
			fail(err)
			return
		}
		switch kind {
		case "nudge":
			nudges++
			if b := pmap[trunc(at)]; b != nil {
				b.Nudges++
			}
			if sid != "" {
				sm(sid).Nudges++
			}
		case "wake":
			wakes++
			if b := pmap[trunc(at)]; b != nil {
				b.Wakes++
			}
			if sid != "" {
				sm(sid).Wakes++
			}
		case "verdict":
			v, _, _ := strings.Cut(detail, ":")
			if _, ok := verdicts[v]; ok {
				verdicts[v]++
			}
		case "check":
			checksAll++
			if strings.HasPrefix(detail, "pass") {
				checksPass++
			}
		default:
			if k := troubleKind(kind, detail); k != "" {
				troubleAll[k]++
				if b := tmap[trunc(at)]; b != nil {
					b.V[k]++
				}
			}
		}
	}
	rows.Close()

	// how goals ended in this window, and how long the finished ones took
	outcomes := map[string]int{"done": 0, "blocked": 0, "stalled": 0, "cancelled": 0, "active": 0}
	var doneMins []float64
	doneTimes, doneNudges := make([]int, len(doneMinEdges)+1), make([]int, len(doneNudgeEdges)+1)
	rows, err = db.Query(ctx, `SELECT session_id, status, extract(epoch FROM (updated_at - created_at)) / 60,
		CASE WHEN status='done' THEN (SELECT count(*) FROM events e WHERE e.session_id=goals.session_id AND e.kind='nudge'
			AND e.created_at BETWEEN goals.created_at AND goals.updated_at) ELSE 0 END
		FROM goals WHERE status IN ('active','paused') OR (status IN ('done','blocked','stalled','cancelled') AND updated_at >= $1)`, since)
	if err != nil {
		fail(err)
		return
	}
	for rows.Next() {
		var sid, status string
		var mins float64
		var pushed int
		if err := rows.Scan(&sid, &status, &mins, &pushed); err != nil {
			rows.Close()
			fail(err)
			return
		}
		if status == "paused" {
			status = "active" // on hold, and still open
		}
		outcomes[status]++
		if status == "done" {
			doneMins = append(doneMins, mins)
			doneTimes[bucketOf(doneMinEdges, mins)]++
			doneNudges[bucketOf(doneNudgeEdges, float64(pushed))]++
			sm(sid).Done++
		}
	}
	rows.Close()
	medianDone := median(doneMins)
	hours, err := s.workHours(ctx, since, now)
	if err != nil {
		fail(err)
		return
	}
	asks, err := s.askStats(ctx, since, now)
	if err != nil {
		fail(err)
		return
	}
	direct, err := s.st.directStats(ctx, since, now)
	if err != nil {
		fail(err)
		return
	}

	var workingMin, idleGoalMin int
	var first *time.Time
	rows, err = db.Query(ctx, `SELECT session_id, count(*) FILTER (WHERE status='busy'),
		count(*) FILTER (WHERE status='idle' AND has_goal), min(at)
		FROM samples WHERE at >= $1 GROUP BY 1`, since)
	if err != nil {
		fail(err)
		return
	}
	for rows.Next() {
		var sid string
		var busy, ig int
		var at time.Time
		if err := rows.Scan(&sid, &busy, &ig, &at); err != nil {
			rows.Close()
			fail(err)
			return
		}
		x := sm(sid)
		x.WorkingMin, x.IdleGoal = busy, ig
		workingMin += busy
		idleGoalMin += ig
		if first == nil || at.Before(*first) {
			t := at
			first = &t
		}
	}
	rows.Close()

	sessions := []*sessionMetric{}
	for id, x := range per {
		if x.WorkingMin+x.IdleGoal+x.Nudges+x.Wakes+x.Done == 0 {
			continue
		}
		if err := db.QueryRow(ctx, `SELECT name, machine, cwd, agent FROM sessions WHERE id=$1`, id).Scan(&x.Name, &x.Machine, &x.Cwd, &x.Agent); err != nil {
			continue
		}
		sessions = append(sessions, x)
	}
	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].WorkingMin != sessions[j].WorkingMin {
			return sessions[i].WorkingMin > sessions[j].WorkingMin
		}
		return sessions[i].Name < sessions[j].Name
	})

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{
		"range": rng, "since": since, "until": now, "first_sample": first,
		"activity_step_min": int(actStep.Minutes()), "push_step_hours": int(pushStep.Hours()),
		"activity": activity, "pushes": pushes, "verdicts": verdicts, "outcomes": outcomes, "sessions": sessions,
		"hours": hours, "trouble": trouble, "trouble_totals": troubleAll, "asks": asks, "direct": direct,
		"done_times": doneTimes, "done_nudges": doneNudges,
		"totals": map[string]any{
			"working_min": workingMin, "idle_goal_min": idleGoalMin, "nudges": nudges, "wakes": wakes,
			"goals_done": outcomes["done"], "median_done_min": medianDone,
			"checks_pass": checksPass, "checks": checksAll,
		},
	})
}

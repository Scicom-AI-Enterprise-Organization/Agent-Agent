package main

// The read behind the charts on the Resources page: who held what over the last week. Claims
// are deleted when they end, so past ones are put back together from the event log.

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

// resUse is one stretch in which one session held one resource.
type resUse struct {
	Resource  string    `json:"resource"`
	SessionID string    `json:"session_id"`
	Holder    string    `json:"holder"`
	Shared    bool      `json:"shared"`
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`   // when it ended; for an open claim, when it runs out
	Open      bool      `json:"open"` // held right now
}

type resEvent struct {
	sid, holder, kind, detail string
	at                        time.Time
}

var claimedRe = regexp.MustCompile(`^(.+?)( \(shared\))? until (\d\d-\d\d \d\d:\d\d)`)

// resUses replays claims and releases, oldest first. A claim made again while it is held extends
// it; one nobody released ended when its time ran out. The locks table has the last word on what
// is held now.
func resUses(evs []resEvent, locks []Lock, now time.Time) []resUse {
	open := map[string]*resUse{}
	out := []resUse{}
	end := func(k string, at time.Time) {
		u := open[k]
		delete(open, k)
		if u.To.After(at) {
			u.To = at
		}
		if u.To.After(u.From) {
			out = append(out, *u)
		}
	}
	key := func(sid, res string) string { return sid + "\x00" + strings.ToLower(res) }
	for _, e := range evs {
		if e.kind == "released" {
			res, why, ok := strings.Cut(e.detail, ": ")
			res = canonRes(res)
			if !ok || why == "stopped waiting" || strings.HasPrefix(why, "taken out of the line") {
				continue // it left a line: it never held it
			}
			if k := key(e.sid, res); open[k] != nil {
				end(k, e.at)
			}
			continue
		}
		m := claimedRe.FindStringSubmatch(e.detail)
		if m == nil {
			continue
		}
		m[1] = canonRes(m[1])
		at := e.at.In(now.Location())
		until, err := time.ParseInLocation("2006-01-02 15:04", at.Format("2006-")+m[3], now.Location())
		if err != nil {
			continue
		}
		if until.Before(at.Add(-time.Minute)) { // the log leaves the year out: a claim over new year
			until = until.AddDate(1, 0, 0)
		}
		k := key(e.sid, m[1])
		if u := open[k]; u != nil {
			if !u.To.Before(at) {
				u.To, u.Shared = until, m[2] != ""
				continue
			}
			end(k, u.To)
		}
		open[k] = &resUse{Resource: m[1], SessionID: e.sid, Holder: e.holder, Shared: m[2] != "", From: at, To: until}
	}
	for _, l := range locks {
		u := resUse{Resource: l.Resource, SessionID: l.SessionID, Holder: l.Holder, Shared: l.Shared, From: l.ClaimedAt, To: l.ExpiresAt, Open: true}
		if k := key(l.SessionID, l.Resource); open[k] != nil {
			if open[k].From.Before(u.From) {
				u.From = open[k].From
			}
			delete(open, k)
		}
		out = append(out, u)
	}
	for k := range open {
		end(k, now)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].From.Equal(out[j].From) {
			return out[i].From.Before(out[j].From)
		}
		return out[i].Resource+out[i].SessionID < out[j].Resource+out[j].SessionID
	})
	return out
}

func (st *Store) resourceUse(ctx context.Context, since, now time.Time) ([]resUse, error) {
	locks, err := st.Locks(ctx)
	if err != nil {
		return nil, err
	}
	// a claim lasts a week at most, so anything held inside the window was claimed after this
	rows, err := st.db.Query(ctx, `SELECT coalesce(e.session_id, ''), coalesce(s.name, ''), e.kind, e.detail, e.created_at
		FROM events e LEFT JOIN sessions s ON s.id = e.session_id
		WHERE e.kind IN ('claimed','released') AND e.created_at >= $1 ORDER BY e.id`, since.Add(-maxClaim))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var evs []resEvent
	for rows.Next() {
		var e resEvent
		if err := rows.Scan(&e.sid, &e.holder, &e.kind, &e.detail, &e.at); err != nil {
			return nil, err
		}
		evs = append(evs, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []resUse{}
	for _, u := range resUses(evs, locks, now) {
		if u.To.After(since) {
			out = append(out, u)
		}
	}
	return out, nil
}

// GET /api/resview : every claim held at some point in the last 7 days.
func (s *Server) handleResView(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	since := now.Add(-7 * 24 * time.Hour)
	uses, err := s.st.resourceUse(r.Context(), since, now)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"since": since, "until": now, "uses": uses})
}

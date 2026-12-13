package main

// The daily digest: what every session got done since yesterday, what is waiting on the
// human, and how much pushing it took. Built from the database, so it says only what
// happened.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

type DigestGoal struct {
	Text   string `json:"text"`
	Note   string `json:"note,omitempty"`
	Nudges int    `json:"nudges"`
}

type DigestSession struct {
	SessionID  string       `json:"session_id"`
	Name       string       `json:"name"`
	Machine    string       `json:"machine"`
	Status     string       `json:"status"`
	Done       []DigestGoal `json:"done"`
	Blocked    []DigestGoal `json:"blocked"`
	Stalled    []DigestGoal `json:"stalled"`
	Paused     []DigestGoal `json:"paused"`
	Active     *DigestGoal  `json:"active"`
	Progress   []string     `json:"progress"`
	Nudges     int          `json:"nudges"`
	Wakes      int          `json:"wakes"`
	WorkingMin int          `json:"working_min"`
	Messages   int          `json:"messages"`
}

type Digest struct {
	Day    string    `json:"day"`
	Since  time.Time `json:"since"`
	Until  time.Time `json:"until"`
	Totals struct {
		Done       int `json:"done"`
		Blocked    int `json:"blocked"`
		Stalled    int `json:"stalled"`
		Paused     int `json:"paused"`
		Active     int `json:"active"`
		Nudges     int `json:"nudges"`
		Wakes      int `json:"wakes"`
		WorkingMin int `json:"working_min"`
		Messages   int `json:"messages"`
	} `json:"totals"`
	Sessions []*DigestSession `json:"sessions"`
	Text     string           `json:"text"`
}

func (s *Server) buildDigest(ctx context.Context, since, until time.Time) (*Digest, error) {
	db := s.st.db
	d := &Digest{Day: until.Local().Format("2006-01-02"), Since: since, Until: until, Sessions: []*DigestSession{}}
	by := map[string]*DigestSession{}
	get := func(id string) *DigestSession {
		if x := by[id]; x != nil {
			return x
		}
		x := &DigestSession{SessionID: id, Done: []DigestGoal{}, Blocked: []DigestGoal{}, Stalled: []DigestGoal{}, Paused: []DigestGoal{}, Progress: []string{}}
		_ = db.QueryRow(ctx, `SELECT name, machine, status FROM sessions WHERE id=$1`, id).Scan(&x.Name, &x.Machine, &x.Status)
		by[id] = x
		return x
	}

	rows, err := db.Query(ctx, `SELECT session_id, text, status, nudges, note FROM goals
		WHERE status IN ('active','paused') OR (status IN ('done','blocked','stalled') AND updated_at >= $1 AND updated_at < $2)
		ORDER BY updated_at`, since, until)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid, text, status, note string
		var nudges int
		if err := rows.Scan(&sid, &text, &status, &nudges, &note); err != nil {
			rows.Close()
			return nil, err
		}
		lines := strings.Split(strings.TrimSpace(note), "\n")
		g := DigestGoal{Text: text, Nudges: nudges, Note: strings.TrimSpace(lines[len(lines)-1])}
		x := get(sid)
		switch status {
		case "done":
			x.Done = append(x.Done, g)
			d.Totals.Done++
		case "blocked":
			x.Blocked = append(x.Blocked, g)
			d.Totals.Blocked++
		case "stalled":
			x.Stalled = append(x.Stalled, g)
			d.Totals.Stalled++
		case "paused":
			g.Note = ""
			x.Paused = append(x.Paused, g)
			d.Totals.Paused++
		case "active":
			g.Note = ""
			x.Active = &g
			d.Totals.Active++
		}
	}
	rows.Close()

	rows, err = db.Query(ctx, `SELECT session_id, kind, count(*) FROM events
		WHERE session_id IS NOT NULL AND kind IN ('nudge','wake') AND created_at >= $1 AND created_at < $2
		GROUP BY 1,2`, since, until)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid, kind string
		var n int
		_ = rows.Scan(&sid, &kind, &n)
		if kind == "nudge" {
			get(sid).Nudges += n
			d.Totals.Nudges += n
		} else {
			get(sid).Wakes += n
			d.Totals.Wakes += n
		}
	}
	rows.Close()

	rows, err = db.Query(ctx, `SELECT session_id, count(*) FROM samples
		WHERE status='busy' AND at >= $1 AND at < $2 GROUP BY 1`, since, until)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid string
		var n int
		_ = rows.Scan(&sid, &n)
		if n >= 5 || by[sid] != nil { // a few stray minutes are not worth a line
			get(sid).WorkingMin = n
		}
		d.Totals.WorkingMin += n
	}
	rows.Close()

	rows, err = db.Query(ctx, `SELECT to_session, count(*) FROM messages
		WHERE created_at >= $1 AND created_at < $2 GROUP BY 1`, since, until)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid string
		var n int
		_ = rows.Scan(&sid, &n)
		if x := by[sid]; x != nil {
			x.Messages = n
		}
		d.Totals.Messages += n
	}
	rows.Close()

	rows, err = db.Query(ctx, `SELECT session_id, detail FROM events WHERE kind='progress'
		AND session_id IS NOT NULL AND created_at >= $1 AND created_at < $2 ORDER BY id DESC LIMIT 200`, since, until)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid, detail string
		_ = rows.Scan(&sid, &detail)
		if x := by[sid]; x != nil && len(x.Progress) < 3 {
			x.Progress = append(x.Progress, detail)
		}
	}
	rows.Close()

	for _, x := range by {
		if x.Name == "" {
			continue // the session was deleted
		}
		// an idle session with nothing to report stays out
		if len(x.Done)+len(x.Blocked)+len(x.Stalled)+len(x.Paused) == 0 && x.Active == nil && x.WorkingMin < 5 {
			continue
		}
		d.Sessions = append(d.Sessions, x)
	}
	rank := func(x *DigestSession) int {
		switch {
		case len(x.Blocked) > 0:
			return 0
		case len(x.Stalled) > 0:
			return 1
		case len(x.Done) > 0:
			return 2
		case x.Active != nil:
			return 3
		}
		return 4
	}
	sort.Slice(d.Sessions, func(i, j int) bool {
		if a, b := rank(d.Sessions[i]), rank(d.Sessions[j]); a != b {
			return a < b
		}
		return d.Sessions[i].Name < d.Sessions[j].Name
	})
	d.Text = d.render()
	return d, nil
}

func hm(min int) string {
	if min < 60 {
		return fmt.Sprintf("%d min", min)
	}
	if min%60 == 0 {
		return fmt.Sprintf("%d h", min/60)
	}
	return fmt.Sprintf("%d h %d min", min/60, min%60)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// render writes the digest as plain text (Telegram, the terminal).
func (d *Digest) render() string {
	var b strings.Builder
	t := d.Totals
	fmt.Fprintf(&b, "Agent-Agent · %s\n", d.Until.Local().Format("Mon 2 Jan"))
	parts := []string{plural(t.Done, "goal done", "goals done")}
	if t.Blocked > 0 {
		parts = append(parts, fmt.Sprintf("%d waiting on you", t.Blocked))
	}
	if t.Stalled > 0 {
		parts = append(parts, fmt.Sprintf("%d stalled", t.Stalled))
	}
	parts = append(parts, fmt.Sprintf("%d still going", t.Active))
	if t.Paused > 0 {
		parts = append(parts, fmt.Sprintf("%d paused", t.Paused))
	}
	parts = append(parts, plural(t.Nudges, "nudge", "nudges"))
	if t.WorkingMin > 0 {
		parts = append(parts, hm(t.WorkingMin)+" of agent work")
	}
	b.WriteString(strings.Join(parts, " · ") + "\n")
	if len(d.Sessions) == 0 {
		b.WriteString("\nNothing happened in the last 24 hours.\n")
		return b.String()
	}
	for _, x := range d.Sessions {
		b.WriteString("\n")
		for _, g := range x.Blocked {
			fmt.Fprintf(&b, "✋ %s needs you: %s\n", x.Name, orNone(g.Note))
		}
		for _, g := range x.Stalled {
			fmt.Fprintf(&b, "⚠️ %s stalled: %s (%s)\n", x.Name, head(g.Text, 120), orNone(g.Note))
		}
		for _, g := range x.Done {
			fmt.Fprintf(&b, "✅ %s: %s\n", x.Name, head(g.Text, 160))
			if g.Note != "" {
				fmt.Fprintf(&b, "   %s\n", head(g.Note, 200))
			}
		}
		for _, g := range x.Paused {
			fmt.Fprintf(&b, "⏸️ %s paused by you: %s\n", x.Name, head(g.Text, 140))
		}
		if x.Active != nil {
			line := fmt.Sprintf("▶️ %s: %s", x.Name, head(x.Active.Text, 140))
			var extra []string
			if x.WorkingMin > 0 {
				extra = append(extra, hm(x.WorkingMin)+" working")
			}
			if x.Nudges > 0 {
				extra = append(extra, plural(x.Nudges, "nudge", "nudges"))
			}
			if len(extra) > 0 {
				line += " (" + strings.Join(extra, ", ") + ")"
			}
			b.WriteString(line + "\n")
			if len(x.Progress) > 0 {
				fmt.Fprintf(&b, "   latest: %s\n", head(x.Progress[0], 200))
			}
		} else if len(x.Done)+len(x.Blocked)+len(x.Stalled)+len(x.Paused) == 0 {
			fmt.Fprintf(&b, "· %s: %s working, no goal\n", x.Name, hm(x.WorkingMin))
		}
	}
	return b.String()
}

// digestDue writes today's digest once the configured time has passed. With several
// supervisors on one database, whoever inserts the day's row first writes it.
func (s *Server) digestDue(ctx context.Context) {
	at := strings.TrimSpace(s.c().DigestAt)
	if at == "" {
		return
	}
	now := time.Now()
	clock, err := time.ParseInLocation("15:04", at, now.Location())
	if err != nil {
		return
	}
	due := time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location())
	if now.Before(due) || now.Sub(due) > 6*time.Hour { // do not send a morning digest at night
		return
	}
	day := now.Format("2006-01-02")
	tag, err := s.st.db.Exec(ctx, `INSERT INTO digests (day) VALUES ($1) ON CONFLICT (day) DO NOTHING`, day)
	if err != nil || tag.RowsAffected() == 0 {
		return
	}
	d, err := s.buildDigest(ctx, now.Add(-24*time.Hour), now)
	if err != nil {
		_ = s.st.Exec(ctx, `DELETE FROM digests WHERE day=$1`, day)
		return
	}
	body, _ := json.Marshal(d)
	_ = s.st.Exec(ctx, `UPDATE digests SET body=$2, text=$3 WHERE day=$1`, day, body, d.Text)
	s.st.Notify(ctx, "", "digest", "Daily digest", d.Text)
	s.st.Event(ctx, "", "digest", fmt.Sprintf("%d done, %d waiting on you, %d stalled", d.Totals.Done, d.Totals.Blocked, d.Totals.Stalled))
}

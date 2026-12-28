package main

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type sprintMove struct {
	id                           int64
	at                           time.Time
	status, title, owner, folder string
	by                           string // who made the move
}

type sprintOpen struct {
	Todo    int `json:"todo"`
	Doing   int `json:"doing"`
	Blocked int `json:"blocked"`
}

func (o *sprintOpen) add(status string) {
	switch status {
	case "todo":
		o.Todo++
	case "doing":
		o.Doing++
	case "blocked":
		o.Blocked++
	}
}

func (o sprintOpen) total() int { return o.Todo + o.Doing + o.Blocked }

func sprintIsOpen(status string) bool {
	return status == "todo" || status == "doing" || status == "blocked"
}

type sprintCounts struct {
	Added    int `json:"added"`
	Finished int `json:"finished"`
}

type sprintPeriod struct {
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	OpenAtStart int       `json:"open_at_start"`
	sprintCounts
}

type sprintSample struct {
	T time.Time `json:"t"`
	sprintOpen
	Done  int `json:"done"`
	Added int `json:"added"`
}

type sprintBucket struct {
	Label string `json:"label"`
	N     int    `json:"n"`
}

type sprintTimes struct {
	N         int     `json:"n"`
	MedianMin float64 `json:"median_min"`
}

type sprintLead struct {
	sprintTimes
	P85Min  float64        `json:"p85_min"`
	Buckets []sprintBucket `json:"buckets"`
}

type sprintSession struct {
	Name string `json:"name"`
	sprintOpen
	Finished int `json:"finished"`
}

type sprintProject struct {
	Folder      string `json:"folder"`
	OpenAtStart int    `json:"open_at_start"`
	sprintCounts
	Open          int     `json:"open"`
	MedianLeadMin float64 `json:"median_lead_min"`
	leads         []float64
}

type sprintCard struct {
	ID      int64   `json:"id"`
	Title   string  `json:"title"`
	Status  string  `json:"status"`
	Owner   string  `json:"owner"`
	Folder  string  `json:"folder"`
	Minutes float64 `json:"minutes"`
}

type sprintAnswer struct {
	Weeks int `json:"weeks"`
	sprintPeriod
	Now       time.Time       `json:"now"`
	StepHours int             `json:"step_hours"`
	Folder    string          `json:"folder"`
	Open      sprintOpen      `json:"open"`
	Removed   int             `json:"removed"`
	Reopened  int             `json:"reopened"`
	Prev      sprintCounts    `json:"prev"`
	Samples   []sprintSample  `json:"samples"`
	Sprints   []sprintPeriod  `json:"sprints"`
	Lead      sprintLead      `json:"lead"`
	Cycle     sprintTimes     `json:"cycle"`
	Sessions  []sprintSession `json:"sessions"`
	Projects  []sprintProject `json:"projects"`
	Oldest    []sprintCard    `json:"oldest"`
}

func sprintFolder(path string) string {
	if path == "" {
		return ""
	}
	return cmp.Or(strings.TrimRight(path, "/"), "/")
}

func sprintRange(now time.Time, weeks int, folder string) sprintAnswer {
	if weeks != 1 && weeks != 4 {
		weeks = 2
	}
	a := sprintAnswer{
		Weeks: weeks, Now: now, StepHours: weeks * 2, Folder: sprintFolder(folder),
		Sessions: []sprintSession{}, Projects: []sprintProject{}, Oldest: []sprintCard{},
	}
	daysSinceMonday := (now.Weekday() - time.Monday + 7) % 7
	end := localDay(now).AddDate(0, 0, 7-int(daysSinceMonday))
	for i := 5; i >= 0; i-- {
		e := end.AddDate(0, 0, -7*weeks*i)
		a.Sprints = append(a.Sprints, sprintPeriod{Start: e.AddDate(0, 0, -7*weeks), End: e})
	}
	a.sprintPeriod = a.Sprints[5]
	for t := a.Start; t.Before(now); t = t.Add(time.Duration(a.StepHours) * time.Hour) {
		a.Samples = append(a.Samples, sprintSample{T: t})
	}
	a.Samples = append(a.Samples, sprintSample{T: now})
	return a
}

// Sprint starts and samples are in time order. At a tie the last move wins.
func (a *sprintAnswer) sampleCard(card []sprintMove) bool {
	var m sprintMove
	advance := func(t time.Time) {
		for len(card) > 0 && !card[0].at.After(t) {
			m, card = card[0], card[1:]
		}
	}
	created := card[0].at
	for i := range a.Sprints {
		p := &a.Sprints[i]
		advance(p.Start)
		if sprintIsOpen(m.status) {
			p.OpenAtStart++
		}
	}
	openAtStart := sprintIsOpen(m.status)
	if len(card) == 0 && !openAtStart && m.at.Before(a.Start) {
		return false
	}
	for i := range a.Samples {
		b := &a.Samples[i]
		advance(b.T)
		b.add(m.status)
		if m.status == "done" && !m.at.Before(a.Start) {
			b.Done++
		}
		if !created.Before(a.Start) && !created.After(b.T) {
			b.Added++
		}
	}
	return openAtStart
}

func sprintLeadTimes(v []float64) sprintLead {
	l := sprintLead{sprintTimes: sprintTimes{len(v), median(v)}, P85Min: -1, Buckets: []sprintBucket{
		{"Under 15 min", 0}, {"15 to 60 min", 0}, {"1 to 4 h", 0}, {"4 to 24 h", 0},
		{"1 to 3 d", 0}, {"3 to 7 d", 0}, {"Over 7 d", 0},
	}}
	if len(v) > 0 {
		l.P85Min = v[(85*len(v)-1)/100] // median sorts v
	}
	for _, minutes := range v {
		i := bucketOf([]float64{15, 60, 240, 1440, 4320, 10080}, minutes)
		l.Buckets[i].N++
	}
	return l
}

// Moves arrive in card, time, id order. A card can finish more than once,
// but contributes just one lead and cycle time, up to its last finish.
func sprintReport(now time.Time, weeks int, folder string, moves []sprintMove) sprintAnswer {
	a := sprintRange(now, weeks, folder)
	first := a.End
	var leads, cycles []float64
	projects := map[string]*sprintProject{}
	sessions := map[string]*sprintSession{}
	session := func(name string) *sprintSession {
		if sessions[name] == nil {
			sessions[name] = &sprintSession{Name: name}
		}
		return sessions[name]
	}
	for i := 0; i < len(moves); {
		start := i
		for i < len(moves) && moves[i].id == moves[start].id {
			i++
		}
		card := moves[start:i]
		for len(card) > 0 && card[len(card)-1].at.After(now) {
			card = card[:len(card)-1]
		}
		if len(card) == 0 {
			continue
		}
		last := card[len(card)-1]
		path := sprintFolder(last.folder)
		if a.Folder != "" && path != a.Folder {
			continue
		}
		created := card[0].at
		if created.Before(first) {
			first = created
		}
		p := projects[path]
		if p == nil {
			p = &sprintProject{Folder: path}
			projects[path] = p
		}
		if a.sampleCard(card) {
			p.OpenAtStart++
		}
		if !created.Before(a.Start) {
			p.Added++
		}
		doing, finished := -1, -1
		period := 0
		for i, m := range card {
			prev := ""
			if i > 0 {
				prev = card[i-1].status
			}
			if m.status == "doing" && doing < 0 {
				doing = i
			}
			finish := m.status == "done" && prev != "done"
			for !m.at.Before(a.Sprints[period].End) {
				period++
			}
			s := &a.Sprints[period]
			if m.at.Before(s.Start) {
				continue
			}
			if i == 0 {
				s.Added++
			}
			if finish {
				s.Finished++
			}
			if m.at.Before(a.Start) {
				continue
			}
			switch {
			case finish:
				finished = i
				p.Finished++
				session(cmp.Or(m.owner, m.by)).Finished++ // nobody's card: whoever closed it
			case prev == "done" && sprintIsOpen(m.status):
				a.Reopened++
			case m.status == "removed" && sprintIsOpen(prev):
				a.Removed++
			}
		}
		if finished >= 0 {
			mins := card[finished].at.Sub(created).Minutes()
			leads = append(leads, mins)
			p.leads = append(p.leads, mins)
			if doing >= 0 && doing < finished {
				cycles = append(cycles, card[finished].at.Sub(card[doing].at).Minutes())
			}
		}
		if sprintIsOpen(last.status) {
			p.Open++
			session(last.owner).add(last.status)
			a.Oldest = append(a.Oldest, sprintCard{last.id, last.title, last.status, last.owner, path, now.Sub(created).Minutes()})
		}
	}
	a.sprintPeriod = a.Sprints[5]
	a.Prev = a.Sprints[4].sprintCounts
	a.Open = a.Samples[len(a.Samples)-1].sprintOpen
	for len(a.Sprints) > 1 && !a.Sprints[0].End.After(first) {
		a.Sprints = a.Sprints[1:]
	}
	a.Lead = sprintLeadTimes(leads)
	a.Cycle = sprintTimes{len(cycles), median(cycles)}
	a.rank(sessions, projects)
	return a
}

func (a *sprintAnswer) rank(sessions map[string]*sprintSession, projects map[string]*sprintProject) {
	for _, s := range sessions {
		a.Sessions = append(a.Sessions, *s)
	}
	slices.SortFunc(a.Sessions, func(x, y sprintSession) int {
		return cmp.Or(y.Finished-x.Finished, y.total()-x.total(), cmp.Compare(x.Name, y.Name))
	})
	a.Sessions = a.Sessions[:min(12, len(a.Sessions))]
	for _, p := range projects {
		if a.Folder == "" && p.OpenAtStart+p.Added+p.Finished+p.Open > 0 {
			p.MedianLeadMin = median(p.leads)
			a.Projects = append(a.Projects, *p)
		}
	}
	slices.SortFunc(a.Projects, func(x, y sprintProject) int {
		return cmp.Or(y.Open-x.Open, y.Finished-x.Finished, cmp.Compare(x.Folder, y.Folder))
	})
	slices.SortStableFunc(a.Oldest, func(x, y sprintCard) int { return cmp.Compare(y.Minutes, x.Minutes) })
	a.Oldest = a.Oldest[:min(5, len(a.Oldest))]
}

func (st *Store) sprintMoves(ctx context.Context, now time.Time) ([]sprintMove, error) {
	rows, err := st.db.Query(ctx, `WITH moves AS (
		SELECT id,task_id,at,to_status,title,folder,by_name FROM task_moves
		UNION ALL
		SELECT 0,t.id,t.updated_at,t.status,t.title,t.folder,t.by_name FROM tasks t
		WHERE t.status <> 'done' AND NOT EXISTS (SELECT 1 FROM task_moves WHERE task_id=t.id)
	)
		SELECT m.task_id,m.at,m.to_status,coalesce(t.title,m.title),coalesce(s.name,''),coalesce(t.folder,m.folder),m.by_name
		FROM moves m LEFT JOIN tasks t ON t.id=m.task_id LEFT JOIN sessions s ON s.id=t.session_id
		WHERE m.at <= $1 ORDER BY m.task_id,m.at,m.id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var moves []sprintMove
	for rows.Next() {
		var m sprintMove
		if err := rows.Scan(&m.id, &m.at, &m.status, &m.title, &m.owner, &m.folder, &m.by); err != nil {
			return nil, err
		}
		moves = append(moves, m)
	}
	return moves, rows.Err()
}

// GET /api/sprint?weeks=1|2|4&folder=...
func (s *Server) handleSprint(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, now := r.URL.Query(), time.Now()
	weeks, _ := strconv.Atoi(q.Get("weeks"))
	moves, err := s.st.sprintMoves(r.Context(), now)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, sprintReport(now, weeks, q.Get("folder"), moves))
}

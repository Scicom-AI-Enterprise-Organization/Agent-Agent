package main

// What the dashboard can learn from changes in transcripts, GPU readings, cards and rules.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- transcript readings ----

type tokenCounts struct {
	Input  int64 `json:"input"`
	Cached int64 `json:"cached"`
	Write  int64 `json:"cache_write"`
	Output int64 `json:"output"`
}

func (c *tokenCounts) add(d tokenCounts) {
	c.Input += d.Input
	c.Cached += d.Cached
	c.Write += d.Write
	c.Output += d.Output
}

type tokenReading struct {
	tokenCounts
	model       string
	ctx, window int64
}

type tokenFile struct {
	size, offset int64 // a line still being written starts at offset
}

type tokenTail struct {
	tokenReading
	saved     tokenReading
	loaded    bool
	files     map[string]tokenFile
	seen      map[string]bool // one Claude message can span lines, even across readings
	compacted []time.Time
}

type tokenWatch struct {
	mu       sync.Mutex
	sessions map[string]*tokenTail
}

func (t *tokenTail) claudeLine(line []byte, main bool) {
	if !bytes.Contains(line, []byte(`"usage"`)) {
		return
	}
	var e struct {
		Type        string
		IsSidechain bool
		Message     struct {
			ID, Model string
			Usage     *struct {
				Input  int64 `json:"input_tokens"`
				Read   int64 `json:"cache_read_input_tokens"`
				Write  int64 `json:"cache_creation_input_tokens"`
				Output int64 `json:"output_tokens"`
			}
		}
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "assistant" {
		return
	}
	m, u := e.Message, e.Message.Usage
	if u == nil || m.ID == "" || strings.HasPrefix(m.Model, "<") {
		return
	}
	if main && !e.IsSidechain {
		t.ctx, t.model = u.Input+u.Read+u.Write, m.Model
	}
	if t.seen == nil {
		t.seen = map[string]bool{}
	}
	if !t.seen[m.ID] {
		t.seen[m.ID] = true
		t.add(tokenCounts{u.Input, u.Read, u.Write, u.Output})
	}
}

type rolloutUsage struct {
	Input  int64 `json:"input_tokens"`
	Cached int64 `json:"cached_input_tokens"`
	Write  int64 `json:"cache_write_input_tokens"`
	Output int64 `json:"output_tokens"`
	Total  int64 `json:"total_tokens"`
}

func (t *tokenTail) codexLine(line []byte) {
	if !bytes.Contains(line, []byte(`"token_count"`)) && !bytes.Contains(line, []byte(`"turn_context"`)) && !bytes.Contains(line, []byte(`"compacted"`)) {
		return
	}
	var e struct {
		Type      string
		Timestamp time.Time
		Payload   struct {
			Type, Model string
			Info        *struct {
				Total  *rolloutUsage `json:"total_token_usage"`
				Last   rolloutUsage  `json:"last_token_usage"`
				Window int64         `json:"model_context_window"`
			}
		}
	}
	if json.Unmarshal(line, &e) != nil {
		return
	}
	switch e.Type {
	case "turn_context":
		t.model = e.Payload.Model
	case "compacted":
		if !e.Timestamp.IsZero() {
			t.compacted = append(t.compacted, e.Timestamp)
		}
	case "event_msg":
		i := e.Payload.Info
		if e.Payload.Type != "token_count" || i == nil || i.Total == nil {
			return
		}
		// Codex includes cache hits in input. Its totals already span compactions.
		u := i.Total
		t.tokenCounts = tokenCounts{max(0, u.Input-u.Cached), u.Cached, u.Write, u.Output}
		t.ctx, t.window = i.Last.Total, i.Window
		if t.ctx == 0 {
			t.ctx = i.Last.Input + i.Last.Output
		}
	}
}

// codexTail: how much of a Codex log is read the first time. Logs of 10 GB are common, and its
// totals are running ones: the newest says it all.
const codexTail = 8 << 20

// tail reads only complete lines in the file as it stood at stat time. A rewrite can
// repeat old messages, so keep the Claude ids across rewrites and across subagents.
func (t *tokenTail) tail(ctx context.Context, path string, codex, main bool) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	pos := t.files[path]
	if fi.Size() == pos.size {
		return nil
	}
	if fi.Size() < pos.size {
		pos.offset = 0
	}
	if codex && pos.offset == 0 {
		pos.offset = max(0, fi.Size()-codexTail) // most likely inside a line, which then does not parse and is passed over
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := io.NewSectionReader(f, pos.offset, fi.Size()-pos.offset)
	err = eachLine(r, func(line []byte) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if line[len(line)-1] != '\n' {
			return nil
		}
		if codex {
			t.codexLine(line)
		} else {
			t.claudeLine(line, main)
		}
		pos.offset += int64(len(line))
		return nil
	})
	if err == nil {
		if t.files == nil {
			t.files = map[string]tokenFile{}
		}
		pos.size = fi.Size()
		t.files[path] = pos
	}
	return err
}

func (t *tokenTail) read(ctx context.Context, path string, codex bool) error {
	if err := t.tail(ctx, path, codex, true); err != nil || codex {
		return err
	}
	// The subagents of x.jsonl live under x/subagents. List them even when
	// the main transcript didn't grow.
	dir := filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents")
	files, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, f := range files {
		if !f.IsDir() && strings.HasPrefix(f.Name(), "agent-") && strings.HasSuffix(f.Name(), ".jsonl") {
			_ = t.tail(ctx, filepath.Join(dir, f.Name()), false, false)
		}
	}
	return ctx.Err()
}

func (s *Server) recordTokens(ctx context.Context, t *tokenTail, sess Session, at time.Time) {
	if err := t.read(ctx, sess.Transcript, sess.Agent == "codex"); err != nil {
		return
	}
	for len(t.compacted) > 0 {
		if err := s.st.Exec(ctx, `INSERT INTO events (session_id,kind,detail,created_at)
			VALUES ($1,'compacted','codex',$2) ON CONFLICT DO NOTHING`, sess.ID, t.compacted[0]); err != nil {
			return
		}
		t.compacted = t.compacted[1:]
	}
	if t.tokenCounts == (tokenCounts{}) {
		return
	}
	if !t.loaded {
		// A restart alone is not a new point on the chart.
		v := &t.saved
		err := s.st.db.QueryRow(ctx, `SELECT input,cached,cache_write,output,model,ctx,ctx_max
			FROM token_samples WHERE session_id=$1 ORDER BY at DESC LIMIT 1`, sess.ID).
			Scan(&v.Input, &v.Cached, &v.Write, &v.Output, &v.model, &v.ctx, &v.window)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return
		}
		t.loaded = true
	}
	if t.model == "" { // named at the start of a turn, before what was read
		t.model = t.saved.model
	}
	if t.tokenReading == t.saved {
		return
	}
	if err := s.st.Exec(ctx, `INSERT INTO token_samples (at,session_id,machine,agent,model,input,cached,cache_write,output,ctx,ctx_max)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT (session_id,at) DO UPDATE SET
		model=excluded.model,input=excluded.input,cached=excluded.cached,cache_write=excluded.cache_write,
		output=excluded.output,ctx=excluded.ctx,ctx_max=excluded.ctx_max`,
		at, sess.ID, s.st.Machine, sess.Agent, t.model, t.Input, t.Cached, t.Write, t.Output, t.ctx, t.window); err == nil {
		t.saved = t.tokenReading
	}
}

// The first pass may read several large files. Limit the number open at once and
// let a slow pass finish before starting another. The sweep never waits for it.
func (s *Server) sampleTokens(ctx context.Context, alive []*Session) {
	w := &s.store.tokens
	if !w.mu.TryLock() {
		return
	}
	at := time.Now().Truncate(time.Minute)
	list := make([]Session, 0, len(alive))
	for _, sess := range alive {
		if sess.Transcript != "" {
			list = append(list, *sess)
		}
	}
	go func() {
		defer w.mu.Unlock()
		next := map[string]*tokenTail{}
		var wg sync.WaitGroup
		sem := make(chan struct{}, 3)
		for _, sess := range list {
			t := w.sessions[sess.ID]
			if t == nil {
				t = &tokenTail{}
			}
			next[sess.ID] = t
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				s.recordTokens(ctx, t, sess, at)
			})
		}
		wg.Wait()
		w.sessions = next // forget sessions that closed
	}()
}

// ---- GPU readings ----

const gpuEvery = 5 * time.Minute

func claimedBoxes(locks []Lock, now time.Time) map[string][]Lock {
	out := map[string][]Lock{}
	for _, l := range locks {
		box, part, ids := resParts(l.Resource)
		if box != "" && (part == "" || len(ids) > 0) && l.ExpiresAt.After(now) {
			out[box] = append(out[box], l)
		}
	}
	return out
}

func gpuHolder(locks []Lock, box string, gpu int) string {
	id := box + ":" + strconv.Itoa(gpu)
	for _, l := range locks {
		if clash(l.Resource, id) {
			return l.Holder
		}
	}
	return ""
}

func (s *Server) sampleGPUs(ctx context.Context) {
	g := &s.gpus
	if !g.sampling.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer g.sampling.Store(false)
		now := time.Now()
		at := now.Truncate(gpuEvery)
		if !at.After(g.sampled) {
			return
		}
		g.mu.Lock()
		boxes := g.boxes // loadBoxes replaces the list in one go
		g.mu.Unlock()
		if len(boxes) == 0 {
			return
		}
		locks, err := s.st.locks(ctx)
		if err != nil {
			return
		}
		byBox := claimedBoxes(locks, now)
		for _, box := range boxes {
			claims := byBox[box.Name]
			if len(claims) == 0 || len(box.SSH) == 0 {
				continue
			}
			g.sampled = at // only once something was claimed: a claim made later in these five minutes is still read
			for _, b := range s.gpuStates(30*time.Second, box.Name) {
				if b.Err != "" || b.At.Before(now.Add(-gpuFresh)) {
					continue
				}
				for _, gpu := range b.GPUs {
					_ = s.st.Exec(ctx, `INSERT INTO gpu_samples (at,box,gpu,util,mem_used,mem_total,holder)
						VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`,
						at, b.Box, gpu.ID, gpu.Util, gpu.Used, gpu.Total, gpuHolder(claims, b.Box, gpu.ID))
				}
			}
		}
	}()
}

// ---- local hours and days ----

type historySpan struct {
	name, step string
	now        time.Time
	starts     []time.Time
}

func localDay(at time.Time) time.Time {
	y, m, d := at.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, at.Location())
}

func historyRange(name string, now time.Time) historySpan {
	n, step := 7, "day"
	switch name {
	case "7d":
	case "30d":
		n = 30
	default:
		name, n, step = "24h", 24, "hour"
	}
	starts := make([]time.Time, n)
	// Count calendar days across clock changes. A repeated hour gets two buckets.
	hour := now.Add(-time.Duration(now.Minute())*time.Minute - time.Duration(now.Second())*time.Second - time.Duration(now.Nanosecond()))
	for i := range starts {
		if step == "day" {
			starts[i] = localDay(now).AddDate(0, 0, i+1-n)
		} else {
			starts[i] = hour.Add(time.Duration(i+1-n) * time.Hour)
		}
	}
	return historySpan{name, step, now, starts}
}

func (h historySpan) bucket(at time.Time) int {
	return sort.Search(len(h.starts), func(i int) bool { return h.starts[i].After(at) }) - 1
}

// ---- tokens used and how full the context got ----

type tokenBucket struct {
	T      time.Time   `json:"t"`
	Claude tokenCounts `json:"claude"`
	Codex  tokenCounts `json:"codex"`
}

type historySession struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Agent       string `json:"agent"`
	Compactions int    `json:"compactions"`
}

type tokenSession struct {
	historySession
	Cwd   string `json:"cwd"`
	Model string `json:"model"`
	tokenCounts
}

// Pct is 0 when the window is not known (Claude Code does not write it down): Tokens still says how full it got.
type contextPoint struct {
	T      time.Time `json:"t"`
	Pct    float64   `json:"pct"`
	Tokens int64     `json:"tokens"`
}

type contextSession struct {
	historySession
	Max        int64          `json:"max"`
	Peak       float64        `json:"peak"`
	PeakTokens int64          `json:"peak_tokens"`
	Points     []contextPoint `json:"points"`
}

type sessionReadings struct {
	tokens  tokenSession
	context contextSession
	prev    tokenCounts
	hasPrev bool
}

func (c tokenCounts) since(p tokenCounts) tokenCounts {
	return tokenCounts{max(0, c.Input-p.Input), max(0, c.Cached-p.Cached), max(0, c.Write-p.Write), max(0, c.Output-p.Output)}
}

// The last reading before the range gives the first difference. If sampling began
// late, don't charge an older session's whole lifetime to the first bucket.
func (v *sessionReadings) sample(b *tokenBucket, r tokenReading, newSession bool) {
	if b != nil {
		d := r.since(v.prev)
		if !v.hasPrev && !newSession {
			d = tokenCounts{}
		}
		v.tokens.add(d)
		if v.tokens.Agent == "codex" {
			b.Codex.add(d)
		} else {
			b.Claude.add(d)
		}
		c := &v.context
		pct := 0.0
		if r.window > 0 {
			pct = float64(r.ctx) / float64(r.window)
		}
		c.Peak, c.PeakTokens = max(c.Peak, pct), max(c.PeakTokens, r.ctx)
		n := len(c.Points)
		if n == 0 || !c.Points[n-1].T.Equal(b.T) {
			c.Points = append(c.Points, contextPoint{b.T, pct, r.ctx})
		} else {
			c.Points[n-1].Pct, c.Points[n-1].Tokens = max(c.Points[n-1].Pct, pct), max(c.Points[n-1].Tokens, r.ctx)
		}
	}
	v.prev, v.hasPrev = r.tokenCounts, true
	v.tokens.Model, v.context.Max = r.model, r.window
}

func (c tokenCounts) weight() int64 { return c.Input + c.Write + c.Output }

func topSessions(by map[string]*sessionReadings) ([]tokenSession, []contextSession) {
	tokens, contexts := []tokenSession{}, []contextSession{}
	for _, v := range by {
		if len(v.context.Points) == 0 && v.tokens.Compactions == 0 {
			continue
		}
		v.context.historySession = v.tokens.historySession
		if v.context.Points == nil {
			v.context.Points = []contextPoint{}
		}
		if v.tokens.tokenCounts != (tokenCounts{}) { // one that only compacted used nothing we read
			tokens = append(tokens, v.tokens)
		}
		contexts = append(contexts, v.context)
	}
	sort.Slice(tokens, func(i, j int) bool {
		a, b := tokens[i], tokens[j]
		if a.weight() != b.weight() {
			return a.weight() > b.weight()
		}
		return a.ID < b.ID
	})
	sort.Slice(contexts, func(i, j int) bool {
		a, b := contexts[i], contexts[j]
		if a.Compactions != b.Compactions {
			return a.Compactions > b.Compactions
		}
		if a.PeakTokens != b.PeakTokens {
			return a.PeakTokens > b.PeakTokens
		}
		return a.ID < b.ID
	})
	return tokens[:min(len(tokens), 30)], contexts[:min(len(contexts), 8)]
}

func (st *Store) tokenHistory(ctx context.Context, h historySpan) ([]tokenBucket, []tokenSession, []contextSession, error) {
	buckets := make([]tokenBucket, len(h.starts))
	for i, t := range h.starts {
		buckets[i].T = t
	}
	by := map[string]*sessionReadings{}
	// Include compactions even when the next token reading hasn't arrived yet.
	rows, err := st.db.Query(ctx, `SELECT s.id,s.name,s.agent,s.cwd,count(*)
		FROM events e JOIN sessions s ON s.id=e.session_id
		WHERE e.created_at BETWEEN $1 AND $2 AND ((s.agent='claude' AND e.kind='start' AND e.detail='compact')
			OR (e.kind='compacted' AND e.detail='codex'))
		GROUP BY s.id`, h.starts[0], h.now)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v := &sessionReadings{}
		t := &v.tokens
		if err := rows.Scan(&t.ID, &t.Name, &t.Agent, &t.Cwd, &t.Compactions); err != nil {
			return nil, nil, nil, err
		}
		by[t.ID] = v
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	// Look up one baseline per active session by primary key. A short range
	// shouldn't have to sort all forty days of earlier samples.
	rows, err = st.db.Query(ctx, `WITH active AS (
		SELECT DISTINCT session_id FROM token_samples WHERE at BETWEEN $1 AND $2
	), readings AS (
		SELECT * FROM token_samples WHERE at BETWEEN $1 AND $2
		UNION ALL
		SELECT prev.* FROM active a CROSS JOIN LATERAL (
			SELECT * FROM token_samples WHERE session_id=a.session_id AND at < $1 ORDER BY at DESC LIMIT 1
		) prev
	)
	SELECT t.session_id,coalesce(s.name,''),t.agent,coalesce(s.cwd,''),coalesce(s.created_at >= $1,false),
		t.at,t.model,t.input,t.cached,t.cache_write,t.output,t.ctx,t.ctx_max
	FROM readings t LEFT JOIN sessions s ON s.id=t.session_id ORDER BY t.session_id,t.at`, h.starts[0], h.now)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t tokenSession
		var r tokenReading
		var at time.Time
		var fresh bool
		if err := rows.Scan(&t.ID, &t.Name, &t.Agent, &t.Cwd, &fresh, &at, &r.model, &r.Input, &r.Cached, &r.Write, &r.Output, &r.ctx, &r.window); err != nil {
			return nil, nil, nil, err
		}
		v := by[t.ID]
		if v == nil {
			v = &sessionReadings{tokens: t}
			by[t.ID] = v
		}
		var b *tokenBucket
		if i := h.bucket(at); i >= 0 {
			b = &buckets[i]
		}
		v.sample(b, r, fresh)
	}
	tokens, contexts := topSessions(by)
	return buckets, tokens, contexts, rows.Err()
}

// ---- GPU use and idle claims ----

type gpuCell struct {
	T      time.Time `json:"t"`
	Util   float64   `json:"util"`
	Mem    float64   `json:"mem"`
	Holder string    `json:"holder"`
}

type gpuLine struct {
	GPU   int       `json:"gpu"`
	Cells []gpuCell `json:"cells"`
}

type gpuSeries struct {
	Box  string    `json:"box"`
	GPUs []gpuLine `json:"gpus"`
}

type gpuHours struct {
	Holder  string  `json:"holder"`
	Box     string  `json:"box"`
	Claimed float64 `json:"claimed_hours"`
	Idle    float64 `json:"idle_hours"`
}

type gpuHistory struct {
	Boxes  []gpuSeries `json:"boxes"`
	Claims []gpuHours  `json:"claims"`
}

type gpuReadings struct {
	gpuHistory
	holders map[string]int
	n       int
	claims  map[string]int
}

// Readings come in box, GPU, time order. Only the current cell needs holder counts.
func (g *gpuReadings) sample(box string, gpu int, at time.Time, util, used, total int, holder string) {
	if len(g.Boxes) == 0 || g.Boxes[len(g.Boxes)-1].Box != box {
		g.Boxes = append(g.Boxes, gpuSeries{Box: box})
		g.claims = map[string]int{}
	}
	b := &g.Boxes[len(g.Boxes)-1]
	if len(b.GPUs) == 0 || b.GPUs[len(b.GPUs)-1].GPU != gpu {
		b.GPUs = append(b.GPUs, gpuLine{GPU: gpu})
	}
	l := &b.GPUs[len(b.GPUs)-1]
	if len(l.Cells) == 0 || !l.Cells[len(l.Cells)-1].T.Equal(at) {
		l.Cells = append(l.Cells, gpuCell{T: at})
		g.holders, g.n = map[string]int{}, 0
	}
	c := &l.Cells[len(l.Cells)-1]
	mem := float64(used) / float64(max(total, 1))
	g.n++
	c.Util += (float64(util) - c.Util) / float64(g.n)
	c.Mem += (mem - c.Mem) / float64(g.n)
	g.holders[holder]++
	if g.holders[holder] > g.holders[c.Holder] || g.n == 1 {
		c.Holder = holder
	}
	if holder == "" {
		return
	}
	i, ok := g.claims[holder]
	if !ok {
		i = len(g.Claims)
		g.claims[holder] = i
		g.Claims = append(g.Claims, gpuHours{Box: box, Holder: holder})
	}
	g.Claims[i].Claimed += gpuEvery.Hours()
	if util < 5 && total > 0 && mem < 0.05 {
		g.Claims[i].Idle += gpuEvery.Hours()
	}
}

func (st *Store) gpuHistory(ctx context.Context, h historySpan) (gpuHistory, error) {
	rows, err := st.db.Query(ctx, `SELECT box,gpu,at,util,mem_used,mem_total,holder FROM gpu_samples
		WHERE at BETWEEN $1 AND $2 ORDER BY box,gpu,at`, h.starts[0], h.now)
	if err != nil {
		return gpuHistory{}, err
	}
	defer rows.Close()
	g := gpuReadings{gpuHistory: gpuHistory{[]gpuSeries{}, []gpuHours{}}}
	for rows.Next() {
		var box, holder string
		var gpu, util, used, total int
		var at time.Time
		if err := rows.Scan(&box, &gpu, &at, &util, &used, &total, &holder); err != nil {
			return gpuHistory{}, err
		}
		g.sample(box, gpu, h.starts[h.bucket(at)], util, used, total, holder)
	}
	return g.gpuHistory, rows.Err()
}

// ---- time in each column ----

type cardMove struct {
	id                   int64
	at                   time.Time
	status, title, owner string
}

type columnTime struct {
	Status string  `json:"status"`
	Median float64 `json:"median_min"`
	N      int     `json:"n"`
}

type cardStay struct {
	ID      int64   `json:"id"`
	Title   string  `json:"title"`
	Status  string  `json:"status"`
	Owner   string  `json:"owner"`
	Minutes float64 `json:"minutes"`
	Open    bool    `json:"open"`
}

type cardBucket struct {
	T       time.Time `json:"t"`
	Todo    int       `json:"todo"`
	Doing   int       `json:"doing"`
	Blocked int       `json:"blocked"`
	Done    int       `json:"done"`
}

type cardHistory struct {
	Columns []columnTime `json:"columns"`
	Longest []cardStay   `json:"longest"`
	Buckets []cardBucket `json:"buckets"`
}

// A stay lasts up to the next move of the same card, including a removal. Count
// its full length even when it began before the range. Moves are in card, time order.
func cardStays(h historySpan, moves []cardMove) cardHistory {
	out := cardHistory{Longest: []cardStay{}, Buckets: make([]cardBucket, len(h.starts))}
	for i, t := range h.starts {
		out.Buckets[i].T = t
	}
	ended := map[string][]float64{}
	for i, m := range moves {
		if m.status == "removed" {
			continue
		}
		end, limit := h.now, len(h.starts)
		open := i+1 == len(moves) || moves[i+1].id != m.id
		if !open {
			end = moves[i+1].at
			if end.Before(h.starts[0]) {
				continue
			}
			limit = h.bucket(end)
		}
		first := h.bucket(m.at)
		if m.status == "done" && first < 0 {
			continue
		}
		for j := max(first, 0); j < limit; j++ {
			b := &out.Buckets[j]
			switch m.status {
			case "todo":
				b.Todo++
			case "doing":
				b.Doing++
			case "blocked":
				b.Blocked++
			case "done":
				b.Done++
			}
		}
		mins := end.Sub(m.at).Minutes()
		if !open {
			ended[m.status] = append(ended[m.status], mins)
		}
		if m.status == "doing" || m.status == "blocked" {
			out.Longest = append(out.Longest, cardStay{m.id, m.title, m.status, m.owner, mins, open})
		}
	}
	for _, status := range []string{"todo", "doing", "blocked"} {
		v := ended[status]
		out.Columns = append(out.Columns, columnTime{status, max(0, median(v)), len(v)})
	}
	sort.SliceStable(out.Longest, func(i, j int) bool { return out.Longest[i].Minutes > out.Longest[j].Minutes })
	out.Longest = out.Longest[:min(10, len(out.Longest))]
	return out
}

func (st *Store) cardHistory(ctx context.Context, h historySpan) (cardHistory, error) {
	// An open card can outlive its last recorded move. Use the same fallback as Task.Since.
	rows, err := st.db.Query(ctx, `WITH moves AS (
		SELECT id,task_id,at,to_status,title FROM task_moves
		UNION ALL
		SELECT 0,t.id,t.updated_at,t.status,t.title FROM tasks t
		WHERE t.status <> 'done' AND NOT EXISTS (SELECT 1 FROM task_moves WHERE task_id=t.id)
	)
		SELECT m.task_id,m.at,m.to_status,coalesce(t.title,m.title),coalesce(s.name,'')
		FROM moves m LEFT JOIN tasks t ON t.id=m.task_id LEFT JOIN sessions s ON s.id=t.session_id
		WHERE m.at <= $1 ORDER BY m.task_id,m.at,m.id`, h.now)
	if err != nil {
		return cardHistory{}, err
	}
	defer rows.Close()
	var moves []cardMove
	for rows.Next() {
		var m cardMove
		if err := rows.Scan(&m.id, &m.at, &m.status, &m.title, &m.owner); err != nil {
			return cardHistory{}, err
		}
		moves = append(moves, m)
	}
	return cardStays(h, moves), rows.Err()
}

// ---- newest verdict per session each local day ----

type verdictDay struct {
	T       time.Time `json:"t"`
	OK      int       `json:"ok"`
	Broken  int       `json:"broken"`
	Unknown int       `json:"unknown"`
	seen    map[string]bool
}

type ruleHistory struct {
	ID   int64        `json:"id"`
	Text string       `json:"text"`
	Days []verdictDay `json:"days"`
}

// checkRules writes followed (ok), broken (broken), none and unsure (both unknown).
func (d *verdictDay) count(sid, verdict string) {
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	if d.seen[sid] {
		return
	} // newest first
	d.seen[sid] = true
	switch verdict {
	case "followed":
		d.OK++
	case "broken":
		d.Broken++
	default:
		d.Unknown++
	}
}

func (st *Store) ruleHistory(ctx context.Context, h historySpan) ([]ruleHistory, error) {
	rows, err := st.db.Query(ctx, `SELECT r.id,r.text,v.at,coalesce(v.session_id,''),coalesce(v.verdict,'')
		FROM rules r LEFT JOIN rule_verdicts v ON v.rule_id=r.id AND v.at BETWEEN $1 AND $2
		ORDER BY r.id,v.at DESC`, h.starts[0], h.now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ruleHistory{}
	for rows.Next() {
		var id int64
		var text, sid, verdict string
		var at *time.Time
		if err := rows.Scan(&id, &text, &at, &sid, &verdict); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != id {
			r := ruleHistory{ID: id, Text: text, Days: []verdictDay{}}
			for day := localDay(h.starts[0]); !day.After(h.now); day = day.AddDate(0, 0, 1) {
				r.Days = append(r.Days, verdictDay{T: day})
			}
			out = append(out, r)
		}
		if at == nil {
			continue
		}
		days := out[len(out)-1].Days
		i := sort.Search(len(days), func(i int) bool { return days[i].T.After(*at) }) - 1
		days[i].count(sid, verdict)
	}
	return out, rows.Err()
}

// GET /api/history?range=24h|7d|30d
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	ctx, h := r.Context(), historyRange(r.URL.Query().Get("range"), time.Now())
	fail := func(err error) { http.Error(w, err.Error(), http.StatusServiceUnavailable) }
	buckets, tokens, contexts, err := s.st.tokenHistory(ctx, h)
	if err != nil {
		fail(err)
		return
	}
	gpus, err := s.st.gpuHistory(ctx, h)
	if err != nil {
		fail(err)
		return
	}
	cards, err := s.st.cardHistory(ctx, h)
	if err != nil {
		fail(err)
		return
	}
	rules, err := s.st.ruleHistory(ctx, h)
	if err != nil {
		fail(err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{
		"range": h.name, "step": h.step,
		"tokens":  map[string]any{"buckets": buckets, "sessions": tokens},
		"context": map[string]any{"sessions": contexts},
		"gpus":    gpus, "cards": cards, "rules": map[string]any{"rules": rules},
	})
}

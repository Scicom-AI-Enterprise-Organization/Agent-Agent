package main

// What the map on the Sessions page shows on each tile, beside what /api/state already says: the
// session's last three hours in five-minute steps, since when it has been working, and what it is
// doing right now.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	pulseStep  = 5 * time.Minute
	pulseSteps = 36 // three hours
)

type pulseJSON struct {
	Bar   string     `json:"bar"`             // a character per step: 0-9 = how much of it was spent working, h = held (permission, usage limit), . = not running
	Since *time.Time `json:"since,omitempty"` // working without a break since; missing when that is longer than the bar
	Doing string     `json:"doing,omitempty"`
	Ctx   int        `json:"ctx,omitempty"` // tokens in its context at its last turn
}

// pulseChar turns the one-minute samples of one step into its character.
func pulseChar(busy, held, all int) byte {
	switch {
	case all == 0:
		return '.'
	case held > 0 && held >= busy:
		return 'h'
	case busy == 0:
		return '0'
	}
	return byte('0' + max(1, min(9, busy*9/all)))
}

// workingSince: a working session's last minute at rest, or its first minute when it has worked
// since it started. nil when it was already at work where the bar begins.
func workingSince(bar string, first, rested *time.Time, now time.Time) *time.Time {
	switch {
	case rested != nil:
		return rested
	case first == nil: // so new that there is no sample yet
		return &now
	case strings.HasPrefix(bar, "."):
		return first
	}
	return nil
}

// GET /api/pulse : every session that is running.
func (s *Server) handlePulse(w http.ResponseWriter, r *http.Request) {
	ctx, db := r.Context(), s.st.db
	fail := func(err error) { http.Error(w, err.Error(), http.StatusServiceUnavailable) }
	until := time.Now().Truncate(pulseStep).Add(pulseStep)
	from := until.Add(-pulseStep * pulseSteps)

	srows, err := db.Query(ctx, `SELECT `+sessionCols+` FROM sessions WHERE status NOT IN ('ended','dead')`)
	if err != nil {
		fail(err)
		return
	}
	var list []*Session
	for srows.Next() {
		x, err := scanSession(srows)
		if err != nil {
			srows.Close()
			fail(err)
			return
		}
		list = append(list, x)
	}
	srows.Close()

	bars, since, first := map[string][]byte{}, map[string]*time.Time{}, map[string]*time.Time{}
	rows, err := db.Query(ctx, `SELECT session_id, floor(extract(epoch FROM at - $1::timestamptz) / $2)::int, count(*) FILTER (WHERE status = 'busy'),
		count(*) FILTER (WHERE status IN ('waiting','limited')), count(*), max(at) FILTER (WHERE status <> 'busy'), min(at)
		FROM samples WHERE at >= $1 AND at < $3 GROUP BY 1, 2`, from, int(pulseStep.Seconds()), until)
	if err != nil {
		fail(err)
		return
	}
	for rows.Next() {
		var id string
		var i, busy, held, all int
		var stopped, began *time.Time
		if err := rows.Scan(&id, &i, &busy, &held, &all, &stopped, &began); err != nil {
			rows.Close()
			fail(err)
			return
		}
		if bars[id] == nil {
			bars[id] = bytes.Repeat([]byte{'.'}, pulseSteps)
		}
		if i >= 0 && i < pulseSteps {
			bars[id][i] = pulseChar(busy, held, all)
		}
		if stopped != nil && (since[id] == nil || stopped.After(*since[id])) {
			since[id] = stopped
		}
		if first[id] == nil || began.Before(*first[id]) {
			first[id] = began
		}
	}
	rows.Close()

	out := map[string]pulseJSON{}
	for _, x := range list {
		p := pulseJSON{Bar: string(bars[x.ID])}
		if p.Bar == "" {
			p.Bar = strings.Repeat(".", pulseSteps)
		}
		if x.Status == "busy" {
			p.Since = workingSince(p.Bar, first[x.ID], since[x.ID], time.Now())
		}
		if x.Transcript != "" && s.mine(x) {
			p.Doing, p.Ctx = doingNow(x.Transcript, x.Agent)
		}
		out[x.ID] = p
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"from": from, "until": until, "step": int(pulseStep.Seconds()), "sessions": out})
}

type doingAt struct {
	size int64
	mod  time.Time
	text string
	ctx  int
}

var doings sync.Map // transcript path -> doingAt

// doingNow is the newest thing the agent said or did, in a few words. A transcript is read again
// only after it changed, and only its end. ctx is how many tokens its last turn carried.
func doingNow(path, agent string) (text string, ctx int) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", 0
	}
	var old doingAt
	if v, ok := doings.Load(path); ok {
		if old = v.(doingAt); old.size == fi.Size() && old.mod.Equal(fi.ModTime()) {
			return old.text, old.ctx
		}
	}
	if agent == "codex" {
		text = firstLine(codexLastAssistant(path))
	} else {
		text, ctx = claudeDoing(tailBytes(path, 128<<10))
	}
	if text == "" { // the end is one long tool result: what it did before that still holds
		text = old.text
	}
	if ctx == 0 {
		ctx = old.ctx
	}
	doings.Store(path, doingAt{fi.Size(), fi.ModTime(), text, ctx})
	return text, ctx
}

func tailBytes(path string, n int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > n {
		_, _ = f.Seek(fi.Size()-n, io.SeekStart)
	}
	b, _ := io.ReadAll(io.LimitReader(f, 2*n))
	return b
}

func claudeDoing(b []byte) (text string, ctx int) {
	lines := bytes.Split(b, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"assistant"`)) {
			continue
		}
		var l struct {
			Type      string `json:"type"`
			Sidechain bool   `json:"isSidechain"`
			Message   struct {
				Content []struct {
					Type  string          `json:"type"`
					Text  string          `json:"text"`
					Name  string          `json:"name"`
					Input json.RawMessage `json:"input"`
				} `json:"content"`
				Usage struct {
					In    int `json:"input_tokens"`
					Read  int `json:"cache_read_input_tokens"`
					Write int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &l) != nil || l.Type != "assistant" || l.Sidechain {
			continue
		}
		if u := l.Message.Usage; ctx == 0 {
			ctx = u.In + u.Read + u.Write
		}
		for k := len(l.Message.Content) - 1; k >= 0 && text == ""; k-- {
			c := l.Message.Content[k]
			switch c.Type {
			case "text":
				text = firstLine(c.Text)
			case "tool_use":
				text = toolDoing(c.Name, c.Input)
			}
		}
		if text != "" && ctx > 0 {
			break
		}
	}
	return
}

// toolDoing names a tool call by the description the agent gave it, or by the file it is about.
// Never by the command itself: that can hold a key or a password.
func toolDoing(name string, input json.RawMessage) string {
	var in struct {
		Description string `json:"description"`
		FilePath    string `json:"file_path"`
	}
	_ = json.Unmarshal(input, &in)
	if in.Description != "" {
		return firstLine(in.Description)
	}
	if in.FilePath != "" {
		verb := map[string]string{"Read": "Reading", "Edit": "Editing", "MultiEdit": "Editing", "Write": "Writing"}[name]
		if verb == "" {
			verb = name
		}
		return verb + " " + filepath.Base(in.FilePath)
	}
	if p := strings.Split(name, "__"); len(p) == 3 && p[0] == "mcp" {
		return p[1] + ": " + strings.ReplaceAll(p[2], "_", " ")
	}
	if name == "Bash" {
		return "Running a command"
	}
	return name
}

// firstLine is the first line of a text that says something, without its Markdown marks.
func firstLine(t string) string {
	for _, l := range strings.Split(t, "\n") {
		l = strings.TrimSpace(strings.NewReplacer("**", "", "`", "").Replace(l))
		l = strings.TrimSpace(strings.TrimLeft(l, "#>-*| "))
		if l != "" {
			return head(l, 180)
		}
	}
	return ""
}

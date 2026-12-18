package main

// Working out a session's goal from its own history: the prompts the human typed, the
// latest compaction summary, and where the agent left off.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Suggestion struct {
	SessionID string `json:"session_id"`
	Session   string `json:"session"`
	State     string `json:"state"` // open | done | needs_you | unclear | has_goal | error
	Goal      string `json:"goal"`
	Why       string `json:"why"`
}

type history struct {
	Title   string   // Claude Code's own title for the session
	Summary string   // latest compaction summary, if the session was compacted
	Prompts []string // what the human typed, oldest first
	Total   int      // human prompts in the whole transcript
	Last    string   // the agent's last message
}

var noisePrompts = map[string]bool{"continue": true, "update": true, "update progress": true, "ok": true,
	"yes": true, "y": true, "go": true, "proceed": true, "go ahead": true, "next": true}

// readHistory scans a transcript once. Transcripts run to tens of MB, mostly tool output and
// request logs, so lines are only decoded when they can be a user prompt or a title.
func readHistory(path, resumeText string) (history, error) {
	if isCodexRollout(path) {
		return codexHistory(path, resumeText)
	}
	var h history
	f, err := os.Open(path)
	if err != nil {
		return h, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	isUser, isTitle := []byte(`"type":"user"`), []byte(`"type":"ai-title"`)
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case bytes.Contains(line, isTitle):
			var e struct {
				Type    string `json:"type"`
				AITitle string `json:"aiTitle"`
				Title   string `json:"title"`
			}
			if json.Unmarshal(line, &e) == nil && e.Type == "ai-title" {
				if t := strings.TrimSpace(e.AITitle + e.Title); t != "" {
					h.Title = t
				}
			}
		case bytes.Contains(line, isUser):
			var e struct {
				Type      string `json:"type"`
				IsMeta    bool   `json:"isMeta"`
				Sidechain bool   `json:"isSidechain"`
				Compact   bool   `json:"isCompactSummary"`
				Message   struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &e) != nil || e.Type != "user" || e.IsMeta || e.Sidechain {
				continue
			}
			text := promptText(e.Message.Content)
			if e.Compact {
				// everything before a compaction is covered by its summary
				h.Summary, h.Prompts = text, nil
				continue
			}
			if !humanPrompt(text, resumeText) {
				continue
			}
			h.Total++
			h.Prompts = append(h.Prompts, text)
		}
	}
	if err := sc.Err(); err != nil {
		return h, err
	}
	h.Last = lastAssistantText(path)
	return h, nil
}

// promptText: a user entry is a plain string, or blocks (text typed by the human, or tool results).
func promptText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type == "text" {
			b.WriteString(bl.Text)
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// humanPrompt filters out what was not typed by the person: harness notices, our own nudges,
// interruptions, and one-word "continue"s that say nothing about the goal.
func humanPrompt(t, resumeText string) bool {
	if t == "" || strings.HasPrefix(t, "<") || strings.HasPrefix(t, "[") || strings.HasPrefix(t, "Caveat:") {
		return false
	}
	low := strings.ToLower(strings.Trim(t, " .!"))
	if noisePrompts[low] || low == strings.ToLower(resumeText) {
		return false
	}
	if strings.HasPrefix(t, "The laptop restarted while you were working") || goalPrefix.MatchString(t) && len(t) < 12 {
		return false
	}
	return true
}

const inferPrompt = `You are reading the history of one Claude Code session to work out what its user is trying to get done in it RIGHT NOW, so a supervisor can keep the agent working until that is finished.

SESSION FOLDER: %s
SESSION TITLE: %s
%s
WHAT THE USER TYPED (%s, oldest first):
%s

THE AGENT'S LAST MESSAGE:
"""
%s
"""

Reply with ONLY one JSON object, no prose:
{"state":"open|done|needs_you|unclear","goal":"<the goal>","why":"<one short sentence: what is left, or why there is no goal>"}

- goal: one or two sentences in plain words stating a finish line that can be CHECKED (a test passing, a metric reached, a file or PR existing, a deploy verified). Be specific: keep the names, numbers, paths, branches and thresholds the user gave. Later prompts override earlier ones: describe where the work is heading now, not where it started. Do not add work the user never asked for.
- open: there is unfinished work the agent can carry on with by itself. Give the goal.
- done: the user's latest request was completed and nothing is pending. Still give the goal as it was, for the record.
- needs_you: the agent cannot go on until the user answers a question, decides something, or supplies access. Give the goal, and put what it is waiting for in "why".
- unclear: the session is only questions and answers, or there is too little to tell. Leave goal empty.`

// suggestGoal asks a model for the goal of one session.
func (s *Server) suggestGoal(ctx context.Context, sess *Session) Suggestion {
	out := Suggestion{SessionID: sess.ID, Session: sess.Name}
	if g, _ := s.st.ActiveGoal(ctx, sess.ID); g != nil {
		out.State, out.Goal, out.Why = "has_goal", g.Text, "already has an active goal"
		return out
	}
	cfg := s.c()
	fail := func(why string) Suggestion { out.State, out.Why = "error", why; return out }
	path := s.transcriptOf(ctx, sess)
	if path == "" {
		return fail("no transcript found for this session yet")
	}
	h, err := readHistory(path, cfg.ResumeText)
	if err != nil {
		return fail("cannot read its transcript: " + err.Error())
	}
	if len(h.Prompts) == 0 && h.Summary == "" {
		out.State, out.Why = "unclear", "nothing has been asked in this session yet"
		return out
	}
	// the first prompts say what the session is for, the last ones where it is heading
	shown, picked := "", h.Prompts
	if len(picked) > 18 {
		picked = append(append([]string{}, picked[:3]...), picked[len(picked)-15:]...)
		shown = fmt.Sprintf("the first 3 and the last 15 of %d", len(h.Prompts))
	} else {
		shown = fmt.Sprintf("%d prompt(s)", len(picked))
	}
	var b strings.Builder
	for i, p := range picked {
		if len(h.Prompts) > 18 && i == 3 {
			b.WriteString("  […]\n")
		}
		fmt.Fprintf(&b, "- %s\n", strings.ReplaceAll(head(p, 1200), "\n", "\n  "))
	}
	summary := ""
	if h.Summary != "" {
		summary = "\nSUMMARY OF THE EARLIER PART OF THE SESSION (it was compacted):\n\"\"\"\n" + head(h.Summary, 6000) + "\n\"\"\"\n"
	}
	prompt := fmt.Sprintf(inferPrompt, sess.Cwd, orNone(h.Title), summary, shown, orNone(b.String()), orNone(tail(h.Last, 5000)))
	var v struct {
		State string `json:"state"`
		Goal  string `json:"goal"`
		Why   string `json:"why"`
	}
	if err := askClaude(ctx, cfg.InferModel, prompt, 150*time.Second, &v); err != nil {
		return fail(err.Error())
	}
	switch v.State {
	case "open", "done", "needs_you", "unclear":
	default:
		v.State = "unclear"
	}
	out.State, out.Goal, out.Why = v.State, strings.TrimSpace(v.Goal), strings.TrimSpace(v.Why)
	s.st.Event(ctx, sess.ID, "goal_suggested", v.State+": "+head(out.Goal, 200))
	return out
}

// transcriptOf returns the session's transcript, searching every project folder when it is
// not at the recorded path (the session changed folder, or was imported without one).
func (s *Server) transcriptOf(ctx context.Context, sess *Session) string {
	if sess.Transcript != "" {
		if _, err := os.Stat(sess.Transcript); err == nil {
			return sess.Transcript
		}
	}
	home, _ := os.UserHomeDir()
	m, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", sess.ID+".jsonl"))
	if len(m) == 0 {
		return ""
	}
	sess.Transcript = m[0]
	_ = s.st.Exec(ctx, `UPDATE sessions SET transcript=$2 WHERE id=$1`, sess.ID, m[0])
	return m[0]
}

// suggestGoals does it for several sessions, a few at a time.
func (s *Server) suggestGoals(ctx context.Context, list []*Session) []Suggestion {
	out := make([]Suggestion, len(list))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, sess := range list {
		wg.Add(1)
		go func(i int, sess *Session) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = s.suggestGoal(ctx, sess)
		}(i, sess)
	}
	wg.Wait()
	return out
}

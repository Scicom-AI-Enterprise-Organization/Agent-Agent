package main

// Sessions working in the same folder (a Claude Code and a Codex session on one repo, or two of
// either) share its files. Each is told who else is there when it starts, hears when another
// starts or sets or finishes a goal, and is warned when it changes a file another one changed
// shortly before. The notes wait for the session's next hook: they never wake an idle session
// (a direct send between them still does).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const editWindow = 30 * time.Minute // a change older than this is not a clash

type folderState struct {
	mu     sync.Mutex
	notes  map[string][]string   // session id → notes for its next hook
	edits  map[string][]fileEdit // file → recent changes, newest last
	warned map[string]time.Time  // what was already said, so it is said once
}

type fileEdit struct {
	id, name string
	at       time.Time
}

func (f *folderState) init() {
	if f.notes == nil {
		f.notes, f.edits, f.warned = map[string][]string{}, map[string][]fileEdit{}, map[string]time.Time{}
	}
}

// once reports whether key was not said in the last d, and marks it said.
func (f *folderState) once(key string, d time.Duration) bool {
	if t, ok := f.warned[key]; ok && time.Since(t) < d {
		return false
	}
	f.warned[key] = time.Now()
	return true
}

func (s *Server) note(id, text string) {
	s.folder.mu.Lock()
	defer s.folder.mu.Unlock()
	s.folder.init()
	if len(s.folder.notes[id]) < 20 {
		s.folder.notes[id] = append(s.folder.notes[id], text)
	}
}

func (s *Server) hasNotes(id string) bool {
	s.folder.mu.Lock()
	defer s.folder.mu.Unlock()
	return len(s.folder.notes[id]) > 0
}

func (s *Server) takeNotes(id string) []string {
	s.folder.mu.Lock()
	defer s.folder.mu.Unlock()
	n := s.folder.notes[id]
	delete(s.folder.notes, id)
	return n
}

func agentKind(sess *Session) string {
	if sess.Agent == "codex" {
		return "Codex"
	}
	return "Claude Code"
}

// mates are the other live sessions on this machine in the same folder. The home folder itself
// is not a project, so sessions started there are nobody's mates.
func (s *Server) mates(ctx context.Context, sess *Session) []*Session {
	if sess.Cwd == "" {
		return nil
	}
	if h, _ := os.UserHomeDir(); h != "" && sameDir(sess.Cwd, h) {
		return nil
	}
	all, err := s.st.Sessions(ctx, false)
	if err != nil {
		return nil
	}
	var out []*Session
	for _, o := range all {
		if o.ID != sess.ID && o.Machine == sess.Machine && o.GoneSince == nil && sameDir(o.Cwd, sess.Cwd) {
			out = append(out, o)
		}
	}
	return out
}

func mateLine(ctx context.Context, st *Store, o *Session) string {
	state := map[string]string{"busy": "working", "idle": "idle", "waiting": "waiting on a prompt"}[o.Status]
	if state == "" {
		state = o.Status
	}
	line := fmt.Sprintf("`%s` #%d (%s, %s", o.Name, o.Num, agentKind(o), state)
	if g, _ := st.ActiveGoal(ctx, o.ID); g != nil {
		line += ", goal: " + head(oneLine(g.Text), 160)
	}
	return line + ")"
}

// matesIntro is the part of the start-up text about the folder's other sessions.
func (s *Server) matesIntro(ctx context.Context, sess *Session) string {
	ms := s.mates(ctx, sess)
	if len(ms) == 0 {
		return ""
	}
	if t := s.teamIntro(ctx, sess); t != "" {
		return "\n" + t
	}
	var lines []string
	for _, o := range ms {
		lines = append(lines, mateLine(ctx, s.st, o))
	}
	it := "it"
	if len(ms) > 1 {
		it = "them"
	}
	return fmt.Sprintf("\nWorking in this same folder: %s. You share these files with %s: before you change files, "+
		"tell %s what you are about to change and why (send), read what %s send you, and never undo or overwrite "+
		"their changes without asking first. agent-agent warns you when you both change the same file. Work as a pair, not in turns: "+
		"split the work and say who takes which part, and when you need a check, a review or a piece built before you can go on, ask (not send): "+
		"the answer comes back inside your tool call.",
		strings.Join(lines, "; "), it, it, it)
}

// mateStarted tells the folder's other sessions that sess has started there.
func (s *Server) mateStarted(ctx context.Context, sess *Session, source string) {
	if source == "compact" || s.partnerStart(ctx, sess) { // a partner without a terminal is no news to who asked it
		return
	}
	s.saidLead(sess, leadOf(s.team(ctx, sess))) // here, and to sess in its start-up text
	for _, o := range s.mates(ctx, sess) {
		s.folder.mu.Lock()
		s.folder.init()
		fresh := s.folder.once("start|"+o.ID+"|"+sess.ID, time.Hour)
		s.folder.mu.Unlock()
		if t := s.teamIntro(ctx, o); fresh && t != "" {
			s.note(o.ID, fmt.Sprintf("%s `%s` (%s) started in your folder %s. %s", fromAA, sess.Name, agentKind(sess), home(sess.Cwd), t))
		} else if fresh {
			s.note(o.ID, fmt.Sprintf("%s `%s` (%s) started in your folder %s. You share its files: tell it what you "+
				"are working on and which files you are changing (send to=%s), and don't undo its changes.",
				fromAA, sess.Name, agentKind(sess), home(sess.Cwd), sess.Name))
		}
	}
}

// tellMates passes a goal change on to the folder's other sessions.
func (s *Server) tellMates(ctx context.Context, sess *Session, what string) {
	for _, o := range s.mates(ctx, sess) {
		s.note(o.ID, fmt.Sprintf("%s `%s` (%s, same folder) %s", fromAA, sess.Name, agentKind(sess), what))
	}
}

var patchFile = regexp.MustCompile(`(?m)^\*\*\* (?:(?:Add|Update|Delete) File|Move to): (.+?)\s*$`)

// editedPaths lists the files a tool call changed: Claude Code's Edit, Write, MultiEdit and
// NotebookEdit, and Codex's apply_patch.
func editedPaths(cwd, tool string, input json.RawMessage) []string {
	var in struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Command      any    `json:"command"`
		Input        string `json:"input"`
		Patch        string `json:"patch"`
	}
	if len(input) == 0 || json.Unmarshal(input, &in) != nil {
		return nil
	}
	var raw []string
	switch tool {
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		raw = append(raw, in.FilePath, in.NotebookPath)
	case "apply_patch":
		text := in.Input + "\n" + in.Patch
		switch c := in.Command.(type) {
		case string:
			text += "\n" + c
		case []any:
			for _, x := range c {
				if v, ok := x.(string); ok {
					text += "\n" + v
				}
			}
		}
		for _, m := range patchFile.FindAllStringSubmatch(text, -1) {
			raw = append(raw, m[1])
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range raw {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		p = realPath(filepath.Clean(p))
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// realPath resolves symlinks (/tmp is /private/tmp on a Mac), also for a path that does not exist
// (yet): the nearest folder that does is resolved.
func realPath(p string) string {
	rest := ""
	for q := p; ; q = filepath.Dir(q) {
		if r, err := filepath.EvalSymlinks(q); err == nil {
			return filepath.Join(r, rest)
		}
		if filepath.Dir(q) == q {
			return p
		}
		rest = filepath.Join(filepath.Base(q), rest)
	}
}

func relTo(cwd, p string) string {
	if r, err := filepath.Rel(realPath(cwd), p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return home(p)
}

// edited records the files sess changed, and returns a warning for each one another session in
// its folder changed in the last editWindow. That session is told too.
func (s *Server) edited(ctx context.Context, sess *Session, paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	type clash struct {
		path string
		e    fileEdit
	}
	var clashes []clash
	s.folder.mu.Lock()
	s.folder.init()
	now := time.Now()
	for _, p := range paths {
		var keep []fileEdit
		for _, e := range s.folder.edits[p] {
			if now.Sub(e.at) < editWindow && e.id != sess.ID {
				keep = append(keep, e)
				if s.folder.once("edit|"+sess.ID+"|"+e.id+"|"+p, editWindow) {
					clashes = append(clashes, clash{p, e})
				}
			}
		}
		s.folder.edits[p] = append(keep, fileEdit{sess.ID, sess.Name, now})
	}
	for k, t := range s.folder.warned {
		if now.Sub(t) > 2*time.Hour {
			delete(s.folder.warned, k)
		}
	}
	if len(s.folder.edits) > 5000 { // a long day: forget everything old
		for p, es := range s.folder.edits {
			if now.Sub(es[len(es)-1].at) > editWindow {
				delete(s.folder.edits, p)
			}
		}
	}
	s.folder.mu.Unlock()
	if len(clashes) == 0 {
		return ""
	}
	mates := map[string]*Session{}
	for _, o := range s.mates(ctx, sess) {
		mates[o.ID] = o
	}
	var warn []string
	for _, c := range clashes {
		o := mates[c.e.id]
		if o == nil { // gone, or in another folder now
			continue
		}
		f := relTo(sess.Cwd, c.path)
		when := ago(c.e.at)
		warn = append(warn, fmt.Sprintf("%s `%s` (%s, same folder) also changed %s %s ago. Check with it (send to=%s) "+
			"before you go on, so neither of you overwrites the other's work.", fromAA, o.Name, agentKind(o), f, when, o.Name))
		s.note(o.ID, fmt.Sprintf("%s `%s` (%s, same folder) just changed %s, which you changed %s ago. Read it again "+
			"before you edit it, and agree with `%s` (send) who changes what.", fromAA, sess.Name, agentKind(sess), relTo(o.Cwd, c.path), when, sess.Name))
		s.st.Event(ctx, sess.ID, "same_file", fmt.Sprintf("%s, also changed by %s", f, o.Name))
	}
	return strings.Join(warn, "\n")
}

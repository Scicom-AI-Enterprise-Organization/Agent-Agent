package main

// runmodel.go: the model and effort each session runs on, and changing them from the dashboard.
//
// Claude Code's own /model and /effort save the choice as the default for every new session, and
// /effort reaches every open session on that model when the settings file changes. So a change
// here restarts the one session in its own terminal with --model and --effort, which hold for
// that process only, and the conversation carries on with --resume. /compact is typed as is.
// A session that is working gets the change when it next stops.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var efforts = []string{"low", "medium", "high", "xhigh", "max"}

func validEffort(e string) bool {
	for _, x := range efforts {
		if e == x {
			return true
		}
	}
	return false
}

// runWant is a change asked for from the dashboard: a model, an effort, a compaction, or some of them.
type runWant struct {
	Model   string    `json:"model,omitempty"`
	Effort  string    `json:"effort,omitempty"`
	Compact bool      `json:"compact,omitempty"`
	Focus   string    `json:"focus,omitempty"` // what /compact should keep
	By      string    `json:"by,omitempty"`    // the session that asked; empty = the user
	At      time.Time `json:"at"`
}

func (w runWant) by() string {
	if w.By != "" {
		return "asked by " + w.By
	}
	return "from the dashboard"
}

func (w runWant) String() string {
	var p []string
	if w.Model != "" {
		p = append(p, "model "+w.Model)
	}
	if w.Effort != "" {
		p = append(p, "effort "+w.Effort)
	}
	if w.Compact {
		p = append(p, "compact")
	}
	return strings.Join(p, ", ")
}

type runRead struct {
	size          int64
	mod           time.Time
	model, effort string
	at            time.Time
}

var runCache sync.Map // transcript path -> runRead

// readRun finds the model and effort of the last turn in a transcript: Claude Code writes them
// on every assistant entry, Codex on every turn_context. Only the tail is read, once per change.
func readRun(path string) (model, effort string, at time.Time) {
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	if v, ok := runCache.Load(path); ok {
		r := v.(runRead)
		if r.size == fi.Size() && r.mod.Equal(fi.ModTime()) {
			return r.model, r.effort, r.at
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	off := fi.Size() - 2<<20
	if off < 0 {
		off = 0
	}
	buf := make([]byte, fi.Size()-off)
	n, _ := f.ReadAt(buf, off)
	lines := bytes.Split(buf[:n], []byte("\n"))
	for i := len(lines) - 1; i >= 0 && model == ""; i-- {
		l := lines[i]
		switch {
		case bytes.Contains(l, []byte(`"type":"assistant"`)):
			var e struct {
				Type      string    `json:"type"`
				Timestamp time.Time `json:"timestamp"`
				Effort    string    `json:"effort"`
				Message   struct {
					Model string `json:"model"`
				} `json:"message"`
			}
			if json.Unmarshal(l, &e) == nil && e.Type == "assistant" && e.Message.Model != "" && !strings.HasPrefix(e.Message.Model, "<") {
				model, effort, at = e.Message.Model, e.Effort, e.Timestamp
			}
		case bytes.Contains(l, []byte(`"turn_context"`)):
			var e struct {
				Type      string    `json:"type"`
				Timestamp time.Time `json:"timestamp"`
				Payload   struct {
					Model  string `json:"model"`
					Effort string `json:"effort"`
				} `json:"payload"`
			}
			if json.Unmarshal(l, &e) == nil && e.Type == "turn_context" && e.Payload.Model != "" {
				model, effort, at = e.Payload.Model, e.Payload.Effort, e.Timestamp
			}
		}
	}
	runCache.Store(path, runRead{fi.Size(), fi.ModTime(), model, effort, at})
	return
}

type procRun struct {
	start         time.Time
	model, effort string
}

var procRuns sync.Map // pid -> procRun: a process's flags do not change while it runs

// flagsOf reads --model and --effort off a running claude's command line, and when it started.
func flagsOf(pid int) (procRun, bool) {
	if v, ok := procRuns.Load(pid); ok {
		return v.(procRun), true
	}
	out, err := exec.Command("ps", "-o", "etime=,args=", "-p", strconv.Itoa(pid)).Output()
	f := strings.Fields(string(out))
	if err != nil || len(f) < 2 {
		return procRun{}, false
	}
	var r procRun
	r.start = time.Now().Add(-etime(f[0]))
	for i := 1; i+1 < len(f); i++ {
		switch f[i] {
		case "--model":
			r.model = f[i+1]
		case "--effort":
			r.effort = f[i+1]
		}
		if v, ok := strings.CutPrefix(f[i], "--model="); ok {
			r.model = v
		}
		if v, ok := strings.CutPrefix(f[i], "--effort="); ok {
			r.effort = v
		}
	}
	procRuns.Store(pid, r)
	return r, true
}

// etime parses ps's elapsed time: [[dd-]hh:]mm:ss.
func etime(s string) time.Duration {
	var d time.Duration
	if i := strings.IndexByte(s, '-'); i > 0 {
		n, _ := strconv.Atoi(s[:i])
		d += time.Duration(n) * 24 * time.Hour
		s = s[i+1:]
	}
	p := strings.Split(s, ":")
	unit := []time.Duration{time.Second, time.Minute, time.Hour}
	for i := 0; i < len(p) && i < 3; i++ {
		n, _ := strconv.Atoi(p[len(p)-1-i])
		d += time.Duration(n) * unit[i]
	}
	return d
}

// runOf is what the dashboard shows: what the transcript says, unless the process was started
// since its last turn with --model or --effort, or a restart from here set something its first
// turn has not recorded yet.
func (s *Server) runOf(sess *Session) (model, effort string) {
	if sess.Transcript != "" {
		var at time.Time
		model, effort, at = readRun(sess.Transcript)
		if sess.Agent != "codex" && sess.PID > 0 {
			if r, ok := flagsOf(sess.PID); ok && r.start.After(at) {
				if r.model != "" && r.model != model {
					model, effort = r.model, "" // the effort on the old model says nothing about this one
				}
				if r.effort != "" {
					effort = r.effort
				}
			}
		}
		if v, ok := s.runSet.Load(sess.ID); ok {
			w := v.(runWant)
			if w.At.After(at) {
				if w.Model != "" {
					model = w.Model
				}
				if w.Effort != "" {
					effort = w.Effort
				}
			}
		}
	}
	return
}

// setRun takes a change from the dashboard: done now when the session is idle, when it stops
// otherwise.
func (s *Server) setRun(ctx context.Context, sess *Session, w runWant) (string, error) {
	if sess.Status == "dead" || sess.Status == "ended" {
		return "", errors.New(sess.Name + " is not running")
	}
	if w.Effort != "" && sess.Agent != "codex" && !validEffort(w.Effort) {
		return "", fmt.Errorf("effort %q: use %s", w.Effort, strings.Join(efforts, ", "))
	}
	if w.Model == "" && w.Effort == "" && !w.Compact {
		return "", errors.New("nothing to change")
	}
	if !s.mine(sess) {
		b, _ := json.Marshal(w)
		return s.remote(ctx, sess, "runset", string(b))
	}
	w.At = time.Now()
	if sess.Agent == "codex" && (w.Model != "" || w.Effort != "") { // holds from its next turn, so it need not stop first
		on, _ := s.runOf(sess)
		if err := codexWant(w.Model, w.Effort, on); err != nil {
			return "", err
		}
		if err := codexSet(sess.ID, w.Model, w.Effort); err != nil {
			return "", err
		}
		set := w
		set.Compact = false
		s.runSet.Store(sess.ID, set)
		s.st.Event(ctx, sess.ID, "run_changed", set.String()+", from its next turn, "+w.by())
		out := fmt.Sprintf("%s runs on %s from its next turn.", sess.Name, set.String())
		if !w.Compact {
			return out, nil
		}
		w.Model, w.Effort = "", ""
		more, err := s.setRun(ctx, sess, w)
		return out + " " + more, err
	}
	if sess.Status == "busy" || sess.Status == "waiting" || sess.Status == "restoring" {
		s.wants.Store(sess.ID, w)
		s.st.Event(ctx, sess.ID, "run_queued", w.String()+", when it stops")
		return fmt.Sprintf("%s is working: %s when it stops.", sess.Name, w.String()), nil
	}
	go s.applyRun(context.Background(), sess.ID, w)
	if w.Model != "" || w.Effort != "" {
		return fmt.Sprintf("Restarting %s with %s. Its conversation carries on.", sess.Name, w.String()), nil
	}
	return "Compacting " + sess.Name + ".", nil
}

// runWants carries out changes asked for while a session was working, once it is idle.
func (s *Server) runWants(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.wants.Range(func(k, v any) bool {
			id, w := k.(string), v.(runWant)
			sess, err := s.st.Session(ctx, id)
			if err != nil || sess == nil || sess.Status == "dead" || sess.Status == "ended" || time.Since(w.At) > 24*time.Hour {
				s.wants.Delete(id)
				return true
			}
			if sess.Status == "idle" && sess.IdleSince != nil && time.Since(*sess.IdleSince) > 4*time.Second {
				s.wants.Delete(id)
				go s.applyRun(ctx, id, w)
			}
			return true
		})
	}
}

func (s *Server) applyRun(ctx context.Context, id string, w runWant) {
	sess, err := s.st.Session(ctx, id)
	if err != nil || sess == nil {
		return
	}
	if w.Model != "" || w.Effort != "" {
		if err := s.restartOn(ctx, sess, w); err != nil {
			s.st.Event(ctx, id, "restart_failed", err.Error())
			return
		}
		if !w.Compact {
			return
		}
		time.Sleep(4 * time.Second) // let it settle at its prompt
		if sess, _ = s.st.Session(ctx, id); sess == nil {
			return
		}
	}
	if w.Compact {
		text := "/compact"
		if f := strings.TrimSpace(strings.ReplaceAll(w.Focus, "\n", " ")); f != "" {
			text += " " + head(f, 400)
		}
		if err := inject(sess, asideDraft(sess, text)); err != nil {
			s.st.Event(ctx, id, "restart_failed", "compact: "+err.Error())
			return
		}
		s.st.Event(ctx, id, "compacted", "asked from the dashboard")
	}
}

var shells = map[string]bool{"bash": true, "zsh": true, "fish": true, "sh": true, "dash": true, "ksh": true, "tcsh": true, "nu": true}

// restartOn stops one Claude Code process and starts it again in the same terminal, on the same
// conversation, with the model and effort asked for.
func (s *Server) restartOn(ctx context.Context, sess *Session, w runWant) error {
	pid := sess.PID
	if pid <= 0 || !claudeAlive(pid) {
		return errors.New("its claude process is not running")
	}
	p, ok := psInfo(pid)
	if !ok {
		return errors.New("its claude process is gone")
	}
	sh, _ := psInfo(p.PPID)
	inShell := shells[strings.TrimPrefix(filepath.Base(sh.Comm), "-")]
	model, effort := s.runOf(sess)
	if w.Model != "" {
		model = w.Model
	}
	if w.Effort != "" {
		effort = w.Effort
	}
	var extra []string
	if model != "" {
		extra = append(extra, "--model", model)
	}
	if effort != "" {
		extra = append(extra, "--effort", effort)
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for i := 0; i < 40 && claudeAlive(pid); i++ {
		time.Sleep(500 * time.Millisecond)
	}
	if claudeAlive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		time.Sleep(time.Second)
	}
	time.Sleep(1500 * time.Millisecond) // the shell prints its prompt
	set := runWant{Model: model, Effort: effort, At: time.Now()}
	if !inShell {
		// claude was the terminal's own process, so the terminal went with it: open a new one
		if err := s.reopen(ctx, sess, false, "restarted "+w.by(), extra...); err != nil {
			return err
		}
		s.runSet.Store(sess.ID, set)
		return nil
	}
	line := "claude " + shq("--resume") + " " + shq(sess.ID)
	for _, a := range append(modeArgs(sess), extra...) {
		line += " " + shq(a)
	}
	at := *sess
	at.PID = p.PPID // the shell is what is left in the terminal
	if err := inject(&at, line); err != nil {
		return fmt.Errorf("stopped it, but could not type into its terminal (%v): run %s", err, line)
	}
	for i := 0; i < 40; i++ {
		if sessionRunning(sess.ID) {
			s.runSet.Store(sess.ID, set)
			s.st.Event(ctx, sess.ID, "restarted", "on "+set.String()+", "+w.by())
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("stopped it and typed %q, but it has not come back", line)
}

// modeArgs keeps a session's permission mode across a restart.
func modeArgs(sess *Session) []string {
	switch sess.Mode {
	case "acceptEdits", "auto", "bypassPermissions", "dontAsk", "plan":
		return []string{"--permission-mode", sess.Mode}
	}
	return nil
}

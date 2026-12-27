package main

// Waking an idle session without spoiling what the user is typing there.
//
// Claude Code: a hook started when the session stops (or starts) waits in the background for the
// supervisor (`agent-agent hook --wait`, an asyncRewake hook). When there is something to say it
// prints it and exits with code 2, and Claude Code wakes the session with it. The input box is
// not touched. Claude is told that such a wake-up is not user input, so what the user sent
// themselves is still typed, and so is everything for Codex and for a session with no waiter.
//
// Nothing is sent while keys are being pressed in the session's terminal, and text typed into a
// Claude Code session first puts a draft in its input box aside (Ctrl+S), which Claude Code puts
// back once the text has been sent.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ---------------- the supervisor's side ----------------

type waiter struct {
	ch    chan string // what to wake it with; closed when the waiter is no longer needed
	since int64
}

type waiters struct {
	mu sync.Mutex
	m  map[string]*waiter
}

// add registers the waiter of a session in place of an older one. nil: a newer one is there.
func (w *waiters) add(id string, since int64) *waiter {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[string]*waiter{}
	}
	if old := w.m[id]; old != nil {
		if old.since > since {
			return nil
		}
		close(old.ch)
	}
	n := &waiter{ch: make(chan string, 1), since: since}
	w.m[id] = n
	return n
}

func (w *waiters) remove(id string, x *waiter) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m[id] == x {
		delete(w.m, id)
	}
}

// drop sends a session's waiter home.
func (w *waiters) drop(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if x := w.m[id]; x != nil {
		close(x.ch)
		delete(w.m, id)
	}
}

func (w *waiters) has(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.m[id] != nil
}

// wake hands text to the session's waiter; false when it has none.
func (w *waiters) wake(id, text string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	x := w.m[id]
	if x == nil {
		return false
	}
	delete(w.m, id)
	x.ch <- text
	return true
}

type waitReq struct {
	Session string `json:"session"`
	Since   int64  `json:"since"`
}

type waitAns struct {
	Text string `json:"text,omitempty"` // wake the session with this
	Stop bool   `json:"stop,omitempty"` // not needed any more
}

func (s *Server) handleWait(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(r.Body) // to the end: only then is a waiter that goes away noticed
	var req waitReq
	if err != nil || json.Unmarshal(b, &req) != nil || req.Session == "" {
		http.Error(w, "bad request", 400)
		return
	}
	x := s.waits.add(req.Session, req.Since)
	if x == nil {
		writeJSON(w, waitAns{Stop: true})
		return
	}
	defer s.waits.remove(req.Session, x)
	select {
	case text, ok := <-x.ch:
		writeJSON(w, waitAns{Text: text, Stop: !ok})
	case <-r.Context().Done():
	case <-s.quit: // restarting: it comes back
		http.Error(w, "restarting", 503)
	}
}

var errTyping = errors.New("somebody is typing in its terminal, so nothing was sent")

// typing: were keys pressed in the session's terminal since it stopped, and a moment ago?
func (s *Server) typing(sess *Session) bool {
	at, touched := touchedAt(sess)
	return touched && time.Since(at) < s.c().TypeQuiet
}

// A waiter leaves the input box alone, so a draft is safe and a short pause is enough. Focusing a
// terminal looks like a key press: a minute of that would hold up a message for nothing.
const waiterQuiet = 10 * time.Second

// inUse: is somebody typing where this session would be woken? Shorter than typing for one with a waiter.
func (s *Server) inUse(ctx context.Context, sess *Session) bool {
	quiet := s.c().TypeQuiet
	if quiet > waiterQuiet && s.waits.has(sess.ID) && !s.st.FromUser(ctx, sess.ID) {
		quiet = waiterQuiet
	}
	at, touched := touchedAt(sess)
	return touched && time.Since(at) < quiet
}

// rouse gets an idle session going: through its waiter, or else by typing. The caller has
// checked that nobody is typing there (inUse).
func (s *Server) rouse(ctx context.Context, sess *Session, text string) error {
	if !s.st.FromUser(ctx, sess.ID) && s.waits.wake(sess.ID, text) {
		return nil
	}
	return s.typeIn(sess, text)
}

// typeIn types into a session's prompt, unless somebody is typing there.
func (s *Server) typeIn(sess *Session, text string) error {
	if s.typing(sess) {
		return errTyping
	}
	return inject(sess, asideDraft(sess, text))
}

// touchedAt: when a program last read input from the session's terminal (what `w` calls idle
// time), and whether that was after the session stopped. Focusing the terminal counts too.
func touchedAt(sess *Session) (time.Time, bool) {
	if sess.PID <= 0 || sess.IdleSince == nil {
		return time.Time{}, false
	}
	tty := ttyOf(sess.PID)
	if tty == "" {
		return time.Time{}, false
	}
	args := []string{"-f", "%a", tty}
	if isLinux() {
		args = []string{"-c", "%X", tty}
	}
	out, err := exec.Command("/usr/bin/stat", args...).Output()
	if err != nil {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	at := time.Unix(n, 0)
	return at, at.After(sess.IdleSince.Add(2 * time.Second))
}

// asideDraft puts Ctrl+S before text for a Claude Code session whose terminal was touched since
// it stopped: a draft in the input box is stashed, and comes back once the text is sent. Only
// where the text goes straight to the terminal, and never to a shell (it would freeze it).
func asideDraft(sess *Session, text string) string {
	if sess.Agent == "codex" {
		return text
	}
	if _, touched := touchedAt(sess); !touched || !claudeAlive(sess.PID) {
		return text
	}
	if h := hostApp(sess.PID); sess.Pane == "" && h != "tmux" && h != "vscode" {
		return text
	}
	return "\x13" + text
}

// hookWake recognises a prompt that is one of our own wake-ups through the waiter.
var hookWake = regexp.MustCompile(`^<task-notification>\s*<summary>[^<]*hook feedback</summary>`)

func isHookWake(prompt string) bool {
	return hookWake.MatchString(prompt) && strings.Contains(prompt, fromAA)
}

// ---------------- the hook's side ----------------

const waitSecs = 7 * 24 * 3600 // Claude Code ends the hook after this long; the session is typed into from then on

// runWait is `agent-agent hook --wait`: it waits until the supervisor wants this session woken.
func runWait(cfg Config, raw []byte) {
	var in hookIn
	pid := claudeAncestor(os.Getppid())
	if json.Unmarshal(raw, &in) != nil || in.SessionID == "" || pid <= 0 ||
		!interactive(psArgs(pid), os.Getenv("CLAUDE_CODE_ENTRYPOINT"), ttyOf(pid)) {
		return
	}
	since, parent := time.Now().UnixNano(), os.Getppid()
	go func() { // it must not outlive the session
		for {
			time.Sleep(5 * time.Second)
			if err := syscall.Kill(pid, 0); os.Getppid() != parent || (err != nil && !errors.Is(err, syscall.EPERM)) {
				os.Exit(0)
			}
		}
	}()
	for {
		ans, err := askWait(cfg, waitReq{Session: in.SessionID, Since: since})
		switch {
		case err != nil: // the supervisor is down or restarting
			time.Sleep(3 * time.Second)
		case ans.Text != "":
			fmt.Fprintln(os.Stderr, ans.Text)
			os.Exit(2)
		default:
			return
		}
	}
}

func askWait(cfg Config, req waitReq) (waitAns, error) {
	var ans waitAns
	b, _ := json.Marshal(req)
	resp, err := http.Post("http://"+dialAddr(cfg.Addr)+"/wait", "application/json", bytes.NewReader(b))
	if err != nil {
		return ans, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return ans, errors.New(resp.Status)
	}
	return ans, json.NewDecoder(resp.Body).Decode(&ans)
}

// interactive: a session with somebody at its prompt. `claude -p` and the SDK would not finish
// until the waiter does, so those get none.
func interactive(args, entry, tty string) bool {
	if tty == "" || (entry != "" && entry != "cli") {
		return false
	}
	for _, a := range strings.Fields(args) {
		if a == "-p" || a == "--print" {
			return false
		}
	}
	return true
}

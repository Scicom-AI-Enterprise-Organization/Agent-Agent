package main

// A goal can carry a check command. Exit 0 means the goal is done; anything else means it
// is not, whatever the agent says. It turns "done" from an opinion into a fact.

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// "goal: MOS at least 3.0 | check: python score.py --min 3.0", or check: on its own line.
var checkSplit = regexp.MustCompile(`(?is)^(.*?)(?:\s*\|\s*|\s*\n\s*)check\s*:\s*(.+?)\s*$`)

func splitCheck(text string) (goal, check string) {
	if m := checkSplit.FindStringSubmatch(text); m != nil && strings.TrimSpace(m[1]) != "" {
		return strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
	}
	return strings.TrimSpace(text), ""
}

// runCheck runs the command in the session's folder. A timeout counts as a failure.
func runCheck(ctx context.Context, cwd, command string, timeout time.Duration) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", "-c", command)
	if st, err := os.Stat(cwd); err == nil && st.IsDir() {
		cmd.Dir = cwd
	}
	cmd.Env = append(os.Environ(), "AA_DISABLE=1", "AA_CHECK=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) } // the whole group
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := strings.TrimSpace(tail(out.String(), 2000))
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return false, strings.TrimSpace(text + fmt.Sprintf("\n(timed out after %s)", shortDur(timeout)))
	case err != nil:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return false, strings.TrimSpace(text + fmt.Sprintf("\n(exit %d)", ee.ExitCode()))
		}
		return false, strings.TrimSpace(text + "\n(" + err.Error() + ")")
	}
	return true, text
}

// check runs the goal's command, remembers the result and logs it.
func (s *Server) check(ctx context.Context, sess *Session, g *Goal) (bool, string) {
	ok, out := runCheck(ctx, sess.Cwd, g.CheckCmd, s.c().CheckTime)
	_ = s.st.Exec(ctx, `UPDATE goals SET check_ok=$2, check_out=$3, check_at=now() WHERE id=$1`, g.ID, ok, out)
	word := "fail"
	if ok {
		word = "pass"
	}
	lastLine := out
	if i := strings.LastIndex(strings.TrimSpace(out), "\n"); i >= 0 {
		lastLine = strings.TrimSpace(out)[i+1:]
	}
	s.st.Event(ctx, sess.ID, "check", word+": "+head(lastLine, 200))
	return ok, out
}

// ---- stuck detection ----

var (
	sigDigits = regexp.MustCompile(`[0-9]+`)
	sigSpace  = regexp.MustCompile(`\s+`)
)

// sigOf reduces a message to what it says, ignoring numbers and spacing, so "attempt 3
// failed at 12:04" and "attempt 4 failed at 12:09" count as the same message.
func sigOf(msg string) string {
	m := strings.ToLower(strings.TrimSpace(msg))
	if len(m) < 40 {
		return "" // too short to mean anything
	}
	m = sigSpace.ReplaceAllString(sigDigits.ReplaceAllString(m, "#"), " ")
	if len(m) > 600 {
		m = m[len(m)-600:]
	}
	h := sha1.Sum([]byte(m))
	return hex.EncodeToString(h[:8])
}

// earlierVerdicts: what the last few checks of this goal concluded, oldest first.
func (s *Server) earlierVerdicts(ctx context.Context, g *Goal) string {
	rows, err := s.st.db.Query(ctx, `SELECT detail FROM events WHERE session_id=$1 AND kind='verdict'
		AND created_at >= $2 ORDER BY id DESC LIMIT 4`, g.SessionID, g.CreatedAt)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var list []string
	for rows.Next() {
		var d string
		if rows.Scan(&d) == nil {
			list = append([]string{"- " + d}, list...)
		}
	}
	return strings.Join(list, "\n")
}

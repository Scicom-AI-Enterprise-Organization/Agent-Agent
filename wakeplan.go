package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
)

// Waking a session at the right time, with the right words.
//
// A session that stops to wait on a job used to be poked every AA_RECHECK with the goal text,
// however long the job was. Now the judge, which already reads the session's last message
// each time it stops, also says how long the wait should be and what to tell the session
// then. The fixed interval and the fixed line remain for when it has nothing to go on, when
// the model call fails, and when AA_SMART_WAKE is off.

// minutes is a number of minutes from a model: 90, "90", "90m" and "1h30m" are all taken.
type minutes int

func (m *minutes) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(strings.Trim(strings.TrimSpace(string(b)), `"`))
	if s == "" || s == "null" {
		return nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		if f > 0 && f < 1e6 {
			*m = minutes(f + 0.5)
		}
		return nil
	}
	if d, err := time.ParseDuration(strings.ReplaceAll(s, " ", "")); err == nil && d > 0 {
		*m = minutes(d.Minutes() + 0.5)
		return nil
	}
	var n float64 // "45 minutes", "2 hours"
	var unit string
	if _, err := fmt.Sscanf(s, "%g %s", &n, &unit); err == nil && n > 0 && n < 1e6 {
		if strings.HasPrefix(unit, "h") {
			n *= 60
		}
		*m = minutes(n + 0.5)
	}
	return nil // anything else: no estimate, and the fixed interval is used
}

var _ json.Unmarshaler = (*minutes)(nil)

// wakeAfter is how long a waiting session is left alone. planned is false when the fixed
// interval was used: the judge gave no time, or working it out is switched off.
func wakeAfter(v Verdict, cfg Config) (d time.Duration, planned bool) {
	if !cfg.SmartWake || v.WakeIn <= 0 {
		return cfg.Recheck, false
	}
	d = time.Duration(v.WakeIn) * time.Minute
	if d < time.Minute {
		d = time.Minute
	}
	if cfg.WakeMax >= time.Minute && d > cfg.WakeMax { // the ceiling: a hung job is still noticed
		d = cfg.WakeMax
	}
	return d, true
}

// wakeMsg is what the session is told when the wait is over.
func wakeMsg(v Verdict) string {
	if m := oneLine(v.Wake); m != "" {
		return head(m, 500)
	}
	if r := strings.TrimRight(oneLine(v.Reason), ". "); r != "" {
		return "You stopped to wait: " + head(r, 300) + ". Check on it now and carry on from the result."
	}
	return ""
}

// fixedWake is the line typed when nothing better is known.
func fixedWake(g *Goal) string {
	return fmt.Sprintf("%s Continue your goal: %s. Check on anything you were waiting for, then keep going until it is done.",
		fromAA, head(g.Text, 300))
}

// checkBack is the line typed when a planned wait is over.
func checkBack(now time.Time, waited time.Duration, msg string) string {
	return fmt.Sprintf("%s It is %s, %s since you stopped to wait. %s", fromAA, now.Format("15:04"), roughDur(waited), msg)
}

// carryOn is the line typed into a session found idle with its goal unfinished.
func carryOn(idle time.Duration, v Verdict) string {
	t := fmt.Sprintf("%s You stopped %s ago and your goal is not done", fromAA, roughDur(idle))
	if r := strings.TrimRight(oneLine(v.Reason), ". "); r != "" {
		t += ": " + head(r, 300)
	}
	t += "."
	if n := oneLine(v.Next); n != "" {
		t += " Next step: " + head(n, 400)
	} else {
		t += " Carry on from where you stopped."
	}
	return t
}

// roughDur reads a duration the way a person says it: 40 s, 12 min, 2 h 05 min.
func roughDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()+0.5))
	}
	m := int(d.Minutes() + 0.5)
	if m%60 == 0 {
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}

// waitFor leaves a session that is waiting on a job alone until the job should be done.
func (s *Server) waitFor(ctx context.Context, sess *Session, g *Goal, v Verdict) {
	cfg := s.c()
	after, planned := wakeAfter(v, cfg)
	msg := ""
	if cfg.SmartWake {
		msg = wakeMsg(v)
	}
	_ = s.st.Exec(ctx, `UPDATE goals SET recheck_at=now() + $2::interval, wake_msg=$3, stuck=0, updated_at=now() WHERE id=$1`,
		g.ID, fmt.Sprintf("%d seconds", int(after.Seconds())), msg)
	if cfg.SmartWake {
		how := "its own estimate"
		if !planned {
			how = "no estimate, so the usual interval"
		}
		s.st.Event(ctx, sess.ID, "wake_planned", fmt.Sprintf("in %s (%s): %s", roughDur(after), how, orNone(msg)))
	}
}

// decideIdle looks at a session that sits idle with an unfinished goal and that nobody
// checked when it stopped (it was interrupted, restored, or its goal was just re-opened).
// The judge reads its last message, as it would have at the stop, and the session is told
// what to do next, left to wait, or handed to the human. It runs beside the watchdog: a
// model call takes a while, and the other sessions should not wait for it.
func (s *Server) decideIdle(ctx context.Context, sess *Session, g *Goal) {
	if _, running := s.deciding.LoadOrStore(sess.ID, true); running {
		return
	}
	go func() {
		defer s.deciding.Delete(sess.ID)
		ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
		defer cancel()
		s.idleCheck(ctx, sess, g)
	}()
}

func (s *Server) idleCheck(ctx context.Context, sess *Session, g *Goal) {
	st := s.st
	// the session may have gone back to work, or been checked, while we were reading
	same := func() bool {
		cur, _ := st.Session(ctx, sess.ID)
		ag, _ := st.ActiveGoal(ctx, sess.ID)
		return cur != nil && cur.Status == "idle" && cur.IdleSince != nil && sess.IdleSince != nil &&
			cur.IdleSince.Equal(*sess.IdleSince) && ag != nil && ag.ID == g.ID && ag.RecheckAt == nil
	}
	plain := func() {
		if same() {
			s.wake(ctx, sess, fixedWake(g), "goal", true)
		}
	}
	last := lastAssistantText(s.transcriptOf(ctx, sess))
	if last == "" {
		plain()
		return
	}
	checkOut := ""
	if g.CheckCmd != "" {
		ok, out := s.check(ctx, sess, g)
		if ok {
			if same() {
				s.finish(ctx, sess, "done", "check passed: "+g.CheckCmd)
			}
			return
		}
		checkOut = out
	}
	idle := time.Since(*sess.IdleSince)
	v, err := judge(ctx, s.judgeCfg(sess), g, judgeIn{Last: last, Earlier: s.earlierVerdicts(ctx, g), CheckOut: checkOut, Idle: idle})
	if err != nil {
		log.Printf("judge %s (idle): %v", sess.Name, err)
		st.Event(ctx, sess.ID, "judge_error", head(err.Error(), 300))
		plain()
		return
	}
	if !same() {
		return
	}
	if v.Verdict == "done" && g.CheckCmd != "" { // the command outranks the opinion
		v.Verdict, v.Reason = "continue", "the check command still fails"
	}
	st.Event(ctx, sess.ID, "verdict", v.Verdict+": "+head(v.Reason, 200))
	switch v.Verdict {
	case "done":
		s.finish(ctx, sess, "done", v.Reason)
	case "needs_user": // it is waiting on the human: tell them, and leave it alone
		s.finishAsk(ctx, sess, v.Reason, last)
	case "waiting":
		s.waitFor(ctx, sess, g, v)
	default:
		text := carryOn(time.Since(*sess.IdleSince), v)
		s.wake(ctx, sess, text, "goal: "+head(strings.TrimPrefix(text, fromAA+" "), 200), true)
	}
}

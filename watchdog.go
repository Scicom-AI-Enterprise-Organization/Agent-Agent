package main

import (
	"context"
	"fmt"
	"log"
	"time"
)

// watchdog is the "always awake" part: it notices dead sessions, and types into idle
// sessions that have unread messages or an unfinished goal that nobody is pushing.
func (s *Server) watchdog(ctx context.Context) {
	t := time.NewTicker(s.c().Tick)
	defer t.Stop()
	if err := s.sweep(ctx); err != nil { // right away: restores after a reboot shouldn't wait a tick
		log.Printf("watchdog: %v", err)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.sweep(ctx); err != nil {
				log.Printf("watchdog: %v", err)
			}
		}
	}
}

func (s *Server) sweep(ctx context.Context) error {
	st := s.st
	s.reload() // settings may have been edited by hand
	cfg := s.c()
	s.ticks++
	if s.ticks%4 == 1 { // about once a minute
		s.scan(ctx)
	}
	list, err := st.Sessions(ctx, false)
	if err != nil {
		return err
	}
	alive := s.lifecycle(ctx, list)
	if s.ticks%2 == 0 {
		s.autoResume(ctx, alive)
	}
	now := time.Now()
	for _, sess := range alive {
		if sess.Status != "idle" || sess.IdleSince == nil {
			continue // only idle sessions at their prompt are safe to type into
		}
		if sess.LastWake != nil && now.Sub(*sess.LastWake) < time.Minute {
			continue
		}
		if sess.ResumeTries > 0 {
			continue // stopped on a network error: autoResume owns it
		}
		idleFor := now.Sub(*sess.IdleSince)

		if n := st.UnreadCount(ctx, sess.ID); n > 0 && idleFor >= cfg.MsgWake {
			s.wake(ctx, sess, fmt.Sprintf("%s You have %d new message(s). Read them and act on them.", fromAA, n), "messages", false)
			continue
		}

		g, err := st.ActiveGoal(ctx, sess.ID)
		if err != nil || g == nil {
			continue
		}
		due := (g.RecheckAt != nil && now.After(*g.RecheckAt)) || (g.RecheckAt == nil && idleFor >= cfg.IdleWake)
		if !due {
			continue
		}
		if sess.Wakes >= cfg.MaxWakes {
			s.finish(ctx, sess, "stalled", fmt.Sprintf("woken %d times in a row without a prompt from you", sess.Wakes))
			continue
		}
		_ = st.Exec(ctx, `UPDATE goals SET recheck_at=NULL WHERE id=$1`, g.ID)
		s.wake(ctx, sess, fmt.Sprintf("%s Continue your goal: %s. Check on anything you were waiting for, then keep going until it is done.",
			fromAA, head(g.Text, 300)), "goal", true)
	}
	return nil
}

func (s *Server) wake(ctx context.Context, sess *Session, text, why string, count bool) {
	// goal wakes count toward MaxWakes; message wakes don't
	inc := 0
	if count {
		inc = 1
	}
	_ = s.st.Exec(ctx, `UPDATE sessions SET wakes=wakes+$2, last_wake=now() WHERE id=$1`, sess.ID, inc)
	if err := inject(sess, text); err != nil {
		// back off ~10 minutes so a terminal we can't type into isn't retried every tick
		_ = s.st.Exec(ctx, `UPDATE sessions SET last_wake=now() + interval '9 minutes' WHERE id=$1`, sess.ID)
		s.st.Event(ctx, sess.ID, "wake_failed", why+": "+err.Error())
		log.Printf("wake %s: %v", sess.Name, err)
		return
	}
	s.st.Event(ctx, sess.ID, "wake", why)
}

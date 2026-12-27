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
	s.heartbeat(ctx)
	s.loadBoxes(ctx)
	if s.ticks%4 == 1 { // about once a minute
		s.scan(ctx)
	}
	s.scanCodex(ctx)
	list, err := st.SessionsMine(ctx)
	if err != nil {
		return err
	}
	alive := s.lifecycle(ctx, list)
	if s.ticks%2 == 0 {
		s.limits(ctx, alive)
		s.autoResume(ctx, alive)
	}
	if s.ticks%4 == 0 {
		s.sample(ctx, alive)
		st.expireLocks(ctx)
		s.digestDue(ctx)
		s.ruleChecksDue(ctx, alive)
	}
	now := time.Now()
	if day := now.Format("2006-01-02"); day != s.lastDay {
		s.lastDay = day
		s.prune(ctx)
	}
	for _, sess := range alive {
		// a permission prompt nobody has answered for a while: say so, once
		if sess.Status == "waiting" && now.Sub(sess.LastSeen) > 2*time.Minute {
			key, mark := "perm:"+sess.ID, fmt.Sprint(sess.LastSeen.Unix())
			if st.KV(ctx, key) != mark {
				st.SetKV(ctx, key, mark)
				st.Notify(ctx, sess.ID, "permission", sess.Name+" is waiting at a permission prompt",
					"Approve or deny it in its terminal. The supervisor never answers these for you.")
			}
		}
		if sess.Status != "idle" || sess.IdleSince == nil {
			continue // only idle sessions at their prompt are safe to type into
		}
		if sess.LastWake != nil && now.Sub(*sess.LastWake) < time.Minute {
			continue
		}
		if sess.ResumeTries > 0 || sess.LimitedUntil != nil {
			continue // stopped on a network error or a usage limit: those have their own handling
		}
		idleFor := now.Sub(*sess.IdleSince)

		if n := st.ForMe(ctx, sess.ID); n > 0 && idleFor >= cfg.MsgWake {
			if s.typing(sess) {
				continue // what waits here goes along with the prompt, once it is sent
			}
			s.wake(ctx, sess, fmt.Sprintf("%s You have %d new message(s). Read them and act on them.", fromAA, n), "messages", false)
			continue
		}

		g, err := st.ActiveGoal(ctx, sess.ID)
		if err != nil || g == nil {
			continue
		}
		// planned: a check found it waiting on a job and said when to look again. Otherwise
		// nobody checked it when it stopped, and it is looked at once it has sat idle a while.
		planned := g.RecheckAt != nil
		due := (planned && now.After(*g.RecheckAt)) || (!planned && idleFor >= cfg.IdleWake)
		if !due || s.typing(sess) {
			continue
		}
		if sess.Wakes >= cfg.MaxWakes {
			s.finish(ctx, sess, "stalled", fmt.Sprintf("woken %d times in a row and it never answered", sess.Wakes))
			continue
		}
		switch {
		case planned && g.WakeMsg != "" && cfg.SmartWake:
			// the wait is over: say what it was waiting for, not the goal all over again
			_ = st.Exec(ctx, `UPDATE goals SET recheck_at=NULL WHERE id=$1`, g.ID)
			s.wake(ctx, sess, checkBack(now, idleFor, g.WakeMsg), "check back: "+head(g.WakeMsg, 200), true)
		case !planned && sess.Wakes == 0 && cfg.SmartWake && cfg.Judge == "claude":
			// read its last message first, then tell it what is next, or leave it alone
			s.decideIdle(ctx, sess, g)
		default:
			// working it out is off, the model call failed, or the last wake-up went unanswered
			_ = st.Exec(ctx, `UPDATE goals SET recheck_at=NULL WHERE id=$1`, g.ID)
			s.wake(ctx, sess, fixedWake(g), "goal", true)
		}
	}
	return nil
}

func (s *Server) wake(ctx context.Context, sess *Session, text, why string, count bool) {
	// goal wakes count toward MaxWakes until the session picks one up; message wakes don't
	inc := 0
	if count {
		inc = 1
	}
	if s.typing(sess) {
		return // the next tick looks again
	}
	_ = s.st.Exec(ctx, `UPDATE sessions SET wakes=wakes+$2, last_wake=now() WHERE id=$1`, sess.ID, inc)
	if err := s.rouse(ctx, sess, text); err != nil {
		// back off ~10 minutes so a terminal we can't type into isn't retried every tick
		_ = s.st.Exec(ctx, `UPDATE sessions SET last_wake=now() + interval '9 minutes' WHERE id=$1`, sess.ID)
		s.st.Event(ctx, sess.ID, "wake_failed", why+": "+err.Error())
		log.Printf("wake %s: %v", sess.Name, err)
		return
	}
	s.st.Event(ctx, sess.ID, "wake", why)
}

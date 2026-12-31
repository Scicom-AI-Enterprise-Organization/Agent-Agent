package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

// watchdog is the "always awake" part: it notices dead sessions, and types into idle
// sessions that have unread messages or an unfinished goal that nobody is pushing.
func (s *Server) watchdog(ctx context.Context) {
	t := time.NewTicker(s.c().Tick)
	defer t.Stop()
	mail := time.NewTicker(min(s.c().Tick, 5*time.Second)) // messages do not wait for a whole sweep
	defer mail.Stop()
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
		case <-mail.C:
			s.wakeForMail(ctx)
		}
	}
}

// wakeForMail wakes the idle sessions that have messages waiting.
func (s *Server) wakeForMail(ctx context.Context) {
	list, err := s.st.IdleWithMail(ctx)
	if err != nil {
		return
	}
	for _, sess := range list {
		if sess.PID > 0 && agentAlive(sess) && sess.Boot == bootTime() && s.wakeable(sess) {
			s.mail(ctx, sess)
		}
	}
}

// wakeable: at its prompt, with no wake-up of the last minute still unanswered, and not stopped on a network error or a usage
// limit (those have their own handling). Only such a session is safe to type into.
func (s *Server) wakeable(sess *Session) bool {
	return sess.Status == "idle" && sess.IdleSince != nil && sess.GoneSince == nil &&
		(sess.LastWake == nil || time.Since(*sess.LastWake) >= time.Minute || sess.IdleSince.After(*sess.LastWake)) &&
		sess.ResumeTries == 0 && sess.LimitedUntil == nil
}

// A session that is woken and does not stir is tried again after 2 and 10 minutes, then left alone:
// what is typed there is not getting through, and would only pile up in its input box.
var mailRetry = []time.Duration{0, 2 * time.Minute, 10 * time.Minute}

// mail wakes a session for its messages; true when it has any that are due.
func (s *Server) mail(ctx context.Context, sess *Session) bool {
	n := s.st.ForMe(ctx, sess.ID)
	quiet := s.c().MsgWake
	if n > 0 && quiet > askQuiet && s.st.AskedOf(ctx, sess.ID) {
		quiet = askQuiet // somebody holds its turn open for the answer
	}
	if n == 0 || time.Since(*sess.IdleSince) < quiet {
		return false
	}
	tries := s.st.MailWakes(ctx, sess.ID)
	if tries >= len(mailRetry) {
		if key, mark := "deaf:"+sess.ID, fmt.Sprint(sess.IdleSince.Unix()); s.st.KV(ctx, key) != mark {
			s.st.SetKV(ctx, key, mark)
			s.st.Event(ctx, sess.ID, "wake_failed", fmt.Sprintf("messages: woken %d times and it never answered", tries))
			s.st.Notify(ctx, sess.ID, "deaf", sess.Name+" does not answer",
				fmt.Sprintf("It has %d unread message(s) and was woken %d times without a reaction. Look at its terminal: text may be waiting there unsent.", n, tries))
		}
		return false // its goal, if it has one, has a limit of its own
	}
	if sess.LastWake != nil && tries > 0 && time.Since(*sess.LastWake) < mailRetry[tries] {
		return true
	}
	if !s.inUse(ctx, sess) { // otherwise what waits here goes along with the prompt, once it is sent
		s.wake(ctx, sess, fmt.Sprintf("%s You have %d new message(s). Read them and act on them.", fromAA, n), "messages", false)
	}
	return true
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
	s.watchTeams(ctx, list)
	if s.ticks%2 == 0 {
		s.limits(ctx, alive)
		s.autoResume(ctx, alive)
	}
	if s.ticks%4 == 0 {
		s.sample(ctx, alive)
		st.expireLocks(ctx)
		s.sampleTokens(ctx, alive)
		s.sampleGPUs(ctx)
		s.digestDue(ctx)
		s.backupDue(ctx)
		s.trimDue(ctx)
		s.ruleChecksDue(ctx, alive)
		s.pairsDue(ctx)
		s.pointsDue(ctx, alive)
		s.watchAccounts(ctx)
	}
	now := time.Now()
	if day := now.Format("2006-01-02"); day != s.lastDay {
		s.lastDay = day
		s.prune(ctx)
		s.purgeDue(ctx)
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
		if !s.wakeable(sess) || s.mail(ctx, sess) {
			continue
		}
		idleFor := now.Sub(*sess.IdleSince)

		g, err := st.ActiveGoal(ctx, sess.ID)
		if err != nil || g == nil {
			continue
		}
		// planned: a check found it waiting on a job and said when to look again. Otherwise
		// nobody checked it when it stopped, and it is looked at once it has sat idle a while.
		planned := g.RecheckAt != nil
		due := (planned && now.After(*g.RecheckAt)) || (!planned && idleFor >= cfg.IdleWake)
		if !due || s.inUse(ctx, sess) {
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
	if s.inUse(ctx, sess) {
		return // the next tick looks again
	}
	_ = s.st.Exec(ctx, `UPDATE sessions SET wakes=wakes+$2, last_wake=now() WHERE id=$1`, sess.ID, inc)
	if err := s.rouse(ctx, sess, text); errors.Is(err, errTyping) {
		// its waiter had just gone, and nothing is typed over somebody: as if it was never tried
		_ = s.st.Exec(ctx, `UPDATE sessions SET wakes=wakes-$2, last_wake=$3 WHERE id=$1`, sess.ID, inc, sess.LastWake)
		return
	} else if err != nil {
		// back off ~10 minutes so a terminal we can't type into isn't retried every tick
		_ = s.st.Exec(ctx, `UPDATE sessions SET last_wake=now() + interval '9 minutes' WHERE id=$1`, sess.ID)
		s.st.Event(ctx, sess.ID, "wake_failed", why+": "+err.Error())
		log.Printf("wake %s: %v", sess.Name, err)
		return
	}
	s.st.Event(ctx, sess.ID, "wake", why)
}

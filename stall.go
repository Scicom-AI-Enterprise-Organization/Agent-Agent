package main

// Sessions that stopped on a usage limit: nudging them only burns nudges. They are left
// alone until the limit resets, then resumed.

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	limitRe = regexp.MustCompile(`(?i)usage limit|rate limit|limit reached|hit your limit|reached your limit|out of (extra )?usage|quota exceeded`)
	// "resets 3pm", "resets at 3:30 PM", "reset at 15:00"
	resetRe   = regexp.MustCompile(`(?i)(?:resets?|try again)\s*(?:at|by)?\s*(\d{1,2})(?::(\d{2}))?\s*(am|pm)\b`)
	reset24Re = regexp.MustCompile(`(?i)resets?\s*(?:at|by)?\s*(\d{1,2}):(\d{2})\b`)
	resetInRe = regexp.MustCompile(`(?i)(?:resets?|try again|retry)\s*(?:in|after)\s*(\d+)\s*(second|minute|hour|sec|min|hr|s|m|h)`)
)

func limited(e lastEntry) bool {
	return e.IsAPIErr && (e.Error == "rate_limit" || limitRe.Match(e.Message.Content))
}

// resetTime reads when the limit lifts out of the error text. Zero if it does not say.
func resetTime(text string, now time.Time) time.Time {
	if m := resetInRe.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		unit := time.Second
		switch strings.ToLower(m[2])[0] {
		case 'm':
			unit = time.Minute
		case 'h':
			unit = time.Hour
		}
		return now.Add(time.Duration(n) * unit)
	}
	hour, minute, ok := 0, 0, false
	if m := resetRe.FindStringSubmatch(text); m != nil {
		hour, _ = strconv.Atoi(m[1])
		minute, _ = strconv.Atoi(m[2])
		pm := strings.EqualFold(m[3], "pm")
		if hour == 12 {
			hour = 0
		}
		if pm {
			hour += 12
		}
		ok = hour < 24 && minute < 60
	} else if m := reset24Re.FindStringSubmatch(text); m != nil {
		hour, _ = strconv.Atoi(m[1])
		minute, _ = strconv.Atoi(m[2])
		ok = hour < 24 && minute < 60
	}
	if !ok {
		return time.Time{}
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if !t.After(now) {
		t = t.Add(24 * time.Hour)
	}
	return t
}

// limits parks sessions whose last transcript entry is a usage-limit error, and resumes
// them when the limit should have lifted. A parked session is not nudged or woken.
func (s *Server) limits(ctx context.Context, alive []*Session) {
	cfg, now := s.c(), time.Now()
	if !cfg.AutoResume {
		return
	}
	for _, sess := range alive {
		if s.transcriptOf(ctx, sess) == "" {
			continue
		}
		last, ok := lastTurn(sess.Transcript)
		if !ok || !limited(last) {
			if sess.LimitedUntil != nil {
				_ = s.st.Exec(ctx, `UPDATE sessions SET limited_until=NULL WHERE id=$1`, sess.ID)
				sess.LimitedUntil = nil
			}
			continue
		}
		if sess.LimitedUntil == nil {
			until := resetTime(string(last.Message.Content), now)
			known := !until.IsZero()
			if !known {
				until = now.Add(30 * time.Minute)
			}
			until = until.Add(time.Minute) // a little past the reset
			_ = s.st.Exec(ctx, `UPDATE sessions SET limited_until=$2 WHERE id=$1`, sess.ID, until)
			sess.LimitedUntil = &until
			when := "trying again at " + until.Format("15:04")
			if known {
				when = "resuming at " + until.Format("15:04")
			}
			s.st.Event(ctx, sess.ID, "limited", "hit a usage limit, "+when)
			s.st.Notify(ctx, sess.ID, "limited", sess.Name+" hit a usage limit", "It is left alone and resumed by itself, "+when+".")
			continue
		}
		if now.Before(*sess.LimitedUntil) {
			continue
		}
		// time is up: resume it, and look again in a while in case the limit is still on
		next := now.Add(20 * time.Minute)
		_ = s.st.Exec(ctx, `UPDATE sessions SET limited_until=$2, last_wake=now() WHERE id=$1`, sess.ID, next)
		sess.LimitedUntil = &next
		if err := inject(sess, cfg.ResumeText); err != nil {
			s.st.Event(ctx, sess.ID, "wake_failed", "after usage limit: "+err.Error())
			continue
		}
		s.st.Event(ctx, sess.ID, "resumed", fmt.Sprintf("usage limit should have reset, typed %q", cfg.ResumeText))
	}
}

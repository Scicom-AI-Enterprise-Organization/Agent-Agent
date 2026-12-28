package main

// Sessions that stopped on a usage limit: nudging them only burns nudges. They are left
// alone until the limit resets, then resumed. The same goes, for a minute or so, for a Codex
// session refused with "429 Too Many Requests".

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	limitRe = regexp.MustCompile(`(?i)usage limit|rate limit|limit reached|hit your limit|reached your limit|out of (extra )?usage|quota exceeded`)
	// too many requests at once, which passes in a minute: not the 5-hour or weekly limit
	tooManyRe = regexp.MustCompile(`(?i)\b429 Too Many Requests`)
	// "Try again at 2026-12-28 14:21:50 UTC"
	resetFullRe = regexp.MustCompile(`(?i)(?:resets?|try again)\s*(?:at|on)?\s*(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2}:\d{2})(?:\.\d+)?\s*(UTC|GMT|Z)?`)
	// "resets 3pm", "resets at 3:30 PM", "reset at 15:00"
	resetRe   = regexp.MustCompile(`(?i)(?:resets?|try again)\s*(?:at|by)?\s*(\d{1,2})(?::(\d{2}))?\s*(am|pm)\b`)
	reset24Re = regexp.MustCompile(`(?i)resets?\s*(?:at|by)?\s*(\d{1,2}):(\d{2})\b`)
	resetInRe = regexp.MustCompile(`(?i)(?:resets?|try again|retry)\s*(?:in|after)\s*(\d+)\s*(second|minute|hour|sec|min|hr|s|m|h)`)
	// "resets Dec 24 at 2pm", "resets Dec 24, 2:30 PM" (the weekly limit names the day)
	resetDateRe = regexp.MustCompile(`(?i)resets?\s*(?:on\s+)?(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\.?\s+(\d{1,2})(?:st|nd|rd|th)?,?\s*(?:at\s+)?(\d{1,2})(?::(\d{2}))?\s*(am|pm)?`)
	// "(Asia/Kuala_Lumpur)": the zone the reset time is written in
	resetZoneRe = regexp.MustCompile(`\(([A-Za-z]+(?:/[A-Za-z0-9_+-]+)+|UTC)\)`)
)

var months = map[string]time.Month{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}

// clock12 turns "2" + "pm" into 14; no am/pm leaves it as written.
func clock12(h int, ampm string) int {
	if ampm == "" {
		return h
	}
	if h == 12 {
		h = 0
	}
	if strings.EqualFold(ampm, "pm") {
		h += 12
	}
	return h
}

const tooManyErr = "too_many_requests"

func limited(e lastEntry) bool {
	return e.IsAPIErr && (e.Error == "rate_limit" || e.Error == tooManyErr || limitRe.Match(e.Message.Content))
}

// limitName: what a parked session is waiting for, in words.
func (x *Session) limitName() string {
	if x.LimitedBy == tooManyErr {
		return "too many requests"
	}
	return "usage limit"
}

// retryAt: when to try again after a 429 written at `written`, with `tries` resumes just before it
// that ended the same way. The time it gives, or a minute; never sooner than 2, 4, 8 and then 15
// minutes when it keeps being refused.
func retryAt(text string, written time.Time, tries int) time.Time {
	wait := time.Minute
	at := resetTime(text, written)
	if tries > 0 {
		wait = min(time.Minute<<min(tries, 4), 15*time.Minute)
	}
	if at.IsZero() || tries > 0 && at.Before(written.Add(wait)) {
		at = written.Add(wait)
	}
	return at.Add(5 * time.Second) // a little past it
}

// refusals: resumes after a 429 that followed one another, and when the last one was typed.
type refusals struct {
	n  int
	at time.Time
}

const tooManyText = fromAA + ` Codex stopped on "429 Too Many Requests" before you were finished. Carry on from where you stopped.`

// resetTime reads when the limit lifts out of the error text, written at `now`. Zero if it
// does not say.
func resetTime(text string, now time.Time) time.Time {
	if m := resetZoneRe.FindStringSubmatch(text); m != nil {
		if loc, err := time.LoadLocation(m[1]); err == nil {
			now = now.In(loc)
		}
	}
	if m := resetFullRe.FindStringSubmatch(text); m != nil {
		loc := now.Location()
		if m[3] != "" {
			loc = time.UTC
		}
		t, err := time.ParseInLocation("2006-01-02 15:04:05", m[1]+" "+m[2], loc)
		if err != nil {
			return time.Time{}
		}
		return t.In(now.Location())
	}
	if m := resetDateRe.FindStringSubmatch(text); m != nil {
		day, _ := strconv.Atoi(m[2])
		hour, _ := strconv.Atoi(m[3])
		minute, _ := strconv.Atoi(m[4])
		hour = clock12(hour, m[5])
		if day < 1 || day > 31 || hour > 23 || minute > 59 {
			return time.Time{}
		}
		t := time.Date(now.Year(), months[strings.ToLower(m[1])[:3]], day, hour, minute, 0, 0, now.Location())
		if t.Before(now.AddDate(0, -6, 0)) { // "resets Jan 2", written in late December
			t = t.AddDate(1, 0, 0)
		}
		return t
	}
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
		hour = clock12(hour, m[3])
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
//
// The reset time is read from the limit message as of when it was written, each time a new one
// appears, so a resume that hits the limit again waits for the new reset instead of typing
// again soon. When the message gives no time, tries back off (20 min, 40, 80, up to 3 h). A
// session is also tried as soon as the account in use changes to one with room.
//
// A 429 is over sooner: Codex has retried for some minutes by then and says when to try again, about
// a minute later. You are told only when it is refused three times running.
func (s *Server) limits(ctx context.Context, alive []*Session) {
	cfg, now := s.c(), time.Now()
	if !cfg.AutoResume {
		return
	}
	if s.limTries == nil {
		s.limTries, s.limAcct, s.limMsg, s.refused = map[string]int{}, map[string]string{}, map[string]string{}, map[string]refusals{}
	}
	type inUse struct {
		acct string
		room bool
	}
	use := map[string]inUse{}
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
			delete(s.limTries, sess.ID)
			delete(s.limAcct, sess.ID)
			delete(s.limMsg, sess.ID)
			continue
		}
		if sess.Agent == "codex" && s.st.partnerOf(ctx, sess.ID) != "" {
			continue // no terminal to type into: a partner is asked again by the ask itself (direct.go)
		}
		by := ""
		if last.Error == tooManyErr {
			by = tooManyErr
		}
		who := "Claude"
		if sess.Agent == "codex" {
			who = "Codex"
		}
		u, read := use[who]
		if !read {
			if who == "Codex" {
				u.acct, u.room = s.codexAcct()
			} else {
				u.acct, u.room = s.claudeAccount(ctx)
			}
			use[who] = u
		}
		key := last.Timestamp.String() + string(last.Message.Content)
		if sess.LimitedUntil == nil || s.limMsg[sess.ID] != key {
			// a new limit message (or one not read since the supervisor started): when does it lift?
			first := sess.LimitedUntil == nil
			s.limMsg[sess.ID] = key
			if first {
				s.limAcct[sess.ID] = u.acct
			}
			written := last.Timestamp.In(now.Location()) // logs are in UTC; "9:25 PM" means here
			if last.Timestamp.IsZero() || written.After(now) {
				written = now
			}
			until, when := resetTime(string(last.Message.Content), written), ""
			switch {
			case by == tooManyErr:
				if r := s.refused[sess.ID]; written.Sub(r.at) > 30*time.Minute {
					delete(s.refused, sess.ID)
				}
				// sessions are refused together: spread out, so that they do not all come back at once
				until = retryAt(string(last.Message.Content), written, s.refused[sess.ID].n).Add(time.Duration(sess.Num%4) * 10 * time.Second)
				when = "trying again at " + stamp(until, now)
			case !until.IsZero():
				until = until.Add(time.Minute) // a little past the reset
				when = "resuming at " + stamp(until, now)
			case first:
				until = now.Add(30 * time.Minute)
				when = "trying again at " + stamp(until, now)
			default:
				until = *sess.LimitedUntil // no time given: keep the back-off
			}
			if sess.LimitedUntil == nil || !until.Equal(*sess.LimitedUntil) {
				_ = s.st.Exec(ctx, `UPDATE sessions SET limited_until=$2, limited_by=$3 WHERE id=$1`, sess.ID, until, by)
				sess.LimitedUntil, sess.LimitedBy = &until, by
				if by == tooManyErr {
					s.st.Event(ctx, sess.ID, "limited", "429 Too Many Requests, "+when)
					if n := s.refused[sess.ID].n; n == 2 { // once per run of refusals
						s.st.Notify(ctx, sess.ID, "limited", sess.Name+" keeps being refused", "Codex answered \"429 Too Many Requests\" three times in a row. It is still retried by itself, "+when+".")
					}
				} else if until.After(now) {
					if first {
						s.st.Event(ctx, sess.ID, "limited", "hit a usage limit, "+when)
						s.st.Notify(ctx, sess.ID, "limited", sess.Name+" hit a usage limit", "It is left alone and resumed by itself, "+when+".")
					} else {
						s.st.Event(ctx, sess.ID, "limited", "still at its usage limit, "+when)
					}
				}
			}
		}
		// you switched to an account with room: try it on that one now
		if by == "" && u.room && u.acct != "" && u.acct != s.limAcct[sess.ID] && !s.typing(sess) {
			s.limAcct[sess.ID] = u.acct
			s.resumeLimited(ctx, sess, now, cfg.ResumeText, "the "+who+" account in use changed to one with room")
			continue
		}
		if now.Before(*sess.LimitedUntil) {
			continue
		}
		if by == tooManyErr {
			s.resumeLimited(ctx, sess, now, tooManyText, "after 429 Too Many Requests")
			continue
		}
		s.resumeLimited(ctx, sess, now, cfg.ResumeText, "usage limit should have reset")
	}
}

// resumeLimited types the resume text into a parked session and parks it again for a while,
// longer each time, in case the limit is still on.
func (s *Server) resumeLimited(ctx context.Context, sess *Session, now time.Time, text, why string) {
	if s.typing(sess) {
		return
	}
	s.limTries[sess.ID]++
	wait := 20 * time.Minute << min(s.limTries[sess.ID]-1, 4)
	if wait > 3*time.Hour {
		wait = 3 * time.Hour
	}
	if sess.LimitedBy == tooManyErr {
		wait /= 4 // only matters when what is typed starts nothing
		s.refused[sess.ID] = refusals{s.refused[sess.ID].n + 1, now}
	}
	next := now.Add(wait)
	_ = s.st.Exec(ctx, `UPDATE sessions SET limited_until=$2, last_wake=now() WHERE id=$1`, sess.ID, next)
	sess.LimitedUntil = &next
	if err := s.typeIn(sess, text); err != nil {
		s.st.Event(ctx, sess.ID, "wake_failed", "after usage limit: "+err.Error())
		return
	}
	s.st.Event(ctx, sess.ID, "resumed", fmt.Sprintf("%s, typed %q", why, text))
}

// claudeAccount: the Claude account in use (cswap's number for it) and whether it has room
// in both its 5-hour and weekly windows. Empty without cswap. Read from cswap's cached list.
func (s *Server) claudeAccount(ctx context.Context) (string, bool) {
	if cswapBin() == "" {
		return "", false
	}
	body, _, err := accounts(ctx, false)
	if err != nil {
		return "", false
	}
	var list struct {
		Accounts []struct {
			Number   json.Number `json:"number"`
			Active   bool        `json:"active"`
			UsableAt *string     `json:"usableAt"`
			Usage    *struct {
				FiveHour *struct{ Pct float64 } `json:"fiveHour"`
				SevenDay *struct{ Pct float64 } `json:"sevenDay"`
			} `json:"usage"`
		} `json:"accounts"`
	}
	if json.Unmarshal(body, &list) != nil {
		return "", false
	}
	for _, a := range list.Accounts {
		if !a.Active {
			continue
		}
		room := a.UsableAt == nil && a.Usage != nil
		if room && a.Usage.FiveHour != nil && a.Usage.FiveHour.Pct >= 100 {
			room = false
		}
		if room && a.Usage.SevenDay != nil && a.Usage.SevenDay.Pct >= 100 {
			room = false
		}
		return a.Number.String(), room
	}
	return "", false
}

// stamp: "19:20" today, "Thu 24 Dec 14:01" further off.
func stamp(t, now time.Time) string {
	t = t.In(now.Location())
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("Mon 2 Jan 15:04")
}

package main

// How much of Claude's and Codex's limits is used, for the agents themselves: either kind can look
// before it hands the other work, or starts something big of its own.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const codexFresh = time.Minute // an answer of Codex this old is still good for an agent that asks

// weekClash: a reading from Codex's logs that is about another window than the one known to be
// running. OpenAI sometimes starts a new week early, and for some minutes one session is then told "0%"
// while another still gets the old number: the newest line in the logs may be either, so Codex itself
// is asked.
func weekClash(known, got []codexWindow, now time.Time) bool {
	for _, k := range known {
		if !now.Before(k.ResetsAt) {
			continue
		}
		for _, g := range got {
			if d := g.ResetsAt.Sub(k.ResetsAt); g.Label == k.Label && now.Before(g.ResetsAt) && (d > 15*time.Minute || d < -15*time.Minute) {
				return true
			}
		}
	}
	return false
}

// quotaOp is the tool `quota`: which is "claude", "codex" or empty for both.
func (s *Server) quotaOp(ctx context.Context, which string) (string, error) {
	which = strings.ToLower(strings.TrimSpace(which))
	if which != "" && which != "claude" && which != "codex" {
		return "", errors.New("agent is claude or codex, or leave it out for both")
	}
	var out []string
	if which != "codex" {
		out = append(out, s.claudeQuota(ctx))
	}
	if which != "claude" {
		s.codexAskNow(ctx)
		now := time.Now()
		if t := quotaLine("Codex", s.codexUse(), now); t != "" {
			out = append(out, t)
		} else {
			out = append(out, "Codex: not known (not installed, not logged in, or it did not answer).")
		}
	}
	return strings.Join(out, "\n"), nil
}

func (s *Server) claudeQuota(ctx context.Context) string {
	if cswapBin() == "" {
		return "Claude: not known (claude-swap, the command cswap, is not installed)."
	}
	body, _, err := accounts(ctx, false)
	if err != nil {
		return "Claude: not known (" + head(oneLine(err.Error()), 200) + ")."
	}
	if t := quotaLine("Claude", claudeUse(body), time.Now()); t != "" {
		return t
	}
	return "Claude: not known (no account in use)."
}

// quotaLine says how full the account in use is, without saying whose it is.
func quotaLine(name string, list []acctUse, now time.Time) string {
	for _, a := range list {
		if !a.Active || len(a.Windows) == 0 {
			continue
		}
		models := ""
		for _, w := range a.Windows {
			models += " " + strings.ToLower(w.Model)
		}
		most, parts := 0.0, []string{}
		for _, w := range a.live(now, models) {
			t := fmt.Sprintf("%s %.0f%%", w.Label, w.Pct)
			if !w.Resets.IsZero() {
				t += " (resets " + stamp(w.Resets, now) + ")"
			}
			if w.Model == "" { // a model's own limit stops that model only
				most = max(most, w.Pct)
			}
			parts = append(parts, t)
		}
		if now.Before(a.FreeAt) {
			most = 100
			parts = append(parts, "at its limit until "+stamp(a.FreeAt, now))
		}
		return fmt.Sprintf("%s quota: %.0f%% used. By window: %s.", name, most, strings.Join(parts, ", "))
	}
	return ""
}

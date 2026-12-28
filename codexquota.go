package main

// Codex's quota: after every turn Codex writes the account's rate limits (the 5-hour and weekly
// windows, how much of each is used and when it resets) into the rollout. The newest of those
// is the quota as of the last Codex turn. (After a new login Codex itself is asked: codexAskOne.)
//
// Once the limit is reached, turns are refused and what they write has no percentages: then the
// refusal itself says that a window is full, and until when.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type codexWindow struct {
	Label    string    `json:"label"`
	Pct      float64   `json:"pct"`
	Minutes  int       `json:"window_minutes"`
	ResetsAt time.Time `json:"resets_at"`
	Reset    bool      `json:"reset"` // it reset after the reading: the window starts again at 0
}

type codexQuotaInfo struct {
	Plan    string        `json:"plan"`
	AsOf    time.Time     `json:"as_of"` // the Codex turn the reading comes from
	Windows []codexWindow `json:"windows"`
	Reached string        `json:"reached,omitempty"` // Codex said a limit was reached
	Session string        `json:"session,omitempty"` // the rollout it was read from
}

var cqMu sync.Mutex
var cqAt time.Time
var cqVal *codexQuotaInfo

func windowLabel(min int) string {
	switch {
	case min == 300:
		return "5 h"
	case min == 10080:
		return "7 days"
	case min%1440 == 0:
		return strconv.Itoa(min/1440) + " days"
	case min%60 == 0:
		return strconv.Itoa(min/60) + " h"
	}
	return strconv.Itoa(min) + " min"
}

// codexQuota is the newest quota reading in the rollouts of the last week, or nil when Codex has
// not run (or is not installed). Read again at most every 30 s.
func codexQuota() *codexQuotaInfo {
	cqMu.Lock()
	defer cqMu.Unlock()
	if time.Since(cqAt) < 30*time.Second {
		return cqVal
	}
	cqAt, cqVal = time.Now(), readCodexQuota(filepath.Join(codexHome(), "sessions"), time.Now())
	return cqVal
}

func readCodexQuota(dir string, now time.Time) *codexQuotaInfo {
	type file struct {
		path string
		mod  time.Time
	}
	var files []file
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !isCodexRollout(p) {
			return nil
		}
		if fi, err := d.Info(); err == nil && now.Sub(fi.ModTime()) < 8*24*time.Hour {
			files = append(files, file{p, fi.ModTime()})
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	type window struct {
		Used     float64 `json:"used_percent"`
		Minutes  int     `json:"window_minutes"`
		ResetsAt int64   `json:"resets_at"`
	}
	var best *codexQuotaInfo
	var hit, until time.Time // the newest turn refused for the limit, and when it said to try again
	for i, f := range files {
		// refused turns leave short rollouts without a reading: look past them for one that has it
		if i >= 6 && best != nil || i >= 40 {
			break
		}
		tailLines(f.path, func(b []byte) {
			if containsBytes(b, []byte(`"usage_limit`)) {
				var l rolloutLine
				if json.Unmarshal(b, &l) == nil && l.Payload.Error != nil && strings.HasPrefix(l.Payload.Error.Info.Kind, "usage_limit") && l.Timestamp.After(hit) {
					hit, until = l.Timestamp, resetTime(l.Payload.Error.Message, l.Timestamp.In(now.Location()))
				}
				return
			}
			if !containsBytes(b, []byte(`"rate_limits"`)) {
				return
			}
			var l struct {
				Timestamp time.Time `json:"timestamp"`
				Payload   struct {
					Type   string `json:"type"`
					Limits *struct {
						Primary   *window `json:"primary"`
						Secondary *window `json:"secondary"`
						Plan      string  `json:"plan_type"`
						Reached   *string `json:"rate_limit_reached_type"`
					} `json:"rate_limits"`
				} `json:"payload"`
			}
			if json.Unmarshal(b, &l) != nil || l.Payload.Type != "token_count" || l.Payload.Limits == nil {
				return
			}
			rl := l.Payload.Limits
			if rl.Primary == nil && rl.Secondary == nil { // another limit (a model's own) with nothing to show
				return
			}
			if best != nil && !l.Timestamp.After(best.AsOf) {
				return
			}
			q := &codexQuotaInfo{Plan: rl.Plan, AsOf: l.Timestamp, Session: filepath.Base(f.path)}
			if rl.Reached != nil {
				q.Reached = *rl.Reached
			}
			for _, w := range []*window{rl.Primary, rl.Secondary} {
				if w == nil || w.Minutes <= 0 {
					continue
				}
				cw := codexWindow{Label: windowLabel(w.Minutes), Pct: w.Used, Minutes: w.Minutes, ResetsAt: time.Unix(w.ResetsAt, 0)}
				if w.ResetsAt > 0 && now.After(cw.ResetsAt) {
					cw.Pct, cw.Reset = 0, true
				}
				q.Windows = append(q.Windows, cw)
			}
			best = q
		})
	}
	if best != nil && hit.After(best.AsOf) {
		best.refused(hit, until, now)
	}
	if best != nil && best.Reached != "" {
		// a limit that was reached is over once no window is still full
		full := false
		for _, w := range best.Windows {
			full = full || w.Pct >= 100
		}
		if !full {
			best.Reached = ""
		}
	}
	return best
}

// refused puts a turn that was refused for the limit into an older reading: one window was full at
// `hit`. It is the one that resets when the refusal said to try again (`until`, zero if it did not
// say), else the fullest one.
func (q *codexQuotaInfo) refused(hit, until, now time.Time) {
	q.AsOf = hit
	var full *codexWindow
	for i := range q.Windows {
		w := &q.Windows[i]
		if d := w.ResetsAt.Sub(until); !until.IsZero() && d > -2*time.Minute && d < 2*time.Minute {
			full = w
			break
		}
		if until.IsZero() && w.ResetsAt.After(hit) && (full == nil || w.Pct > full.Pct) {
			full = w
		}
	}
	if full == nil && !until.IsZero() { // a window that began after the reading: the shortest that lasts so long
		for i := range q.Windows {
			w := &q.Windows[i]
			if time.Duration(w.Minutes)*time.Minute+2*time.Minute >= until.Sub(hit) && (full == nil || w.Minutes < full.Minutes) {
				full = w
			}
		}
		if full != nil {
			full.ResetsAt = until
		}
	}
	if full == nil {
		return
	}
	if full.Reset = !now.Before(full.ResetsAt); full.Reset {
		full.Pct = 0
		return
	}
	full.Pct, q.Reached = 100, full.Label
}

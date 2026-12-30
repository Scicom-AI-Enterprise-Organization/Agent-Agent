package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWeekClash(t *testing.T) {
	now := time.Now()
	week := func(pct float64, in time.Duration) []codexWindow {
		return []codexWindow{{Label: "7 days", Pct: pct, Minutes: 10080, ResetsAt: now.Add(in)}}
	}
	for _, c := range []struct {
		what       string
		known, got []codexWindow
		want       bool
	}{
		{"the same week", week(90, 50*time.Hour), week(91, 50*time.Hour+time.Second), false},
		{"another week while this one runs", week(96, 141*time.Hour), week(0, 168*time.Hour), true},
		{"this one is over", week(96, -time.Minute), week(0, 168*time.Hour), false},
		{"an old reading", week(3, 168*time.Hour), week(96, -time.Minute), false},
		{"only another window", week(3, 168*time.Hour), []codexWindow{{Label: "5 h", ResetsAt: now.Add(time.Hour)}}, false},
		{"nothing known", nil, week(5, time.Hour), false},
	} {
		if got := weekClash(c.known, c.got, now); got != c.want {
			t.Errorf("%s: %v", c.what, got)
		}
	}
}

// One session is told "0%, a new week" while Codex itself last said 96%: its own answer counts until it
// is asked again, which is only now and then. What the logs say about the same week counts.
func TestCodexQuotaDoubt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	_ = os.WriteFile(filepath.Join(home, "auth.json"), []byte("{}"), 0o600)
	now := time.Now()
	logs := func(pct float64, in time.Duration) {
		cqMu.Lock()
		cqAt, cqVal = time.Now(), &codexQuotaInfo{Plan: "plus", AsOf: time.Now(), Windows: []codexWindow{{Label: "7 days", Pct: pct, Minutes: 10080, ResetsAt: now.Add(in)}}}
		cqMu.Unlock()
	}
	defer func() { cqMu.Lock(); cqAt, cqVal = time.Time{}, nil; cqMu.Unlock() }()
	s := &Server{}
	s.cx.read = true
	s.cx.one = codexOne{mark: loginMark(home), at: now, acct: &codexAccount{Plan: "plus", ReadAt: now.Add(-time.Minute),
		Windows: []codexWindow{{Label: "7 days", Pct: 96, Minutes: 10080, ResetsAt: now.Add(141 * time.Hour)}}}}
	is := func(what string, want float64) {
		t.Helper()
		if q := s.codexNow(); q == nil || q.Windows[0].Pct != want {
			t.Errorf("%s: %+v, want %v", what, q, want)
		}
	}
	logs(0, 168*time.Hour)
	is("another week in the logs", 96)
	s.codexAskOne(context.Background(), false) // asked a moment ago: not again yet
	if s.cx.one.at != now {
		t.Error("asked again at once")
	}
	logs(97, 141*time.Hour)
	is("the same week in the logs", 97)
	s.codexAskOne(context.Background(), false)
	logs(0, 168*time.Hour)
	is("…and that is kept when the other one turns up again", 97)
}

func TestQuotaLine(t *testing.T) {
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	list := []acctUse{
		{Name: "a@example.com", Windows: []useWindow{{Label: "7 days", Pct: 1}}},
		{Name: "b@example.com", Active: true, Windows: []useWindow{{Label: "5 h", Pct: 80, Resets: now.Add(-time.Hour)},
			{Label: "7 days", Pct: 41, Resets: now.Add(30 * time.Hour)}, {Label: "Oak 7 days", Model: "Oak", Pct: 90}}},
	}
	if got, want := quotaLine("Claude", list, now), "Claude quota: 41% used. By window: 5 h 0%, 7 days 41% (resets Thu 31 Dec 15:00), Oak 7 days 90%."; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	list[1].FreeAt = now.Add(time.Hour)
	if got, want := quotaLine("Claude", list, now), "Claude quota: 100% used. By window: 5 h 0%, 7 days 41% (resets Thu 31 Dec 15:00), Oak 7 days 90%, at its limit until 10:00."; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := quotaLine("Codex", list[:1], now); got != "" {
		t.Errorf("nobody in use: %s", got)
	}
}

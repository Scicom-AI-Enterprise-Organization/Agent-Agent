package main

import (
	"testing"
	"time"
)

func TestBucketOf(t *testing.T) {
	for _, c := range []struct {
		edges []float64
		v     float64
		want  int
	}{
		{doneMinEdges, 0, 0}, {doneMinEdges, 14.9, 0}, {doneMinEdges, 15, 1}, {doneMinEdges, 59, 1}, {doneMinEdges, 60, 2},
		{doneMinEdges, 479, 3}, {doneMinEdges, 1440, 5}, {doneMinEdges, 9000, 5},
		{doneNudgeEdges, 0, 0}, {doneNudgeEdges, 1, 1}, {doneNudgeEdges, 2, 1}, {doneNudgeEdges, 3, 2}, {doneNudgeEdges, 20, 4}, {doneNudgeEdges, 21, 5},
	} {
		if got := bucketOf(c.edges, c.v); got != c.want {
			t.Errorf("bucketOf(%v, %v) = %d, want %d", c.edges, c.v, got, c.want)
		}
	}
}

func TestMedian(t *testing.T) {
	if got := median(nil); got != -1 {
		t.Errorf("median of nothing = %v, want -1", got)
	}
	if got := median([]float64{9, 1, 5}); got != 5 {
		t.Errorf("median = %v, want 5", got)
	}
	if got := median([]float64{4, 1, 2, 3}); got != 2.5 {
		t.Errorf("median = %v, want 2.5", got)
	}
}

func TestTroubleKind(t *testing.T) {
	for _, c := range [][3]string{
		{"limited", "hit a usage limit, resuming at 14:00", "limit"},
		{"limited", "still at its usage limit, resuming at 15:00", ""}, // the same limit again
		{"stop_failure", "API Error: 529", "error"},
		{"dead", "pid 4 gone", "died"},
		{"wake_failed", "resume: no terminal", "wake"},
		{"goal_stalled", "hit 25 nudges", "stalled"},
		{"judge_error", "exit 1", "other"},
		{"telegram_failed", "blocked: x", "other"},
		{"nudge", "3/25", ""},
		{"goal_done", "", ""},
	} {
		if got := troubleKind(c[0], c[1]); got != c[2] {
			t.Errorf("troubleKind(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestAskWaits(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	ago := func(min int) time.Time { return now.Add(-time.Duration(min) * time.Minute) }
	evs := []askEvent{
		{"a", "goal_blocked", ago(300)},
		{"b", "goal_set", ago(290)},      // nothing was asked: not a wait
		{"a", "goal_blocked", ago(280)},  // asked again before the answer: the wait started at the first
		{"a", "goal_reopened", ago(260)}, // 40 min
		{"b", "goal_blocked", ago(200)},
		{"b", "goal_cancelled", ago(197)}, // 3 min
		{"c", "goal_blocked", ago(120)},   // still waiting
		{"d", "goal_blocked", ago(100)},   // its goal went some other way: left out
		{"a", "goal_blocked", ago(90)},
		{"a", "goal_done", ago(80)}, // 10 min
	}
	got := askWaits(evs, map[string]bool{"c": true, "d": false}, now)
	want := []int{1, 1, 1, 0, 0}
	for i := range want {
		if got.Buckets[i] != want[i] {
			t.Errorf("buckets = %v, want %v", got.Buckets, want)
			break
		}
	}
	if got.Open != 1 || got.MedianMin != 10 || got.WaitedMin != 40+3+10+120 {
		t.Errorf("open %d, median %v, waited %d; want 1, 10, 173", got.Open, got.MedianMin, got.WaitedMin)
	}
	if none := askWaits(nil, nil, now); none.MedianMin != -1 || none.Open != 0 || len(none.Buckets) != 5 {
		t.Errorf("nothing asked: %+v", none)
	}
}

func TestThinUsage(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	var pts []usagePoint
	for i := 0; i < 24; i++ { // two hours, a reading every five minutes
		pts = append(pts, usagePoint{T: t0.Add(time.Duration(i) * 5 * time.Minute), Pct: float64(i % 7)})
	}
	if got := thinUsage(pts, usageEvery, false, 0); len(got) != 24 {
		t.Errorf("at the step they were read at, all stay: %d", len(got))
	}
	got := thinUsage(pts, 30*time.Minute, false, 0)
	if len(got) != 4 || got[0].Pct != pts[5].Pct || !got[3].T.Equal(pts[23].T) {
		t.Errorf("the last of every half hour: %+v", got)
	}
	peak := thinUsage(pts, time.Hour, true, 0)
	if len(peak) != 2 || peak[0].Pct != 6 || peak[1].Pct != 6 {
		t.Errorf("the highest of every hour: %+v", peak)
	}
	// a day is a local day: at UTC+8, 16:00 UTC starts the next one
	day := []usagePoint{{T: t0.Add(15 * time.Hour), Pct: 10}, {T: t0.Add(17 * time.Hour), Pct: 20}}
	if got := thinUsage(day, 24*time.Hour, true, 8*3600); len(got) != 2 {
		t.Errorf("two local days, got %d", len(got))
	}
	if got := thinUsage(day, 24*time.Hour, true, 0); len(got) != 1 || got[0].Pct != 20 {
		t.Errorf("one UTC day and its highest, got %+v", got)
	}
}

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSplitCheck(t *testing.T) {
	cases := []struct{ in, goal, check string }{
		{"MOS at least 3.0 | check: python score.py --min 3.0", "MOS at least 3.0", "python score.py --min 3.0"},
		{"all tests pass\ncheck: pytest -q | tail -1", "all tests pass", "pytest -q | tail -1"},
		{"just a goal with no command", "just a goal with no command", ""},
		{"check: nothing before it", "check: nothing before it", ""},
		{"goal one |  CHECK :  true  ", "goal one", "true"},
	}
	for _, c := range cases {
		g, k := splitCheck(c.in)
		if g != c.goal || k != c.check {
			t.Errorf("splitCheck(%q) = (%q, %q), want (%q, %q)", c.in, g, k, c.goal, c.check)
		}
	}
}

func TestRunCheck(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	if ok, out := runCheck(ctx, dir, "echo fine", 5*time.Second); !ok || out != "fine" {
		t.Errorf("passing check: ok=%v out=%q", ok, out)
	}
	if ok, out := runCheck(ctx, dir, "echo nope; exit 3", 5*time.Second); ok || !strings.Contains(out, "nope") || !strings.Contains(out, "exit 3") {
		t.Errorf("failing check: ok=%v out=%q", ok, out)
	}
	start := time.Now()
	ok, out := runCheck(ctx, dir, "sleep 30", 300*time.Millisecond)
	if ok || !strings.Contains(out, "timed out") || time.Since(start) > 5*time.Second {
		t.Errorf("a check that hangs must be cut off: ok=%v out=%q after %s", ok, out, time.Since(start))
	}
	if ok, out := runCheck(ctx, dir, "pwd", 5*time.Second); !ok || !strings.HasSuffix(out, dir[strings.LastIndex(dir, "/"):]) {
		t.Errorf("the check runs in the session's folder: %q", out)
	}
}

func TestSigOf(t *testing.T) {
	a := sigOf("Attempt 3 failed at 12:04: connection timeout to the staging database after 30 seconds.")
	b := sigOf("Attempt 4 failed at 12:09:   connection timeout to the staging database after 31 seconds.")
	c := sigOf("Fixed the timeout. Now the schema migration fails on the users table instead.")
	if a == "" || a != b {
		t.Errorf("the same message with different numbers should match: %q vs %q", a, b)
	}
	if a == c {
		t.Error("a different message must not match")
	}
	if sigOf("ok done") != "" {
		t.Error("a very short message says too little to compare")
	}
}

func TestLimitedAndResetTime(t *testing.T) {
	entry := func(text, code string) lastEntry {
		var e lastEntry
		e.IsAPIErr, e.Error = true, code
		b, _ := json.Marshal([]map[string]string{{"type": "text", "text": text}})
		e.Message.Content = b
		return e
	}
	if !limited(entry("You've hit your limit · resets 3pm (Asia/Kuala_Lumpur)", "")) || !limited(entry("anything", "rate_limit")) {
		t.Error("usage-limit errors should be recognised")
	}
	if limited(entry("Can't reach the API server (ENOTFOUND)", "")) {
		t.Error("a network error is not a usage limit")
	}
	e := entry("hit your limit", "")
	e.IsAPIErr = false
	if limited(e) {
		t.Error("ordinary text that mentions a limit is not an error")
	}

	now := time.Date(2026, 12, 12, 10, 30, 0, 0, time.Local)
	for text, want := range map[string]time.Time{
		"Usage limit reached · resets 3pm":        time.Date(2026, 12, 12, 15, 0, 0, 0, time.Local),
		"limit reached, resets at 3:30 PM":        time.Date(2026, 12, 12, 15, 30, 0, 0, time.Local),
		"resets 9am":                              time.Date(2026, 12, 13, 9, 0, 0, 0, time.Local), // already past today
		"resets 12am":                             time.Date(2026, 12, 13, 0, 0, 0, 0, time.Local),
		"rate limited, resets at 18:05":           time.Date(2026, 12, 12, 18, 5, 0, 0, time.Local),
		"Rate limit hit. Try again in 45 minutes": now.Add(45 * time.Minute),
	} {
		if got := resetTime(text, now); !got.Equal(want) {
			t.Errorf("resetTime(%q) = %s, want %s", text, got.Format("01-02 15:04"), want.Format("01-02 15:04"))
		}
	}
	if !resetTime("You have hit your usage limit.", now).IsZero() {
		t.Error("no time in the message means no time")
	}
}

func TestDigestRender(t *testing.T) {
	d := &Digest{Until: time.Date(2026, 12, 12, 8, 0, 0, 0, time.Local)}
	d.Totals.Done, d.Totals.Blocked, d.Totals.Active, d.Totals.Nudges, d.Totals.WorkingMin = 1, 1, 1, 12, 185
	d.Sessions = []*DigestSession{
		{Name: "gpuplatform", Blocked: []DigestGoal{{Text: "deploy the proxy", Note: "Which egress IP?"}}},
		{Name: "ivanti-cli", Done: []DigestGoal{{Text: "reconnect after sleep", Note: "5 cycles verified"}}},
		{Name: "tts", Active: &DigestGoal{Text: "TTFB under 180 ms"}, Nudges: 4, WorkingMin: 130, Progress: []string{"203 ms now"}},
	}
	out := d.render()
	for _, want := range []string{"1 goal done", "1 waiting on you", "12 nudges", "3 h 5 min of agent work",
		"gpuplatform needs you: Which egress IP?", "ivanti-cli: reconnect after sleep", "5 cycles verified",
		"tts: TTFB under 180 ms (2 h 10 min working, 4 nudges)", "latest: 203 ms now"} {
		if !strings.Contains(out, want) {
			t.Errorf("digest is missing %q:\n%s", want, out)
		}
	}
	empty := (&Digest{Until: time.Now()}).render()
	if !strings.Contains(empty, "Nothing happened") {
		t.Errorf("an empty day should say so:\n%s", empty)
	}
}

func TestTelegramToken(t *testing.T) {
	if !tgTokenRe.MatchString("123456789:" + strings.Repeat("A", 35)) {
		t.Error("a real-looking token should pass")
	}
	for _, bad := range []string{"hello", "123:short", "123456789:has spaces in it aaaaaaaaaaaaaaaaaaaaaaa"} {
		if tgTokenRe.MatchString(bad) {
			t.Errorf("%q is not a bot token", bad)
		}
	}
}

func TestJudgeNotes(t *testing.T) {
	got := judgeNotes("The user must decide whether to push.\n12-12 09:47 the user answered: go ahead\n\n12-12 10:02 scored AISHELL-4")
	want := "[an earlier check paused the goal] The user must decide whether to push.\n12-12 09:47 the user answered: go ahead\n12-12 10:02 scored AISHELL-4"
	if got != want {
		t.Fatalf("judgeNotes:\n%s\nwant:\n%s", got, want)
	}
	if lastLine("a\nb\n") != "b" || lastLine("") != "" || oneLine(" a\n b  c ") != "a b c" {
		t.Fatal("lastLine / oneLine")
	}
}

func TestHoursRuns(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	m := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	// three working minutes, the third recorded twice; one idle minute; a gap; working again
	at := []time.Time{m(0), m(1), m(2), m(2), m(3), m(10)}
	st := []string{"working", "working", "working", "working", "idle_goal", "working"}
	runs := hoursRuns(at, st)
	if len(runs) != 3 {
		t.Fatalf("want 3 runs, got %d: %+v", len(runs), runs)
	}
	if !runs[0].From.Equal(m(0)) || !runs[0].To.Equal(m(3)) || runs[0].State != "working" {
		t.Fatalf("first run: %+v", runs[0])
	}
	if !runs[1].To.Equal(m(4)) || runs[1].State != "idle_goal" {
		t.Fatalf("second run: %+v", runs[1])
	}
	if !runs[2].From.Equal(m(10)) || !runs[2].To.Equal(m(11)) { // the gap is not bridged
		t.Fatalf("third run: %+v", runs[2])
	}
	for in, want := range map[[2]string]string{{"busy", "n"}: "working", {"waiting", "y"}: "held", {"limited", "n"}: "held", {"idle", "y"}: "idle_goal", {"idle", "n"}: "idle"} {
		if got := sampleState(in[0], in[1] == "y"); got != want {
			t.Fatalf("sampleState(%v) = %s, want %s", in, got, want)
		}
	}
}

func TestListenAddr(t *testing.T) {
	for in, want := range map[string]string{"0.0.0.0:7717": "127.0.0.1:7717", ":7717": "127.0.0.1:7717", "127.0.0.1:7717": "127.0.0.1:7717", "192.168.1.5:80": "192.168.1.5:80"} {
		if got := dialAddr(in); got != want {
			t.Fatalf("dialAddr(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]bool{"0.0.0.0:7717": true, ":7717": true, "192.168.1.5:7717": true, "127.0.0.1:7717": false, "localhost:7717": false, "[::1]:7717": false} {
		if got := lanOpen(in); got != want {
			t.Fatalf("lanOpen(%q) = %v, want %v", in, got, want)
		}
	}
	if deviceName("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)") != "iPhone" || deviceName("curl/8") != "A device" {
		t.Fatal("deviceName")
	}
}

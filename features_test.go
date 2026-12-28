package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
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
	// the weekly limit names the day, and the zone it is written in
	kl, err := time.LoadLocation("Asia/Kuala_Lumpur")
	if err != nil {
		t.Skip("no zoneinfo")
	}
	for text, want := range map[string]time.Time{
		"You've hit your weekly limit · resets Dec 24 at 2pm (Asia/Kuala_Lumpur)": time.Date(2026, 12, 24, 14, 0, 0, 0, kl),
		"weekly limit reached · resets Dec 14, 9:30 AM (UTC)":                     time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC),
		"usage limit · resets Jan 2 at 1am (Asia/Kuala_Lumpur)":                   time.Date(2027, 1, 2, 1, 0, 0, 0, kl),
		"You've hit your limit · resets 7pm (Asia/Kuala_Lumpur)":                  time.Date(2026, 12, 12, 19, 0, 0, 0, kl),
	} {
		if got := resetTime(text, now); !got.Equal(want) {
			t.Errorf("resetTime(%q) = %s, want %s", text, got.Format(time.RFC3339), want.Format(time.RFC3339))
		}
	}
	// read as of when the message was written: "resets 2pm" written at 15:00 means tomorrow
	written := time.Date(2026, 12, 12, 15, 0, 0, 0, kl)
	if got := resetTime("limit · resets 2pm (Asia/Kuala_Lumpur)", written); !got.Equal(time.Date(2026, 12, 13, 14, 0, 0, 0, kl)) {
		t.Errorf("reset read from a message written at 15:00 = %s", got)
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

func TestMinutes(t *testing.T) {
	for in, want := range map[string]int{
		`{"wake_in":120}`: 120, `{"wake_in":"45"}`: 45, `{"wake_in":7.6}`: 8, `{"wake_in":"90m"}`: 90,
		`{"wake_in":"1h30m"}`: 90, `{"wake_in":"2 hours"}`: 120, `{"wake_in":"20 minutes"}`: 20,
		`{"wake_in":null}`: 0, `{"wake_in":""}`: 0, `{"wake_in":"soon"}`: 0, `{"wake_in":-5}`: 0, `{}`: 0,
	} {
		var v Verdict
		if err := json.Unmarshal([]byte(in), &v); err != nil {
			t.Errorf("%s: %v", in, err)
		} else if int(v.WakeIn) != want {
			t.Errorf("%s: got %d, want %d", in, v.WakeIn, want)
		}
	}
}

func TestWakeAfter(t *testing.T) {
	cfg := Config{SmartWake: true, Recheck: 10 * time.Minute, WakeMax: 2 * time.Hour}
	for _, c := range []struct {
		in      minutes
		want    time.Duration
		planned bool
	}{
		{0, 10 * time.Minute, false}, // no estimate: the fixed interval
		{6, 6 * time.Minute, true},
		{120, 2 * time.Hour, true},
		{600, 2 * time.Hour, true}, // the ceiling: a hung job is still noticed
	} {
		if d, p := wakeAfter(Verdict{WakeIn: c.in}, cfg); d != c.want || p != c.planned {
			t.Errorf("wake_in %d: got %v %v, want %v %v", c.in, d, p, c.want, c.planned)
		}
	}
	cfg.SmartWake = false // switched off: always the fixed interval
	if d, p := wakeAfter(Verdict{WakeIn: 120}, cfg); d != 10*time.Minute || p {
		t.Errorf("switched off: got %v %v", d, p)
	}
}

func TestWakeText(t *testing.T) {
	if m := wakeMsg(Verdict{Wake: "The eval should be done:\n read the WER.", Reason: "x"}); m != "The eval should be done: read the WER." {
		t.Errorf("wake message: %q", m)
	}
	if m := wakeMsg(Verdict{Reason: "the training run takes two hours."}); !strings.Contains(m, "the training run takes two hours. Check on it now") {
		t.Errorf("wake message from the reason: %q", m)
	}
	if m := wakeMsg(Verdict{}); m != "" {
		t.Errorf("nothing to say: %q", m)
	}
	now := time.Date(2026, 12, 14, 12, 44, 0, 0, time.Local)
	got := checkBack(now, 125*time.Minute, "The eval should be done: read the WER.")
	if got != "[agent-agent] It is 12:44, 2 h 05 min since you stopped to wait. The eval should be done: read the WER." {
		t.Errorf("check back: %q", got)
	}
	g := &Goal{Text: "make it 100x"}
	if strings.Contains(got, g.Text) || !strings.Contains(fixedWake(g), g.Text) {
		t.Errorf("a planned wake-up is not the goal text again; the fallback is")
	}
	c := carryOn(16*time.Minute, Verdict{Reason: "the tests were never run.", Next: "run pytest -q and fix what fails"})
	if c != "[agent-agent] You stopped 16 min ago and your goal is not done: the tests were never run. Next step: run pytest -q and fix what fails" {
		t.Errorf("carry on: %q", c)
	}
}

func TestJudgeText(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 40, 0, 0, time.Local)
	g := &Goal{Text: "beat 8.1 WER", WakeMsg: "The eval should be finished."}
	p := judgeText(g, judgeIn{Last: "training started, about 2 hours", Now: now})
	for _, want := range []string{"It just stopped.", "The time now is Mon 14 Dec 10:40.", "THE LAST WAKE-UP IT WAS SENT", "The eval should be finished.", `"wake_in"`, "training started, about 2 hours"} {
		if !strings.Contains(p, want) {
			t.Errorf("the judge is not shown %q", want)
		}
	}
	if strings.Contains(p, "%!") {
		t.Errorf("bad format in the prompt: %s", p)
	}
	p = judgeText(&Goal{Text: "x"}, judgeIn{Last: "y", Idle: 16 * time.Minute, Now: now})
	if !strings.Contains(p, "It stopped 16 min ago and has sat at its prompt since.") || strings.Contains(p, "THE LAST WAKE-UP") {
		t.Errorf("idle check prompt: %s", head(p, 300))
	}
}

func TestDraftText(t *testing.T) {
	one := []draftTo{{Name: "tts", Cwd: "/w/tts", Status: "idle", Goal: "beat 8.1 WER", Prompts: []string{"train the xl model"}, Last: "Should I use box 1021 or 1022?"}}
	p := draftText(one, "  use 1022  ")
	for _, want := range []string{`the session "tts"`, "beat 8.1 WER", "train the xl model", "Should I use box 1021 or 1022?", "\"\"\"\nuse 1022\n\"\"\"", "If the note is empty: write a message only when"} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt for one session lacks %q", want)
		}
	}
	all := append(one, draftTo{Name: "stt", Cwd: "/w/stt", Status: "working"})
	p = draftText(all, "stop using gpu 3")
	for _, want := range []string{"all 2 live sessions", "- tts (tts, idle): beat 8.1 WER", "- stt (stt, working): (none)", "must make sense to each of them"} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt for everyone lacks %q", want)
		}
	}
	if strings.Contains(p, "Should I use box") || strings.Contains(p, "%!") {
		t.Errorf("the prompt for everyone: %s", p)
	}
}

func TestMCPToolsOnly(t *testing.T) {
	for _, name := range []string{"send", "inbox", "goal_done", "claim"} {
		if !isMCPTool(name) {
			t.Errorf("%s should be a session tool", name)
		}
	}
	for _, name := range []string{"account_switch", "message_draft", "goal_pause", "phone_pair", ""} {
		if isMCPTool(name) {
			t.Errorf("%s must not be callable by a session", name)
		}
	}
}

// Needs a Postgres: AA_TEST_DSN=postgres:///agent_agent_unit?host=/tmp&port=5434 go test ./...
func TestImportCSROnlyNewSessions(t *testing.T) {
	dsn := os.Getenv("AA_TEST_DSN")
	if dsn == "" {
		t.Skip("AA_TEST_DSN not set")
	}
	ctx := context.Background()
	if err := ensureDatabase(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(ctx, dsn, "unit")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const dead, fresh = "aaaaaaaa-0000-0000-0000-00000000c5r1", "aaaaaaaa-0000-0000-0000-00000000c5r2"
	_ = st.Exec(ctx, `DELETE FROM sessions WHERE id IN ($1,$2)`, dead, fresh)
	if _, _, err := st.Touch(ctx, touch{ID: dead, Cwd: "/tmp/x", Event: "start", PID: 999999, Boot: 2}); err != nil {
		t.Fatal(err)
	}
	_ = st.SetStatus(ctx, dead, "dead")
	dir := t.TempDir()
	for _, id := range []string{dead, fresh} {
		b, _ := json.Marshal(map[string]any{"pid": 999999, "boot": 1, "session_id": id, "cwd": "/tmp/x"})
		_ = os.WriteFile(filepath.Join(dir, id+".json"), b, 0o600)
	}
	if n := importCSR(ctx, st, dir); n != 1 {
		t.Fatalf("imported %d, want only the session never seen", n)
	}
	if s, _ := st.Session(ctx, dead); s == nil || s.Status != "dead" || s.Boot != 2 {
		t.Fatalf("an exited session was brought back: %+v", s)
	}
	_ = st.Exec(ctx, `DELETE FROM sessions WHERE id IN ($1,$2)`, dead, fresh)
}

func TestCodexRollout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout-2026-12-18T10-00-00-01a2.jsonl")
	lines := []string{
		`{"type":"session_meta","payload":{"id":"01a2","cwd":"/x"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"You are Codex"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>\n<cwd>/x</cwd>"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"make the eval script faster"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"It runs in 40 s now."}]}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"It runs in 40 s now."}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"continue"}]}}`,
		`{"timestamp":"2026-12-18T11:27:13.036Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":null,"error":{"message":"You’ve hit your usage limit. Visit https://chatgpt.com/settings/usage or try again at 10:40 PM.","codex_error_info":"usage_limit_exceeded"}}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := readHistory(path, "update")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts) != 1 || h.Prompts[0] != "make the eval script faster" || h.Last != "It runs in 40 s now." {
		t.Fatalf("history: %+v", h)
	}
	if got := lastAssistantText(path); got != "It runs in 40 s now." {
		t.Fatalf("last assistant: %q", got)
	}
	last, ok := lastTurn(path)
	if !ok || !last.IsAPIErr || !limited(last) || retryable(last) {
		t.Fatalf("a usage limit should read as one, and not be retried: %+v", last)
	}
	if !last.Timestamp.Equal(time.Date(2026, 12, 18, 11, 27, 13, 36e6, time.UTC)) {
		t.Fatalf("when the limit was hit is read from the rollout: %s", last.Timestamp)
	}
	now := time.Date(2026, 12, 18, 19, 0, 0, 0, time.Local)
	if r := resetTime(string(last.Message.Content), now); r.Hour() != 22 || r.Minute() != 40 {
		t.Fatalf("reset: %v", r)
	}
	// a network failure is retried
	_ = os.WriteFile(path, []byte(`{"type":"event_msg","payload":{"type":"task_complete","error":{"message":"stream disconnected before completion: error sending request","codex_error_info":"stream_disconnected"}}}`+"\n"), 0o600)
	if last, _ := lastTurn(path); !last.IsAPIErr || limited(last) || !retryable(last) {
		t.Fatalf("network error: %+v", last)
	}
}

// Codex writes why a request failed as an object, not a word.
func TestCodexRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout-2026-12-28T10-00-00-01a2.jsonl")
	turn := func(info, message string) lastEntry {
		line := `{"timestamp":"2026-12-28T14:20:51.273Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":null,"error":{"message":"` + message + `","codex_error_info":` + info + `}}}`
		_ = os.WriteFile(path, []byte(`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"train it"}]}}`+"\n"+line+"\n"), 0o600)
		last, ok := lastTurn(path)
		if !ok || !last.IsAPIErr {
			t.Fatalf("%s: a failed turn should read as one: %+v", info, last)
		}
		return last
	}
	refused := "exceeded retry limit, last status: 429 Too Many Requests, request id: 0a1b. Try again at 2026-12-28 14:21:50 UTC."
	for _, c := range []struct {
		info, message   string
		limited, resume bool
	}{
		{`{"response_too_many_failed_attempts":{"http_status_code":429}}`, refused, true, false},
		{`"other"`, refused, true, false},
		{`"usage_limit_exceeded"`, "You've hit your usage limit.", true, false},
		{`{"response_stream_disconnected":{"http_status_code":null}}`, "stream closed", false, true},
		{`{"http_connection_failed":{"http_status_code":503}}`, "unavailable", false, true},
		{`{"response_too_many_failed_attempts":{"http_status_code":401}}`, "token expired", false, false},
		{`"server_overloaded"`, "at capacity", false, true},
		{`["a form nobody knows"]`, "odd", false, false},
	} {
		last := turn(c.info, c.message)
		if limited(last) != c.limited || retryable(last) != c.resume {
			t.Errorf("%s: limited %v, retryable %v; want %v, %v", c.info, limited(last), retryable(last), c.limited, c.resume)
		}
	}
	last := turn(`{"response_too_many_failed_attempts":{"http_status_code":429}}`, refused)
	if last.Error != tooManyErr {
		t.Errorf("a 429 is not a usage limit: %q", last.Error)
	}
	// the turn that is started for it puts the error behind it, though our text is no human prompt
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"type":"event_msg","payload":{"type":"task_started"}}` + "\n")
	f.Close()
	if last, _ := lastTurn(path); last.IsAPIErr {
		t.Error("a new turn has started: the error is over")
	}

	written := time.Date(2026, 12, 28, 14, 20, 51, 0, time.UTC)
	for _, c := range []struct {
		text  string
		tries int
		want  time.Duration
	}{
		{refused, 0, 59 * time.Second},
		{refused, 1, 2 * time.Minute},
		{refused, 3, 8 * time.Minute},
		{refused, 9, 15 * time.Minute},
		{"429 Too Many Requests", 0, time.Minute},
		{"429 Too Many Requests. Try again in 20 minutes", 2, 20 * time.Minute},
	} {
		if got := retryAt(c.text, written, c.tries).Sub(written) - 5*time.Second; got != c.want {
			t.Errorf("retryAt(%q, %d) = %s, want %s", c.text, c.tries, got, c.want)
		}
	}
}

func TestCodexHooksFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	_ = os.WriteFile(path, []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/usr/bin/mine"}]}]}}`), 0o600)
	if _, err := editHooksFor(path, "/x/bin/agent-agent", true, codexHookEvents, " --agent codex"); err != nil {
		t.Fatal(err)
	}
	var root struct {
		Hooks map[string][]struct {
			Hooks []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &root); err != nil {
		t.Fatal(err)
	}
	if len(root.Hooks) != len(codexHookEvents) || len(root.Hooks["Stop"]) != 2 || root.Hooks["PermissionRequest"][0].Hooks[0]["command"] != "/x/bin/agent-agent hook --agent codex" {
		t.Fatalf("hooks.json: %s", b)
	}
	if _, err := editHooksFor(path, "/x/bin/agent-agent", false, codexHookEvents, " --agent codex"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if strings.Contains(string(b), "agent-agent") || !strings.Contains(string(b), "/usr/bin/mine") {
		t.Fatalf("removing ours should keep the rest: %s", b)
	}
}

func TestEditedPaths(t *testing.T) {
	dir := t.TempDir()
	real := realPath(dir)
	cases := []struct {
		tool, input string
		want        []string
	}{
		{"Edit", `{"file_path":"` + dir + `/a.go","old_string":"x"}`, []string{real + "/a.go"}},
		{"Write", `{"file_path":"rel/b.go"}`, []string{real + "/rel/b.go"}},
		{"NotebookEdit", `{"notebook_path":"n.ipynb"}`, []string{real + "/n.ipynb"}},
		{"apply_patch", `{"command":"*** Begin Patch\n*** Add File: c.txt\n+a\n*** Update File: d.py\n*** Move to: e.py\n@@\n-a\n+b\n*** Delete File: c.txt\n*** End Patch"}`,
			[]string{real + "/c.txt", real + "/d.py", real + "/e.py"}},
		{"Bash", `{"command":"sed -i s/a/b/ f"}`, nil},
		{"Read", `{"file_path":"a.go"}`, nil},
	}
	for _, c := range cases {
		got := editedPaths(dir, c.tool, json.RawMessage(c.input))
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: got %v, want %v", c.tool, got, c.want)
		}
	}
}

func TestCodexQuota(t *testing.T) {
	dir := t.TempDir()
	day := filepath.Join(dir, "2026", "12", "19")
	_ = os.MkdirAll(day, 0o755)
	line := func(ts string, p, s float64, preset, sreset int64, reached string) string {
		r := "null"
		if reached != "" {
			r = `"` + reached + `"`
		}
		return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex","primary":{"used_percent":` +
			strconv.FormatFloat(p, 'f', 1, 64) + `,"window_minutes":300,"resets_at":` + strconv.FormatInt(preset, 10) + `},"secondary":{"used_percent":` +
			strconv.FormatFloat(s, 'f', 1, 64) + `,"window_minutes":10080,"resets_at":` + strconv.FormatInt(sreset, 10) + `},"plan_type":"plus","rate_limit_reached_type":` + r + `}}}` + "\n"
	}
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	later := now.Add(2 * time.Hour).Unix()
	week := now.Add(72 * time.Hour).Unix()
	a := filepath.Join(day, "rollout-2026-12-19T08-00-00-01a28900-0000-7000-8000-000000000001.jsonl")
	b := filepath.Join(day, "rollout-2026-12-19T09-00-00-01a28900-0000-7000-8000-000000000002.jsonl")
	premium := `{"timestamp":"2026-12-19T09:59:00Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"premium","primary":null,"secondary":null,"plan_type":"plus"}}}` + "\n"
	_ = os.WriteFile(a, []byte(line("2026-12-19T09:30:00Z", 40, 53, later, week, "")+premium), 0o644)
	_ = os.WriteFile(b, []byte(line("2026-12-19T09:10:00Z", 20, 50, later, week, "")), 0o644)
	q := readCodexQuota(dir, now)
	if q == nil || q.Plan != "plus" || len(q.Windows) != 2 || q.Windows[0].Pct != 40 || q.Windows[0].Label != "5 h" || q.Windows[1].Label != "7 days" || q.Windows[1].Pct != 53 {
		t.Fatalf("newest reading across rollouts, windows labelled: %+v", q)
	}
	// a full 5-hour window that has since reset: back to 0, and no longer at the limit
	_ = os.WriteFile(b, []byte(line("2026-12-19T09:45:00Z", 100, 60, now.Add(-time.Minute).Unix(), week, "primary")), 0o644)
	q = readCodexQuota(dir, now)
	if q == nil || !q.Windows[0].Reset || q.Windows[0].Pct != 0 || q.Reached != "" {
		t.Fatalf("a window that reset starts again: %+v", q)
	}
	_ = os.WriteFile(b, []byte(line("2026-12-19T09:45:00Z", 100, 60, later, week, "primary")), 0o644)
	if q = readCodexQuota(dir, now); q == nil || q.Reached != "primary" {
		t.Fatalf("at the limit until it resets: %+v", q)
	}
	// refused turns carry no percentages, but say that a window is full, and until when
	refused := func(ts, again string) string {
		return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"premium","primary":null,"secondary":null}}}` + "\n" +
			`{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"task_complete","last_agent_message":null,"error":{"message":"You’ve hit your usage limit. Upgrade to Pro` + again + `.","codex_error_info":"usage_limit_exceeded"}}}` + "\n"
	}
	at := func(when time.Time, again string, p, s float64, preset int64) *codexQuotaInfo {
		t.Helper()
		_ = os.WriteFile(b, []byte(line("2026-12-19T09:45:00Z", p, s, preset, week, "")), 0o644)
		_ = os.Chtimes(b, now.Add(-time.Hour), now.Add(-time.Hour))
		_ = os.Remove(a)
		for i := 0; i < 8; i++ { // more of them than the newest few that are read
			_ = os.WriteFile(filepath.Join(day, "rollout-2026-12-19T09-50-00-01a28900-0000-7000-8000-00000000001"+strconv.Itoa(i)+".jsonl"), []byte(refused("2026-12-19T09:50:0"+strconv.Itoa(i)+"Z", again)), 0o644)
		}
		return readCodexQuota(dir, when)
	}
	if q = at(now, " or try again at 12:00 PM", 96, 28, later); q == nil || q.Windows[0].Pct != 100 || q.Windows[1].Pct != 28 || q.Reached == "" || q.AsOf.Format("15:04:05") != "09:50:07" {
		t.Fatalf("refused until the 5-hour window resets: %+v", q)
	}
	if q = at(now.Add(3*time.Hour), " or try again at 12:00 PM", 96, 28, later); q == nil || !q.Windows[0].Reset || q.Windows[0].Pct != 0 || q.Reached != "" {
		t.Fatalf("over once it has reset: %+v", q)
	}
	if q = at(now, "", 40, 97, later); q == nil || q.Windows[0].Pct != 40 || q.Windows[1].Pct != 100 || q.Reached == "" {
		t.Fatalf("no time given: the fullest window: %+v", q)
	}
	if q = at(now, " or try again at 1:30 PM", 96, 28, now.Add(-12*time.Minute).Unix()); q == nil || q.Windows[0].Pct != 100 || q.Windows[0].Reset || q.Windows[0].ResetsAt.UTC().Format("15:04") != "13:30" {
		t.Fatalf("a 5-hour window that began after the reading: %+v", q)
	}
	// a turn that went through later has the last word
	_ = os.WriteFile(a, []byte(line("2026-12-19T09:55:00Z", 3, 29, later, week, "")), 0o644)
	if q = readCodexQuota(dir, now); q == nil || q.Windows[0].Pct != 3 || q.Reached != "" {
		t.Fatalf("a later reading counts: %+v", q)
	}
	if readCodexQuota(filepath.Join(dir, "none"), now) != nil {
		t.Fatal("no rollouts: no quota")
	}
}

func TestResourceClash(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"gpu-1024:0-4", "gpu-1024:4", true},
		{"gpu-1024:0-4", "gpu-1024:5-7", false},
		{"gpu-1024:0,2", "gpu-1024:1", false},
		{"gpu-1024:0,2", "GPU-1024:2-3", true},
		{"node-3", "node-3:6-7", true},
		{"node-3:cpu-podcast", "node-3:0-5", false},
		{"node-3:cpu-podcast", "node-3:cpu-podcast", true},
		{"gpu-1023:0", "gpu-1024:0", false},
		{"youtube", "youtube", true},
	} {
		if got := clash(c.a, c.b); got != c.want {
			t.Errorf("clash(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestUsedResource(t *testing.T) {
	for _, c := range []struct{ cmd, kind, name string }{
		{"yt-dlp -x --audio-format mp3 https://youtu.be/abc", "youtube", "youtube"},
		{"python -m yt_dlp URL", "youtube", "youtube"},
		{"ssh ubuntu@1024 'CUDA_VISIBLE_DEVICES=4,5 nohup python train.py &'", "gpu:1024:4,5", "gpu-1024:4,5"},
		{"CUDA_VISIBLE_DEVICES=0 python bench.py", "gpu:laptop:0", "gpu-laptop:0"},
		{"ssh -p 22 node-3 torchrun --nproc_per_node 8 train.py", "gpu:node-3", "gpu-node-3:<ids>"},
		{"sbatch run.sh", "slurm:laptop", "<node>:<gpu ids>"},
		{"ls -la && git status", "", ""},
	} {
		u := usedResource(c.cmd, "laptop")
		if u.kind != c.kind || u.name != c.name {
			t.Errorf("usedResource(%q) = %q %q, want %q %q", c.cmd, u.kind, u.name, c.kind, c.name)
		}
	}
	if !onHost("gpu-1024:4-6", "1024", "5") || onHost("gpu-1024:4-6", "1024", "0") || onHost("gpu-1023:0", "1024", "") || !onHost("node-3:0-5", "node-3", "") {
		t.Error("onHost does not match a claim to its host and ids")
	}
	if commandOf("Bash", []byte(`{"command":"yt-dlp x"}`)) != "yt-dlp x" || commandOf("shell", []byte(`{"command":["bash","-lc","yt-dlp x"]}`)) != "bash -lc yt-dlp x" {
		t.Error("commandOf does not read Claude Code's or Codex's command")
	}
}

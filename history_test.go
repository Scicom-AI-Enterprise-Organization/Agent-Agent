package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClaudeTokens(t *testing.T) {
	const a = `{"type":"assistant","message":{"id":"a","model":"oak","usage":{"input_tokens":4,"cache_creation_input_tokens":7,"cache_read_input_tokens":9,"output_tokens":2}}}`
	var tail tokenTail
	for _, c := range []struct {
		line string
		main bool
		want tokenCounts
		ctx  int64
	}{
		{`{"type":"user","message":{"usage":{"input_tokens":10}}}`, true, tokenCounts{}, 0},
		{a, true, tokenCounts{4, 9, 7, 2}, 20},
		{a, true, tokenCounts{4, 9, 7, 2}, 20},
		{`{"type":"assistant","isSidechain":true,"message":{"id":"b","model":"ash","usage":{"input_tokens":6}}}`, true, tokenCounts{10, 9, 7, 2}, 20},
		{`{"type":"assistant","message":{"id":"c","model":"ash","usage":{"output_tokens":3}}}`, false, tokenCounts{10, 9, 7, 5}, 20},
		{a, false, tokenCounts{10, 9, 7, 5}, 20},
		{`{"type":"assistant","message":{"id":"d","model":"oak","usage":{"input_tokens":1}}}`, true, tokenCounts{11, 9, 7, 5}, 1},
		{`{"type":"assistant","message":{"id":"e","model":"<synthetic>","usage":{}}}`, true, tokenCounts{11, 9, 7, 5}, 1},
	} {
		tail.claudeLine([]byte(c.line), c.main)
		if tail.tokenCounts != c.want || tail.ctx != c.ctx || tail.window != 0 || (c.ctx > 0 && tail.model != "oak") {
			t.Errorf("%s gave %+v, want %+v and context %d", c.line, tail.tokenReading, c.want, c.ctx)
		}
	}
}

func TestCodexTokens(t *testing.T) {
	const usage = `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":98,"cached_input_tokens":40,"cache_write_input_tokens":2,"output_tokens":7},"last_token_usage":{"input_tokens":30,"cached_input_tokens":10,"output_tokens":5,"total_tokens":35},"model_context_window":200}}}`
	r := tokenReading{tokenCounts{58, 40, 2, 7}, "elm", 35, 200}
	var tail tokenTail
	for _, c := range []struct {
		line string
		want tokenReading
		n    int
	}{
		{`{"type":"turn_context","payload":{"model":"elm"}}`, tokenReading{model: "elm"}, 0},
		{usage, r, 0},
		{usage, r, 0},
		{`{"type":"event_msg","payload":{"type":"token_count","info":null}}`, r, 0},
		{`{"type":"event_msg","payload":{"type":"compacted"}}`, r, 0},
		{`{"timestamp":"2026-01-01T01:30:00Z","type":"compacted","payload":{}}`, r, 1},
		{`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":108,"cached_input_tokens":42,"output_tokens":10},"last_token_usage":{"input_tokens":10,"output_tokens":3}}}}`, tokenReading{tokenCounts{66, 42, 0, 10}, "elm", 13, 0}, 1},
	} {
		tail.codexLine([]byte(c.line))
		if tail.tokenReading != c.want || len(tail.compacted) != c.n {
			t.Errorf("%s gave %+v, %d compactions", c.line, tail.tokenReading, len(tail.compacted))
		}
	}
	if tail.compacted[0].Minute() != 30 {
		t.Errorf("lost compaction time: %v", tail.compacted)
	}
}

func TestTokenTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.jsonl")
	const a = `{"type":"assistant","message":{"id":"a","usage":{"input_tokens":1}}}` + "\n"
	const b = `{"type":"assistant","message":{"id":"b","usage":{"input_tokens":2}}}` + "\n"
	const c = `{"type":"assistant","message":{"id":"c","usage":{"input_tokens":3}}}` + "\n"
	var tail tokenTail
	for _, step := range []struct {
		data       string
		offset     int
		input, ctx int64
	}{
		{a + b[:20], len(a), 1, 1},
		{a + b[:20], len(a), 1, 1},
		{a + b, len(a + b), 3, 2},
		{a + b + a, len(a + b + a), 3, 1},
		{b + c, len(b + c), 6, 3},
		{"", 0, 6, 3},
		{c, len(c), 6, 3},
	} {
		if err := os.WriteFile(path, []byte(step.data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := tail.tail(t.Context(), path, false, true); err != nil {
			t.Fatal(err)
		}
		if tail.Input != step.input || tail.ctx != step.ctx || tail.files[path].offset != int64(step.offset) || tail.files[path].size != int64(len(step.data)) {
			t.Errorf("after %d bytes: %+v", len(step.data), tail)
		}
	}
}

func TestHistoryRange(t *testing.T) {
	now := time.Date(2026, 4, 14, 7, 25, 2, 9, time.FixedZone("east", 19800))
	for _, c := range []struct {
		name, step string
		n          int
		first      string
	}{
		{"24h", "hour", 24, "04-13 08:00"},
		{"other", "hour", 24, "04-13 08:00"},
		{"7d", "day", 7, "04-08 00:00"},
		{"30d", "day", 30, "03-16 00:00"},
	} {
		h := historyRange(c.name, now)
		if h.step != c.step || len(h.starts) != c.n || h.starts[0].Format("01-02 15:04") != c.first || h.bucket(now) != c.n-1 {
			t.Errorf("%s got %+v", c.name, h)
		}
		for i, at := range h.starts {
			if h.bucket(at.UTC()) != i || h.bucket(at.Add(-time.Nanosecond)) != i-1 {
				t.Errorf("wrong boundary at %v", at)
			}
		}
	}
}

func TestTokenBuckets(t *testing.T) {
	b := tokenBucket{T: time.Unix(3600, 0)}
	v := sessionReadings{}
	v.tokens.Agent = "codex"
	v.sample(nil, tokenReading{tokenCounts{20, 10, 1, 2}, "elm", 90, 100}, false)
	v.sample(&b, tokenReading{tokenCounts{25, 22, 3, 5}, "elm", 40, 100}, false)
	v.sample(&b, tokenReading{tokenCounts{30, 25, 3, 7}, "elm", 30, 100}, false)
	if b.Codex != (tokenCounts{10, 15, 2, 5}) || b.Codex != v.tokens.tokenCounts || len(v.context.Points) != 1 || v.context.Points[0].Pct != 0.4 || v.context.Peak != 0.4 {
		t.Errorf("first bucket: %+v %+v", b, v)
	}
	for _, c := range []struct {
		fresh bool
		want  int64
	}{{false, 0}, {true, 100}} {
		v := sessionReadings{}
		v.tokens.Agent = "claude"
		v.sample(&b, tokenReading{tokenCounts{Input: 100}, "oak", 20, 0}, c.fresh)
		if v.tokens.Input != c.want || v.context.Points[0].Pct != 0 || v.context.Max != 0 {
			t.Errorf("first reading: %+v", v)
		}
	}
	if b.Claude.Input != 100 {
		t.Errorf("Claude bucket: %+v", b)
	}
	if got := (tokenCounts{2, 4, 3, 9}).since(tokenCounts{4, 1, 1, 6}); got != (tokenCounts{0, 3, 2, 3}) {
		t.Errorf("negative difference: %+v", got)
	}
}

func TestTopSessions(t *testing.T) {
	by := map[string]*sessionReadings{}
	for i := range 35 {
		v := &sessionReadings{}
		v.tokens.ID = strconv.Itoa(i)
		v.tokens.Output = int64(i)
		v.tokens.Cached = int64(500 - i*10)
		v.context.Points = []contextPoint{{Pct: float64(i) / 100, Tokens: int64(i) * 1000}}
		v.context.Peak, v.context.PeakTokens = v.context.Points[0].Pct, v.context.Points[0].Tokens // tokens rank: the window is not always known
		by[v.tokens.ID] = v
	}
	by["2"].tokens.Compactions = 3
	by["2"].context.Points = nil
	tokens, contexts := topSessions(by)
	if len(tokens) != 30 || tokens[0].ID != "34" || len(contexts) != 8 || contexts[0].ID != "2" || contexts[1].ID != "34" || contexts[0].Points == nil {
		t.Errorf("ranking: %+v, %+v", tokens, contexts)
	}
	raw, err := json.Marshal(tokens[0])
	if err != nil || !strings.Contains(string(raw), `"cache_write":0`) || !strings.Contains(string(raw), `"id":"34"`) {
		t.Fatalf("embedded fields: %s %v", raw, err)
	}
}

func TestHistoryClaims(t *testing.T) {
	setBoxes([]gpuBox{{Name: "grove", Aka: []string{"wood"}}})
	t.Cleanup(func() { setBoxes(nil) })
	now := time.Unix(9000, 0)
	claims := claimedBoxes([]Lock{
		{Resource: "gpu-wood:0,2-3", Holder: "finch", ExpiresAt: now.Add(time.Hour)},
		{Resource: "grove:1", Holder: "wren", ExpiresAt: now},
		{Resource: "other:cpu", Holder: "crow", ExpiresAt: now.Add(time.Hour)},
		{Resource: "ridge", Holder: "owl", ExpiresAt: now.Add(time.Hour)},
	}, now)
	if len(claims) != 2 {
		t.Fatalf("claims: %v", claims)
	}
	for _, c := range []struct {
		box  string
		gpu  int
		want string
	}{
		{"grove", 0, "finch"}, {"grove", 1, ""}, {"grove", 3, "finch"}, {"ridge", 5, "owl"}, {"other", 0, ""},
	} {
		if got := gpuHolder(claims[c.box], c.box, c.gpu); got != c.want {
			t.Errorf("GPU %s %d: %q, want %q", c.box, c.gpu, got, c.want)
		}
	}
}

func TestGPUReadings(t *testing.T) {
	at := time.Unix(3600, 0)
	var g gpuReadings
	g.sample("grove", 0, at, 4, 4, 100, "finch")
	g.sample("grove", 0, at, 5, 4, 100, "finch")
	g.sample("grove", 0, at, 3, 10, 200, "finch")
	g.sample("grove", 0, at, 8, 27, 100, "")
	g.sample("grove", 0, at.Add(time.Hour), 0, 0, 100, "owl")
	g.sample("grove", 2, at, 0, 0, 100, "finch")
	g.sample("ridge", 0, at, 60, 90, 100, "finch")
	cell := g.Boxes[0].GPUs[0].Cells[0]
	if len(g.Boxes) != 2 || len(g.Boxes[0].GPUs) != 2 || len(g.Boxes[0].GPUs[0].Cells) != 2 || cell.Util != 5 || math.Abs(cell.Mem-0.1) > 1e-10 || cell.Holder != "finch" {
		t.Errorf("cells: %+v", g.Boxes)
	}
	if len(g.Claims) != 3 || g.Claims[0].Claimed != 4.0/12 || g.Claims[0].Idle != 2.0/12 || g.Claims[2].Idle != 0 {
		t.Errorf("claims: %+v", g.Claims)
	}
}

func TestCardStays(t *testing.T) {
	h := historyRange("24h", time.Date(2026, 4, 3, 10, 30, 0, 0, time.UTC))
	at := func(minutes int) time.Time { return h.starts[0].Add(time.Duration(minutes) * time.Minute) }
	moves := []cardMove{
		{1, at(-90), "todo", "one", ""},
		{1, at(0), "doing", "one", ""},
		{1, at(60), "blocked", "one", ""},
		{1, at(75), "done", "one", ""},
		{1, at(120), "doing", "one", ""},
		{1, at(150), "removed", "one", ""},
		{2, at(-10), "blocked", "two", "wren"},
		{3, at(-70), "doing", "three", ""},
		{3, at(-60), "done", "three", ""},
		{4, at(120), "todo", "four", ""},
		{4, at(180), "done", "four", ""},
	}
	got := cardStays(h, moves)
	for i, c := range []columnTime{{"todo", 75, 2}, {"doing", 45, 2}, {"blocked", 15, 1}} {
		if got.Columns[i] != c {
			t.Errorf("column %d: %+v, want %+v", i, got.Columns[i], c)
		}
	}
	for _, c := range []struct{ i, todo, doing, blocked, done int }{
		{0, 0, 1, 1, 0}, {1, 0, 0, 1, 1}, {2, 1, 0, 1, 0}, {3, 0, 0, 1, 1}, {23, 0, 0, 1, 1},
	} {
		if b := got.Buckets[c.i]; b != (cardBucket{h.starts[c.i], c.todo, c.doing, c.blocked, c.done}) {
			t.Errorf("bucket %d: %+v", c.i, b)
		}
	}
	if len(got.Longest) != 4 || got.Longest[0] != (cardStay{2, "two", "blocked", "wren", 1420, true}) || got.Longest[2].Open || got.Longest[2].Minutes != 30 {
		t.Errorf("longest: %+v", got.Longest)
	}
	if empty := cardStays(h, nil); empty.Longest == nil || empty.Columns[0].Median != 0 || len(empty.Buckets) != 24 {
		t.Errorf("empty board: %+v", empty)
	}
}

func TestVerdictDay(t *testing.T) {
	for _, c := range []struct {
		verdict             string
		ok, broken, unknown int
	}{
		{"followed", 1, 0, 0}, {"broken", 0, 1, 0}, {"none", 0, 0, 1}, {"unsure", 0, 0, 1}, {"other", 0, 0, 1},
	} {
		var d verdictDay
		d.count("a", c.verdict)
		d.count("a", "broken") // an older verdict
		d.count("b", "followed")
		if d.OK != c.ok+1 || d.Broken != c.broken || d.Unknown != c.unknown {
			t.Errorf("%s: %+v", c.verdict, d)
		}
	}
}

func TestTokenSubagents(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "work.jsonl")
	sub := filepath.Join(dir, "work", "subagents")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	var tail tokenTail
	for _, c := range []struct {
		file, line string
		input      int64
	}{
		{path, `{"type":"assistant","message":{"id":"one","model":"oak","usage":{"input_tokens":3}}}`, 3},
		{filepath.Join(sub, "agent-first.jsonl"), `{"type":"assistant","message":{"id":"two","model":"elm","usage":{"input_tokens":4}}}`, 7},
		{filepath.Join(sub, "agent-second.jsonl"), `{"type":"assistant","message":{"id":"one","model":"oak","usage":{"input_tokens":3}}}`, 7},
		{filepath.Join(sub, "ignored.jsonl"), `{"type":"assistant","message":{"id":"three","usage":{"input_tokens":10}}}`, 7},
	} {
		if err := os.WriteFile(c.file, []byte(c.line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := tail.read(t.Context(), path, false); err != nil {
			t.Fatal(err)
		}
		if tail.Input != c.input || tail.ctx != 3 || tail.model != "oak" {
			t.Errorf("%s: %+v", c.file, tail.tokenReading)
		}
	}
}

func TestHistoryClockChange(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no zone data")
	}
	now := time.Date(2026, 11, 1, 3, 15, 0, 0, zone)
	h := historyRange("24h", now)
	a, b := h.starts[20], h.starts[21]
	if a.Hour() != 1 || b.Hour() != 1 || h.bucket(a) == h.bucket(b) {
		t.Errorf("repeated hour: %v, %v", a, b)
	}
	d := historyRange("7d", now.AddDate(0, 0, 1))
	if d.starts[6].Sub(d.starts[5]) != 25*time.Hour || d.starts[5].Hour() != 0 {
		t.Errorf("long day: %v", d.starts)
	}
}

// A Codex log can be 10 GB: only its end is read the first time, and from there on what is new.
func TestCodexTokensFromTheEnd(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	count := func(in int) string {
		return fmt.Sprintf(`{"timestamp":"2026-12-28T10:00:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"output_tokens":5},"last_token_usage":{"total_tokens":7},"model_context_window":100}}}`+"\n", in)
	}
	early := `{"timestamp":"2026-12-28T09:00:00Z","type":"compacted","payload":{"text":"` + strings.Repeat("x", codexTail) + `"}}` + "\n"
	if err := os.WriteFile(p, []byte(count(1)+early+count(20)), 0o600); err != nil {
		t.Fatal(err)
	}
	var tail tokenTail
	if err := tail.read(context.Background(), p, true); err != nil || tail.Input != 20 || len(tail.compacted) != 0 {
		t.Fatalf("the newest total, without what came long before: %v %+v", err, tail.tokenReading)
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`{"timestamp":"2026-12-28T11:00:00Z","type":"compacted","payload":{}}` + "\n" + count(33))
	_ = f.Close()
	if err := tail.read(context.Background(), p, true); err != nil || tail.Input != 33 || len(tail.compacted) != 1 {
		t.Fatalf("then what is new: %v %+v %v", err, tail.tokenReading, tail.compacted)
	}
	st, _ := os.Stat(p)
	if tail.files[p].offset != st.Size() {
		t.Fatalf("read up to the end: %d of %d", tail.files[p].offset, st.Size())
	}
}

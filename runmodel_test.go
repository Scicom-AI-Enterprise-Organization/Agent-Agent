package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadRun(t *testing.T) {
	dir := t.TempDir()
	cl := filepath.Join(dir, "claude.jsonl")
	_ = os.WriteFile(cl, []byte(`{"type":"user","message":{"content":"hi"}}
{"type":"assistant","timestamp":"2026-12-22T04:00:00Z","effort":"high","message":{"model":"claude-opus-5-5"}}
{"type":"assistant","timestamp":"2026-12-22T04:01:00Z","effort":"xhigh","message":{"model":"claude-opus-5-6"}}
{"type":"assistant","timestamp":"2026-12-22T04:02:00Z","message":{"model":"<synthetic>"}}
{"type":"user","message":{"content":"ok"}}
`), 0o644)
	if m, e, _ := readRun(cl); m != "claude-opus-5-6" || e != "xhigh" {
		t.Fatalf("claude: got %q %q", m, e)
	}
	cx := filepath.Join(dir, "codex.jsonl")
	_ = os.WriteFile(cx, []byte(`{"timestamp":"2026-12-21T18:04:47Z","type":"turn_context","payload":{"model":"gpt-6.3-astra","effort":"medium"}}
{"timestamp":"2026-12-21T18:05:00Z","type":"response_item","payload":{"type":"message"}}
`), 0o644)
	if m, e, _ := readRun(cx); m != "gpt-6.3-astra" || e != "medium" {
		t.Fatalf("codex: got %q %q", m, e)
	}
	if !validEffort("xhigh") || validEffort("ultra") {
		t.Fatal("validEffort")
	}
}

func TestEtime(t *testing.T) {
	for in, want := range map[string]string{"05:07": "5m7s", "01:02:03": "1h2m3s", "2-01:00:00": "49h0m0s"} {
		if got := etime(in).String(); got != want {
			t.Errorf("etime(%q) = %s, want %s", in, got, want)
		}
	}
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadHistory(t *testing.T) {
	lines := []string{
		`{"type":"user","message":{"content":"old prompt before the compaction"}}`,
		`{"type":"user","isCompactSummary":true,"message":{"content":"This session is being continued. Summary: porting the page."}}`,
		`{"type":"ai-title","aiTitle":"Port schedules page"}`,
		`{"type":"user","message":{"content":"port the Schedules page to the redesign"}}`,
		`{"type":"user","isMeta":true,"message":{"content":"[Image: original 2880x1390]"}}`,
		`{"type":"user","message":{"content":"<task-notification><task-id>b1</task-id></task-notification>"}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`,
		`{"type":"user","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`,
		`{"type":"user","message":{"content":"continue"}}`,
		`{"type":"user","message":{"content":"update"}}`,
		`{"type":"user","message":{"content":"[agent-agent] Continue your goal"}}`,
		`{"type":"user","isSidechain":true,"message":{"content":"a subagent's prompt"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Light theme matches. Dark theme is next."}]}}`,
		`{"type":"user","message":{"content":[{"type":"text","text":"also match the dark theme"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"},{"type":"text","text":"Dark theme is half done."}]}}`,
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := readHistory(path, "update")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"port the Schedules page to the redesign", "also match the dark theme"}
	if strings.Join(h.Prompts, "|") != strings.Join(want, "|") {
		t.Errorf("prompts = %q, want %q", h.Prompts, want)
	}
	if !strings.Contains(h.Summary, "porting the page") {
		t.Errorf("summary = %q", h.Summary)
	}
	if h.Title != "Port schedules page" {
		t.Errorf("title = %q", h.Title)
	}
	if h.Last != "Dark theme is half done." {
		t.Errorf("last = %q", h.Last)
	}
}

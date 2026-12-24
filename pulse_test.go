package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPulseChar(t *testing.T) {
	for _, c := range []struct {
		busy, held, all int
		want            byte
	}{{0, 0, 0, '.'}, {0, 0, 5, '0'}, {5, 0, 5, '9'}, {1, 0, 60, '1'}, {0, 1, 5, 'h'}, {4, 1, 5, '7'}, {1, 4, 5, 'h'}} {
		if got := pulseChar(c.busy, c.held, c.all); got != c.want {
			t.Errorf("pulseChar(%d,%d,%d) = %c, want %c", c.busy, c.held, c.all, got, c.want)
		}
	}
}

func TestDoingNow(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.jsonl")
	at := time.Now()
	write := func(s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
		_ = os.Chtimes(p, at, at)
	}
	tool := func(name, input string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"` + name + `","input":` + input + `}]}}` + "\n"
	}
	for _, c := range [][2]string{
		{tool("Bash", `{"command":"curl -H 'token: s3cret' x","description":"Check the endpoint"}`), "Check the endpoint"},
		{tool("Bash", `{"command":"curl -H 'token: s3cret' x"}`), "Running a command"}, // never the command
		{tool("Edit", `{"file_path":"/a/b/index.html"}`), "Editing index.html"},
		{tool("mcp__agent-agent__task_list", `{}`), "agent-agent: task list"},
		{`{"type":"assistant","message":{"content":[{"type":"text","text":"\n## **Done:** the ` + "`x`" + ` run\nmore"}]}}`, "Done: the x run"},
		{tool("Read", `{"file_path":"/a/b.go"}`) + `{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"a subagent"}]}}`, "Reading b.go"},
		{`{"type":"user","message":{"content":"a very long \"assistant\" result"}}`, "Reading b.go"}, // nothing new in it: keep the last
	} {
		write(c[0])
		if got, _ := doingNow(p, "claude"); got != c[1] {
			t.Errorf("doingNow = %q, want %q", got, c[1])
		}
	}
	write(`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":2,"cache_read_input_tokens":90000,"cache_creation_input_tokens":1000}}}`)
	if _, ctx := doingNow(p, "claude"); ctx != 91002 {
		t.Errorf("context = %d, want 91002", ctx)
	}
	if got, _ := doingNow(p+".missing", "claude"); got != "" {
		t.Errorf("a missing transcript gives %q", got)
	}
}

func TestWorkingSince(t *testing.T) {
	now := time.Now()
	a, b := now.Add(-time.Hour), now.Add(-time.Minute)
	if got := workingSince("0999", &a, &b, now); got != &b {
		t.Errorf("it rested a minute ago: got %v", got)
	}
	if got := workingSince("..99", &a, nil, now); got != &a {
		t.Errorf("it has worked since it started: got %v", got)
	}
	if got := workingSince("....", nil, nil, now); got == nil || !got.Equal(now) {
		t.Errorf("it only just started: got %v", got)
	}
	if got := workingSince("9999", &a, nil, now); got != nil {
		t.Errorf("it has worked for longer than the bar shows: got %v", got)
	}
}

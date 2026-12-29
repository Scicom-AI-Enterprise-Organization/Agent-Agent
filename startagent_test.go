package main

import (
	"reflect"
	"regexp"
	"testing"
)

func TestStartArgs(t *testing.T) {
	for _, c := range []struct {
		w    startWant
		want []string
	}{
		{startWant{Agent: "claude"}, []string{"--session-id", "ID"}},
		{startWant{Agent: "claude", Model: "claude-opus-5-6", Effort: "high", Yolo: true, Prompt: "-x it's"},
			[]string{"--session-id", "ID", "--model", "claude-opus-5-6", "--effort", "high", "--permission-mode", "bypassPermissions", "--", "-x it's"}},
		{startWant{Agent: "codex", Model: "gpt-x", Effort: "low", Yolo: true, Prompt: "go"},
			[]string{"-m", "gpt-x", "-c", `model_reasoning_effort="low"`, codexYolo, "--", "go"}},
		{startWant{Agent: "codex"}, []string{"--", startHead}},
	} {
		if got := startArgs(c.w, "ID"); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: %q", c.w, got)
		}
	}
	if id := newUUID(); !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
		t.Error(id)
	}
}

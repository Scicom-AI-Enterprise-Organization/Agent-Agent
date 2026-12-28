package main

import (
	"strings"
	"testing"
	"time"
)

func TestAskFor(t *testing.T) {
	for _, c := range []struct {
		arg, agent, limit string
		want              time.Duration
	}{
		{"", "claude", "", 5 * time.Minute},
		{"90", "claude", "", 90 * time.Second},
		{"90s", "claude", "", 90 * time.Second},
		{"1", "claude", "", 5 * time.Second},       // never so short that nothing can answer
		{"99999", "claude", "", 30 * time.Minute},  // nor for ever
		{"", "codex", "", 45 * time.Second},        // Codex ends a tool call after 60 s
		{"600", "codex", "", 45 * time.Second},     // so asking for more does not help
		{"", "codex", "900", 5 * time.Minute},      // unless its config gives our tools longer
		{"600", "codex", "900", 600 * time.Second}, //
		{"3000", "codex", "900", 890 * time.Second},
		{"", "codex", "15", 5 * time.Second},        // a short timeout is not waited past
		{"3000", "codex", "3600", 30 * time.Minute}, // and a long one is no licence to wait for ever
		{"nonsense", "claude", "", 5 * time.Minute},
	} {
		if got := askFor(c.arg, c.agent, c.limit); got != c.want {
			t.Errorf("askFor(%q, %q, %q) = %v, want %v", c.arg, c.agent, c.limit, got, c.want)
		}
	}
}

func TestAskKind(t *testing.T) {
	claude, codex := &Session{Agent: "claude"}, &Session{Agent: "codex"}
	for _, c := range []struct {
		to   string
		me   *Session
		want string
	}{
		{"codex", claude, "codex"}, {"Codex", claude, "codex"}, {"claude", codex, "claude"}, {"claude-code", codex, "claude"},
		{"partner", claude, "codex"}, {"partner", codex, "claude"},
		{"search-index-rebuild", claude, ""}, {"#17", claude, ""}, {"codex-review", claude, ""},
	} {
		if got := askKind(c.to, c.me); got != c.want {
			t.Errorf("askKind(%q) = %q, want %q", c.to, got, c.want)
		}
	}
}

func TestPartnerMode(t *testing.T) {
	for _, c := range []struct {
		agent, mode, want string
	}{
		{"claude", "bypassPermissions", "all"}, {"claude", "acceptEdits", "edit"},
		{"claude", "default", "read"}, {"claude", "plan", "read"}, {"claude", "", "read"},
		// a Codex session's record may be an older run's: with no process to ask, its partner only reads
		{"codex", "bypassPermissions", "read"}, {"codex", "", "read"},
	} {
		if got := partnerMode(&Session{Agent: c.agent, Mode: c.mode}); got != c.want {
			t.Errorf("partnerMode(%s, %q) = %q, want %q", c.agent, c.mode, got, c.want)
		}
	}
}

func TestPartnerLine(t *testing.T) {
	for _, c := range []struct {
		kind, line     string
		thread, answer string
		failed         bool
	}{
		{"codex", `{"type":"thread.started","thread_id":"0a1b"}`, "0a1b", "", false},
		{"codex", `{"type":"item.completed","item":{"type":"agent_message","text":"Done."}}`, "", "", false},
		{"codex", `not json`, "", "", false},
		{"codex", `{"type":"error","message":"Reconnecting... 1/5"}`, "", "", false},
		{"codex", `{"type":"turn.failed","error":{"message":"exceeded retry limit, last status: 429 Too Many Requests"}}`, "", "exceeded retry limit, last status: 429 Too Many Requests", true},
		{"claude", `{"type":"system","subtype":"init","session_id":"c0de"}`, "c0de", "", false},
		{"claude", `{"type":"system","subtype":"hook_started","session_id":"c0de"}`, "", "", false},
		{"claude", `{"type":"result","subtype":"success","is_error":false,"result":"Two tests fail.","session_id":"c0de"}`, "c0de", "Two tests fail.", false},
		{"claude", `{"type":"result","is_error":true,"result":"usage limit reached","session_id":"c0de"}`, "c0de", "usage limit reached", true},
	} {
		thread, answer, failed := partnerLine(c.kind, []byte(c.line))
		if thread != c.thread || answer != c.answer || failed != c.failed {
			t.Errorf("partnerLine(%s, %s) = %q %q %v", c.kind, c.line, thread, answer, failed)
		}
	}
}

func TestPartnerCmd(t *testing.T) {
	if codexBin() == "" {
		t.Skip("codex is not installed")
	}
	args := func(kind, mode, thread string) string {
		cmd, err := partnerCmd(t.Context(), kind, mode, t.TempDir(), thread, "/tmp/last.txt")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(cmd.Args[1:], " ")
	}
	if a := args("codex", "read", ""); !strings.Contains(a, `sandbox_mode="read-only"`) || strings.Contains(a, "resume") || strings.Contains(a, codexYolo) {
		t.Errorf("a new read-only Codex partner: %s", a)
	}
	if a := args("codex", "edit", "0a1b"); !strings.HasPrefix(a, "exec resume 0a1b ") || !strings.Contains(a, `sandbox_mode="workspace-write"`) {
		t.Errorf("a kept Codex partner that may edit: %s", a)
	}
	if a := args("codex", "all", ""); !strings.Contains(a, codexYolo) {
		t.Errorf("a Codex partner of an asker that may do anything: %s", a)
	}
	if a := args("claude", "read", ""); !strings.Contains(a, "--permission-mode plan") {
		t.Errorf("a read-only Claude Code partner: %s", a)
	}
	if a := args("claude", "edit", "c0de"); !strings.Contains(a, "--permission-mode acceptEdits") || !strings.HasSuffix(a, "--resume c0de") {
		t.Errorf("a kept Claude Code partner that may edit: %s", a)
	}
}

func TestPartnerJob(t *testing.T) {
	// the run ends first: the asker gets the answer in its tool call
	j := &partnerJob{finished: make(chan string, 1)}
	if !j.finish() || j.giveUp() {
		t.Error("a run that ended before the asker gave up is waited for")
	}
	// the asker gives up first: the answer travels as a message
	j = &partnerJob{finished: make(chan string, 1)}
	if !j.giveUp() || j.finish() {
		t.Error("a run that ended after the asker gave up has nobody waiting")
	}
}

func TestCodexToolSecs(t *testing.T) {
	const cfg = `model = "some-model"

[mcp_servers.other]
command = "other"
tool_timeout_sec = 30

[mcp_servers.agent-agent]
command = "/somewhere/agent-agent"
args = ["mcp"]

[notice]
hide = true
`
	if n := codexToolSecs(cfg); n != 0 {
		t.Errorf("another server's timeout was taken for ours: %d", n)
	}
	out, changed := withToolSecs(cfg, 900)
	if !changed || codexToolSecs(out) != 900 {
		t.Fatalf("not set: %s", out)
	}
	if !strings.Contains(out, "[mcp_servers.agent-agent]\ntool_timeout_sec = 900\ncommand = \"/somewhere/agent-agent\"") {
		t.Errorf("not under our header: %s", out)
	}
	if strings.Replace(out, "tool_timeout_sec = 900\n", "", 1) != cfg {
		t.Error("the rest of the file changed")
	}
	if again, changed := withToolSecs(out, 600); changed || again != out {
		t.Error("a timeout that is set is left alone")
	}
	if _, changed := withToolSecs("model = \"x\"\n", 900); changed {
		t.Error("nothing to set it on when we are not registered")
	}
	// a timeout the user wrote with a comment is read, and never written a second time
	noted := strings.Replace(cfg, "args = [\"mcp\"]", "args = [\"mcp\"]\ntool_timeout_sec = 120 # on purpose", 1)
	if n := codexToolSecs(noted); n != 120 {
		t.Errorf("a timeout with a comment after it: %d", n)
	}
	if _, changed := withToolSecs(noted, 900); changed {
		t.Error("a second tool_timeout_sec would make the file invalid")
	}
	if _, changed := withToolSecs(strings.Replace(cfg, "args = [\"mcp\"]", "tool_timeout_sec = \"soon\"", 1), 900); changed {
		t.Error("a timeout we cannot read is still one that is set")
	}
	if _, changed := withToolSecs(cfg+"\n[mcp_servers.agent-agent]\n", 900); changed {
		t.Error("with our header there twice, the file is not ours to edit")
	}
}

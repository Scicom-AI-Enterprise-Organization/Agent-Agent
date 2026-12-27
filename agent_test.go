package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGoalPrefix(t *testing.T) {
	for in, want := range map[string]string{
		"goal: ship it":             "ship it",
		"  Goal :  all tests pass ": "all tests pass",
		"GOAL: line one\nline two":  "line one\nline two",
	} {
		m := goalPrefix.FindStringSubmatch(in)
		if m == nil || m[1] != want {
			t.Errorf("%q -> %v, want %q", in, m, want)
		}
	}
	if goalPrefix.MatchString("my goal: is this") {
		t.Error("only a prompt that starts with goal: sets a goal")
	}
}

func TestShortDur(t *testing.T) {
	for d, want := range map[time.Duration]string{
		15 * time.Minute: "15m", time.Hour: "1h", 20 * time.Second: "20s", 90 * time.Minute: "1h30m",
	} {
		if got := shortDur(d); got != want {
			t.Errorf("%v -> %q, want %q", d, got, want)
		}
		if back, err := time.ParseDuration(shortDur(d)); err != nil || back != d {
			t.Errorf("%v does not round-trip", d)
		}
	}
}

func TestRetryable(t *testing.T) {
	net := lastEntry{IsAPIErr: true, Message: struct {
		Content json.RawMessage `json:"content"`
	}{json.RawMessage(`[{"type":"text","text":"Can't reach the API server (ENOTFOUND)"}]`)}}
	if !retryable(net) {
		t.Error("a network error should be retried")
	}
	for _, code := range []string{"authentication_failed", "billing_error", "rate_limit"} {
		e := net
		e.Error = code
		if retryable(e) {
			t.Errorf("%s must not be retried", code)
		}
	}
}

func TestEditHooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	orig := `{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"/x/.claude/session-restore/csr hook"}]},{"hooks":[{"type":"command","command":"/usr/bin/mine"}]}]}}`
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := editHooks(path, "/h/.agent-agent/bin/agent-agent", true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	s := string(b)
	if strings.Contains(s, "csr hook") {
		t.Error("csr hook should be replaced")
	}
	if !strings.Contains(s, "/usr/bin/mine") || !strings.Contains(s, `"model": "opus"`) {
		t.Error("other hooks and settings must survive")
	}
	if n := strings.Count(s, "agent-agent hook"); n != len(hookEvents)+2 {
		t.Errorf("want one hook per event and two waiters, got %d", n)
	}
	// re-running must not add a second copy
	if _, err := editHooks(path, "/h/.agent-agent/bin/agent-agent", true); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if n := strings.Count(string(b), "agent-agent hook"); n != len(hookEvents)+2 {
		t.Errorf("install twice: got %d hooks", n)
	}
	if _, err := editHooks(path, "/h/.agent-agent/bin/agent-agent", false); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if strings.Contains(string(b), "agent-agent hook") || !strings.Contains(string(b), "/usr/bin/mine") {
		t.Error("uninstall should remove only our hooks")
	}
}

func TestSaveSettingsKeepsOtherLines(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "env"), []byte("# mine\nAA_DSN=postgres:///x\nAA_TARGET=terminal\n"), 0o600)
	if err := saveSettings(dir, map[string]string{"AA_TARGET": "vscode"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "env"))
	s := string(b)
	if !strings.Contains(s, "# mine") || !strings.Contains(s, "AA_DSN=postgres:///x") || !strings.Contains(s, "AA_TARGET=vscode") || strings.Contains(s, "AA_TARGET=terminal") {
		t.Errorf("got:\n%s", s)
	}
}

func TestMaskDSN(t *testing.T) {
	if got := maskDSN("postgres://u:secret@h:5432/db"); strings.Contains(got, "secret") {
		t.Errorf("password leaked: %s", got)
	}
}

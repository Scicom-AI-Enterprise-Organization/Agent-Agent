package main

// Claude accounts, through claude-swap (`cswap`, github.com/realiti4/claude-swap) when it is
// installed: the dashboard shows each account's usage and switches the active one on request.
// When to do that is worked out in swap.go; Codex's accounts are in codexacct.go.
// Switching is only ever done because a person pressed Switch: the supervisor never rotates
// accounts by itself.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type acctCache struct {
	mu   sync.Mutex
	at   time.Time
	body json.RawMessage
	err  string
}

var accts acctCache

const (
	acctTTL      = 90 * time.Second
	acctErrorTTL = 15 * time.Second // an error is asked again sooner
)

// cswapBin finds cswap: on PATH, or where uv and pipx put it (launchd's PATH has neither).
func cswapBin() string {
	if p, err := exec.LookPath("cswap"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{home + "/.local/bin/cswap", "/opt/homebrew/bin/cswap", "/usr/local/bin/cswap"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// runCswap runs cswap with a PATH that also finds claude (cswap asks it who is logged in).
func runCswap(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	bin := cswapBin()
	if bin == "" {
		return nil, errors.New("cswap is not installed")
	}
	// Let it finish when the page that asked has been closed or left: a killed list would show as
	// an error everywhere, and a killed switch could stop halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	home, _ := os.UserHomeDir()
	cmd.Env = append(os.Environ(), "PATH="+strings.Join([]string{filepath.Dir(bin), home + "/.local/bin",
		"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}, ":"))
	cmd.Dir = home
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("cswap did not answer within %s", timeout)
	}
	if err != nil {
		// --json errors still come as a JSON envelope on stdout
		var env struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(out, &env) == nil && env.Error.Message != "" {
			return out, errors.New(env.Error.Message)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return out, errors.New(lastLine(strings.TrimSpace(string(ee.Stderr))))
		}
		return out, err
	}
	return out, nil
}

// accounts returns `cswap list --json`, read at most every acctTTL unless fresh is set.
func accounts(ctx context.Context, fresh bool) (json.RawMessage, time.Time, error) {
	accts.mu.Lock()
	defer accts.mu.Unlock()
	ttl := acctTTL
	if accts.err != "" {
		ttl = acctErrorTTL
	}
	if !fresh && !accts.at.IsZero() && time.Since(accts.at) < ttl {
		if accts.err != "" {
			return nil, accts.at, errors.New(accts.err)
		}
		return accts.body, accts.at, nil
	}
	out, err := runCswap(ctx, 60*time.Second, "list", "--json")
	accts.at, accts.body, accts.err = time.Now(), nil, ""
	if err == nil && !json.Valid(out) {
		err = errors.New("cswap list gave no JSON")
	}
	if err != nil {
		accts.err = err.Error()
		return nil, accts.at, err
	}
	accts.body = json.RawMessage(out)
	return accts.body, accts.at, nil
}

func (s *Server) handleAccounts(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"installed": cswapBin() != ""}
	fresh := r.URL.Query().Get("fresh") == "1"
	if fresh {
		s.codexRefresh(r.Context(), true)
	}
	if q := s.codexNow(); q != nil {
		out["codex"] = q
	}
	if list := s.codexList(); len(list) > 1 {
		out["codex_accounts"] = list
		for i := range list { // the logs may still be about the account before
			if a := &list[i]; a.Active {
				out["codex"] = &codexQuotaInfo{Plan: a.Plan, AsOf: a.ReadAt, Windows: a.Windows}
			}
		}
	}
	var claude json.RawMessage
	defer func() {
		out["swap"] = s.swapNow(r.Context(), claude)
		writeJSON(w, out)
	}()
	if out["installed"] == true {
		body, at, err := accounts(r.Context(), fresh)
		out["read_at"] = at
		if err != nil {
			out["error"] = err.Error()
		} else {
			out["list"], claude = body, body
		}
	}
}

// switchAccount makes account `to` (its number, email or alias) the one Claude Code uses.
func (s *Server) switchAccount(ctx context.Context, to string) (string, error) {
	to = strings.TrimSpace(to)
	if to == "" || strings.HasPrefix(to, "-") {
		return "", errors.New("say which account to switch to")
	}
	out, err := runCswap(ctx, 60*time.Second, "switch", to, "--json")
	if err != nil {
		return "", fmt.Errorf("cswap could not switch: %v", err)
	}
	var res struct {
		Switched bool     `json:"switched"`
		Message  string   `json:"message"`
		Warnings []string `json:"warnings"`
	}
	if json.Unmarshal(out, &res) != nil || res.Message == "" {
		return "", errors.New("cswap switch gave no answer")
	}
	accts.mu.Lock()
	accts.at = time.Time{} // the next read shows the new active account
	accts.mu.Unlock()
	if res.Switched {
		s.st.Event(ctx, "", "account_switched", res.Message)
	}
	msg := res.Message
	if len(res.Warnings) > 0 {
		msg += "\n" + strings.Join(res.Warnings, "\n")
	}
	return msg, nil
}

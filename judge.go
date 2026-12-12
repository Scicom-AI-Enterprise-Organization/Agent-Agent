package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type Verdict struct {
	Verdict string `json:"verdict"` // done | continue | needs_user | waiting
	Reason  string `json:"reason"`
	Next    string `json:"next"`
	Stuck   bool   `json:"stuck"` // failing the same way as in the earlier checks
}

const judgePrompt = `You supervise a Claude Code coding agent. It just stopped. Decide if it should keep working.

GOAL:
%s

NOTES ON THIS GOAL, oldest first. "[an earlier check paused the goal]" lines are what an earlier check
concluded, not something the agent said. "the user answered" lines are the human's replies since. A reply
is an instruction along the way. It does not replace the GOAL above, and the GOAL stays the finish line:
%s

WHAT EARLIER CHECKS OF THIS GOAL CONCLUDED (oldest first):
%s
%s
THE AGENT'S LAST MESSAGE (when it stopped):
"""
%s
"""

Reply with ONLY one JSON object, no prose:
{"verdict":"done|continue|needs_user|waiting","reason":"<one short sentence>","next":"<the concrete next step, if continue>","stuck":true|false}

- done: the whole GOAL, as written above, is achieved AND verified (tests/commands actually run, not merely planned or partly done). Judge this against the GOAL text, never against a reply: finishing what "the user answered" asked for (a commit, a push, an upload, a write-up) settles that reply and leaves the GOAL where it was.
- An open-ended GOAL has no finish line that can be checked: "make it better", "make it 100x", "state of the art", "keep improving" and the like. It is NOT done because a round of work ended, a result was reported, or the user's latest instruction was carried out. For such a goal answer continue, and make "next" the most promising further improvement the agent can start by itself. Answer done for it only when the newest "the user answered" line says to stop or that it is good enough.
- needs_user: it genuinely needs something only the human can give: a decision between real options, a credential, access, a payment, or approval for something risky/irreversible. Decide this from THE AGENT'S LAST MESSAGE alone: answer needs_user only when that message itself stops to ask the human, or says it cannot go on without them. A question from an earlier check or an earlier pause is not a reason. If the user has answered since, it is settled; if the last message does not raise it again, the agent has moved on and so do you.
- waiting: it started a long external job (training, CI, deploy, download, a remote run) and there is nothing useful to do until it finishes.
- continue: anything else. Work remains that it can do itself. This includes stopping to ask "should I continue?", "want me to…?", summarising partial progress, listing next steps instead of doing them, or giving up after one failed attempt.
- stuck: true only when the earlier checks show it failing the SAME way again, or reporting the same state with no real progress. A first failure, or a new and different problem, is not stuck. When stuck, make "next" a different approach from what it has been trying.`

// judge asks a small model (through the local claude CLI, so it uses the user's own login)
// whether the goal is done. Hooks and MCP are disabled for that call so it doesn't recurse.
// checkOut is the output of the goal's check command when it has one and it failed.
func judge(ctx context.Context, cfg Config, g *Goal, last, earlier, checkOut string) (Verdict, error) {
	check := ""
	if g.CheckCmd != "" {
		check = fmt.Sprintf("\nTHE GOAL HAS A CHECK COMMAND, AND IT JUST FAILED, so the goal is NOT done (never answer done):\n$ %s\n%s\n", g.CheckCmd, orNone(tail(checkOut, 1500)))
	}
	prompt := fmt.Sprintf(judgePrompt, g.Text, orNone(tail(judgeNotes(g.Note), 2500)), orNone(earlier), check, tail(last, 6000))
	var v Verdict
	if err := askClaude(ctx, cfg.JudgeModel, prompt, 90*time.Second, &v); err != nil {
		return Verdict{}, fmt.Errorf("judge: %w", err)
	}
	switch v.Verdict {
	case "done", "continue", "needs_user", "waiting":
	default:
		v.Verdict = "continue"
	}
	return v, nil
}

var noteStamp = regexp.MustCompile(`^\d\d-\d\d \d\d:\d\d `)

// judgeNotes labels a goal's notes for the judge. The agent's progress notes and the user's
// answers carry a timestamp; the reasons the supervisor itself paused the goal do not. Unlabelled,
// the judge read its own earlier "needs the user" back as the agent's words and paused the goal
// for the same question again and again, however often the user answered.
func judgeNotes(note string) string {
	var out []string
	for _, l := range strings.Split(note, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if !noteStamp.MatchString(l) {
			l = "[an earlier check paused the goal] " + l
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// askClaude runs one prompt through the local claude CLI (the user's own login) and decodes
// the JSON object in its answer. No tools, no MCP, no hooks, nothing saved: it cannot act,
// and it does not show up as a session of its own.
func askClaude(ctx context.Context, model, prompt string, timeout time.Duration, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, claudeBin(), "-p",
		"--model", model,
		"--no-session-persistence",
		"--strict-mcp-config",
		"--tools", "",
		"--settings", `{"disableAllHooks":true}`,
		"--output-format", "text")
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = append(os.Environ(), "AA_DISABLE=1")
	cmd.Dir = os.TempDir()
	var stdout, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%v: %s", err, tail(errb.String()+stdout.String(), 300))
	}
	s := stdout.String()
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j <= i {
		return fmt.Errorf("no JSON in %q", tail(s, 300))
	}
	if err := json.Unmarshal([]byte(s[i:j+1]), out); err != nil {
		return fmt.Errorf("%v in %q", err, tail(s, 300))
	}
	return nil
}

func claudeBin() string {
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{home + "/.local/bin/claude", "/opt/homebrew/bin/claude", "/usr/local/bin/claude"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "claude"
}

// lastAssistantText reads the end of a transcript JSONL and returns the newest assistant text.
func lastAssistantText(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const window = 512 << 10
	if st, err := f.Stat(); err == nil && st.Size() > window {
		_, _ = f.Seek(st.Size()-window, io.SeekStart)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	last := ""
	for sc.Scan() {
		var e struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Type != "assistant" {
			continue
		}
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(e.Message.Content, &blocks) != nil {
			continue
		}
		var b strings.Builder
		for _, bl := range blocks {
			if bl.Type == "text" && strings.TrimSpace(bl.Text) != "" {
				b.WriteString(bl.Text)
				b.WriteString("\n")
			}
		}
		if b.Len() > 0 {
			last = b.String()
		}
	}
	return strings.TrimSpace(last)
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

func head(s string, n int) string {
	s = strings.TrimSpace(s)
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// lastLine is the newest of a goal's notes: the reason it is in the state it is in.
func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(l[len(l)-1])
}

// oneLine folds text onto one line: notes are kept one per line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}

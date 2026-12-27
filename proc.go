package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type procInfo struct {
	PPID int
	Comm string
	Args string
}

func psInfo(pid int) (procInfo, bool) {
	out, err := exec.Command("ps", "-o", "ppid=,comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return procInfo{}, false
	}
	f := strings.Fields(strings.TrimSpace(string(out)))
	if len(f) < 2 {
		return procInfo{}, false
	}
	ppid, _ := strconv.Atoi(f[0])
	info := procInfo{PPID: ppid, Comm: strings.Join(f[1:], " ")}
	return info, true
}

func psArgs(pid int) string {
	out, _ := exec.Command("ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out))
}

func isClaudeProc(pid int, p procInfo) bool {
	base := filepath.Base(p.Comm)
	if base == "claude" {
		return true
	}
	if base == "node" || base == "bun" {
		a := psArgs(pid)
		return strings.Contains(a, "claude-code") || strings.Contains(a, "/claude ")
	}
	return false
}

// claudeAncestor walks up from pid to the first claude process (the session's CLI).
func claudeAncestor(pid int) int {
	for i := 0; pid > 1 && i < 12; i++ {
		p, ok := psInfo(pid)
		if !ok {
			return 0
		}
		if isClaudeProc(pid, p) {
			return pid
		}
		pid = p.PPID
	}
	return 0
}

// claudeAlive: the pid exists and is still a claude process (guards against pid reuse).
func claudeAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	p, ok := psInfo(pid)
	return ok && isClaudeProc(pid, p)
}

// hostApp finds what the claude process runs in: tmux, terminal (Terminal.app), iterm, vscode.
func hostApp(pid int) string {
	for i := 0; pid > 1 && i < 20; i++ {
		p, ok := psInfo(pid)
		if !ok {
			return ""
		}
		c := p.Comm
		switch {
		case strings.Contains(c, "tmux"):
			return "tmux"
		case strings.Contains(c, "Terminal.app"):
			return "terminal"
		case strings.Contains(c, "iTerm"):
			return "iterm"
		case strings.Contains(c, "Visual Studio Code"), strings.Contains(c, "Code Helper"),
			strings.Contains(c, "Cursor"):
			return "vscode"
		}
		pid = p.PPID
	}
	return ""
}

func ttyOf(pid int) string {
	out, _ := exec.Command("ps", "-o", "tty=", "-p", strconv.Itoa(pid)).Output()
	t := strings.TrimSpace(string(out))
	if t == "" || t == "??" {
		return ""
	}
	return "/dev/" + t
}

func asQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// inject types text + Return into the terminal that runs the session.
// tmux and Terminal.app/iTerm are driven directly; VS Code goes through the
// Agent-Agent VS Code extension's send queue (~/.agent-agent/send).
func inject(s *Session, text string) error {
	text = strings.ReplaceAll(text, "\n", " ")
	if s.Agent == "codex" && (s.PID <= 0 || !codexAlive(s.PID)) {
		return codexQueue(s, text) // no terminal found for it: Codex delivers the message itself
	}
	host := hostApp(s.PID)
	pane := s.Pane
	if pane == "" && (host == "tmux" || isLinux()) {
		pane = tmuxPaneOf(s.PID) // found by the scan: it never told us its pane
	}
	if pane != "" {
		if err := exec.Command("tmux", "send-keys", "-t", pane, "-l", text).Run(); err == nil {
			time.Sleep(150 * time.Millisecond)
			err := exec.Command("tmux", "send-keys", "-t", pane, "Enter").Run()
			if err == nil && s.Agent == "codex" {
				go func() { time.Sleep(time.Second); _ = exec.Command("tmux", "send-keys", "-t", pane, "Enter").Run() }()
			}
			return err
		}
	}
	if isLinux() {
		return errors.New("this session is not in tmux, so it cannot be typed into (run claude inside tmux)")
	}
	// Terminal.app and iTerm send the text and its Enter in one burst, which Claude Code and Codex
	// take for a paste: the Enter becomes a new line and nothing is sent. So Enter is pressed again
	// by itself; if the first one did send the text, the box is empty and this does nothing.
	switch host {
	case "terminal":
		tty := ttyOf(s.PID)
		if tty == "" {
			return errors.New("no tty")
		}
		script := fmt.Sprintf(`tell application "Terminal"
  repeat with w in windows
    repeat with t in tabs of w
      if tty of t is %s then
        do script %s in t
        delay 0.5
        do script "" in t
        return "ok"
      end if
    end repeat
  end repeat
end tell`, asQuote(tty), asQuote(text))
		out, err := exec.Command("osascript", "-e", script).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "ok") {
			return fmt.Errorf("Terminal.app tab not found: %s %v", strings.TrimSpace(string(out)), err)
		}
		return nil
	case "iterm":
		tty := ttyOf(s.PID)
		script := fmt.Sprintf(`tell application "iTerm2"
  repeat with w in windows
    repeat with t in tabs of w
      repeat with ss in sessions of t
        if tty of ss is %s then
          tell ss to write text %s
          delay 0.5
          tell ss to write text ""
          return "ok"
        end if
      end repeat
    end repeat
  end repeat
end tell`, asQuote(tty), asQuote(text))
		out, err := exec.Command("osascript", "-e", script).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "ok") {
			return fmt.Errorf("iTerm session not found: %v", err)
		}
		return nil
	case "vscode":
		home, _ := os.UserHomeDir()
		dir := filepath.Join(home, ".agent-agent", "send")
		job, err := vscodeJob(s.PID, map[string]any{"text": text})
		if err != nil {
			return err
		}
		if s.Agent == "codex" {
			go codexEnterAgain(dir, job, s.PID)
		}
		old := filepath.Join(home, ".claude", "session-restore", "send")
		if !dirExists(old) {
			return nil
		}
		for i := 0; i < 16; i++ { // the extension polls every 1.5 s
			time.Sleep(250 * time.Millisecond)
			if _, err := os.Stat(job); err != nil {
				return nil // claimed
			}
		}
		// not taken: a window still running the csr extension may own this terminal
		_ = os.Rename(job, filepath.Join(old, filepath.Base(job)))
		return nil
	}
	return errors.New("don't know how to type into this terminal (run claude in tmux, Terminal.app, iTerm or VS Code)")
}

// vscodeJob leaves a job for the extension in the VS Code window that owns the terminal of pid:
// text to type (send/), or a name for its tab (title/: a folder the extension before 2.1 never
// reads, so a window not reloaded since cannot take a name for text to type).
func vscodeJob(pid int, fields map[string]any) (string, error) {
	home, _ := os.UserHomeDir()
	sub := "send"
	if _, ok := fields["title"]; ok {
		sub = "title"
	}
	dir := filepath.Join(home, ".agent-agent", sub)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	fields["pid"], fields["ts"] = pid, time.Now().Unix()
	b, _ := json.Marshal(fields)
	tmp := filepath.Join(dir, fmt.Sprintf(".%d-%d.tmp", pid, time.Now().UnixNano()))
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return "", err
	}
	job := filepath.Join(dir, fmt.Sprintf("%d-%d.json", pid, time.Now().UnixNano()))
	return job, os.Rename(tmp, job)
}

// titleTerminal names the terminal tab a session runs in: VS Code through the extension, tmux by
// renaming its window, Terminal.app and iTerm through AppleScript.
func titleTerminal(s *Session, title string) error {
	if s.PID <= 0 {
		return errors.New("its terminal is not known yet (it has not reported a process)")
	}
	host := hostApp(s.PID)
	pane := s.Pane
	if pane == "" && (host == "tmux" || isLinux()) {
		pane = tmuxPaneOf(s.PID)
	}
	if pane != "" {
		return exec.Command("tmux", "rename-window", "-t", pane, title).Run()
	}
	switch host {
	case "vscode":
		_, err := vscodeJob(s.PID, map[string]any{"title": title})
		return err
	case "terminal", "iterm":
		tty := ttyOf(s.PID)
		if tty == "" {
			return errors.New("no tty")
		}
		script := fmt.Sprintf(`tell application "Terminal"
  repeat with w in windows
    repeat with t in tabs of w
      if tty of t is %s then
        set custom title of t to %s
        return "ok"
      end if
    end repeat
  end repeat
end tell`, asQuote(tty), asQuote(title))
		if host == "iterm" {
			script = fmt.Sprintf(`tell application "iTerm2"
  repeat with w in windows
    repeat with t in tabs of w
      repeat with ss in sessions of t
        if tty of ss is %s then
          tell ss to set name to %s
          return "ok"
        end if
      end repeat
    end repeat
  end repeat
end tell`, asQuote(tty), asQuote(title))
		}
		out, err := exec.Command("osascript", "-e", script).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "ok") {
			return fmt.Errorf("its tab was not found: %s %v", strings.TrimSpace(string(out)), err)
		}
		return nil
	}
	return errors.New("its terminal cannot be named from here (VS Code, tmux, Terminal.app and iTerm can)")
}

// codexEnterAgain: Codex takes keys that arrive in a burst for a paste, and an Enter that comes
// soon after one is added to it as a new line instead of sending the prompt. Once the text has
// been typed, press Enter again: if the first one sent it, the box is empty and this does nothing.
func codexEnterAgain(dir, job string, pid int) {
	for i := 0; i < 40; i++ { // the extension polls every 1.5 s
		time.Sleep(250 * time.Millisecond)
		if _, err := os.Stat(job); err != nil {
			break // claimed and typed
		}
	}
	time.Sleep(time.Second)
	b, _ := json.Marshal(map[string]any{"pid": pid, "text": "", "ts": time.Now().Unix()})
	tmp := filepath.Join(dir, fmt.Sprintf(".%d.enter.tmp", pid))
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, filepath.Join(dir, fmt.Sprintf("%d-%d.json", pid, time.Now().UnixNano())))
	}
}

// notify shows a desktop notification. On a Mac it is posted by the menu bar app, so it carries
// Agent-Agent's name and icon and a click opens url; without that app (or before macOS has been
// told it may notify) it goes through osascript, which shows Script Editor's icon.
func notify(title, msg, url string) {
	msg = head(msg, 220)
	if isLinux() {
		if p, err := exec.LookPath("notify-send"); err == nil {
			go exec.Command(p, title, msg).Run()
		}
		return
	}
	go func() {
		if bin := menuBinary(); bin != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			if exec.CommandContext(ctx, bin, "--notify", title, msg, url).Run() == nil {
				return
			}
		}
		_ = exec.Command("osascript", "-e",
			fmt.Sprintf("display notification %s with title %s", asQuote(msg), asQuote("Agent-Agent: "+title))).Run()
	}()
}

// menuBinary is the installed menu bar app's executable, or "" when it is not installed.
func menuBinary() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	p := filepath.Join(home, "Applications", appName, "Contents", "MacOS", "AgentAgentMenu")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

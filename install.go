package main

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed vscode-extension/package.json vscode-extension/extension.js menubar/AgentAgentMenu.swift menubar/AppIcon.png
var extraFS embed.FS

const (
	daemonLabel = "com.scicom.agent-agent"
	menuLabel   = "com.scicom.agent-agent-menu"
	appName     = "Agent-Agent.app"
	// what continue-claude-code (csr) installed; replaced by this tool
	oldAgent = "com.user.claude-session-restore"
	oldMenu  = "com.user.claude-sessions-menu"
)

var hookEvents = []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "Notification", "Stop", "StopFailure", "SessionEnd"}

func step(format string, a ...any) { fmt.Printf("  • "+format+"\n", a...) }

func runInstall(cfg Config, args []string) error {
	if isLinux() {
		return installLinux(cfg, args)
	}
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	dsn := fs.String("dsn", "", "Postgres connection string (default: keep current, or a local database named agent_agent)")
	judge := fs.String("judge", "", "claude (ask a small model if the goal is done) or none")
	vscode := fs.Bool("vscode", false, "reopen sessions in VS Code terminals and install the VS Code extension")
	terminal := fs.Bool("terminal", false, "reopen sessions in Terminal.app windows")
	workspace := fs.String("workspace", "", "VS Code workspace to open before restoring")
	caffeinate := fs.Bool("caffeinate", false, "keep the Mac from idle-sleeping while the supervisor runs")
	noMenu := fs.Bool("no-menubar", false, "skip the menu bar app")
	if err := fs.Parse(args); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	uid := fmt.Sprint(os.Getuid())
	fmt.Println("Installing Agent-Agent")

	// 1. the binary
	binDir := filepath.Join(cfg.Home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	bin := filepath.Join(binDir, "agent-agent")
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, _ = filepath.EvalSymlinks(self); self != bin {
		if err := copyFile(self, bin, 0o755); err != nil {
			return err
		}
	}
	linkCommands(filepath.Join(home, ".local", "bin"), bin, step)
	step("binary: %s", bin)

	// 2. settings: flags > what is already there > what csr had > defaults
	csrDir := filepath.Join(home, ".claude", "session-restore")
	csr := readKV(filepath.Join(csrDir, "config"))
	have := readKV(filepath.Join(cfg.Home, "env"))
	kv := map[string]string{}
	pick := func(key, flagVal, csrVal, def string) {
		switch {
		case flagVal != "":
			kv[key] = flagVal
		case have[key] != "":
		case csrVal != "":
			kv[key] = csrVal
		case def != "":
			kv[key] = def
		}
	}
	target := ""
	if *vscode {
		target = "vscode"
	} else if *terminal {
		target = "terminal"
	}
	if *dsn == "" && have["AA_DSN"] == "" && os.Getenv("AA_DSN") == "" {
		*dsn = guessDSN()
	}
	pick("AA_DSN", *dsn, "", "")
	pick("AA_JUDGE", *judge, "", "claude")
	pick("AA_TARGET", target, csr["TARGET"], "terminal")
	if *workspace != "" {
		if abs, err := filepath.Abs(*workspace); err == nil {
			*workspace = abs
		}
	}
	pick("AA_VSCODE_WORKSPACE", *workspace, csr["VSCODE_WORKSPACE"], "")
	pick("AA_AUTO_RESUME", "", csr["AUTO_RESUME"], "")
	pick("AA_RESUME_TEXT", "", csr["RESUME_TEXT"], "")
	if err := saveSettings(cfg.Home, kv); err != nil {
		return err
	}
	cfg = loadConfig()
	step("settings: %s", filepath.Join(cfg.Home, "env"))

	// 3. Postgres
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := ensureDatabase(ctx, cfg.DSN); err != nil {
		return fmt.Errorf("postgres (%s): %w\n  pass a reachable one with --dsn 'postgres://user:pass@host:5432/agent_agent'", maskDSN(cfg.DSN), err)
	}
	st, err := openStore(ctx, cfg.DSN, cfg.Machine)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	step("postgres: %s", maskDSN(cfg.DSN))

	// 4. take over from continue-claude-code: its tracked sessions, then its agents
	if n := importCSR(ctx, st, filepath.Join(csrDir, "state")); n > 0 {
		step("imported %d session(s) tracked by continue-claude-code", n)
	}
	st.Close()
	for _, l := range []string{oldAgent, oldMenu} {
		if exec.Command("launchctl", "bootout", "gui/"+uid+"/"+l).Run() == nil {
			step("stopped %s (replaced)", l)
		}
		_ = os.Remove(filepath.Join(home, "Library", "LaunchAgents", l+".plist"))
	}
	_ = exec.Command("pkill", "-x", "ClaudeSessions").Run()

	// 5. Claude Code hooks
	if changed, err := editHooks(filepath.Join(home, ".claude", "settings.json"), bin, true); err != nil {
		return fmt.Errorf("hooks: %w", err)
	} else if changed {
		step("hooks added to ~/.claude/settings.json (backup: settings.json.bak-agent-agent)")
	} else {
		step("hooks already in ~/.claude/settings.json")
	}

	// 6. MCP server, for every project
	claude := claudeBin()
	_ = exec.Command(claude, "mcp", "remove", "--scope", "user", "agent-agent").Run()
	if out, err := exec.Command(claude, "mcp", "add", "--scope", "user", "agent-agent", "--", bin, "mcp").CombinedOutput(); err != nil {
		step("MCP: could not register (%s). Run: claude mcp add --scope user agent-agent -- %s mcp", strings.TrimSpace(string(out)), bin)
	} else {
		step("MCP tools registered (user scope)")
	}

	// 6b. Codex, when it is installed: the same hooks and tools
	installCodex(bin, step)

	// 7. the daemon, kept alive by launchd
	prog := []string{bin, "serve"}
	if *caffeinate {
		prog = append([]string{"/usr/bin/caffeinate", "-i"}, prog...)
	}
	path := strings.Join([]string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}, ":")
	if err := loadAgent(daemonLabel, prog, map[string]string{"PATH": path, "HOME": home}, filepath.Join(cfg.Home, "daemon.log"), true); err != nil {
		return fmt.Errorf("launchd: %w", err)
	}
	up := false
	for i := 0; i < 40 && !up; i++ {
		time.Sleep(250 * time.Millisecond)
		var r opResp
		up = post(cfg, "/op", opReq{Op: "ping"}, time.Second, &r) == nil
	}
	if up {
		step("supervisor running on http://%s (launchd: %s)", dialAddr(cfg.Addr), daemonLabel)
	} else {
		step("supervisor did not come up: see %s", filepath.Join(cfg.Home, "daemon.log"))
	}

	// 8. VS Code extension
	if cfg.Target == "vscode" || *vscode {
		if err := installExtension(cfg); err != nil {
			step("VS Code extension: %v", err)
		} else {
			step("VS Code extension installed (reload VS Code windows to activate it)")
		}
	}

	// 9. menu bar app
	if !*noMenu {
		if err := installMenubar(cfg, home); err != nil {
			step("menu bar app: %v", err)
		} else {
			step("menu bar app: ~/Applications/%s", appName)
		}
	}

	fmt.Printf("\nDone. Dashboard: http://%s/\n", dialAddr(cfg.Addr))
	fmt.Println("Sessions already running keep their old hooks until restarted; new ones report in right away.")
	fmt.Println(`In any session, type "goal: <what done looks like>" to keep it working until it gets there.`)
	if cfg.Target != "vscode" {
		fmt.Println("One-time: allow Terminal automation so restores can open windows:")
		fmt.Println(`  osascript -e 'tell application "Terminal" to do script "echo ok"'`)
	}
	return nil
}

func runUninstall(cfg Config) error {
	if isLinux() {
		return uninstallLinux(cfg)
	}
	home, _ := os.UserHomeDir()
	uid := fmt.Sprint(os.Getuid())
	for _, l := range []string{daemonLabel, menuLabel} {
		_ = exec.Command("launchctl", "bootout", "gui/"+uid+"/"+l).Run()
		_ = os.Remove(filepath.Join(home, "Library", "LaunchAgents", l+".plist"))
	}
	_ = exec.Command("pkill", "-x", "AgentAgentMenu").Run()
	_ = os.RemoveAll(filepath.Join(home, "Applications", appName))
	if _, err := editHooks(filepath.Join(home, ".claude", "settings.json"), filepath.Join(cfg.Home, "bin", "agent-agent"), false); err != nil {
		fmt.Println("hooks:", err)
	}
	_ = exec.Command(claudeBin(), "mcp", "remove", "--scope", "user", "agent-agent").Run()
	uninstallCodex(filepath.Join(cfg.Home, "bin", "agent-agent"))
	if code := vscodeCLI(); code != "" {
		_ = exec.Command(code, "--uninstall-extension", "scicom.agent-agent").Run()
	}
	unlinkCommands(filepath.Join(home, ".local", "bin"), filepath.Join(cfg.Home, "bin", "agent-agent"))
	fmt.Printf("Removed the launchd agents, hooks, MCP server, extension and menu bar app.\n"+
		"Kept: %s and the Postgres database (goals, messages, history). Delete them yourself if you want them gone.\n", cfg.Home)
	return nil
}

// ---------- pieces ----------

// linkCommands puts agent-agent and claude-ping (the same binary) in dir. A claude-ping that is not
// ours is left alone.
func linkCommands(dir, bin string, step func(string, ...any)) {
	if !dirExists(dir) {
		return
	}
	link := filepath.Join(dir, "agent-agent")
	_ = os.Remove(link)
	_ = os.Symlink(bin, link)
	link = filepath.Join(dir, "claude-ping")
	if _, err := os.Lstat(link); err == nil && !linksTo(link, bin) {
		step("claude-ping: %s is another one and was left alone; `agent-agent ping` is the one that comes with this", link)
		return
	}
	_ = os.Remove(link)
	_ = os.Symlink(bin, link)
}

func unlinkCommands(dir, bin string) {
	_ = os.Remove(filepath.Join(dir, "agent-agent"))
	if link := filepath.Join(dir, "claude-ping"); linksTo(link, bin) {
		_ = os.Remove(link)
	}
}

func linksTo(link, bin string) bool { to, err := os.Readlink(link); return err == nil && to == bin }

func dirExists(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	signFixed(tmp)
	return os.Rename(tmp, dst) // rename: safe to replace a running binary
}

// signFixed gives the program an identity that stays the same from build to build. macOS remembers
// by it what a program may open; without it every update is a new program, and `git`, `ssh` and
// whatever else the supervisor runs in ~/Documents hang until the user has allowed it again.
func signFixed(path string) {
	if isLinux() {
		return
	}
	const id = "com.scicom.agent-agent"
	out, err := exec.Command("codesign", "-s", "-", "--force", "--identifier", id, "--requirements", `=designated => identifier "`+id+`"`, path).CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "  ! could not sign the program (%v: %s): macOS may ask for your folders again after this update\n", err, strings.TrimSpace(string(out)))
	}
}

func readKV(path string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "="); ok && !strings.HasPrefix(k, "#") {
			out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return out
}

// guessDSN finds a local Postgres socket (Homebrew uses /tmp, sometimes on another port).
func guessDSN() string {
	for _, dir := range []string{"/tmp", "/var/run/postgresql"} {
		socks, _ := filepath.Glob(dir + "/.s.PGSQL.*")
		for _, s := range socks {
			if port := strings.TrimPrefix(filepath.Base(s), ".s.PGSQL."); !strings.Contains(port, ".") {
				return "postgres:///agent_agent?host=" + dir + "&port=" + port
			}
		}
	}
	return "postgres://localhost:5432/agent_agent"
}

// ensureDatabase creates the database named in the DSN if the server is there but it is not.
func ensureDatabase(ctx context.Context, dsn string) error {
	pc, err := pgx.ParseConfig(dsn)
	if err != nil {
		return err
	}
	conn, err := pgx.ConnectConfig(ctx, pc)
	if err == nil {
		return conn.Close(ctx)
	}
	if !strings.Contains(err.Error(), "does not exist") {
		return err
	}
	name := pc.Database
	admin := pc.Copy()
	admin.Database = "postgres"
	ac, err := pgx.ConnectConfig(ctx, admin)
	if err != nil {
		return err
	}
	defer ac.Close(ctx)
	_, err = ac.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize())
	return err
}

// importCSR copies the sessions continue-claude-code was tracking, so they are still
// reopened after the next restart.
func importCSR(ctx context.Context, st *Store, dir string) int {
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	home, _ := os.UserHomeDir()
	n := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var j struct {
			PID  int    `json:"pid"`
			Boot int64  `json:"boot"`
			ID   string `json:"session_id"`
			Cwd  string `json:"cwd"`
			Mode string `json:"permission_mode"`
			Busy bool   `json:"busy"`
		}
		if json.Unmarshal(b, &j) != nil || j.ID == "" || j.PID <= 0 {
			continue
		}
		// Only sessions the supervisor has never seen. csr's folder is left in place, so this runs
		// on every install: bringing back one that has since exited (with csr's old boot id) made
		// the next sweep take it for open before a restart and reopen it.
		if old, _ := st.Session(ctx, j.ID); old != nil {
			continue
		}
		tr := filepath.Join(home, ".claude", "projects", nonAlnum.ReplaceAllString(j.Cwd, "-"), j.ID+".jsonl")
		host := ""
		if claudeAlive(j.PID) {
			host = hostApp(j.PID)
		}
		if _, _, err := st.Touch(ctx, touch{ID: j.ID, Cwd: j.Cwd, Transcript: tr, Event: "import", PID: j.PID,
			Mode: j.Mode, Host: host, Boot: j.Boot}); err != nil {
			continue
		}
		if j.Busy {
			_ = st.SetStatus(ctx, j.ID, "busy")
		}
		n++
	}
	return n
}

// editHooks adds (or removes) our hook command on every event, and drops csr's.
func editHooks(path, bin string, add bool) (bool, error) {
	return editHooksFor(path, bin, add, hookEvents, "")
}

// editHooksFor edits a Claude Code style hooks file: Claude's settings.json, or Codex's hooks.json
// (the same layout). args follows `hook` in our command, e.g. " --agent codex".
func editHooksFor(path, bin string, add bool, events []string, args string) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		raw = []byte("{}")
	} else if err != nil {
		return false, err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return false, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	hooks, _ := root["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	ours := func(cmd string) bool {
		return strings.Contains(cmd, "agent-agent hook") || strings.Contains(cmd, "agent-agent' hook") || strings.Contains(cmd, "session-restore/csr hook")
	}
	changed := false
	// strip our command (and csr's) from every event
	for ev, v := range hooks {
		groups, _ := v.([]any)
		var keptGroups []any
		for _, g := range groups {
			gm, _ := g.(map[string]any)
			list, _ := gm["hooks"].([]any)
			var kept []any
			for _, h := range list {
				hm, _ := h.(map[string]any)
				if cmd, _ := hm["command"].(string); ours(cmd) {
					changed = true
					continue
				}
				kept = append(kept, h)
			}
			if len(kept) > 0 {
				gm["hooks"] = kept
				keptGroups = append(keptGroups, gm)
			}
		}
		if len(keptGroups) > 0 {
			hooks[ev] = keptGroups
		} else {
			delete(hooks, ev)
		}
	}
	if add {
		cmd := shq(bin) + " hook" + args
		if !strings.ContainsAny(bin, " '\"") {
			cmd = bin + " hook" + args
		}
		for _, ev := range events {
			h := map[string]any{"type": "command", "command": cmd}
			if ev == "Stop" {
				h["timeout"] = 300 // a check command, then the judge
			} else {
				h["timeout"] = 10
			}
			groups, _ := hooks[ev].([]any)
			list := []any{h}
			if args == "" && (ev == "Stop" || ev == "SessionStart") { // what wakes the session later (wakeup.go)
				list = append(list, map[string]any{"type": "command", "command": cmd + " --wait", "asyncRewake": true, "timeout": waitSecs})
			}
			hooks[ev] = append(groups, map[string]any{"hooks": list})
		}
		changed = !strings.Contains(string(raw), cmd) || changed
	}
	if len(hooks) > 0 {
		root["hooks"] = hooks
	} else {
		delete(root, "hooks")
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return false, err
	}
	if string(out) == strings.TrimSpace(string(raw)) {
		return false, nil
	}
	if len(raw) > 2 {
		_ = os.WriteFile(path+".bak-agent-agent", raw, 0o600)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(out, '\n'), 0o600); err != nil {
		return false, err
	}
	return changed, os.Rename(tmp, path)
}

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func loadAgent(label string, prog []string, env map[string]string, logPath string, keepAlive bool) error {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
`)
	fmt.Fprintf(&b, "  <key>Label</key><string>%s</string>\n  <key>ProgramArguments</key><array>", label)
	for _, a := range prog {
		fmt.Fprintf(&b, "<string>%s</string>", xmlEsc(a))
	}
	// Without a type launchd runs it below every app: on a busy computer the supervisor then answers
	// last, and looks dead.
	b.WriteString("</array>\n  <key>RunAtLoad</key><true/>\n  <key>ProcessType</key><string>Interactive</string>\n")
	if keepAlive {
		b.WriteString("  <key>KeepAlive</key><true/>\n  <key>ThrottleInterval</key><integer>5</integer>\n")
	} else {
		b.WriteString("  <key>LimitLoadToSessionType</key><string>Aqua</string>\n")
	}
	if len(env) > 0 {
		b.WriteString("  <key>EnvironmentVariables</key><dict>")
		for k, v := range env {
			fmt.Fprintf(&b, "<key>%s</key><string>%s</string>", k, xmlEsc(v))
		}
		b.WriteString("</dict>\n")
	}
	if logPath != "" {
		fmt.Fprintf(&b, "  <key>StandardOutPath</key><string>%s</string>\n  <key>StandardErrorPath</key><string>%s</string>\n", xmlEsc(logPath), xmlEsc(logPath))
	}
	b.WriteString("</dict></plist>\n")
	plist := filepath.Join(dir, label+".plist")
	if err := os.WriteFile(plist, []byte(b.String()), 0o644); err != nil {
		return err
	}
	dom := "gui/" + fmt.Sprint(os.Getuid())
	_ = exec.Command("launchctl", "bootout", dom+"/"+label).Run()
	var out []byte
	var err error
	for i := 0; i < 50; i++ { // bootout is asynchronous, and slow on a busy computer; bootstrap can race it
		time.Sleep(400 * time.Millisecond)
		if out, err = exec.Command("launchctl", "bootstrap", dom, plist).CombinedOutput(); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
}

func vscodeCLI() string {
	if p, err := exec.LookPath("code"); err == nil {
		return p
	}
	p := "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return ""
}

// installExtension packs the embedded extension into a .vsix (a zip) and installs it.
func installExtension(cfg Config) error {
	code := vscodeCLI()
	if code == "" {
		return errors.New("VS Code not found (brew install --cask visual-studio-code)")
	}
	vsix := filepath.Join(cfg.Home, "agent-agent.vsix")
	f, err := os.Create(vsix)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	put := func(name string, data []byte) {
		if w, e := zw.Create(name); e == nil {
			_, _ = w.Write(data)
		}
	}
	put("[Content_Types].xml", []byte(`<?xml version="1.0" encoding="utf-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension=".json" ContentType="application/json"/>
  <Default Extension=".js" ContentType="application/javascript"/>
  <Default Extension=".vsixmanifest" ContentType="text/xml"/>
</Types>`))
	put("extension.vsixmanifest", []byte(`<?xml version="1.0" encoding="utf-8"?>
<PackageManifest Version="2.0.0" xmlns="http://schemas.microsoft.com/developer/vsx-schema/2011">
  <Metadata>
    <Identity Language="en-US" Id="agent-agent" Version="2.1.0" Publisher="scicom"/>
    <DisplayName>Agent-Agent</DisplayName>
    <Description xml:space="preserve">Lets the Agent-Agent supervisor reopen Claude Code sessions in integrated terminals and type into them.</Description>
    <Properties>
      <Property Id="Microsoft.VisualStudio.Code.Engine" Value="^1.80.0"/>
    </Properties>
  </Metadata>
  <Installation><InstallationTarget Id="Microsoft.VisualStudio.Code"/></Installation>
  <Dependencies/>
  <Assets>
    <Asset Type="Microsoft.VisualStudio.Code.Manifest" Path="extension/package.json" Addressable="true"/>
  </Assets>
</PackageManifest>`))
	for _, n := range []string{"package.json", "extension.js"} {
		b, err := extraFS.ReadFile("vscode-extension/" + n)
		if err != nil {
			return err
		}
		put("extension/"+n, b)
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if out, err := exec.Command(code, "--install-extension", vsix, "--force").CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, tail(strings.TrimSpace(string(out)), 300))
	}
	// the csr extension did the same job against the old folders
	_ = exec.Command(code, "--uninstall-extension", "local.claude-session-restore").Run()
	return nil
}

// installMenubar compiles the embedded Swift source into ~/Applications and starts it at login.
func installMenubar(cfg Config, home string) error {
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		return errors.New("swiftc not found (xcode-select --install), skipped")
	}
	src, err := extraFS.ReadFile("menubar/AgentAgentMenu.swift")
	if err != nil {
		return err
	}
	iconPNG, _ := extraFS.ReadFile("menubar/AppIcon.png")
	apps := filepath.Join(home, "Applications")
	dst := filepath.Join(apps, appName)
	build := filepath.Join(cfg.Home, "build")
	app := filepath.Join(build, appName)
	run := func() error {
		// Only one copy may exist: with a second one under the same id in a hidden folder, macOS
		// refuses the app's notifications without ever asking.
		if _, err := os.Stat(app); err == nil {
			_ = exec.Command(lsregister, "-u", app).Run()
			_ = os.RemoveAll(app)
		}
		_ = exec.Command("pkill", "-x", "AgentAgentMenu").Run()
		return loadAgent(menuLabel, []string{filepath.Join(dst, "Contents", "MacOS", "AgentAgentMenu")}, nil, "", false)
	}
	// Built from the same source already: keep the app as it is. A rebuild gives it a new
	// signature, and macOS may then ask again whether it is allowed to show notifications.
	sum := sha256.Sum256(append(append([]byte(version+"\n"), src...), iconPNG...))
	stamp := hex.EncodeToString(sum[:])
	if have, _ := os.ReadFile(filepath.Join(dst, "Contents", "Resources", "build.stamp")); string(have) == stamp {
		return run()
	}
	_ = os.RemoveAll(app)
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755); err != nil {
		return err
	}
	res := filepath.Join(app, "Contents", "Resources")
	if err := os.MkdirAll(res, 0o755); err != nil {
		return err
	}
	iconKey := ""
	if makeIcns(iconPNG, build, filepath.Join(res, "AppIcon.icns")) == nil {
		iconKey = "\n  <key>CFBundleIconFile</key><string>AppIcon</string>"
	}
	if err := os.WriteFile(filepath.Join(res, "build.stamp"), []byte(stamp), 0o644); err != nil {
		return err
	}
	srcPath := filepath.Join(build, "AgentAgentMenu.swift")
	if err := os.WriteFile(srcPath, src, 0o644); err != nil {
		return err
	}
	exe := filepath.Join(app, "Contents", "MacOS", "AgentAgentMenu")
	if out, err := exec.Command(swiftc, "-O", "-o", exe, srcPath, "-framework", "AppKit", "-framework", "UserNotifications").CombinedOutput(); err != nil {
		return fmt.Errorf("swiftc: %s", tail(strings.TrimSpace(string(out)), 600))
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>Agent-Agent</string>
  <key>CFBundleDisplayName</key><string>Agent-Agent</string>` + iconKey + `
  <key>CFBundleIdentifier</key><string>com.scicom.agent-agent.menu</string>
  <key>CFBundleExecutable</key><string>AgentAgentMenu</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>` + version + `</string>
  <key>LSMinimumSystemVersion</key><string>12.0</string>
  <key>LSUIElement</key><true/>
</dict></plist>
`
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		return err
	}
	_ = exec.Command("codesign", "-s", "-", "--force", app).Run()
	if err := os.MkdirAll(apps, 0o755); err != nil {
		return err
	}
	_ = exec.Command("pkill", "-x", "AgentAgentMenu").Run()
	_ = os.RemoveAll(dst)
	if out, err := exec.Command("cp", "-R", app, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("copy: %s", out)
	}
	// have macOS read the bundle again, so notifications show the icon straight away
	_ = exec.Command(lsregister, "-f", dst).Run()
	_ = os.RemoveAll(filepath.Join(apps, "Claude Sessions.app")) // the csr menu bar app this replaces
	return run()
}

const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

// makeIcns turns the 1024 px app icon into the .icns a Mac bundle wants.
func makeIcns(png []byte, tmp, out string) error {
	if len(png) == 0 {
		return errors.New("no icon")
	}
	set := filepath.Join(tmp, "AppIcon.iconset")
	_ = os.RemoveAll(set)
	if err := os.MkdirAll(set, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(set)
	src := filepath.Join(tmp, "AppIcon.png")
	if err := os.WriteFile(src, png, 0o644); err != nil {
		return err
	}
	for _, n := range []int{16, 32, 128, 256, 512} {
		for _, scale := range []int{1, 2} {
			name := fmt.Sprintf("icon_%dx%d.png", n, n)
			if scale == 2 {
				name = fmt.Sprintf("icon_%dx%d@2x.png", n, n)
			}
			px := strconv.Itoa(n * scale)
			if err := exec.Command("sips", "-z", px, px, src, "--out", filepath.Join(set, name)).Run(); err != nil {
				return err
			}
		}
	}
	return exec.Command("iconutil", "-c", "icns", "-o", out, set).Run()
}

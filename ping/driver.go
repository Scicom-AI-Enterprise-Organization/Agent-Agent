package ping

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// driver wraps the system `ssh`/`rsync` binaries with SSH connection multiplexing.
//
// We deliberately shell out rather than use a native Go SSH client: the whole point
// of claude-ping is a master connection that PERSISTS across separate CLI
// invocations (ControlMaster + ControlPersist=yes). A native connection would die
// with the process; only the OS ssh master socket survives between commands.
type driver struct {
	cfg      Config
	hostspec string   // user@host
	sshOpts  []string // shared ssh options (multiplexing + keepalive)
}

func newDriver(cfg Config) (*driver, error) {
	if cfg.Host == "" {
		return nil, fmt.Errorf("no host — set PING_HOST (an address, or a name from ~/.ssh/config), or create claude-ping.json")
	}
	home, _ := os.UserHomeDir()
	// Best-effort: ControlPath lives under ~/.ssh.
	if home != "" {
		_ = os.MkdirAll(home+"/.ssh", 0o700)
	}
	hostspec := cfg.Host
	if cfg.User != "" {
		hostspec = cfg.User + "@" + cfg.Host
	}
	var opts []string
	if cfg.Port != "" {
		opts = append(opts, "-p", cfg.Port)
	}
	if cfg.Key != "" {
		opts = append(opts, "-i", cfg.Key)
	}
	opts = append(opts,
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
		"-o", "ControlMaster=auto", "-o", "ControlPath="+home+"/.ssh/cm-cping-%r-%h-%p", "-o", "ControlPersist=yes",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4", "-o", "TCPKeepAlive=yes",
		"-o", "ConnectTimeout=15",
	)
	return &driver{cfg: cfg, hostspec: hostspec, sshOpts: opts}, nil
}

// sshArgs builds the argv for an `ssh` invocation with the shared options.
func (d *driver) sshArgs(extra ...string) []string {
	args := append([]string{}, d.sshOpts...)
	args = append(args, d.hostspec)
	return append(args, extra...)
}

// runStreamed runs ssh <opts> host <remoteCmd> with stdio wired to the terminal.
func (d *driver) runStreamed(remoteCmd string) error {
	var extra []string
	if remoteCmd != "" {
		extra = []string{remoteCmd}
	}
	cmd := exec.Command("ssh", d.sshArgs(extra...)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	if fi, err := os.Stdout.Stat(); err == nil && fi.Mode()&os.ModeNamedPipe != 0 {
		// Into a pipe (`claude-ping exec … | head`) the output goes through us: when the reader
		// has had enough we end with it. ssh would exit 255, as if the connection had failed,
		// and the command would be run again.
		cmd.Stdout = struct{ io.Writer }{os.Stdout}
	}
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// dropped: ssh itself failed (it exits 255), as opposed to the remote command answering
// with an error of its own.
func dropped(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 255
}

var retryDelay = 2 * time.Second

// retry runs fn up to 3 times, waiting 2 s and then 4 s, when the connection failed. A command that
// ran and failed is never run again: it may have done half its work.
func retry(label string, fn func() error) error { return retryIf(label, dropped, fn) }

func retryIf(label string, again func(error) bool, fn func() error) error {
	const max = 3
	delay := retryDelay
	var err error
	for n := 1; n <= max; n++ {
		if err = fn(); err == nil || !again(err) {
			return err
		}
		if n >= max {
			fmt.Fprintf(os.Stderr, "[claude-ping] failed after %d tries: %s\n", max, label)
			return err
		}
		fmt.Fprintf(os.Stderr, "[claude-ping] connection failed — retry %d/%d in %v…\n", n, max, delay)
		time.Sleep(delay)
		delay *= 2
	}
	return err
}

// need returns an error if a required config value is empty.
func need(val, name string) error {
	if val == "" {
		return fmt.Errorf("%s not configured", name)
	}
	return nil
}

// --- verbs ------------------------------------------------------------------

func (d *driver) up() error {
	if err := retry("ssh true", func() error { return d.runStreamed("true") }); err != nil {
		return fmt.Errorf("could not open master connection")
	}
	if err := d.control("check"); err != nil {
		return fmt.Errorf("could not open master connection")
	}
	fmt.Printf("[claude-ping] master connection OPEN -> %s (persists until 'down')\n", d.hostspec)
	return nil
}

func (d *driver) check() error {
	if err := d.control("check"); err != nil {
		fmt.Println("[claude-ping] no master connection (a command will auto-open one)")
		return err
	}
	fmt.Printf("[claude-ping] master connection ALIVE -> %s\n", d.hostspec)
	return nil
}

func (d *driver) down() error {
	if err := d.control("exit"); err != nil {
		fmt.Println("[claude-ping] no master connection to close")
		return nil
	}
	fmt.Println("[claude-ping] master connection closed")
	return nil
}

// control runs `ssh -O <op>` (check/exit) against the master, suppressing output.
func (d *driver) control(op string) error {
	args := append([]string{}, d.sshOpts...)
	args = append(args, "-O", op, d.hostspec)
	cmd := exec.Command("ssh", args...)
	return cmd.Run()
}

func (d *driver) exec(remoteCmd string) error {
	return retry(remoteCmd, func() error { return d.runStreamed(remoteCmd) })
}

func (d *driver) logs(n int) error {
	// With no train_log configured, fall back to the default session's own log so
	// `run` + `logs` works out of the box.
	path := d.cfg.TrainLog
	if path == "" {
		path = d.paths("", "").log
	}
	cmd := fmt.Sprintf("tail -n %d %s", n, shellQuote(path))
	return retry(cmd, func() error { return d.runStreamed(cmd) })
}

func (d *driver) status() error {
	if err := need(d.cfg.StatusJSON, "status_json"); err != nil {
		return err
	}
	cmd := fmt.Sprintf("cat %s 2>/dev/null || echo '{\"error\":\"no status.json yet\"}'", d.cfg.StatusJSON)
	return retry(cmd, func() error { return d.runStreamed(cmd) })
}

func (d *driver) gpu() error {
	const cmd = "nvidia-smi --query-gpu=utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw --format=csv,noheader 2>/dev/null || echo 'no nvidia-smi'"
	return retry(cmd, func() error { return d.runStreamed(cmd) })
}

func (d *driver) launch() error {
	if err := need(d.cfg.LaunchCmd, "launch_cmd"); err != nil {
		return err
	}
	fmt.Println("[claude-ping] launch")
	return retry(d.cfg.LaunchCmd, func() error { return d.runStreamed(d.cfg.LaunchCmd) })
}

func (d *driver) bootstrap() error {
	if err := need(d.cfg.BootstrapCmd, "bootstrap_cmd"); err != nil {
		return err
	}
	return retry(d.cfg.BootstrapCmd, func() error { return d.runStreamed(d.cfg.BootstrapCmd) })
}

func (d *driver) shell() error {
	return d.runStreamed("")
}

func (d *driver) follow(n int) error {
	path := d.cfg.TrainLog
	if path == "" {
		path = d.paths("", "").log
	}
	// Streaming (tail -f): humans only. No retry — it blocks by design.
	return d.runStreamed(fmt.Sprintf("tail -n %d -f %s", n, shellQuote(path)))
}

func (d *driver) sync() error {
	if err := need(d.cfg.RemoteDir, "remote_dir"); err != nil {
		return err
	}
	fmt.Printf("[claude-ping] rsync %s -> %s:%s\n", d.cfg.LocalDir, d.hostspec, d.cfg.RemoteDir)
	rsh := "ssh " + strings.Join(d.sshOpts, " ")
	// --no-owner/--no-group/--no-perms: container/overlay filesystems (e.g.
	// RunPod pods) reject chown/chmod, which turns every -a sync into rsync
	// exit 23 even though all file data transferred fine.
	args := []string{"-az", "--no-owner", "--no-group", "--no-perms", "--delete", "-e", rsh}
	for _, e := range d.cfg.SyncExcludes {
		args = append(args, "--exclude", e)
	}
	// Protect remote-only state that lives under remote_dir. It has no local
	// counterpart, so --delete would otherwise remove it — and deleting a running
	// session's pid/done files makes a live job look finished. Excluded paths are
	// also protected from deletion.
	for _, p := range []string{d.cfg.RunDir, d.cfg.TrainLog, d.cfg.StatusJSON} {
		if pat := excludeUnder(d.cfg.RemoteDir, p); pat != "" {
			args = append(args, "--exclude", pat)
		}
	}
	args = append(args, d.cfg.LocalDir+"/", d.hostspec+":"+d.cfg.RemoteDir+"/")
	return retryIf("rsync", func(error) bool { return true }, func() error { // safe to repeat
		cmd := exec.Command("rsync", args...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		err := cmd.Run()
		// rsync 23 = partial transfer (attrs/some files), 24 = source files
		// vanished mid-sync. Everything that could be copied WAS copied —
		// warn instead of failing (a retry would just repeat the warning).
		var ee *exec.ExitError
		if errors.As(err, &ee) && (ee.ExitCode() == 23 || ee.ExitCode() == 24) {
			fmt.Fprintf(os.Stderr, "[claude-ping] rsync exit %d (partial-transfer warning, e.g. chown on container fs) — treated as success\n", ee.ExitCode())
			return nil
		}
		return err
	})
}

// excludeUnder turns an absolute remote path into an rsync --exclude pattern anchored
// to the transfer root, or "" when the path isn't inside root at all.
func excludeUnder(root, path string) string {
	if root == "" || path == "" {
		return ""
	}
	root = strings.TrimSuffix(root, "/")
	rel := strings.TrimPrefix(path, root+"/")
	if rel == path || rel == "" {
		return ""
	}
	return "/" + rel // leading slash: relative to the transfer root, not any subdir
}

// envSync pushes selected secret/env variables to a file on the remote box (default
// <remote_dir>/.env, mode 0600) over the persistent tunnel, so a launch_cmd /
// bootstrap_cmd can `source` them. Values come from the process environment, with the
// local .env filling in anything not already set. The file body is fed over stdin —
// never the argv — so secret values never appear in the remote process list.
func (d *driver) envSync() error {
	dest := d.cfg.RemoteEnvFile
	if dest == "" {
		return fmt.Errorf("remote_env_file not set and remote_dir empty — nowhere to write")
	}

	loadDotenv() // local .env fills in vars not already in the environment

	keys := d.cfg.SecretKeys
	if len(keys) == 0 {
		// No explicit list: sync every key defined in the local .env.
		for _, kv := range dotenvPairs() {
			keys = append(keys, kv[0])
		}
	}
	if len(keys) == 0 {
		return fmt.Errorf("nothing to sync: set secret_keys (or PING_SECRET_KEYS), or add a local .env")
	}

	var body strings.Builder
	var synced, missing []string
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		if v, ok := os.LookupEnv(k); ok {
			fmt.Fprintf(&body, "%s=%s\n", k, v)
			synced = append(synced, k)
		} else {
			missing = append(missing, k)
		}
	}
	if len(synced) == 0 {
		return fmt.Errorf("none of the requested keys are set locally: %s", strings.Join(missing, ", "))
	}

	// umask 077 -> the created file is mode 0600; write via `cat` fed from stdin.
	remoteCmd := "umask 077; f=" + shellQuote(dest) + `; mkdir -p "$(dirname "$f")" && cat > "$f" && chmod 600 "$f"`

	fmt.Printf("[claude-ping] env-sync %d var(s) -> %s:%s (mode 600)\n", len(synced), d.hostspec, dest)
	fmt.Printf("[claude-ping] keys: %s\n", strings.Join(synced, ", "))
	if len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "[claude-ping] skipped (not set locally): %s\n", strings.Join(missing, ", "))
	}
	content := body.String()
	return retry("env-sync", func() error { return d.runWithInput(remoteCmd, content) })
}

// portForward is a resolved local->remote TCP forward.
type portForward struct {
	local  string // local port
	remote string // remote port (on the remote box's localhost)
}

func (f portForward) spec() string {
	// -L localPort:localhost:remotePort — forward local:localPort to the remote's
	// own loopback:remotePort, so a service bound to 127.0.0.1 remotely is reachable.
	return f.local + ":localhost:" + f.remote
}

// parsePortSpec parses "PORT" (same port both ends) or "LOCAL:REMOTE".
func parsePortSpec(s string) (portForward, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return portForward{}, fmt.Errorf("empty port spec")
	}
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 1:
		p := strings.TrimSpace(parts[0])
		if !isPort(p) {
			return portForward{}, fmt.Errorf("invalid port %q", s)
		}
		return portForward{local: p, remote: p}, nil
	case 2:
		l, r := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if !isPort(l) || !isPort(r) {
			return portForward{}, fmt.Errorf("invalid port spec %q (want LOCAL:REMOTE)", s)
		}
		return portForward{local: l, remote: r}, nil
	default:
		return portForward{}, fmt.Errorf("invalid port spec %q (want PORT or LOCAL:REMOTE)", s)
	}
}

func isPort(s string) bool {
	if s == "" {
		return false
	}
	n, err := strconv.Atoi(s)
	return err == nil && n > 0 && n <= 65535
}

// resolvePorts turns the given specs (or the configured proxy_ports when empty)
// into forwards.
func (d *driver) resolvePorts(specs []string) ([]portForward, error) {
	if len(specs) == 0 {
		specs = d.cfg.ProxyPorts
	}
	if len(specs) == 0 {
		return nil, fmt.Errorf("no ports: pass them as args or set proxy_ports / PING_PROXY_PORTS")
	}
	var fwds []portForward
	for _, s := range specs {
		f, err := parsePortSpec(s)
		if err != nil {
			return nil, err
		}
		fwds = append(fwds, f)
	}
	return fwds, nil
}

// proxy adds one or more local->remote port forwards to the persistent master.
// Uses `ssh -O forward`, which registers the forward on the existing master and
// returns immediately (no blocking session), so it fits the one-shot poll model.
func (d *driver) proxy(specs []string) error {
	fwds, err := d.resolvePorts(specs)
	if err != nil {
		return err
	}
	// -O forward needs a live master; open one if it isn't up yet.
	if err := d.control("check"); err != nil {
		if err := d.up(); err != nil {
			return err
		}
	}
	for _, f := range fwds {
		if err := d.forwardControl("forward", f); err != nil {
			return fmt.Errorf("could not forward %s: %w", f.spec(), err)
		}
		fmt.Printf("[claude-ping] proxy localhost:%s -> %s:localhost:%s\n", f.local, d.hostspec, f.remote)
	}
	return nil
}

// proxyStop cancels previously-added port forwards on the master.
func (d *driver) proxyStop(specs []string) error {
	fwds, err := d.resolvePorts(specs)
	if err != nil {
		return err
	}
	for _, f := range fwds {
		if err := d.forwardControl("cancel", f); err != nil {
			fmt.Fprintf(os.Stderr, "[claude-ping] could not cancel %s: %v\n", f.spec(), err)
			continue
		}
		fmt.Printf("[claude-ping] proxy stopped localhost:%s\n", f.local)
	}
	return nil
}

// forwardControl runs `ssh -O <forward|cancel> -L <spec>` against the master.
func (d *driver) forwardControl(op string, f portForward) error {
	args := append([]string{}, d.sshOpts...)
	args = append(args, "-O", op, "-L", f.spec(), d.hostspec)
	cmd := exec.Command("ssh", args...)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// runWithInput runs the remote command with stdin fed from `input` (used to pipe
// secrets in without ever placing them on the argv, where remote `ps` could see them).
func (d *driver) runWithInput(remoteCmd, input string) error {
	cmd := exec.Command("ssh", d.sshArgs(remoteCmd)...)
	cmd.Stdin = strings.NewReader(input)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// shellQuote single-quotes s for safe interpolation into a remote /bin/sh command.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

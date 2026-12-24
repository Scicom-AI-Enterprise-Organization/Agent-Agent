package ping

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// These tests execute the generated remote shell LOCALLY (`sh -c script` with the
// wrapper on stdin is exactly what ssh does with it), so the quoting, the exit-code
// bookkeeping and the tmux detach path are checked for real rather than by eyeball.

func testPaths(t *testing.T, sess string) sessionPaths {
	t.Helper()
	dir := t.TempDir()
	return sessionPaths{
		sess:       sess,
		dir:        dir,
		wrapper:    dir + "/" + sess + ".sh",
		wrapperTmp: dir + "/" + sess + ".sh.new",
		pid:        dir + "/" + sess + ".pid",
		done:       dir + "/" + sess + ".done",
		exitTmp:    dir + "/" + sess + ".exit",
		log:        dir + "/" + sess + ".log",
	}
}

// runSh runs a generated script through /bin/sh with input on stdin, like ssh would.
func runSh(t *testing.T, script, stdin string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// waitForFile polls for a path, like `watch` polls the remote.
func waitForFile(t *testing.T, path string, d time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(string(b))
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never appeared within %s", path, d)
	return ""
}

func TestWrapperRecordsExitCodeAndTeesLog(t *testing.T) {
	p := testPaths(t, "wrap")
	// A command with quotes and a non-zero exit — nothing about it is escaped by us.
	w := wrapperScript("echo \"hello 'world'\"; exit 7", "", p)
	if err := os.WriteFile(p.wrapper, []byte(w), 0o755); err != nil {
		t.Fatal(err)
	}
	// The wrapper must succeed even though the job inside it failed.
	if out, err := runSh(t, "sh "+shellQuote(p.wrapper), ""); err != nil {
		t.Fatalf("wrapper exec: %v\n%s", err, out)
	}
	if got := waitForFile(t, p.done, 2*time.Second); got != "7" {
		t.Errorf("done file = %q, want \"7\"", got)
	}
	log, err := os.ReadFile(p.log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "hello 'world'") {
		t.Errorf("log missing job output:\n%s", log)
	}
	if !strings.Contains(string(log), "exit 7") {
		t.Errorf("log missing exit banner:\n%s", log)
	}
}

func TestStartScriptDetachesAndGuardsDoubleStart(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed locally")
	}
	sess := fmt.Sprintf("cping-test-%d", os.Getpid())
	p := testPaths(t, sess)
	t.Cleanup(func() { _ = exec.Command("tmux", "kill-session", "-t", sess).Run() })

	// installTmux=false: tmux is present, and a test must never touch apt-get.
	starter := startScript(p, false, false)
	wrapper := wrapperScript("echo working; sleep 3; exit 0", "", p)

	out, err := runSh(t, starter, wrapper)
	if err != nil {
		t.Fatalf("start failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "tmux session "+sess+" started") {
		t.Fatalf("expected tmux start message, got:\n%s", out)
	}

	// The starter returned while the job is still running — that is the whole point.
	if _, err := os.Stat(p.done); err == nil {
		t.Fatal("done file exists immediately: the job did not detach, it ran inline")
	}

	// A second start must refuse rather than run the job twice — and must leave the
	// live job's wrapper alone. /bin/sh reads a script incrementally, so staging the
	// new body over the old file would corrupt the job that is currently running it.
	out2, err2 := runSh(t, starter, wrapperScript("echo hijacked", "", p))
	var ee *exec.ExitError
	if !errors.As(err2, &ee) || ee.ExitCode() != exitAlreadyRunning {
		t.Fatalf("second start: want exit %d, got err=%v out=%s", exitAlreadyRunning, err2, out2)
	}
	if onDisk := mustRead(t, p.wrapper); onDisk != wrapper {
		t.Errorf("refused start rewrote the live wrapper:\n%s", onDisk)
	}
	if _, err := os.Stat(p.wrapperTmp); err == nil {
		t.Error("refused start left its staged wrapper behind")
	}

	// A watch probe must see it alive, then done with the recorded exit code.
	probe := buildProbe(probeSpec{session: sess, pidFile: p.pid, exitFile: p.done, logPath: p.log})
	alive, _ := runSh(t, probe, "")
	if strings.Contains(alive, doneMarker) {
		t.Errorf("probe reported done while the session is alive:\n%s", alive)
	}

	if got := waitForFile(t, p.done, 20*time.Second); got != "0" {
		t.Errorf("done file = %q, want \"0\"", got)
	}
	// tmux needs a moment to reap the session after the pane's command exits.
	var final string
	for i := 0; i < 40; i++ {
		final, _ = runSh(t, probe, "")
		if strings.Contains(final, doneMarker) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !strings.Contains(final, doneMarker) {
		t.Fatalf("probe never reported done:\n%s", final)
	}
	if !strings.Contains(final, exitMarker+"0") {
		t.Errorf("probe missing exit marker:\n%s", final)
	}
	if got := exitSuffix(final); got != " (exit 0 — ok)" {
		t.Errorf("exitSuffix = %q", got)
	}
}

func TestRecordedExitCodeBeatsALivePid(t *testing.T) {
	p := testPaths(t, "reuse")
	// A finished job whose pid has been recycled by something else: the .done file
	// must win, or a watch would hang forever on an unrelated process.
	if err := os.WriteFile(p.pid, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o644); err != nil {
		t.Fatal(err)
	}
	probe := buildProbe(probeSpec{session: "no-such-session", pidFile: p.pid, exitFile: p.done})

	out, _ := runSh(t, probe, "")
	if strings.Contains(out, doneMarker) {
		t.Errorf("live pid, no exit code recorded — should not be done:\n%s", out)
	}

	if err := os.WriteFile(p.done, []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ = runSh(t, probe, "")
	if !strings.Contains(out, doneMarker) {
		t.Errorf("exit code recorded but not reported done:\n%s", out)
	}
}

func TestRestartReplacesRunningSession(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed locally")
	}
	sess := fmt.Sprintf("cping-restart-%d", os.Getpid())
	p := testPaths(t, sess)
	t.Cleanup(func() { _ = exec.Command("tmux", "kill-session", "-t", sess).Run() })

	wrapper := wrapperScript("echo first; sleep 300", "", p)
	if out, err := runSh(t, startScript(p, false, false), wrapper); err != nil {
		t.Fatalf("first start: %v\n%s", err, out)
	}
	firstPid := waitForFile(t, p.pid, 5*time.Second)

	out, err := runSh(t, startScript(p, true, false), wrapperScript("echo second; exit 0", "", p))
	if err != nil {
		t.Fatalf("restart: %v\n%s", err, out)
	}
	if !strings.Contains(out, "killed tmux session "+sess) {
		t.Errorf("restart did not report killing the old session:\n%s", out)
	}
	if got := waitForFile(t, p.done, 20*time.Second); got != "0" {
		t.Errorf("done file = %q, want \"0\" from the replacement job", got)
	}
	if newPid := strings.TrimSpace(mustRead(t, p.pid)); newPid == firstPid {
		t.Errorf("pid unchanged (%s) — the old job was reused, not replaced", newPid)
	}
	if log := mustRead(t, p.log); !strings.Contains(log, "second") {
		t.Errorf("replacement job's output missing from log:\n%s", log)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestNoTmuxFallbackStillDetaches exercises the path a box takes when tmux is absent and
// cannot be installed: the job must still detach, still record its exit code, and still
// be seen as running by a probe.
func TestNoTmuxFallbackStillDetaches(t *testing.T) {
	p := testPaths(t, "notmux")
	// A PATH without tmux (it lives in /opt/homebrew/bin or /usr/local/bin).
	run := func(script, stdin string) (string, error) {
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + os.Getenv("HOME")}
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	starter := startScript(p, false, false)
	out, err := run(starter, wrapperScript("echo detached; sleep 2; exit 5", "", p))
	if err != nil {
		t.Fatalf("nohup start: %v\n%s", err, out)
	}
	if !strings.Contains(out, "nohup (no tmux)") {
		t.Fatalf("expected the nohup path, got:\n%s", out)
	}
	pid := waitForFile(t, p.pid, 5*time.Second)

	// Still running, and the probe agrees — the pidfile is the only signal here.
	probe := buildProbe(probeSpec{session: p.sess, pidFile: p.pid, exitFile: p.done, logPath: p.log})
	alive, _ := run(probe, "")
	if strings.Contains(alive, doneMarker) {
		t.Errorf("probe says done while the nohup job is alive (pid %s):\n%s", pid, alive)
	}
	// And a second start refuses.
	if _, err := run(starter, "x"); err == nil {
		t.Error("second start on the nohup path did not refuse")
	}

	if got := waitForFile(t, p.done, 20*time.Second); got != "5" {
		t.Errorf("done file = %q, want \"5\"", got)
	}
	final, _ := run(probe, "")
	if !strings.Contains(final, doneMarker) || !strings.Contains(final, exitMarker+"5") {
		t.Errorf("probe did not report done+exit 5:\n%s", final)
	}
}

func TestEnsureTmuxScriptIsNoopWhenPresent(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed locally")
	}
	// With tmux present the snippet must not print or install anything — it is
	// inlined into every `run`, so a chatty no-op would be noise (or worse, an
	// apt-get on a box that already has tmux).
	out, err := runSh(t, ensureTmuxScript(), "")
	if err != nil {
		t.Fatalf("ensureTmuxScript: %v\n%s", err, out)
	}
	if strings.TrimSpace(out) != "" {
		t.Errorf("expected no output, got:\n%s", out)
	}
}

// TestGeneratedScriptsParse syntax-checks every script we send to the remote, under each
// shell available here. `sh -n` is the only way to catch a quoting slip in the branches
// that this machine never executes (the no-tmux fallback, the package-manager arms).
func TestGeneratedScriptsParse(t *testing.T) {
	p := testPaths(t, "parse-check")
	scripts := map[string]string{
		"start":            startScript(p, false, true),
		"start-restart":    startScript(p, true, true),
		"start-noinstall":  startScript(p, false, false),
		"wrapper":          wrapperScript("echo 'a b'; python -c \"print(1)\" && exit 0", "/work/repo", p),
		"wrapper-multi":    wrapperScript("set -e\ncd /tmp\nfor i in 1 2; do echo $i; done", "", p),
		"kill":             killScript(p),
		"status":           statusScript(p, 5),
		"sessions":         sessionsScript,
		"ensure-tmux":      ensureTmuxScript() + ensureTmuxVerbScriptTail,
		"probe-session":    buildProbe(probeSpec{session: p.sess, pidFile: p.pid, exitFile: p.done, logPath: p.log}),
		"probe-all":        buildProbe(probeSpec{doneFile: "/w/j.done", logContains: "ALL DONE", noProc: "train.py --flag", session: p.sess, pidFile: p.pid, exitFile: p.done, logPath: p.log}),
		"probe-weird-path": buildProbe(probeSpec{doneFile: "/w/it's here/j.done", logPath: "/w/it's here/t.log"}),
	}
	shells := []string{"sh"}
	for _, alt := range []string{"bash", "dash", "zsh"} {
		if _, err := exec.LookPath(alt); err == nil {
			shells = append(shells, alt)
		}
	}
	for _, sh := range shells {
		for name, script := range scripts {
			out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput()
			if err != nil {
				t.Errorf("%s -n rejected %s: %v\n%s\n--- script ---\n%s", sh, name, err, out, script)
			}
		}
	}
}

func TestExcludeUnder(t *testing.T) {
	cases := []struct{ root, path, want string }{
		{"/work/repo", "/work/repo/.cping", "/.cping"},
		{"/work/repo/", "/work/repo/.cping", "/.cping"},
		{"/work/repo", "/work/repo/out/status.json", "/out/status.json"},
		{"/work/repo", "/tmp/claude-ping", ""}, // outside the transfer root
		{"/work/repo", "/work/repo", ""},       // the root itself
		{"", "/work/repo/.cping", ""},          // no remote_dir configured
		{"/work/repo", "", ""},                 // nothing to protect
		{"/work/repo", "/work/repo2/x", ""},    // prefix but not a child
	}
	for _, c := range cases {
		if got := excludeUnder(c.root, c.path); got != c.want {
			t.Errorf("excludeUnder(%q, %q) = %q, want %q", c.root, c.path, got, c.want)
		}
	}
}

func TestBuildProbeConditionsCombine(t *testing.T) {
	dir := t.TempDir()
	sentinel := dir + "/job.done"
	log := dir + "/train.log"
	if err := os.WriteFile(log, []byte("still going\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	probe := buildProbe(probeSpec{doneFile: sentinel, logContains: "ALL_DONE", logPath: log})

	out, _ := runSh(t, probe, "")
	if strings.Contains(out, doneMarker) {
		t.Errorf("done with neither condition met:\n%s", out)
	}
	if got := lastNonMarkerLine(out); got != "still going" {
		t.Errorf("progress line = %q, want \"still going\"", got)
	}

	if err := os.WriteFile(sentinel, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ = runSh(t, probe, "")
	if strings.Contains(out, doneMarker) {
		t.Errorf("done-file alone satisfied a two-condition watch:\n%s", out)
	}

	if err := os.WriteFile(log, []byte("still going\nALL_DONE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ = runSh(t, probe, "")
	if !strings.Contains(out, doneMarker) {
		t.Errorf("both conditions met but not done:\n%s", out)
	}
}

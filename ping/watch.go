package ping

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// doneMarker is echoed by the remote probe only when every watch condition holds.
// It's deliberately unlikely to appear in normal log output.
const doneMarker = "__CPING_DONE__"

// exitMarker prefixes the exit code recorded by a `run` session's wrapper, so a watch
// that outlived a disconnect can still report how the job actually ended.
const exitMarker = "__CPING_EXIT__"

// reset tears down the SSH master. After the laptop suspends, the socket can survive
// while the connection behind it is dead; dropping it makes the next command open a
// fresh master (ControlMaster=auto) instead of failing against a wedged one.
func (d *driver) reset() {
	_ = d.control("exit")
}

// runCapture runs a remote command over the master tunnel and returns its combined
// stdout+stderr. Unlike runStreamed it captures output instead of wiring it to the
// terminal, so the poll loop can test for a marker.
func (d *driver) runCapture(remoteCmd string) (string, error) {
	cmd := exec.Command("ssh", d.sshArgs(remoteCmd)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

// watch polls the remote box until a completion condition is met, then returns
// (exit 0). It NEVER holds a streaming session — each poll is a single one-shot
// probe, and the tunnel is idle between polls — so it stays within the agent rules
// while still blocking until "done". Intended to be run in the BACKGROUND by an
// agent: when it exits, the harness re-invokes the agent with the result, i.e.
// claude-ping "pings you" when the job finishes.
//
// Conditions (may be combined; ALL must hold to be done):
//
//	--done-file PATH    a remote file exists (e.g. a job's .done sentinel)
//	--log-contains STR  a fixed substring appears in --log
//	--no-proc PATTERN   no remote process matches `pgrep -f PATTERN` (job exited)
//	--session NAME      a `claude-ping run` session has ended (reports its exit code)
//
// Because every condition is read from remote state, a watch is idempotent: if the
// laptop sleeps, dies, or the terminal goes away, re-running the same watch picks the
// answer straight back up — including for a job that finished while you were gone.
func (d *driver) watch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: claude-ping watch [flags]  (run in the background; exits 0 when done)")
		fmt.Fprintln(os.Stderr, "  Poll the remote until a completion condition holds, then exit.")
		fs.PrintDefaults()
	}
	doneFile := fs.String("done-file", "", "remote path whose existence means done")
	logContains := fs.String("log-contains", "", "fixed substring in --log that means done")
	noProc := fs.String("no-proc", "", "pgrep -f pattern; done when no match remains (job exited)")
	session := fs.String("session", "", "`NAME` of a `claude-ping run` session; done when it ends (\"-\" = configured tmux_session)")
	logPath := fs.String("log", d.cfg.TrainLog, "log file for --log-contains and the per-poll progress line")
	interval := fs.Duration("interval", 60*time.Second, "poll interval (e.g. 30s, 2m)")
	timeout := fs.Duration("timeout", 0, "give up after this long (0 = wait forever)")
	tailN := fs.Int("tail", 20, "log lines to print when done")
	label := fs.String("label", "job", "name shown in progress/done output")
	quiet := fs.Bool("quiet", false, "suppress the per-poll progress line")
	if stop, err := parseVerbFlags(fs, args); stop {
		return err
	}
	if *doneFile == "" && *logContains == "" && *noProc == "" && *session == "" {
		fs.Usage()
		return fmt.Errorf("watch needs at least one condition (--done-file / --log-contains / --no-proc / --session)")
	}

	spec := probeSpec{doneFile: *doneFile, logContains: *logContains, noProc: *noProc}
	if *session != "" {
		name := *session
		if name == "-" { // "-" means "the configured tmux_session"
			name = ""
		}
		p := d.paths(name, *logPath)
		spec.session, spec.pidFile, spec.exitFile = p.sess, p.pid, p.done
		if *logPath == "" { // follow the session's own log when train_log is unset
			*logPath = p.log
		}
		if *label == "job" {
			*label = p.sess
		}
	}
	spec.logPath = *logPath
	if *logContains != "" && *logPath == "" {
		return fmt.Errorf("--log-contains needs --log (or a configured train_log)")
	}

	// Make sure the master is up so probes are cheap and reconnect is handled.
	if err := d.control("check"); err != nil {
		if err := d.up(); err != nil {
			return err
		}
	}

	probe := buildProbe(spec)
	start := time.Now()
	fmt.Printf("[watch] %s — polling every %s%s\n", *label, *interval,
		timeoutSuffix(*timeout))

	for {
		out, err := d.runCapture(probe)
		elapsed := time.Since(start).Round(time.Second)
		if err != nil {
			// A dropped tunnel / transient ssh error is not fatal for a long
			// watch — warn and keep polling. Drop the master first: after a
			// suspend it can be wedged rather than merely closed, and a stale
			// socket would fail every remaining probe.
			fmt.Fprintf(os.Stderr, "[watch] %s +%s: probe error (%v) — reconnecting\n",
				*label, elapsed, err)
			if dropped(err) {
				d.reset()
			}
		} else if strings.Contains(out, doneMarker) {
			fmt.Printf("[watch] ✅ %s DONE after %s%s\n", *label, elapsed, exitSuffix(out))
			if *logPath != "" {
				fmt.Printf("---- last %d lines of %s ----\n", *tailN, *logPath)
				if tail, _ := d.runCapture(fmt.Sprintf("tail -n %d %s 2>/dev/null",
					*tailN, shellQuote(*logPath))); tail != "" {
					fmt.Print(tail)
					if !strings.HasSuffix(tail, "\n") {
						fmt.Println()
					}
				}
			}
			return nil
		} else if !*quiet {
			last := lastNonMarkerLine(out)
			if last != "" {
				fmt.Printf("[watch] %s +%s | %s\n", *label, elapsed, last)
			} else {
				fmt.Printf("[watch] %s +%s | still running\n", *label, elapsed)
			}
		}

		sleep := *interval
		if *timeout > 0 {
			rem := *timeout - time.Since(start)
			if rem <= 0 {
				return fmt.Errorf("watch: %s not done after %s (timeout)", *label, *timeout)
			}
			if rem < sleep { // land the final poll right at the deadline
				sleep = rem
			}
		}
		// A timer that fires much later than requested means the host was
		// suspended (lid closed, battery saver). The remote job kept going;
		// only our tunnel is suspect, so reopen it before the next probe.
		before := time.Now()
		time.Sleep(sleep)
		if drift := time.Since(before) - sleep; drift > 30*time.Second {
			fmt.Printf("[watch] resumed after a %s gap (host suspended?) — reopening the tunnel\n",
				(sleep + drift).Round(time.Second))
			d.reset()
		}
	}
}

// probeSpec is the set of conditions one watch is testing.
type probeSpec struct {
	doneFile    string // done when this path exists
	logContains string // done when this substring appears in logPath
	noProc      string // done when no process matches this pgrep -f pattern
	session     string // done when this `run` session is gone…
	pidFile     string // …checking the fallback pidfile too
	exitFile    string // …and reporting the exit code recorded here
	logPath     string
}

// buildProbe assembles a single remote sh command that echoes doneMarker iff every
// requested condition holds, followed by the log's last line (for a progress
// readout). Values are single-quoted so paths/patterns with spaces are safe.
func buildProbe(s probeSpec) string {
	doneFile, logContains, noProc, logPath := s.doneFile, s.logContains, s.noProc, s.logPath
	var b strings.Builder
	b.WriteString("ok=1; ")
	if doneFile != "" {
		fmt.Fprintf(&b, "[ -e %s ] || ok=0; ", shellQuote(doneFile))
	}
	if logContains != "" {
		fmt.Fprintf(&b, "grep -qaF -- %s %s 2>/dev/null || ok=0; ",
			shellQuote(logContains), shellQuote(logPath))
	}
	if s.session != "" {
		fmt.Fprintf(&b, "if %s; then ok=0; fi; ",
			aliveClause(sessionPaths{sess: s.session, pid: s.pidFile, done: s.exitFile}))
	}
	if noProc != "" {
		// `pgrep -f` matches against full command lines — including THIS probe's
		// own shell, whose argv contains the pattern (the classic self-match
		// footgun). Exclude our own pid ($$) so the probe doesn't see itself as
		// the still-running job; if any OTHER match remains, the job is alive.
		fmt.Fprintf(&b, `if pgrep -f -- %s 2>/dev/null | grep -vxF "$$" | grep -q .; then ok=0; fi; `,
			shellQuote(noProc))
	}
	fmt.Fprintf(&b, `[ "$ok" = 1 ] && echo %s; `, doneMarker)
	if s.exitFile != "" {
		// The wrapper records the job's exit code, so the outcome is still
		// readable hours later — e.g. on the first poll after the lid opens.
		fmt.Fprintf(&b, `[ -f %s ] && echo "%s$(cat %s)"; `,
			shellQuote(s.exitFile), exitMarker, shellQuote(s.exitFile))
	}
	if logPath != "" {
		fmt.Fprintf(&b, "tail -n 1 %s 2>/dev/null; ", shellQuote(logPath))
	}
	b.WriteString("true")
	return b.String()
}

// exitSuffix renders the recorded exit code from a probe's output, if any.
func exitSuffix(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if _, code, ok := strings.Cut(strings.TrimSpace(line), exitMarker); ok {
			code = strings.TrimSpace(code)
			if code == "0" {
				return " (exit 0 — ok)"
			}
			return " (exit " + code + " — FAILED)"
		}
	}
	return ""
}

// lastNonMarkerLine returns the last non-empty line of out that isn't one of our markers.
func lastNonMarkerLine(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		s := strings.TrimSpace(lines[i])
		if s != "" && !strings.Contains(s, doneMarker) && !strings.Contains(s, exitMarker) {
			return s
		}
	}
	return ""
}

func timeoutSuffix(t time.Duration) string {
	if t <= 0 {
		return ""
	}
	return fmt.Sprintf(", timeout %s", t)
}

// Package ping is claude-ping: keep a Claude agent (or any script) reliably connected to a remote
// instance over ONE persistent SSH connection, reused by every command.
//
// Why: agents driving a remote box over SSH are flaky when they (a) hold streaming
// sessions like `tail -f` that never return, and (b) open a fresh connection per
// call with no keepalive/retry. claude-ping fixes both: it keeps a single SSH master
// socket alive in the background (ControlMaster + ControlPersist=yes) so every later
// command rides the same tunnel with no re-handshake, auto-reconnects if it drops,
// and every verb returns immediately (no streaming).
//
// GOLDEN RULE for agents: never hold a streaming session (no `follow`). Poll with
// one-shot verbs; a disconnect just means "run the last command again". For metrics,
// prefer the SSH-free reader (`claude-ping monitor`) over shelling into the box.
package ping

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

const usage = `usage: claude-ping <command> [args]

Remote SSH driver (config: env PING_* > ./claude-ping.json > defaults):
  up                 open the persistent master connection (once)
  check              is the master connection alive?
  down               close the master connection (every session using this box shares it)
  exec <cmd...>      run a command on the remote (its exit code; retried only if
                     the connection fails)
  logs [N]           last N lines of the log file (one-shot; default 120)
  status             cat the heartbeat status.json (GPU/ckpt/log)
  gpu                one-shot nvidia-smi summary
  sync               rsync local_dir -> remote_dir (same tunnel); DELETES remote files
                     that are not in local_dir
  env-sync           push secret env vars (secret_keys / local .env) -> remote_env_file (600)
  proxy [ports...]   forward local->remote ports over the master (PORT or LOCAL:REMOTE)
  proxy-stop [ports] cancel forwards added by 'proxy' (defaults to configured ports)
  launch             run the configured launch_cmd in the background
  bootstrap          run the configured bootstrap_cmd
  watch [flags]      poll until a job is done, then exit 0 (run in background;
                     --done-file / --log-contains / --no-proc / --session, --interval)
  shell              interactive shell (humans)
  follow [N]         tail -f (humans only — blocks; NOT for agents)

Detached remote sessions (survive laptop sleep / shutdown / battery death):
  run [flags] [cmd]  start cmd (or session_cmd) in a detached tmux session on the
                     remote — installs tmux if missing (--session, --restart, --log)
  session [flags]    one-shot: is it alive? exit code if finished? last log lines
  sessions           list every tmux session on the remote
  stop [flags]       kill the session and the job in it (--session N)
  attach [flags]     attach to the tmux session (humans only — blocks)
  ensure-tmux        install tmux on the remote if it isn't there

Remote-side heartbeat (env-driven; see 'heartbeat' section):
  heartbeat          write status.json every N seconds until the job is gone

SSH-free monitoring:
  monitor [flags]    WandB metrics + HF artifact freshness (no SSH)

  version            print version and exit
  help               show this message`

// Version is what `claude-ping version` prints.
var Version = "0.4.0"

// Main runs one claude-ping command. args starts with the verb.
func Main(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(1)
	}
	cmd, args := args[0], args[1:]

	// Subcommands that don't need the SSH config resolved.
	switch cmd {
	case "help", "-h", "--help":
		fmt.Println(usage)
		return
	case "version", "--version", "-v":
		fmt.Printf("claude-ping %s\n", Version)
		return
	case "heartbeat":
		if err := runHeartbeat(); err != nil {
			fatal(err)
		}
		return
	case "monitor":
		if err := runMonitor(LoadConfig().Monitor, args); err != nil {
			os.Exit(1) // flag package already printed the error
		}
		return
	}

	cfg := LoadConfig()
	d, err := newDriver(cfg)
	if err != nil {
		fatal(err)
	}

	switch cmd {
	case "up":
		err = d.up()
	case "check":
		err = d.check()
	case "down":
		err = d.down()
	case "exec":
		err = d.exec(joinArgs(args))
	case "logs":
		err = d.logs(intArg(args, 120))
	case "status":
		err = d.status()
	case "gpu":
		err = d.gpu()
	case "sync":
		err = d.sync()
	case "env-sync":
		err = d.envSync()
	case "proxy":
		err = d.proxy(args)
	case "proxy-stop":
		err = d.proxyStop(args)
	case "launch":
		err = d.launch()
	case "bootstrap":
		err = d.bootstrap()
	case "watch":
		err = d.watch(args)
	case "run":
		err = d.run(args)
	case "session":
		err = d.session(args)
	case "sessions":
		err = d.sessions()
	case "stop":
		err = d.stop(args)
	case "attach":
		err = d.attach(args)
	case "ensure-tmux":
		err = d.ensureTmux()
	case "shell":
		err = d.shell()
	case "follow":
		err = d.follow(intArg(args, 80))
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s\n", cmd, usage)
		os.Exit(1)
	}
	if err != nil {
		var ee *exec.ExitError
		if cmd == "exec" && errors.As(err, &ee) && ee.ExitCode() > 0 {
			os.Exit(ee.ExitCode()) // the remote command's own answer, as plain ssh gives it
		}
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "[claude-ping] %v\n", err)
	os.Exit(1)
}

// joinArgs collapses the exec command args into a single string, matching the bash
// `"$*"` behavior (ssh runs it through the remote shell).
func joinArgs(args []string) string {
	out := ""
	for i, a := range args {
		if i > 0 {
			out += " "
		}
		out += a
	}
	return out
}

// intArg parses the first argument as an int, returning def if absent or invalid.
func intArg(args []string, def int) int {
	if len(args) > 0 {
		if n, err := strconv.Atoi(args[0]); err == nil {
			return n
		}
	}
	return def
}

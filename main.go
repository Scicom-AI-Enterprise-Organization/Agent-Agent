// agent-agent: an always-on supervisor for Claude Code sessions.
//
// It keeps sessions working until their goal is done (Stop hook + idle watchdog),
// relays messages between sessions, and keeps all state in Postgres.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Scicom-AI-Enterprise-Organization/Agent-Agent/ping"
)

const version = "0.2.0"

const usage = `agent-agent — keeps Claude Code sessions working until their goal is done,
relays messages between them, and reopens them after a restart. State lives in Postgres.

Daemon / plumbing:
  agent-agent serve                    run the daemon (launchd runs this for you)
  agent-agent hook                     Claude Code hook entrypoint (reads JSON on stdin)
  agent-agent mcp                      MCP stdio server used inside each Claude session
  agent-agent install [--vscode|--terminal] [--workspace x.code-workspace]
                      [--dsn DSN] [--judge claude|none] [--caffeinate] [--no-menubar]
  agent-agent uninstall

Everyday:
  agent-agent open                     open the dashboard in your browser
  agent-agent ls [-a]                  sessions, status, goals, unread messages
  agent-agent goal <session> <text> [--check <command>]
                                       give a session a goal (it is kept working until done;
                                       with --check, done means the command exits 0)
  agent-agent goal <session> --done|--cancel
  agent-agent goal <session|all> --suggest   read the session history and propose its goal
  agent-agent goal <session|all> --auto      same, and set it where work is left
  agent-agent send <session|all> <text>  send a message to session(s) as "user"
  agent-agent model <session|all> <model|default>  which model checks goals and writes wake-ups
  agent-agent wake <session> [text]    type text into a session's terminal now
  agent-agent resume <session>         reopen an exited session
  agent-agent rename <session> <name>  rename a session, and its terminal tab
  agent-agent rename --terminals <session|all>  name terminal tabs after their sessions
  agent-agent new claude|codex [folder] [--model <model>] [--effort <level>] [--name <name>] [--yolo] [-- <first message>]
                                         open a new session where Settings says terminals open
  agent-agent restart <session> [--model <model>] [--effort <level>]  restart it on another model or effort, same conversation
  agent-agent compact <session> [what to keep]  type /compact into it (when it stops, if it is working)
  agent-agent board                    shared facts and claimed resources
  agent-agent rules                    what every agent follows: rules add <text> | change <number> <text> | rm <number> | check [session]
  agent-agent quota [claude|codex]     how much of Claude's and Codex's limits is used
  agent-agent points [answer <n,n> fixed|wrong|later <text>]  what the other kind found in your work
  agent-agent resources                who uses which GPU, node or service, and who waits
  agent-agent resources release <resource> [session]
  agent-agent resources limit <resource> "<number> <unit>" [note] | unlimit <resource>
                                       a cap all sessions share, e.g. "25 MB/s" or "20 requests/s"
  agent-agent board set <key> <value> | rm <key> | release <resource>
  agent-agent tasks                    the task board: to do, in progress, blocked, done
  agent-agent tasks add <title> | mv <id> <column> | done <id> | give <id> <session> | rm <id>
  agent-agent codex                    the Codex accounts and how much of each is used
  agent-agent codex add [--device-auth]  log in to another Codex account, to switch to later
  agent-agent codex switch <number|email> [--force] | rm <number|email>
  agent-agent digest                   what happened in the last 24 hours
  agent-agent backup                   copy the database to a file now
  agent-agent backup restore <file>    put a backup back
  agent-agent notify                   send a test message to Telegram
  agent-agent phone [off]              open the dashboard to your phone: prints the address and a pairing code
  agent-agent log [session] [-n N]     recent events
  claude-ping <command>                work on a remote box over one lasting SSH connection
                                       (same as agent-agent ping; see claude-ping help)
  agent-agent status                   is the daemon up?

<session> is a session name (see ls), an id prefix, or "all" for send.
In a session you can also type "goal: <text>" to set its goal, "goal: off" to drop it.
`

func main() {
	if filepath.Base(os.Args[0]) == "claude-ping" { // the same binary, linked under its other name
		ping.Main(os.Args[1:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "ping" {
		ping.Main(os.Args[2:])
		return
	}
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cfg := loadConfig()
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "serve":
		err = runServe(cfg)
	case "hook":
		runHook(cfg, args) // never fails: hooks must not break the agent
		return
	case "mcp":
		err = runMCP(cfg)
	case "install":
		err = runInstall(cfg, args)
	case "uninstall":
		err = runUninstall(cfg)
	case "open":
		err = openDashboard(cfg)
	case "codex":
		err = runCodexAccounts(cfg, args)
	case "phone":
		err = runPhone(cfg, args)
	case "live": // used by restore launchers: exit 0 if the session is already running
		if len(args) < 1 {
			os.Exit(2)
		}
		if sessionRunning(args[0]) {
			return
		}
		if _, e := callOp(cfg, "live", map[string]string{"session": args[0]}); e != nil {
			os.Exit(1)
		}
		return
	case "ls", "goal", "send", "model", "wake", "resume", "log", "status", "board", "tasks", "resources", "quota", "points", "rules", "rename", "restart", "new", "compact", "digest", "backup", "notify":
		err = runCLI(cfg, cmd, args)
	case "version", "--version", "-v":
		fmt.Println("agent-agent", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-agent:", err)
		os.Exit(1)
	}
}

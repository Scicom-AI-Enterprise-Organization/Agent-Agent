# Agent-Agent

One supervisor for every Claude Code session on your Mac. It is a single Go binary that runs in the background and does three things:

1. **Keeps a session working until its goal is done.** When a session with a goal stops early ("want me to continue?"), it is sent straight back to work with the reason and the next step.
2. **Passes messages between sessions.** Any session can message another by name, or all of them. You can too.
3. **Brings sessions back.** After a restart, every session that was open is reopened in the same folder and permission mode. A session that died on a network error is resumed once the API answers again.

Everything it knows (sessions, goals, messages, history) is in **Postgres**, so the supervisor can be restarted at any time and carries on. launchd keeps it running.

This repo replaces two earlier tools: the Python/tmux babysitter that used to live here, and [continue-claude-code](https://github.com/huseinzol05/continue-claude-code) (`csr`), whose restart-restore, network-resume, VS Code extension and menu bar app are now part of this one.

## Install

Needs macOS, [Homebrew](https://brew.sh), and a Postgres it can reach. `install.sh` installs Go, Claude Code and a local `postgresql@16` if they are missing.

```bash
git clone https://github.com/Scicom-AI-Enterprise-Organization/Agent-Agent ~/Documents/Agent-Agent
cd ~/Documents/Agent-Agent

# reopen sessions in VS Code integrated terminals (workspace optional)
./install.sh --vscode --workspace ~/Documents/husein.code-workspace

# or: reopen sessions in Terminal.app windows
./install.sh --terminal

# your own Postgres instead of the local one
./install.sh --vscode --dsn 'postgres://user:pass@host:5432/agent_agent'
```

`install.sh` is safe to re-run. It builds the binary and runs `agent-agent install`, which:

1. copies the binary to `~/.agent-agent/bin/agent-agent` (and links it into `~/.local/bin`)
2. creates the database and tables if they are not there
3. adds its hooks to `~/.claude/settings.json` (backup: `settings.json.bak-agent-agent`)
4. registers the `agent-agent` MCP server for every project (`claude mcp add --scope user`)
5. loads the supervisor as a launchd agent, `com.scicom.agent-agent` (starts at login, restarted if it dies)
6. with `--vscode`: installs the **Agent-Agent** VS Code extension
7. builds the menu bar app into `~/Applications/Agent-Agent.app` and starts it at login

If continue-claude-code is installed, the installer takes over from it: its tracked sessions and settings are imported, its hooks, launchd agents, menu bar app and extension are removed. Its folder `~/.claude/session-restore` is left alone.

Sessions that were already running keep the hooks they started with. They are listed, but only sessions started after the install are supervised fully. Restart a session to bring it in.

**Terminal target only:** approve Terminal automation once, or the macOS prompt blocks the first restore:

```bash
osascript -e 'tell application "Terminal" to do script "echo ok"'
```

## Use it

### Give a session a goal

In any Claude Code session, type a prompt that starts with `goal:`

```
goal: all tests in tests/api pass and the PR is open
```

From then on, each time that session stops, a small model (through your own `claude` login) reads the goal and the session's last message and decides:

| Verdict | What happens |
| --- | --- |
| **continue** | The stop is blocked. The session gets the reason and the next step, and keeps working. |
| **done** | The goal is closed. You get a notification. |
| **waiting on a job** | Training, CI or a deploy is running. The session is left idle, then woken after 10 minutes to check. |
| **needs you** | It needs a decision, a credential or approval. The goal pauses and resumes when you reply in that session. |

It gives up (the goal is marked **stalled** and you are notified) after 25 nudges, after 3 stops in a row with no tool use, or after 12 wake-ups with no prompt from you. A prompt you type yourself resets the counts.

`goal: off` drops the goal, `goal: done` closes it, `goal: ?` shows it. A session can also set its own goal when you ask it to ("set a goal to…").

### Goals from a session's history

For sessions that are already under way you do not have to write the goals. The supervisor reads each session's transcript (what you typed, the latest compaction summary, the agent's last message) and proposes a goal with one of four states: **work left**, **finished**, **waiting on you**, **no clear goal**.

- **Dashboard:** **Set all goals** on the Sessions page lists a proposal for every session without a goal. The ones with work left are ticked. Edit, tick or untick, then set them in one click. The same proposal is available for a single session under **Suggest from its history** in the goal dialog.
- **Menu bar:** **Set all goals…** opens that dialog.
- **Command line:**

```bash
agent-agent goal all --suggest        # propose, set nothing
agent-agent goal all --auto           # propose, and set the ones with work left
agent-agent goal <session> --auto
```

Setting a goal on an idle session wakes it, so it starts working right away. Reading the history uses one `sonnet` call per session (`AA_INFER_MODEL`).

### Sessions talking to each other

Each session gets a name: its folder name, with `-2`, `-3` added when two sessions share a folder. Ask one session to tell another something and it uses the MCP tools:

| Tool | What it does |
| --- | --- |
| `sessions` | who else is running, their status and goal |
| `send` | message one session by name, or `all` |
| `inbox`, `whoami`, `rename` | read messages, see own name and goal, take a better name |
| `goal_set`, `goal_progress`, `goal_done`, `goal_blocked` | manage its own goal |

A working session reads a message after its next tool call. One that is about to stop reads it before stopping. An idle one is woken up: the supervisor types a short prompt into its terminal.

### Dashboard

```bash
agent-agent open        # http://127.0.0.1:7717/
```

or **Open dashboard** in the menu bar. Sessions, goals, messages, the activity log and settings, in light and dark. The pages are the ones in [`redesign/`](redesign): opened from disk they show mock data, served by the supervisor they show live data.

### Menu bar

The icon shows `working/live` (orange while any session works, yellow when one needs you). Click it for **Open dashboard**, every session with its status and goal, and per session: send a message, set or change the goal, mark it done, nudge it, reopen it, copy the resume command. **Settings** has the restore target, the workspace and the on/off switches.

### Command line

```bash
agent-agent ls                        # sessions, status, goals, unread
agent-agent goal <session> <text>     # set a goal   (--done, --cancel)
agent-agent send <session|all> <text> # message a session as yourself
agent-agent wake <session> [text]     # type into its terminal now
agent-agent resume <session>          # reopen an exited session
agent-agent log [session] [-n N]      # recent events
agent-agent status                    # is the supervisor up?
```

`<session>` is a name from `ls` or the start of a session ID.

## How it works

```
 Claude Code session ──hooks──▶ agent-agent hook ──HTTP──▶ ┌────────────────────┐
        ▲      │                                           │  agent-agent serve │──▶ Postgres
        │      └──MCP tools──▶ agent-agent mcp ───HTTP───▶ │  (launchd)         │
        │                                                  └─────────┬──────────┘
        └────── types into the terminal (VS Code extension, ─────────┘
                Terminal.app, iTerm, tmux)                    dashboard · menu bar · CLI
```

- **Hooks** (`SessionStart`, `UserPromptSubmit`, `PostToolUse`, `Notification`, `Stop`, `StopFailure`, `SessionEnd`) report every session to the supervisor. The `Stop` hook is where a goal is enforced: its answer can block the stop. `PostToolUse` and `UserPromptSubmit` are where messages are injected. If the supervisor is down, the hooks do nothing and Claude carries on.
- **The watchdog** runs every 15 seconds. It reopens sessions from before a reboot, marks dead ones, finds `claude` processes the hooks never reported, resumes sessions stuck on a network error, and wakes idle sessions that have unread messages or an unfinished goal.
- **Typing into a session** is only done when it is idle at its prompt. In VS Code this goes through the extension (job files in `~/.agent-agent/send` and `~/.agent-agent/pending`); Terminal.app and iTerm are driven with AppleScript, tmux with `send-keys`.
- **Postgres** holds four tables: `sessions`, `goals`, `messages`, `events`.

### After a restart

Sessions recorded during a previous boot are reopened once the network is up: `claude --resume <id> [--permission-mode <mode>]` in the original folder, with a prompt to continue if the session was mid-turn. Sessions you closed yourself (`/exit`, Ctrl+D, `/clear`) are never reopened. A session is never opened twice. Goals and unread messages are still there, because they never lived in the session.

## Settings

Stored in `~/.agent-agent/env`, editable from the dashboard, the menu bar or by hand. Changes apply within 15 seconds, no restart.

| Key | Default | Meaning |
| --- | --- | --- |
| `AA_DSN` | local socket, db `agent_agent` | Postgres connection string |
| `AA_ADDR` | `127.0.0.1:7717` | where the supervisor listens (restart needed) |
| `AA_JUDGE` | `claude` | `none` = no model check; a session is pushed until it calls `goal_done` |
| `AA_JUDGE_MODEL` | `haiku` | model alias for the check |
| `AA_INFER_MODEL` | `sonnet` | model alias for proposing a goal from a session's history |
| `AA_MAX_NUDGES` | `25` | nudges per goal before it is stalled |
| `AA_MAX_WAKES` | `12` | wake-ups in a row with no prompt from you |
| `AA_IDLE_WAKE` | `15m` | idle this long with a goal, then woken |
| `AA_RECHECK` | `10m` | how long a "waiting on a job" session is left alone |
| `AA_RESTORE` | `1` | reopen sessions after a restart |
| `AA_TARGET` | `terminal` | `vscode` or `terminal` |
| `AA_VSCODE_WORKSPACE` | | workspace to open before restoring |
| `AA_AUTO_RESUME` | `1` | resume sessions that stopped on a network error |
| `AA_RESUME_TEXT` | `update` | what is typed to resume them |

## Limits

- macOS only.
- It never answers a permission prompt. A session waiting on one is shown as **needs permission**.
- The supervisor listens on `127.0.0.1` only and rejects requests from other origins. It can type into your terminals, so keep it there.
- The goal check costs one small model call per stop of a session that has a goal.
- With FileVault on you still have to log in after a reboot. Restore runs at login.
- Restored sessions open as separate terminals or windows. Old tabs, splits and positions are not kept.

## Uninstall

```bash
./uninstall.sh
```

Removes the launchd agents, the hooks, the MCP server, the VS Code extension and the menu bar app. Keeps `~/.agent-agent` and the database.

## Development

```bash
make build    # ./agent-agent
make test     # go vet + go test
AA_ADDR=127.0.0.1:7799 AA_DSN='postgres:///agent_agent_dev?host=/tmp' ./agent-agent serve
```

| File | What is in it |
| --- | --- |
| `server.go` | hook handling: registering sessions, goal enforcement on `Stop`, message injection |
| `judge.go` | the done / continue / waiting / needs-you check |
| `infer.go` | proposing a goal from a session's transcript |
| `watchdog.go` | the 15-second sweep and waking idle sessions |
| `restore.go` | reboot restore, process scan, network-error resume |
| `ops.go`, `client.go` | the operations behind the MCP tools, CLI, dashboard and menu bar |
| `api.go` | dashboard API and the embedded pages |
| `store.go` | Postgres schema and queries |
| `install.go` | installer, launchd, extension packaging, menu bar build |
| `redesign/` | the dashboard: mockups from disk, the real thing when served |
| `vscode-extension/`, `menubar/` | embedded into the binary and installed by it |

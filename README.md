# Agent-Agent

**One supervisor for all your Claude Code and Codex sessions.** Give each session a goal, and it keeps working until the goal is done. Sessions message each other, share GPUs without clashing, come back after a restart, and ask you only when they have to.

![The Sessions page: every session as a circle, boxed by folder](docs/images/swarm.png)

<sub>All pictures show invented data.</sub>

## How it works

```mermaid
flowchart LR
  subgraph sessions["Your sessions"]
    CC["Claude Code"]
    CX["Codex"]
  end
  subgraph you["You"]
    D["Dashboard"]
    P["Phone / Telegram"]
    M["Menu bar / CLI"]
  end
  S(["agent-agent<br/>one Go binary"])
  DB[("Postgres")]
  CC <-->|"hooks + MCP tools"| S
  CX <-->|"hooks + MCP tools"| S
  S <--> D
  S <--> P
  S <--> M
  S <--> DB
```

Everything it knows is in Postgres, so it can restart at any time, and several machines can share one database.

## Install

Needs macOS or Linux. On macOS the installer gets Go, Claude Code and Postgres through [Homebrew](https://brew.sh) if they are missing.

```bash
git clone https://github.com/Scicom-AI-Enterprise-Organization/Agent-Agent
cd Agent-Agent
./install.sh --vscode      # or --terminal, or --dsn 'postgres://…' for your own database
agent-agent open           # http://127.0.0.1:7717/
```

New sessions join by themselves. Restart the ones already open. [What the installer changes](docs/reference.md#installation) · remove it with `./uninstall.sh`

## Goals: a session does not stop early

Type this in any session. The `check` is optional; with it, "done" is an exit code and not an opinion.

```
goal: all API tests pass and the PR is open | check: make test
```

```mermaid
flowchart TD
  A["Session stops"] --> B{"Is the goal done?"}
  B -->|"not yet"| C["Sent back to work<br/>with the next step"]
  C --> A
  B -->|"waiting on a job"| D["Left alone, then woken<br/>when the job should be done"]
  D --> A
  B -->|"needs a decision"| E["You are asked"]
  E -->|"your answer"| A
  B -->|"yes"| F(["Goal closed, you are told"])
```

It gives up and tells you when a session goes in circles. `goal: pause`, `goal: resume` and `goal: off` do what they say. **Set all goals** on the dashboard proposes goals from what you already typed.

## Sessions work together

```mermaid
sequenceDiagram
  participant A as checkout-speed
  participant S as agent-agent
  participant B as storefront-scenarios
  A->>S: claim gpu-lab1:2
  S-->>A: yours for 60 minutes
  B->>S: claim gpu-lab1:2, wait in line
  S-->>A: someone is waiting for it
  A->>S: send to storefront-scenarios: "staging is on :8091"
  S->>B: delivered at its next step, or by waking it
  A->>S: release gpu-lab1:2
  S->>B: it is yours now
```

- **Messages** by name or number (`#17`). A note to everyone wakes nobody.
- **Claims** on GPUs, nodes, ports or rate-limited services, with a line to wait in.
- **Limits** on a link's speed or a service's requests, with how much each session uses and what is left.
- **Rules** you write once and every session follows, or only Claude or only Codex: *commit and push when the work is done, no need to ask*. The dashboard shows who follows them, and a session that stops to ask what a rule already answers is sent back to work.
- **A board** of tasks and shared facts.
- **Same folder:** sessions are warned when they change the same file.
- **Claude and Codex check each other:** put both in one folder, and see how much each improved the other's work and how often it was right.
- **Remote boxes:** every session is told to use `claude-ping`, which comes with it: one SSH connection that stays open, and jobs that outlive your laptop. [How](docs/claude-ping.md)

## Accounts: switch before one runs out

You are told when the Claude or Codex account in use is running low and which other one has the most left, on the dashboard, the menu bar and Telegram, with a **Switch** button. It never switches by itself.

- **Claude:** install [claude-swap](https://github.com/realiti4/claude-swap) (`cswap`) and add your accounts there. They show up in the top bar.
- **Codex:** built in. `agent-agent codex add` logs in to another account, `agent-agent codex switch <email>` changes to it. Open Codex terminals carry on.

[How it decides](docs/reference.md#claude-accounts)

## The dashboard

| | |
| --- | --- |
| ![Timeline](docs/images/timeline.png) **Timeline**: who is busy, who stopped, who needs you | ![Columns](docs/images/columns.png) **Columns**: sessions side by side by what they need |
| ![Goals](docs/images/goals.png) **Goals**: what each session did, every nudge and wake-up | ![Messages](docs/images/messages.png) **Messages**: who writes to whom |
| ![Board](docs/images/board.png) **Board**: tasks and goals as a kanban | ![Resources](docs/images/resources.png) **Resources**: who holds which GPU, and until when |
| ![Rules](docs/images/rules.png) **Rules**: one square per agent, who follows what | ![Claude and Codex](docs/images/pairs.png) **Claude and Codex**: what each found in the other's work |
| ![Metrics](docs/images/metrics.png) **Metrics**: when the agents work, what got in their way, and how fast the usage limits fill | ![Activity](docs/images/activity.png) **Activity**: every event, over time and one by one |

Also: a daily digest, and a phone layout (`agent-agent phone`). To try the pages without installing anything, clone the repo and open `redesign/index.html`.

## Away from the desk

- **Telegram:** you are told when a session needs you. Write to any session from the chat, and its answer comes back. [Set it up](docs/reference.md#telegram)
- **After a restart:** open sessions are reopened. Ones stopped by a network error or a usage limit carry on when they can.
- **More machines:** install it on a GPU box with the same database, and its sessions show up next to yours. [How](docs/reference.md#more-than-one-machine)

## Command line

```bash
agent-agent ls                          # sessions, status, goals
agent-agent goal <session> "<text>"     # set a goal
agent-agent send <session|all> "<text>" # write to a session
agent-agent resources                   # who uses what
claude-ping exec "<command>"            # run something on a remote box
```

[All commands](docs/reference.md#command-line) · [Settings](docs/reference.md#settings) · [Codex](docs/reference.md#codex)

## Good to know

- It never answers a permission prompt for you.
- The dashboard can type into your terminals, so it listens on this computer only unless you turn on phone access, which needs pairing.
- A check command runs with your permissions. Only set ones you would run yourself.
- Checking a goal costs one small model call each time the session stops. [All limits](docs/reference.md#limits)

## Development

```bash
make build && make test
```

[Tests and a map of the code](docs/reference.md#development)

## License

[MIT](LICENSE)

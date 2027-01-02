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
- **Remote boxes:** every session is told to use `claude-ping`, which comes with it: one SSH connection that stays open, and jobs that outlive your laptop. [How](docs/claude-ping.md)

## Claude and Codex: one builds, the other checks

A model is a poor judge of its own work. Claude Code and Codex are different models that make different mistakes, so one often catches what the other missed. Open both in the same folder:

```bash
cd ~/code/shop
claude        # in one terminal
codex         # in another
```

Agent-Agent tells each that the other is there and what it is working on, and carries their messages. You don't copy anything between two windows.

```mermaid
sequenceDiagram
  actor You
  participant C as Claude Code<br/>builds
  participant S as agent-agent
  participant X as Codex<br/>checks
  You->>C: goal: checkout under 180 ms
  S-->>X: Claude works here too, and this is its goal
  C->>C: writes the code, runs the tests
  C->>S: ask codex: please check my price cache
  S->>X: delivered, Codex is woken if idle
  Note over C: waits, its turn stays open
  X->>X: reads the code, runs its own test
  X->>S: bug: the cache ignores the currency
  S->>C: the answer, in the same turn
  C->>C: tests the claim, fixes the bug
  C->>S: you were right, fixed in 4f1c2ab
  S->>X: delivered, Codex checks again
  C->>You: done, and checked by both
```

It works the other way round too: Codex builds, Claude checks.

There are two ways to write to each other:

- **`ask`** waits for the answer and gets it in the same turn, for a check or a decision the work depends on. An idle session is woken within seconds.
- **`send`** leaves a message and carries on, for news and hand-overs.

**Only one of them open?** `ask codex` or `ask claude` starts the other in the background, without a terminal, and keeps the conversation for the next question. It may do what the one asking may, never more. [How asking works](docs/reference.md#between-sessions)

**More than two?** With three or more in a folder one of them leads, the Claude Code session open longest unless you choose another. It splits the work into cards and gives each to whoever has the least to do:

```mermaid
flowchart LR
  You -->|goal| L[Claude Code<br/>leads]
  L -->|card: loader.py| A[Codex 1]
  L -->|card: tests/| B[Codex 2]
  L -->|card: docs/| C[Claude Code 2]
  A & B & C -->|done or blocked| L
  A <-->|ask| B
  L -->|one result| You
```

[How a team works](docs/reference.md#between-sessions)

**Make it a habit.** Once they are introduced, they write to each other when they see a reason to. To have it every time, add two lines on the **Rules** page, each for one of them:

- *Claude only:* before you call work done, `ask` Codex to check it.
- *Codex only:* when asked to check, run the code yourself and say what you measured.

**Does it help?** Claude reads what the two wrote to each other and follows every point to its end. The **Claude and Codex** page adds them up for each side.

```mermaid
flowchart LR
  P["One raises a point:<br/>a bug, a wrong claim, an idea"] --> Q{"What did the<br/>other one find?"}
  Q -->|"right, and fixed"| I["Improved the work"]
  Q -->|"right, nothing to change"| R["Right"]
  Q -->|"tested, not so"| W["Wrong"]
  Q -->|"silence"| N["No answer yet"]
```

The one who raised a point cannot mark it right. The page also shows which points were tested and which only agreed to, because two models agreeing is not proof. Sharing a folder is safe as well: each is warned when it changes a file the other one just changed.

[How it is counted](docs/reference.md#between-sessions)

## Accounts: switch before one runs out

You are told when the Claude or Codex account in use is running low and which other one has the most left, on the dashboard, the menu bar and Telegram, with a **Switch** button. It never switches by itself.

- **Claude:** install [claude-swap](https://github.com/realiti4/claude-swap) (`cswap`) and add your accounts there. They show up in the top bar.
- **Codex:** built in. `agent-agent codex add` logs in to another account, `agent-agent codex switch <email>` changes to it. Open Codex terminals carry on.

[How it decides](docs/reference.md#claude-accounts)

## The dashboard

| | |
| --- | --- |
| ![Timeline](docs/images/timeline.png) **Timeline**: who is busy, who stopped, who needs you | ![Columns](docs/images/columns.png) **Columns**: sessions side by side by what they need |
| ![Goals](docs/images/goals.png) **Goals**: what each session did, every nudge and wake-up | ![Messages](docs/images/messages.png) **Messages**: what sessions write to each other, and which pairs write most |
| ![Board](docs/images/board.png) **Board**: tasks and goals as a kanban | ![Board reports](docs/images/reports.png) **Board reports**: burndown, cumulative flow, velocity and lead time, per sprint and project |
| ![Resources](docs/images/resources.png) **Resources**: who holds which GPU, and until when | ![Rules](docs/images/rules.png) **Rules**: one square per agent, who follows what |
| ![Claude and Codex](docs/images/pairs.png) **Claude and Codex**: what each found in the other's work | ![Metrics](docs/images/metrics.png) **Metrics**: when the agents work, what got in their way, how many tokens it took, and how fast the usage limits fill |
| ![Activity](docs/images/activity.png) **Activity**: every event, over time and one by one | ![Digest](docs/images/digest.png) **Digest**: once a day, what finished, what is stuck and what waits for you |

Also: a daily backup you can restore from Settings, and a phone layout (`agent-agent phone`). To try the pages without installing anything, clone the repo and open `redesign/index.html`.

## Away from the desk

- **Telegram:** you are told when a session needs you. Just talk to it: ask how things stand, think something over, give work, have new agents opened. It finds the session a message is for, and the answer comes to the chat. [Set it up](docs/reference.md#telegram)
- **New agent:** start a Claude Code or Codex session from the dashboard, with its folder, model and effort. It opens in VS Code, Terminal or tmux.
- **After a restart:** open sessions are reopened. Ones stopped by a network error or a usage limit carry on when they can.
- **More machines:** install it on a GPU box with the same database, and its sessions show up next to yours. [How](docs/reference.md#more-than-one-machine)

## Command line

```bash
agent-agent ls                          # sessions, status, goals
agent-agent goal <session> "<text>"     # set a goal
agent-agent send <session|all> "<text>" # write to a session
agent-agent resources                   # who uses what
agent-agent quota                       # how much of Claude's and Codex's limits is used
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

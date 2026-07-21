# Agent-Agent

A web control panel + auto-babysitter for a fleet of **Claude Code** sessions running in **tmux**.

> ⚠️ This server can launch shells and type into your agents. It binds to `127.0.0.1` only — keep it there.

## What it does

- **Discovers** every Claude Code session via `claude agents --json` (interactive + background) and joins each to its tmux pane (by TTY, cwd fallback).
- **Shows** per-agent status, model, context/usage, git branch, permission mode, uptime, idle time, and a live view of the terminal.
- **Type into any agent** from the web (tmux `send-keys`), **Nudge** (`update`), or **Esc** (interrupt).
- **AI suggest / auto-babysit**: when an agent sits idle/stuck past a threshold, an AI responder (`claude -p`) reads its screen and types the right thing to move it forward — or `NOOP` and leaves it alone. Toggle per-agent.
- **Launch** a new `claude --dangerously-skip-permissions` in *any directory*.
- **Live terminal**: an SSE stream mirrors the pane (ANSI colours) into xterm.js in the browser.

## Setup (first time)

```bash
./setup.sh     # installs uv, tmux, Claude Code CLI (if missing) + a local .venv
```
Idempotent — skips anything already installed. Verifies `claude` auth at the end.

## Run

```bash
./run.sh       # uses local .venv if present, else the GPUPlatform venv
# open http://127.0.0.1:8899
```
Edits to `babysitter.py` hot-reload (uvicorn `--reload`); edits to `static/index.html` just need a browser refresh.

## Why tmux (and not a clean API)?

Verified against the CLI: there is **no** official way for an external process to inject input into a *running interactive* Claude Code session (no daemon API/socket/HTTP). The supported reads are `claude agents --json` (state), the transcript JSONL under `~/.claude/projects/`, and `tmux capture-pane`; the only write path for an interactive session is `tmux send-keys`. Background agents launched here also live in tmux, so one code path covers both.

For a **fully interactive** embedded terminal (mouse + raw keys) instead of the read-only mirror, install `ttyd` (`brew install ttyd`) and attach it to a session:

```bash
ttyd -p 7681 tmux attach -t <session>   # then embed http://127.0.0.1:7681 in an iframe
```

## Config (env vars)

| var | default | meaning |
|---|---|---|
| `BABYSIT_PORT` | `8899` | web port |
| `BABYSIT_IDLE` | `90` | seconds idle before an agent counts as "stuck" |
| `BABYSIT_MODEL` | `sonnet` | model the AI responder uses |
| `BABYSIT_POLL` | `4` | seconds between fleet polls |
| `BABYSIT_CAPTURE` | `120` | lines of scrollback captured per pane |

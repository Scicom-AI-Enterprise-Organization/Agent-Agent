#!/bin/bash
# Removes the launchd agents, hooks, MCP server, VS Code extension and menu bar app.
# Keeps ~/.agent-agent and the Postgres database.
BIN="$HOME/.agent-agent/bin/agent-agent"
[ -x "$BIN" ] || BIN="$(dirname "$0")/agent-agent"
exec "$BIN" uninstall

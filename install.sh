#!/bin/bash
# Builds agent-agent and installs it: hooks, MCP tools, the launchd supervisor, the menu bar
# app and (with --vscode) the VS Code extension. Safe to re-run.
#   ./install.sh --vscode [--workspace x.code-workspace]   reopen sessions in VS Code terminals
#   ./install.sh --terminal                                reopen sessions in Terminal.app windows
#   ./install.sh --dsn 'postgres://user:pass@host:5432/agent_agent'
set -e
cd "$(dirname "$0")"
export PATH="$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"

if ! command -v brew >/dev/null; then
  echo "Homebrew is required: https://brew.sh"; exit 1
fi
command -v go >/dev/null || { echo "installing Go..."; brew install go; }
if ! command -v claude >/dev/null; then
  echo "installing Claude Code..."
  curl -fsSL https://claude.ai/install.sh | bash
fi
# A local Postgres, unless you pass your own with --dsn
case " $* " in
  *" --dsn "*) ;;
  *)
    if ! ls /tmp/.s.PGSQL.* >/dev/null 2>&1 && [ -z "${AA_DSN:-}" ] && ! grep -q '^AA_DSN=' "$HOME/.agent-agent/env" 2>/dev/null; then
      echo "no local Postgres found: installing postgresql@16..."
      brew install postgresql@16 && brew services start postgresql@16
      for _ in $(seq 1 20); do ls /tmp/.s.PGSQL.* >/dev/null 2>&1 && break; sleep 1; done
    fi;;
esac
if ! command -v swiftc >/dev/null; then
  echo "Xcode Command Line Tools not found: starting their installer (needed for the menu bar app)."
  echo "Re-run ./install.sh after it finishes to add the menu bar app."
  xcode-select --install 2>/dev/null || true
fi

go build -trimpath -ldflags "-s -w" -o agent-agent .
exec ./agent-agent install "$@"

#!/usr/bin/env bash
# setup.sh — install Agent-Agent prerequisites (uv, tmux, Claude Code CLI) and a
# local Python venv for the server. Idempotent: re-run any time.
set -uo pipefail
say(){ printf '\n\033[1m==> %s\033[0m\n' "$*"; }
have(){ command -v "$1" >/dev/null 2>&1; }

pm_install(){ # install a package with whatever package manager exists (for tmux)
  local pkg="$1"
  if   have brew;    then brew install "$pkg"
  elif have apt-get; then sudo apt-get update -y && sudo apt-get install -y "$pkg"
  elif have dnf;     then sudo dnf install -y "$pkg"
  elif have pacman;  then sudo pacman -Sy --noconfirm "$pkg"
  else echo "No supported package manager — install '$pkg' manually."; return 1; fi
}

# ---- uv (Astral) ----
if have uv; then say "uv present: $(uv --version)"
else say "Installing uv"; curl -LsSf https://astral.sh/uv/install.sh | sh; export PATH="$HOME/.local/bin:$PATH"; fi

# ---- tmux ----
if have tmux; then say "tmux present: $(tmux -V)"
else say "Installing tmux"; pm_install tmux || true; fi

# ---- Claude Code CLI ----
if have claude; then say "claude present: $(claude --version 2>/dev/null || echo installed)"
else
  say "Installing Claude Code CLI"
  if curl -fsSL https://claude.ai/install.sh | bash; then :
  elif have npm; then npm install -g @anthropic-ai/claude-code
  else echo "Auto-install failed. See https://docs.claude.com/claude-code — native installer or 'npm i -g @anthropic-ai/claude-code'."; fi
  export PATH="$HOME/.local/bin:$PATH"
fi

# ---- local venv for the app ----
cd "$(dirname "$0")"
if [ ! -x ./.venv/bin/python ]; then
  say "Creating local .venv (fastapi + uvicorn + pydantic)"
  uv venv .venv
  uv pip install --python ./.venv/bin/python fastapi "uvicorn[standard]" pydantic
else say ".venv already present"; fi

# ---- verify ----
say "Installed versions"
have uv    && uv --version
have tmux  && tmux -V
have claude && (claude --version 2>/dev/null || echo "claude installed")

say "Claude auth check (non-interactive)"
if have claude; then
  if claude -p "reply OK" --model haiku --output-format json 2>/dev/null | grep -q '"result"'; then
    echo "  ✓ claude authenticated"
  else
    echo "  ! not authenticated yet — run 'claude' once to log in."
  fi
fi

say "Done →  ./run.sh   then open http://127.0.0.1:8899"

#!/usr/bin/env bash
# Launch Agent-Agent. Prefers a local .venv (created by setup.sh); falls back to
# the GPUPlatform venv which already has fastapi + uvicorn.
cd "$(dirname "$0")"
PY=./.venv/bin/python
[ -x "$PY" ] || PY=/Users/husein.z/Documents/GPUPlatform/.venv/bin/python
exec "$PY" babysitter.py "$@"

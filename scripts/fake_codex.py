#!/usr/bin/env python3
"""Stand-in for the `codex` CLI in the integration test: records how it was called (queue, mcp)."""
import json, os, sys
log = os.environ.get("AA_CODEX_LOG")
if log:
    with open(log, "a") as f:
        f.write(json.dumps(sys.argv[1:]) + "\n")

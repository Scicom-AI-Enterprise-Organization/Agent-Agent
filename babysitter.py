#!/usr/bin/env python3
"""
Agent-Agent — a web control panel + auto-babysitter for a fleet of Claude Code
sessions running in tmux.

What it does
------------
* Discovers every Claude Code session via `claude agents --json` (interactive +
  background) and joins it to its tmux pane (by TTY, cwd fallback).
* Shows per-agent status, model, context/usage, git branch, uptime, and a live
  view of the terminal screen.
* Lets you TYPE into any agent from the web (tmux send-keys), NUDGE it, or ask
  the built-in AI responder what to reply.
* AUTO-BABYSIT: when an agent has been idle/stuck past a threshold, an AI
  responder (`claude -p`) reads its screen and types the right thing to move it
  forward (or NOOP and leaves it alone).
* LAUNCH a new `claude --dangerously-skip-permissions` in any directory.

Transport reality (verified): you cannot inject input into a *running
interactive* Claude Code session through any official API — so we drive them via
tmux send-keys and read them via `claude agents --json` + the transcript JSONL +
tmux capture-pane. Background agents launched here also live in tmux, so one code
path covers both.

Run:  /Users/husein.z/Documents/GPUPlatform/.venv/bin/python babysitter.py
Open: http://127.0.0.1:8899
"""
from __future__ import annotations

import asyncio
import glob
import json
import os
import re
import shlex
import subprocess
import time
from pathlib import Path

from fastapi import FastAPI, HTTPException
from fastapi.responses import FileResponse, JSONResponse, StreamingResponse
from pydantic import BaseModel
import uvicorn

# ----------------------------------------------------------------------------- config
HERE = Path(__file__).resolve().parent
HOST = os.environ.get("BABYSIT_HOST", "127.0.0.1")
PORT = int(os.environ.get("BABYSIT_PORT", "8899"))
POLL_SECS = float(os.environ.get("BABYSIT_POLL", "4"))
IDLE_THRESHOLD = int(os.environ.get("BABYSIT_IDLE", "90"))
RESPONDER_MODEL = os.environ.get("BABYSIT_MODEL", "sonnet")
DEFAULT_EFFORT = os.environ.get("BABYSIT_EFFORT", "medium")
AUTO_DEFAULT = os.environ.get("BABYSIT_AUTO_DEFAULT", "1").lower() not in ("0", "false", "no", "off")

# choices offered in the UI dropdowns (values passed straight to `claude -p`)
MODELS = ["haiku", "sonnet", "opus", "claude-fable-5"]
EFFORTS = ["low", "medium", "high", "xhigh", "max"]

# live, user-tunable global responder settings (per-agent overrides live in STATE)
SETTINGS = {"model": RESPONDER_MODEL, "effort": DEFAULT_EFFORT}
CAPTURE_LINES = int(os.environ.get("BABYSIT_CAPTURE", "120"))
PROJECTS_DIR = Path(os.environ.get("BABYSIT_PROJECTS", str(Path.home() / ".claude" / "projects")))

# screen patterns
BLOCK_RE = re.compile(r"session limit|usage limit|hit your .*limit|approaching .*limit", re.I)
RESET_RE = re.compile(r"resets [^·|\n]+", re.I)
QUEUED_RE = re.compile(r"^❯\s+\S", re.M)  # the real Claude prompt glyph only (not '>' quotes/diffs)

# rough per-model context ceilings (tokens) for the context bar
def context_ceiling(model: str, ctx: int) -> int:
    m = (model or "").lower()
    if "[1m]" in m or ctx > 200_000:
        return 1_000_000
    if "haiku" in m:
        return 200_000
    return 200_000


app = FastAPI(title="Agent-Agent")

# runtime state, keyed by sessionId
STATE: dict[str, dict] = {}          # persistent bits: auto flag, status_since, last_action, acted_hash
SNAPSHOT: dict = {"agents": [], "ts": 0, "config": {}}
_transcript_cache: dict[str, tuple[float, dict]] = {}
_responder_locks: dict[str, asyncio.Lock] = {}


# ----------------------------------------------------------------------------- shell helpers
def run(cmd: list[str], timeout: float = 20) -> tuple[int, str, str]:
    try:
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
        return p.returncode, p.stdout, p.stderr
    except subprocess.TimeoutExpired:
        return 124, "", "timeout"
    except Exception as e:  # noqa: BLE001
        return 1, "", str(e)


def tmux_panes() -> list[dict]:
    # pane_id (%N) is globally unique and unambiguous — numeric SESSION names like
    # "0"/"68" collide with window indices in `-t` targets, so we drive every tmux
    # op by pane_id, never by session name.
    fmt = "#{session_name}\t#{pane_tty}\t#{pane_current_path}\t#{pane_pid}\t#{pane_id}\t#{pane_title}"
    rc, out, _ = run(["tmux", "list-panes", "-a", "-F", fmt])
    panes = []
    if rc != 0:
        return panes
    for line in out.splitlines():
        parts = line.split("\t")
        if len(parts) < 6:
            continue
        panes.append({
            "target": parts[0],                  # session name — display + kill only
            "tty": Path(parts[1]).name,          # /dev/ttys004 -> ttys004
            "cwd": parts[2],
            "pane_pid": parts[3],
            "pane_id": parts[4],                 # %N — used for all capture/send ops
            "title": parts[5],
        })
    return panes


def agents_json() -> list[dict]:
    rc, out, _ = run(["claude", "agents", "--json"], timeout=25)
    if rc != 0:
        return []
    try:
        data = json.loads(out)
    except Exception:  # noqa: BLE001
        return []
    return [a for a in data if a.get("kind") in ("interactive", "background")]


def pids_to_tty(pids: list[str]) -> dict[str, str]:
    pids = [str(p) for p in pids if p not in (None, "")]
    if not pids:
        return {}
    rc, out, _ = run(["ps", "-o", "pid=,tty=", "-p", ",".join(pids)])
    out_map: dict[str, str] = {}
    for line in out.splitlines():
        parts = line.split()
        if len(parts) >= 2:
            out_map[parts[0]] = Path(parts[1]).name
    return out_map


def capture(target: str, lines: int = CAPTURE_LINES) -> str:
    rc, out, _ = run(["tmux", "capture-pane", "-p", "-S", f"-{lines}", "-t", target])
    return out if rc == 0 else ""


def capture_ansi(target: str, lines: int = CAPTURE_LINES) -> str:
    # -e keeps ANSI colour escapes so xterm.js can render Claude's TUI faithfully
    rc, out, _ = run(["tmux", "capture-pane", "-p", "-e", "-S", f"-{lines}", "-t", target])
    return out if rc == 0 else ""


def send_text(target: str, text: str) -> bool:
    # -l = literal (don't interpret words like "Enter"); then a real Enter to submit
    rc1, _, _ = run(["tmux", "send-keys", "-t", target, "-l", "--", text])
    time.sleep(0.15)
    rc2, _, _ = run(["tmux", "send-keys", "-t", target, "Enter"])
    return rc1 == 0 and rc2 == 0


def send_key(target: str, key: str) -> bool:
    rc, _, _ = run(["tmux", "send-keys", "-t", target, key])
    return rc == 0


# ----------------------------------------------------------------------------- transcript parsing
def find_transcript(sid: str) -> str | None:
    hits = glob.glob(str(PROJECTS_DIR / "*" / f"{sid}.jsonl"))
    if not hits:
        return None
    return max(hits, key=lambda p: os.path.getmtime(p))


def _read_tail(path: str, max_bytes: int = 400_000) -> list[str]:
    size = os.path.getsize(path)
    with open(path, "rb") as f:
        if size > max_bytes:
            f.seek(size - max_bytes)
            f.readline()  # drop partial first line
        data = f.read()
    return data.decode("utf-8", "ignore").splitlines()


def parse_transcript(sid: str) -> dict:
    path = find_transcript(sid)
    empty = {"model": None, "context_tokens": 0, "last_output_tokens": 0,
             "permission_mode": None, "git_branch": None, "effort": None, "transcript": path}
    if not path:
        return empty
    mtime = os.path.getmtime(path)
    cached = _transcript_cache.get(path)
    if cached and cached[0] == mtime:
        return cached[1]

    lines = _read_tail(path)
    model = None
    context_tokens = 0
    last_output = 0
    permission_mode = None
    git_branch = None
    effort = None
    for ln in reversed(lines):
        if '"effort"' in ln and effort is None:
            m = re.search(r'"effort"\s*:\s*"([^"]+)"', ln)
            if m:
                effort = m.group(1)
        try:
            o = json.loads(ln)
        except Exception:  # noqa: BLE001
            continue
        t = o.get("type")
        if permission_mode is None and t in ("permission-mode", "mode"):
            permission_mode = o.get("permissionMode") or o.get("mode")
        if git_branch is None and o.get("gitBranch"):
            git_branch = o.get("gitBranch")
        if t == "assistant":
            msg = o.get("message", {})
            mdl = msg.get("model")
            usage = msg.get("usage") or {}
            if mdl and mdl != "<synthetic>" and model is None and usage:
                model = mdl
                context_tokens = (usage.get("input_tokens", 0)
                                  + usage.get("cache_read_input_tokens", 0)
                                  + usage.get("cache_creation_input_tokens", 0))
                last_output = usage.get("output_tokens", 0)
        if model and permission_mode and git_branch:
            break
    result = {"model": model, "context_tokens": context_tokens,
              "last_output_tokens": last_output, "permission_mode": permission_mode,
              "git_branch": git_branch, "effort": effort, "transcript": path}
    _transcript_cache[path] = (mtime, result)
    return result


# ----------------------------------------------------------------------------- classification
def classify(status_json: str, screen: str, changed_recently: bool, idle_secs: float) -> tuple[str, str]:
    """Return (status_class, reason). status_class in busy/idle/stuck/blocked/typing/unknown."""
    if screen and BLOCK_RE.search(screen):
        m = RESET_RE.search(screen)
        return "blocked", (m.group(0) if m else "rate limited")
    if screen and QUEUED_RE.search(screen):
        return "queued", "message queued in prompt"
    if changed_recently:
        return "busy", ""
    if (status_json or "").lower() not in ("idle", "", "waiting", "needs_input"):
        return "busy", status_json or ""
    if idle_secs >= IDLE_THRESHOLD:
        return "stuck", f"idle {int(idle_secs)}s"
    return "idle", ""


# ----------------------------------------------------------------------------- AI responder
RESPONDER_PROMPT = """You are supervising another Claude Code agent running in a terminal. It may be stuck, waiting, or done. Your job: decide the single best thing to TYPE into its input box to move it forward on its task, or decide to leave it alone.

The agent's task (from its window title): {title}

Rules:
- If it asked a question, answer it in the way that best advances the task.
- If it finished a step and is idle mid-task, tell it the next concrete step or just "continue".
- If it hit an error, tell it to diagnose and fix or retry appropriately.
- If it looks DONE (task complete), or is clearly waiting on a human decision you can't make, or is actually still working, reply with exactly: NOOP
- Never invent facts. Keep it under 200 characters. Reply with ONLY the text to type — no quotes, no preamble, no explanation.

=== AGENT TERMINAL SCREEN (most recent at bottom) ===
{screen}
=== END SCREEN ==="""


def _responder_sync(title: str, screen: str, cwd: str, model: str, effort: str) -> str:
    prompt = RESPONDER_PROMPT.format(title=title or "(unknown)", screen=screen[-6000:])
    cmd = ["claude", "-p", prompt, "--model", model or SETTINGS["model"], "--output-format", "json"]
    if effort:
        cmd += ["--effort", effort]
    workdir = cwd if cwd and os.path.isdir(cwd) else str(HERE)
    try:
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=150, cwd=workdir)
        data = json.loads(p.stdout)
        if data.get("is_error"):
            return "NOOP"
        return (data.get("result") or "").strip()
    except Exception:  # noqa: BLE001
        return "NOOP"


async def responder(title: str, screen: str, cwd: str, model: str, effort: str) -> str:
    return await asyncio.to_thread(_responder_sync, title, screen, cwd, model, effort)


def eff_model(sid: str) -> str:
    return _st(sid).get("model") or SETTINGS["model"]


def eff_effort(sid: str) -> str:
    return _st(sid).get("effort") or SETTINGS["effort"]


# ----------------------------------------------------------------------------- poller
def _st(sid: str) -> dict:
    return STATE.setdefault(sid, {"auto": AUTO_DEFAULT, "status_since": time.time(),
                                  "last_status_class": None, "last_action": None,
                                  "acted_hash": None, "last_screen_hash": None,
                                  "screen_change_ts": 0.0, "model": None, "effort": None})


async def poll_once() -> None:
    now = time.time()
    agents = agents_json()
    panes = tmux_panes()
    by_tty = {p["tty"]: p for p in panes}
    by_cwd: dict[str, list[dict]] = {}
    for p in panes:
        by_cwd.setdefault(p["cwd"], []).append(p)

    tty_map = pids_to_tty([a.get("pid") for a in agents if a.get("pid") is not None])
    used_targets: set[str] = set()
    out_agents = []

    for a in agents:
        sid = a["sessionId"]
        st = _st(sid)
        cwd = a.get("cwd", "")
        pid = str(a.get("pid") or "")

        # ---- map to a tmux pane. TTY is authoritative (unique per pane); cwd is
        # only a fallback for interactive agents AND only when unambiguous, so a
        # detached background agent never steals an interactive pane's slot.
        pane = None
        mapped_by = None
        tty = tty_map.get(pid)
        if tty and tty in by_tty:
            pane = by_tty[tty]
            mapped_by = "tty"
        if pane is None and a.get("kind") == "interactive":
            cands = [c for c in by_cwd.get(cwd, []) if c["target"] not in used_targets]
            if len(cands) == 1:
                pane = cands[0]
                mapped_by = "cwd"
        target = pane["target"] if pane else None      # session name (display/kill)
        pane_id = pane["pane_id"] if pane else None     # %N (all capture/send ops)
        if target:
            used_targets.add(target)
        title = (pane["title"] if pane else "") or a.get("name") or Path(cwd).name

        # ---- read screen + track change
        screen = capture(pane_id) if pane_id else ""
        shash = str(hash(screen))
        changed_recently = False
        if shash != st["last_screen_hash"]:
            st["last_screen_hash"] = shash
            st["screen_change_ts"] = now
        changed_recently = (now - st["screen_change_ts"]) < POLL_SECS * 1.5

        # ---- transcript enrich
        meta = parse_transcript(sid)

        # ---- status + idle timing
        raw_status = a.get("status", "")
        if changed_recently:
            effective_idle = 0.0
            st["status_since"] = now if st["last_status_class"] == "busy" else st["status_since"]
        idle_secs = now - st["status_since"]
        recent = "\n".join(screen.splitlines()[-20:])  # visible tail only — avoid stale scrollback
        status_class, reason = classify(raw_status, recent, changed_recently, idle_secs)
        if status_class != st["last_status_class"]:
            if status_class in ("busy",) or st["last_status_class"] in ("busy", None):
                st["status_since"] = now
            st["last_status_class"] = status_class
            idle_secs = 0.0

        # agents not living in a tmux pane are read-only: report their raw state,
        # never escalate to stuck/blocked/typing, and never auto-act on them.
        if target is None:
            status_class = "idle" if (raw_status or "").lower() in ("idle", "", "waiting", "needs_input") else "busy"
            reason = "not in a tmux pane — read-only"

        # ---- auto-babysit
        if status_class == "stuck" and st["auto"] and pane_id and st["acted_hash"] != shash:
            asyncio.create_task(_auto_act(sid, pane_id, title, screen, cwd, shash))

        # while the responder is composing/sending, show a distinct "typing" state
        if st.get("responding"):
            status_class, reason = "responding", "Agent-Agent is composing a reply"

        ctx = meta["context_tokens"]
        ceiling = context_ceiling(meta["model"], ctx)
        out_agents.append({
            "sid": sid,
            "name": a.get("name") or Path(cwd).name,
            "title": title,
            "cwd": cwd,
            "kind": a.get("kind"),
            "pid": pid,
            "target": target,
            "pane_id": pane_id,
            "mapped_by": mapped_by,
            "status": raw_status,
            "status_class": status_class,
            "reason": reason,
            "idle_secs": int(max(0, idle_secs)),
            "started_at": a.get("startedAt"),
            "model": meta["model"],
            "context_tokens": ctx,
            "context_ceiling": ceiling,
            "context_pct": round(100 * ctx / ceiling, 1) if ceiling else 0,
            "last_output_tokens": meta["last_output_tokens"],
            "permission_mode": meta["permission_mode"],
            "effort": meta["effort"],
            "git_branch": meta["git_branch"],
            "auto": st["auto"],
            "resp_model": st.get("model"),
            "resp_effort": st.get("effort"),
            "last_action": st["last_action"],
            "screen": "\n".join(screen.splitlines()[-40:]),
        })

    # stable ordering: stuck first, then busy, then the rest; then by name
    order = {"responding": 0, "stuck": 1, "blocked": 2, "queued": 3, "idle": 4, "busy": 5}
    out_agents.sort(key=lambda x: (order.get(x["status_class"], 9), x["name"] or ""))
    SNAPSHOT.update({
        "agents": out_agents,
        "ts": now,
        "config": {"idle_threshold": IDLE_THRESHOLD, "model": SETTINGS["model"],
                   "effort": SETTINGS["effort"], "poll": POLL_SECS,
                   "auto_default": AUTO_DEFAULT, "models": MODELS, "efforts": EFFORTS},
    })


async def _auto_act(sid: str, target: str, title: str, screen: str, cwd: str, shash: str) -> None:
    lock = _responder_locks.setdefault(sid, asyncio.Lock())
    if lock.locked():
        return
    async with lock:
        st = _st(sid)
        st["acted_hash"] = shash  # mark immediately so we don't double-fire
        st["responding"] = True   # surfaces as "agent-agent typing…" in the UI
        try:
            text = await responder(title, screen, cwd, eff_model(sid), eff_effort(sid))
            if text and text.strip().upper() != "NOOP":
                ok = send_text(target, text)
                st["last_action"] = {"ts": time.time(), "text": text, "auto": True, "ok": ok}
                st["status_since"] = time.time()
            else:
                st["last_action"] = {"ts": time.time(), "text": "(NOOP — left alone)", "auto": True, "ok": True}
        finally:
            st["responding"] = False


async def poller() -> None:
    while True:
        try:
            await poll_once()
        except Exception as e:  # noqa: BLE001
            SNAPSHOT["error"] = str(e)
        await asyncio.sleep(POLL_SECS)


@app.on_event("startup")
async def _startup() -> None:
    asyncio.create_task(poller())


# ----------------------------------------------------------------------------- API
class SendBody(BaseModel):
    text: str


class AutoBody(BaseModel):
    enabled: bool


class LaunchBody(BaseModel):
    cwd: str
    name: str | None = None
    prompt: str | None = None


class SettingsBody(BaseModel):
    model: str | None = None
    effort: str | None = None


class ResponderBody(BaseModel):
    model: str | None = None
    effort: str | None = None


def _agent_by_sid(sid: str) -> dict:
    for a in SNAPSHOT["agents"]:
        if a["sid"] == sid:
            return a
    raise HTTPException(404, "unknown session")


@app.get("/api/agents")
async def api_agents():
    return SNAPSHOT


@app.post("/api/agents/{sid}/send")
async def api_send(sid: str, body: SendBody):
    a = _agent_by_sid(sid)
    if not a["pane_id"]:
        raise HTTPException(409, "agent has no tmux pane to type into")
    ok = send_text(a["pane_id"], body.text)
    _st(sid)["last_action"] = {"ts": time.time(), "text": body.text, "auto": False, "ok": ok}
    _st(sid)["status_since"] = time.time()
    return {"ok": ok}


@app.post("/api/agents/{sid}/nudge")
async def api_nudge(sid: str):
    return await api_send(sid, SendBody(text="update"))


@app.post("/api/agents/{sid}/interrupt")
async def api_interrupt(sid: str):
    a = _agent_by_sid(sid)
    if not a["pane_id"]:
        raise HTTPException(409, "no tmux pane")
    return {"ok": send_key(a["pane_id"], "Escape")}


@app.post("/api/agents/{sid}/rename")
async def api_rename(sid: str, body: SendBody):
    """Rename the tmux session (so `tmux a -t <name>` is meaningful)."""
    a = _agent_by_sid(sid)
    if not a["pane_id"]:
        raise HTTPException(409, "agent has no tmux session to rename")
    name = re.sub(r"[^A-Za-z0-9_.-]", "-", body.text.strip()).strip("-")
    if not name:
        raise HTTPException(400, "invalid name")
    # target the session via its pane_id (unambiguous), not the numeric name
    rc, _, err = run(["tmux", "rename-session", "-t", a["pane_id"], name])
    if rc != 0:
        raise HTTPException(500, err or "rename failed")
    return {"ok": True, "name": name}


@app.post("/api/agents/{sid}/kill")
async def api_kill(sid: str):
    """Delete an agent: kill its tmux session (interactive) or its process (no pane)."""
    a = _agent_by_sid(sid)
    if a["pane_id"]:
        rc, _, err = run(["tmux", "kill-session", "-t", a["pane_id"]])
        detail = "tmux session killed" if rc == 0 else (err or "kill-session failed")
    elif a["pid"]:
        rc, _, err = run(["kill", str(a["pid"])])
        detail = "process signalled (SIGTERM)" if rc == 0 else (err or "kill failed")
    else:
        raise HTTPException(409, "no tmux pane or pid to kill")
    STATE.pop(sid, None)
    return {"ok": rc == 0, "detail": detail}


@app.post("/api/agents/{sid}/suggest")
async def api_suggest(sid: str):
    a = _agent_by_sid(sid)
    screen = capture(a["pane_id"]) if a["pane_id"] else a["screen"]
    st = _st(sid); st["responding"] = True
    try:
        text = await responder(a["title"], screen, a["cwd"], eff_model(sid), eff_effort(sid))
    finally:
        st["responding"] = False
    return {"text": text}


@app.post("/api/agents/{sid}/act")
async def api_act(sid: str):
    a = _agent_by_sid(sid)
    if not a["pane_id"]:
        raise HTTPException(409, "no tmux pane")
    screen = capture(a["pane_id"])
    st = _st(sid); st["responding"] = True
    try:
        text = await responder(a["title"], screen, a["cwd"], eff_model(sid), eff_effort(sid))
    finally:
        st["responding"] = False
    if not text or text.strip().upper() == "NOOP":
        _st(sid)["last_action"] = {"ts": time.time(), "text": "(NOOP — left alone)", "auto": False, "ok": True}
        return {"ok": True, "text": "NOOP", "sent": False}
    ok = send_text(a["target"], text)
    _st(sid)["last_action"] = {"ts": time.time(), "text": text, "auto": False, "ok": ok}
    _st(sid)["status_since"] = time.time()
    return {"ok": ok, "text": text, "sent": True}


@app.post("/api/agents/{sid}/auto")
async def api_auto(sid: str, body: AutoBody):
    _st(sid)["auto"] = body.enabled
    return {"ok": True, "auto": body.enabled}


@app.post("/api/auto_all")
async def api_auto_all(body: AutoBody):
    for a in SNAPSHOT["agents"]:
        _st(a["sid"])["auto"] = body.enabled
    return {"ok": True, "auto": body.enabled, "count": len(SNAPSHOT["agents"])}


@app.post("/api/rename_all")
async def api_rename_all():
    """De-number every numeric tmux session -> its folder name (deduped). Idempotent:
    already-named sessions are left alone."""
    rc, out, _ = run(["tmux", "list-sessions", "-F", "#{session_name}"])
    taken = set(out.split())
    renamed = []
    for a in SNAPSHOT["agents"]:
        pane, name = a.get("pane_id"), a.get("target")
        if not pane or not name or not re.fullmatch(r"\d+", name):
            continue
        base = (re.sub(r"[^A-Za-z0-9_.-]", "-", Path(a.get("cwd", "")).name).strip("-").lower() or "agent")
        new, i = base, 2
        while new in taken:
            new = f"{base}-{i}"; i += 1
        rc2, _, _ = run(["tmux", "rename-session", "-t", pane, new])
        if rc2 == 0:
            taken.discard(name); taken.add(new)
            renamed.append({"from": name, "to": new})
    return {"ok": True, "count": len(renamed), "renamed": renamed}


@app.get("/api/settings")
async def api_get_settings():
    return {**SETTINGS, "models": MODELS, "efforts": EFFORTS, "auto_default": AUTO_DEFAULT}


@app.post("/api/settings")
async def api_set_settings(body: SettingsBody):
    if body.model:
        SETTINGS["model"] = body.model
    if body.effort:
        SETTINGS["effort"] = body.effort
    return {"ok": True, **SETTINGS}


@app.post("/api/agents/{sid}/responder")
async def api_set_responder(sid: str, body: ResponderBody):
    """Per-agent responder override. '' or 'global' clears it (falls back to global)."""
    st = _st(sid)
    if body.model is not None:
        st["model"] = None if body.model in ("", "global") else body.model
    if body.effort is not None:
        st["effort"] = None if body.effort in ("", "global") else body.effort
    return {"ok": True, "model": st["model"], "effort": st["effort"]}


@app.post("/api/launch")
async def api_launch(body: LaunchBody):
    cwd = os.path.expanduser(body.cwd.strip())
    if not os.path.isdir(cwd):
        raise HTTPException(400, f"not a directory: {cwd}")
    base = re.sub(r"[^A-Za-z0-9_-]", "-", (body.name or Path(cwd).name)).strip("-") or "agent"
    # unique session name
    rc, out, _ = run(["tmux", "list-sessions", "-F", "#{session_name}"])
    existing = set(out.split())
    name = base
    i = 2
    while name in existing:
        name = f"{base}-{i}"
        i += 1
    inner = "claude --dangerously-skip-permissions"
    if body.prompt:
        inner += " " + shlex.quote(body.prompt)
    rc, _, err = run(["tmux", "new-session", "-d", "-s", name, "-c", cwd, inner])
    if rc != 0:
        raise HTTPException(500, f"tmux failed: {err}")
    return {"ok": True, "session": name, "cwd": cwd}


@app.get("/api/agents/{sid}/stream")
async def api_stream(sid: str):
    """SSE live mirror of the agent's tmux pane (ANSI-coloured, ~1.4 fps)."""
    a = _agent_by_sid(sid)
    target = a["pane_id"]
    if not target:
        raise HTTPException(409, "no tmux pane")

    async def gen():
        last = None
        idle_ticks = 0
        while True:
            frame = await asyncio.to_thread(capture_ansi, target)
            if not frame:
                idle_ticks += 1
                if idle_ticks > 5:
                    yield "event: gone\ndata: {}\n\n"
                    return
            else:
                idle_ticks = 0
            if frame != last:
                last = frame
                yield f"data: {json.dumps({'screen': frame})}\n\n"
            else:
                yield ": ping\n\n"  # keepalive
            await asyncio.sleep(0.7)

    return StreamingResponse(gen(), media_type="text/event-stream",
                             headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"})


@app.get("/")
async def index():
    return FileResponse(str(HERE / "static" / "index.html"))


if __name__ == "__main__":
    reload = os.environ.get("BABYSIT_RELOAD", "1").lower() not in ("0", "false", "no", "off")
    print(f"Agent-Agent on http://{HOST}:{PORT}  (poll {POLL_SECS}s, idle>{IDLE_THRESHOLD}s, "
          f"responder={SETTINGS['model']}/{SETTINGS['effort']}, reload={reload})")
    # reload needs the import-string form; run.sh cd's here so "babysitter:app" resolves.
    uvicorn.run("babysitter:app", host=HOST, port=PORT, reload=reload,
                reload_dirs=[str(HERE)], log_level="warning")

"""End-to-end test of the supervisor: two daemons ("laptop" and "gpubox") on one scratch database,
a scratch HOME, and a stand-in for the Telegram API. Nothing here touches your real sessions,
settings or database.

    make build && python3 scripts/integration_test.py ./agent-agent

Needs a local Postgres; set PGHOST / PGPORT if it is not on /tmp:5432."""
from datetime import datetime, timedelta, timezone
import json, os, subprocess, sys, threading, time, urllib.request, shutil

BIN = os.path.abspath(sys.argv[1])
HERE = os.path.dirname(os.path.abspath(__file__))
import tempfile
WORK = os.path.join(tempfile.gettempdir(), "agent-agent-it")
shutil.rmtree(WORK, ignore_errors=True)
os.makedirs(os.path.join(WORK, "home"))
from isolate import isolate, touched
isolate(WORK)
PGHOST, PGPORT = os.environ.get("PGHOST", "/tmp"), os.environ.get("PGPORT", "5432")
PSQL = ["psql", "-h", PGHOST, "-p", PGPORT, "-q"]
DB = "agent_agent_test"
subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], check=True, stderr=subprocess.DEVNULL)
subprocess.run(PSQL + ["-c", "CREATE DATABASE " + DB, "postgres"], check=True)

TOKEN = "123456789:" + "A" * 35
base = dict(os.environ, HOME=os.path.join(WORK, "home"), AA_CLAUDE_TMP=os.path.join(WORK, "claude-tmp"), AA_DSN="postgres:///%s?host=%s&port=%s" % (DB, PGHOST, PGPORT),
            AA_JUDGE="none", AA_MEM_LIMIT="0", AA_RESTORE="0", AA_AUTO_RESUME="0", AA_RULE_CHECK="0", AA_PAIR_READ="0", AA_TICK="2s", AA_MSG_WAKE="10h", AA_IDLE_WAKE="10h",
            AA_DIGEST_AT="", AA_BACKUP_AT="", AA_TELEGRAM_API="http://127.0.0.1:7791")
procs = []
os.makedirs(os.path.join(WORK, "sshbin"), exist_ok=True)
shutil.copy(os.path.join(HERE, "fake_ssh.py"), os.path.join(WORK, "sshbin", "ssh"))  # GPU boxes are read over ssh: never a real one here
with open(os.path.join(WORK, "sshbin", "cswap"), "w") as f:  # …nor this computer's own Claude accounts
    f.write("#!/bin/sh\necho '{\"accounts\":[]}'\n")
os.chmod(os.path.join(WORK, "sshbin", "cswap"), 0o755)
base.pop("CODEX_HOME", None)  # never the real Codex conversations
base["PATH"] = os.path.join(WORK, "sshbin") + os.pathsep + os.environ["PATH"]

def start(name, port, extra):
    env = dict(base, AA_ADDR="127.0.0.1:%d" % port, AA_MACHINE=name, **extra)
    log = open(os.path.join(WORK, name + ".log"), "w")
    procs.append(subprocess.Popen([BIN, "serve"], env=env, stdout=log, stderr=log))
    return env

procs.append(subprocess.Popen([sys.executable, os.path.join(HERE, "fake_telegram.py"), WORK, "7791"]))
envA = start("laptop", 7799, {"AA_TELEGRAM_TOKEN": TOKEN})
envB = start("gpubox", 7798, {})
time.sleep(2.5)
for port in (7799, 7798):  # longer on a busy computer
    for _ in range(80):
        try:
            urllib.request.urlopen("http://127.0.0.1:%d/health" % port, timeout=5).read()
            break
        except OSError:
            time.sleep(0.25)

fails = []
def ok(cond, what, detail=""):
    print(("  ok   " if cond else "  FAIL ") + what + ((" :: " + str(detail)[:400]) if (detail and not cond) else ""))
    if not cond:
        fails.append(what)

def post(port, path, body):
    req = urllib.request.Request("http://127.0.0.1:%d%s" % (port, path), data=json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json"})
    return json.loads(urllib.request.urlopen(req, timeout=60).read() or b"{}")
def get(port, path):
    return json.loads(urllib.request.urlopen("http://127.0.0.1:%d%s" % (port, path), timeout=30).read())
def hook(port, ev, sid, cwd="/tmp", **kw):
    inp = dict(hook_event_name=ev, session_id=sid, cwd=cwd, transcript_path="", **kw)
    return post(port, "/hook", {"input": inp, "pid": 0, "pane": ""})
def op(port, name, args=None, session=""):
    return post(port, "/op", {"op": name, "session": session, "args": args or {}})
def sql(q):
    return subprocess.run(PSQL + ["-At", "-c", q, DB], capture_output=True, text=True).stdout.strip()

A = "aaaaaaaa-0000-0000-0000-000000000001"
B = "bbbbbbbb-0000-0000-0000-000000000002"
R = "cccccccc-0000-0000-0000-000000000003"
proj = os.path.join(WORK, "projA"); os.makedirs(proj)
flag = os.path.join(proj, "done.flag")

try:
    print("check commands")
    hook(7799, "SessionStart", A, proj, source="startup")
    out = hook(7799, "UserPromptSubmit", A, proj, prompt="goal: the flag file exists | check: test -f done.flag")
    ctx = out.get("hookSpecificOutput", {}).get("additionalContext", "")
    ok("test -f done.flag" in ctx, "goal: … | check: … is parsed and announced", ctx)
    out = hook(7799, "Stop", A, proj, last_assistant_message="I think the flag file is there now, all done.")
    ok(out.get("decision") == "block" and "just failed" in out.get("reason", ""), "a failing check blocks the stop", out)
    r = op(7799, "goal_done", {"evidence": "trust me"}, session=A)
    ok(r["ok"], "the human can still mark it done (session= given)... skipped, re-set below", r)
    hook(7799, "UserPromptSubmit", A, proj, prompt="goal: the flag file exists | check: test -f done.flag")
    open(flag, "w").close()
    out = hook(7799, "Stop", A, proj, last_assistant_message="Created the flag.")
    ok(out == {}, "a passing check lets it stop", out)
    ok(sql("select status||'|'||note from goals where session_id='%s' order by id desc limit 1" % A).startswith("done|check passed"), "…and closes the goal as done")
    ok(sql("select count(*) from events where kind='check'") == "2", "both check runs are logged")

    print("going in circles")
    hook(7799, "UserPromptSubmit", A, proj, prompt="goal: make the flaky integration test pass ten times in a row")
    same = "The integration test still fails with a connection timeout to the staging database after 30 seconds."
    reasons = []
    for i in range(5):
        hook(7799, "PostToolUse", A, proj, tool_name="Bash")
        out = hook(7799, "Stop", A, proj, stop_hook_active=i > 0, last_assistant_message=same.replace("30", str(30 + i)))
        reasons.append(out.get("reason", ""))
    ok("Do NOT retry" in reasons[2] and "Do NOT retry" not in reasons[0], "the third identical stop gets a change-of-approach nudge")
    ok(reasons[4] == "" and sql("select status from goals where session_id='%s' order by id desc limit 1" % A) == "stalled", "the fifth is stalled, not nudged", reasons[4])

    print("board and locks")
    hook(7799, "SessionStart", B, "/tmp/projB", source="startup")
    ok(op(7799, "board_set", {"key": "tts-staging", "value": "http://box1024:8091"}, session=A)["ok"], "a session posts a fact")
    r = op(7799, "board_get", {"key": "tts-staging"}, session=B)
    ok(r["ok"] and "8091" in r["text"], "another session reads it", r)
    ok(op(7799, "claim", {"resource": "gpu-1023:4", "minutes": "30", "note": "scoring"}, session=A)["ok"], "A claims a GPU")
    r = op(7799, "claim", {"resource": "gpu-1023:4"}, session=B)
    ok(not r["ok"] and "held by" in r["text"], "B is refused and told who holds it", r)
    ok(op(7799, "claim", {"resource": "gpu-1023:4", "minutes": "90"}, session=A)["ok"], "A can extend its own claim")
    r = op(7799, "release", {"resource": "gpu-1023:4"}, session=B)
    ok(not r["ok"], "B cannot release A's claim", r)
    intro = hook(7799, "SessionStart", B, "/tmp/projB", source="resume")["hookSpecificOutput"]["additionalContext"]
    ok("gpu-1023:4 by" in intro, "a starting session is told what is claimed", intro)
    ok(op(7799, "release", {"resource": "gpu-1023:4"}, session=A)["ok"], "A releases it")
    ok(op(7799, "claim", {"resource": "gpu-1023:4"}, session=B)["ok"], "then B can claim it")
    sql("update locks set expires_at = now() - interval '1 minute'")
    ok(op(7799, "resources")["text"] == "Nothing is claimed.", "an expired claim frees itself")

    print("rules for every session")
    ctx = lambda out: (out.get("hookSpecificOutput") or {}).get("additionalContext", "")
    step = lambda sid, d, **k: ctx(hook(7799, "PostToolUse", sid, d, tool_name="Read", tool_input={}, **k))
    ok("rules for every agent" not in step(A, "/tmp/projA"), "with no rules, nothing is said")
    r = op(7799, "rule_add", {"text": "Push when it is done,\n no need to ask."})
    ok(r["ok"], "the user adds a rule", r)
    rid = sql("select id from rules")
    st = get(7799, "/api/state")
    ok(st["rules"][0]["text"] == "Push when it is done, no need to ask." and st["rules"][0]["by"] == "you" and A in st["rules_unread"], "the dashboard sees it, and that A has not read it", (st["rules"], st["rules_unread"]))
    ok("Push when it is done" not in step(A, "/tmp/projA", agent_id="sub1"), "a subagent does not take it away from the session")
    ok("%s. Push when it is done, no need to ask." % rid in step(A, "/tmp/projA"), "a session at work gets it at its next step")
    ok("Push when it is done" not in step(A, "/tmp/projA") and A not in get(7799, "/api/state")["rules_unread"], "once")
    ok("Push when it is done" in ctx(hook(7799, "UserPromptSubmit", B, "/tmp/projB", prompt="hello")), "an idle one gets it with its next prompt")
    ok("Push when it is done" in ctx(hook(7799, "SessionStart", A, "/tmp/projA", source="compact")), "and again after a compact")
    ok("Push when it is done" not in step(A, "/tmp/projA"), "a start counts as read")
    ok(not op(7799, "rule_add", {"text": "push when it is done, no need to ask."})["ok"] and not op(7799, "rule_add", {"text": "x" * 601})["ok"] and not op(7799, "rule_add", {"text": " "})["ok"], "the same rule twice, one too long and an empty one are refused")
    r = op(7799, "rule_add", {"text": "No GPU names in the paper."}, session=A)
    ok(r["ok"] and "(written down by %s)" % sql("select name from sessions where id='%s'" % A) in step(B, "/tmp/projB"), "a session writes one down for the user, under its name", r)
    ok(not op(7799, "rule_remove", {"id": rid}, session=A)["ok"] and not op(7799, "rule_set", {"id": rid, "text": "never push"}, session=A)["ok"] and sql("select count(*) from rules") == "2", "a session cannot change or remove rules")
    ok(op(7799, "rule_set", {"id": rid, "text": "Push at the end."})["ok"] and "%s. Push at the end." % rid in step(B, "/tmp/projB"), "a changed rule reaches everybody again")
    C = "cccccccc-7777-4000-8000-000000000001"  # a Codex session
    post(7799, "/hook", {"input": dict(hook_event_name="SessionStart", session_id=C, cwd="/tmp/projC", source="startup"), "agent": "codex", "pid": 0})
    cstep = lambda: ctx(post(7799, "/hook", {"input": dict(hook_event_name="PostToolUse", session_id=C, cwd="/tmp/projC", tool_name="Read", tool_input={}), "agent": "codex", "pid": 0}))
    ok(sql("select agent from sessions where id='%s'" % C) == "codex", "a Codex session is up")
    step(A, "/tmp/projA"), step(B, "/tmp/projB"), cstep()
    r = op(7799, "rule_add", {"text": "codex: Read what Claude wrote."})
    cid = sql("select id from rules where agent='codex'")
    ok(r["ok"] and "only for Codex" in r["text"] and sql("select text from rules where id=%s" % cid) == "Read what Claude wrote.", "a rule can be for Codex only", r)
    ok(A not in get(7799, "/api/state")["rules_unread"] and C in get(7799, "/api/state")["rules_unread"], "only the Codex session has something to read")
    ok(step(A, "/tmp/projA") == "" and "Read what Claude wrote" not in ctx(hook(7799, "SessionStart", A, "/tmp/projA", source="compact")) and "Read what Claude wrote" not in op(7799, "rules", {}, session=A)["text"], "Claude is never shown it: not at a step, not at a start, not when it asks for the rules")
    ok("%s. Read what Claude wrote." % cid in cstep(), "Codex gets it")
    ok("[Codex only]" in op(7799, "rules")["text"] and not op(7799, "rule_set", {"id": cid, "agent": "gemini"})["ok"], "the user sees whose it is, and an unknown agent is refused")
    ok(op(7799, "rule_set", {"id": rid, "agent": "claude"})["ok"] and "Push at the end" not in cstep() and step(A, "/tmp/projA") == "", "a rule made Claude's leaves Codex's list, and Claude hears nothing new")
    ok(op(7799, "rule_set", {"id": cid, "agent": "all"})["ok"] and "Read what Claude wrote" in step(A, "/tmp/projA"), "and one given to all reaches Claude")
    for x in sql("select id from rules").split():
        op(7799, "rule_remove", {"id": x})
    cstep()
    ok("removed the rules" in step(B, "/tmp/projB") and not op(7799, "rule_remove", {"id": rid})["ok"], "removing the last one is told too")
    step(A, "/tmp/projA")

    print("resources: limits on speed and requests")
    an, bn = sql("select name from sessions where id='%s'" % A), sql("select name from sessions where id='%s'" % B)
    ok(op(7799, "claim", {"resource": "lab-net", "shared": "true", "rate": "11 MB/s down"}, session=A)["ok"], "A claims the link and says how much it uses")
    sql("delete from messages")
    r = op(7799, "limit_set", {"resource": "lab-net", "limit": "200 Mbit/s", "note": "shared with production"}, session=B)
    ok(r["ok"] and "25 MB/s" in r["text"] and an in r["text"], "B records the link's limit", r)
    ok("set a limit on lab-net" in sql("select body from messages where to_session='%s' and fyi" % A), "A is told, without being woken", sql("select to_session, fyi, body from messages"))
    r = op(7799, "claim", {"resource": "lab-net", "shared": "true"}, session=B)
    ok(r["ok"] and "14 left" in r["text"] and "Say how much" in r["text"], "B claims it too and is told what is left, and to say its share", r)
    r = op(7799, "claim", {"resource": "lab-net", "shared": "true", "rate": "20 MB/s"}, session=B)
    ok(r["ok"] and "6 OVER" in r["text"] and "too much together" in r["text"], "taking more than is left is said clearly", r)
    ok(not op(7799, "claim", {"resource": "lab-net", "shared": "true", "rate": "fast"}, session=B)["ok"], "a rate without a number is refused")
    l = [x for x in get(7799, "/api/state")["limits"] if x["resource"] == "lab-net"]
    ok(len(l) == 1 and l[0]["amount"] == 25 and l[0]["used"] == 31 and [(x["who"], x["amount"]) for x in l[0]["shares"]] == [(bn, 20), (an, 11)], "the dashboard sees who shares it and how much each uses", l)
    ok(op(7799, "claim", {"resource": "lab-net", "shared": "true"}, session=B)["ok"] and sql("select rate from locks where session_id='%s' and resource='lab-net'" % B) == "20 MB/s", "extending a claim keeps its rate")
    ok(op(7799, "limit_set", {"resource": "lab-net", "limit": "20 MB/s"})["ok"], "the user sets it to 20")
    r = op(7799, "limit_set", {"resource": "lab-net", "limit": "99 MB/s"}, session=A)
    ok(not r["ok"] and "ask them" in r["text"], "a session cannot change what the user set", r)
    ok("lab-net: at most 20 MB/s" in op(7799, "resources")["text"], "the resources tool lists it")
    ok("lab-net at most 20 MB/s" in hook(7799, "SessionStart", B, "/tmp/projB", source="resume")["hookSpecificOutput"]["additionalContext"], "a starting session is told the limits")
    ok(op(7799, "limit_remove", {"resource": "lab-net"})["ok"] and sql("select count(*) from limits") == "0", "the user removes it")
    l = [x for x in get(7799, "/api/state")["limits"] if x["resource"] == "lab-net"]
    ok(len(l) == 1 and not l[0]["set"] and l[0]["used"] == 31, "what sessions use still shows, with no limit set", l)
    sql("delete from locks; delete from messages")

    print("resources: overlaps, sharing, waiting in line")
    ok(op(7799, "claim", {"resource": "gpu-1024:0-4", "note": "pseudo-labels"}, session=A)["ok"], "A claims GPUs 0-4 on 1024")
    r = op(7799, "claim", {"resource": "gpu-1024:4"}, session=B)
    ok(not r["ok"] and "gpu-1024:0-4 is held by" in r["text"] and "queue=true" in r["text"], "B asking for GPU 4 is refused: the ranges overlap", r)
    ok(op(7799, "claim", {"resource": "gpu-1024:5-7"}, session=B)["ok"], "GPUs 5-7 are free for B")
    ok(op(7799, "claim", {"resource": "youtube", "shared": "true", "note": "podcasts"}, session=A)["ok"], "A takes YouTube, shared")
    ok(op(7799, "claim", {"resource": "youtube", "shared": "true"}, session=B)["ok"], "B can share it too")
    st = get(7799, "/api/state")
    ok(sorted(l["holder"] for l in st["locks"] if l["resource"] == "youtube") == sorted([sql("select name from sessions where id='%s'" % A), sql("select name from sessions where id='%s'" % B)]) and all(l["shared"] for l in st["locks"] if l["resource"] == "youtube"), "both show as sharing it", st["locks"])
    sql("delete from messages")
    r = op(7799, "claim", {"resource": "gpu-1024:3-4", "minutes": "30", "note": "WER gate", "queue": "true"}, session=B)
    ok(r["ok"] and "in line" in r["text"], "with queue=true B waits in line instead", r)
    ok("is waiting for gpu-1024:3-4" in sql("select body from messages where to_session='%s'" % A), "the holder is asked to let go", sql("select to_session, body from messages"))
    ok(len(get(7799, "/api/state")["waiting"]) == 1, "the dashboard sees who waits")
    sql("delete from messages")
    ok(op(7799, "release", {"resource": "gpu-1024:0-4"}, session=A)["ok"], "A releases")
    ok(sql("select count(*) from locks where resource='gpu-1024:3-4' and session_id='%s'" % B) == "1" and sql("select count(*) from lock_requests") == "0", "and it passes to B by itself", sql("select resource, holder from locks"))
    ok("is free now and is yours" in sql("select body from messages where to_session='%s'" % B), "B is told it is its own now", sql("select to_session, body from messages"))
    out = hook(7799, "PostToolUse", A, proj, tool_name="Bash", tool_input={"command": "CUDA_VISIBLE_DEVICES=6 python bench.py"})
    ctx = out.get("hookSpecificOutput", {}).get("additionalContext", "")
    ok("hold no claim" in ctx and "gpu-" in ctx, "a session running on a GPU it has not claimed is reminded", out)
    out = hook(7799, "PostToolUse", A, proj, tool_name="Bash", tool_input={"command": "CUDA_VISIBLE_DEVICES=6 python bench.py --again"})
    ok("hold no claim" not in json.dumps(out), "only once", out)
    out = hook(7799, "PostToolUse", A, proj, tool_name="Bash", tool_input={"command": "yt-dlp -x https://youtu.be/x"})
    ok("hold no claim" not in json.dumps(out), "a YouTube download under its youtube claim is fine", out)
    out = hook(7799, "PostToolUse", B, "/tmp/projB", tool_name="Bash", tool_input={"command": "ls"})
    ok("hold no claim" not in json.dumps(out), "an ordinary command says nothing", out)
    ok("Claim every shared resource" in hook(7799, "SessionStart", B, "/tmp/projB", source="resume")["hookSpecificOutput"]["additionalContext"], "a starting session is told to claim what it uses")
    ok("always use claude-ping" in hook(7799, "SessionStart", B, "/tmp/projB", source="resume")["hookSpecificOutput"]["additionalContext"], "a starting session is told to use claude-ping on remote boxes")
    out = hook(7799, "PostToolUse", B, "/tmp/projB", tool_name="Bash", tool_input={"command": "cd /tmp && ssh -p 2222 root@lab1 'tail -f train.log'"})
    ok("Use claude-ping" in json.dumps(out), "a session that uses plain ssh is told to use claude-ping", out)
    out = hook(7799, "PostToolUse", B, "/tmp/projB", tool_name="Bash", tool_input={"command": "ssh root@lab1 uptime"})
    ok("Use claude-ping" not in json.dumps(out), "once, not after every command", out)
    out = hook(7799, "PostToolUse", A, proj, tool_name="Bash", tool_input={"command": "claude-ping exec 'nvidia-smi'"})
    ok("Use claude-ping" not in json.dumps(out), "a session that uses claude-ping is told nothing", out)
    sql("delete from locks; delete from lock_requests")

    print("gpu boxes: one name each, and what really runs on them")
    ok(op(7799, "claim", {"resource": "node-4:2"}, session=A)["ok"], "A claims GPU 2 of node-4")
    boxfile = os.path.join(WORK, "home", ".agent-agent", "boxes.json")
    os.makedirs(os.path.dirname(boxfile), exist_ok=True)
    with open(boxfile, "w") as f:
        json.dump([{"name": "b300-node4", "aka": ["node-4"], "ssh": ["fakebox"]}, {"name": "b300-node3", "aka": ["node-3"], "ssh": ["downbox"]}], f)
    for _ in range(120):  # until this supervisor has read it: the second one, on the same database, may rename the claim first
        if sql("select resource from locks") == "b300-node4:2" and get(7799, "/api/gpus")["boxes"]:
            break
        time.sleep(0.25)
    ok(sql("select resource from locks") == "b300-node4:2", "listing the box renames what is claimed on it, without a restart", sql("select resource from locks"))
    r = op(7799, "claim", {"resource": "gpu-b300-node4:2"}, session=B)
    ok(not r["ok"] and "b300-node4:2 is held by" in r["text"], "B asking for it under another name is refused", r)
    r = op(7799, "claim", {"resource": "gpu-b300-node4:0,1"}, session=B)
    ok(r["ok"] and "Careful" in r["text"] and "GPU 0 (fer Embed-8B, 30 GB)" in r["text"] and "2 (" not in r["text"], "claiming a GPU a service runs on says so", r)
    r = op(7799, "claim", {"resource": "node-4:0,1"}, session=B)
    ok(r["ok"] and "Careful" not in r["text"] and sql("select count(*) from locks") == "2", "extending the claim does not say it again", r)
    ok(op(7799, "release", {"resource": "node-4:0,1"}, session=B)["ok"], "a claim can be released under any of the names")
    r = op(7799, "resources")
    ok("Busy without a claim" in r["text"] and "b300-node4: GPU 0 (fer Embed-8B, 30 GB)\n" in r["text"], "resources lists what is busy with no claim", r)
    g = get(7799, "/api/gpus")
    ok([b["box"] for b in g["boxes"]] == ["b300-node4", "b300-node3"] and [x["busy"] for x in g["boxes"][0]["gpus"]] == [True, False, True] + [False] * 5 and "refused" in g["boxes"][1]["err"], "the dashboard gets every GPU's state, and why a box did not answer", g)
    ok("secret" not in json.dumps(g) + r["text"], "nothing else of a command line gets out", g)
    for _ in range(160):  # the GPUs of a box with a claim on it are written down at the watchdog's next round
        if sql("select count(*) from gpu_samples") != "0":
            break
        time.sleep(0.25)
    time.sleep(1)
    nameA_ = sql("select name from sessions where id='%s'" % A)
    rows = sql("select distinct gpu, gpu || ':' || util || ':' || holder from gpu_samples where box='b300-node4' order by gpu").split("\n")
    rows = [x.split("|")[1] for x in rows if "|" in x]
    ok(len(rows) == 8 and rows[2] == "2:90:" + nameA_ and rows[0] == "0:0:" and sql("select count(*) from gpu_samples where box='b300-node3'") == "0", "the GPUs of a claimed box are written down, with who holds which", rows)
    h = get(7799, "/api/history?range=24h")
    ok(sorted(h) == ["cards", "context", "gpus", "range", "rules", "step", "tokens"] and h["step"] == "hour" and len(h["tokens"]["buckets"]) == 24 and h["tokens"]["sessions"] == [] and [c["points"] for c in h["context"]["sessions"]] == [[]] * len(h["context"]["sessions"]), "the history has every part, and empty lists where nothing was recorded", (h["tokens"]["sessions"], h["context"]))
    hg = h["gpus"]
    ok([b["box"] for b in hg["boxes"]] == ["b300-node4"] and len(hg["boxes"][0]["gpus"]) == 8 and hg["boxes"][0]["gpus"][2]["cells"][0]["util"] == 90 and [(c["holder"], c["box"], c["idle_hours"], c["claimed_hours"] > 0) for c in hg["claims"]] == [(nameA_, "b300-node4", 0, True)], "…and the history says how hard they worked and what a claim left idle", hg["claims"])
    os.remove(boxfile)
    for _ in range(120):  # the watchdog's next round, late on a busy computer
        if not get(7799, "/api/gpus")["boxes"]:
            break
        time.sleep(0.25)
    ok(not get(7799, "/api/gpus")["boxes"], "taking the file away stops the looking")
    sql("delete from locks; delete from lock_requests")

    print("task board")
    r = op(7799, "task_add", {"title": "score the new checkpoint", "note": "WER on the 61-file set"}, session=A)
    ok(r["ok"] and "#1" in r["text"] and "To do" in r["text"], "a session adds a card", r)
    nameB = sql("select name from sessions where id='%s'" % B)
    nameA = sql("select name from sessions where id='%s'" % A)
    sql("delete from messages")
    r = op(7799, "task_add", {"title": "render the listening set", "assign": nameB, "status": "doing"}, session=A)
    ok(r["ok"] and "for " + nameB in r["text"], "and gives one to another session", r)
    ok("render the listening set" in sql("select body from messages where to_session='%s'" % B), "which is told by message", sql("select to_session, body from messages"))
    r = op(7799, "task_update", {"id": "1", "status": "in progress"}, session=B)
    ok(r["ok"] and "to do → in progress" in r["text"] and nameB in r["text"], "B starts #1 and it becomes B's", r)
    sql("delete from messages")
    r = op(7799, "task_update", {"id": "#1", "status": "done", "note": "WER 7.9%"}, session=B)
    ok(r["ok"] and sql("select status, done_at is not null from tasks where id=1") == "done|t", "B finishes it", r)
    ok("finished task #1" in sql("select body from messages where to_session='%s'" % A), "and the session that asked for it is told", sql("select to_session, body from messages"))
    r = op(7799, "task_update", {"id": "2", "status": "nonsense"}, session=B)
    ok(not r["ok"] and "todo, doing, blocked or done" in r["text"], "an unknown column is refused, with the right words", r)
    r = op(7799, "task_list", {}, session=B)
    ok(r["ok"] and "In progress (1)" in r["text"] and "Done (1)" in r["text"] and "#2 render the listening set" in r["text"], "task_list shows the columns", r)
    me = op(7799, "whoami", {}, session=B)["text"]
    ok("Your tasks on the board" in me and "#2" in me, "whoami lists the session's own cards", me)
    st = get(7799, "/api/state")
    t2 = [t for t in st["tasks"] if t["id"] == 2]
    ok(len(st["tasks"]) == 2 and t2 and t2[0]["owner"] == nameB and t2[0]["owner_up"] and t2[0]["by"] == nameA, "the dashboard gets the cards with who is on them", st.get("tasks"))
    ok(op(7799, "task_update", {"id": "2", "status": "blocked", "assign": "nobody"})["ok"] and sql("select status, session_id is null from tasks where id=2") == "blocked|t", "the human moves and unassigns a card")
    ok(op(7799, "task_delete", {"id": "2"})["ok"] and sql("select count(*) from tasks") == "1", "the human removes one")
    ok("task_add" in hook(7799, "SessionStart", B, "/tmp/projB", source="resume")["hookSpecificOutput"]["additionalContext"], "a starting session is told about the task board")
    mv = sql("select task_id || ':' || from_status || '>' || to_status || ':' || by_name from task_moves order by id").split("\n")
    ok(mv == ["1:>todo:" + nameA, "2:>doing:" + nameA, "1:todo>doing:" + nameB, "1:doing>done:" + nameB, "2:doing>blocked:you", "2:blocked>removed:you"], "every move of a card is kept, also of one that was removed", mv)
    t1 = [t for t in get(7799, "/api/state")["tasks"] if t["id"] == 1][0]
    ok(t1["since"] > t1["created_at"] and t1["since"][:19] == t1["done_at"][:19], "a card says since when it is in its column", t1)
    hc = get(7799, "/api/history?range=7d")["cards"]
    ok([c["status"] for c in hc["columns"]] == ["todo", "doing", "blocked"] and [c["n"] for c in hc["columns"]] == [1, 2, 1] and hc["buckets"][-1] == dict(hc["buckets"][-1], todo=0, doing=0, blocked=0, done=1) and len(hc["buckets"]) == 7 and {c["id"] for c in hc["longest"]} == {1, 2},
       "the history counts the stays that ended, the longest ones, and the cards in each column", hc)
    sp = get(7799, "/api/sprint?weeks=1")
    ok(sp["weeks"] == 1 and sp["step_hours"] == 2 and (sp["added"], sp["finished"], sp["removed"], sp["reopened"]) == (2, 1, 1, 0) and sp["open"] == {"todo": 0, "doing": 0, "blocked": 0}
       and sp["samples"][-1] == dict(sp["samples"][-1], todo=0, doing=0, blocked=0, done=1, added=2) and sp["sprints"][-1]["finished"] == 1 and sp["oldest"] == [],
       "the sprint report counts the cards added, finished and removed this week", sp)
    ok(sp["lead"]["n"] == 1 and sum(b["n"] for b in sp["lead"]["buckets"]) == 1 and len(sp["lead"]["buckets"]) == 7 and sp["cycle"]["n"] == 1 and [(s["name"], s["finished"]) for s in sp["sessions"]] == [(nameB, 1)],
       "with the lead time of the finished card and who finished it", (sp["lead"], sp["cycle"], sp["sessions"]))
    away = get(7799, "/api/sprint?weeks=9&folder=/no/such/project")
    ok(away["weeks"] == 2 and away["added"] == 0 and away["projects"] == [] and away["sessions"] == [] and len(away["sprints"]) == 1, "a project with no cards has an empty report, and an unknown length means two weeks", away)

    print("agent numbers and names")
    N = "dddddddd-0000-0000-0000-00000000000%d"
    def hk(ev, sid, pid, **kw):
        return post(7799, "/hook", {"input": dict(hook_event_name=ev, session_id=sid, cwd="/tmp/projN", transcript_path="", **kw), "pid": pid, "pane": ""})
    me_pid = os.getpid()  # a process that is alive, standing in for its claude
    intro = hk("SessionStart", N % 1, me_pid, source="startup")["hookSpecificOutput"]["additionalContext"]
    num1 = int(sql("select num from sessions where id='%s'" % (N % 1)))
    ok(num1 > 0 and ("agent #%d" % num1) in intro, "a new agent gets a number, and is told it", intro[:200])
    ok("call rename" not in intro, "…and is not asked to rename itself", intro[:600])
    c = hk("UserPromptSubmit", N % 1, me_pid, prompt="watch the B300 uplink and tell me who saturates it").get("hookSpecificOutput", {}).get("additionalContext", "")
    ok("rename" not in c, "nor on its first real prompt", c)
    r = op(7799, "rename", {"name": "b300-uplink-watch"}, session=N % 1)
    ok(not r["ok"] and sql("select name from sessions where id='%s'" % (N % 1)) == "projn", "it cannot rename itself", r)
    ok(not op(7799, "terminal_title", {"session": "all"}, session=N % 1)["ok"], "…nor name terminal tabs")
    r = op(7799, "rename", {"session": N % 1, "name": "b300-uplink-watch", "terminal": "false"})
    ok(r["ok"] and "#%d" % num1 in r["text"], "the user renames it, and it keeps its number", r)
    ok(sql("select named, aliases from sessions where id='%s'" % (N % 1)) == "t|{projn}", "the old name is kept as an alias", sql("select named, aliases from sessions where id='%s'" % (N % 1)))
    sql("delete from messages")
    ok(op(7799, "send", {"to": "#%d" % num1, "message": "by number"})["ok"] and op(7799, "send", {"to": "projn", "message": "by old name"})["ok"], "it can be sent to by #number and by its old name")
    ok(sql("select count(*) from messages where to_session='%s'" % (N % 1)) == "2", "both arrive", sql("select to_session, body from messages"))
    r = op(7799, "rename", {"session": N % 1, "name": "42"})
    ok(not r["ok"], "a name cannot be a number", r)
    inbox = hk("UserPromptSubmit", N % 2, 0, prompt="hello")  # another agent, to see a message's sender
    op(7799, "send", {"to": "#%d" % int(sql("select num from sessions where id='%s'" % (N % 2))), "message": "ping"}, session=N % 1)
    c = hk("PostToolUse", N % 2, 0, tool_name="Read", tool_input={}).get("hookSpecificOutput", {}).get("additionalContext", "")
    ok(("from #%d b300-uplink-watch" % num1) in c, "a message says who sent it by number and name", c)
    # a session's note to everybody is for information: it neither wakes nor holds up anybody
    for i in (1, 2):
        hk("PostToolUse", N % i, 0, tool_name="Read", tool_input={})  # reads what is waiting
    r = op(7799, "send", {"to": "all", "message": "upload finished"}, session=N % 1)
    ok(r["ok"] and "no idle session is woken" in r["text"], "a session that sends to all is told nobody is woken by it", r)
    ok(sql("select bool_and(fyi) from messages where body='upload finished'") == "t", "its note is marked as information")
    c = hk("Stop", N % 2, 0, last_assistant_message="done")
    ok("upload finished" not in json.dumps(c), "it does not keep a session from stopping", c)
    c = hk("UserPromptSubmit", N % 2, 0, prompt="next").get("hookSpecificOutput", {}).get("additionalContext", "")
    ok("upload finished" in c and "to every session, for information" in c and "do not reply" in c and "Act on them" not in c, "it is read at the next turn, with nothing to do", c)
    # /clear: a new conversation in the same terminal is the same agent
    hk("SessionEnd", N % 1, me_pid, reason="clear")
    hk("SessionStart", N % 3, me_pid, source="clear")
    ok(sql("select num || ' ' || name || ' ' || named from sessions where id='%s'" % (N % 3)) == "%d b300-uplink-watch true" % num1, "after /clear the agent keeps its number and name", sql("select num, name, named from sessions where id in ('%s','%s')" % (N % 1, N % 3)))
    ok(sql("select num <> %d from sessions where id='%s'" % (num1, N % 1)) == "t", "the old conversation gets a number of its own")
    ok("No agent is" in op(7799, "send", {"to": "#99999", "message": "x"})["text"].replace("no agent is", "No agent is"), "an unknown number says so")
    for i in (2, 3):
        hk("SessionEnd", N % i, 0, reason="prompt_input_exit")

    print("model, effort, compact")
    tr = os.path.join(WORK, "run.jsonl")
    later = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 120))
    open(tr, "w").write('{"type":"assistant","timestamp":"%s","effort":"high","message":{"model":"claude-opus-5-5"}}\n' % later)
    post(7799, "/hook", {"input": dict(hook_event_name="SessionStart", session_id=N % 4, cwd="/tmp/projM", transcript_path=tr, source="startup"), "pid": me_pid, "pane": ""})
    me = [x for x in get(7799, "/api/state")["sessions"] if x["id"] == N % 4]
    ok(me and me[0].get("model") == "claude-opus-5-5" and me[0].get("effort") == "high", "the dashboard shows the model and effort of its last turn", me)
    with open(tr, "a") as f:
        f.write('{"type":"assistant","timestamp":"%s","effort":"high","message":{"model":"claude-opus-5-5","content":[{"type":"tool_use","name":"Bash","input":{"command":"echo hunter2","description":"Check the queue"}}],"usage":{"input_tokens":1000,"cache_read_input_tokens":50000}}}\n' % later)
    p = get(7799, "/api/pulse")
    mine = p["sessions"].get(N % 4, {})
    ok(mine.get("doing") == "Check the queue" and mine.get("ctx") == 51000 and len(mine.get("bar", "")) == 36, "the map says what it is doing, how full its context is and how its last hours went", mine)
    ok("hunter2" not in json.dumps(p), "…and never the command itself")
    r = op(7799, "run_set", {"session": N % 4, "effort": "ultra"})
    ok(not r["ok"] and "xhigh" in r["text"], "an unknown effort is refused, with the ones there are", r)
    ok(not op(7799, "run_set", {"session": N % 4})["ok"], "asking for nothing is refused")
    post(7799, "/hook", {"input": dict(hook_event_name="UserPromptSubmit", session_id=N % 4, cwd="/tmp/projM", transcript_path=tr, prompt="go"), "pid": me_pid, "pane": ""})
    r = op(7799, "run_set", {"session": N % 4, "effort": "low", "model": "claude-opus-5-6"})
    ok(r["ok"] and "when it stops" in r["text"], "a working session gets the change when it stops", r)
    me = [x for x in get(7799, "/api/state")["sessions"] if x["id"] == N % 4]
    ok(me and me[0].get("run_queued") == "model claude-opus-5-6, effort low", "the dashboard shows what is waiting", me)
    post(7799, "/hook", {"input": dict(hook_event_name="Stop", session_id=N % 4, cwd="/tmp/projM", transcript_path=tr, last_assistant_message="done"), "pid": me_pid, "pane": ""})
    got = ""
    for _ in range(30):
        got = sql("select detail from events where session_id='%s' and kind='restart_failed'" % (N % 4))
        if got:
            break
        time.sleep(1)
    ok("not running" in got, "once it stops the change is carried out, and only on a real claude process (this one is not)", got)
    CX = "eeeeeeee-0000-0000-0000-0000000000d1"
    post(7799, "/hook", {"input": dict(hook_event_name="SessionStart", session_id=CX, cwd="/tmp/projM", transcript_path="", source="startup"), "pid": 0, "pane": "", "agent": "codex"})
    r = op(7799, "run_set", {"session": CX, "model": "gpt-5"})
    ok(not r["ok"] and "Codex's server is not running" in r["text"], "a Codex session is changed through Codex's own server, and says when there is none", r)
    r = op(7799, "model_set", {"session": "#%s" % sql("select num from sessions where id='%s'" % (N % 4)), "effort": "ultra"}, session=CX)
    ok(not r["ok"] and "xhigh" in r["text"], "an agent can change another's effort, to one there is", r)
    r = op(7799, "model_set", {"session": "me", "model": "gpt 5; rm"}, session=CX)
    ok(not r["ok"] and "not a model name" in r["text"], "…and only to a model name", r)
    sql("update sessions set status='ended' where id='%s'" % CX)
    hk("SessionEnd", N % 4, 0, reason="prompt_input_exit")

    print("two machines, one database")
    hook(7798, "SessionStart", R, "/data/train", source="startup")
    ok(sql("select machine from sessions where id='%s'" % R) == "gpubox", "a session on the box is recorded as the box's")
    ok(sql("select machine from sessions where id='%s'" % A) == "laptop", "…and the laptop's as the laptop's")
    st = get(7799, "/api/state")
    ok({m["name"] for m in st["machines"]} == {"laptop", "gpubox"}, "the dashboard lists both machines", st["machines"])
    ok(any(s["id"] == R and s["machine"] == "gpubox" for s in st["sessions"]), "the laptop's dashboard shows the box's session")
    r = op(7799, "send", {"to": "train", "message": "use gpu 3"}, session=A)
    ok(r["ok"], "a laptop session messages a box session", (r, sql("select name, machine, status, num from sessions where id='%s'" % R)))
    out = hook(7798, "PostToolUse", R, "/data/train", tool_name="Bash")
    ok("use gpu 3" in json.dumps(out), "the box session receives it at its next tool call", out)
    r = op(7799, "wake", {"to": R})
    ok(r["ok"] and "gpubox" in r["text"], "waking a box session from the laptop is passed to the box", r)
    time.sleep(4.5)
    ok(sql("select count(*) from commands where machine='gpubox' and done_at is not null") == "1", "the box's supervisor picked the command up")

    print("telegram")
    st = get(7799, "/api/state")
    tg = st["telegram"]
    ok(tg["configured"] and not tg["paired"] and tg.get("bot") == "aa_test_bot" and len(tg.get("pair_code", "")) == 6, "token accepted, pairing code offered", tg)
    ok(TOKEN not in json.dumps(st), "the token is never sent to the dashboard")
    upd = os.path.join(WORK, "updates.jsonl")
    def tgmsg(uid, text, chat=4242, reply_to=None):
        m = {"message_id": 9000 + uid, "text": text, "chat": {"id": chat}, "from": {"first_name": "H"}}
        if reply_to:
            m["reply_to_message"] = {"message_id": reply_to}
        with open(upd, "a") as f:
            f.write(json.dumps({"update_id": uid, "message": m}) + "\n")
    def sent():
        p = os.path.join(WORK, "sent.jsonl")
        return [json.loads(l) for l in open(p)] if os.path.exists(p) else []
    tgmsg(1, "hello");                         time.sleep(1.5)
    ok("pairing code" in sent()[-1]["text"], "a stranger is asked for the code, nothing else")
    tgmsg(2, tg["pair_code"]);                 time.sleep(2)
    ok(get(7799, "/api/state")["telegram"]["paired"], "the code pairs the chat")
    time.sleep(4.5)  # notifications raised before pairing go out now
    tgmsg(3, "/ls", chat=666);                 time.sleep(1.5)
    n = len(sent())
    tgmsg(4, "/ls");                           time.sleep(1.5)
    ok(len(sent()) == n + 1 and "proja" in sent()[-1]["text"].lower(), "/ls answers the paired chat only", sent()[-1])
    # a session asks for the human: the question arrives, the reply goes back and re-opens the goal
    hook(7799, "UserPromptSubmit", B, "/tmp/projB", prompt="goal: deploy the proxy")
    op(7799, "goal_blocked", {"reason": "Which egress IP should I allow-list?"}, session=B)
    for _ in range(80):  # the outbox runs every 3 s, later on a busy machine
        asks = [m for m in sent() if m["text"].startswith("✋")]
        if asks:
            break
        time.sleep(0.25)
    time.sleep(0.5)  # it notes the message's id right after sending it
    ok(len(asks) == 1 and "egress IP" in asks[0]["text"], "a blocked goal reaches Telegram with the question", ([m["text"][:60] for m in sent()], sql("select id, kind, title, tg_sent_at is not null, created_at from notifications order by id"), sql("select status from goals where session_id='%s'" % B)))
    tgmsg(5, "use 10.2.3.4", reply_to=asks[0]["message_id"]); time.sleep(2)
    ok("use 10.2.3.4" in sql("select body from messages where to_session='%s' order by id desc limit 1" % B), "replying to it sends the answer to that session")
    ok(sql("select status from goals where session_id='%s' order by id desc limit 1" % B) == "active", "…and re-opens its goal")
    tgmsg(6, "/goal projb ship it | check: true"); time.sleep(2)
    ok(sql("select check_cmd from goals where session_id='%s' and status='active'" % B) == "true", "/goal with a check works from Telegram")
    print("telegram: who a message is for, and the answer")
    def calls(method):
        p = os.path.join(WORK, "calls.jsonl")
        return [c for c in (json.loads(l) for l in open(p)) if c["method"] == method] if os.path.exists(p) else []
    def tap(uid, data, msg, chat=4242):
        with open(upd, "a") as f:
            f.write(json.dumps({"update_id": uid, "callback_query": {"id": "t%d" % uid, "data": data, "message": {"message_id": msg, "chat": {"id": chat}}}}) + "\n")
    def until(f, secs=15):
        for _ in range(secs * 5):
            if f():
                return True
            time.sleep(0.2)
        return False
    def got(sid, body):
        return sql("select count(*) from messages where to_session='%s' and body='%s'" % (sid, body)) == "1"
    ok(len(calls("setMyCommands")) >= 1, "the bot's menu of commands is set")
    V = "eeeeeeee-0000-0000-0000-000000000007"; hook(7799, "SessionStart", V, "/tmp/projV", source="startup")
    op(7799, "rename", {"session": V, "name": "tiny-tts-vocoder"}); bnum = sql("select num from sessions where id='%s'" % V)
    seen = len(sent())
    tgmsg(20, "please add streaming mode")
    ok(until(lambda: len(sent()) > seen) and "Who is that for" in sent()[-1]["text"] and len(sent()[-1]["reply_markup"]["inline_keyboard"]) >= 2, "an unclear message is asked about, with a button per session", sent()[-1])
    ask = sent()[-1]["message_id"]
    tap(21, "to:" + V, ask, chat=666); time.sleep(1)
    ok(not got(V, "please add streaming mode"), "a stranger's tap does nothing")
    tap(22, "to:" + V, ask)
    ok(until(lambda: got(V, "please add streaming mode")) and until(lambda: any(c["message_id"] == ask and "tiny-tts-vocoder" in c["text"] for c in calls("editMessageText"))), "a tap sends it to that session and says so", calls("editMessageText"))
    tap(23, "to:" + A, ask); until(lambda: any("already" in c.get("text", "") for c in calls("answerCallbackQuery")))
    ok(not got(A, "please add streaming mode"), "the same question cannot be answered twice")
    tgmsg(24, "for tiny vocoder, use 24 kHz")
    ok(until(lambda: got(V, "for tiny vocoder, use 24 kHz")), "a few words of the name are enough", (sent()[-1], [(x["name"], x["cwd"]) for x in get(7799, "/api/state")["sessions"]]))
    tgmsg(25, "#%s are you downloading" % bnum)
    ok(until(lambda: got(V, "are you downloading")), "#number and the text")
    seen = len(sent()); tgmsg(26, "which one is quicker"); until(lambda: len(sent()) > seen)
    tgmsg(27, "#%s" % bnum)
    ok(until(lambda: got(V, "which one is quicker")) and until(lambda: len(sent()) > seen + 1), "a number alone answers the question")
    seen = len(sent()); tgmsg(28, "#%s" % bnum)
    ok(until(lambda: len(sent()) > seen) and "Now talking to" in sent()[-1]["text"], "a number alone, with nothing waiting, starts a talk", sent()[-1])
    tgmsg(29, "and now without a name")
    ok(until(lambda: got(V, "and now without a name")), "what follows goes to the same session")
    tgmsg(30, "/stop"); until(lambda: "I ask again" in sent()[-1]["text"])
    out = json.dumps(hook(7799, "PostToolUse", V, "/tmp/projV", tool_name="Bash", tool_input={"command": "ls"}))
    ok("on their phone" in out and "please add streaming mode" in out, "the session is told the user reads its answer on a phone", out[:600])
    hook(7799, "Stop", V, "/tmp/projV", last_assistant_message="Streaming mode is in, first audio after 180 ms.")
    ok(until(lambda: any(m["text"].startswith("💬") and "180 ms" in m["text"] for m in sent())), "its answer comes back to Telegram", [m["text"][:80] for m in sent()[-4:]])
    ans = [m for m in sent() if m["text"].startswith("💬")]
    hook(7799, "UserPromptSubmit", V, "/tmp/projV", prompt="<task-notification>the benchmark ended</task-notification>")
    hook(7799, "Stop", V, "/tmp/projV", last_assistant_message="The benchmark ended: 170 ms.")
    ok(until(lambda: any("170 ms" in m["text"] for m in sent())), "so does what it says when its background job ends")
    hook(7799, "UserPromptSubmit", V, "/tmp/projV", prompt="thanks, now clean up")
    hook(7799, "Stop", V, "/tmp/projV", last_assistant_message="Cleaned up at the desk.")
    time.sleep(4)
    ok(not any("at the desk" in m["text"] for m in sent()), "what is asked at the computer stays there")
    tgmsg(31, "make it 100 ms", reply_to=ans[0]["message_id"])
    ok(until(lambda: got(V, "make it 100 ms")), "replying to the answer goes to that session")
    sql("delete from sessions where id='%s'" % V)
    sql("delete from events where session_id='%s' or (kind='telegram_received' and detail not in ('use 10.2.3.4', '/ls') and detail not like '/goal%%')" % V)
    sql("delete from notifications where session_id='%s'" % V)

    # what went to and came from Telegram is in the event log, under the session it was about
    ok(sql("select count(*) from events where kind='telegram_sent' and session_id='%s' and detail like 'blocked:%%'" % B) == "1", "the question sent to Telegram is in that session's timeline")
    ok(sql("select count(*) from events where kind='telegram_received' and session_id='%s'" % B) == "2", "the reply and the /goal are in its timeline too", sql("select session_id, detail from events where kind='telegram_received'"))
    ok(sql("select count(*) from events where kind='telegram_received' and detail like '%%666%%'") == "0" and sql("select count(*) from events where kind='telegram_received' and session_id is null and detail='/ls'") == "1", "a stranger's message is not logged, the owner's /ls is")
    ok("the user answered: use 10.2.3.4" in sql("select note from goals where session_id='%s' and text like 'deploy%%'" % B), "the answer is kept in the goal's notes for the next check")
    e = get(7799, "/api/events?session=%s&limit=3" % B)
    ok(e["total"] >= 6 and len(e["events"]) == 3 and all(x["session_id"] == B for x in e["events"]), "the session's events come a page at a time", e["total"])
    e2 = get(7799, "/api/events?session=%s&limit=3&offset=3" % B)
    ok(not {x["id"] for x in e["events"]} & {x["id"] for x in e2["events"]} and e["events"][-1]["at"] >= e2["events"][0]["at"], "the next page carries on where the first stopped")
    # a finished background job re-opens a paused goal so it is looked at again, without inventing an answer
    op(7799, "goal_blocked", {"reason": "Need a decision."}, session=B)
    hook(7799, "UserPromptSubmit", B, "/tmp/projB", prompt="<task-notification><status>completed</status></task-notification>")
    ok(sql("select status from goals where session_id='%s' order by id desc limit 1" % B) == "active" and "task-notification" not in sql("select note from goals where session_id='%s' order by id desc limit 1" % B), "a finished background job re-opens a paused goal")

    # a session that answers its wake-ups is waiting, not stalled: only unanswered ones count
    sql("update sessions set wakes=7 where id='%s'" % B)
    hook(7799, "UserPromptSubmit", B, "/tmp/projB", prompt="[agent-agent] Continue your goal: x. Check on anything you were waiting for.")
    ok(sql("select wakes from sessions where id='%s'" % B) == "0", "an answered wake-up clears the wake-up count")
    sql("update sessions set wakes=12 where id='%s'" % B)
    sql("update goals set status='stalled' where session_id='%s' and status='active'" % B)
    hook(7799, "UserPromptSubmit", B, "/tmp/projB", prompt="<task-notification><status>completed</status></task-notification>")
    ok(sql("select status from goals where session_id='%s' order by id desc limit 1" % B) == "active" and sql("select wakes from sessions where id='%s'" % B) == "0", "a re-opened goal starts with a clean wake-up count")

    print("pausing a goal")
    P = "dddddddd-0000-0000-0000-000000000004"
    last = lambda: sql("select status from goals where session_id='%s' order by id desc limit 1" % P)
    hook(7799, "SessionStart", P, "/tmp/projP", source="startup")
    hook(7799, "UserPromptSubmit", P, "/tmp/projP", prompt="goal: make it better")
    out = hook(7799, "Stop", P, "/tmp/projP", last_assistant_message="First round is finished, here is a summary of what I did so far.")
    ok(out.get("decision") == "block", "before the pause, a stop is sent back to work", out)
    r = op(7799, "goal_pause", {"session": P, "reason": "from the dashboard"})
    ok(r["ok"] and last() == "paused", "goal_pause puts the goal on hold", r)
    out = hook(7799, "Stop", P, "/tmp/projP", last_assistant_message="Second round is finished, here is another summary of what I did.")
    ok(out.get("decision") is None and sql("select status from sessions where id='%s'" % P) == "idle", "a paused goal lets the session stop", out)
    hook(7799, "UserPromptSubmit", P, "/tmp/projP", prompt="what did you change in the last round?")
    hook(7799, "UserPromptSubmit", P, "/tmp/projP", prompt="<task-notification><status>completed</status></task-notification>")
    op(7799, "send", {"to": P, "message": "fyi the staging box is back"})
    ok(last() == "paused", "typing in the session, a finished job or a message do not restart it")
    st = get(7799, "/api/state")
    me = [x for x in st["sessions"] if x["id"] == P][0]
    ok(me["goal"] is None and me["last_goal"]["status"] == "paused", "the dashboard sees it as paused", me.get("last_goal"))
    r = op(7799, "goal_pause", {"session": P})
    ok(r["ok"] and "already" in r["text"], "pausing twice is harmless", r)
    out = hook(7799, "Stop", P, "/tmp/projP", last_assistant_message="Answered the question about the last round of changes.")
    ok("staging box" in out.get("reason", ""), "messages are still delivered while the goal is paused", out)
    hook(7799, "Stop", P, "/tmp/projP", last_assistant_message="Noted that the staging box is back, nothing else to do.")
    r = op(7799, "goal_resume", {"session": P, "reason": "from the dashboard"})
    g = sql("select status || ' ' || nudges || ' ' || (recheck_at is not null) from goals where session_id='%s' order by id desc limit 1" % P)
    ok(r["ok"] and g == "active 0 true", "goal_resume brings it back with a clean count, due for a wake-up at once when idle", (r, g))
    hook(7799, "UserPromptSubmit", P, "/tmp/projP", prompt="[agent-agent] Continue your goal: make it better.")
    out = hook(7799, "Stop", P, "/tmp/projP", last_assistant_message="Third round is finished, here is one more summary of what I did.")
    ok(out.get("decision") == "block", "after the resume it is sent back to work again", out)
    out = hook(7799, "UserPromptSubmit", P, "/tmp/projP", prompt="goal: pause")
    ok(last() == "paused" and "paused" in out.get("hookSpecificOutput", {}).get("additionalContext", "").lower(), "goal: pause typed in the session works", out)
    out = hook(7799, "UserPromptSubmit", P, "/tmp/projP", prompt="goal: resume")
    ok(last() == "active", "goal: resume typed in the session works", out)
    op(7799, "goal_pause", {"session": P})
    r = op(7799, "goal_resume", {"session": B})
    ok(not r["ok"], "resuming a session with no paused goal is refused", r)
    kinds = sql("select string_agg(kind, ',' order by id) from events where session_id='%s' and kind in ('goal_paused','goal_resumed')" % P)
    ok(kinds == "goal_paused,goal_resumed,goal_paused,goal_resumed,goal_paused", "each pause and resume is in the activity log", kinds)
    r = op(7799, "goal_cancel", {"session": P, "reason": "dropped"})
    ok(r["ok"] and last() == "cancelled", "a paused goal can still be dropped", r)
    hook(7799, "UserPromptSubmit", P, "/tmp/projP", prompt="goal: first")
    op(7799, "goal_pause", {"session": P})
    hook(7799, "UserPromptSubmit", P, "/tmp/projP", prompt="goal: second")
    ok(sql("select string_agg(status, ',' order by id) from goals where session_id='%s' and text in ('first','second')" % P) == "replaced,active", "a new goal replaces a paused one")
    op(7799, "goal_cancel", {"session": P})

    print("phone access")
    import http.client
    def raw(host, method, path, body=None, headers=None):
        c = http.client.HTTPConnection(host, 7799, timeout=10)
        h = dict(headers or {})
        if body is not None:
            h["Content-Type"] = "application/json"
        c.request(method, path, json.dumps(body) if body is not None else None, h)
        try:
            r = c.getresponse()
        except (http.client.RemoteDisconnected, TimeoutError):
            sys.exit("  FAIL %s:7799 does not answer. On a Mac this is the firewall, which asks on the screen whether this program may accept incoming connections: click Allow, then run this again" % host)
        data = r.read().decode()
        c.close()
        return r.status, data, r.getheader("Set-Cookie") or "", r.getheader("Location") or ""
    ph = get(7799, "/api/phone")
    ok(not ph["enabled"] and ph["addresses"] == [] and ph["devices"] == [], "off by default: this machine only", ph)
    ok(not post(7799, "/api/phone", {"action": "pair"})["ok"], "no pairing code while it is off")
    ph = post(7799, "/api/phone", {"action": "enable"})
    ok(ph["enabled"] and "AA_ADDR=0.0.0.0:7799" in open(os.path.join(WORK, "home", ".agent-agent", "env")).read(), "turning it on moves the listener and saves it", ph)
    ok(get(7799, "/api/state")["daemon"]["version"] and hook(7799, "PostToolUse", A, proj, tool_name="Bash") is not None, "this machine still reaches it over loopback, hooks included")
    lan = [a["url"] for a in ph["addresses"] if ".local" not in a["url"]]
    if not lan:
        print("  skip  no network address on this machine: the device checks need one")
    else:
        H = lan[0].split("//")[1].split(":")[0]
        ok(raw(H, "GET", "/api/state")[0] == 401, "an unpaired device gets no data")
        st_, _, _, loc = raw(H, "GET", "/")
        ok(st_ == 302 and loc == "/login.html", "…and is sent to the pairing page", (st_, loc))
        ok(raw(H, "GET", "/login.html")[0] == 200 and raw(H, "GET", "/assets/app.css")[0] == 200, "the pairing page and its styles are served")
        ok(raw(H, "POST", "/hook", {"input": {}})[0] == 403 and raw(H, "POST", "/api/phone", {"action": "pair"})[0] == 403 and raw(H, "GET", "/health")[0] == 403, "hooks and device management are never open to the network")
        ok(raw(H, "POST", "/op", {"op": "sessions", "args": {}})[0] == 401, "an unpaired device cannot run operations")
        st_, body, _, _ = raw(H, "POST", "/api/pair", {"code": "123456"})
        ok(st_ == 403 and "No pairing" in body, "no code has been made: pairing is refused", body)
        code = post(7799, "/api/phone", {"action": "pair"})["pair"]["code"]
        wrong = "111111" if code != "111111" else "222222"
        st_, body, _, _ = raw(H, "POST", "/api/pair", {"code": wrong})
        ok(st_ == 403 and "4 tries left" in body, "a wrong code is refused and counted", body)
        st_, body, cookie, _ = raw(H, "POST", "/api/pair", {"code": code})
        ok(st_ == 200 and "aa_device=" in cookie and "HttpOnly" in cookie, "the right code pairs the device", (st_, body))
        ck = {"Cookie": cookie.split(";")[0]}
        ok(raw(H, "GET", "/api/state", headers=ck)[0] == 200 and raw(H, "GET", "/", headers=ck)[0] == 200, "a paired device sees the dashboard")
        ok(raw(H, "POST", "/op", {"op": "sessions", "args": {}}, headers=ck)[0] == 200, "…and can run operations")
        ok(raw(H, "POST", "/op", {"op": "sessions", "args": {}}, headers=dict(ck, Origin="http://evil.example"))[0] == 403, "…but not from another site's page")
        ok(raw(H, "POST", "/hook", {"input": {}}, headers=ck)[0] == 403 and raw(H, "POST", "/api/phone", {"action": "pair"}, headers=ck)[0] == 403, "even paired, it cannot fire hooks or pair other devices")
        ok(raw(H, "POST", "/api/pair", {"code": code})[0] == 403, "a code works once")
        ok(len(token := cookie.split("=")[1].split(";")[0]) == 64 and token not in sql("select token_hash from devices"), "only a hash of the device key is stored")
        devs = get(7799, "/api/phone")["devices"]
        ok(len(devs) == 1, "the device is listed on the computer", devs)
        post(7799, "/api/phone", {"action": "revoke", "id": devs[0]["id"]})
        ok(raw(H, "GET", "/api/state", headers=ck)[0] == 401, "removing it signs it out at once")
        code = post(7799, "/api/phone", {"action": "pair"})["pair"]["code"]
        for i in range(5):
            raw(H, "POST", "/api/pair", {"code": wrong})
        ok(raw(H, "POST", "/api/pair", {"code": code})[0] == 403, "five wrong tries kill the code, even for the right one")
        post(7799, "/api/phone", {"action": "disable"})
        try:
            raw(H, "GET", "/login.html"); refused = False
        except OSError:
            refused = True
        ok(refused and get(7799, "/api/state")["daemon"]["version"], "turned off, the network cannot connect and this machine still can")
    post(7799, "/api/phone", {"action": "disable"})

    print("activity pages")
    sql("insert into events (session_id, kind, detail, created_at) select '%s', case when i %% 2 = 0 then 'nudge' else 'verdict' end, 'page test row ' || i, now() - (i || ' seconds')::interval from generate_series(1, 130) i" % A)
    d = get(7799, "/api/events?q=page+test+row&limit=50")
    ok(d["total"] == 130 and len(d["events"]) == 50 and d["events"][0]["detail"] == "page test row 1", "the first page is the newest fifty of everything that matches", (d["total"], len(d["events"])))
    d = get(7799, "/api/events?q=page+test+row&limit=50&offset=100")
    ok(len(d["events"]) == 30 and d["events"][-1]["detail"] == "page test row 130", "the last page has the rest", len(d["events"]))
    d = get(7799, "/api/events?q=page+test+row&kinds=nudge,wake&limit=50")
    ok(d["total"] == 65 and d["all"] == 130 and d["kinds"] == {"nudge": 65, "verdict": 65} and all(e["kind"] == "nudge" for e in d["events"]), "a kind filter narrows the pages, and each kind is counted for the chips", (d["total"], d["all"], d["kinds"]))
    d = get(7799, "/api/events?q=PROJA&kinds=verdict&limit=5")
    ok(d["total"] >= 65 and get(7799, "/api/events?q=no+such+thing+100%25")["total"] == 0, "the search reads the session name too, in any case, and a % is only a %", d["total"])
    h = get(7799, "/api/eventhist?range=24h&q=page+test+row")
    ok(len(h["buckets"]) == 24 and sum(sum(b["kinds"].values()) for b in h["buckets"]) == 130 and {k for b in h["buckets"] for k in b["kinds"]} == {"nudge", "verdict"},
       "events over time: an hour a column, the same search, every kind counted", [b["kinds"] for b in h["buckets"][-3:]])
    for rng, n in (("7d", 7), ("30d", 30)):
        h = get(7799, "/api/eventhist?range=%s&q=page+test+row" % rng)
        ok(len(h["buckets"]) == n and sum(h["buckets"][-1]["kinds"].values()) + sum(h["buckets"][-2]["kinds"].values()) == 130, rng + ": a day a column, the newest last", len(h["buckets"]))
    ok(sum(sum(b["kinds"].values()) for b in get(7799, "/api/eventhist?q=no+such+thing+100%25")["buckets"]) == 0, "and nothing where nothing matches")
    sql("delete from events where detail like 'page test row %'")

    print("digest and metrics")
    sql("insert into samples (at, session_id, machine, status, has_goal) select date_trunc('minute', now()) - (i || ' minutes')::interval, '%s', 'laptop', case when i %% 3 = 0 then 'idle' else 'busy' end, true from generate_series(1, 240) i" % A)
    r = op(7799, "digest")
    ok(r["ok"] and "stalled" in r["text"] and "proja" in r["text"].lower(), "the digest names what stalled", r["text"])
    print("      " + r["text"].replace("\n", "\n      "))
    m = get(7799, "/api/metrics?range=24h")
    ok(m["totals"]["working_min"] == 160 and m["totals"]["nudges"] >= 4, "metrics count working minutes and nudges", m["totals"])
    ok(len(m["activity"]) >= 48 and any(b["working"] > 0 for b in m["activity"]) and any(b["minutes"] == 0 for b in m["activity"]), "activity has data where there are samples and gaps where there are none")
    ok(m["outcomes"]["stalled"] == 1 and m["outcomes"]["done"] >= 1, "outcomes are counted", m["outcomes"])
    ok(sum(c["working"] for c in m["hours"]) == 160 and all(0 < c["minutes"] <= 60 for c in m["hours"]) and 4 <= len(m["hours"]) <= 5, "the work is counted hour by hour too", m["hours"])
    ok(sum(m["done_times"]) == m["outcomes"]["done"] == sum(m["done_nudges"]) and len(m["done_times"]) == 6, "every finished goal is in one bar of how long it took and of how much pushing", (m["done_times"], m["done_nudges"]))
    ok(any(s["cwd"] and s["agent"] for s in m["sessions"]), "a session's folder and agent come with its numbers", m["sessions"][:2])
    sql("insert into events (session_id, kind, detail, created_at) values ('%s','limited','hit a usage limit, chart test', now()), ('%s','limited','still at its usage limit, chart test', now()), ('%s','stop_failure','chart test', now()), "
        "('%s','wake_failed','chart test', now()), ('chart-test-1','goal_blocked','chart test', now() - interval '45 minutes'), ('chart-test-1','goal_reopened','chart test', now() - interval '25 minutes')" % (A, A, A, A))
    m2 = get(7799, "/api/metrics?range=24h")
    grew = {k: m2["trouble_totals"][k] - m["trouble_totals"][k] for k in m["trouble_totals"]}
    ok(grew == {"limit": 1, "error": 1, "died": 0, "wake": 1, "stalled": 0, "other": 0}, "what got in the way is counted by kind, a limit that is still on only once", grew)
    ok(sum(sum(b["v"].values()) for b in m2["trouble"]) == sum(m2["trouble_totals"].values()) and m2["trouble_totals"]["stalled"] >= 1, "and laid out over time", m2["trouble_totals"])
    ok(m2["asks"]["buckets"][1] == m["asks"]["buckets"][1] + 1 and m2["asks"]["waited_min"] >= m["asks"]["waited_min"] + 19, "a wait for the user is measured from the question to the answer", (m["asks"], m2["asks"]))
    sql("delete from events where detail like '%chart test%'")
    lap = sql("select machine from sessions where id='%s'" % A)
    sql("insert into usage_samples (at, machine, agent, account, win, pct) select now() - (i * 5 || ' minutes')::interval, '%s', 'claude', 'chart@example.com', w, case when w = '5 h' then (i * 7) %% 100 else 40 end "
        "from generate_series(0, 287) i, unnest(array['5 h','7 days']) w" % lap)
    u = get(7799, "/api/usage?range=24h")
    five = [s for s in u["series"] if s["agent"] == "claude" and s["win"] == "5 h"]
    ok(len(five) == 1 and len(five[0]["points"]) >= 287 and not five[0]["peak"] and u["low_at"] == 90, "how full the account in use was: every reading of the last day", (len(u["series"]), u["low_at"]))
    u = get(7799, "/api/usage?range=30d")
    five = [s for s in u["series"] if s["agent"] == "claude" and s["win"] == "5 h"][0]
    week = [s for s in u["series"] if s["agent"] == "claude" and s["win"] == "7 days"][0]
    ok(five["peak"] and len(five["points"]) <= 2 and max(p["pct"] for p in five["points"]) >= 99 and 10 <= len(week["points"]) <= 14, "over a month the 5 hours are each day's highest, the week one reading per two hours", (len(five["points"]), len(week["points"])))
    sql("delete from usage_samples where account='chart@example.com'")
    # last here, because an answer from the human reopens goals
    hook(7799, "UserPromptSubmit", A, proj, prompt="go on")
    op(7799, "send", {"to": "all", "message": "from the human"})
    c = json.dumps(hook(7799, "Stop", A, proj, last_assistant_message="done"))
    ok("from the human" in c and "Act on them" in c, "your own message to all is acted on at once", c)
    tl = get(7799, "/api/timeline?session=%s&days=2" % A)
    work = sum((datetime.fromisoformat(r["to"]) - datetime.fromisoformat(r["from"])).total_seconds() for r in tl["runs"] if r["state"] == "working") / 60
    ok(work == 160 and {r["state"] for r in tl["runs"]} == {"working", "idle_goal"} and len(tl["runs"]) >= 159, "working hours: one run per stretch, adding up to the sampled minutes", (work, len(tl["runs"])))
    ok(get(7799, "/api/timeline?session=nobody")["runs"] == [], "a session with no samples has an empty timeline")
    for rng in ("7d", "30d"):
        ok(len(get(7799, "/api/metrics?range=" + rng)["pushes"]) in (7, 8, 30, 31), rng + " range answers")

    print("sessions in the same folder")
    fold = os.path.join(WORK, "shared"); os.makedirs(fold)
    F1, F2 = "f0000000-0000-0000-0000-00000000000f", "f0000000-0000-0000-0000-0000000000f2"
    # these sessions have no live process, so a watchdog sweep would mark them gone, and no longer
    # folder mates, at any moment: a trigger stands in for the processes they would have
    sql("create function test_here() returns trigger language plpgsql as 'begin new.gone_since := null; return new; end'")
    sql("create trigger test_here before update on sessions for each row when (new.id in ('%s','%s')) execute function test_here()" % (F1, F2))
    ok(sql("select count(*) from pg_trigger where tgname='test_here'") == "1", "the two sessions count as running")
    def ctx_(r): return (r or {}).get("hookSpecificOutput", {}).get("additionalContext", "")
    def cx(ev, **kw):  # the Codex session, its hook run by the shared Codex server
        return ctx_(post(7799, "/hook", {"input": dict(hook_event_name=ev, session_id=F2, cwd=fold, transcript_path="", **kw), "pid": 0, "pane": "", "agent": "codex"}))
    hook(7799, "SessionStart", F1, cwd=fold, source="startup")
    n1 = sql("select name from sessions where id='%s'" % F1)
    c = cx("SessionStart", source="startup")
    n2 = sql("select name from sessions where id='%s'" % F2)
    ok("Working in this same folder: `%s` #%s (Claude Code" % (n1, sql("select num from sessions where id='%s'" % F1)) in c, "a Codex session starting in a folder is told about the Claude Code session there", c[-300:])
    c = ctx_(hook(7799, "PostToolUse", F1, cwd=fold, tool_name="Read", tool_input={}))
    ok("`%s` (Codex) started in your folder" % n2 in c, "…and the Claude Code session hears about it at its next step (no wake-up)", c)
    ctx_(hook(7799, "PostToolUse", F1, cwd=fold, tool_name="Edit", tool_input={"file_path": os.path.join(fold, "train.py")}))
    c = cx("PostToolUse", tool_name="apply_patch", tool_input={"command": "*** Begin Patch\n*** Update File: train.py\n@@\n-a\n+b\n*** End Patch"})
    ok("`%s` (Claude Code, same folder) also changed train.py" % n1 in c, "changing a file the other changed minutes ago warns the one changing it", c)
    c = ctx_(hook(7799, "PostToolUse", F1, cwd=fold, tool_name="Read", tool_input={}))
    ok("`%s` (Codex, same folder) just changed train.py" % n2 in c, "…and tells the other one", c)
    c = cx("PostToolUse", tool_name="apply_patch", tool_input={"command": "*** Begin Patch\n*** Update File: train.py\n*** End Patch"})
    ok("also changed" not in c, "the same clash is not repeated on every change", c)
    c = ctx_(hook(7799, "PostToolUse", F1, cwd=fold, tool_name="Write", tool_input={"file_path": os.path.join(fold, "notes.md")}))
    ok(c == "", "a file only one of them changed says nothing", c)
    cx("UserPromptSubmit", prompt="goal: make training 2x faster")
    c = ctx_(hook(7799, "PostToolUse", F1, cwd=fold, tool_name="Read", tool_input={}))
    ok("is now working on: make training 2x faster" in c, "a goal set in one is passed to the other", c)
    r = op(7799, "whoami", session=F1)
    ok("Same folder: `%s` #%s (Codex" % (n2, sql("select num from sessions where id='%s'" % F2)) in r.get("text", ""), "whoami lists the folder's other sessions", r)
    # a Codex session's tools, on the shared Codex server: no pid, known by its folder
    r = post(7799, "/op", {"op": "send", "pid": 0, "agent": "codex", "cwd": fold, "args": {"to": n1, "message": "take over, my quota is out"}})
    ok(r.get("ok") and sql("select from_session || '|' || from_name from messages where body = 'take over, my quota is out'") == "%s|%s" % (F2, n2), "a message from a Codex session carries its name, not \"user\"", (r, sql("select from_session, from_name from messages where body like 'take over%'")))
    op(7799, "goal_cancel", {"session": F2})

    # the direct line: a question whose answer comes back inside the asker's tool call
    def asking(port, args, session):
        box = {}
        th = threading.Thread(target=lambda: box.update(r=op(port, "ask", args, session=session)))
        th.start()
        time.sleep(1)
        return th, box
    csend = lambda text: post(7799, "/op", {"op": "send", "pid": 0, "agent": "codex", "cwd": fold, "args": {"to": n1, "message": text}})
    th, box = asking(7799, {"to": n2, "message": "Is port 8091 free on the box?", "wait": "20"}, F1)
    c = cx("PostToolUse", tool_name="Read", tool_input={})
    num1 = sql("select num from sessions where id='%s'" % F1)
    ok("ASKS, and holds its turn open for your answer" in c and "8091" in c and "Answer #%s FIRST" % num1 in c and "do not reply" not in c, "a question reaches the other one at its next step, marked as waited for", c)
    r = op(7799, "ask", {"to": n2, "message": "And port 8092?", "wait": "5"}, session=F1)
    ok(not r["ok"] and "One question at a time" in r["text"], "a second question to the same session while the first is open is refused", r)
    # what the other one sends for another reason is not the answer: a card it hands over
    post(7799, "/op", {"op": "task_add", "pid": 0, "agent": "codex", "cwd": fold, "args": {"title": "check the firewall rule", "assign": n1}})
    time.sleep(1)
    ok(th.is_alive(), "a message that is not a reply does not end the wait", box)
    csend("Yes, 8091 is free.")
    th.join(15)
    r = box.get("r", {})
    ok(r.get("ok") and "answers (" in r.get("text", "") and "Yes, 8091 is free." in r.get("text", "") and "firewall" not in r.get("text", ""), "…and the answer comes back in the asker's tool call", r)
    ok("do not settle them silently" in r.get("text", ""), "what the other kind found has to be answered: the asker is told so", r)
    ok(sql("select count(*) from messages a join messages q on q.id=a.answers where q.asked and a.body='Yes, 8091 is free.' and a.delivered_at is not null") == "1", "the answer is on record against its question, and read")
    c = ctx_(hook(7799, "PostToolUse", F1, cwd=fold, tool_name="Read", tool_input={}))
    ok("8091 is free" not in c and "check the firewall rule" in c, "…so it is not delivered a second time, and the other message arrives the usual way", c)
    ok(sql("select count(*) from events where session_id='%s' and kind in ('ask','answer')" % F1) == "2", "asking and the answer are in the asker's log")
    th, box = asking(7799, {"to": "codex", "message": "Which commit is deployed?", "wait": "20"}, F1)
    c = cx("PostToolUse", tool_name="Read", tool_input={})
    ok("Which commit is deployed?" in c, "to=codex reaches the Codex session in the asker's folder", c)
    stop = lambda: post(7799, "/hook", {"input": dict(hook_event_name="Stop", session_id=F2, cwd=fold, transcript_path="", last_assistant_message="Looked at the log."), "pid": 0, "pane": "", "agent": "codex"})
    out = stop()
    ok(out.get("decision") == "block" and "still holds its turn open" in out.get("reason", "") and n1 in out.get("reason", ""), "one that stops without answering is sent back to answer", out)
    ok("holds its turn open" not in stop().get("reason", ""), "…once", "")
    csend("abc1234, since this morning.")
    th.join(15)
    ok("abc1234" in box.get("r", {}).get("text", ""), "…and its answer still arrives in the tool call", box)
    th, box = asking(7799, {"to": n2, "message": "Shall I take the data loader?", "wait": "20"}, F1)
    r = post(7799, "/op", {"op": "ask", "pid": 0, "agent": "codex", "cwd": fold, "args": {"to": n1, "message": "Which one, train or eval?"}})
    th.join(15)
    ok(r.get("ok") and "as your answer" in r.get("text", "") and "Which one, train or eval?" in box.get("r", {}).get("text", ""), "two that ask each other do not wait for each other: the second question is the answer", (r, box))
    cx("PostToolUse", tool_name="Read", tool_input={})
    t0 = time.time()
    r = op(7799, "ask", {"to": n2, "message": "How long does the full run take?", "wait": "5"}, session=F1)
    ok(r["ok"] and "No answer from" in r["text"] and "reaches you as a normal message" in r["text"] and 4 < time.time() - t0 < 12, "with no answer in time the asker is told to carry on", r)
    c = cx("PostToolUse", tool_name="Read", tool_input={})
    ok("How long does the full run take?" in c and "ASKS" not in c, "the question is then an ordinary message", c)
    csend("About two hours.")
    c = ctx_(hook(7799, "PostToolUse", F1, cwd=fold, tool_name="Read", tool_input={}))
    ok("About two hours." in c and sql("select count(*) from messages a join messages q on q.id=a.answers where a.body='About two hours.'") == "1", "…and a late answer arrives as one, still counted as the answer", c)
    ok(not op(7799, "ask", {"to": "all", "message": "anyone?"}, session=F1)["ok"] and not op(7799, "ask", {"to": n1, "message": "me?"}, session=F1)["ok"] and not op(7799, "ask", {"to": n2, "message": "hello"})["ok"],
       "asking everybody, oneself, or from outside a session is refused")
    tools = subprocess.run([BIN, "mcp"], input=json.dumps({"jsonrpc": "2.0", "id": 1, "method": "tools/list"}) + "\n", capture_output=True, text=True, env=envA, timeout=20).stdout
    ok('"name":"ask"' in tools, "ask is one of the tools a session has", tools[:300])
    sql("update sessions set status='ended' where id in ('%s','%s')" % (F1, F2))

    print("a team in one folder: one Claude Code and two Codex sessions, then one more")
    yard = os.path.join(WORK, "yard"); os.makedirs(yard)
    TM = ["f1000000-0000-0000-0000-00000000000%d" % i for i in range(4)]
    names = ["yard-boss", "yard-left", "yard-right", "yard-late"]
    sql("create trigger test_team before update on sessions for each row when (new.id like 'f1000000-%') execute function test_here()")
    def begin(i):
        c = ctx_(post(7799, "/hook", {"input": dict(hook_event_name="SessionStart", session_id=TM[i], cwd=yard, transcript_path="", source="startup"), "pid": 0, "pane": "", "agent": "codex" if i in (1, 2) else "claude"}))
        sql("update sessions set name='%s', named=true, status='idle', created_at=now() - interval '%d minutes' where id='%s'" % (names[i], 50 - i, TM[i]))
        return c
    def step(i):  # what this session is told at its next step
        return ctx_(post(7799, "/hook", {"input": dict(hook_event_name="PostToolUse", session_id=TM[i], cwd=yard, transcript_path="", tool_name="Read", tool_input={}), "pid": 0, "pane": "", "agent": "codex" if i in (1, 2) else "claude"}))
    def rest(*free):  # idle, with nothing on their plate
        sql("update messages set delivered_at=now(), wait_until=null where to_session like 'f1000000-%'")
        sql("update sessions set status=case when id in (%s) then 'idle' else 'busy' end where id like 'f1000000-%%'" % ",".join("'%s'" % TM[i] for i in free))
    top = lambda name, i, **args: op(7799, name, args, session=TM[i])
    begin(0)
    c = begin(1)
    ok("Work as a pair" in c and "leads" not in c, "two sessions are a pair: nobody leads", c[-300:])
    c = begin(2)
    ok("You are 3 sessions in this same folder" in c and "`yard-boss` leads" in c and "Work as a pair" not in c, "from the third on the Claude Code session there longest leads, and the new one is told", c[-900:])
    c = step(0)
    ok("You lead" in c and "assign=codex" in c, "the lead is told it leads, and how to give out work", c)
    ok("`yard-boss` leads" in step(1), "…and the others who does")
    lead = lambda: {x["name"]: x.get("lead", "") for x in get(7799, "/api/state")["sessions"] if x["name"] in names and x.get("lead")}
    ok(lead() == {"yard-boss": "auto"}, "the dashboard knows who leads", lead())
    rest(2)
    r = top("task_add", 0, title="write the loader", assign="codex")
    ok(r["ok"] and "for yard-right" in r["text"], "a card for codex goes to the free one, not to the one at work", r)
    rest(1, 2)
    r = top("task_add", 0, title="write the tests", assign="codex")
    ok(r["ok"] and "for yard-left" in r["text"], "…and the next to the one without a card", r)
    r = top("task_add", 1, title="tidy the docs", assign="claude")
    ok(r["ok"] and "for yard-boss" in r["text"], "claude works the same way", r)
    card = sql("select id from tasks where title='write the tests'")
    top("task_update", 1, id=card, status="blocked", note="no test data")
    ok("yard-left cannot go on with task #%s" % card in step(0), "the one who gave the card is told when it is blocked, with the reason")
    top("task_update", 1, id=card, status="done", note="12 tests, all pass")
    ok("yard-left finished task #%s" % card in step(0), "…and when it is done")
    rest(1, 2)
    box = {}
    th = threading.Thread(target=lambda: box.update(r=top("ask", 0, to="codex", message="Is the loader right?", wait="20")))
    th.start(); time.sleep(1)
    ok(sql("select to_session from messages where body='Is the loader right?'") == TM[1], "a question to codex goes to the one with no open card")
    r = op(7799, "ask", {"to": "codex", "message": "And the cache?", "wait": "5"}, session=TM[0])
    ok(sql("select to_session from messages where body='And the cache?'") == TM[2], "a second one meanwhile goes to the other Codex, not into a refusal", r)
    top("send", 1, to="yard-boss", message="It is.")
    th.join(15)
    ok("yard-left answers" in box.get("r", {}).get("text", "") and "It is." in box["r"]["text"], "the answer names who gave it", box)
    r = post(7799, "/op", {"op": "whoami", "pid": 0, "agent": "codex", "cwd": yard})
    ok(not r["ok"] and "did not say which one" in r["text"], "a Codex tool call that does not say which of two it is gets no name, rather than the wrong one", r)
    r = post(7799, "/op", {"op": "whoami", "pid": 0, "agent": "codex", "cwd": yard, "threads": [TM[2]]})
    ok(r["ok"] and "yard-right" in r["text"], "…and with its thread it is known", r)
    r = top("lead", 1, session="yard-left")
    ok(not r["ok"] and "the user chooses" in r["text"], "a session cannot make itself the lead", r)
    step(1), step(2)
    r = op(7799, "lead", {"session": "yard-right"})
    ok(r["ok"] and lead() == {"yard-right": "you"}, "the user can", (r, lead()))
    ok("You lead" in step(2) and "`yard-right` leads" in step(0), "…and everybody in the folder is told")
    begin(3)
    ok(lead() == {"yard-right": "you"}, "the choice stays when another session starts", lead())
    for i in (0, 1, 3): step(i)
    sql("drop trigger test_team on sessions")  # from here on without the one that closes
    sql("create trigger test_team before update on sessions for each row when (new.id like 'f1000000-%%' and new.id <> '%s') execute function test_here()" % TM[2])
    post(7799, "/hook", {"input": dict(hook_event_name="SessionEnd", session_id=TM[2], cwd=yard, transcript_path="", reason="other"), "pid": 0, "pane": "", "agent": "codex"})
    def hears(i, what, secs=45):  # it ends as soon as it is heard
        got = ""
        for _ in range(secs * 2):
            got += step(i)
            if what in got: break
            time.sleep(0.5)
        return what in got, got
    good, c = hears(1, "`yard-boss` leads in this folder now")
    ok(good, "when the lead closes the others hear who leads now", c)
    good, c = hears(0, "You lead")  # it is told right after the others
    ok(good, "…and the new lead that it is the lead", c)
    post(7799, "/hook", {"input": dict(hook_event_name="SessionEnd", session_id=TM[3], cwd=yard, transcript_path="", reason="prompt_input_exit"), "pid": 0, "pane": "", "agent": "claude"})
    good, c = hears(1, "nobody leads: work together directly")
    ok(good, "with two left they are a pair again, and are told", c)
    ok(not op(7799, "lead", {"session": "yard-right"})["ok"], "a closed session cannot be made the lead")
    r = op(7799, "task_add", {"title": "x", "assign": "partner"})
    ok(not r["ok"] and "partner" in r["text"], "from outside a session a kind of agent is not a recipient", r)
    ok("may have joined already" in op(7799, "codex_start", {"pid": "1"})["text"], "only a Codex terminal that waits for its first message is started")
    sql("drop trigger test_team on sessions"); sql("update sessions set status='ended' where id like 'f1000000-%'")

    print("goals and messages pages")
    V = "99999999-0000-0000-0000-000000000009"
    hook(7799, "SessionStart", V, cwd="/tmp/viewproj", source="startup")
    hook(7799, "UserPromptSubmit", V, cwd="/tmp/viewproj", prompt="goal: ship the first thing")
    hook(7799, "UserPromptSubmit", V, cwd="/tmp/viewproj", prompt="goal: ship the second thing")
    g1, g2 = sql("select string_agg(id::text, ',' order by id) from goals where session_id='%s'" % V).split(",")
    # the first goal ran from 30 h to 3 h ago, when the second was set
    sql("update goals set created_at = now() - interval '30 hours', updated_at = now() - interval '3 hours', status = 'blocked' where id = %s" % g1)
    sql("update goals set created_at = now() - interval '3 hours' where id = %s" % g2)
    sql("delete from events where session_id='%s'" % V)
    sql("insert into samples (at, session_id, machine, status, has_goal) select date_trunc('minute', now()) - (i || ' minutes')::interval, '%s', 'laptop', case when i <= 60 then 'idle' when i <= 150 then 'busy' else 'waiting' end, true from generate_series(1, 300) i" % V)
    sql("insert into events (session_id, kind, detail, created_at) values ('%s', 'nudge', '1/25', now() - interval '100 minutes'), ('%s', 'wake', 'goal', now() - interval '30 minutes'), ('%s', 'verdict', 'continue: more to do', now() - interval '100 minutes'), ('%s', 'nudge', 'before the second goal', now() - interval '4 hours')" % (V, V, V, V))
    gv = get(7799, "/api/goalview?range=24h")
    by = {v["id"]: v for v in gv["goals"]}
    v2, v1 = by.get(int(g2)), by.get(int(g1))
    mins = lambda v, state: round(sum((datetime.fromisoformat(r["to"]) - datetime.fromisoformat(r["from"])).total_seconds() for r in v["runs"] if r["state"] == state) / 60)
    ok(v2 is not None and (v2["working_min"], v2["idle_min"], v2["held_min"]) == (90, 60, 29 if mins(v2, "held") == 29 else 30), "a goal's time since it was set: working, stopped and held up", v2 and (v2["working_min"], v2["idle_min"], v2["held_min"]))
    ok(v2 is not None and mins(v2, "working") == 90 and mins(v2, "idle_goal") == 60 and [m["kind"] for m in v2["marks"]] == ["nudge", "wake"] and (v2["nudges"], v2["wakes"], v2["checks"]) == (1, 1, 1), "its lane has what the session was doing, and each push since the goal was set", v2 and (mins(v2, "working"), v2["marks"], v2["nudges"], v2["wakes"], v2["checks"]))
    ok(v1 is not None and abs((datetime.fromisoformat(v1["to"]) - datetime.fromisoformat(v2["from"])).total_seconds()) < 2 and mins(v1, "held") >= 119 and [m["detail"] for m in v1["marks"]] == ["before the second goal"], "an older goal's lane ends where the session's next goal starts", v1 and (v1["from"], v1["to"], v1["marks"]))
    sql("update goals set status='done', updated_at = now() - interval '2 days', created_at = now() - interval '3 days' where id = %s" % g1)
    gv = get(7799, "/api/goalview?range=24h")
    ok(int(g1) not in {v["id"] for v in gv["goals"]} and int(g1) in {v["id"] for v in get(7799, "/api/goalview?range=7d")["goals"]}, "a goal finished before the window has no lane in it, and has one in a longer window")
    sql("delete from samples where session_id='%s'" % V)
    before = get(7799, "/api/msgstats?days=14")
    name = sql("select name from sessions where id='%s'" % V)
    op(7799, "send", {"to": V, "message": "first"})
    op(7799, "send", {"to": V, "message": "second"})
    sql("update messages set delivered_at = created_at + interval '40 seconds' where id = (select min(id) from messages where to_session='%s')" % V)
    ms = get(7799, "/api/msgstats?days=14")
    pair = [p for p in ms["pairs"] if p["from"] == "you" and p["to"] == name]
    ok(ms["totals"]["messages"] == before["totals"]["messages"] + 2 and ms["totals"]["from_you"] == before["totals"]["from_you"] + 2 and ms["totals"]["unread"] == before["totals"]["unread"] + 1, "message counts: all, from you, not read yet", ms["totals"])
    ok(len(pair) == 1 and pair[0]["n"] == 2 and pair[0]["unread"] == 1 and len(ms["by_day"]) == 14 and ms["by_day"][-1]["you"] >= 2 and ms["totals"]["median_read_sec"] >= 0, "who writes to whom, a bucket for each day, and how long reading took", (pair, len(ms["by_day"]), ms["totals"]))
    ok(len(get(7799, "/api/msgstats?days=30")["by_day"]) == 30 and len(get(7799, "/api/msgstats?days=7")["by_day"]) == 7, "the other ranges answer")
    other = sql("select name from sessions where id='%s'" % A)
    sql("insert into messages (from_session, from_name, to_session, body, delivered_at) values ('%s', '%s', '%s', 'there', now()), ('%s', '%s', '%s', 'back', now())" % (V, name, A, A, other, V))
    line = "/api/messages?from=%s&to=%s" % (name, other)
    both = get(7799, line + "&both=1")
    ok(other and (get(7799, line)["total"], both["total"], get(7799, "/api/messages?from=%s&both=1" % name)["total"]) == (1, 2, 1) and [m["body"] for m in both["messages"]] == ["back", "there"], "a line between two names can be read both ways", both)
    sql("delete from messages where body in ('there', 'back') and (from_session='%s' or from_session='%s')" % (V, A))
    sql("delete from messages where to_session='%s'" % V)
    op(7799, "goal_cancel", {"session": V})
    hook(7799, "SessionEnd", V, cwd="/tmp/viewproj")
    r = post(7799, "/api/settings", {"AA_DIGEST_AT": "25:99"})
    ok(not r["ok"], "a bad digest time is refused", r)
    r = post(7799, "/api/settings", {"AA_TELEGRAM_CHAT": "999"})
    ok(get(7799, "/api/state")["telegram"]["paired"] and "999" not in open(os.path.join(WORK, "home", ".agent-agent", "env")).read(), "the chat cannot be set from the dashboard, only by pairing")

    print("waking at the right time, with the right words")
    if not shutil.which("tmux"):
        print("  skip (no tmux to type into)")
    else:
        # a third supervisor whose judge is a stand-in, and "sessions" that are a process called
        # claude in a tmux pane, so the watchdog's own typing is what is checked
        fakebin, procdir, tmuxdir = (os.path.join(WORK, d) for d in ("fakebin", "proc", "tmux"))
        for d in (fakebin, procdir, tmuxdir):
            os.makedirs(d)
        shutil.copy(os.path.join(HERE, "fake_judge.py"), os.path.join(fakebin, "claude"))
        shutil.copy(os.path.join(WORK, "sshbin", "cswap"), fakebin)
        os.symlink(shutil.which("sleep"), os.path.join(procdir, "claude"))  # a copy of a system binary is killed on macOS
        JLOG = os.path.join(WORK, "judge.log")
        tenv = dict(os.environ, TMUX_TMPDIR=tmuxdir)
        tenv.pop("TMUX", None)
        def tm(*a):
            return subprocess.run(["tmux"] + list(a), env=tenv, capture_output=True, text=True).stdout
        base.pop("TMUX", None)
        start("smart", 7796, {"AA_JUDGE": "claude", "AA_PAIR_READ": "1h", "AA_TICK": "1s", "AA_IDLE_WAKE": "4s", "AA_RECHECK": "10m", "AA_WAKE_MAX": "2h",
                              "PATH": fakebin + os.pathsep + os.environ["PATH"], "TMUX_TMPDIR": tmuxdir, "AA_JUDGE_LOG": JLOG,
                              "AA_CODEX_LOG": os.path.join(WORK, "codex.log")})
        time.sleep(2.5)
        made = [0]
        def session(last=""):
            """A live session: its id, pane and transcript. `last` is the newest message in the transcript."""
            made[0] += 1
            n = made[0]
            sid = "77777777-0000-0000-0000-%012d" % n
            tm("new-session", "-d", "-s", "w%d" % n, "-x", "250", "-y", "50", "cat")
            pane = tm("list-panes", "-t", "w%d" % n, "-F", "#{pane_id}").strip()
            proc = subprocess.Popen([os.path.join(procdir, "claude"), "900"])
            procs.append(proc)
            tr = os.path.join(WORK, "w%d.jsonl" % n)
            open(tr, "w").write(json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": last}]}}) + "\n")
            def h(ev, **kw):
                inp = dict(hook_event_name=ev, session_id=sid, cwd="/tmp/w%d" % n, transcript_path=tr, **kw)
                return post(7796, "/hook", {"input": inp, "pid": proc.pid, "pane": pane})
            h("SessionStart", source="startup")
            return sid, pane, h
        def screen(pane):
            return " ".join(tm("capture-pane", "-p", "-J", "-t", pane).split())
        def typed(pane, needle, secs=15):
            end = time.time() + secs
            while time.time() < end:
                if needle in screen(pane):
                    return True
                time.sleep(0.5)
            return False
        def goal(sid):
            return sql("select status || '|' || coalesce(round(extract(epoch from recheck_at - now()) / 60)::text, '-') || '|' || wake_msg from goals where session_id='%s' order by id desc limit 1" % sid).split("|", 2)
        def events(sid, kind):
            return sql("select detail from events where session_id='%s' and kind='%s' order by id" % (sid, kind))

        # 0. terminal tabs are named only when the user asks
        W0, p0, h0 = session()
        def wname(p, want, secs=5):
            end, got = time.time() + secs, tm("display-message", "-p", "-t", p, "#{window_name}").strip()
            while time.time() < end:
                got = tm("display-message", "-p", "-t", p, "#{window_name}").strip()
                if got == want:
                    return got
                time.sleep(0.3)
            return got
        n0 = sql("select name from sessions where id='%s'" % W0)
        ok(wname(p0, n0, 3) != n0, "a starting session's terminal keeps its own name", (wname(p0, n0, 0), n0))
        r = op(7796, "rename", {"session": W0, "name": "tab-check", "terminal": "true"})
        ok(r["ok"] and "tab-check" in r["text"] and wname(p0, "tab-check") == "tab-check", "renaming it from the dashboard renames its tab", (r, wname(p0, "tab-check", 0)))
        tm("rename-window", "-t", p0, "zsh")
        r = op(7796, "terminal_title", {"session": "all"})
        ok(r["ok"] and wname(p0, "tab-check") == "tab-check", "Name terminals names them all again", r)
        r = op(7796, "rename", {"session": W0, "name": "two words"})
        ok(not r["ok"], "a name must be one word", r)

        # 0b. a question that a rule answers
        op(7796, "rule_add", {"text": "Do what you recommend, no need to ask."})
        rgo = sql("select max(id) from rules")
        Wq, pq, hq = session()
        out = hq("Stop", last_assistant_message="[[GO]] Both work. I recommend the second. Should I switch to it?")
        ok(out.get("decision") == "block" and "Their rule %s answers it" % rgo in out["reason"] and "switch to the second" in out["reason"], "a session that asks what a rule answers is told to go ahead", out)
        ok(sql("select status from sessions where id='%s'" % Wq) == "busy" and "rule %s" % rgo in events(Wq, "rule_go"), "it counts as working, and the log says why", events(Wq, "rule_go"))
        out = hq("Stop", last_assistant_message="[[GO]] Should I switch to it?")
        ok(out.get("decision") is None and sql("select status from sessions where id='%s'" % Wq) == "idle", "asking again after that is left to the user", out)
        hq("UserPromptSubmit", prompt="what else is there?")
        n = open(JLOG).read().count("=====")
        out = hq("Stop", last_assistant_message="Done, and pushed.")
        ok(out.get("decision") is None and open(JLOG).read().count("=====") == n, "a message that asks nothing costs no call", out)
        out = hq("Stop", last_assistant_message="May I delete the old bucket?")
        ok(out.get("decision") is None and open(JLOG).read().count("=====") == n + 1, "a question no rule answers stays the user's", out)
        hq("UserPromptSubmit", prompt="and now?")
        ok(hq("Stop", last_assistant_message="[[BOOM]] Should I?").get("decision") is None, "so does one the check failed on")
        hq("UserPromptSubmit", prompt="and the old points?")
        out = hq("Stop", last_assistant_message="[[GO]] All answered. I haven't started on the second one yet. It still comes first.")
        ok(out.get("decision") == "block" and "still to do: switch to the second" in out["reason"], "a session that names its next step and stops is told to do it", out)
        out = hq("Stop", last_assistant_message="[[GO]] I haven't started on it yet.")
        ok(out.get("decision") is None, "only once per prompt", out)
        hq("UserPromptSubmit", prompt="goal: switch to the second")
        n = open(JLOG).read().count("ONE AGENT STOPPED")
        hq("Stop", last_assistant_message="[[GO]] I haven't started on it yet.")
        ok(open(JLOG).read().count("ONE AGENT STOPPED") == n, "with a goal, the goal's own check decides")
        hq("UserPromptSubmit", prompt="goal: off")
        op(7796, "rule_remove", {"id": rgo})

        # 1. a job with an ETA: left alone until then, then told what it was waiting for
        W1, p1, h1 = session()
        h1("UserPromptSubmit", prompt="goal: beat 8.1 WER on the test set")
        out = h1("Stop", last_assistant_message="[[ETA2H]] Training started on box 1023, about two hours. Waiting for it.")
        st_, mins, msg = goal(W1)
        ok(out.get("decision") is None and st_ == "active" and 118 <= int(mins) <= 121, "a session waiting on a two-hour job is checked in two hours, not in ten minutes", (out, st_, mins))
        ok(msg == "The training run you started on box 1023 should be finished: read the eval and push the model if it beats 8.1.", "what it will be told is kept with the goal", msg)
        ok("in 2 h (its own estimate)" in events(W1, "wake_planned"), "the plan is in the activity log", events(W1, "wake_planned"))
        me = [x for x in get(7796, "/api/state")["sessions"] if x["id"] == W1][0]
        ok(me["goal"]["wake_msg"] == msg and me["goal"]["recheck_at"], "the dashboard is given the time and the message", me["goal"])
        prompt1 = open(JLOG).read()
        ok("The time now is " in prompt1 and "It just stopped." in prompt1 and '"wake_in"' in prompt1, "the judge is told the time and asked how long to wait")
        time.sleep(7)  # well past the 4 s idle limit
        ok("[agent-agent]" not in screen(p1) and events(W1, "wake") == "", "until then it is not typed into at all", screen(p1))
        sql("update goals set recheck_at = now() - interval '1 second' where session_id='%s' and status='active'" % W1)
        ok(typed(p1, "since you stopped to wait. The training run you started on box 1023 should be finished: read the eval"), "when the time comes it is told what it was waiting for", screen(p1))
        ok("Continue your goal" not in screen(p1) and "beat 8.1 WER on the test set" not in screen(p1), "…and not the goal text all over again", screen(p1))
        time.sleep(1)  # the text is on screen a moment before the event is written
        ok(events(W1, "wake").startswith("check back: The training run"), "the wake-up in the activity log says what was typed", events(W1, "wake"))
        h1("UserPromptSubmit", prompt="[agent-agent] It is 12:44, 2 h since you stopped to wait. The training run you started on box 1023 should be finished.")
        ok(sql("select wakes from sessions where id='%s'" % W1) == "0", "a wake-up it answers is not counted against it")
        open(JLOG, "w").close()
        h1("Stop", last_assistant_message="[[ETA9H]] It is at epoch 3 of 30, nine more hours. Waiting.")
        st_, mins, msg = goal(W1)
        ok(st_ == "active" and 118 <= int(mins) <= 121 and msg.startswith("Check that the training run is still alive"), "a nine-hour wait is cut to the ceiling, with a new message", (st_, mins, msg))
        ok("THE LAST WAKE-UP IT WAS SENT" in open(JLOG).read() and "should be finished: read the eval" in open(JLOG).read(), "the judge sees the last wake-up, so it does not repeat it")
        op(7796, "goal_cancel", {"session": W1})

        # 2. no estimate: the fixed interval, but still not the goal text
        W2, p2, h2 = session()
        h2("UserPromptSubmit", prompt="goal: ship the new build to staging")
        h2("Stop", last_assistant_message="[[NOETA]] Started the deploy. Waiting for the rollout.")
        st_, mins, msg = goal(W2)
        ok(st_ == "active" and 9 <= int(mins) <= 10 and msg == "You stopped to wait: a deploy is rolling out. Check on it now and carry on from the result.", "with nothing to estimate from, the usual interval is used", (st_, mins, msg))
        op(7796, "goal_cancel", {"session": W2})

        # 3. it ended on a question for the human: told, and never woken
        W3, p3, h3 = session()
        h3("UserPromptSubmit", prompt="goal: deploy the service")
        h3("Stop", last_assistant_message="[[ASK]] Which region should I deploy to, ap-southeast-1 or us-east-1?")
        time.sleep(7)
        ok(goal(W3)[0] == "blocked" and "[agent-agent]" not in screen(p3) and events(W3, "wake") == "", "a session that asked you a question is not woken", (goal(W3), screen(p3)))

        # 4. idle and never checked (interrupted): read first, then told its next step
        W4, p4, h4 = session("[[HALF]] Ran the first half of the tests, 3 fail.")
        h4("UserPromptSubmit", prompt="goal: all the tests pass")
        open(JLOG, "w").close()
        h4("Notification", notification_type="idle_prompt", message="Claude is waiting for your input")
        ok(typed(p4, "and your goal is not done: only half of the tests were run. Next step: run the other half of the tests and fix what fails"), "an idle, unchecked session is read and told its next step", screen(p4))
        time.sleep(1)
        ok("has sat at its prompt since" in open(JLOG).read() and "Continue your goal" not in screen(p4), "…by the judge, who is told it has been sitting idle", screen(p4))
        ok(sql("select wakes from sessions where id='%s'" % W4) == "1" and events(W4, "verdict") == "continue: only half of the tests were run.", "that wake-up counts until it is answered", events(W4, "verdict"))
        op(7796, "goal_cancel", {"session": W4})

        # 5. the model call fails: the old fixed line
        W5, p5, h5 = session("[[BOOM]] Half way through the refactor.")
        h5("UserPromptSubmit", prompt="goal: finish the refactor")
        h5("Notification", notification_type="idle_prompt", message="Claude is waiting for your input")
        ok(typed(p5, "Continue your goal: finish the refactor. Check on anything you were waiting for"), "when the judge cannot be reached, the fixed wake-up is used", screen(p5))
        ok(events(W5, "judge_error") != "", "…and the failure is logged", events(W5, "judge_error"))
        op(7796, "goal_cancel", {"session": W5})

        # which model does the checking: one for all, or a session's own
        W7, p7, h7 = session()
        h7("UserPromptSubmit", prompt="goal: tidy the repo")
        def judged_by():
            open(JLOG, "w").close()
            h7("Stop", last_assistant_message="Tidied half of it.")
            return open(JLOG).read().split("\n", 1)[0]
        ok(judged_by() == "MODEL haiku", "a session is checked by the default model", judged_by())
        r = op(7796, "judge_model", {"session": W7, "model": "sonnet"})
        me = [x for x in get(7796, "/api/state")["sessions"] if x["id"] == W7][0]
        ok(r["ok"] and me["judge_model"] == "sonnet" and judged_by() == "MODEL sonnet", "a session can be given its own model", (r, me["judge_model"]))
        r = op(7796, "judge_model", {"session": W7, "model": "rm -rf /"})
        ok(not r["ok"], "something that is not a model name is refused", r)
        r = op(7796, "judge_model", {"session": "all", "model": "opus"})
        time.sleep(1.5)
        me = [x for x in get(7796, "/api/state")["sessions"] if x["id"] == W7][0]
        ok(r["ok"] and "1 that had a model of their own" in r["text"] and me["judge_model"] == "" and get(7796, "/api/state")["settings"]["AA_JUDGE_MODEL"] == "opus", "choosing one for all applies to every session, the ones with their own included", (r, me["judge_model"]))
        ok(judged_by() == "MODEL opus", "…and is what they are checked by from then on", judged_by())
        op(7796, "judge_model", {"session": W7, "model": "fable"})
        r = op(7796, "judge_model", {"session": W7, "model": "default"})
        ok(r["ok"] and judged_by() == "MODEL opus", "a session can go back to the default", r)
        op(7796, "judge_model", {"session": "all", "model": "haiku"})
        op(7796, "goal_cancel", {"session": W7})

        # a message written out by the model from a note: a draft, never sent from here
        W8, p8, h8 = session("Should I train on box 1021 or 1022?")
        sent = sql("select count(*) from messages")
        open(JLOG, "w").close()
        r = op(7796, "message_draft", {"to": W8, "note": "use 1022, 1021 is taken"})
        d = json.loads(r["text"]) if r["ok"] else {}
        seen = open(JLOG).read()
        ok(d.get("message") == "Written out: use 1022, 1021 is taken" and d.get("why"), "a note is written out as a message for one session", r)
        ok(seen.startswith("MODEL sonnet") and "Should I train on box 1021 or 1022?" in seen and "use 1022, 1021 is taken" in seen, "…by the model for suggestions, shown where the session left off", seen[:400])
        ok(sql("select count(*) from messages") == sent and "not sent yet" in events(W8, "message_drafted"), "…and nothing is sent by writing it", events(W8, "message_drafted"))
        open(JLOG, "w").close()
        r = op(7796, "message_draft", {"to": "all", "note": ""})
        d = json.loads(r["text"]) if r["ok"] else {}
        ok(r["ok"] and d.get("message") == "" and "few words" in d.get("why", "") and open(JLOG).read() == "", "with no note there is nothing to write for everyone, and no model call is made", r)
        r = op(7796, "message_draft", {"to": "all", "note": "gpu 3 is mine today"})
        ok(r["ok"] and json.loads(r["text"])["message"] == "Written out: gpu 3 is mine today" and "live sessions." in open(JLOG).read(), "a note is written out for every session too", r)
        r = op(7796, "message_draft", {"to": W8, "note": "[[BOOM]]"})
        ok(not r["ok"] and "did not write it" in r["text"], "when the model fails, it says so", r)

        # 6. switched off: fixed interval, fixed line
        r = post(7796, "/api/settings", {"AA_WAKE_MAX": "10s"})
        ok(not r["ok"], "a ceiling under a minute is refused", r)
        r = post(7796, "/api/settings", {"AA_SMART_WAKE": "0"})
        time.sleep(2.5)
        ok(r["ok"] and get(7796, "/api/state")["settings"]["AA_SMART_WAKE"] == "0", "it can be switched off in the settings", r)
        W6, p6, h6 = session()
        h6("UserPromptSubmit", prompt="goal: train the small model")
        h6("Stop", last_assistant_message="[[ETA2H]] Training started, about two hours. Waiting for it.")
        st_, mins, msg = goal(W6)
        ok(st_ == "active" and 9 <= int(mins) <= 10 and msg == "", "switched off, a waiting session is checked at the fixed interval", (st_, mins, msg))
        sql("update goals set recheck_at = now() - interval '1 second' where session_id='%s' and status='active'" % W6)
        ok(typed(p6, "Continue your goal: train the small model. Check on anything you were waiting for"), "…and woken with the fixed line", screen(p6))
        op(7796, "goal_cancel", {"session": W6})
        post(7796, "/api/settings", {"AA_SMART_WAKE": "1"})

        print("codex sessions")
        # Codex runs hooks from its shared server (pid 0 here); a "codex" process in a tmux pane,
        # started in the session's folder, is its terminal. A stand-in `codex` CLI records `queue`.
        CLOG = os.path.join(WORK, "codex.log")
        shutil.copy(os.path.join(HERE, "fake_codex.py"), os.path.join(fakebin, "codex"))
        os.symlink(shutil.which("sleep"), os.path.join(procdir, "codex"))
        cx1, cx2 = os.path.join(WORK, "cx1"), os.path.join(WORK, "cx2")
        os.makedirs(cx1); os.makedirs(cx2)
        tm("new-session", "-d", "-s", "cx", "-c", cx1, "-x", "250", "-y", "50", os.path.join(procdir, "codex") + " 900")
        cpane = tm("list-panes", "-t", "cx", "-F", "#{pane_id}").strip()
        cpid = int(tm("list-panes", "-t", "cx", "-F", "#{pane_pid}").strip())
        def rollout(name, prompt, answer):
            path = os.path.join(WORK, "rollout-2026-12-18T10-00-00-%s.jsonl" % name)
            lines = [{"type": "session_meta", "payload": {"id": name, "cwd": "/x"}},
                     {"type": "response_item", "payload": {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "<environment_context>\n<cwd>/x</cwd>"}]}},
                     {"type": "response_item", "payload": {"type": "message", "role": "user", "content": [{"type": "input_text", "text": prompt}]}},
                     {"type": "response_item", "payload": {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": answer}]}},
                     {"type": "event_msg", "payload": {"type": "task_complete", "last_agent_message": answer}}]
            open(path, "w").write("\n".join(json.dumps(l) for l in lines) + "\n")
            return path
        def ch(sid, cwd, tr, ev, **kw):
            inp = dict(hook_event_name=ev, session_id=sid, cwd=cwd, transcript_path=tr, model="gpt", permission_mode="default", **kw)
            return post(7796, "/hook", {"input": inp, "pid": 0, "pane": "", "agent": "codex"})
        C1, C2 = "01a28896-0000-7000-8000-000000000001", "01a28896-0000-7000-8000-000000000002"
        t1 = rollout(C1, "port the encoder to the new codec", "Ported half of it.")
        out = ch(C1, cx1, t1, "SessionStart", source="startup")
        row = sql("select agent || '|' || pid || '|' || host from sessions where id='%s'" % C1)
        ok(row == "codex|%d|tmux" % cpid, "a Codex session reported by its shared server is matched to its terminal by folder", (row, cpid))
        ok("agent-agent" in json.dumps(out) and "additionalContext" in json.dumps(out), "and is told about agent-agent the way Claude Code is", out)
        me = [x for x in get(7796, "/api/state")["sessions"] if x["id"] == C1][0]
        ok(me["agent"] == "codex", "the dashboard knows it is Codex", me.get("agent"))
        ch(C1, cx1, t1, "UserPromptSubmit", prompt="goal: port the encoder to the new codec", turn_id="t1")
        out = ch(C1, cx1, t1, "Stop", stop_hook_active=False, last_assistant_message="[[HALF]] Ported half of it.", turn_id="t1")
        ok(out.get("decision") == "block" and "other half" in out.get("reason", ""), "its goal is checked when it stops, and it is sent back to work", out)
        r = op(7796, "wake", {"to": C1, "text": "[agent-agent] codex wake test"})
        ok(r["ok"] and typed(cpane, "codex wake test"), "a wake-up is typed into its terminal", (r, screen(cpane)))
        ch(C1, cx1, t1, "PermissionRequest", tool_name="Bash", tool_input={"command": "rm -rf build"}, turn_id="t2")
        ok(sql("select status from sessions where id='%s'" % C1) == "waiting", "a permission request marks it as waiting on you", sql("select status from sessions where id='%s'" % C1))
        sug = op(7796, "goal_suggest", {"session": C1})
        ok("port the encoder" in open(JLOG).read().split("=====")[-2], "its Codex transcript is read for the history (what was typed)", sug)

        t2 = rollout(C2, "write the release notes", "Drafted them.")
        ch(C2, cx2, t2, "SessionStart", source="startup")
        ok(sql("select pid from sessions where id='%s'" % C2) == "0", "a Codex session with no terminal in its folder has none", sql("select pid from sessions where id='%s'" % C2))
        open(CLOG, "w").close()
        r = op(7796, "wake", {"to": C2, "text": "[agent-agent] queued wake"})
        calls = [json.loads(l) for l in open(CLOG) if l.strip()]
        ok(r["ok"] and calls and calls[-1] == ["queue", "--thread", C2, "--message", "[agent-agent] queued wake", "--resume"], "…so it is woken through `codex queue … --resume`", (r, calls))

        # MCP from the shared server: a "codex app-server" process starts `agent-agent mcp` in the session's folder
        srv = os.path.join(procdir, "codex-srv"); os.makedirs(srv)
        os.symlink("/bin/bash", os.path.join(srv, "codex"))
        req = '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami","arguments":{}}}'
        for _ in range(4):  # it has no process, so the watchdog may call it gone at any moment, also between these two
            ch(C2, cx2, t2, "UserPromptSubmit", prompt="who am I")
            mout = subprocess.run([os.path.join(srv, "codex"), "-c", "cd %s && printf '%%s\\n' '%s' | %s mcp; true" % (cx2, req, BIN), "app-server"],
                                  capture_output=True, text=True, env=dict(base, AA_ADDR="127.0.0.1:7796"), timeout=30).stdout
            if "doesn't know this session yet" not in mout: break
        name2 = sql("select name from sessions where id='%s'" % C2)
        ok(name2 and name2 in mout and '"isError":false' in mout, "its MCP tools know which session is calling, by folder", (mout, name2))
        # a one-off `codex exec` in the same folder, newer than the terminal's session
        CE = "01a28896-0000-7000-8000-0000000000ee"
        te = os.path.join(WORK, "rollout-exec.jsonl")
        with open(te, "w") as f:
            f.write(json.dumps({"type": "session_meta", "payload": {"id": CE, "cwd": cx2, "source": "exec"}}) + "\n")
        ch(CE, cx2, te, "SessionStart", source="startup")
        def asks(meta):
            r = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"_meta": meta, "name": "whoami", "arguments": {}}})
            return subprocess.run([os.path.join(srv, "codex"), "-c", "cd %s && printf '%%s\\n' '%s' | %s mcp; true" % (cx2, r, BIN), "app-server"],
                                  capture_output=True, text=True, env=dict(base, AA_ADDR="127.0.0.1:7796"), timeout=30).stdout
        namee = sql("select name from sessions where id='%s'" % CE)
        a, b = asks({"threadId": C2, "sessionId": C2}), asks({"threadId": CE})
        ok("`%s`" % name2 in a.split("Same folder")[0] and "`%s`" % namee in b.split("Same folder")[0], "two Codex sessions in one folder are told apart by the thread that calls", (a, b))
        a = asks({"threadId": "01a28896-0000-7000-8000-0000000000ff"})
        ok('"isError":true' in a and "know this session yet" in a, "a thread nobody knows is not taken for another one in the folder", a)
        a = asks({"threadId": "01a28896-0000-7000-8000-0000000000fe", "sessionId": C2})
        ok("`%s`" % name2 in a.split("Same folder")[0], "a subagent's thread counts as its session", a)
        ch(CE, cx2, te, "SessionEnd", reason="other")
        ok(sql("select status from sessions where id='%s'" % CE) == "ended", "a one-off codex exec is over as soon as it ends", sql("select status from sessions where id='%s'" % CE))
        r = op(7796, "send", {"to": "#" + sql("select num from sessions where id='%s'" % CE), "message": "are you there"})
        ok(r["ok"] and "has closed" in r["text"] and name2 in r["text"], "writing to it says that it has closed, and who runs there now", r)
        sql("delete from messages where body='are you there'")

        print("history: tokens read from a transcript")
        TK, tkp, tkh = session()
        ttr = os.path.join(WORK, "w%d.jsonl" % made[0])
        use = lambda mid, i, o: json.dumps({"type": "assistant", "isSidechain": False, "message": {"id": mid, "model": "claude-test", "usage": {"input_tokens": i, "cache_read_input_tokens": 1000, "cache_creation_input_tokens": 50, "output_tokens": o}, "content": []}}) + "\n"
        with open(ttr, "a") as f:
            f.write(use("m1", 10, 5) + use("m1", 10, 5) + use("m2", 20, 7))  # one message is written as several lines
        seen = lambda: sql("select input || '|' || cached || '|' || cache_write || '|' || output || '|' || ctx from token_samples where session_id='%s' order by at desc limit 1" % TK)
        for _ in range(100):
            if seen():
                break
            time.sleep(0.25)
        ok(seen() == "30|2000|100|12|1070", "what a session used is read from its transcript, each message once, with the size of its context", seen())
        with open(ttr, "a") as f:
            f.write(use("m3", 5, 3))
        for _ in range(100):
            if seen().startswith("35|"):
                break
            time.sleep(0.25)
        hs = get(7796, "/api/history?range=24h")
        mine = [x for x in hs["tokens"]["sessions"] if x["id"] == TK]
        ok(seen() == "35|3000|150|15|1055" and mine and (mine[0]["input"], mine[0]["output"], mine[0]["agent"]) == (35, 15, "claude") and sum(b["claude"]["output"] for b in hs["tokens"]["buckets"]) >= 15
           and [c["peak_tokens"] in (1055, 1070) for c in hs["context"]["sessions"] if c["id"] == TK] == [True], "only the new lines are read the next time, and the history adds it up by session and by hour", (seen(), mine))

        print("the direct line: waking for a question, and a partner without a terminal")
        # the base setting wakes for messages after ten hours: a question does not wait for that
        Q1, qp1, qh1 = session()
        Q2, qp2, qh2 = session()
        qh1("Stop", last_assistant_message="Done for now."); qh2("UserPromptSubmit", prompt="go on")
        time.sleep(2.5)
        box = {}
        th = threading.Thread(target=lambda: box.update(r=op(7796, "ask", {"to": sql("select name from sessions where id='%s'" % Q1), "message": "Is the index built?", "wait": "20"}, session=Q2)))
        th.start()
        ok(typed(qp1, "[agent-agent] You have 1 new message(s)", 10), "an idle session is woken for a question within seconds, not after AA_MSG_WAKE", screen(qp1))
        c = (qh1("UserPromptSubmit", prompt="[agent-agent] You have 1 new message(s). Read them and act on them.").get("hookSpecificOutput") or {}).get("additionalContext", "")
        ok("Is the index built?" in c and "ASKS" in c, "…and reads it as one", c)
        op(7796, "send", {"to": sql("select name from sessions where id='%s'" % Q2), "message": "Built an hour ago."}, session=Q1)
        th.join(15)
        ok("Built an hour ago." in box.get("r", {}).get("text", ""), "its answer is handed to the one that asked", box)

        pdir = os.path.realpath(os.path.join(WORK, "pairdir")); os.makedirs(pdir)
        P1 = "88888888-0000-0000-0000-000000000001"
        pproc = subprocess.Popen([os.path.join(procdir, "claude"), "900"]); procs.append(pproc)
        def ph(ev, **kw):
            r = post(7796, "/hook", {"input": dict(hook_event_name=ev, session_id=P1, cwd=pdir, transcript_path="", **kw), "pid": pproc.pid, "pane": ""})
            return (r.get("hookSpecificOutput") or {}).get("additionalContext", "")
        c = ph("SessionStart", source="startup", permission_mode="acceptEdits")
        ok("ask to=codex reaches the Codex session in your folder, and starts one in the background when none is open" in c, "a starting session is told how to reach a partner", c[:600])
        execs = lambda: [json.loads(l) for l in open(CLOG).read().splitlines() if json.loads(l)[:1] == ["exec"]]
        r = op(7796, "ask", {"to": "codex", "message": "Review train.py.\nIs the loss right?"}, session=P1)
        ok(r["ok"] and "Your Codex partner answers" in r["text"] and "PARTNER new: Is the loss right?" in r["text"], "with no Codex session in the folder, one is started and its answer comes back", r)
        e = execs()[-1]
        ok("resume" not in e and 'sandbox_mode="workspace-write"' in e and "--dangerously-bypass-approvals-and-sandbox" not in e, "it may change files when its asker may, and no more", e)
        prow = sql("select s.name, s.agent, s.status, s.cwd from partners p join sessions s on s.id=p.session_id where p.cwd='%s'" % pdir).split("|")
        ok(len(prow) == 4 and prow[0].endswith("-codex-partner") and prow[1:3] == ["codex", "ended"], "the partner is a session of its own, named as one, and over between questions", prow)
        ok(sql("select count(*) from messages q join messages a on a.answers=q.id where q.from_session='%s' and q.asked and q.delivered_at is not null and a.to_session='%s' and a.delivered_at is not null" % (P1, P1)) == "1", "the question and the answer are messages between the two")
        r = op(7796, "ask", {"to": "codex", "message": "And the learning rate?"}, session=P1)
        e = execs()[-1]
        ok(r["ok"] and "PARTNER again: And the learning rate?" in r["text"] and e[:2] == ["exec", "resume"] and e[2] == sql("select session_id from partners where cwd='%s'" % pdir), "the next question carries on in the same conversation", (r, e))
        ok("PARTNER" not in ph("PostToolUse", tool_name="Read", tool_input={}), "answers that came back in the tool call are not delivered again")
        pnum = sql("select s.num from partners p join sessions s on s.id=p.session_id where p.cwd='%s'" % pdir)
        r = op(7796, "ask", {"to": "#" + pnum, "message": "Asked by number?"}, session=P1)
        ok(r["ok"] and "PARTNER again: Asked by number?" in r["text"], "a partner asked by its number is asked the same way, one question at a time", r)
        ok('mcp_servers.agent-agent.env.AA_PARTNER="1"' in execs()[-1], "a partner is told that it is one, so that it starts no partner of its own", execs()[-1])
        mcp = subprocess.Popen([BIN, "mcp"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, env=dict(base, AA_ADDR="127.0.0.1:7796", AA_PARTNER="1"))
        mcp.stdin.write(json.dumps({"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "ask", "arguments": {"to": "codex", "message": "nested", "_partner": ""}}}) + "\n")
        mcp.stdin.flush()  # an ask answers while the session's other calls go on: its tools must stay open for the answer
        got = {}
        rd = threading.Thread(target=lambda: got.update(line=mcp.stdout.readline()), daemon=True)
        rd.start(); rd.join(20); mcp.kill()
        ok('"isError":true' in got.get("line", ""), "…and its own ask is refused", got)
        r = op(7796, "ask", {"to": "codex", "message": "Run the long test, take your time.", "wait": "5"}, session=P1)
        ok(r["ok"] and "still working on it" in r["text"] and "PARTNER" not in r["text"], "a partner that needs longer than the asker waits is left to finish", r)
        end, c = time.time() + 20, ""
        while time.time() < end and "PARTNER" not in c:
            time.sleep(1)
            c = ph("PostToolUse", tool_name="Read", tool_input={})
        ok("PARTNER again: Run the long test, take your time." in c, "…and its answer then arrives as a message", c)
        os.makedirs(os.path.join(WORK, "home", ".codex"), exist_ok=True)
        before = len(execs())
        r = op(7796, "ask", {"to": "codex", "message": "Look when it is too busy."}, session=P1)
        e = execs()[before:]
        ok(r["ok"] and "PARTNER again: " in r["text"] and "Carry on from where you stopped" in r["text"] and "429" not in r["text"].split("PARTNER")[0] and len(e) == 2 and e[0][2] == e[1][2],
           "a partner refused with 429 Too Many Requests goes on in the same conversation, and the asker gets its answer", (r, e))
        ok("429 Too Many Requests" in events(P1, "limited"), "…and the wait is on record", events(P1, "limited"))
        open(os.path.join(WORK, "home", ".codex", "gone-" + sql("select session_id from partners where cwd='%s'" % pdir)), "w").close()
        r = op(7796, "ask", {"to": "codex", "message": "Still there?"}, session=P1)
        ok(r["ok"] and "PARTNER new: Still there?" in r["text"] and sql("select count(*) from partners where cwd='%s'" % pdir) == "1", "a conversation that is gone is replaced by a new one", r)
        ph("PostToolUse", tool_name="Read", tool_input={}, permission_mode="default")
        op(7796, "ask", {"to": "partner", "message": "Only look."}, session=P1)
        ok('sandbox_mode="read-only"' in execs()[-1], "the partner of a session that asks before it edits may only read", execs()[-1])
        sql("delete from messages where from_session='%s' or to_session='%s'" % (P1, P1))  # the later checks count what Claude and Codex wrote each other

        # `codex resume` in the same terminal: the old terminal closes (SessionEnd), a new codex
        # starts in the folder, and the new one says nothing until its first prompt
        tm("kill-session", "-t", "cx")
        ch(C1, cx1, t1, "SessionEnd", reason="other")
        time.sleep(0.5)
        tm("new-session", "-d", "-s", "cxb", "-c", cx1, "-x", "250", "-y", "50", os.path.join(procdir, "codex") + " 900")
        bpid = int(tm("list-panes", "-t", "cxb", "-F", "#{pane_pid}").strip())
        end = time.time() + 10
        while time.time() < end and sql("select pid || '|' || (gone_since is null) from sessions where id='%s'" % C1) != "%d|true" % bpid:
            time.sleep(0.5)
        ok(sql("select pid || '|' || (gone_since is null) from sessions where id='%s'" % C1) == "%d|true" % bpid, "a Codex session reopened in its folder (codex resume) gets its new terminal back", sql("select pid, gone_since, last_event from sessions where id='%s'" % C1))
        C3 = "01a28896-0000-7000-8000-000000000003"
        ch(C3, cx1, rollout(C3, "something new", "ok"), "SessionStart", source="startup")
        ok(sql("select pid from sessions where id='%s'" % C3) == str(bpid) and sql("select pid from sessions where id='%s'" % C1) == "0", "…unless a new conversation starts there: the new one takes the terminal", sql("select id, pid from sessions where cwd='%s'" % cx1))
        ok(sql("select name from sessions where id='%s'" % C3).endswith("-codex") or sql("select name from sessions where id='%s'" % C3).startswith("cx1-codex"), "Codex sessions are named <folder>-codex", sql("select name from sessions where id='%s'" % C3))

        # a new Codex terminal says nothing until its first prompt: listed as pending by folder
        cx5 = os.path.join(WORK, "cx5"); os.makedirs(cx5)
        tm("new-session", "-d", "-s", "cx5", "-c", cx5, "-x", "250", "-y", "50", os.path.join(procdir, "codex") + " 900")
        ppid5 = int(tm("list-panes", "-t", "cx5", "-F", "#{pane_pid}").strip())
        def pend5():
            return [p for p in get(7796, "/api/state").get("pending", []) if p["pid"] == ppid5]
        end = time.time() + 10
        while time.time() < end and not pend5():
            time.sleep(0.5)
        pd = pend5()
        ok(pd and os.path.realpath(pd[0]["cwd"]) == os.path.realpath(cx5) and pd[0]["agent"] == "codex", "a Codex terminal before its first prompt is listed as pending, by its folder", get(7796, "/api/state").get("pending"))
        r = {}
        for _ in range(20):  # opening its terminal looks like typing for a moment
            r = op(7796, "codex_start", {"pid": str(ppid5)})
            if r["ok"]: break
            time.sleep(1)
        time.sleep(0.5)
        ok(r["ok"] and "You are connected to the other sessions now" in tm("capture-pane", "-p", "-J", "-t", "cx5"), "Start it types a first message into that terminal", (r, tm("capture-pane", "-p", "-t", "cx5")[:300]))
        ok(not op(7796, "codex_start", {"pid": "1"})["ok"], "…and into no other")
        C5 = "01a28896-0000-7000-8000-000000000005"
        ch(C5, cx5, rollout(C5, "first prompt", "ok"), "SessionStart", source="startup")
        ok(sql("select pid from sessions where id='%s'" % C5) == str(ppid5) and not pend5(), "…and becomes a session at its first prompt", (sql("select pid from sessions where id='%s'" % C5), pend5()))

        # `codex resume <id>` of a session that was already given up: the id in its command says which it is
        ch(C5, cx5, "", "SessionEnd", reason="other")
        sql("update sessions set status='dead', last_seen=now() where id='%s'" % C5)
        tm("kill-session", "-t", "cx5")
        time.sleep(1.2)
        tm("new-session", "-d", "-s", "cx5", "-c", cx5, "-x", "250", "-y", "50", "exec %s -c 'sleep 900; true' resume %s" % (os.path.join(srv, "codex"), C5))
        rpid = int(tm("list-panes", "-t", "cx5", "-F", "#{pane_pid}").strip())
        end = time.time() + 10
        while time.time() < end and sql("select pid from sessions where id='%s'" % C5) != str(rpid):
            time.sleep(0.5)
        ok(sql("select pid || '|' || status || '|' || (gone_since is null) from sessions where id='%s'" % C5) == "%d|idle|true" % rpid and not [p for p in get(7796, "/api/state")["pending"] if p["pid"] == rpid], "a session that was given up is live again as soon as a terminal is opened on it by its id", (sql("select pid, status, gone_since, last_event from sessions where id='%s'" % C5), rpid, get(7796, "/api/state")["pending"]))

        # after a restart of the computer: Codex says nothing until its next prompt, and by folder alone another session got this terminal
        sql("update sessions set pid=%d where id='%s'" % (rpid, C3))
        sql("update sessions set status='restoring', pid=0, last_event='Stop', gone_since=now()-interval '5 minutes' where id='%s'" % C5)
        want5 = lambda: sql("select pid || '|' || status || '|' || (gone_since is null) from sessions where id='%s'" % C5) == "%d|idle|true" % rpid
        end = time.time() + 15
        while time.time() < end and not want5():
            time.sleep(0.5)
        ok(want5() and sql("select pid from sessions where id='%s'" % C3) != str(rpid), "a Codex session reopened after a restart gets the terminal that names it, whoever held it", sql("select id, pid, status, gone_since from sessions where id in ('%s','%s')" % (C3, C5)))

        # Codex's server goes away and a new one has the conversation open: the terminal, there all along, connected again
        t5 = sql("select transcript from sessions where id='%s'" % C5)
        time.sleep(2.5)  # a terminal opened within two seconds of the end counts as opened after it
        ch(C5, cx5, "", "SessionEnd", reason="other")
        time.sleep(3)
        end = time.time() + 20  # on a busy computer the next look at the terminals takes a while
        while time.time() < end and not any(p["pid"] == rpid for p in get(7796, "/api/state")["pending"]):
            time.sleep(0.5)
        ok(sql("select pid from sessions where id='%s'" % C5) == "0" and any(p["pid"] == rpid for p in get(7796, "/api/state")["pending"]), "a terminal whose conversation closed is not taken for a live session", (sql("select pid, last_event from sessions where id='%s'" % C5), get(7796, "/api/state")["pending"]))
        fake_srv = subprocess.Popen([os.path.join(srv, "codex"), "-c", "exec 3< '%s'; sleep 900; true" % t5, "app-server"]); procs.append(fake_srv)
        end = time.time() + 10
        while time.time() < end and sql("select pid from sessions where id='%s'" % C5) != str(rpid):
            time.sleep(0.5)
        ok(t5 and sql("select pid from sessions where id='%s'" % C5) == str(rpid), "…until a new Codex server has it open again", (t5, sql("select pid, last_event from sessions where id='%s'" % C5)))

        ch(C2, cx2, t2, "SessionEnd", reason="other")
        ok(sql("select pid || '|' || (gone_since is not null) from sessions where id='%s'" % C2) == "0|true", "SessionEnd lets go of the terminal and leaves the rest to the watchdog", sql("select pid, gone_since from sessions where id='%s'" % C2))

        print("usage limits")
        # its own supervisor, with resuming on, and a stand-in cswap (the account in use has room)
        lbin = os.path.join(WORK, "limbin"); os.makedirs(lbin)
        with open(os.path.join(lbin, "cswap"), "w") as f:
            f.write("#!/bin/sh\necho '{\"accounts\":[{\"number\":1,\"active\":true,\"usableAt\":null,\"usage\":{\"fiveHour\":{\"pct\":5},\"sevenDay\":{\"pct\":10}}}]}'\n")
        os.chmod(os.path.join(lbin, "cswap"), 0o755)
        start("limits", 7795, {"AA_AUTO_RESUME": "1", "AA_TICK": "1s", "PATH": lbin + os.pathsep + fakebin + os.pathsep + os.environ["PATH"], "TMUX_TMPDIR": tmuxdir})
        time.sleep(2.5)
        def lh(sid, cwd, tr, pid, pane, ev, agent="", **kw):
            inp = dict(hook_event_name=ev, session_id=sid, cwd=cwd, transcript_path=tr, **kw)
            return post(7795, "/hook", {"input": inp, "pid": pid, "pane": pane, "agent": agent})
        # 1. Codex hit its limit two hours ago, "try again at" five minutes ago: resumed now,
        #    not tomorrow (the time is read as of when the message was written)
        cx4 = os.path.join(WORK, "cx4"); os.makedirs(cx4)
        tm("new-session", "-d", "-s", "cx4", "-c", cx4, "-x", "250", "-y", "50", os.path.join(procdir, "codex") + " 900")
        lpane = tm("list-panes", "-t", "cx4", "-F", "#{pane_id}").strip()
        C4 = "01a28896-0000-7000-8000-000000000004"
        t4 = rollout(C4, "train the vocoder", "Started.")
        at = datetime.now() - timedelta(minutes=5)
        with open(t4, "a") as f:
            f.write(json.dumps({"timestamp": (datetime.now(timezone.utc) - timedelta(hours=2)).strftime("%Y-%m-%dT%H:%M:%S.000Z"), "type": "event_msg", "payload": {"type": "task_complete", "last_agent_message": None,
                "error": {"message": "You\u2019ve hit your usage limit. Visit https://chatgpt.com/settings/usage or try again at %s." % at.strftime("%I:%M %p").lstrip("0"), "codex_error_info": "usage_limit_exceeded"}}}) + "\n")
        lh(C4, cx4, t4, 0, "", "SessionStart", agent="codex", source="startup", model="gpt", permission_mode="default")
        ok(typed(lpane, "update", 20), "a Codex session whose limit has reset is resumed (it is typed into)", (screen(lpane), events(C4, "limited"), events(C4, "resumed")))
        end = time.time() + 5
        while time.time() < end and not events(C4, "resumed"):
            time.sleep(0.3)
        ok("usage limit should have reset" in events(C4, "resumed") and "tomorrow" not in events(C4, "limited"), "…as soon as the reset it was given has passed", (events(C4, "limited"), events(C4, "resumed")))
        # Codex refused with 429, an hour ago: too many requests at once, over in a minute
        cx9 = os.path.join(WORK, "cx429"); os.makedirs(cx9)
        tm("new-session", "-d", "-s", "cx429", "-c", cx9, "-x", "250", "-y", "50", os.path.join(procdir, "codex") + " 900")
        bpane = tm("list-panes", "-t", "cx429", "-F", "#{pane_id}").strip()
        C9 = "01a28896-0000-7000-8000-000000000429"
        t9 = rollout(C9, "clean the clips", "Started.")
        def refused(ago):
            at = datetime.now(timezone.utc) - ago
            with open(t9, "a") as f:
                f.write(json.dumps({"timestamp": at.strftime("%Y-%m-%dT%H:%M:%S.000Z"), "type": "event_msg", "payload": {"type": "task_complete", "last_agent_message": None,
                    "error": {"message": "exceeded retry limit, last status: 429 Too Many Requests, request id: 0a1b. Try again at %s UTC." % (at + timedelta(seconds=59)).strftime("%Y-%m-%d %H:%M:%S"),
                              "codex_error_info": {"response_too_many_failed_attempts": {"http_status_code": 429}}}}}) + "\n")
        refused(timedelta(hours=1))
        lh(C9, cx9, t9, 0, "", "SessionStart", agent="codex", source="startup", model="gpt", permission_mode="default")
        ok(typed(bpane, "Carry on from where you stopped", 20), "a Codex session refused with 429 Too Many Requests is told to carry on", (screen(bpane), events(C9, "limited"), events(C9, "resumed")))
        with open(t9, "a") as f:
            f.write(json.dumps({"type": "event_msg", "payload": {"type": "task_started"}}) + "\n")
        parked = lambda: sql("select coalesce(limited_by || '|' || round(extract(epoch from limited_until - now()) / 60), '') from sessions where id='%s'" % C9)
        end = time.time() + 15
        while time.time() < end and parked() != "":
            time.sleep(0.5)
        ok(parked() == "", "…and is no longer parked once its new turn has started", parked())
        refused(timedelta(0))
        end = time.time() + 15
        while time.time() < end and parked() == "":
            time.sleep(0.5)
        ok(parked() in ("too_many_requests|2", "too_many_requests|3"), "refused again right after, it waits longer than the minute it was given", parked())
        me = [x for x in get(7795, "/api/state")["sessions"] if x["id"] == C9][0]
        ok(me.get("limited_by") == "too_many_requests", "the dashboard can tell it from a usage limit", me)
        ok(events(C9, "resumed").count("typed") == 1 and sql("select count(*) from notifications where session_id='%s' and kind='limited'" % C9) == "0", "it was told once, and you are not notified for something that passes by itself", events(C9, "resumed"))
        # 2. Claude's weekly limit names the day: parked until then, and nothing typed meanwhile
        tm("new-session", "-d", "-s", "wk", "-x", "250", "-y", "50", "cat")
        wpane = tm("list-panes", "-t", "wk", "-F", "#{pane_id}").strip()
        wproc = subprocess.Popen([os.path.join(procdir, "claude"), "900"]); procs.append(wproc)
        WK = "77777777-0000-0000-0000-0000000000ee"
        day = datetime.now() + timedelta(days=3)
        wtr = os.path.join(WORK, "wk.jsonl")
        open(wtr, "w").write(json.dumps({"type": "assistant", "timestamp": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000Z"), "isApiErrorMessage": True, "error": "rate_limit",
            "message": {"content": [{"type": "text", "text": "You've hit your weekly limit \u00b7 resets %s %d at 2pm (Asia/Kuala_Lumpur)" % (day.strftime("%b"), day.day)}]}}) + "\n")
        lh(WK, "/tmp/wk", wtr, wproc.pid, wpane, "SessionStart", source="startup")
        end = time.time() + 10
        while time.time() < end and not events(WK, "limited"):
            time.sleep(0.5)
        until = sql("select to_char(limited_until at time zone 'Asia/Kuala_Lumpur', 'YYYY-MM-DD HH24:MI') from sessions where id='%s'" % WK)
        ok(until == day.strftime("%Y-%m-%d") + " 14:01", "a weekly limit is parked until the day and time it names, in its time zone", (until, events(WK, "limited")))
        time.sleep(3)
        ok("update" not in screen(wpane) and events(WK, "resumed") == "", "…and nothing is typed into it before then", (screen(wpane), events(WK, "resumed")))

        print("who follows the rules")
        op(7796, "rule_add", {"text": "Always push."})
        rid = sql("select max(id) from rules")
        FOLLOW, BREAK, LAZY = ("77777777-0000-0000-0000-0000000000%s" % x for x in ("d1", "d2", "d3"))
        def did(sid, *lines):
            now = datetime.now(timezone.utc) + timedelta(seconds=1)
            tr = os.path.join(WORK, sid[-2:] + ".jsonl")
            with open(tr, "a") as f:
                f.write(json.dumps({"type": "assistant", "timestamp": "2020-01-01T00:00:00.000Z", "message": {"content": [{"type": "text", "text": "OLD WORK, before the rule"}]}}, separators=(",", ":")) + "\n")
                for c in lines:
                    f.write(json.dumps({"type": "assistant", "timestamp": now.strftime("%Y-%m-%dT%H:%M:%S.000Z"), "message": {"content": [{"type": "tool_use", "name": "Bash", "input": {"command": c}}]}}, separators=(",", ":")) + "\n")
            post(7796, "/hook", {"input": dict(hook_event_name="SessionStart", session_id=sid, cwd="/tmp/" + sid[-2:], transcript_path=tr, source="startup"), "pid": 0, "pane": ""})
        did(FOLLOW, "git commit -m x && git push"); did(BREAK, "echo left it uncommitted"); did(LAZY)
        asked = open(JLOG).read().count("THE RULES:")
        for sid in (FOLLOW, BREAK, LAZY):
            r = op(7796, "rules_check", {"session": sid})
        def verdicts():
            return {c["session_id"]: c["verdict"] for c in get(7796, "/api/state")["rule_checks"] if str(c["rule_id"]) == rid}
        end = time.time() + 15
        while time.time() < end and not {FOLLOW, BREAK, LAZY} <= set(verdicts()):
            time.sleep(0.3)
        v = verdicts()
        ok(r["ok"] and (v.get(FOLLOW), v.get(BREAK), v.get(LAZY)) == ("followed", "broken", "none"), "what a session did is read against the rules", v)
        log = open(JLOG).read()
        ok(log.count("THE RULES:") - asked == 2, "a session that did nothing since needs no model", log.count("THE RULES:") - asked)
        ok("OLD WORK" not in log, "what it did before the rule was made is not held against it")
        ok("rule %s: read in its log" % rid in events(BREAK, "rule_broken") and events(FOLLOW, "rule_broken") == "", "a broken rule is in the activity log", events(BREAK, "rule_broken"))
        told = lambda sid: sql("select count(*) from messages where to_session='%s' and from_name='agent-agent' and body like '%%did not follow rule %s%%'" % (sid, rid))
        ok((told(BREAK), told(FOLLOW)) == ("1", "0"), "and the session is told to put it right", (told(BREAK), told(FOLLOW)))
        ok("This agent is Claude Code. No other agent is in its folder." in log, "the check knows who shares the folder")
        did(BREAK, "echo still left it uncommitted")
        was = sql("select at from rule_checks where session_id='%s'" % BREAK)
        op(7796, "rules_check", {"session": BREAK})
        end = time.time() + 15
        while time.time() < end and sql("select at from rule_checks where session_id='%s'" % BREAK) == was:
            time.sleep(0.3)
        ok(verdicts().get(BREAK) == "broken" and told(BREAK) == "1", "once, not at every check", (verdicts(), told(BREAK)))
        op(7796, "rule_set", {"id": rid, "text": "Never push."})
        ok(verdicts() == {}, "a rule that changed has to be checked again", verdicts())
        op(7796, "rule_remove", {"id": rid})

        print("Claude Code and Codex on each other's work")
        CL, CX, CX2 = "77777777-0000-0000-0000-0000000000e1", "01a28896-0000-7000-8000-0000000000e2", "01a28896-0000-7000-8000-0000000000e3"
        duo = subprocess.Popen([os.path.join(procdir, "claude"), "900"]); procs.append(duo) # only a running session is reminded of anything
        for sid, agent, pid in ((CL, "", duo.pid), (CX, "codex", 0), (CX2, "codex", 0)):
            post(7796, "/hook", {"input": dict(hook_event_name="SessionStart", session_id=sid, cwd="/tmp/duo", transcript_path="", source="startup"), "pid": pid, "pane": "", "agent": agent})
        def wrote(a, b, body, ago="5 hours", fyi="false"):
            return sql("insert into messages (from_session, from_name, to_session, body, created_at, delivered_at, fyi) values ('%s', 'x', '%s', '%s', now() - interval '%s', now(), %s) returning id" % (a, b, body, ago, fyi)).split()[0]
        pairs = lambda: get(7796, "/api/pairs")
        def until(want, secs=30):
            end = time.time() + secs
            while time.time() < end:
                x = pairs()
                if want(x):
                    return x
                time.sleep(0.3)
            return pairs()
        wrote(CL, CX2, "hello"); wrote(CX2, CL, "[[POINT]] nobody reads two messages")
        m1 = wrote(CX, CL, "[[POINT]] the totals are counted twice"); m2 = wrote(CL, CX, "[[FIXED]] you are right")
        wrote(CL, CX, "[[POINT]] your clip list is old [[TEST]]"); wrote(CX, CL, "[[POINT]] a note", fyi="true"); m4 = wrote(CX, CL, "[[POINT]] seed is not set")
        x = until(lambda x: x["points"] and not x["busy"])
        P = {p["what"]: p for p in x["points"]}
        ok(set(P) == {"the totals are counted twice", "your clip list is old [[TEST]]", "seed is not set"}, "a pair that has gone quiet is read by itself; a note, two lines of talk and what no message bears out are left out", x)
        p = P.get("the totals are counted twice", {})
        ok((p.get("by"), p.get("outcome"), p.get("checked"), p.get("changed"), str(p.get("msg")), str(p.get("reply"))) == ("codex", "right", True, "fixed it", m1, m2), "a point says who raised it, whether it was right and what changed", p)
        ok(P.get("seed is not set", {}).get("outcome") == "open" and [(t["who"], t["passed"], t["total"]) for t in x["tests"]] == [("codex", 3, 4)], "one without an answer stays open; hidden checks are counted", x)
        ok([(q["claude"], q["codex"], q["messages"], q["unread"]) for q in x["pairs"] if q["claude"] == CL] == [(CL, CX, 4, 0)], "the pair and how much of it was read", x["pairs"])
        r = op(7796, "pairs_read")
        ok(r["ok"] and "read already" in r["text"], "nothing new: no model is asked", r)
        reminded = lambda: sql("select count(*) || ' ' || coalesce(string_agg(body, ' '), '') from messages where to_session='%s' and from_name='agent-agent' and body like 'Codex raised%%'" % CL)
        end = time.time() + 20
        while time.time() < end and reminded().startswith("0"):
            time.sleep(0.3)
        m5 = wrote(CL, CX, "[[FIXED]] seed set [[REFUSE]]", ago="1 minute")
        time.sleep(6)
        ok(pairs()["points"] == x["points"] or P["seed is not set"]["outcome"] == "open", "it is not read again within the hour")
        r = op(7796, "pairs_read"); y = until(lambda y: not y["busy"] and all(q["unread"] == 0 for q in y["pairs"]))
        s = [p for p in y["points"] if p["what"] == "seed is not set"]
        ok(r["ok"] and len(y["points"]) == 3 and s[0]["outcome"] == "right" and str(s[0]["reply"]) == m5, "Read now reads the rest, and a later answer settles an open point", (r, y["points"]))
        ok([m["body"] for m in get(7796, "/api/pairmsg?id=%s&id=%s" % (m1, m2))] == ["[[POINT]] the totals are counted twice", "[[FIXED]] you are right"], "the messages of a point can be read")
        ok([(f["kind"], f["by"], f["what"], str(f["msg"])) for f in y["friction"] if f["claude"] == CL] == [("refused", "claude", "will not release it", m5)], "a flat refusal is friction", y["friction"])
        ok(reminded().startswith("1 ") and "seed is not set" in reminded() and "clip list" not in reminded() and "agent-agent points answer" in reminded(), "what Codex found and Claude never answered is put to Claude once", reminded())
        r = op(7796, "points", session=CX)
        ok(r["ok"] and "your clip list is old" in r["text"] and "seed" not in r["text"], "a session can list what is open about its own work", r)
        pid = str(next(p["id"] for p in y["points"] if p["what"].startswith("your clip list")))
        r = op(7796, "points", {"ids": pid, "result": "wrong", "text": "no"}, session=CL)
        ok(not r["ok"], "whoever raised a point cannot settle it", r)
        r = op(7796, "points", {"ids": pid, "result": "fixed"}, session=CX)
        ok(not r["ok"] and "what changed" in r["text"], "fixed needs a word on what changed", r)
        one = lambda: next(p for p in pairs()["points"] if str(p["id"]) == pid)
        r = op(7796, "points", {"ids": pid, "result": "later", "text": "after the new recording"}, session=CX)
        ok(r["ok"] and (one()["outcome"], one()["note"]) == ("later", "after the new recording"), "later is an answer too", (r, one()))
        r = op(7796, "points", {"ids": "#%s, 999999" % pid, "result": "fixed", "text": "list made again"}, session=CX)
        ok(r["ok"] and "other 1" in r["text"] and (one()["outcome"], one()["changed"], one()["note"]) == ("right", "list made again", ""), "and can become fixed", (r, one()))
        r = post(7796, "/hook", {"input": dict(hook_event_name="PostToolUse", session_id=CL, cwd="/tmp/duo", tool_name="Read", tool_input={}), "pid": 0, "pane": "", "agent": ""})
        ok("settled what you raised" in json.dumps(r) and "list made again" in json.dumps(r) and sql("select count(*) from messages where from_session='%s' and body like '%%settled what%%'" % CX) == "0", "the one who raised it is told in passing", r)
        ok(not op(7796, "points", {"ids": pid, "result": "wrong", "text": "no"}, session=CX)["ok"], "a settled point stays settled")
        wrote(CX, CL, "a new look", ago="0 seconds"); sql("update messages set delivered_at=null where from_session='%s' and body='a new look'" % CX)
        r = json.dumps(post(7796, "/hook", {"input": dict(hook_event_name="PostToolUse", session_id=CL, cwd="/tmp/duo", tool_name="Read", tool_input={}), "pid": 0, "pane": "", "agent": ""}))
        ok("a new look" in r and "do not settle them silently" in r, "what Codex sends Claude asks for word back", r)
        for sid, tool, inp, agent in ((CL, "Edit", {"file_path": "/tmp/duo/a.py"}, ""), (CX, "apply_patch", {"command": "*** Begin Patch\n*** Update File: a.py\n@@\n-a\n+b\n*** End Patch"}, "codex")):
            post(7796, "/hook", {"input": dict(hook_event_name="PostToolUse", session_id=sid, cwd="/tmp/duo", tool_name=tool, tool_input=inp), "pid": 0, "pane": "", "agent": agent})
        op(7796, "claim", {"resource": "gpu-duo:1"}, session=CL); op(7796, "claim", {"resource": "gpu-duo:1", "queue": "true"}, session=CX)
        ok(sorted((f["kind"], f["by"], f["what"]) for f in pairs()["friction"] if f["claude"] == CL and f["codex"] == CX) == [("file", "codex", "a.py"), ("refused", "claude", "will not release it"), ("wait", "codex", "gpu-duo:1")], "a file both changed and a wait for the other's claim are friction", pairs()["friction"])

        print("clearing storage")
        home, tmproot = base["HOME"], base["AA_CLAUDE_TMP"]
        vers = os.path.join(home, ".local/share/claude/versions"); os.makedirs(vers); os.makedirs(os.path.join(home, ".local/bin"), exist_ok=True)
        def blob(path, days=9):
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "wb") as f:
                f.write(os.urandom(3 << 20))
            os.utime(path, (time.time() - days * 86400,) * 2)
        blob(vers + "/1.0.1"); blob(vers + "/1.0.2"); blob(vers + "/1.0.3")
        os.symlink(vers + "/1.0.3", os.path.join(home, ".local/bin/claude"))
        blob(tmproot + "/111111111111/scratchpad/old"); blob(tmproot + "/222222222222/scratchpad/new", 0); blob(tmproot + "/333333333333/scratchpad/used")
        with open(sql("select transcript from sessions where id='%s'" % FOLLOW), "a") as f:
            f.write('{"type":"user","message":{"role":"user","content":"look in %s/s/333333333333/scratchpad"}}\n' % tmproot)
        held = open(vers + "/1.0.2", "rb")  # a version that still runs
        desk = os.path.join(home, "Library/Application Support/Claude"); blob(desk + "/vm_bundles/claudevm.bundle/sessiondata.img")
        def stored(q="", want=lambda x: x["known"] and not x["measuring"] and not x["busy"]):
            for _ in range(60):
                x = get(7796, "/api/storage" + q); q = ""
                if want(x):
                    return x
                time.sleep(0.25)
            return x
        x = stored(); ids = {i["id"]: i["bytes"] for i in x["items"]}
        ok(set(ids) == {"claude-versions", "claude-temp", "claude-vm"} and all(3e6 < b < 4e6 for b in ids.values()), "what nobody needs is found and measured", x)
        ok(not op(7796, "storage_clear", {"what": "everything"})["ok"] and len(os.listdir(vers)) == 3, "an unknown name clears nothing")
        r = op(7796, "storage_clear", {"what": "claude-versions"}); x = stored()
        ok(r["ok"] and sorted(os.listdir(vers)) == ["1.0.2", "1.0.3"] and len(os.listdir(tmproot)) == 3, "one kind is cleared; the current version and the running one stay", (r, x, os.listdir(vers)))
        r = op(7796, "storage_clear", {"what": "all"}); x = stored()
        ok(sorted(os.listdir(tmproot)) == ["222222222222", "333333333333"], "folders used lately or by a running session stay", os.listdir(tmproot))
        ok(x["last"].startswith("Freed 3 MB") and not x["failed"], "it says what that freed", x)
        ok([i["id"] for i in x["items"]] == ["claude-vm"] and os.path.exists(desk + "/vm_bundles"), "the Claude app's virtual machine is not part of Clear all", x)
        app = open(desk + "/config.json", "w")  # the app is running
        r = op(7796, "storage_clear", {"what": "claude-vm"}); x = stored()
        ok(os.path.exists(desk + "/vm_bundles") and x["items"][0]["bytes"] == 0 and "quit it first" in x["items"][0]["why"], "…it stays while the app is running", (r, x))
        app.close()
        r = op(7796, "storage_clear", {"what": "claude-vm"}); x = stored()
        ok(r["ok"] and x["items"] == [] and x["last"].startswith("Freed 3 MB") and os.listdir(desk) == ["config.json"], "…and is deleted by its own button, with nothing else of the app", (r, x, os.listdir(desk)))
        held.close()

        print("a message from Codex is signed by Codex")
        CX = "77777777-0000-0000-0000-0000000000c9"
        post(7796, "/hook", {"input": dict(hook_event_name="SessionStart", session_id=CX, cwd="/tmp/cx", transcript_path="", source="startup"), "pid": 0, "pane": "", "agent": "codex"})
        post(7796, "/hook", {"input": dict(hook_event_name="PostToolUse", session_id=CX, cwd="/tmp/cx/results/round1", transcript_path="", tool_name="Bash", tool_input={}), "pid": 0, "pane": "", "agent": "codex"})
        r = post(7796, "/op", {"op": "send", "agent": "codex", "cwd": "/tmp/cx", "args": {"to": FOLLOW, "message": "from a subfolder"}})
        ok(r["ok"] and sql("select from_session from messages where body='from a subfolder'") == CX, "it is known while its commands run in a subfolder", r)
        r = post(7796, "/op", {"op": "send", "agent": "codex", "cwd": "/tmp/cxother", "args": {"to": FOLLOW, "message": "x"}})
        ok(not r["ok"], "…but not from a folder that only starts the same", r)
        CY = "77777777-0000-0000-0000-0000000000ca"
        post(7796, "/hook", {"input": dict(hook_event_name="SessionStart", session_id=CY, cwd="/tmp/cx/other", transcript_path="", source="startup"), "pid": 0, "pane": "", "agent": "codex"})
        for _ in range(4):  # neither has a terminal, so a sweep in between counts one as closed: they report in again
            for sid, at in ((CX, "/tmp/cx/results/round1"), (CY, "/tmp/cx/other")):
                post(7796, "/hook", {"input": dict(hook_event_name="PostToolUse", session_id=sid, cwd=at, transcript_path="", tool_name="Bash", tool_input={}), "pid": 0, "pane": "", "agent": "codex"})
            r = post(7796, "/op", {"op": "send", "agent": "codex", "cwd": "/tmp/cx", "args": {"to": FOLLOW, "message": "x"}})
            if not r["ok"]:
                break
        ok(not r["ok"], "…nor when two sessions work below it: that would be a guess", r)
        cenv = dict(base, AA_ADDR="127.0.0.1:7796", CODEX_THREAD_ID=CX)
        # its own parent, so that the program running these tests is not taken for the sender
        subprocess.run(["/bin/sh", "-c", '(%s send %s "by command" > %s/cli.log 2>&1 &) ; sleep 2' % (BIN, FOLLOW, WORK)], env=cenv)
        ok(sql("select from_session from messages where body='by command'") == CX, "a message Codex sends with the command is not the user's", (sql("select from_session from messages where body='by command'"), open(WORK + "/cli.log").read()))

        print("waking without spoiling what is being typed")
        start("quiet", 7794, {"AA_TICK": "1s", "AA_MSG_WAKE": "1s", "AA_TYPE_QUIET": "14s", "TMUX_TMPDIR": tmuxdir})
        for _ in range(80):
            try:
                urllib.request.urlopen("http://127.0.0.1:7794/health", timeout=5).read()
                break
            except OSError:
                time.sleep(0.25)
        # a "claude" that runs in the pane itself; its input is read key by key, as Claude Code does, and shown (^S for Ctrl+S)
        tm("new-session", "-d", "-s", "ty", "-x", "250", "-y", "50", "stty -ixon -icanon -echo; %s 900 & exec cat -v" % os.path.join(procdir, "claude"))
        typane = tm("list-panes", "-t", "ty", "-F", "#{pane_id}").strip()
        tytty = tm("list-panes", "-t", "ty", "-F", "#{pane_tty}").strip().replace("/dev/", "")
        typid = 0
        for _ in range(40):
            rows = [l.split(None, 1) for l in subprocess.run(["ps", "-t", tytty, "-o", "pid=,comm="], capture_output=True, text=True).stdout.splitlines()]
            typid = next((int(r[0]) for r in rows if os.path.basename(r[1].strip()) == "claude"), 0)
            if typid:
                break
            time.sleep(0.25)
        TY, FR = "77777777-0000-0000-0000-0000000000f1", "77777777-0000-0000-0000-0000000000f2"
        def ty(ev, sid=TY, **kw):
            inp = dict(hook_event_name=ev, session_id=sid, cwd="/tmp/" + sid[-2:], transcript_path="", **kw)
            return post(7794, "/hook", {"input": inp, "pid": typid if sid == TY else 0, "pane": typane if sid == TY else ""})
        waits = {}
        def waiter(name, since):
            def run():
                try:
                    waits[name] = post(7794, "/wait", {"session": TY, "since": since})
                except Exception as e:
                    waits[name] = repr(e)
            threading.Thread(target=run, daemon=True).start()
            time.sleep(0.5)
        def waited(name, secs):
            end = time.time() + secs
            while time.time() < end and name not in waits:
                time.sleep(0.2)
            return waits.get(name)
        ty("SessionStart", FR, source="startup"); ty("SessionStart", source="startup")
        ty("UserPromptSubmit", prompt="hi"); ty("Stop", last_assistant_message="done")
        waiter("one", 1); waiter("two", 2)
        ok(waited("one", 5) == {"stop": True}, "a newer waiter takes the place of an older one", waits)
        op(7794, "send", {"to": TY, "message": "the export is ready"}, session=FR)
        got = waited("two", 40)
        ok(got == {"text": "[agent-agent] You have 1 new message(s). Read them and act on them."}, "a session's message wakes it through its waiting hook", got)
        ok("agent-agent" not in screen(typane), "…and nothing is typed into its terminal", screen(typane))
        c = ty("UserPromptSubmit", prompt="<task-notification>\n<summary>Stop hook feedback</summary>\n</task-notification>\n<system-reminder>\nStop hook blocking error from command \"Stop\": [agent-agent] You have 1 new message(s).\n</system-reminder>")
        ok("the export is ready" in json.dumps(c), "the message comes with the wake-up", c)
        ty("Stop", last_assistant_message="read it")
        sql("update sessions set last_wake=null where id='%s'" % TY)  # else it is left alone for a minute
        time.sleep(3.2)
        waiter("three", 3)
        tm("send-keys", "-t", typane, "-l", "half a sent"); typed_at = time.time()
        op(7794, "send", {"to": TY, "message": "a second export"}, session=FR)
        ok(waited("three", 4) is None, "while keys are pressed in its terminal nothing is sent", waits)
        got = waited("three", 15)
        ok(got and "1 new message" in got.get("text", "") and 8.5 < time.time() - typed_at < 13.5, "…it is sent once the keyboard is quiet, sooner than text that has to be typed", (got, time.time() - typed_at))
        ok(screen(typane) == "half a sent", "…and the draft is left as it was", screen(typane))
        # woken again and again without a reaction: it is left alone, and the user is told once
        ty("PostToolUse", tool_name="Read", tool_input={}); ty("Stop", last_assistant_message="ok")
        op(7794, "send", {"to": TY, "message": "a third export"}, session=FR)  # the wake-up before took the others along
        sql("insert into events (session_id, kind, detail, created_at) select '%s', 'wake', 'messages', now() + interval '1 second' from generate_series(1, 3)" % TY)
        sql("update sessions set last_wake=null where id='%s'" % TY)
        n0 = sql("select count(*) from events where session_id='%s' and kind='wake'" % TY)
        end = time.time() + 20
        while time.time() < end and sql("select count(*) from notifications where kind='deaf' and session_id='%s'" % TY) == "0":
            time.sleep(0.5)
        time.sleep(3)  # …and it stays that way: no wake-up, no second notice
        ok(sql("select count(*) from events where session_id='%s' and kind='wake'" % TY) == n0 and sql("select count(*) from notifications where kind='deaf' and session_id='%s'" % TY) == "1", "a session that does not react to three wake-ups is left alone, and the user is told once", (n0, sql("select kind, detail, created_at from events where session_id='%s' order by id desc limit 6" % TY)))
        # it reads the message first: unread and with no wake-up on record, the next tick would wake it again
        ty("PostToolUse", tool_name="Read", tool_input={}); ty("Stop", last_assistant_message="ok")
        sql("delete from events where session_id='%s' and kind like 'wake%%'" % TY)
        sql("update sessions set last_wake=null where id='%s'" % TY)
        time.sleep(3.2)
        waiter("four", 4)
        tm("send-keys", "-t", typane, "-l", "ence")
        r = op(7794, "wake", {"to": TY, "text": "[agent-agent] look here"})
        ok(not r["ok"] and "typing" in r["text"] and "look here" not in screen(typane), "Wake says that somebody is typing there, and types nothing", (r, screen(typane)))
        op(7794, "send", {"to": TY, "message": "yes, go ahead"})
        ok(typed(typane, "half a sentence^S[agent-agent] You have 1 new message(s)", 25), "what the user sends is typed, after the draft is put aside", screen(typane))
        ok("four" not in waits, "…as user input, not through the hook", waits)
        ty("SessionEnd", reason="prompt_input_exit")
        ok(waited("four", 5) == {"stop": True}, "the waiter of a closed session is sent home", waits)
    print("backup and restore")
    left = touched(WORK, sql)  # read before the restore puts older rows back
    bdir, cloud = os.path.join(WORK, "home", ".agent-agent", "backups"), os.path.join(WORK, "drive", "copies")
    os.makedirs(os.path.join(WORK, "drive"))
    dumps = lambda d: sorted(f for f in os.listdir(d) if f.endswith(".dump")) if os.path.isdir(d) else []
    ok(not post(7799, "/api/settings", {"AA_BACKUP_DIR": "/no/such/place/at/all"})["ok"], "a folder that is not there is refused")
    ok(post(7799, "/api/settings", {"AA_BACKUP_DIR": cloud, "AA_BACKUP_KEEP": "2"})["ok"], "a second place is chosen")
    time.sleep(2.5)
    sql("insert into board (key, value) values ('kept', 'yes')")
    sql("insert into sessions (id, name, cwd, status, pid, boot) values ('ba000000-0000-0000-0000-000000000001', 'open-then', '/tmp/bk', 'busy', 4242, 1)")
    sql("insert into sessions (id, name, cwd, status, machine) values ('ba000000-0000-0000-0000-000000000003', 'open-now', '/tmp/bk', 'busy', 'elsewhere')")
    sql("insert into devices (machine, name, token_hash) values ('x', 'signed out since', 'h1'), ('x', 'still paired', 'h2')")
    sql("insert into messages (from_session, from_name, to_session, body, delivered_at, asked, wait_until, tg) values ('', 'old', 'ba000000-0000-0000-0000-000000000001', 'an old question', now(), true, now() + interval '20 minutes', 1)")
    sql("insert into tg_links (message_id, text) values (990001, 'who is that for')")
    r = op(7799, "backup")
    ok(r["ok"] and len(dumps(bdir)) == 1 and dumps(cloud) == dumps(bdir), "Back up now makes a file, and a second copy in the chosen place", (r, dumps(bdir), dumps(cloud)))
    ok(os.stat(os.path.join(bdir, dumps(bdir)[0])).st_mode & 0o077 == 0, "nobody else on the computer can read it")
    b = get(7799, "/api/backup")
    ok(len(b["files"]) == 2 and b["last"]["bytes"] > 1000 and not b["last"].get("err") and not b["last"].get("copy_err"), "Settings lists both", b)
    first = os.path.join(bdir, dumps(bdir)[0])
    sql("delete from board where key='kept'"); sql("insert into board (key, value) values ('later', 'yes')")
    sql("update sessions set status='ended' where name='open-then'")
    sql("delete from devices where token_hash='h1'"); sql("insert into devices (machine, name, token_hash) values ('x', 'paired since', 'h3')")
    sql("insert into locks (resource, session_id, holder, expires_at) values ('claimed-now', 'ba000000-0000-0000-0000-000000000003', 'open-now', now() + interval '1 hour')")
    sql("update sessions set status='idle' where name='open-now'")
    sql("insert into sessions (id, name, cwd, status) values ('ba000000-0000-0000-0000-000000000002', 'new-since', '/tmp/bk', 'ended')")
    ok(not op(7799, "backup_restore", {"file": first}, session=A)["ok"], "a session cannot restore")
    junk = os.path.join(WORK, "junk.dump"); open(junk, "w").write("not a backup")
    r = op(7799, "backup_restore", {"file": junk})
    ok(not r["ok"] and "not a backup" in r["text"] and sql("select count(*) from board where key='later'") == "1" and len(dumps(bdir)) == 1, "a file that is no backup is refused, and nothing changes", r)
    r = op(7799, "backup_restore", {"file": first})
    ok(r["ok"] and sql("select string_agg(key, ',') from board where key in ('kept','later')") == "kept", "Restore puts everything back as it was", (r, sql("select key from board")))
    ok(sql("select status || pid from sessions where name='open-then'") == "ended0", "a session that was open then is not taken for one to reopen", sql("select status, pid from sessions where name='open-then'"))
    ok(sql("select count(*) from messages where delivered_at is null") == "0" and sql("select count(*) from notifications where tg_sent_at is null") == "0", "messages and notices from then are not sent again", sql("select 'message', from_name, left(body,120), created_at from messages where delivered_at is null union all select kind, title, left(body,120), created_at from notifications where tg_sent_at is null"))
    ok(sql("select count(*) from messages where asked and wait_until > now()") == "0" and sql("select count(*) from messages where tg in (1,2)") == "0" and sql("select count(*) from tg_links where not done") == "0", "nor is an answer to an old question still waited for")
    ok(sql("select string_agg(token_hash, ',' order by token_hash) from devices where machine='x'") == "h2,h3", "a phone that was signed out stays signed out, one paired since stays paired", sql("select name from devices"))
    ok(sql("insert into devices (machine, token_hash) values ('x', 'h4') returning 1").startswith("1"), "…and another can be paired")
    ok(sql("select count(*) from locks where resource='claimed-now'") == "1", "what is claimed now stays claimed", sql("select resource, holder from locks"))
    ok(sql("select status from sessions where name='open-now'") == "idle", "a session that is open now stays as it is now", sql("select name, status from sessions where cwd='/tmp/bk'"))
    ok(get(7799, "/api/state")["daemon"]["postgres"] and op(7799, "task_add", {"title": "after the restore"})["ok"], "the supervisor goes on with the restored database")
    r = op(7799, "backup_restore", {"file": os.path.join(bdir, dumps(bdir)[-1])})
    ok(r["ok"] and sql("select string_agg(key, ',') from board where key in ('kept','later')") == "later", "…and the state before the restore can be put back too", r)
    ok(first in [os.path.join(bdir, d) for d in dumps(bdir)] and len(dumps(bdir)) == 3, "a restore removes no backup", dumps(bdir))
    r = op(7799, "backup")
    ok(r["ok"] and len(dumps(bdir)) == 2 and len(dumps(cloud)) == 2, "the next backup keeps as many as asked for, in both places", (r, dumps(bdir), dumps(cloud)))
    ok(left == [], "the sessions open on this computer were left alone", left)
finally:
    if os.path.isdir(os.path.join(WORK, "tmux")):  # the panes the wake-up test typed into
        subprocess.run(["tmux", "kill-server"], env=dict(os.environ, TMUX_TMPDIR=os.path.join(WORK, "tmux")), stderr=subprocess.DEVNULL)
    for p in procs:
        p.terminate()
    time.sleep(0.5)
    subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], stderr=subprocess.DEVNULL)

print("\n%d failed" % len(fails) if fails else "\nall passed")
for f in fails:
    print("  - " + f)
sys.exit(1 if fails else 0)

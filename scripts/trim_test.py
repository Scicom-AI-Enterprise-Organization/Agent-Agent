#!/usr/bin/env python3
"""Codex's logs kept small and old conversations deleted, by a real supervisor on a scratch HOME with a log of 180 MB:
trim_test.py <agent-agent binary>. A stand-in plays `codex delete`."""
import json, os, subprocess, sys, tempfile, time, urllib.request
BIN, W = os.path.abspath(sys.argv[1]), os.path.realpath(tempfile.mkdtemp(prefix="aa-trim-"))
HOST, PORT, DB, AT = os.environ.get("PGHOST", "/tmp"), os.environ.get("PGPORT", "5434"), "agent_agent_trimtest", 7786
PSQL = ["psql", "-h", HOST, "-p", PORT, "-qAt"]
def sql(q, db=DB): return subprocess.run(PSQL + ["-c", q, db], capture_output=True, text=True).stdout.strip()
sql("DROP DATABASE IF EXISTS " + DB, "postgres"); sql("CREATE DATABASE " + DB, "postgres")
clean = {k: v for k, v in os.environ.items() if not k.startswith(("CLAUDE", "CODEX", "AA_"))}
fails = []
def ok(c, what, d=""):
    print(("  ok   " if c else "  FAIL ") + what + ("" if c else " :: %s" % (d,)))
    if not c: fails.append(what)
def until(f, s):
    end = time.time() + s
    while time.time() < end and not f(): time.sleep(0.3)
    return f()
DAY = os.path.join(W, ".codex", "sessions", "2026", "01", "02"); os.makedirs(DAY); os.makedirs(W + "/bin"); os.makedirs(W + "/.agent-agent")
ID = "01a00000-0000-7000-8000-00000000000%d"
path = lambda i, ext="": os.path.join(DAY, "rollout-2026-01-02T03-04-05-" + ID % i + ".jsonl" + ext)
with open(W + "/bin/codex", "w") as f:  # `codex delete --force <id>`
    f.write('#!/bin/sh\necho "$CODEX_HOME $*" >> %s/deleted\n[ "$1" = delete ] && rm -f %s/rollout-*-$3.jsonl*\n' % (W, DAY))
os.chmod(W + "/bin/codex", 0o755)
clip = os.urandom(15 << 20).hex()  # 30 MB
line = lambda kind, n: json.dumps({"type": kind, "payload": {"n": n, "replacement_history": [{"type": "input_audio", "audio_url": clip}]}}, separators=(",", ":")) + "\n"
with open(path(1), "w") as f:
    f.write('{"type":"session_meta","payload":{}}\n')
    for n in range(6): f.write(line("compacted", n)); f.write('{"type":"event_msg","payload":{"n":%d}}\n' % n)
held = open(path(1), "a")  # as Codex has it
size = os.path.getsize(path(1))
for i, days, ext in ((2, 40, ""), (3, 40, ".zst"), (4, 40, ""), (5, 20, "")):
    open(path(i, ext), "w").write("{}\n"); t = time.time() - days * 86400; os.utime(path(i, ext), (t, t))
user = open(path(4))  # somebody has this one open
disk = lambda: os.stat(path(1)).st_blocks * 512
def serve(**extra):
    p = subprocess.Popen([BIN, "serve"], stdout=open(W + "/log", "a"), stderr=subprocess.STDOUT, env=dict(clean, HOME=W, PATH=W + "/bin:" + clean["PATH"], AA_ADDR="127.0.0.1:%d" % AT,
        AA_MACHINE="m", AA_DSN="postgres:///%s?host=%s&port=%s" % (DB, HOST, PORT), AA_JUDGE="none", AA_MEM_LIMIT="0", AA_RESTORE="0", AA_AUTO_RESUME="0", AA_TICK="1s",
        AA_DIGEST_AT="", AA_BACKUP_AT="", AA_RULE_CHECK="0", AA_PAIR_READ="0", **extra))
    def up():
        try: return urllib.request.urlopen("http://127.0.0.1:%d/health" % AT, timeout=2).read()
        except OSError: return False
    ok(until(up, 20), "the supervisor runs", open(W + "/log").read()[-500:])
    return p
srv = None
try:
    srv = serve(AA_CODEX_TRIM="0", AA_CODEX_KEEP="0")
    time.sleep(8)
    ok(disk() > 170 << 20 and os.path.exists(path(2)), "with both settings off nothing is trimmed or deleted", disk())
    srv.terminate(); srv.wait(10)
    srv = serve()
    ok(until(lambda: disk() < 80 << 20, 40), "the log of an open conversation shrinks by itself", disk())
    held.write('{"type":"event_msg","payload":{"n":"last"}}\n'); held.flush()
    time.sleep(1)
    got = []
    with open(path(1), "rb") as f:
        for l in f:
            if l.strip(b"\0\n"): got.append(json.loads(l))
    ok(os.path.getsize(path(1)) == size + len('{"type":"event_msg","payload":{"n":"last"}}\n') and got[-1]["payload"]["n"] == "last", "…keeps its length, and what Codex writes next is at the end")
    ok([g["payload"].get("n") for g in got[1:]] == [n for i in range(6) for n in (i, i)] + ["last"], "no line is lost or moved")
    whole = [g["payload"]["n"] for g in got if g["type"] == "compacted" and g["payload"]["replacement_history"][0].get("audio_url") == clip]
    ok(whole == [4, 5], "the two newest saved histories stay whole", whole)
    ok(until(lambda: not os.path.exists(path(2)) and not os.path.exists(path(3, ".zst")), 30), "conversations nobody touched for 30 days are deleted, packed ones too", os.listdir(DAY))
    ok(os.path.exists(path(4)) and os.path.exists(path(5)), "…but not one that is open, nor a newer one", os.listdir(DAY))
    calls = open(W + "/deleted").read().split("\n")[:-1]
    ok(len(calls) == 2 and all(c.startswith(W + "/.codex delete --force ") for c in calls), "it is done with codex delete, in that Codex folder only", calls)
    ok(sql("select count(*) from events where kind='storage' and detail like 'Deleted 2 Codex%'") == "1", "it is on record", sql("select detail from events"))
finally:
    if srv: srv.terminate()
    held.close(); user.close(); time.sleep(0.5)
    sql("DROP DATABASE IF EXISTS " + DB, "postgres")
    subprocess.run(["rm", "-rf", W])
print("\n%d failed" % len(fails) if fails else "\nall passed"); sys.exit(bool(fails))

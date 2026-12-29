#!/usr/bin/env python3
"""The memory guard on real programs of 300 MB: memory_test.py <agent-agent binary>. macOS only."""
import json, os, signal, subprocess, sys, tempfile, time, urllib.request
if sys.platform != "darwin":
    print("skipped: the guard is for macOS"); sys.exit(0)
BIN, W = os.path.abspath(sys.argv[1]), tempfile.mkdtemp(prefix="aa-mem-")
from isolate import isolate
isolate(W)
HOST, PORT, DB, AT = os.environ.get("PGHOST", "/tmp"), os.environ.get("PGPORT", "5434"), "agent_agent_memtest", 7787
PSQL = ["psql", "-h", HOST, "-p", PORT, "-qAt"]
def sql(q, db=DB): return subprocess.run(PSQL + ["-c", q, db], capture_output=True, text=True).stdout.strip()
sql("DROP DATABASE IF EXISTS " + DB, "postgres"); sql("CREATE DATABASE " + DB, "postgres")
clean = {k: v for k, v in os.environ.items() if not k.startswith(("CLAUDE", "CODEX", "AA_"))}
SID = "0a0a0a0a-1111-4222-8333-444444444444"
MARK = "aa-mem-test-%d" % os.getpid()  # the guard under test touches only programs with this in their command
EAT = "# " + MARK + "\nb=bytearray(300<<20)\nfor i in range(0,len(b),4096): b[i]=1\nimport time; time.sleep(90)"
fails, pids = [], []
def ok(c, what, d=""):
    print(("  ok   " if c else "  FAIL ") + what + ("" if c else " :: %s" % (d,)))
    if not c: fails.append(what)
def state(pid): return subprocess.run(["ps", "-o", "state=", "-p", str(pid)], capture_output=True, text=True).stdout.strip()[:1]
def until(f, s):
    end = time.time() + s
    while time.time() < end and not f(): time.sleep(0.3)
    return f()
def post(path, body):
    r = urllib.request.Request("http://127.0.0.1:%d%s" % (AT, path), json.dumps(body).encode(), {"Content-Type": "application/json"})
    return json.loads(urllib.request.urlopen(r, timeout=30).read() or b"{}")
# the agent: big itself, with a big child, and one it left behind when the program in between was ended
agent = subprocess.Popen([sys.executable, "-c", """
import subprocess, sys, os, time  # MARK
b = bytearray(300 << 20)
for i in range(0, len(b), 4096): b[i] = 1
eat = sys.argv[1]
print(subprocess.Popen([sys.executable, "-c", eat]).pid, flush=True)
mid = subprocess.Popen([sys.executable, "-c", "import subprocess,sys; print(subprocess.Popen([sys.executable,'-c',sys.argv[1]]).pid,flush=True)", eat])
mid.wait(); time.sleep(90)
""".replace("MARK", MARK), EAT], stdout=subprocess.PIPE, text=True, env=dict(clean, CLAUDE_CODE_SESSION_ID=SID))
child, left = int(agent.stdout.readline()), int(agent.stdout.readline())
own = subprocess.Popen([sys.executable, "-c", EAT], env=clean)  # the user's
pids = [agent.pid, child, left, own.pid]
srv = subprocess.Popen([BIN, "serve"], stdout=open(W + "/log", "w"), stderr=subprocess.STDOUT, env=dict(clean, HOME=W, AA_ADDR="127.0.0.1:%d" % AT,
    AA_MACHINE="m", AA_DSN="postgres:///%s?host=%s&port=%s" % (DB, HOST, PORT), AA_JUDGE="none", AA_RESTORE="0", AA_AUTO_RESUME="0", AA_TICK="1h",
    AA_DIGEST_AT="", AA_BACKUP_AT="", AA_RULE_CHECK="0", AA_PAIR_READ="0", AA_MEM_LIMIT="0.2", AA_TEST_MEM_SHORT="12s", AA_TEST_MEM_ONLY=MARK))
try:
    def up():
        try: return urllib.request.urlopen("http://127.0.0.1:%d/health" % AT, timeout=2).read()
        except OSError: return False
    ok(until(up, 20), "the supervisor runs", open(W + "/log").read()[-500:])
    ok(os.popen("ps -o ppid= -p %d" % left).read().strip() == "1", "one program has lost its parent")
    c = post("/hook", {"input": dict(hook_event_name="SessionStart", session_id=SID, cwd=W, transcript_path="", source="startup"), "pid": agent.pid, "pane": ""})
    ok("GB of memory for all sessions together" in json.dumps(c), "a session is told to keep memory-heavy work off this computer", c)
    ok(until(lambda: state(child) == "T", 12), "what the agent runs is paused when it is too big", state(child))
    ok(until(lambda: state(left) == "T", 5), "…and so is what it left running without a parent", state(left))
    ok(state(agent.pid) in "SR" and state(own.pid) in "SR", "the agent itself and the user's own program go on", (state(agent.pid), state(own.pid)))
    ok(sql("select count(distinct session_id) from events where kind='memory'") == "1", "no session of this computer is touched", sql("select session_id, detail from events where kind='memory'"))
    ok(until(lambda: sql("select count(*) from messages where body like '%2 programs%too much memory%' or body like '%too much memory (2 programs%'") == "1", 8), "a session whose programs take too much together is told so", sql("select body from messages"))
    ok(sql("select count(*) from notifications where kind='memory' and title like '%started something%'") == "2", "the user is told", sql("select kind,title from notifications"))
    ok(sql("select count(*) from messages where body like '%took too much memory%'") == "2", "the agent is told", sql("select body from messages"))
    os.kill(left, signal.SIGCONT)  # somebody lets one go on
    ok(until(lambda: state(child) in ("", "Z"), 25), "a paused program is ended when nobody lets it go on", state(child))
    time.sleep(7)
    ok(state(left) in ("S", "R"), "one that was let go on is left alone", state(left))
    ok(state(agent.pid) in "SR" and state(own.pid) in "SR", "nothing else was ended")
finally:
    srv.terminate()
    try: srv.wait(10)
    except subprocess.TimeoutExpired: srv.kill()
    for p in pids:
        try: os.kill(p, signal.SIGKILL)
        except OSError: pass
    sql("DROP DATABASE IF EXISTS " + DB, "postgres")
print("\n%d failed" % len(fails) if fails else "\nall passed"); sys.exit(bool(fails))

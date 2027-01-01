#!/usr/bin/env python3
"""Who a Telegram message goes to when it does not say: telegram_test.py <agent-agent binary>.
Claude and Telegram are stand-ins; each message carries the answer the stand-in gives, [[R {...}]]."""
import json, os, shutil, subprocess, sys, tempfile, time, urllib.request
BIN, W, HERE = os.path.abspath(sys.argv[1]), tempfile.mkdtemp(prefix="aa-tg-"), os.path.dirname(os.path.abspath(__file__))
from isolate import isolate
isolate(W)
HOST, PORT, DB, AT, TG = os.environ.get("PGHOST", "/tmp"), os.environ.get("PGPORT", "5434"), "agent_agent_tgtest", 7785, 7784
PSQL = ["psql", "-h", HOST, "-p", PORT, "-qAt"]
def sql(q, db=DB): return subprocess.run(PSQL + ["-c", q, db], capture_output=True, text=True).stdout.strip()
sql("DROP DATABASE IF EXISTS " + DB + " WITH (FORCE)", "postgres"); sql("CREATE DATABASE " + DB, "postgres")
for d in ("bin", "tmux", "Shop", "Radio", "Atlas"): os.makedirs(os.path.join(W, d))
shutil.copy(os.path.join(HERE, "fake_judge.py"), os.path.join(W, "bin", "claude"))
open(W + "/bin/cswap", "w").write("#!/bin/sh\necho '{\"accounts\":[]}'\n"); os.chmod(W + "/bin/cswap", 0o755)
clean = {k: v for k, v in os.environ.items() if not k.startswith(("CLAUDE", "CODEX", "AA_", "TMUX"))}
JLOG = W + "/judge.log"
fails = []
def ok(c, what, d=""):
    print(("  ok   " if c else "  FAIL ") + what + ("" if c else " :: %s" % (str(d)[:700],)), flush=True)
    if not c: fails.append(what)
def until(f, s=15):
    end = time.time() + s
    while time.time() < end and not f(): time.sleep(0.15)
    return f()
def post(path, body):
    r = urllib.request.Request("http://127.0.0.1:%d%s" % (AT, path), json.dumps(body).encode(), {"Content-Type": "application/json"})
    return json.loads(urllib.request.urlopen(r, timeout=30).read() or b"{}")
def lines(name):
    p = os.path.join(W, name)
    return [json.loads(l) for l in open(p)] if os.path.exists(p) else []
sent = lambda: lines("sent.jsonl")
edits = lambda msg: [c for c in lines("calls.jsonl") if c["method"] == "editMessageText" and c["message_id"] == msg]
toasts = lambda: [c.get("text", "") for c in lines("calls.jsonl") if c["method"] == "answerCallbackQuery"]
uid = [100]
def push(u):
    uid[0] += 1
    with open(W + "/updates.jsonl", "a") as f: f.write(json.dumps({"update_id": uid[0], **u}) + "\n")
def write(text, answer=None):
    """Send a message; gives its text and the bot's next message."""
    if answer is not None: text += " [[R " + json.dumps(answer).replace("]", "~]") + "]]"
    n = len(sent())
    push({"message": {"message_id": 9000 + uid[0], "text": text, "chat": {"id": 42}, "from": {"first_name": "H"}}})
    until(lambda: len(sent()) > n)
    return text, (sent()[n] if len(sent()) > n else {"text": "", "message_id": 0})
def tap(data, msg):
    n = len(toasts())
    push({"callback_query": {"id": "t", "data": data, "message": {"message_id": msg, "chat": {"id": 42}}}})
    until(lambda: len(toasts()) > n)
def rows(m): return [b[0]["callback_data"] for b in (m.get("reply_markup") or {}).get("inline_keyboard", [])]
def got(sid, body): return sql("select count(*) from messages where to_session='%s' and from_session='user' and body=$q$%s$q$" % (sid, body)) == "1"
os.symlink(shutil.which("sleep"), W + "/Shop/claude")  # a program of that name is a session's
progs = {}
def hook(ev, sid, cwd, **kw):
    if sid not in progs: progs[sid] = subprocess.Popen([W + "/Shop/claude", "300"])
    return post("/hook", {"input": dict(hook_event_name=ev, session_id=sid, cwd=cwd, transcript_path=kw.pop("tr", ""), **kw), "pid": progs[sid].pid, "pane": ""})

tgs = subprocess.Popen([sys.executable, os.path.join(HERE, "fake_telegram.py"), W, str(TG)])
srv = subprocess.Popen([BIN, "serve"], stdout=open(W + "/log", "w"), stderr=subprocess.STDOUT, env=dict(clean, HOME=W, AA_ADDR="127.0.0.1:%d" % AT, AA_MACHINE="m",
    AA_DSN="postgres:///%s?host=%s&port=%s" % (DB, HOST, PORT), AA_JUDGE="claude", AA_JUDGE_LOG=JLOG, AA_RESTORE="0", AA_AUTO_RESUME="0", AA_TICK="1h", AA_DIGEST_AT="", AA_BACKUP_AT="",
    AA_RULE_CHECK="0", AA_PAIR_READ="0", AA_MEM_LIMIT="0", AA_TELEGRAM_API="http://127.0.0.1:%d" % TG, AA_TELEGRAM_TOKEN="123456789:" + "A" * 35, AA_TELEGRAM_CHAT="42",
    AA_TARGET="tmux", TMUX_TMPDIR=W + "/tmux", PATH=W + "/bin" + os.pathsep + os.environ["PATH"]))
try:
    def up():
        try: return urllib.request.urlopen("http://127.0.0.1:%d/health" % AT, timeout=2).read()
        except OSError: return False
    ok(until(up, 20), "the supervisor runs", open(W + "/log").read()[-500:])
    S = {}
    for i, (name, folder, said) in enumerate([("shop-page", "Shop", "The cart page loads in 2 s."), ("radio-app", "Radio", "Station list done. Should I add search?"), ("shop-tests", "Shop", "All 40 tests pass.")]):
        sid = "%08d-aaaa-4bbb-8ccc-000000000000" % (i + 1); tr = W + "/%s.jsonl" % name
        open(tr, "w").write(json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": said}]}}) + "\n")
        hook("SessionStart", sid, W + "/" + folder, tr=tr, source="startup"); post("/op", {"op": "rename", "args": {"session": sid, "name": name}})
        S[name] = (sid, int(sql("select num from sessions where id='%s'" % sid)))
    page, radio, tests = S["shop-page"], S["radio-app"], S["shop-tests"]
    post("/op", {"op": "task_add", "args": {"title": "Smaller cart pictures", "assign": "shop-page"}})
    post("/op", {"op": "goal_set", "session": radio[0], "args": {"goal": "a radio app"}}); post("/op", {"op": "goal_blocked", "session": radio[0], "args": {"reason": "Should I add search?"}})
    until(lambda: any(m["text"].startswith("✋") for m in sent()), 10)

    text, m = write("how far is the cart", {"to": [{"num": page[1], "part": ""}], "sure": True})
    ok(got(page[0], text) and "shop-page" in m["text"], "a message that names nobody goes to the session it is about, word for word", (m, open(W + "/log").read()[-400:]))
    ok(not got(radio[0], text), "not to the one that happens to wait for an answer")
    p = open(JLOG).read()
    ok("MODEL sonnet" in p and "The cart page loads in 2 s." in p and "Smaller cart pictures (to do)" in p and "waits for the person: " in p and "should i add search?" in p.lower().split("the chat so far", 1)[1], "it was chosen by what each one said, its cards, its state and the chat", p[:1500])

    ok(rows(m) == ["mv:more"], "the confirmation has a button to send it elsewhere", m)
    tap("mv:more", m["message_id"])
    k = [c for c in lines("calls.jsonl") if c["method"] == "editMessageReplyMarkup"]
    ok(k and "mv:" + tests[0] in json.dumps(k[-1]), "which lists the sessions", k)
    tap("mv:" + tests[0], m["message_id"])
    ok(got(tests[0], text) and not got(page[0], text) and any("shop-tests" in e["text"] for e in edits(m["message_id"])), "choosing one takes an unread message back and gives it to that one", edits(m["message_id"]))
    hook("PostToolUse", tests[0], W + "/Shop", tool_name="Bash", tool_input={"command": "ls"})  # it reads it
    tap("mv:" + page[0], m["message_id"])
    told = sql("select body from messages where to_session='%s' and from_name='agent-agent'" % tests[0])
    ok(got(page[0], text) and "was not for you" in told and "#%d shop-page" % page[1] in told, "one that has read it already is told to drop it", told)
    n = len(sent()); hook("Stop", tests[0], W + "/Shop", last_assistant_message="Dropped it."); time.sleep(4)
    ok(not any("Dropped it" in x["text"] for x in sent()[n:]), "…and its answer does not come to the chat")

    text, m = write("faster cart, and search in the radio", {"to": [{"num": page[1], "part": "faster cart"}, {"num": radio[1], "part": "search in the radio"}], "sure": True})
    until(lambda: sql("select count(*) from messages where body like 'faster cart, and%'") == "2")
    b = sql("select body from messages where to_session='%s' and body like 'faster cart, and%%'" % radio[0])
    ok(b.startswith(text) and "Your part: search in the radio" in b and "#%d shop-page and #%d radio-app" % (page[1], radio[1]) in b, "work in two parts goes to both, each with the whole message and its part", b)

    post("/op", {"op": "claim", "session": page[0], "args": {"resource": "gpu-box9:0", "minutes": "30", "note": "cart pictures"}})
    write("are the gpus free?", {"to": [], "sure": False, "reply": "No"})
    c = open(JLOG).read().split("WHAT IS CLAIMED NOW")[-1].split("FOLDERS A NEW")[0]
    ok("gpu-box9:0" in c and "cart pictures" in c, "a question about GPUs is answered from the whole resources list", c)
    text, m = write("who waits for me?", {"to": [], "sure": False, "reply": "#%d radio-app waits: add search?" % radio[1]})
    ok(m["text"].startswith("#%d radio-app waits" % radio[1]) and rows(m) == ["to:more"] and sql("select count(*) from messages where body like 'who waits%'") == "0", "a question about all of them is answered in the chat", m)
    tap("to:" + radio[0], m["message_id"])
    ok(got(radio[0], text), "…and can still be given to one")

    text, m = write("make it nicer", {"to": [{"num": tests[1]}, {"num": page[1]}], "sure": False})
    ok("Who is that for" in m["text"] and rows(m)[:2] == ["to:" + tests[0], "to:" + page[0]] and sql("select count(*) from messages where body like 'make it nicer%'") == "0", "when it is not clear it asks, the likeliest first", m)
    text, m = write("is it raining?", {"to": [{"num": 999}], "sure": True})
    ok("Who is that for" in m["text"], "a session that is not there is not believed", m)
    text, m = write("radio weather", {"to": [], "sure": False})
    ok("Who is that for" in m["text"] and not got(radio[0], text), "when Claude names nobody, it does not go to the one that waits either", m)
    text, m = write("something [[BOOM]] shop")
    ok("Who is that for" in m["text"] and sql("select count(*) from messages where body like 'something%'") == "0", "when Claude cannot be asked, and another session fits better than the one that waits, it asks", m)
    n = open(JLOG).read().count("WHO IS THIS")
    text, m = write("#%d go on" % page[1])
    ok(got(page[0], "go on") and open(JLOG).read().count("WHO IS THIS") == n, "a message with a number needs no call", m)

    hook("SessionStart", "99999999-aaaa-4bbb-8ccc-000000000000", W + "/Atlas", source="startup"); hook("SessionEnd", "99999999-aaaa-4bbb-8ccc-000000000000", W + "/Atlas", reason="other"); progs["99999999-aaaa-4bbb-8ccc-000000000000"].kill()
    at = open(JLOG).read
    write("x", {"to": [], "sure": False}); folder = [l for l in at().split("FOLDERS A NEW AGENT COULD START IN:")[-1].splitlines() if l.endswith("/Atlas")]
    ok(len(folder) == 1, "folders of closed sessions are offered too", at()[-900:])
    text, m = write("draw the map of the north", {"to": [], "sure": False, "new": {"agent": "claude", "folder": folder[0], "name": "North Map!"}})
    ok("No open agent" in m["text"] and rows(m) == ["new:go", "to:more"] and sql("select count(*) from sessions where name like 'north%'") == "0", "work nobody has gets an offer of a new session, which does not start by itself", m)
    tap("new:go", m["message_id"])
    ok(any("Opening north-map" in e["text"] for e in edits(m["message_id"])), "a tap opens it", (edits(m["message_id"]), toasts()[-1:]))
    NEW = "55555555-aaaa-4bbb-8ccc-000000000000"
    hook("SessionStart", NEW, W + "/Atlas", source="startup"); post("/op", {"op": "rename", "args": {"session": NEW, "name": "north-map"}})
    ok(until(lambda: got(NEW, text), 10), "…and it gets the message once it is there", sql("select name, cwd from sessions"))
    tap("new:go", m["message_id"])
    ok("already" in toasts()[-1], "a second tap opens nothing", toasts()[-1])

    text, m = write("all agents: node 2 is down", {"to": [], "sure": True, "everyone": True})
    ok(until(lambda: all(got(x, text) for x in (page[0], radio[0], tests[0], NEW))), "a message that says it is for everybody goes to everybody", (m, sql("select to_session, body from messages where body like 'all agents%'")))
finally:
    srv.terminate()
    try: srv.wait(10)
    except subprocess.TimeoutExpired: srv.kill()
    tgs.terminate()
    for p in progs.values(): p.kill()
    subprocess.run(["tmux", "kill-server"], env=dict(clean, TMUX_TMPDIR=W + "/tmux"), capture_output=True)
    sql("DROP DATABASE IF EXISTS " + DB + " WITH (FORCE)", "postgres")
print("\n%d failed" % len(fails) if fails else "\nall passed"); sys.exit(bool(fails))

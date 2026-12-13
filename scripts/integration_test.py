"""End-to-end test of the supervisor: two daemons ("laptop" and "gpubox") on one scratch database,
a scratch HOME, and a stand-in for the Telegram API. Nothing here touches your real sessions,
settings or database.

    make build && python3 scripts/integration_test.py ./agent-agent

Needs a local Postgres; set PGHOST / PGPORT if it is not on /tmp:5432."""
from datetime import datetime
import json, os, subprocess, sys, time, urllib.request, shutil

BIN = os.path.abspath(sys.argv[1])
HERE = os.path.dirname(os.path.abspath(__file__))
import tempfile
WORK = os.path.join(tempfile.gettempdir(), "agent-agent-it")
shutil.rmtree(WORK, ignore_errors=True)
os.makedirs(os.path.join(WORK, "home"))
PGHOST, PGPORT = os.environ.get("PGHOST", "/tmp"), os.environ.get("PGPORT", "5432")
PSQL = ["psql", "-h", PGHOST, "-p", PGPORT, "-q"]
DB = "agent_agent_test"
subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], check=True, stderr=subprocess.DEVNULL)
subprocess.run(PSQL + ["-c", "CREATE DATABASE " + DB, "postgres"], check=True)

TOKEN = "123456789:" + "A" * 35
base = dict(os.environ, HOME=os.path.join(WORK, "home"), AA_DSN="postgres:///%s?host=%s&port=%s" % (DB, PGHOST, PGPORT),
            AA_JUDGE="none", AA_RESTORE="0", AA_AUTO_RESUME="0", AA_TICK="2s", AA_MSG_WAKE="10h", AA_IDLE_WAKE="10h",
            AA_DIGEST_AT="", AA_TELEGRAM_API="http://127.0.0.1:7791")
procs = []
def start(name, port, extra):
    env = dict(base, AA_ADDR="127.0.0.1:%d" % port, AA_MACHINE=name, **extra)
    log = open(os.path.join(WORK, name + ".log"), "w")
    procs.append(subprocess.Popen([BIN, "serve"], env=env, stdout=log, stderr=log))
    return env

procs.append(subprocess.Popen([sys.executable, os.path.join(HERE, "fake_telegram.py"), WORK, "7791"]))
envA = start("laptop", 7799, {"AA_TELEGRAM_TOKEN": TOKEN})
envB = start("gpubox", 7798, {})
time.sleep(2.5)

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

    print("two machines, one database")
    hook(7798, "SessionStart", R, "/data/train", source="startup")
    ok(sql("select machine from sessions where id='%s'" % R) == "gpubox", "a session on the box is recorded as the box's")
    ok(sql("select machine from sessions where id='%s'" % A) == "laptop", "…and the laptop's as the laptop's")
    st = get(7799, "/api/state")
    ok({m["name"] for m in st["machines"]} == {"laptop", "gpubox"}, "the dashboard lists both machines", st["machines"])
    ok(any(s["id"] == R and s["machine"] == "gpubox" for s in st["sessions"]), "the laptop's dashboard shows the box's session")
    r = op(7799, "send", {"to": "train", "message": "use gpu 3"}, session=A)
    ok(r["ok"], "a laptop session messages a box session", r)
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
    time.sleep(4.5)
    asks = [m for m in sent() if m["text"].startswith("✋")]
    ok(len(asks) == 1 and "egress IP" in asks[0]["text"], "a blocked goal reaches Telegram with the question", [m["text"][:60] for m in sent()])
    tgmsg(5, "use 10.2.3.4", reply_to=asks[0]["message_id"]); time.sleep(2)
    ok("use 10.2.3.4" in sql("select body from messages where to_session='%s' order by id desc limit 1" % B), "replying to it sends the answer to that session")
    ok(sql("select status from goals where session_id='%s' order by id desc limit 1" % B) == "active", "…and re-opens its goal")
    tgmsg(6, "/goal projb ship it | check: true"); time.sleep(2)
    ok(sql("select check_cmd from goals where session_id='%s' and status='active'" % B) == "true", "/goal with a check works from Telegram")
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
        r = c.getresponse()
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

    print("digest and metrics")
    sql("insert into samples (at, session_id, machine, status, has_goal) select date_trunc('minute', now()) - (i || ' minutes')::interval, '%s', 'laptop', case when i %% 3 = 0 then 'idle' else 'busy' end, true from generate_series(1, 240) i" % A)
    r = op(7799, "digest")
    ok(r["ok"] and "stalled" in r["text"] and "proja" in r["text"].lower(), "the digest names what stalled", r["text"])
    print("      " + r["text"].replace("\n", "\n      "))
    m = get(7799, "/api/metrics?range=24h")
    ok(m["totals"]["working_min"] == 160 and m["totals"]["nudges"] >= 4, "metrics count working minutes and nudges", m["totals"])
    ok(len(m["activity"]) >= 48 and any(b["working"] > 0 for b in m["activity"]) and any(b["minutes"] == 0 for b in m["activity"]), "activity has data where there are samples and gaps where there are none")
    ok(m["outcomes"]["stalled"] == 1 and m["outcomes"]["done"] >= 1, "outcomes are counted", m["outcomes"])
    tl = get(7799, "/api/timeline?session=%s&days=2" % A)
    work = sum((datetime.fromisoformat(r["to"]) - datetime.fromisoformat(r["from"])).total_seconds() for r in tl["runs"] if r["state"] == "working") / 60
    ok(work == 160 and {r["state"] for r in tl["runs"]} == {"working", "idle_goal"} and len(tl["runs"]) >= 159, "working hours: one run per stretch, adding up to the sampled minutes", (work, len(tl["runs"])))
    ok(get(7799, "/api/timeline?session=nobody")["runs"] == [], "a session with no samples has an empty timeline")
    for rng in ("7d", "30d"):
        ok(len(get(7799, "/api/metrics?range=" + rng)["pushes"]) in (7, 8, 30, 31), rng + " range answers")
    r = post(7799, "/api/settings", {"AA_DIGEST_AT": "25:99"})
    ok(not r["ok"], "a bad digest time is refused", r)
    r = post(7799, "/api/settings", {"AA_TELEGRAM_CHAT": "999"})
    ok(get(7799, "/api/state")["telegram"]["paired"] and "999" not in open(os.path.join(WORK, "home", ".agent-agent", "env")).read(), "the chat cannot be set from the dashboard, only by pairing")
finally:
    for p in procs:
        p.terminate()
    time.sleep(0.5)
    subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], stderr=subprocess.DEVNULL)

print("\n%d failed" % len(fails) if fails else "\nall passed")
for f in fails:
    print("  - " + f)
sys.exit(1 if fails else 0)

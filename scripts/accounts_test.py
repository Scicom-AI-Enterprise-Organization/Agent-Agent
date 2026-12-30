"""End-to-end test of the accounts: being told when the one in use runs low, and switching Claude
(claude-swap) and Codex. Stand-ins play cswap, codex and Telegram; a scratch HOME and database.

    make build && python3 scripts/accounts_test.py ./agent-agent

Needs a local Postgres (PGHOST / PGPORT) and tmux."""
from datetime import datetime, timedelta, timezone
import json, os, re, shutil, subprocess, sys, tempfile, time, urllib.request

BIN, HERE = os.path.abspath(sys.argv[1]), os.path.dirname(os.path.abspath(__file__))
WORK = os.path.realpath(os.path.join(tempfile.gettempdir(), "agent-agent-acct"))
shutil.rmtree(WORK, ignore_errors=True)
HOME, FAKE, PROC, TMUX = (os.path.join(WORK, d) for d in ("home", "bin", "proc", "tmux"))
CX, SLOTS = os.path.join(HOME, ".codex"), os.path.join(HOME, ".agent-agent", "codex")
for d in (CX, FAKE, PROC, TMUX, os.path.join(HOME, ".agent-agent")):
    os.makedirs(d)
PGHOST, PGPORT, DB, PORT = os.environ.get("PGHOST", "/tmp"), os.environ.get("PGPORT", "5432"), "agent_agent_acct", 7781
PSQL = ["psql", "-h", PGHOST, "-p", PGPORT, "-q"]
subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], check=True, stderr=subprocess.DEVNULL)
subprocess.run(PSQL + ["-c", "CREATE DATABASE " + DB, "postgres"], check=True)
for n in ("cswap", "codex", "ssh"):
    shutil.copy(os.path.join(HERE, "fake_%s.py" % n), os.path.join(FAKE, n)); os.chmod(os.path.join(FAKE, n), 0o755)
from isolate import isolate, touched
isolate(WORK)
os.symlink(shutil.which("sleep"), os.path.join(PROC, "codex"))
CLOG = os.path.join(WORK, "codex.log")
env = dict(os.environ, HOME=HOME, PATH=FAKE + os.pathsep + os.environ["PATH"], AA_DSN="postgres:///%s?host=%s&port=%s" % (DB, PGHOST, PGPORT), AA_ADDR="127.0.0.1:%d" % PORT,
           AA_MACHINE="desk", AA_JUDGE="none", AA_MEM_LIMIT="0", AA_RESTORE="0", AA_AUTO_RESUME="1", AA_RULE_CHECK="0", AA_PAIR_READ="0", AA_TICK="1s", AA_MSG_WAKE="10h", AA_IDLE_WAKE="10h", AA_DIGEST_AT="", AA_BACKUP_AT="",
           AA_TELEGRAM_API="http://127.0.0.1:7782", AA_TELEGRAM_TOKEN="123456789:" + "A" * 35, AA_TELEGRAM_CHAT="4242", AA_CODEX_LOG=CLOG, TMUX_TMPDIR=TMUX,
           AA_CLAUDE_TMP=os.path.join(WORK, "claude-tmp"), SHELL="/bin/sh")
for k in ("TMUX", "CODEX_HOME", "CODEX_THREAD_ID", "CODEX_SESSION_ID"):
    env.pop(k, None)

fails = []
def ok(cond, what, detail=""):
    print(("  ok   " if cond else "  FAIL ") + what + ((" :: " + str(detail)[:600]) if (detail and not cond) else ""), flush=True)
    if not cond:
        fails.append(what)
def http(path, body=None):
    req = urllib.request.Request("http://127.0.0.1:%d%s" % (PORT, path), data=None if body is None else json.dumps(body).encode(), headers={"Content-Type": "application/json"})
    return json.loads(urllib.request.urlopen(req, timeout=60).read() or b"{}")
def op(name, args=None, **kw):
    return http("/op", dict(kw, op=name, args=args or {}))
def sql(q):
    return subprocess.run(PSQL + ["-At", "-c", q, DB], capture_output=True, text=True).stdout.strip()
def cli(*a, **kw):
    # as in a terminal of the user's own: started from an agent's session, this test would count as that agent
    out, rc = os.path.join(WORK, "cli.out"), os.path.join(WORK, "cli.rc")
    if os.path.exists(rc):
        os.remove(rc)
    subprocess.run(["/bin/sh", "-c", '("$@" >"$OUT" 2>&1 </dev/null; echo $? >"$RC.new"; mv "$RC.new" "$RC") &', "sh", BIN] + list(a), env=dict(env, OUT=out, RC=rc, **kw))
    until(lambda: os.path.exists(rc), 60)
    return int(open(rc).read()), open(out).read().strip()
def until(f, secs=20):
    end = time.time() + secs
    while time.time() < end:
        v = f()
        if v:
            return v
        time.sleep(0.2)
    return f()
def lines(name):
    p = os.path.join(WORK, name)
    return [json.loads(l) for l in open(p)] if os.path.exists(p) else []
def swaps():
    return [m for m in lines("sent.jsonl") if m["text"].startswith("\U0001F504")]
uid = [0]
def tap(data, msg, chat=4242):
    uid[0] += 1
    with open(os.path.join(WORK, "updates.jsonl"), "a") as f:
        f.write(json.dumps({"update_id": uid[0], "callback_query": {"id": "t%d" % uid[0], "data": data, "message": {"message_id": msg, "chat": {"id": chat}}}}) + "\n")
def button(m):
    return m.get("reply_markup", {}).get("inline_keyboard", [[{}]])[0][0]
def put(path, email, h, d, **kw):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    json.dump(dict({"email": email, "plan": "plus", "use": [h, d], "token": "t-" + email}, **kw), open(path, "w"))
def login(where):
    return json.load(open(os.path.join(where, "auth.json"))) if os.path.exists(os.path.join(where, "auth.json")) else None
def server():
    p = os.path.join(CX, "server.json")
    return json.load(open(p)) if os.path.exists(p) else None
def claude_use(**use):
    p = os.path.join(FAKE, "cswap.json"); st = json.load(open(p)) if os.path.exists(p) else {"active": 1}
    st["use"] = dict(st.get("use", {}), **{k[1:]: v for k, v in use.items()}); json.dump(st, open(p, "w"))
    return http("/api/accounts?fresh=1")
def active():
    return [(a["number"], a["email"]) for a in http("/api/accounts").get("codex_accounts", []) if a["active"]]

procs = [subprocess.Popen([sys.executable, os.path.join(HERE, "fake_telegram.py"), WORK, "7782"])]
def serve():
    p = subprocess.Popen([BIN, "serve"], env=env, stdout=open(os.path.join(WORK, "log"), "a"), stderr=subprocess.STDOUT)
    procs.append(p)
    def up():
        try:
            return urllib.request.urlopen("http://127.0.0.1:%d/health" % PORT, timeout=5).read()
        except OSError:
            return False
    until(up)
    return p
try:
    json.dump({"active": 1, "use": {"1": [12, 40], "2": [3, 10]}}, open(os.path.join(FAKE, "cswap.json"), "w"))
    put(os.path.join(CX, "auth.json"), "one@example.com", 20, 30)
    json.dump({"email": "one@example.com"}, open(os.path.join(CX, "server.json"), "w"))
    daemon = serve()

    print("a Claude account runs low")
    r = http("/api/accounts?fresh=1")
    ok(r["swap"] == {}, "nothing is said while there is room", r["swap"])
    r = claude_use(_1=[93, 40])
    a = r["swap"].get("claude") or {}
    ok(a.get("level") == "low" and a.get("to") == "2" and a.get("why", "").startswith("5 h at 93%"), "at 93% it is low, and the other account is named", r["swap"])
    m = until(lambda: swaps())
    ok(m and "running low" in m[0]["text"] and "Switch to two@example.com (5 h 3%, 7 days 10%)" in m[0]["text"] and button(m[0]).get("text") == "Switch to two@example.com", "Telegram gets a message with a Switch button", m)
    time.sleep(5)  # it looks every 4 s here
    ok(len(swaps()) == 1 and sql("select count(*) from events where kind='account_low'") == "1", "it is said once", [x["text"] for x in swaps()])
    state = lambda: json.load(open(os.path.join(FAKE, "cswap.json")))["active"]
    ok(state() == 1, "nothing is switched without the user")
    r = op("account_switch", {"to": "2"}, pid=os.getpid(), agent="claude")
    ok(not r["ok"] and "only the user" in r["text"] and state() == 1, "a session that tries to switch is refused", r)
    claude_use(_1=[100, 40])
    ok(until(lambda: len(swaps()) == 2) and "at its limit" in swaps()[-1]["text"], "when it is full after all, that is said too", [x["text"] for x in swaps()])
    m = swaps()[-1]
    tap(button(m)["callback_data"], m["message_id"], chat=666); time.sleep(1.5)
    ok(state() == 1, "a stranger's tap does nothing")
    tap(button(m)["callback_data"], m["message_id"])
    ok(until(lambda: state() == 2) and until(lambda: "Switched to Account-2" in lines("sent.jsonl")[-1]["text"]), "a tap on the button switches, and says so", lines("sent.jsonl")[-1])
    r = claude_use(_2=[3, 95])
    a = r["swap"].get("claude") or {}
    ok(a.get("level") == "low" and not a.get("to") and a.get("next") == "one@example.com", "with no room anywhere, the first to get some is named", r["swap"])
    ok(until(lambda: len(swaps()) == 3) and button(swaps()[-1]) == {}, "…in a message without a button", swaps()[-1])

    def tm(*a):
        return subprocess.run(["tmux"] + list(a), env=env, capture_output=True, text=True).stdout
    def sess(n):
        d = os.path.join(WORK, "cx%d" % n); os.makedirs(d)
        tm("new-session", "-d", "-s", "cx%d" % n, "-c", d, "-x", "200", "-y", "50", os.path.join(PROC, "codex") + " 900")
        sid = "01a28896-0000-7000-8000-00000000000%d" % n
        tr = os.path.join(WORK, "rollout-2026-12-18T10-00-00-%s.jsonl" % sid)
        open(tr, "w").write(json.dumps({"type": "session_meta", "payload": {"id": sid, "cwd": d}}) + "\n")
        def h(ev, **kw):
            return http("/hook", {"input": dict(hook_event_name=ev, session_id=sid, cwd=d, transcript_path=tr, **kw), "pid": 0, "pane": "", "agent": "codex"})
        h("SessionStart", source="startup", model="gpt")
        return sid, tr, h, tm("list-panes", "-t", "cx%d" % n, "-F", "#{pane_id}").strip()
    screen = lambda pane: " ".join(tm("capture-pane", "-p", "-J", "-t", pane).split())
    def refuse(tr):  # what Codex writes when it is at its limit
        with open(tr, "a") as f:
            f.write(json.dumps({"timestamp": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000Z"), "type": "event_msg", "payload": {"type": "task_complete", "last_agent_message": None,
                "error": {"message": "You\u2019ve hit your usage limit. Visit https://chatgpt.com/settings/usage or try again at %s." % (datetime.now() + timedelta(hours=2)).strftime("%I:%M %p").lstrip("0"), "codex_error_info": "usage_limit_exceeded"}}}) + "\n")

    print("one Codex login: another plan, another account")
    codex = lambda: (lambda c: (c.get("plan"), [w["pct"] for w in c.get("windows", [])], bool(c.get("reached"))))(http("/api/accounts").get("codex") or {})
    ok(until(lambda: codex() == ("plus", [20, 30], False)), "Codex is asked once how much is used, before its first turn", codex())
    put(os.path.join(CX, "auth.json"), "one@example.com", 100, 30)
    ok(until(lambda: codex() == ("plus", [100, 30], True)), "at its limit", codex())
    O, ot, oh, opane = sess(3)
    refuse(ot); oh("Stop")
    ok(until(lambda: sql("select count(*) from events where kind='limited' and session_id='%s'" % O) == "1"), "its session is parked")
    time.sleep(5)
    ok("update" not in screen(opane), "…and left alone while there is no room", screen(opane))
    put(os.path.join(CX, "auth.json"), "one@example.com", 0, 1, plan="prolite")
    ok(until(lambda: codex() == ("prolite", [0, 1], False)), "a better plan shows without waiting for a turn", codex())
    ok(until(lambda: "update" in screen(opane), 30), "…and the parked session goes on", (screen(opane), sql("select kind, detail from events where session_id='%s'" % O)))
    tm("kill-session", "-t", "cx3")
    put(os.path.join(CX, "auth.json"), "one@example.com", 20, 30)

    print("agents look at both quotas")
    http("/api/accounts?fresh=1")
    for kind in ("claude", "codex"):
        r = op("quota", session=O, agent=kind)
        ok(r["ok"] and re.search(r"^Claude quota: \d+% used\. By window: 5 h \d+%", r["text"]) and "\nCodex quota: 30% used. By window: 5 h 20% (resets " in r["text"] and "@" not in r["text"], "a %s session sees both, and no account names" % kind, r)
    c, out = cli("quota", "codex")
    ok(c == 0 and out.startswith("Codex quota: 30% used") and "Claude" not in out, "the shell command, for one of them", (c, out))
    r = op("quota", {"agent": "oak"})
    ok(not r["ok"] and "claude or codex" in r["text"], "another word is refused", r)

    print("Codex accounts")
    r = http("/api/accounts")
    ok("codex_accounts" not in r and not os.path.exists(SLOTS), "with one account nothing is kept", r.get("codex_accounts"))
    c, out = cli("codex", "add")
    ok(c == 1 and "cancelled" in out and active() == [], "a login that is broken off adds nothing", (c, out))
    c, out = cli("codex", "add", AA_FAKE_LOGIN="one@example.com")
    ok(c == 1 and "already uses" in out and login(CX)["email"] == "one@example.com", "the account in use is not added a second time", (c, out))
    c, out = cli("codex", "add", AA_FAKE_LOGIN="two@example.com")
    ok(c == 0 and "Added two@example.com as Codex account 2" in out, "another one is added", (c, out))
    c, out = cli("codex")
    ok(out.split("\n")[0].split() == "* 1 one@example.com plus 5 h 20% 7 days 30%".split() and out.split("\n")[1].split() == "2 two@example.com plus 5 h 5% 7 days 6%".split(), "each is listed with how much of it is used", out)
    ok(oct(os.stat(os.path.join(SLOTS, "2")).st_mode)[-3:] == "700", "its folder is the user's alone")
    api = json.dumps(http("/api/accounts"))
    ok("t-two" not in api and "t-one" not in open(os.path.join(SLOTS, "accounts.json")).read(), "no login is in what the dashboard gets or in the list on disk")

    put(os.path.join(CX, "auth.json"), "one@example.com", 96, 30)
    http("/api/accounts?fresh=1")
    ok(until(lambda: len(swaps()) == 4) and swaps()[-1]["text"].split("\n")[0].endswith("Codex account is running low") and button(swaps()[-1]).get("text") == "Switch to two@example.com", "Codex running low is said the same way", swaps()[-1])
    r = op("codex_switch", {"to": "2"}, agent="codex", cwd="/tmp/x")
    ok(not r["ok"] and "only the user" in r["text"], "a session that tries to switch is refused", r)
    open(os.path.join(CX, "stuck"), "w").close()
    r = op("codex_switch", {"to": "2"})
    ok(not r["ok"] and "nothing was changed" in r["text"] and login(CX)["email"] == "one@example.com" and login(SLOTS + "/2")["email"] == "two@example.com", "when Codex's server does not stop, nothing changes", r)
    os.remove(os.path.join(CX, "stuck"))

    tap(button(swaps()[-1])["callback_data"], swaps()[-1]["message_id"])
    ok(until(lambda: (server() or {}).get("email") == "two@example.com") and until(lambda: active() == [(2, "two@example.com")]), "a tap switches Codex: its server runs again, with the new login", (server(), active(), lines("sent.jsonl")[-1]))
    ok(login(CX)["email"] == "two@example.com" and login(SLOTS + "/1")["token"] == "t-one@example.com+" and login(SLOTS + "/2") is None, "each login is in one place, as Codex renewed it last", (login(CX), login(SLOTS + "/1"), login(SLOTS + "/2")))
    ok([l[2] for l in lines("codex.log") if l[:2] == ["app-server", "daemon"]][-2:] == ["stop", "restart"], "the server is stopped before the logins change places, and restarted after")
    ok("/usr/bin" in server()["path"], "the new server has a terminal's PATH", server())

    print("a session that is working, and one at its limit")
    W, wt, wh, wpane = sess(1)
    L, lt, lh, lpane = sess(2)
    refuse(lt)
    lh("Stop")
    put(SLOTS + "/1/auth.json", "one@example.com", 4, 30)
    wh("UserPromptSubmit", prompt="train it")
    ok(until(lambda: sql("select count(*) from events where kind='limited' and session_id='%s'" % L) == "1"), "one session is parked on its limit", sql("select kind, detail from events where session_id='%s'" % L))
    c, out = cli("codex", "switch", "1")
    ok(c == 1 and "working in Codex" in out and "--force" in out and active() == [(2, "two@example.com")], "a switch that would cut off work asks first", (c, out))
    tap("swap:codex:1:desk", 7)
    ok(until(lambda: any(button(m).get("text") == "Switch anyway" for m in lines("sent.jsonl"))) and active() == [(2, "two@example.com")], "…on Telegram with a button", lines("sent.jsonl")[-1])
    c, out = cli("codex", "switch", "1", "--force")
    ok(c == 0 and "Switched Codex to one@example.com" in out and server()["email"] == "one@example.com" and login(CX)["use"] == [4, 30] and login(SLOTS + "/2")["token"] == "t-two@example.com+", "with --force it switches back", (c, out, server()))
    ok(until(lambda: "update" in screen(lpane), 30), "the session at its limit goes on with the new account", (screen(lpane), sql("select kind, detail from events where session_id='%s'" % L)))
    ok(until(lambda: "update" in screen(wpane), 30) and until(lambda: "while it worked" in sql("select detail from events where session_id='%s' and kind='resumed'" % W), 5), "the one that was cut off is told to go on", (screen(wpane), sql("select kind, detail from events where session_id='%s'" % W)))
    wh("Stop")

    print("what else can happen to a login")
    os.rename(CX + "/auth.json", SLOTS + "/1/auth.json")   # cut short between the two moves
    daemon.terminate(); daemon.wait()
    os.remove(os.path.join(WORK, "updates.jsonl"))         # Telegram hands out a tap once; the stand-in would again
    daemon = serve()
    ok(until(lambda: active() == [(1, "one@example.com")]) and login(CX) and login(CX)["email"] == "one@example.com", "a switch that was cut short is put back at the next start", (active(), login(CX)))
    put(CX + "/auth.json", "three@example.com", 1, 2)
    r = http("/api/accounts?fresh=1")
    got = {a["email"]: (a["number"], a["active"], a.get("relogin", False)) for a in r["codex_accounts"]}
    ok(got == {"one@example.com": (1, False, True), "two@example.com": (2, False, False), "three@example.com": (3, True, False)}, "someone else who logged in by hand is noticed", got)
    put(SLOTS + "/2/auth.json", "two@example.com", 1, 2, dead=True)
    r = op("codex_switch", {"to": "2"})
    ok(not r["ok"] and "does not work" in r["text"] and login(CX)["email"] == "three@example.com" and server()["email"] == "one@example.com", "a login that no longer works is not switched to", r)
    c, out = cli("codex", "add", AA_FAKE_LOGIN="two@example.com")
    ok(c == 0 and "account 2, two@example.com, is logged in again" in out.lower() and not login(SLOTS + "/2").get("dead") and sorted(os.listdir(SLOTS)) in (["1", "2", "accounts.json"], ["1", "2", "3", "accounts.json"]), "logging in as it again repairs it", (c, out, os.listdir(SLOTS)))
    r = op("codex_remove", {"account": "3"})
    ok(not r["ok"] and login(CX), "the account in use cannot be removed", r)
    r = op("codex_remove", {"account": "2"})
    ok(r["ok"] and not os.path.exists(SLOTS + "/2") and "two@example.com" not in json.dumps(http("/api/accounts")["codex_accounts"]), "another one can", r)
    ok(touched(WORK, sql) == [], "the sessions open on this computer were left alone", touched(WORK, sql))
finally:
    subprocess.run(["tmux", "kill-server"], env=env, stderr=subprocess.DEVNULL)
    for p in procs:
        p.terminate()
    time.sleep(0.5)
    subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], stderr=subprocess.DEVNULL)

print("\n%d failed" % len(fails) if fails else "\nall passed")
for f in fails:
    print("  - " + f)
sys.exit(1 if fails else 0)

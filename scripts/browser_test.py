"""Clicks the dashboard's buttons in a real (headless) Chrome, against a scratch supervisor and database.
The end-to-end test talks to the API; this one makes sure a click on a button actually gets there.

    make build && python3 scripts/browser_test.py ./agent-agent

It runs its sections in six groups side by side, each with a database, a supervisor and a Chrome of its
own. A group's number after the binary runs only that one.

Needs node, a Chrome (chrome-headless-shell when it is installed, or CHROME=<path>) and a local Postgres (PGHOST / PGPORT as for integration_test.py)."""
import json, os, re, shutil, subprocess, sys, tempfile, time, urllib.request

BIN = os.path.abspath(sys.argv[1])
HERE = os.path.dirname(os.path.abspath(__file__))
GROUPS = [["session page", "rules page"], ["send dialog", "messages page", "claude and codex page"],  # the page lists what the dialog sent
          ["new agent", "claude accounts"], ["activity page", "folders"], ["sessions page", "goals page", "supervisor away"], ["task board", "storage", "resources page", "rename"], ["sessions map", "metrics page"]]
if len(sys.argv) < 3:
    runs = [subprocess.Popen([sys.executable, os.path.abspath(__file__), BIN, str(i)], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True) for i in range(len(GROUPS))]
    outs = [r.communicate()[0] for r in runs]
    print("\n".join(o.rsplit("\n\n", 1)[0] for o in outs))
    bad = sum(o.count("\n  FAIL ") for o in outs)
    broke = [i for i, r in enumerate(runs) if r.returncode and "\n  FAIL " not in outs[i]]
    print("\n" + ("all passed" if not bad and not broke else "%d failed%s" % (bad, ", group %s broke off" % broke if broke else "")))
    sys.exit(1 if bad or broke else 0)
PART, T0 = int(sys.argv[2]), time.time()
WORK = os.path.join(tempfile.gettempdir(), "agent-agent-bt%d" % PART)
shutil.rmtree(WORK, ignore_errors=True)
os.makedirs(os.path.join(WORK, "home"))
PGHOST, PGPORT = os.environ.get("PGHOST", "/tmp"), os.environ.get("PGPORT", "5432")
PSQL = ["psql", "-h", PGHOST, "-p", PGPORT, "-q"]
DB, PORT = "agent_agent_browser_test%d" % PART, 7820 + PART  # clear of the ports integration_test.py uses
URL = "http://127.0.0.1:%d" % PORT
SID = "eeeeeeee-0000-0000-0000-000000000005"

def post(path, body):
    r = urllib.request.Request(URL + path, data=json.dumps(body).encode(), headers={"Content-Type": "application/json"})
    return json.loads(urllib.request.urlopen(r, timeout=20).read() or b"{}")
def hook(ev, **kw):
    return post("/hook", {"input": dict(hook_event_name=ev, session_id=SID, cwd="/tmp/clickproj", transcript_path="", **kw), "pid": 0, "pane": ""})
def sql(q):
    return subprocess.run(PSQL + ["-At", "-c", q, DB], capture_output=True, text=True).stdout.strip()

fails, ran = [], []
def section(title):
    assert any(title in g for g in GROUPS), title + " is in no group, so it would never run"
    if title not in GROUPS[PART]:
        return False
    print(title)
    ran.append(title)
    return True
def ok(cond, what, detail=""):
    print(("  ok   " if cond else "  FAIL ") + what + ((" :: " + str(detail)[:600]) if (detail and not cond) else ""))
    if not cond:
        fails.append(what)

def click(scope, act):
    return "(() => { const el = document.querySelector('%s [data-act=\"%s\"]'); if (!el) return 'no %s button'; el.click(); return 'clicked'; })()" % (scope, act, act)
CONFIRM = "(() => { const el = document.querySelector('.scrim:not([hidden]) [data-go]'); if (!el) return 'no dialog'; el.click(); return 'clicked'; })()"
GOAL = "(() => [...document.querySelectorAll('.goal-acts button')].map((x) => x.textContent.trim()).join('|') + ' / ' + (document.querySelector('.card-head .pill') || {}).textContent)()"
CARD = "(() => (document.querySelector('.card-head p') || {}).textContent || '')()"
SELECTED = "(() => { const el = document.querySelector('.dd.jm .dd-val'); return el ? el.textContent : 'no dropdown'; })()"
NATIVE = "(() => document.querySelectorAll('select').length)()"
def open_dd(which):
    """Click the dropdown's button; returns its options when the themed menu is showing."""
    return "(() => { const dd = document.querySelector('input[data-jm=\"%s\"]')?.closest('.dd'); if (!dd) return 'no dropdown'; dd.querySelector('.dd-btn').click(); const m = dd.querySelector('.dd-menu'); return m.hidden ? 'menu did not open' : [...m.querySelectorAll('[data-dd]')].map((o) => o.textContent.trim()).join('|'); })()" % which
def choose(which, model):
    return "(() => { const o = document.querySelector('input[data-jm=\"%s\"]')?.closest('.dd').querySelector('.dd-menu:not([hidden]) [data-dd=\"%s\"]'); if (!o) return 'no such option showing'; o.click(); return 'clicked'; })()" % (which, model)
TOAST = "(async () => { for (let i = 0; i < 20 && !document.querySelector('.toast'); i++) await new Promise((r) => setTimeout(r, 200)); return (document.querySelector('.toast') || {}).textContent || 'no toast'; })()"

def browse(page, *steps, size=None):
    """Run the steps in the page; returns (what each step returned, the rest of the output)."""
    env = dict(os.environ, W=str(size[0]), H=str(size[1])) if size else None
    out = subprocess.run(["node", os.path.join(HERE, "cdp.mjs"), URL + "/" + page] + list(steps), capture_output=True, text=True, env=env)
    vals = [json.loads(l.split(": ", 1)[1]) for l in out.stdout.splitlines() if l.startswith("step ")]
    return vals, out.stdout + out.stderr
# a page laid out by the window's height: a screen and a half or so, and nothing in it is squeezed to nothing
FITS = "(() => document.documentElement.scrollHeight <= innerHeight * 1.75 && [...document.querySelectorAll('.pane')].every((p) => p.clientHeight > 120) ? 'fits' : 'page ' + document.documentElement.scrollHeight + ' of ' + innerHeight + ', panes ' + [...document.querySelectorAll('.pane')].map((p) => p.clientHeight))()"
def fits(page):
    got = [browse(page, FITS, size=x) for x in ((1440, 900), (1280, 720))]
    ok(all(v == ["fits"] and "EXCEPTION" not in log for v, log in got), "it stays about a screen and a half, also on a small laptop", got)
def events():
    return sql("select coalesce(string_agg(kind, ',' order by id), '') from events where kind like 'goal_%' and kind <> 'goal_set'")
def fresh_goal():
    sql("delete from events; delete from goals")
    hook("UserPromptSubmit", prompt="goal: make it 100x banger")

subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], check=True, stderr=subprocess.DEVNULL)
subprocess.run(PSQL + ["-c", "CREATE DATABASE " + DB, "postgres"], check=True)
os.makedirs(os.path.join(WORK, "fakebin"))   # "claude" is a stand-in, for the button that has a model write the message
shutil.copy(os.path.join(HERE, "fake_judge.py"), os.path.join(WORK, "fakebin", "claude"))
shutil.copy(os.path.join(HERE, "fake_cswap.py"), os.path.join(WORK, "fakebin", "cswap"))  # claude-swap, for the accounts menu
shutil.copy(os.path.join(HERE, "fake_codex.py"), os.path.join(WORK, "fakebin", "codex")); os.chmod(os.path.join(WORK, "fakebin", "codex"), 0o755)
from isolate import isolate, touched
isolate(WORK)
env = dict(os.environ, AA_MEM_LIMIT="0", PATH=os.path.join(WORK, "fakebin") + os.pathsep + os.environ["PATH"], HOME=os.path.join(WORK, "home"), AA_CLAUDE_TMP=os.path.join(WORK, "claude-tmp"), AA_DSN="postgres:///%s?host=%s&port=%s" % (DB, PGHOST, PGPORT), AA_JUDGE="none",
           AA_RESTORE="0", AA_RULE_CHECK="0", AA_PAIR_READ="0", AA_AUTO_RESUME="0", AA_MSG_WAKE="10h", AA_IDLE_WAKE="10h", AA_DIGEST_AT="", AA_BACKUP_AT="", AA_ADDR="127.0.0.1:%d" % PORT, AA_MACHINE="browsertest")
env.pop("CODEX_HOME", None)  # never the real Codex conversations
# Codex's quota comes from its rollouts: one turn's worth, written the way Codex writes it
cxday = os.path.join(WORK, "home", ".codex", "sessions", time.strftime("%Y/%m/%d"))
os.makedirs(cxday)
with open(os.path.join(cxday, "rollout-2026-12-19T09-00-00-01a28900-0000-7000-8000-0000000000aa.jsonl"), "w") as f:
    f.write(json.dumps({"timestamp": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "type": "event_msg", "payload": {"type": "token_count", "info": None, "rate_limits": {"limit_id": "codex",
        "primary": {"used_percent": 40.0, "window_minutes": 300, "resets_at": int(time.time()) + 7200}, "secondary": {"used_percent": 53.0, "window_minutes": 10080, "resets_at": int(time.time()) + 300000},
        "plan_type": "plus", "rate_limit_reached_type": None}}}) + "\n")
shutil.copy(os.path.join(HERE, "fake_ssh.py"), os.path.join(WORK, "fakebin", "ssh"))  # GPU boxes are read over ssh: never a real one here
os.makedirs(os.path.join(WORK, "home", ".agent-agent"), exist_ok=True)
with open(os.path.join(WORK, "home", ".agent-agent", "boxes.json"), "w") as f:
    json.dump([{"name": "b300-node4", "aka": ["node-4"], "ssh": ["fakebox"]}], f)
daemon = subprocess.Popen([BIN, "serve"], env=env, stdout=open(os.path.join(WORK, "log"), "w"), stderr=subprocess.STDOUT)
try:
    time.sleep(2.5)
    for _ in range(80):  # longer on a busy computer
        try:
            urllib.request.urlopen(URL + "/health", timeout=5).read()
            break
        except OSError:
            time.sleep(0.25)
    hook("SessionStart", source="startup")
    session = "session.html?id=" + SID
    name = sql("select name from sessions where id='%s'" % SID)

    if section("session page"):
        fresh_goal()
        v, log = browse(session, GOAL, click(".goal-acts", "pause"), GOAL, click(".goal-acts", "unpause"), GOAL)
        ok("EXCEPTION" not in log, "no script error", log)
        ok(v[:1] == ["Pause|Mark done|Change / Active"], "an active goal offers Pause", v)
        ok(v[2:3] == ["Resume|Mark done|New goal / Paused"], "after a click on Pause the goal shows as paused, and the button is Resume", v)
        ok(v[4:5] == ["Pause|Mark done|Change / Active"], "after a click on Resume it is active again", v)
        ok(events() == "goal_paused,goal_resumed", "both clicks reached the supervisor", events())

        fresh_goal()
        v, log = browse(session, click(".goal-acts", "pause"), click(".goal-acts", "done"), CONFIRM, GOAL)
        ok("EXCEPTION" not in log and events() == "goal_paused,goal_done", "Mark done works, on a paused goal too", (events(), log))

        fresh_goal()
        sql("update goals set note=(select string_agg('12-12 09:40 step '||i||' '||repeat('x',90), E'\\n' order by i) from generate_series(1,400) i)")
        size = len(urllib.request.urlopen(URL + "/api/state", timeout=20).read())
        v, log = browse(session, "(() => [document.querySelector('#notes-more').textContent.includes('step 1 '), document.querySelector('.notes').textContent.includes('step 400 ')])()",
                        "(async () => { document.querySelector('#notes-more').open = true; for (let i = 0; i < 50 && !document.querySelector('#notes-more').textContent.includes('step 1 '); i++) await new Promise((r) => setTimeout(r, 200)); return [document.querySelector('#notes-more').textContent.includes('step 1 '), document.querySelectorAll('.notes .n').length]; })()",
                        "(async () => { await fetch('/op', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ op: 'goal_progress', session: '%s', args: { note: 'one more' } }) }); await new Promise((r) => setTimeout(r, 7000)); return [document.querySelector('#notes-more').open, document.querySelectorAll('.notes .n').length]; })()" % SID)
        ok("EXCEPTION" not in log and v == [[False, True], [True, 403], [True, 404]] and size < 40000, "a long goal comes with its newest notes, and all of them once unfolded", (size, v, log))

        fresh_goal()
        v, log = browse(session, click(".page-head .actions", "wake"), TOAST)
        ok("EXCEPTION" not in log and "terminal" in (v[1:2] or [""])[0], "a button that fails says why", (v, log))

        fresh_goal()
        v, log = browse(session, NATIVE, open_dd(SID), choose(SID, "sonnet"), CARD, SELECTED)
        ok("EXCEPTION" not in log and v[:2] == [0, "Default (haiku)|haiku|sonnet|opus|fable"], "the model menu is the dashboard's own dropdown, not the browser's", (v, log))
        ok(v[2:3] == ["clicked"] and sql("select judge_model from sessions where id='%s'" % SID) == "sonnet", "choosing a model on the session page sets it for that session", (v, log))
        ok("the sonnet model reads" in (v[3:4] or [""])[0] and v[4:5] == ["sonnet"], "…and the page says which model checks it", v)

    if section("send dialog"):
        DLG = "(() => { const s = document.querySelector('.scrim[data-send]'); return [location.search, s ? s.querySelector('#sd-to').value : 'closed', s ? s.querySelector('#sd-body').value : '', s ? s.querySelector('#sd-hint').textContent : ''].join(' / '); })()"
        CANCEL = "(() => { document.querySelector('.scrim[data-send] [data-close]').click(); return 'clicked'; })()"
        v, log = browse(session, click(".page-head .actions", "send"), DLG, CANCEL, DLG, "(() => { history.forward(); return 'forward'; })()", DLG, "(() => { history.back(); return 'back'; })()", DLG)
        ok("EXCEPTION" not in log and v[1:2] == ["?id=%s&send=%s / %s /  / " % (SID, name, name)], "opening the Send dialog puts it in the address", (v, log))
        ok(v[3:4] == ["?id=%s / closed /  / " % SID], "closing it takes it out again", v)
        ok(v[5:6] == ["?id=%s&send=%s / %s /  / " % (SID, name, name)] and v[7:8] == ["?id=%s / closed /  / " % SID], "Forward opens it and Back closes it", v)
        TYPE = "(() => { document.querySelector('#sd-body').value = 'use box 1022'; document.querySelector('#sd-ai').click(); return 'clicked'; })()"
        UNDO = "(() => { const b = document.querySelector('#sd-undo'); if (!b) return 'no undo'; b.click(); return 'clicked'; })()"
        v, log = browse(session + "&send=" + name, DLG, TYPE, "1", DLG, UNDO, DLG, CONFIRM, TOAST, DLG)
        ok("EXCEPTION" not in log and v[:1] == ["?id=%s&send=%s / %s /  / " % (SID, name, name)], "a link with send= in it opens the dialog for that session", (v, log))
        ok("/ Written out: use box 1022 / took the note as it is Read it before you send." in (v[3:4] or [""])[0], "Write it with Claude fills the box with the model's message", v)
        ok(sql("select count(*) from messages") == "1" and "not sent yet" in sql("select detail from events where kind='message_drafted'"), "…and sends nothing by itself: the one message is from the click on Send", sql("select count(*) from messages"))
        ok(v[5:6] == ["?id=%s&send=%s / %s / use box 1022 / " % (SID, name, name)], "the note can be put back", v)
        ok(sql("select body from messages") == "use box 1022" and v[8:9] == ["?id=%s / closed /  / " % SID], "Send sends what is in the box, and the address is clean again", (v, sql("select body from messages")))
        two = "99999999-0000-0000-0000-0000000000e2"  # everyone is more than one
        post("/hook", {"input": {"hook_event_name": "SessionStart", "session_id": two, "cwd": "/tmp/second", "transcript_path": "", "source": "startup"}, "pid": 0, "pane": ""})
        v, log = browse("index.html?send=all", DLG, "(() => { document.querySelector('#sd-ai').click(); return 'clicked'; })()", DLG)
        ok("EXCEPTION" not in log and v[:1] == ["?send=all / all /  / "] and "few words" in (v[2:3] or [""])[0], "send=all opens it for everyone; with an empty box Claude asks for a note", (v, log))
        sql("delete from events where session_id='%s'; delete from sessions where id='%s'" % (two, two))

    if section("sessions page"):
        v, log = browse("index.html", NATIVE, open_dd("all"), choose("all", "opus"), TOAST)
        envfile = open(os.path.join(WORK, "home", ".agent-agent", "env")).read()
        ok("EXCEPTION" not in log and "AA_JUDGE_MODEL=opus" in envfile and sql("select judge_model from sessions where id='%s'" % SID) == "", "choosing a model on the Sessions page sets it for every session", (v, envfile, log))
        ok(v[:2] == [0, "haiku|sonnet|opus|fable"], "…from the same kind of dropdown", v)
        v, log = browse(session, SELECTED)
        ok(v[:1] == ["Default (opus)"], "the session then follows it", v)
        fresh_goal()
        v, log = browse("index.html?view=list", click(".gcell", "pause"), click(".gcell", "unpause"))
        ok("EXCEPTION" not in log and events() == "goal_paused,goal_resumed", "Pause and Resume in the goal cell work", (v, events(), log))
        v, log = browse("index.html?view=list", click(".tbl .menu", "pause"), click(".tbl .menu", "unpause"), click(".tbl .menu", "cancel"), CONFIRM)
        ok("EXCEPTION" not in log and events() == "goal_paused,goal_resumed,goal_paused,goal_resumed,goal_cancelled", "so do the row menu's Pause, Resume and Drop", (v, events(), log))

    if section("new agent"):
        # started for real, in tmux, with stand-ins for claude and codex that write down how they were called
        tmuxdir, calls, proj = (os.path.join(WORK, d) for d in ("tmux", "calls", "it's new"))
        for d in (tmuxdir, calls, proj): os.makedirs(d, exist_ok=True)
        os.makedirs(os.path.join(WORK, "home", ".codex"), exist_ok=True)
        json.dump({"models": [{"slug": "gpt-a", "display_name": "GPT-A", "visibility": "list", "supported_reasoning_levels": [{"effort": "low"}, {"effort": "ultra"}]},
                              {"slug": "gpt-hidden", "visibility": "hide"}]}, open(os.path.join(WORK, "home", ".codex", "models_cache.json"), "w"))
        PORT2, bins = PORT + 20, os.path.join(WORK, "startbin"); os.makedirs(bins, exist_ok=True)
        for n in ("claude", "codex"):
            with open(os.path.join(bins, n), "w") as f:
                f.write("#!%s\nimport json, os, sys, time\njson.dump({'args': sys.argv[1:], 'cwd': os.getcwd(), 'pid': os.getpid()}, open('%s/%s.tmp', 'w')); os.rename('%s/%s.tmp', '%s/%s'); time.sleep(60)\n" % (sys.executable, calls, n, calls, n, calls, n))
            os.chmod(os.path.join(bins, n), 0o755)
        env2 = dict(env, AA_ADDR="127.0.0.1:%d" % PORT2, AA_TARGET="tmux", TMUX_TMPDIR=tmuxdir, PATH=bins + os.pathsep + env["PATH"])
        d2 = subprocess.Popen([BIN, "serve"], env=env2, stdout=open(os.path.join(WORK, "log2"), "w"), stderr=subprocess.STDOUT)
        def op2(name, args, **kw):
            r = urllib.request.Request("http://127.0.0.1:%d/op" % PORT2, data=json.dumps(dict(op=name, args=args, **kw)).encode(), headers={"Content-Type": "application/json"})
            return json.loads(urllib.request.urlopen(r, timeout=20).read())
        def called(n):
            for _ in range(100):
                if os.path.exists(os.path.join(calls, n)):
                    d = json.load(open(os.path.join(calls, n))); os.remove(os.path.join(calls, n)); return d
                time.sleep(0.1)
            return {"args": ["nothing was started"], "cwd": "", "pid": 0}
        def named(want):
            for _ in range(60):
                if sql("select count(*) from sessions where name='%s'" % want) == "1": return True
                time.sleep(0.2)
            return False
        try:
            for _ in range(80):
                try: urllib.request.urlopen("http://127.0.0.1:%d/health" % PORT2, timeout=5).read(); break
                except OSError: time.sleep(0.25)
            keep, URL = URL, "http://127.0.0.1:%d" % PORT2
            js = lambda s: "(() => { %s })()" % s
            setv = lambda i, v: js("const e = document.querySelector('#%s'); e.value = %s; return e.value;" % (i, json.dumps(v)))
            pickv = lambda i, v: js("const o = document.querySelector('#%s').closest('.dd').querySelector('[data-dd=\"%s\"]'); if (!o) return 'no such option'; o.click(); return document.querySelector('#%s').value;" % (i, v, i))
            v, log = browse("index.html", js("document.querySelector('#na').click()"), js("return document.querySelector('.modal-head p').textContent"),
                            setv("na-dir", proj), pickv("na-mv", "claude-opus-5-6"), pickv("na-ev", "max"), setv("na-name", "login tests"), setv("na-msg", "say it's \"fine\" $HOME"), CONFIRM, TOAST)
            c = called("claude")
            ok("EXCEPTION" not in log and "tmux" in (v[1:2] or [""])[0], "New agent says where it opens", (v, log))
            a = c["args"]
            ok(a[:1] == ["--session-id"] and a[2:] == ["--model", "claude-opus-5-6", "--effort", "max", "--", "say it's \"fine\" $HOME"], "Claude Code starts on the model, effort and first message chosen", (a, v))
            ok(os.path.realpath(c["cwd"]) == os.path.realpath(proj), "…in the folder chosen", c)
            post("/hook", {"input": dict(hook_event_name="SessionStart", session_id=a[1], cwd=proj, transcript_path="", source="startup"), "pid": 0, "pane": ""})
            ok(named("login-tests"), "…and gets its name when it reports in", sql("select name from sessions"))
            v, log = browse("index.html", js("document.querySelector('#na').click()"), js("document.querySelector('#na-kind [data-k=codex]').click(); return [...document.querySelector('#na-mv').closest('.dd').querySelectorAll('[data-dd]')].map((x) => x.dataset.dd).join()"),
                            pickv("na-mv", "gpt-a"), js("return [...document.querySelector('#na-ev').closest('.dd').querySelectorAll('[data-dd]')].map((x) => x.dataset.dd).join()"), pickv("na-ev", "ultra"),
                            setv("na-dir", proj), setv("na-name", "listener"), js("document.querySelector('#na-yolo').checked = true"), CONFIRM, TOAST)
            c = called("codex")
            ok(v[1:2] == [",gpt-a"] and v[3:4] == [",low,ultra"], "Codex offers its own models, and the efforts of the one chosen", (v, log))
            a = c["args"]
            ok(a[:5] == ["-m", "gpt-a", "-c", 'model_reasoning_effort="ultra"', "--dangerously-bypass-approvals-and-sandbox"] and "You are connected" in a[-1], "Codex starts on them, with a first message so that it joins", (a, v))
            post("/hook", {"input": dict(hook_event_name="SessionStart", session_id="01a28896-0000-7000-8000-0000000000bb", cwd=proj, transcript_path="", source="startup"), "pid": 0, "pane": "", "agent": "codex"})
            sql("update sessions set pid=%d where id='01a28896-0000-7000-8000-0000000000bb'" % c["pid"])
            ok(named("listener"), "…and is known by its terminal, and named", sql("select name, pid from sessions"))
            v, log = browse("session.html?id=01a28896-0000-7000-8000-0000000000bb", js("document.querySelector('.runbox [data-act=run]').click()"), "new Promise((r) => setTimeout(r, 500))",
                            js("return [...document.querySelector('#rm').closest('.dd').querySelectorAll('[data-dd]')].map((x) => x.dataset.dd).join()"), pickv("rm", "gpt-a"), pickv("re", "ultra"), CONFIRM,
                            "new Promise((r) => setTimeout(r, 800))", js("return document.querySelector('.scrim [data-err]').textContent"))
            ok("EXCEPTION" not in log and v[2:3] == [",gpt-a"] and v[4:5] == ["ultra"] and "Codex's server is not running" in (v[7:8] or [""])[0], "a Codex session's model and effort can be changed from its page", (v, log))
            r = op2("start", {"agent": "claude", "cwd": proj + "/none"})
            ok(not r["ok"] and "no folder" in r["text"], "a folder that is not there is refused", r)
            r = op2("start", {"agent": "codex", "cwd": proj, "model": "gpt-a", "effort": "max"})
            ok(not r["ok"] and "low, ultra" in r["text"], "an effort the model does not have is refused", r)
            r = op2("start", {"agent": "claude", "cwd": proj, "name": "listener"})
            ok(not r["ok"] and "taken" in r["text"], "a name in use is refused", r)
            r = op2("start", {"agent": "claude", "cwd": proj}, session=SID)
            ok(not r["ok"] and "the user starts" in r["text"], "a session cannot start one", r)
            ok(not os.listdir(calls), "…and nothing was started for those", os.listdir(calls))
            r = subprocess.run([BIN, "new", "claude", proj, "--effort", "low", "--", "from", "the", "shell"], env=env2, capture_output=True, text=True)
            ok(r.returncode == 0 and called("claude")["args"][2:] == ["--effort", "low", "--", "from the shell"], "agent-agent new does the same", r.stdout + r.stderr)
        finally:
            URL = keep
            subprocess.run(["tmux", "kill-server"], env=dict(os.environ, TMUX_TMPDIR=tmuxdir), stderr=subprocess.DEVNULL)
            d2.terminate(); d2.wait(10)

    if section("sessions map"):
        # one session in each lane, and one that has exited. The supervisor also lists the sessions that
        # really run on this computer, so these checks look for the ones made here.
        me = "eeeeeeee-0000-0000-0000-0000000001%02d"
        for i, name in enumerate(["busybee", "stuck", "sleeper", "resting", "gone"]):
            post("/hook", {"input": dict(hook_event_name="SessionStart", session_id=me % i, cwd="/tmp/map/" + ("pair" if i < 2 else name), transcript_path="", source="startup"), "pid": 0, "pane": ""})
            sql("update sessions set name='%s', named=true, status='%s', idle_since=now() - interval '%d minutes' where id='%s'" % (name, ["busy", "idle", "idle", "idle", "ended"][i], 10 + i, me % i))
        sql("update sessions set status='idle' where id='%s'" % SID)
        sql("insert into goals (session_id, text, status, note, recheck_at, max_nudges) values ('%s', 'ship it', 'blocked', 'Which box may I use?', null, 25), ('%s', 'train it', 'active', '', now() + interval '30 minutes', 25), ('%s', 'write it', 'done', '', null, 25)" % (me % 1, me % 2, me % 3))
        sql("insert into samples (at, session_id, status) select now() - (i || ' minutes')::interval, '%s', case when i < 12 then 'busy' else 'idle' end from generate_series(1, 60) i on conflict do nothing" % (me % 0))
        LANES = "(() => [...document.querySelectorAll('#map .fl-lane')].map((l) => l.querySelector('h2').childNodes[1].textContent + ':' + [...l.querySelectorAll('.fl-t b')].map((b) => b.textContent).sort()).join(' | '))()"
        NEEDS = "(() => [...document.querySelectorAll('#attn .fl-card')].map((c) => [c.querySelector('b').textContent, c.querySelector('p').textContent, c.querySelector('[data-act=send]') ? 'can answer' : ''].join(' / ')).join(' | '))()"
        BAR = "(() => [...document.querySelectorAll('#fbar button')].map((b) => b.textContent).join(' | '))()"
        PEEK = "(() => { const p = document.querySelector('#peek'); return p.hidden ? 'closed' : [p.querySelector('h2').textContent, (p.querySelector('.pk-g') || {}).textContent, p.querySelectorAll('.fl-strip rect.w').length > 0].join(' / '); })()"
        def tap(sel):
            return "(() => { const b = document.querySelector('%s'); if (!b) return 'nothing to click'; b.click(); return 'clicked'; })()" % sel
        ESC = "(() => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); return 'esc'; })()"
        v, log = browse("index.html?view=tiles", LANES, NEEDS, BAR, tap('.fl-t[href*="%s"]' % (me % 0)), PEEK, tap('.fl-t[href*="%s"]' % (me % 2)), PEEK, ESC, PEEK)
        ok("EXCEPTION" not in log and [any(l.startswith(lane) and name in re.split("[:,]", l) for l in v[0].split(" | ")) for lane, name in (("Working", "busybee"), ("Waiting", "sleeper"), ("Quiet", "resting"), ("Quiet", "clickproj"))] == [True] * 4 and "gone" not in re.split("[:, ]", v[0]), "the map puts each session in the lane for what it needs, and leaves out the exited one", (v, log))
        ok("stuck / Which box may I use? / can answer" in v[1].split(" | "), "one that needs you is at the top with its question and a way to answer", v)
        n = [int(x) for x in re.findall(r"\d+", v[2])]
        ok(re.sub(r"\d+ ", "", v[2]) == "Need you | Working | Waiting | Quiet" and n[0] == v[1].count(" | ") + 1 and n[1:] == [l.count(",") + 1 for l in v[0].split(" | ")], "the bar counts the lanes", v)
        ok(v[4] == "busybee /  / true" and v[6].startswith("sleeper / train it"), "a click on a tile opens it at the side, with its goal and its last three hours", v)
        ok(v[8] == "closed", "Esc closes it", v)
        v, log = browse("index.html?view=tiles", tap('#fbar [data-f="working"]'), LANES, tap('#fbar [data-f="working"]'), LANES, tap("#grp"), "(() => [...document.querySelectorAll('#map .fl-box')].map((b) => b.querySelector('h2 span').textContent + ':' + b.querySelectorAll('.fl-t').length).sort().join(','))()", tap('#view [data-v="list"]'), "(() => [document.querySelector('#map').hidden, document.querySelectorAll('#rows tr[data-href]').length].join('/'))()")
        ok("EXCEPTION" not in log and v[1].startswith("Working:") and "|" not in v[1] and v[3].count("|") == 2, "a click on the bar shows one lane, a second click all of them", (v, log))
        ok("pair:2" in v[5] and "sleeper:1" in v[5], "Group by folder boxes the tiles by folder", v)
        ok(v[7] == "true/%d" % sum(int(x.rsplit(":", 1)[1]) for x in v[5].split(",")), "and List shows the same sessions as rows", v)
        # the other tabs show the same sessions in the same lanes
        sql("insert into messages (from_session, from_name, to_session, body) values ('%s', 'busybee', '%s', 'over to you')" % (me % 0, me % 1))
        TIME = "(() => [...document.querySelectorAll('.tm section')].map((x) => x.getAttribute('aria-label') + ':' + [...x.querySelectorAll('.tm-r')].map((r) => r.querySelector('.tm-n a').textContent + (r.querySelector('.fl-strip .w') ? '+worked' : '') + (r.querySelector('[data-act=send]') ? '+answer' : '')).sort()).join(' | '))()"
        COLS = "(() => [...document.querySelectorAll('.co-c')].map((x) => x.querySelector('h2').childNodes[1].textContent + ' ' + x.querySelector('h2 b').textContent + ':' + [...x.querySelectorAll('.co-h a')].map((a) => a.textContent).sort()).join(' | '))()"
        CLASH = "const hit = (l) => l.some((a, i) => l.some((b, j) => j < i && a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1)), box = (q) => [...document.querySelectorAll(q)].map((x) => x.getBoundingClientRect());"
        SWARM = "(async () => { for (let i = 0; i < 40 && !document.querySelector('.sw-n'); i++) await new Promise((r) => setTimeout(r, 250)); " + CLASH + " return [document.querySelectorAll('.sw-n').length, document.querySelectorAll('.sw-n.needs .q').length === document.querySelectorAll('.sw-i').length, document.querySelectorAll('.sw-l path[data-a=\"%s\"][data-b=\"%s\"]').length, hit(box('.sw-b')) || hit(box('.sw-n text:last-child')) ? 'overlap' : 'clear'].join('/'); })()" % (me % 0, me % 1)
        v, log = browse("index.html?view=list", tap('#tabs [data-v="timeline"]'), TIME, tap('.tm-r[data-peek="%s"]' % (me % 2)), PEEK, tap('#tabs [data-v="swarm"]'), SWARM, "(() => { document.querySelector('.sw-n[data-peek=\"%s\"]').dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true })); return 'clicked'; })()" % (me % 1), PEEK, tap('#tabs [data-v="columns"]'), COLS, "location.search")
        lanes_of = lambda t: {x.split(":", 1)[0]: x.split(":", 1)[1].split(",") for x in t.split(" | ")}
        t = lanes_of(v[1])
        ok("EXCEPTION" not in log and "stuck+answer" in t["Needs you"] and "busybee+worked" in t["Working"] and "sleeper" in t["Waiting"] and "resting" in t["Quiet"], "the Timeline tab has a line per session by what it needs, with its hours and a way to answer", (v, log))
        ok(v[3].startswith("sleeper / train it"), "a click on a line opens it at the side", v)
        total = sum(len(x) for x in t.values())
        ok(v[5] == "%d/true/1/clear" % total, "the Swarm tab has a circle per session, a line between two that wrote to each other, and nothing overlaps", (v[5], total))
        ok(v[7].startswith("stuck / ship it"), "a click on a circle opens it at the side", v)
        c = lanes_of(v[9])
        ok(sorted(k.rsplit(" ", 1)[0] for k in c) == ["Needs you", "Quiet", "Waiting", "Working"] and all(int(k.rsplit(" ", 1)[1]) == len(x) for k, x in c.items()) and sum(len(x) for x in c.values()) == total, "the Columns tab has the same sessions, counted per column", (c, total))
        ok(v[10] == "?view=columns", "the address names the tab", v)
        WHERE = "(() => document.querySelector('#tabs [aria-pressed=true]').textContent + ' ' + location.search + location.hash)()"
        BACK = "new Promise((r) => { history.back(); setTimeout(() => r('back'), 400); })"
        v, log = browse("index.html", WHERE, tap('#tabs [data-v="timeline"]'), tap('#tabs [data-v="map"]'), WHERE, BACK, WHERE, tap('.topbar a[href="index.html#working"]'), WHERE, BACK, BACK, WHERE)
        ok("EXCEPTION" not in log and v == ["Swarm ", "clicked", "clicked", "Tiles ?view=tiles", "back", "Timeline ?view=timeline", "clicked", "Timeline ?view=timeline#working", "back", "back", "Swarm "], "the page opens on the swarm, a tab goes in the address, Back returns to the tab before, and the top bar filters the open tab", (v, log))
        # a Codex terminal nobody typed in yet has its place in its folder, in every tab
        FRESH = "(() => { const st = UI.state(); st.pending = [{ pid: 4242, cwd: '/tmp/newfolder', started: new Date().toISOString(), host: 'vscode', agent: 'codex' }, { pid: 4243, cwd: st.sessions[0].cwd, started: new Date().toISOString(), host: 'vscode', agent: 'codex' }]; document.querySelector('#q').dispatchEvent(new Event('input')); " + CLASH + " return [document.querySelectorAll('.sw-n.new, .fl-t.new, .tm-r.new, tr.pend').length, hit(box('.sw-b')) || hit(box('.sw-n text:last-child')) ? 'overlap' : 'clear', /2 Codex terminals wait for you to type/.test(document.body.textContent) || document.querySelectorAll('tr.pend').length === 2].join('/'); })()"
        v, log = browse("index.html", FRESH, tap('#tabs [data-v="timeline"]'), FRESH, tap('#tabs [data-v="map"]'), FRESH, tap('#grp'), FRESH, tap('#view [data-v="list"]'), FRESH)
        ok("EXCEPTION" not in log and v[::2] == ["2/clear/true"] * 5, "a Codex terminal that waits for its first prompt is drawn in its folder", (v, log))
        # a fleet: 50 tiles stay within about two screens, and none runs off the side
        sql("insert into sessions (id, name, cwd, status, named, idle_since) select 'fleet-' || i, 'fleet-worker-' || i, '/tmp/fleet', case when i %% 2 = 0 then 'busy' else 'idle' end, true, now() from generate_series(1, 45) i" .replace("%%", "%"))
        v, log = browse("index.html?view=tiles", "(() => [document.querySelectorAll('.fl-t').length, document.documentElement.scrollWidth <= innerWidth, document.documentElement.scrollHeight <= innerHeight * 2.2 ? 'short' : document.documentElement.scrollHeight + ' of ' + innerHeight].join('/'))()", size=(1475, 780))
        ok("EXCEPTION" not in log and v and int(v[0].split("/")[0]) >= 49 and v[0].endswith("/true/short"), "fifty sessions and more fit in about two screens", (v, log))
        SIZE = "(() => { " + CLASH + " return [document.querySelectorAll('.tm-r, .sw-n, .co-i').length > 48, document.documentElement.scrollWidth <= innerWidth, hit(box('.sw-b')) || hit(box('.sw-n text:last-child')) ? 'overlap' : 'clear', document.documentElement.scrollHeight <= innerHeight * 2.4 ? 'short' : document.documentElement.scrollHeight].join('/'); })()"
        v, log = browse("index.html?view=timeline", SIZE, tap('#tabs [data-v="swarm"]'), SIZE, tap('#tabs [data-v="columns"]'), SIZE, size=(1475, 780))
        ok("EXCEPTION" not in log and v[::2] == ["true/true/clear/short"] * 3, "and so they do in the other tabs, with no name over another", (v, log))
        sql("delete from sessions where id like 'fleet-%'")

    if section("goals page"):
        fresh_goal()
        sql("insert into samples (at, session_id, machine, status, has_goal) select date_trunc('minute', now()) - (i || ' minutes')::interval, '%s', 'browsertest', case when i %% 4 = 0 then 'idle' else 'busy' end, true from generate_series(1, 120) i" % SID)
        sql("insert into events (session_id, kind, detail, created_at) values ('%s', 'nudge', '1/25', now() - interval '50 minutes'), ('%s', 'wake', 'goal', now() - interval '20 minutes')" % (SID, SID))
        sql("update goals set created_at = now() - interval '2 hours'")
        LOOK = "(() => [document.querySelectorAll('#sits .sit').length, [...document.querySelectorAll('#sits .sit .v')].map((x) => x.textContent).join(','), document.querySelectorAll('#lanes svg.chart rect[fill]').length > 3, document.querySelectorAll('#lanes svg.chart .mk').length, document.querySelectorAll('#open .goalc').length, (document.querySelector('#open .goalc .pill') || {}).textContent, (document.querySelector('#open .gstats .v') || {}).textContent].join(' / '))()"
        TILE = "(() => { document.querySelector('#sits [data-f=\"done\"]').click(); return 'clicked'; })()"
        COUNT = "(() => document.querySelectorAll('#open .goalc').length + ' cards, ' + document.querySelectorAll('#done .gdone').length + ' finished, ' + document.querySelector('#totals').textContent)()"
        v, log = browse("goals.html", LOOK, click("#open .goalc", "pause"), LOOK, click("#open .goalc", "unpause"), TILE, COUNT)
        ok("EXCEPTION" not in log and v[0].startswith("5 / 1,0,0,0,0 / true / 2 / 1 / Working now / "), "the Goals page: five tiles, a lane with what the session did and each push, and a card for the goal", (v, log))
        ok("1 h 30 min working" in v[0] and "min stopped" in v[0], "the card says where the time went", v[0])
        ok(v[2].startswith("5 / 0,0,0,1,0 / ") and "/ Paused /" in v[2] and events() == "goal_paused,goal_resumed", "Pause and Resume on the card work, and the tiles follow", (v, events()))
        ok(v[5:6] == ["0 cards, 0 finished, 0 of 1 goals · only finished Show all"], "a tile filters the page", v)

        v, log = browse("goals.html", "[...document.querySelectorAll('#shares .shr')].map((x) => x.querySelector('.shr-v').textContent).join(',')")
        ok("EXCEPTION" not in log and len(v) == 1 and v[0] in ("75% of 2 h", "76% of 1 h 59 min", "75% of 1 h 59 min"), "the share of its time the goal was worked on is drawn", (v, log))
        sql("insert into goals (id, session_id, text, status, max_nudges, created_at, updated_at) select -i, '%s', 'finished ' || i, 'done', 25, now() - interval '2 days', now() - (i || ' hours')::interval from generate_series(1, 20) i" % SID)
        FIGS = "(() => [document.querySelectorAll('#fin svg.chart').length, document.querySelectorAll('#done .gdone').length].join(' / '))()"
        v, log = browse("goals.html", FIGS, "(() => { document.querySelectorAll('#done .gdone')[2].click(); return 'clicked'; })()", "document.querySelectorAll('#open .goalc').length + ' ' + document.querySelector('#open .gtxt').textContent")
        ok("EXCEPTION" not in log and v == ["1 / 20", "clicked", "1 finished 3"], "goals finished a day are drawn, and a finished goal opens for reading", (v, log))
        fits("goals.html")

    if section("messages page"):
        MSG = "(() => [document.querySelectorAll('#tiles .stat').length, (document.querySelector('#tiles .stat .v') || {}).textContent, document.querySelectorAll('#perday svg.chart').length, [...document.querySelectorAll('#pairs .ml')].map((x) => x.title).join(','), (document.querySelector('#feed .msg .hd') || {}).textContent.includes('read after')].join(' / '))()"
        sql("update messages set delivered_at = created_at + interval '5 seconds'")
        v, log = browse("messages.html", MSG)
        ok("EXCEPTION" not in log and v[:1] == ["3 / 1 / 1 / you to %s: 1. %s to you: 0. / true" % (name, name)], "the Messages page has its tiles, the per-day chart and the busiest lines", (v, log))

        sql("insert into messages (from_session, from_name, to_session, body, created_at, delivered_at) select '%s', '%s', '%s', 'note ' || i, now() - (i || ' minutes')::interval, now() from generate_series(1, 30) i" % (SID, name, SID))
        PAGE = "(() => [document.querySelector('#totals').textContent, (document.querySelector('#pager .pager') || {}).textContent || 'no pager', document.querySelectorAll('#feed .msg').length].join(' / '))()"
        OLDER = "(() => { document.querySelector('#pager [data-pg=\"1\"]').click(); return 'clicked'; })()"
        WAIT = "new Promise((r) => setTimeout(r, 800)).then(() => 1)"
        NODE = "(() => { const g = [...document.querySelectorAll('#pairs .ml')].find((x) => x.dataset.a === 'you'); if (!g) return 'no line'; g.click(); return 'clicked'; })()"
        v, log = browse("messages.html", PAGE, OLDER, WAIT, PAGE, NODE, WAIT, "location.search", PAGE)
        ok("EXCEPTION" not in log and v[:1] == ["31 of 31 messages / 1\u201325 of 31Page 1 of 2NewerOlder / 25"], "the message list comes 25 at a time, with a pager", (v, log))
        ok(v[3:4] == ["31 of 31 messages / 26\u201331 of 31Page 2 of 2NewerOlder / 6"], "Older shows the rest", v)
        ok(v[6:8] == ["?from=you&to=%s&both=1" % name, "1 of 31 messages / no pager / 1"], "picking a line shows only what those two wrote, and says so in the address", v)
        v, log = browse("messages.html?from=%s&to=%s" % (name, name), PAGE)
        READ = "(() => { document.querySelector('#feed .bd').click(); return [...document.querySelectorAll('#reads .hb-track b')].map((x) => x.textContent).join(',') + ' / ' + document.querySelectorAll('#feed .msg.open').length; })()"
        r, rlog = browse("messages.html", READ)
        ok("EXCEPTION" not in rlog and len(r) == 1 and r[0].endswith(" / 1") and sum(map(int, r[0].split(" / ")[0].split(","))) == 31, "how long until they are read counts every message, and a click opens one", (r, rlog))
        fits("messages.html")
        ok(v[:1] == ["30 of 31 messages / 1\u201325 of 30Page 1 of 2NewerOlder / 25"], "a from and to in the address filter the list", (v, log))

    if section("claude accounts"):
        CHIPT = "(async () => { for (let i = 0; i < 30 && !document.querySelector('#tb-acct [data-menu-toggle]'); i++) await new Promise((r) => setTimeout(r, 200)); const b = document.querySelector('#tb-acct [data-menu-toggle]'); return b ? b.getAttribute('title') : 'no account chip'; })()"
        OPEN = "(() => { document.querySelector('#tb-acct [data-menu-toggle]').click(); return 'clicked'; })()"
        MENU = "(() => { const m = document.querySelector('#tb-acct .menu:not([hidden])'); if (!m) return 'menu closed'; return [...m.querySelectorAll('.arow')].map((r) => r.querySelector('strong').textContent + (r.classList.contains('on') ? '*' : '') + ':' + r.querySelectorAll('.aw').length + ':' + !!r.querySelector('[data-acct-switch]')).join(' | '); })()"
        SWITCH = "(() => { const b = document.querySelector('#tb-acct [data-acct-switch]'); if (!b) return 'no Switch'; b.click(); return (document.querySelector('.scrim:not([hidden]) h2') || {}).textContent || 'no dialog'; })()"
        v, log = browse("index.html", CHIPT, OPEN, MENU, SWITCH, CONFIRM, TOAST, "new Promise((r) => setTimeout(r, 1500)).then(() => 1)", CHIPT)
        ok("EXCEPTION" not in log and v[0].startswith("Claude account in use: one@example.com") and "5 h 12%" in v[0], "the top bar shows the Claude account in use and its usage", (v, log))
        ok(v[2] == "one@example.com*:2:false | two@example.com:2:true | Codex:2:false", "its menu lists each account with its 5-hour and 7-day usage, and Switch on the others", v)
        ok(v[0].endswith("| Codex: 5 h 40% \u00b7 7 days 53%"), "Codex's quota is in the top bar too, read from its last turn", v[0])
        CX = "(() => { document.querySelector('#tb-acct [data-menu-toggle]').click(); const m = document.querySelector('#tb-acct .menu:not([hidden])'); const h = m && [...m.querySelectorAll('.amenu-h')].find((x) => x.textContent.startsWith('Codex')); return h ? h.nextElementSibling.textContent.replace(/\\s+/g, ' ').trim() : 'no Codex section'; })()"
        FACE = "(() => [...document.querySelectorAll('#tb-acct .aq')].map((q) => [...q.children].map((w) => w.textContent).join(' ')).join(' | '))()"
        cv, clog = browse("index.html", "new Promise((r) => setTimeout(r, 800)).then(() => 1)", FACE, CX)
        ok(cv[1:2] and re.fullmatch(r"5h\d+% 7d\d+% \| 5h40% 7d53%", cv[1]), "the chip itself reads out each window's percent, Claude's and Codex's", (cv, clog))
        cv = cv[:1] + cv[2:]
        ok("ChatGPT Plus" in (cv[1:2] or [""])[0] and "40%" in cv[1] and "53%" in cv[1], "…and its menu has a Codex section with both windows", (cv, clog))
        ok(v[3] == "Switch Claude Code to two@example.com?" and v[4] == "clicked", "Switch asks first", v)
        ok("Switched to Account-2 (two@example.com)" in v[5] and "Claude account in use: two@example.com" in v[7], "and then switches, and the chip follows", v)
        ok(sql("select count(*) from events where kind = 'account_switched' and detail like 'Switched to Account-2%'") == "1", "the switch is in the activity log", sql("select kind, detail from events where kind like 'account%'"))
        out = subprocess.run([BIN, "mcp"], input='{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"account_switch","arguments":{"to":"1"}}}\n', capture_output=True, text=True, env=env, timeout=20).stdout
        still = json.load(open(os.path.join(WORK, "fakebin", "cswap.json")))["active"]
        ok('"isError":true' in out and "no tool account_switch" in out and still == 2, "a session cannot switch accounts through its tools", (out, still))

        # the account in use runs low, and Codex has a second one (scripts/accounts_test.py tests the switch itself)
        call = lambda op, args={}: json.loads(urllib.request.urlopen(urllib.request.Request(URL + "/op", json.dumps({"op": op, "args": args}).encode(), {"Content-Type": "application/json"}), timeout=60).read())
        login = lambda d, who, h: json.dump({"email": who, "plan": "plus", "use": [h, 30], "token": "x"}, open(os.path.join(d, "auth.json"), "w"))
        cxhome = os.path.join(WORK, "home", ".codex"); login(cxhome, "cx-one@example.com", 97)
        d = call("codex_prepare")["text"]; login(d, "cx-two@example.com", 8)
        added = call("codex_added", {"dir": d})
        json.dump({"active": 2, "use": {"1": [12, 40], "2": [3, 95]}}, open(os.path.join(WORK, "fakebin", "cswap.json"), "w"))
        urllib.request.urlopen(URL + "/api/accounts?fresh=1", timeout=60).read()
        ADVICE = "(() => [...document.querySelectorAll('#tb-acct .menu:not([hidden]) .aswap')].map((x) => x.textContent.replace(/\\s+/g, ' ').trim()).join(' | ') || 'no advice')()"
        PRESS = "(() => { const b = document.querySelector('#tb-acct .aswap [data-acct-of=codex]'); if (!b) return 'no Switch'; b.click(); return document.querySelector('.scrim:not([hidden]) h2').textContent; })()"
        WAIT = "new Promise((r) => setTimeout(r, 1500)).then(() => 1)"
        v, log = browse("index.html#accounts", WAIT, MENU, ADVICE, CHIPT, PRESS, CONFIRM, WAIT, OPEN, MENU, ADVICE)
        ok("EXCEPTION" not in log and v[1:2] == ["one@example.com:2:true | two@example.com*:2:false | cx-one@example.com*:2:false | cx-two@example.com:2:true"], "a click on the notification opens the menu; Codex's accounts are in it, with Switch", (v, added, log))
        ok("Claude is running low7 days at 95%" in v[2] and "Use one@example.com now: 5 h 12%, 7 days 40%" in v[2] and "Codex is running low5 h at 97%" in v[2] and "Use cx-two@example.com now" in v[2], "it says which accounts run low, why, and what to use instead", v[2:3])
        ok(v[3].startswith("Claude is running low: switch to one@example.com"), "so does the top bar", v[3])
        ok(v[4:6] == ["Switch Codex to cx-two@example.com?", "clicked"] and "cx-two@example.com*:2:false" in v[8] and "Codex is" not in v[9], "Switch asks first, then Codex uses the other one and is no longer low", (v[4:], log[-600:]))
        v, log = browse("settings.html", "(() => (document.querySelector('[data-k=AA_SWAP_AT]') || {}).value)()")
        ok(v == ["90"] and "EXCEPTION" not in log, "how full is low is a setting", (v, log))

    if section("activity page"):
        found, quiet, end = None, 0, time.time() + 30  # on a busy computer the watchdog finds what else runs here late, and writes it in the log
        while quiet < 4 and time.time() < end:
            n = sql("select count(*) from events where detail like 'found running%'")
            found, quiet = n, quiet + 1 if n == found else 0
            time.sleep(1)
        sql("delete from events; insert into events (session_id, kind, detail, created_at) select '%s', case when i %% 2 = 0 then 'nudge' else 'verdict' end, 'row ' || i, now() - (i || ' seconds')::interval from generate_series(1, 130) i" % SID)
        PAGE = "(() => [document.querySelectorAll('#tl .ev').length, (document.querySelector('#tl .ev .d') || {}).textContent, (document.querySelector('#pager .pager') || {}).textContent].join(' / '))()"
        def pg(which):
            return "(() => { const b = document.querySelector('#pager [data-pg=\"%s\"]'); if (!b || b.disabled) return 'no button'; b.click(); return 'clicked'; })()" % which
        CHIP = "(() => { document.querySelector('#chips [data-f=\"nudges\"]').click(); return 'clicked'; })()"
        HIST = "(() => [document.querySelectorAll('#hist svg.chart').length, [...document.querySelectorAll('#hist .tview td.num')].reduce((a, x) => a + +x.textContent.replace(/,/g, ''), 0), document.querySelector('#hist-sub').textContent].join(' / '))()"
        WEEK = "(() => { document.querySelector('#hrange [data-r=\"7d\"]').click(); return 'clicked'; })()"
        ROWS = "(() => document.querySelectorAll('#hist .tview tbody tr').length)()"
        v, log = browse("activity.html", PAGE, pg("1"), PAGE, pg("1"), PAGE, pg("first"), PAGE, CHIP, PAGE, HIST, WEEK, ROWS)
        ok(v[9].startswith("1 / 130 / Nudges & checks per hour") and v[11] == 7, "the chart above the list counts the same events, follows the filter, and goes to days", v[9:])
        ok("EXCEPTION" not in log and v[0].startswith("50 / row 1 / 1–50 of 130") and "Page 1 of 3" in v[0], "the Activity page shows fifty events and a pager", (v, log))
        flat, log = browse("activity.html", "(() => { const r = [...document.querySelectorAll('#tl .ev')].map((e) => e.getBoundingClientRect()), l = document.querySelector('#tl').parentElement.getBoundingClientRect(); return r.length + ' / ' + r.every((x) => x.height < 60 && x.width > l.width - 8 && x.bottom <= l.bottom) })()")
        ok(flat == ["50 / true"], "every event is a flat row as wide as its card", (flat, log))
        ok(v[2].startswith("50 / row 51 / 51–100 of 130") and v[4].startswith("30 / row 101 / 101–130 of 130"), "Older goes through the pages to the last one", v)
        ok(v[6].startswith("50 / row 1 / 1–50 of 130"), "Newest goes back to the first", v)
        ok(v[8].startswith("50 / row 1 / 1–50 of 130") and "Page 1 of 3" in v[8], "a filter starts again from its first page", v)

    if section("claude and codex page"):
        v, log = browse("pairs.html", "document.querySelector('#pv').textContent")
        ok("EXCEPTION" not in log and v[:1] and "in the same folder" in v[0], "with no pair the page says how to get one", (v, log[-300:]))
        CX = "eeeeeeee-0000-0000-0000-0000000000f7"
        post("/hook", {"input": dict(hook_event_name="SessionStart", session_id=CX, cwd="/tmp/clickproj", transcript_path="", source="startup"), "pid": 0, "pane": "", "agent": "codex"})
        for i in range(4):
            sql("insert into messages (from_session, from_name, to_session, body, delivered_at) values ('%s', 'x', '%s', 'The <b>total</b> is wrong, %d', now())" % ((CX, SID, i) if i % 2 else (SID, CX, i)))
        mid = sql("select min(id) from messages where from_session='%s'" % CX)
        for i, (by, out, changed) in enumerate([("codex", "right", "fixed <b>it</b>"), ("codex", "right", ""), ("codex", "wrong", ""), ("codex", "open", ""), ("claude", "partly", "redone")]):
            sql("insert into points (claude, codex, folder, by_agent, kind, what, outcome, checked, changed, effect, msg, reply, at) values ('%s', '%s', '/tmp/clickproj', '%s', 'bug', 'point <b>%d</b>', '%s', true, '%s', '', %s, 0, now() - interval '%d days')" % (SID, CX, by, i, out, changed, mid, 10 * i))
        sql("insert into point_tests values ('%s', '%s', '/tmp/clickproj', 'codex', 7, 8, %s, now())" % (SID, CX, mid))
        NUM = "(() => [...document.querySelectorAll('.pv-card')].map((c) => c.dataset.side + ' ' + [...c.querySelectorAll('.pv-n b')].map((b) => b.textContent).join(',') + ' ' + [...c.querySelectorAll('.pv-key b')].map((b) => b.textContent).join(',')).join(' | '))()"
        ROWS = "(() => [...document.querySelectorAll('.pv-r')].map((r) => r.querySelector('.pill').textContent + ':' + r.querySelector('.w').textContent).join(' | '))()"
        v, log = browse("pairs.html", NUM, ROWS, "(() => { document.querySelector('#chips [data-o=no]').click(); return 'clicked'; })()", ROWS, "(() => { document.querySelector('[data-by=claude]').click(); document.querySelector('#chips [data-o=\"\"]').click(); return 'clicked'; })()", ROWS,
                        "(() => { document.querySelector('.pv-r').click(); return 'clicked'; })()", "document.querySelector('.pv-msgs').textContent", "(() => { document.querySelector('#range [data-r=\"7\"]').click(); return 'clicked'; })()", NUM)
        ok("EXCEPTION" not in log and v[:1] == ["codex 1,67%,3,7 of 8 1,1,1,0,1 | claude 1,100%,1 1,0,0,0,0"], "it counts what each found, how often it was right and the hidden checks", (v, log[-400:]))
        ok(v[1:2] == ["Improved:point <b>0</b> | Right:point <b>1</b> | Wrong:point <b>2</b> | No answer:point <b>3</b> | Partly right:point <b>4</b>"], "every point is listed with what came of it", v)
        ok(v[3:4] == ["Wrong:point <b>2</b>"] and v[5:6] == ["Partly right:point <b>4</b>"], "the list can be narrowed", v)
        ok(v[7:8] and "The <b>total</b> is wrong" in v[7], "a click shows the messages it is from", v)
        ok(v[9:10] == ["codex 1,100%,1,7 of 8 1,0,0,0,0 | claude 0,–,0 0,0,0,0,0"], "7 days leaves the older ones out", v)
        sql("update points set outcome='later', note='after <b>lunch</b>' where what='point <b>3</b>'")
        sql("insert into refusals (claude, codex, by_agent, what, msg, at) values ('%s', '%s', 'codex', 'no <b>release</b>', %s, now())" % (SID, CX, mid))
        FRIC = "(() => [...document.querySelectorAll('#friction .pv-n b')].map((b) => b.textContent).join(',') + ' | ' + [...document.querySelectorAll('#friction .pv-scroll tbody tr')].map((r) => [...r.querySelectorAll('td.r')].map((c) => c.textContent).join(',')).join(';') + ' | ' + [...document.querySelectorAll('#friction .pv-l li')].map((l) => l.textContent.includes('no <b>release</b>')).join() + ' | ' + document.querySelectorAll('#rubday svg.chart').length)()"
        v, log = browse("pairs.html", FRIC, ROWS)
        ok("EXCEPTION" not in log and v[:1] == ["1 of 4 answered,1,0,0 | 1,1,–,–,– | true | 1"] and "Later:point <b>3</b>" in v[1], "friction: what was wrong, refused, changed by both or waited for, and by whom", (v, log[-400:]))
        for size in ((1440, 900), (390, 844)):
            v, log = browse("pairs.html", "document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('.card, .card *')].filter((e) => !e.closest('.pv-scroll, .tview-scroll, svg')).every((e) => e.getBoundingClientRect().right <= innerWidth)", size=size)
            ok(v == [True], "nothing runs off the page at %d px" % size[0], v)
    if section("metrics page"):
        mach = sql("select machine from sessions where id='%s'" % SID)
        sql("insert into samples (at, session_id, machine, status, has_goal) select date_trunc('minute', now()) - (i || ' minutes')::interval, '%s', '%s', case when i %% 3 = 0 then 'idle' else 'busy' end, true from generate_series(1, 180) i" % (SID, mach))
        sql("insert into events (session_id, kind, detail) values ('%s','limited','hit a usage limit, resuming at 14:00'), ('%s','stop_failure','API Error: 529'), ('%s','stop_failure','API Error: 529')" % (SID, SID, SID))
        sql("insert into usage_samples (at, machine, agent, account, win, pct) select now() - (i * 5 || ' minutes')::interval, '%s', 'claude', 'me@example.com', w, case when w = '5 h' then (i * 7) %% 100 else 40 end from generate_series(0, 100) i, unnest(array['5 h','7 days']) w" % mach)
        sql("insert into tasks (title, status, folder, by_name) values ('draw the charts', 'todo', '/tmp/clickproj', 'you')")
        DRAWN = "(() => ['act', 'heat', 'push', 'snag-t', 'flow', 'use-claude'].map((k) => k + ':' + document.querySelectorAll('#' + k + ' svg.chart').length).join(' ') + ' ' + ['took', 'pushed', 'snags', 'asks', 'where'].map((k) => k + ':' + document.querySelectorAll('#' + k + ' .hbars, #' + k + ' .chart-none').length).join(' '))()"
        CELLS = "(() => [...document.querySelectorAll('#heat svg rect')].filter((r) => !r.classList.contains('seg-hi')).length + ' cells, ' + document.querySelectorAll('#heat .tview tbody tr').length + ' days')()"
        SNAGS = "(() => [...document.querySelectorAll('#snags .hb')].map((b) => b.querySelector('.hb-name').textContent + '=' + b.querySelector('b').textContent).slice(0, 2).join(' ') + ' / ' + document.querySelector('#snag-sub').textContent)()"
        PICK = "(() => { const b = [...document.querySelectorAll('#snags .hb')].find((x) => x.textContent.includes('Usage limit')); if (!b) return 'no bar'; b.click(); return 'clicked'; })()"
        WHERE = "(() => [...document.querySelectorAll('#where .hb-name')].map((x) => x.textContent).join(','))()"
        AGENT = "(() => { document.querySelector('#by [data-by=\"agent\"]').click(); return 'clicked'; })()"
        USE = "(() => [...document.querySelectorAll('#use-claude .legend span')].map((x) => x.textContent).join('|'))()"
        FLOW = "(() => [...document.querySelectorAll('#flow .legend span')].map((x) => x.textContent).join('|'))()"
        v, log = browse("metrics.html", DRAWN, CELLS, SNAGS, PICK, SNAGS, WHERE, AGENT, WHERE, USE, FLOW, size=(1400, 900))
        ok("EXCEPTION" not in log and v[0] == "act:1 heat:1 push:1 snag-t:1 flow:1 use-claude:1 took:1 pushed:1 snags:1 asks:1 where:1", "the Metrics page draws every chart", (v[:1], log[-600:]))
        ok(re.match(r"[3-5] cells, 2 days", v[1] or ""), "a cell for every hour that was sampled, a row a day", v[1])
        ok(v[2].startswith("Stopped by an error=2 Usage limit=1 / Everything on the left") and v[3] == "clicked" and "/ Usage limit: a session hit" in v[4], "what got in the way is ranked, and picking one shows when it happened", v[2:5])
        ok(v[5].split(",")[0] == "clickproj" and v[7].split(",")[0] == "Claude Code", "the work is added up by folder, and by agent, the most first", v[5:8])
        ok(v[8] == "5 hours|7 days|Low at 90%" and v[9] == "To do|In progress|Blocked|Finished", "the limits of the account in use and the cards on the board are drawn as lines", v[8:])
        sql("insert into token_samples (at, session_id, machine, agent, model, input, cached, cache_write, output, ctx, ctx_max) select date_trunc('minute', now()) - (i * 20 || ' minutes')::interval, '%s', '%s', 'claude', 'claude-test', 9000 - i * 1000, 500000 - i * 50000, 3000, 6000 - i * 500, 150000 - i * 12000, 0 from generate_series(0, 5) i" % (SID, mach))
        sql("insert into task_moves (task_id, at, from_status, to_status, by_name, title, folder) select id, now() - interval '3 hours', '', 'blocked', 'you', title, folder from tasks where title='draw the charts'")
        sql("insert into task_moves (task_id, at, from_status, to_status, by_name, title, folder) select id, now() - interval '1 hours', 'blocked', 'todo', 'you', title, folder from tasks where title='draw the charts'")
        HIST = "(() => ['tok', 'ctx', 'rule'].map((k) => k + ':' + document.querySelectorAll('#' + k + ' svg.chart, #' + k + ' .chart-none').length).join(' ') + ' ' + ['tok-by', 'gpu-idle', 'stay', 'direct'].map((k) => k + ':' + document.querySelectorAll('#' + k + ' .hbars, #' + k + ' .chart-none').length).join(' '))()"
        TOKBY = "(() => [...document.querySelectorAll('#tok-by .hb')].map((b) => b.querySelector('.hb-name').textContent + '=' + b.querySelector('b').textContent).join(',') + ' / ' + [...document.querySelectorAll('#stay .hb')].map((b) => b.querySelector('.hb-name').textContent + '=' + b.querySelector('b').textContent).join(',') + ' / ' + document.querySelectorAll('#stays tr').length + ' / ' + [...document.querySelectorAll('#flow .legend span')].map((x) => x.textContent).join('|'))()"
        v, log = browse("metrics.html", HIST, TOKBY, size=(1400, 900))
        ok("EXCEPTION" not in log and v[0] == "tok:1 ctx:1 rule:1 tok-by:1 gpu-idle:1 stay:1 direct:1", "the Metrics page draws the histories", (v[:1], log[-600:]))
        ok(v[1] == sql("select name from sessions where id='%s'" % SID) + "=18 k / Blocked=2 h / 1 / To do|In progress|Blocked|Finished", "tokens are added up by session, and a card's stays by column", v[1:])
        sql("insert into sessions (id, name, cwd, status) values ('eeeeeeee-0000-0000-0000-0000000000d1', 'only-worked', '/tmp/quiet', 'ended')")
        sql("insert into samples (at, session_id, status) select now() - (i || ' minutes')::interval, 'eeeeeeee-0000-0000-0000-0000000000d1', 'busy' from generate_series(1, 5) i")
        IN = "(() => [...document.querySelectorAll('#rows a.t')].some((x) => x.textContent === 'only-worked') + ' / ' + (document.querySelector('#rows-quiet').textContent.match(/^(Left out|Showing)/) || [''])[0])()"
        v, log = browse("metrics.html", IN, "(() => { document.querySelector('#quiet-btn').click(); return 'clicked'; })()", IN)
        ok(v == ["false / Left out", "clicked", "true / Showing"] and "EXCEPTION" not in log, "a session with no nudges, wake-ups or finished goals is left out of By session until asked for", (v, log[-300:]))
        v, log = browse("metrics.html?range=30d", "(() => document.querySelector('#range [aria-pressed=true]').textContent + ' / ' + document.querySelectorAll('#heat .tview tbody tr').length + ' / ' + [...document.querySelectorAll('#use-claude .legend span')].map((x) => x.textContent)[0])()")
        ok(v == ["30 days / 7 / 5 hours, highest of the day"] and "EXCEPTION" not in log, "the range is in the address; a month is seven weekdays", (v, log[-300:]))

    if section("folders"):
        post("/hook", {"input": dict(hook_event_name="SessionStart", session_id="eeeeeeee-0000-0000-0000-0000000000c5", cwd="/tmp/clickproj", transcript_path="", source="startup"), "pid": 0, "pane": "", "agent": "codex"})
        # every folder gets a header (one session or more), so no row looks like it is in the folder above
        GRP = "(() => { const h = [...document.querySelectorAll('#rows tr.grp')], cp = h.find((x) => x.dataset.fold === '/tmp/clickproj'); return [h.length, new Set(h.map((x) => x.dataset.fold)).size, document.querySelectorAll('#rows tr[data-href]').length - document.querySelectorAll('#rows tr.in-grp').length, cp ? cp.querySelector('.grp-n').textContent : 'no clickproj'].join(' / '); })()"
        TOG = "(() => { document.querySelector('#grp').click(); return 'clicked'; })()"
        v, log = browse("index.html?view=list", GRP, TOG, GRP, TOG, GRP)
        g = (v[0] if v else "").split(" / ")
        ok("EXCEPTION" not in log and len(g) == 4 and g[0] == g[1] and g[2] == "0" and g[3] == "1 Claude Code \u00b7 1 Codex", "every folder has a header and every session is under one; sessions in the same folder share it", (v, log))
        ok(v[2:3] and v[2].startswith("0 / 0 / ") and v[4:5] == v[:1], "Group by folder turns it off and on", v)
        FOLD = "(() => { document.querySelector('#rows tr[data-fold=\"/tmp/clickproj\"] .grp-tg').click(); return 'clicked'; })()"
        SHUT = "(() => { const h = document.querySelector('#rows tr[data-fold=\"/tmp/clickproj\"]'); return [document.querySelectorAll('#rows tr.in-grp').length, h.classList.contains('folded'), (h.querySelector('.grp-sum') || {}).textContent || ''].join(' / '); })()"
        v, log = browse("index.html?view=list", SHUT, FOLD, SHUT, FOLD, SHUT)
        a, b = (v[0] if v else "0").split(" / ")[0], (v[2] if len(v) > 2 else "0").split(" / ")[0]
        ok("EXCEPTION" not in log and len(v) == 5 and int(a) - int(b) == 2 and " / true / " in v[2] and "idle" in v[2] and v[4] == v[0], "a click on a folder folds its sessions into one line and back", (v, log))
        # a third session: the folder has a lead, marked in every view, and the menu changes it. None of
        # them has a process, so the watchdog would take them for gone: a trigger keeps them here
        sql("create function test_here() returns trigger language plpgsql as 'begin new.gone_since := null; return new; end'")
        sql("create trigger test_here before update on sessions for each row when (new.cwd like '%/clickproj') execute function test_here()")
        sql("update sessions set last_seen=now() where cwd like '%/clickproj'")
        post("/hook", {"input": dict(hook_event_name="SessionStart", session_id="eeeeeeee-0000-0000-0000-0000000000c6", cwd="/tmp/clickproj", transcript_path="", source="startup"), "pid": 0, "pane": "", "agent": "codex"})
        sql("update sessions set name='third-one', named=true where id='eeeeeeee-0000-0000-0000-0000000000c6'")
        LED = "(() => [...document.querySelectorAll('#rows tr[data-href]')].filter((r) => r.innerHTML.includes('clickproj') && [...r.querySelectorAll('.chip')].some((c) => c.textContent === 'Lead')).map((r) => r.querySelector('a.t').textContent).join())()"
        PUT = "(() => { const b = document.querySelector('[data-act=lead][data-id$=c6]'); if (!b) return 'no button'; b.click(); return 'clicked'; })()"
        v, log = browse("index.html?view=list", LED, PUT, TOAST, LED)
        lead_was = sql("select name from sessions where id='%s'" % SID)
        ok("EXCEPTION" not in log and v[:2] == [lead_was, "clicked"] and sql("select lead from sessions where name='third-one'") == "t", "with three sessions in a folder the Claude Code one leads, and the menu gives it to another", (v, log))
        v, log = browse("index.html?view=list", LED)
        ok(v == ["third-one"], "…which is then marked as the lead", (v, log))
        v, log = browse("index.html?view=swarm", "(() => document.querySelectorAll('.sw-n .ld').length + ' / ' + document.querySelector('.sw-k').textContent.includes('leads its folder'))()")
        ok("EXCEPTION" not in log and v and re.match(r"[1-9]\d* / true$", v[0]), "the swarm marks it too", (v, log))
        sql("drop trigger test_here on sessions"); sql("update sessions set status='ended', lead=false where name='third-one'")

    if section("task board"):
        post("/op", {"op": "task_add", "args": {"title": "label the new speakers", "note": "212 to 214"}})
        COLS = "(() => [...document.querySelectorAll('#kanban .kcol')].map((c) => c.dataset.col + ':' + [...c.querySelectorAll('.kc[data-task] .kc-t')].map((t) => t.textContent).join(',')).join(' | '))()"
        MOVE = "(() => { const b = document.querySelector('#kanban [data-mv][data-to=\"doing\"]'); if (!b) return 'no move button'; b.click(); return 'clicked'; })()"
        ADD = "(() => { document.querySelector('#add-task').click(); const s = document.querySelector('.scrim:not([hidden])'); s.querySelector('#tt').value = 'write it up'; s.querySelector('[data-go]').click(); return 'clicked'; })()"
        CARD = "(() => { const c = document.querySelector('#kanban .kc[data-task]'); return [...document.querySelectorAll('#kb-proj .kb-p')].map((b) => b.firstChild.textContent).join('|') + ' / ' + c.querySelector('.kc-meta').textContent.replace(/\\s+/g, ' ').trim() + ' / ' + document.querySelectorAll('#kanban [data-add]').length; })()"
        v, log = browse("board.html", COLS, MOVE, COLS, ADD, COLS, CARD)
        ok("EXCEPTION" not in log and v[:1] == ["todo:label the new speakers | doing: | blocked: | done:"], "the card is in To do", (v, log))
        ok(v[2:3] == ["todo: | doing:label the new speakers | blocked: | done:"] and sql("select status from tasks where title='label the new speakers'") == "doing", "Move to in progress moves it", v)
        ok(v[4:5] == ["todo:write it up | doing:label the new speakers | blocked: | done:"], "Add a task adds a card", v)
        ok(re.match(r"All projects(\|.+)? / Nobody yet.*#\d+ / 3$", v[5] or ""), "projects are chips, a card says who is on it and since when, and a lane can be added to", v[5:])
        REP = "(() => { document.querySelector('#kb-view [data-v=\"reports\"]').click(); return 'clicked'; })()"
        RWAIT = "new Promise((r) => setTimeout(r, 900)).then(() => 1)"
        RSEE = "(() => [document.querySelector('#kanban').hidden, [...document.querySelectorAll('#rp-tiles .v')].slice(0, 3).map((x) => x.textContent).join(','), document.querySelectorAll('#rp-burn svg.chart .ln').length, document.querySelectorAll('#rp-flow svg.chart .ar').length, document.querySelectorAll('#rp-vel svg.chart').length, document.querySelector('#rp-lead-sub').textContent.includes('the 0 cards finished in this sprint'), document.querySelectorAll('#rp-who tbody tr').length, document.querySelectorAll('#rp-old tbody tr').length, location.search].join(' / '))()"
        v, log = browse("board.html", REP, RWAIT, RSEE)
        ok("EXCEPTION" not in log and re.match(r"true / 2,0,2 / [12] / 4 / 1 / true / 1 / 2 / \?view=reports$", (v[2:3] or [""])[0]), "Reports shows the cards as a sprint: tiles, burndown, flow, velocity, who holds what and the oldest cards", (v, log))

    if section("rules page"):
        LIST = "(() => [...document.querySelectorAll('#rules .rl[data-rule]')].map((r) => r.querySelector('.rl-t').textContent).join(' | ') + ' / ' + document.querySelector('#facts').textContent)()"
        ADD = "(() => { document.querySelector('#rt').value = 'Push when it is <b>done</b>'; document.querySelector('#add').click(); return 'clicked'; })()"
        EDIT = "(() => { document.querySelector('[data-edit]').click(); const s = document.querySelector('.scrim:not([hidden])'); s.querySelector('#re').value = 'Push at the end'; s.querySelector('[data-go]').click(); return 'clicked'; })()"
        GONE = "(() => { document.querySelector('[data-rm]').click(); document.querySelector('.scrim:not([hidden]) [data-go]').click(); return 'clicked'; })()"
        v, log = browse("rules.html", LIST, ADD, LIST, EDIT, LIST, GONE, LIST)
        ok("EXCEPTION" not in log and v[:1] == [" / 0 rules"], "there are no rules at first", (v, log))
        ok(v[2:3] and v[2].startswith("Push when it is <b>done</b> / 1 rule") and "read by 0 of" in v[2], "a rule added on the page shows, with who has read it", (v, log[-400:]))
        ok(v[4:5] and v[4].startswith("Push at the end / 1 rule"), "Change changes it", v)
        ok(v[6:7] and v[6].startswith(" / 0 rules") and sql("select count(*) from rules") == "0", "Remove takes it away", v)
        post("/op", {"op": "rule_add", "args": {"text": "Always push"}}); post("/op", {"op": "rule_add", "args": {"text": "No names"}})
        ids = sql("select id from rules order by id").split()
        sql("insert into rule_checks values ('%s', %s, 'broken', 'It left <b>a.py</b> uncommitted.'), ('%s', %s, 'none', 'No occasion.')" % (SID, ids[0], SID, ids[1]))
        post("/op", {"op": "rule_add", "args": {"text": "Read what Claude wrote", "agent": "codex"}})
        only = sql("select id from rules where agent='codex'"); ids.append(only)
        SQUARES = "(() => [...document.querySelectorAll('.rl[data-rule]')].map((r) => r.querySelector('.rl-n').textContent + ':' + [...r.querySelectorAll('.tls .vt')].map((t) => t.closest('[data-v]') ? t.closest('[data-v]').dataset.v : 'not for it').join(',')).join(' | '))()"
        v, log = browse("rules.html", SQUARES, "document.querySelector('.rl-s .bad').textContent", "(() => { document.querySelector('[data-open]').click(); return document.querySelector('.rl-why').textContent; })()",
                        "(() => { document.querySelector('[data-tell]').click(); return document.querySelector('#sd-body').value; })()")
        ok("EXCEPTION" not in log and v[:1] and [x.split(":")[0] for x in v[0].split(" | ")] == ids and "broken" in v[0].split(" | ")[0] and "none" in v[0].split(" | ")[1] and "not for it" in v[0].split(" | ")[2], "a square per agent says who follows which rule, and whose it is not", (v, log[-300:]))
        ok(v[1:2] == ["1 broke it"], "…and each rule by how many", v)
        ok(v[2:3] and "It left <b>a.py</b> uncommitted." in v[2], "a click on a rule shows the reasons", v)
        ok(v[3:4] and "did not follow my rule %s" % ids[0] in v[3], "Tell it writes the message, and leaves sending to you", v)
        v, log = browse("rules.html", "(() => { const t = document.querySelector('#rt'); t.value = 'if you are a codex, read the diff'; t.dispatchEvent(new Event('input', { bubbles: true })); return document.querySelector('#rf [aria-pressed=true]').textContent; })()",
                        "(() => { document.querySelector('#add').click(); return 'clicked'; })()", "document.querySelector('.rl:last-child .chip').textContent",
                        "(() => { const e = [...document.querySelectorAll('[data-edit]')].pop(); e.click(); const s = document.querySelector('.scrim:not([hidden])'); s.querySelector('[data-for=\"\"]').click(); s.querySelector('[data-go]').click(); return 'clicked'; })()", "document.querySelectorAll('.rl .chip').length")
        ids = sql("select id from rules order by id").split()
        ok("EXCEPTION" not in log and v[:1] == ["Codex"] and v[2:3] == ["Codex only"], "a rule that starts with 'if you are a codex' is added for Codex only", (v, log[-300:]))
        ok(v[4:5] == [1] and sql("select agent from rules where id=%s" % ids[-1]) == "", "Change can give it to everybody", (v, log[-300:]))
        for x in ids:
            post("/op", {"op": "rule_remove", "args": {"id": x}})

    if section("storage"):
        d = os.path.join(env["AA_CLAUDE_TMP"], "111111111111"); os.makedirs(d, exist_ok=True)
        with open(d + "/clip", "wb") as f:
            f.write(os.urandom(5 << 20))
        os.utime(d + "/clip", (time.time() - 9 * 86400,) * 2)
        vm = os.path.join(env["HOME"], "Library/Application Support/Claude/vm_bundles"); os.makedirs(vm, exist_ok=True)
        with open(vm + "/disk", "wb") as f:
            f.write(os.urandom(7 << 20))
        CARD = "(async () => { for (let i = 0; i < 40 && !document.querySelector('[data-clear=claude-temp]'); i++) await new Promise((r) => setTimeout(r, 250)); return document.querySelector('#storage').textContent.replace(/\\s+/g, ' '); })()"
        ASK = "(() => { document.querySelector('[data-clear=claude-temp]').click(); return document.querySelector('.scrim:not([hidden])').textContent; })()"
        GO = "(async () => { document.querySelector('.scrim:not([hidden]) [data-go]').click(); for (let i = 0; i < 80 && !/Freed/.test(document.querySelector('#st-now')?.textContent || ''); i++) await new Promise((r) => setTimeout(r, 250)); return document.querySelector('#st-now').textContent; })()"
        v, log = browse("settings.html", CARD, ASK, "document.body.isConnected", GO)
        ok("EXCEPTION" not in log and v[:1] and "Temporary files of old sessions" in v[0], "Settings shows what can be cleared", (v, log[-400:]))
        ok(v[1:2] and "cannot be undone" in v[1] and "5 MB" in v[1], "Clear asks first, with the size", v)
        ok(v[3:4] == ["Freed 5 MB."] and not os.path.exists(d), "…then clears it and says how much that freed", v)
        VM = "(() => { const all = document.querySelector('[data-clear=all]'); document.querySelector('[data-clear=claude-vm]').click(); return (all ? all.textContent : 'no Clear all') + ' / ' + document.querySelector('.scrim:not([hidden])').textContent; })()"
        v, log = browse("settings.html", CARD.replace("claude-temp", "claude-vm"), VM, "document.body.isConnected", GO.replace("/Freed/", "/Freed 7/"))
        ok("EXCEPTION" not in log and v[1:2] and v[1].startswith("no Clear all / Delete the virtual machine") and "Cowork" in v[1], "the Claude app's virtual machine has its own Delete, which says what goes with it", (v, log[-400:]))
        ok(v[3:4] == ["Freed 7 MB."] and not os.path.exists(vm), "…and deletes it", v)
        os.makedirs(os.path.join(env["HOME"], "Library/Mobile Documents/com~apple~CloudDocs"), exist_ok=True)
        WAIT = "(async () => { for (let i = 0; i < 80 && !(%s); i++) await new Promise((r) => setTimeout(r, 250)); return %s; })()"
        STATE = "(document.querySelector('#bk-state')?.textContent || '')"
        ROWS = "document.querySelectorAll('[data-restore]').length"
        PICK = "(() => { const o = [...document.querySelectorAll('#backup [data-dd]')].find((x) => x.textContent === 'iCloud Drive'); if (!o) return 'not offered'; o.click(); return 'picked'; })()"
        v, log = browse("settings.html", WAIT % (STATE, STATE), PICK, TOAST)
        ok("EXCEPTION" not in log and v[:2] and v[0].startswith("No backup yet") and v[1] == "picked", "Settings offers iCloud Drive for the second copy", (v, log[-300:]))
        time.sleep(1)
        v, log = browse("settings.html", WAIT % (STATE, "(document.querySelector('#bk-now').click(), 'clicked')"), WAIT % ("/^Last backup/.test(%s) && %s > 1" % (STATE, ROWS), STATE + " + ' / ' + " + ROWS))
        ok("EXCEPTION" not in log and v[1:2] and "second copy in iCloud Drive" in v[1] and v[1].endswith("/ 2"), "Back up now makes both copies and lists them", (v, log[-300:]))
        sql("insert into board (key, value) values ('after-backup', 'x')")
        v, log = browse("settings.html", WAIT % (ROWS, "(document.querySelector('[data-restore]').click(), document.querySelector('.scrim:not([hidden])').textContent)"),
                        "(() => { document.querySelector('.scrim:not([hidden]) [data-go]').click(); return 'go'; })()", WAIT % (ROWS + " > 2", ROWS))
        ok("EXCEPTION" not in log and v[:1] and "backed up first" in v[0] and v[2:3] == [4] and sql("select count(*) from board where key='after-backup'") == "0", "Restore asks first, keeps how things are now, and puts the backup back", (v, log[-300:]))

    if section("resources page"):
        post("/op", {"op": "claim", "session": SID, "args": {"resource": "lab-net", "shared": "true", "rate": "6 MB/s up"}})
        SET = "(() => { document.querySelector('#add-limit').click(); const s = document.querySelector('.scrim:not([hidden])'); s.querySelector('#lr').value = 'lab-net'; s.querySelector('#la').value = '25 MB/s'; s.querySelector('#ln').value = 'the whole link'; s.querySelector('[data-go]').click(); return 'clicked'; })()"
        LIMS = "(() => [...document.querySelectorAll('#limits .lim')].map((l) => [l.querySelector('.t'), l.querySelector('.v'), l.querySelector('.lf'), ...l.querySelectorAll('.lwho span, .lwho b')].map((x) => x.textContent).join(' / ')).join(' | '))()"
        UNSET = "(() => { document.querySelector('#limits [data-limit]').click(); document.querySelector('.scrim:not([hidden]) [data-del]').click(); return 'clicked'; })()"
        v, log = browse("resources.html", LIMS, SET, LIMS, UNSET, LIMS)
        me = sql("select name from sessions where id='%s'" % SID)
        free = "lab-net / 6 MB/s / no limit set / %s / 6 up" % me
        ok("EXCEPTION" not in log and v[:1] == [free], "a speed an agent says it uses shows without a limit", (v, log))
        ok(v[2:3] == ["lab-net / 6 of 25 MB/s / 19 left / %s / 6 up" % me], "a limit added on the page shows who shares it and what is left", v)
        ok(v[4:5] == [free] and sql("select count(*) from limits") == "0", "Remove takes the limit away", v)
        post("/op", {"op": "limit_set", "args": {"resource": "lab-net", "limit": "25 MB/s"}})
        post("/op", {"op": "release", "session": SID, "args": {"resource": "lab-net"}})
        post("/op", {"op": "claim", "session": SID, "args": {"resource": "gpu-1024:0-3", "note": "pseudo-labels"}})
        ROWS = "(() => [...document.querySelectorAll('#locks .clm .t')].map((t) => t.textContent).join(',') + ' / ' + document.querySelectorAll('#sidebar .nav-item[href=\"resources.html\"]').length)()"
        REL = "(() => { const b = document.querySelector('#locks [data-release]'); if (!b) return 'no release button'; b.click(); return 'clicked'; })()"
        FIGS = "(() => [document.querySelectorAll('#held .ck-g.live').length, document.querySelectorAll('#map .gc.free').length, document.querySelector('#map .gm:last-child .gm-f').textContent, document.querySelectorAll('#hours .hb').length].join(' / '))()"
        PICK = "(() => { document.querySelector('#map [data-who]').click(); return document.querySelector('#unpick').textContent; })()"
        v, log = browse("resources.html", FIGS, PICK, "document.querySelector('#unpick').textContent")
        ok("EXCEPTION" not in log and v[:1] == ["1 / 10 / 4 free / 1"] and v[2:3] == ["Only %s" % sql("select name from sessions where id='%s'" % SID)], "the claim is drawn over time, on the map of free GPUs and in GPU-hours, and can be picked", (v, log))
        # the listed box: a service nobody claims on GPU 0, and GPUs 2 and 3 claimed with a job on 2 only
        post("/op", {"op": "claim", "session": SID, "args": {"resource": "node-4:2,3"}})
        BOX = "(() => { const m = document.querySelector('#map .gm'); return [m.querySelector('.gm-b').textContent, [...m.querySelectorAll('.gc')].map((c) => c.className.replace('gc', '').trim() || 'claimed').join(' '), m.querySelector('.gm-f').textContent, m.querySelector('.gc.other').title.split('\\n').slice(-1)[0], document.querySelector('#locks .loose').textContent.replace(/\\s+/g, ' ').trim(), document.querySelectorAll('#tiles .v')[1].textContent].join(' / '); })()"
        v, log = browse("resources.html", BOX)
        ok("EXCEPTION" not in log and v == ["b300-node4 / other free claimed idle free free free free / 5 free / fer Embed-8B: 30 GB, for 25 h / b300-node4:0no claim 0 fer Embed-8B 30 GB / 9"], "a GPU that is busy without a claim is not free, and one claimed but idle shows it", (v, log))
        post("/op", {"op": "release", "session": SID, "args": {"resource": "node-4:2,3"}})
        fits("resources.html")
        v, log = browse("resources.html", ROWS, REL, CONFIRM, ROWS)
        ok("EXCEPTION" not in log and v[:1] == ["gpu-1024:0-3,b300-node4:0,2 / 1"], "the claim is on the Resources page, which the sidebar links to", (v, log))
        ok(v[3:4] == ["b300-node4:0,2 / 1"] and sql("select count(*) from locks") == "0", "Release lets it go", (v, sql("select resource from locks")))

    if section("supervisor away"):
        import http.server, threading
        class Gate(http.server.BaseHTTPRequestHandler):  # passes everything on, except what it is told to miss
            misses = 0
            def log_message(self, *a): pass
            def do_GET(self):
                if self.path == "/api/state":
                    Gate.misses -= 1
                    if Gate.misses >= 0:
                        return self.send_error(503, "restarting")
                try: r = urllib.request.urlopen(URL + self.path, timeout=20)
                except urllib.error.HTTPError as e: r = e
                b = r.read(); self.send_response(r.status); self.send_header("Content-Type", r.headers.get("Content-Type", "")); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
        gate = http.server.ThreadingHTTPServer(("127.0.0.1", PORT + 20), Gate); threading.Thread(target=gate.serve_forever, daemon=True).start()
        def through(page, *steps):
            out = subprocess.run(["node", os.path.join(HERE, "cdp.mjs"), "http://127.0.0.1:%d/%s" % (PORT + 20, page)] + list(steps), capture_output=True, text=True)
            return [json.loads(l.split(": ", 1)[1]) for l in out.stdout.splitlines() if l.startswith("step ")], out.stdout + out.stderr
        SAYS = "(() => (document.querySelector('#sup-down') || {}).textContent || 'nothing')()"
        for page, there in (("rules.html", "#facts"), ("index.html", "#tabs"), ("settings.html", "#s-goal")):
            Gate.misses = 2
            v, log = through(page, SAYS, "(() => { const e = document.querySelector('%s'); return e && e.textContent.trim().length > 3 ? 'drawn' : 'empty' })()" % there)
            ok("EXCEPTION" not in log and v == ["nothing", "drawn"], page + " opened during a restart draws itself once the supervisor answers", (v, log[-500:]))
        MISS = "(async () => { window.__tabs = document.querySelector('#tabs').textContent; window.fetch = ((f, k) => (u, o) => String(u).includes('/api/state') && k-- > 0 ? Promise.reject(new TypeError('Failed to fetch')) : f(u, o))(window.fetch, %d); document.dispatchEvent(new Event('aa-changed')); const end = Date.now() + %d; while (Date.now() < end && !document.querySelector('#sup-down')) await new Promise((r) => setTimeout(r, 50)); return ((document.querySelector('#sup-down') || {}).textContent || 'nothing') + ' / ' + (document.querySelector('#tabs').textContent === window.__tabs ? 'page kept' : 'page lost'); })()"
        BACK = "(async () => { const end = Date.now() + 12000; while (Date.now() < end && document.querySelector('#sup-down')) await new Promise((r) => setTimeout(r, 50)); return document.querySelector('#sup-down') ? 'still there' : 'gone'; })()"
        v, log = browse("index.html", MISS % (1, 2500))
        ok("EXCEPTION" not in log and v == ["nothing / page kept"], "one missed answer is not worth a word", (v, log[-300:]))
        v, log = browse("index.html", MISS % (6, 9000), BACK)
        ok("EXCEPTION" not in log and v[:1] and "not answering" in v[0] and "what it said at" in v[0] and "page kept" in v[0] and v[1:2] == ["gone"], "after four it says so above the page, and takes it back when there is an answer", (v, log[-300:]))
        gate.shutdown()

    if section("rename"):
        RN = "(() => { const b = document.querySelector('#rows tr[data-href*=\"%s\"] .rn-btn'); if (!b) return 'no rename button'; b.click(); const m = document.querySelector('.scrim:not([hidden])'); if (!m) return 'no dialog'; const ideas = [...m.querySelectorAll('[data-idea]')].map((x) => x.textContent).join(','); m.querySelector('#rn').value = 'click-renamed'; m.querySelector('[data-go]').click(); return ideas; })()" % SID
        v, log = browse("index.html?view=list", RN, "(() => [...document.querySelectorAll('#rows .nm .t')].map((t) => t.textContent).join(','))()")
        ok("EXCEPTION" not in log and "clickproj" in (v[:1] or [""])[0], "each session has a rename button, and the dialog offers names from its folder", (v, log))
        ok(sql("select name from sessions where id='%s'" % SID) == "click-renamed" and "click-renamed" in (v[1:2] or [""])[0], "Rename renames it", (v, sql("select name from sessions where id='%s'" % SID)))
    ok(ran == GROUPS[PART], "every section of the group ran", ran)
    ok(touched(WORK, sql) == [], "the sessions open on this computer were left alone", touched(WORK, sql))
finally:
    daemon.terminate()
    subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], stderr=subprocess.DEVNULL)

print("group %d took %d s" % (PART, time.time() - T0))
print("\n" + ("all passed" if not fails else "%d failed" % len(fails)))
sys.exit(1 if fails else 0)

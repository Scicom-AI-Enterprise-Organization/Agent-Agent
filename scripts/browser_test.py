"""Clicks the dashboard's buttons in a real (headless) Chrome, against a scratch supervisor and database.
The end-to-end test talks to the API; this one makes sure a click on a button actually gets there.

    make build && python3 scripts/browser_test.py ./agent-agent

Needs node, Google Chrome and a local Postgres (PGHOST / PGPORT as for integration_test.py)."""
import json, os, shutil, subprocess, sys, tempfile, time, urllib.request

BIN = os.path.abspath(sys.argv[1])
HERE = os.path.dirname(os.path.abspath(__file__))
WORK = os.path.join(tempfile.gettempdir(), "agent-agent-bt")
shutil.rmtree(WORK, ignore_errors=True)
os.makedirs(os.path.join(WORK, "home"))
PGHOST, PGPORT = os.environ.get("PGHOST", "/tmp"), os.environ.get("PGPORT", "5432")
PSQL = ["psql", "-h", PGHOST, "-p", PGPORT, "-q"]
DB, PORT = "agent_agent_browser_test", 7797
URL = "http://127.0.0.1:%d" % PORT
SID = "eeeeeeee-0000-0000-0000-000000000005"

def post(path, body):
    r = urllib.request.Request(URL + path, data=json.dumps(body).encode(), headers={"Content-Type": "application/json"})
    return json.loads(urllib.request.urlopen(r, timeout=20).read() or b"{}")
def hook(ev, **kw):
    return post("/hook", {"input": dict(hook_event_name=ev, session_id=SID, cwd="/tmp/clickproj", transcript_path="", **kw), "pid": 0, "pane": ""})
def sql(q):
    return subprocess.run(PSQL + ["-At", "-c", q, DB], capture_output=True, text=True).stdout.strip()

fails = []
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
TOAST = "(() => (document.querySelector('.toast') || {}).textContent || 'no toast')()"

def browse(page, *steps):
    """Run the steps in the page; returns (what each step returned, the rest of the output)."""
    out = subprocess.run(["node", os.path.join(HERE, "cdp.mjs"), URL + "/" + page] + list(steps), capture_output=True, text=True)
    vals = [json.loads(l.split(": ", 1)[1]) for l in out.stdout.splitlines() if l.startswith("step ")]
    return vals, out.stdout + out.stderr
def events():
    return sql("select coalesce(string_agg(kind, ',' order by id), '') from events where kind like 'goal_%' and kind <> 'goal_set'")
def fresh_goal():
    sql("delete from events; delete from goals")
    hook("UserPromptSubmit", prompt="goal: make it 100x banger")

subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], check=True, stderr=subprocess.DEVNULL)
subprocess.run(PSQL + ["-c", "CREATE DATABASE " + DB, "postgres"], check=True)
env = dict(os.environ, HOME=os.path.join(WORK, "home"), AA_DSN="postgres:///%s?host=%s&port=%s" % (DB, PGHOST, PGPORT), AA_JUDGE="none",
           AA_RESTORE="0", AA_AUTO_RESUME="0", AA_MSG_WAKE="10h", AA_IDLE_WAKE="10h", AA_DIGEST_AT="", AA_ADDR="127.0.0.1:%d" % PORT, AA_MACHINE="browsertest")
daemon = subprocess.Popen([BIN, "serve"], env=env, stdout=open(os.path.join(WORK, "log"), "w"), stderr=subprocess.STDOUT)
try:
    time.sleep(2.5)
    hook("SessionStart", source="startup")
    session = "session.html?id=" + SID

    print("session page")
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
    v, log = browse(session, click(".page-head .actions", "wake"), TOAST)
    ok("EXCEPTION" not in log and "terminal" in (v[1:2] or [""])[0], "a button that fails says why", (v, log))

    fresh_goal()
    v, log = browse(session, NATIVE, open_dd(SID), choose(SID, "sonnet"), CARD, SELECTED)
    ok("EXCEPTION" not in log and v[:2] == [0, "Default (haiku)|haiku|sonnet|opus|fable"], "the model menu is the dashboard's own dropdown, not the browser's", (v, log))
    ok(v[2:3] == ["clicked"] and sql("select judge_model from sessions where id='%s'" % SID) == "sonnet", "choosing a model on the session page sets it for that session", (v, log))
    ok("the sonnet model reads" in (v[3:4] or [""])[0] and v[4:5] == ["sonnet"], "…and the page says which model checks it", v)

    print("sessions page")
    v, log = browse("index.html", NATIVE, open_dd("all"), choose("all", "opus"), TOAST)
    envfile = open(os.path.join(WORK, "home", ".agent-agent", "env")).read()
    ok("EXCEPTION" not in log and "AA_JUDGE_MODEL=opus" in envfile and sql("select judge_model from sessions where id='%s'" % SID) == "", "choosing a model on the Sessions page sets it for every session", (v, envfile, log))
    ok(v[:2] == [0, "haiku|sonnet|opus|fable"], "…from the same kind of dropdown", v)
    v, log = browse(session, SELECTED)
    ok(v[:1] == ["Default (opus)"], "the session then follows it", v)
    fresh_goal()
    v, log = browse("index.html", click(".gcell", "pause"), click(".gcell", "unpause"))
    ok("EXCEPTION" not in log and events() == "goal_paused,goal_resumed", "Pause and Resume in the goal cell work", (v, events(), log))
    v, log = browse("index.html", click(".tbl .menu", "pause"), click(".tbl .menu", "unpause"), click(".tbl .menu", "cancel"), CONFIRM)
    ok("EXCEPTION" not in log and events() == "goal_paused,goal_resumed,goal_paused,goal_resumed,goal_cancelled", "so do the row menu's Pause, Resume and Drop", (v, events(), log))

    print("activity page")
    sql("delete from events; insert into events (session_id, kind, detail, created_at) select '%s', case when i %% 2 = 0 then 'nudge' else 'verdict' end, 'row ' || i, now() - (i || ' seconds')::interval from generate_series(1, 130) i" % SID)
    PAGE = "(() => [document.querySelectorAll('#tl .ev').length, (document.querySelector('#tl .ev .d') || {}).textContent, (document.querySelector('#pager .pager') || {}).textContent].join(' / '))()"
    def pg(which):
        return "(() => { const b = document.querySelector('#pager [data-pg=\"%s\"]'); if (!b || b.disabled) return 'no button'; b.click(); return 'clicked'; })()" % which
    CHIP = "(() => { document.querySelector('#chips [data-f=\"nudges\"]').click(); return 'clicked'; })()"
    v, log = browse("activity.html", PAGE, pg("1"), PAGE, pg("1"), PAGE, pg("first"), PAGE, CHIP, PAGE)
    ok("EXCEPTION" not in log and v[0].startswith("50 / row 1 / 1–50 of 130") and "Page 1 of 3" in v[0], "the Activity page shows fifty events and a pager", (v, log))
    ok(v[2].startswith("50 / row 51 / 51–100 of 130") and v[4].startswith("30 / row 101 / 101–130 of 130"), "Older goes through the pages to the last one", v)
    ok(v[6].startswith("50 / row 1 / 1–50 of 130"), "Newest goes back to the first", v)
    ok(v[8].startswith("50 / row 1 / 1–50 of 130") and "Page 1 of 3" in v[8], "a filter starts again from its first page", v)
finally:
    daemon.terminate()
    subprocess.run(PSQL + ["-c", "DROP DATABASE IF EXISTS " + DB, "postgres"], stderr=subprocess.DEVNULL)

print("\n" + ("all passed" if not fails else "%d failed" % len(fails)))
sys.exit(1 if fails else 0)

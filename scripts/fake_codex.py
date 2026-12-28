#!/usr/bin/env python3
"""Stand-in for the `codex` CLI in the tests. It records how it was called (queue, mcp, exec), answers
an `exec` run the way a partner without a terminal would, and plays the parts that have to do with accounts: `login`, the app server's account calls, and the shared server.
A login (auth.json) is {"email", "plan", "use": [5 h %, 7 days %], "token"}; the shared server keeps
the one it started with in memory (server.json), as the real one does."""
import json, os, sys, time
args = sys.argv[1:]
log = os.environ.get("AA_CODEX_LOG")
home = os.environ.get("CODEX_HOME") or os.path.join(os.path.expanduser("~"), ".codex")
auth, server = os.path.join(home, "auth.json"), os.path.join(home, "server.json")

def read(p):
    return json.load(open(p)) if os.path.exists(p) else None

if args == ["app-server"]:
    for line in sys.stdin:
        q = json.loads(line)
        if q.get("id") is None:
            continue
        a, r = read(auth), {}
        if q["method"] == "account/read":
            r = {"result": {"account": a and {"type": "chatgpt", "email": a["email"], "planType": a["plan"], "workspaceName": None}, "requiresOpenaiAuth": True}}
        elif q["method"] == "account/rateLimits/read":
            if not a or a.get("dead"):
                r = {"error": {"code": -32600, "message": "Your session has ended. Please log out and sign in again."}}
            else:
                w = lambda p, m: {"usedPercent": p, "windowDurationMins": m, "resetsAt": int(time.time()) + m * 40}
                r = {"result": {"accountId": "id-" + a["email"], "rateLimits": {"primary": w(a["use"][0], 300), "secondary": w(a["use"][1], 10080), "planType": a["plan"]}}}
        print(json.dumps(dict(r, id=q["id"])), flush=True)
    sys.exit()
if log:
    with open(log, "a") as f:
        f.write(json.dumps(args) + "\n")
if args[:2] == ["app-server", "daemon"]:
    what, up = args[2], os.path.exists(server)
    if what == "version":
        print(json.dumps({"status": "running" if up else "notRunning"}))
    elif what == "stop":
        if os.path.exists(os.path.join(home, "stuck")):
            sys.exit("app server did not stop")
        os.remove(server)
        a = read(auth)      # it renewed its login while it ran
        a["token"] += "+"
        json.dump(a, open(auth, "w"))
    elif what in ("start", "restart"):
        json.dump({"email": read(auth)["email"], "path": os.environ.get("PATH", "")}, open(server, "w"))
elif args[:1] == ["exec"]:
    # a partner: it says which conversation it is, reads the question, and leaves its answer in the -o file
    again = args[1:2] == ["resume"]
    thread = args[2] if again else "01a28896-0000-7000-8000-%012x" % os.getpid()
    if again and os.path.exists(os.path.join(home, "gone-" + thread)):
        sys.exit("no rollout found for thread " + thread)
    print(json.dumps({"type": "thread.started", "thread_id": thread}), flush=True)
    asked = sys.stdin.read().strip().split("\n")[-1]
    if "take your time" in asked:
        time.sleep(9)
    if "too busy" in asked and not os.path.exists(os.path.join(home, "refused")):
        open(os.path.join(home, "refused"), "w").close()    # refused once; the next run gets through
        print(json.dumps({"type": "turn.failed", "error": {"message": "exceeded retry limit, last status: 429 Too Many Requests, request id: 0a1b. Try again at %s UTC."
            % time.strftime("%Y-%m-%d %H:%M:%S", time.gmtime())}}), flush=True)
        sys.exit(1)
    with open(args[args.index("-o") + 1], "w") as f:
        f.write("PARTNER %s: %s\n" % ("again" if again else "new", asked))
    print(json.dumps({"type": "turn.completed"}), flush=True)
elif args[:1] == ["login"]:
    who = os.environ.get("AA_FAKE_LOGIN")
    if not who:
        sys.exit("login was cancelled")
    json.dump({"email": who, "plan": "plus", "use": [5, 6], "token": "t-" + who}, open(auth, "w"))

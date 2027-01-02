#!/usr/bin/env python3
"""Stands in for `claude -p` in the integration test: reads the judge's prompt on stdin and
answers from a marker in the agent's last message. Every prompt is appended to $AA_JUDGE_LOG."""
import json, os, sys

prompt = sys.stdin.read()
log = os.environ.get("AA_JUDGE_LOG")
if log:
    with open(log, "a") as f:
        model = sys.argv[sys.argv.index("--model") + 1] if "--model" in sys.argv else "?"
        f.write("MODEL " + model + "\n" + prompt + "\n=====\n")
last = prompt.split("THE AGENT'S LAST MESSAGE", 1)[-1].split('"""')[1] if "THE AGENT'S LAST MESSAGE" in prompt else ""

if "WHAT THE PERSON WANTS TO SAY" in prompt:   # the Send dialog's "Write it with Claude"
    note = prompt.split("WHAT THE PERSON WANTS TO SAY", 1)[1].split('"""')[1].strip()
    if "[[BOOM]]" in note:
        sys.stderr.write("API Error: overloaded\n")
        sys.exit(1)
    print(json.dumps({"message": "Written out: " + note if note else "", "why": "took the note as it is" if note else "say what to tell it"}))
    sys.exit(0)
if "DID THE PERSON ASK FOR IT?" in prompt:
    print(json.dumps({"ok": "[[NOTASKED]]" not in prompt.split("WHAT THE PERSON WROTE NOW", 1)[1], "why": "-"}))
    sys.exit(0)
if "WHO IS THIS MESSAGE FOR?" in prompt:   # the answer is in the message itself: [[R {...}]]
    said = prompt.rsplit("THE MESSAGE (", 1)[1].split("Reply with ONLY one JSON", 1)[0]
    if "[[BOOM]]" in said:
        sys.exit(1)
    if "[[SLOW]]" in said:
        __import__("time").sleep(4)
    # ~P is an e that is not in the message itself
    turns = [t.split("]]", 1)[0].replace("~]", "]").replace("~P", "e") for t in said.split("[[R ")[1:]]
    print(turns[min(prompt.count("=== look-up"), len(turns) - 1)] if turns else json.dumps({"to": [], "sure": False}))
    sys.exit(0)
if "ONE AGENT STOPPED" in prompt:   # does a rule answer what it asks
    if "[[BOOM]]" in last:
        sys.exit(1)
    rid = prompt.split("THEIR RULES:", 1)[1].strip().split(".")[0]
    print(json.dumps({"go": "[[GO]]" in last, "rule": int(rid), "what": "switch to the second"}))
    sys.exit(0)
if "Two AI coding agents work in the same folder" in prompt:   # what Claude Code and Codex said about each other's work
    import re
    said = [(int(i), w.lower(), b) for i, w, b in re.findall(r"^#(\d+) \S+ \S+ (CLAUDE|CODEX): (.*)$", prompt.split("MESSAGES, oldest first:", 1)[1], re.M)]
    was = re.findall(r"^(\d+)\. \((claude|codex), #\d+\)", prompt.split("POINTS STILL OPEN", 1)[1].split("MESSAGES, oldest first:")[0], re.M)
    def answer(by, after):
        return next((i for i, w, b in said if i > after and w != by and "[[FIXED]]" in b), 0)
    good = lambda i: {"outcome": "right" if i else "open", "checked": bool(i), "changed": "fixed it" if i else "", "effect": "9 to 3 errors" if i else "", "reply": i}
    new = [dict(by=w, kind="bug", what=b.replace("[[POINT]]", "").strip(), msg=i, **good(answer(w, i))) for i, w, b in said if "[[POINT]]" in b]
    new.append(dict(by="claude", kind="bug", what="made up", msg=99999999, **good(0)))
    print(json.dumps({"new": new, "settled": [dict(id=int(i), **good(answer(w, 0))) for i, w in was if answer(w, 0)],
                      "tests": [{"who": "codex", "passed": 3, "total": 4, "msg": i} for i, w, b in said if "[[TEST]]" in b],
                      "refused": [{"by": w, "what": "will not release it", "msg": i} for i, w, b in said if "[[REFUSE]]" in b]}))
    sys.exit(0)
if "THE RULES:" in prompt:   # does a session follow the rules
    did = prompt.split("WHAT IT DID", 1)[1]
    ids = [l.split(".")[0] for l in prompt.split("THE RULES:", 1)[1].split("WHAT COMES BEFORE", 1)[0].strip().splitlines()]
    print(json.dumps({"rules": [{"id": int(i), "verdict": "broken" if "left it uncommitted" in did else "followed" if "git push" in did else "none", "why": "read in its log"} for i in ids]}))
    sys.exit(0)
if "[[BOOM]]" in last:
    sys.stderr.write("API Error: overloaded\n")
    sys.exit(1)
if "[[ETA2H]]" in last:
    out = {"verdict": "waiting", "reason": "the training run takes about two hours", "wake_in": 120,
           "wake": "The training run you started on box 1023 should be finished:\nread the eval and push the model if it beats 8.1."}
elif "[[ETA9H]]" in last:
    out = {"verdict": "waiting", "reason": "nine more hours of training", "wake_in": "540",
           "wake": "Check that the training run is still alive and read the newest eval."}
elif "[[NOETA]]" in last:
    out = {"verdict": "waiting", "reason": "a deploy is rolling out."}
elif "[[ASK]]" in last:
    out = {"verdict": "needs_user", "reason": "it asks which region to deploy to"}
elif "[[HALF]]" in last:
    out = {"verdict": "continue", "reason": "only half of the tests were run.", "next": "run the other half of the tests and fix what fails"}
else:
    out = {"verdict": "continue", "reason": "work remains", "next": "keep going"}
print("Here is my answer:\n" + json.dumps(out))

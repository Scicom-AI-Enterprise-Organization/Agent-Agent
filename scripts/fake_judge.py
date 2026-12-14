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

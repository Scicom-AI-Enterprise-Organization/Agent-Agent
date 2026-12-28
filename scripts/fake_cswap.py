#!/usr/bin/env python3
"""Stand-in for claude-swap's `cswap`, for the tests: two accounts, `list --json` and `switch N --json`.
Its state lives next to it, in cswap.json; "use" there sets an account's 5-hour and 7-day percent."""
import json, os, sys
STATE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "cswap.json")
st = json.load(open(STATE)) if os.path.exists(STATE) else {"active": 1}
def acct(n, email, pct5, pct7):
    pct5, pct7 = st.get("use", {}).get(str(n), (pct5, pct7))
    return {"number": n, "email": email, "organizationName": "Org %d" % n, "active": st["active"] == n, "usageStatus": "ok",
            "plan": {"label": "Max"}, "usage": {"fiveHour": {"pct": pct5, "resetsAt": "2030-01-01T00:00:00Z", "countdown": "2h"},
                                                "sevenDay": {"pct": pct7, "resetsAt": "2030-01-05T00:00:00Z", "countdown": "4d"}}}
args = [a for a in sys.argv[1:] if a != "--json"]
if args[:1] == ["list"]:
    print(json.dumps({"schemaVersion": 1, "activeAccountNumber": st["active"],
                      "accounts": [acct(1, "one@example.com", 12, 40), acct(2, "two@example.com", 3, 95)]}))
elif args[:1] == ["switch"] and len(args) == 2:
    if args[1] not in ("1", "2"):
        print(json.dumps({"schemaVersion": 1, "error": {"type": "AccountNotFound", "message": "no account " + args[1]}}))
        sys.exit(1)
    old, st["active"] = st["active"], int(args[1])
    json.dump(st, open(STATE, "w"))
    email = {1: "one@example.com", 2: "two@example.com"}
    print(json.dumps({"schemaVersion": 1, "switched": old != st["active"], "from": {"number": old, "email": email[old]},
                      "to": {"number": st["active"], "email": email[st["active"]]}, "strategy": "direct", "reason": "switched",
                      "message": "Switched to Account-%d (%s)" % (st["active"], email[st["active"]]), "warnings": []}))
else:
    sys.exit(2)

"""A stand-in for the Telegram Bot API, for testing. Records what the bot sends to sent.jsonl,
and hands out the updates queued in updates.jsonl (one JSON object per line, appended by the test)."""
import json, sys, time, os
from http.server import BaseHTTPRequestHandler, HTTPServer

DIR = sys.argv[1]
PORT = int(sys.argv[2])
SENT = os.path.join(DIR, "sent.jsonl")
UPD = os.path.join(DIR, "updates.jsonl")
state = {"next_msg": 100}

class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(n) or b"{}") if n else {}
        method = self.path.rsplit("/", 1)[-1]
        if "/bot123456789:" not in self.path:
            return self.reply({"ok": False, "description": "Unauthorized"})
        if method == "getMe":
            return self.reply({"ok": True, "result": {"username": "aa_test_bot"}})
        if method == "getUpdates":
            state["seen"] = offset = max(body.get("offset", 0), state.get("seen", 0))  # what was confirmed is gone
            deadline = time.time() + 2
            while time.time() < deadline:
                ups = []
                if os.path.exists(UPD):
                    for line in open(UPD):
                        if line.strip():
                            u = json.loads(line)
                            if u["update_id"] >= offset:
                                ups.append(u)
                if ups:
                    return self.reply({"ok": True, "result": ups})
                time.sleep(0.2)
            return self.reply({"ok": True, "result": []})
        if method in ("editMessageText", "editMessageReplyMarkup", "answerCallbackQuery", "setMyCommands", "sendChatAction"):
            with open(os.path.join(DIR, "calls.jsonl"), "a") as f:
                f.write(json.dumps({"method": method, **body}) + "\n")
            return self.reply({"ok": True, "result": True})
        if method == "sendMessage":
            state["next_msg"] += 1
            with open(SENT, "a") as f:
                f.write(json.dumps({"message_id": state["next_msg"], **body}) + "\n")
            return self.reply({"ok": True, "result": {"message_id": state["next_msg"]}})
        self.reply({"ok": False, "description": "unknown method"})
    def reply(self, obj):
        b = json.dumps(obj).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

HTTPServer(("127.0.0.1", PORT), H).serve_forever()

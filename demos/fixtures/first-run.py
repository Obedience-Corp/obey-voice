#!/usr/bin/env python3
"""A stand-in Ollama for the first-run demo. Invented models; no inference."""

import json
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

CHAT = ["completion", "tools"]
MODELS = {
    "example-large:70b": (42_000_000_000, CHAT),
    "example-medium:14b": (9_300_000_000, CHAT),
    "example-small:4b": (2_600_000_000, CHAT),
    "example-embed:latest": (274_000_000, ["embedding"]),
}


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def reply(self, body):
        data = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/api/tags":
            self.reply({"models": [{"name": n, "model": n, "size": s} for n, (s, _) in MODELS.items()]})
        else:
            self.reply({"version": "0.40.0", "models": []})

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}")
        if self.path == "/api/show":
            self.reply({"capabilities": MODELS.get(body.get("model"), (0, []))[1], "model_info": {}})
        else:
            message = {"role": "assistant", "content": "Hello! I'm ready when you are."}
            self.reply({"model": body.get("model"), "message": message, "done": True, "done_reason": "stop"})


ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()

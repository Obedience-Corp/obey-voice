#!/usr/bin/env python3
"""Run the real TUI with seeded timers and a disposable config.

One timer runs out on camera so its last-seconds pulse and its firing show.
No personal config, audio or live model is used.
"""
import json
import os
from datetime import datetime, timedelta, timezone
from pathlib import Path
import subprocess
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Provider(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def begin(self):
        self.send_response(200)
        self.send_header('Content-Type', 'application/x-ndjson')
        self.end_headers()

    def reply(self, payload):
        self.wfile.write(json.dumps(payload).encode() + b'\n')
        self.wfile.flush()

    def do_GET(self):
        self.begin()
        self.reply({'models': [{'name': 'demo', 'model': 'demo'}]})

    def do_POST(self):
        self.rfile.read(int(self.headers.get('Content-Length', 0)))
        self.begin()
        try:
            self.reply({'message': {'role': 'assistant', 'content': 'Ready.'}, 'done': True, 'done_reason': 'stop'})
        except (BrokenPipeError, ConnectionResetError):
            pass


def seeded_timers(now):
    def timer(n, label, seconds, length):
        due = (now + timedelta(seconds=seconds)).astimezone().isoformat()
        return {'id': str(n), 'label': label, 'due_at': due, 'length': int(length * 1e9)}
    started = (now - timedelta(minutes=12, seconds=3)).astimezone().isoformat()
    return {'next_id': 5, 'stopwatches': [{'id': '5', 'label': 'run', 'started_at': started}], 'timers': [
        timer(1, 'tea', 412, 600),
        timer(2, 'pasta', 50, 480),
        timer(3, 'stretch', 24, 60),
        timer(4, 'call the vet', 3 * 3600 + 15 * 60, 0),
    ]}


def main():
    binary = Path('bin/obey-voice').resolve()
    with tempfile.TemporaryDirectory(prefix='obey-timers-') as temporary:
        demo_dir = Path(temporary)
        config = demo_dir / '.obey/agents/voice/obey-voice'
        config.mkdir(parents=True)
        server = ThreadingHTTPServer(('127.0.0.1', 0), Provider)
        (config / 'config.yaml').write_text(f'''brain_provider: ollama
ollama_host: http://127.0.0.1:{server.server_port}
ollama_model: demo
agent_name: Obey
active_persona: obey
tts_provider: kokoro
vad_enabled: false
talk_hotkey_enabled: false
voice_workers_disabled: true
voice_work_enabled: false
voice_timers: true
skills_enabled: false
''')
        (config / 'timers.json').write_text(json.dumps(seeded_timers(datetime.now(timezone.utc))))
        environment = {
            'HOME': temporary, 'PATH': os.environ['PATH'],
            'TERM': 'xterm-256color', 'COLORTERM': 'truecolor',
            'CLICOLOR_FORCE': '1', 'FORCE_COLOR': '1',
            'OBEY_VOICE_COLOR_PROFILE': 'truecolor',
        }
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            with subprocess.Popen([str(binary), '-t', '-n'], cwd=demo_dir, env=environment) as process:
                try:
                    code = process.wait()
                except KeyboardInterrupt:
                    try:
                        code = process.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        process.terminate()
                        code = process.wait(timeout=5)
                if code not in (0, -2):
                    raise SystemExit(code)
        finally:
            server.shutdown()
            server.server_close()


if __name__ == '__main__':
    main()

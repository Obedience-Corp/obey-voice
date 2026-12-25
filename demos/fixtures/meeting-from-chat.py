#!/usr/bin/env python3
"""Run the real TUI with a scripted recorder and a loopback model, with
disposable config."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import threading
import time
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
        request = json.loads(self.rfile.read(int(self.headers.get('Content-Length', 0))))
        self.begin()
        try:
            if request.get('options', {}).get('num_predict') == 1:
                self.reply({'message': {'role': 'assistant', 'content': 'Ready.'}, 'done': True})
                return
            for word in 'You went over the roadmap for Q3, and the budget still needs a decision today.'.split(' '):
                self.reply({'message': {'role': 'assistant', 'content': word + ' '}, 'done': False})
                time.sleep(.06)
            self.reply({'message': {'role': 'assistant', 'content': ''}, 'done': True, 'done_reason': 'stop'})
        except (BrokenPipeError, ConnectionResetError):
            pass


def main():
    binary = Path('bin/obey-voice').resolve()
    with tempfile.TemporaryDirectory(prefix='obey-meeting-chat-') as temporary:
        demo_dir = Path(temporary)
        config = demo_dir / '.obey/agents/voice/obey-voice'
        config.mkdir(parents=True)
        server = ThreadingHTTPServer(('127.0.0.1', 0), Provider)
        (config / 'config.yaml').write_text(f'''brain_provider: ollama
ollama_host: http://127.0.0.1:{server.server_port}
ollama_model: demo
ollama_num_ctx: 8192
continuity_num_ctx_ceil: 8192
agent_name: Obey
active_persona: obey
tts_provider: kokoro
vad_enabled: false
talk_hotkey_enabled: false
voice_workers_disabled: true
voice_work_enabled: false
skills_enabled: false
''')
        environment = {
            'HOME': temporary, 'PATH': os.environ['PATH'],
            'TERM': 'xterm-256color', 'COLORTERM': 'truecolor',
            'CLICOLOR_FORCE': '1', 'FORCE_COLOR': '1',
            'OBEY_VOICE_COLOR_PROFILE': 'truecolor', 'OBEY_VOICE_DEMO_MEETING': '1',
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

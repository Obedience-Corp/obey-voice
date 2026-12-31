#!/usr/bin/env python3
"""Two conversations in a row with a Drama 3 stand-in that takes a while to load.

Nothing is played: mic-key's arrangement of a host and a connected terminal
sends the sound to files. DEMO_LOG gets a line when the engine starts, has
loaded, and is asked to speak.
"""
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import threading
import time
import wave
from http.server import ThreadingHTTPServer

PORT = '17468'
MODELS = Path(os.environ.get('DEMO_MODELS', Path.home() / '.cache/obey-voice/models'))
WEIGHTS = 'drama-3-backbone-8bit-experts-Q4_K_S.gguf'
LOAD_SECONDS = float(os.environ.get('DEMO_LOAD_SECONDS', 14))
ENGINE = f'''#!{sys.executable}
import json, os, socketserver, sys, time
from http.server import BaseHTTPRequestHandler
if '--list-devices' in sys.argv:
    print(json.dumps({{'devices': [{{'backend': 'metal', 'index': 0, 'description': 'Stand-in', 'type': 'gpu', 'memory': {{'free_bytes': 64000000000}}}}]}}))
    sys.exit()
def log(what):
    with open(os.environ['DEMO_LOG'], 'a') as f: f.write(f'{{time.time():.1f}} {{what}}\\n')
log('engine started')
time.sleep({LOAD_SECONDS})
log('engine loaded')
class Handler(BaseHTTPRequestHandler):
    def address_string(self): return 'local'
    def log_message(self, *_): pass
    def answer(self, body):
        self.send_response(200); self.send_header('Content-Length', str(len(body))); self.end_headers(); self.wfile.write(body)
    def do_GET(self): self.answer(b'{{}}')
    def do_POST(self):
        text = json.loads(self.rfile.read(int(self.headers['Content-Length'])))['input']
        log('speak: ' + text)
        self.answer(bytes(2 * 44100 * 3))
class Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer): daemon_threads = True
Server(sys.argv[sys.argv.index('--host') + 1].removeprefix('unix:'), Handler).serve_forever()
'''


class Provider(runpy.run_path(str(Path(__file__).with_name('context-meter.py')))['Provider']):
    def do_POST(self):
        self.rfile.read(int(self.headers.get('Content-Length', 0)))
        self.begin()
        self.reply({'message': {'role': 'assistant', 'content': 'It rained all morning. The garden loved it.'}, 'done': False})
        self.reply({'message': {'role': 'assistant', 'content': ''}, 'done': True, 'done_reason': 'stop'})


def main():
    binary = str(Path('bin/obey-voice').resolve())
    server = ThreadingHTTPServer(('127.0.0.1', 0), Provider)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    with tempfile.TemporaryDirectory(prefix='ov-load-', dir='/tmp') as temporary:
        root = Path(temporary)
        models = root / 'models'
        models.mkdir()
        for model in MODELS.iterdir():
            if model.name not in ('audio-cpp', 'drama-3', 'drama-3-voices'):
                (models / model.name).symlink_to(model)
        engine = models / 'audio-cpp/bin/audiocpp_server'
        engine.parent.mkdir(parents=True)
        engine.write_text(ENGINE)
        engine.chmod(0o755)
        (models / 'drama-3').mkdir()
        with open(models / 'drama-3' / WEIGHTS, 'wb') as weights:
            weights.truncate(24603394560)  # sparse: takes no disk space
        voice = models / 'drama-3-voices/narrator'
        voice.mkdir(parents=True)
        with wave.open(str(voice / 'reference.wav'), 'wb') as recording:
            recording.setparams((1, 2, 44100, 0, 'NONE', ''))
            recording.writeframes(bytes(2 * 44100 * 2))
        (voice / 'voice.json').write_text(json.dumps({'name': 'narrator', 'transcript': 'A quiet room.', 'seconds': 2, 'created_at': '2026-01-01T00:00:00Z', 'provenance': {'kind': 'recorded'}}))
        homes = {}
        for name in ('desk', 'laptop'):
            config = root / name / '.obey/agents/voice/obey-voice'
            config.mkdir(parents=True)
            (config / 'config.yaml').write_text(f'''models_dir: {models}
brain_provider: ollama
ollama_host: http://127.0.0.1:{server.server_port}
ollama_model: demo
active_persona: obey
tts_provider: drama-3
drama3_voice: narrator
drama3_keep_minutes: {os.environ.get('DEMO_KEEP', '1')}
talk_hotkey_enabled: false
voice_work_enabled: false
voice_tools_enabled: false
skills_enabled: false
''')
            homes[name] = {'DEMO_LOG': str(root / 'log'), **os.environ, 'HOME': str(root / name)}
        (root / 'script').write_text('wait 10m\n')

        def ask(*command):
            return subprocess.run([binary, 'host', *command], env=homes['desk'], capture_output=True, text=True).stdout

        def allow():
            for _ in range(60):
                for line in ask('devices').splitlines():
                    if 'not allowed' in line:
                        return ask('devices', 'grant', line.split()[0])
                time.sleep(.5)

        subprocess.run([binary, 'persona', 'edit', 'obey', '--tts-provider', 'drama-3', '--voice', 'narrator'], env=homes['desk'], stdout=subprocess.DEVNULL, check=True)
        host = subprocess.Popen([binary, 'host', '--name', 'desk', '--bind', '127.0.0.1', '--port', PORT, '--no-mdns'], env=homes['desk'],
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            code = ''
            while not code and host.poll() is None:
                time.sleep(.5)
                code = next((line.split('--code ')[1].split()[0] for line in ask('code').splitlines() if '--code ' in line), '')
            threading.Thread(target=allow, daemon=True).start()
            for pairing in (['--code', code], []):
                subprocess.run([binary, 'connect', f'127.0.0.1:{PORT}', *pairing, '--name', 'laptop', '--new', '--work-dir', str(root),
                                '--sound-script', str(root / 'script'), '--sound-out', str(root / 'out')], env=homes['laptop'])
        finally:
            host.terminate()
            host.wait()


if __name__ == '__main__':
    main()

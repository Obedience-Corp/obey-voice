#!/usr/bin/env python3
"""The real TUI with a microphone that hears a silent script, so no device opens.

One disposable home runs `obey-voice host` and the other connects to it. The
model is context-meter's loopback one. DEMO_MODELS is the folder with the voice
models, which is only read.
"""
import os
from pathlib import Path
import runpy
import subprocess
import tempfile
import threading
import time
from http.server import ThreadingHTTPServer

PORT = '17467'
MODELS = Path(os.environ.get('DEMO_MODELS', Path.home() / '.cache/obey-voice/models'))
Provider = runpy.run_path(str(Path(__file__).with_name('context-meter.py')))['Provider']


def main():
    binary = str(Path('bin/obey-voice').resolve())
    server = ThreadingHTTPServer(('127.0.0.1', 0), Provider)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    with tempfile.TemporaryDirectory(prefix='ov-mic-', dir='/tmp') as temporary:
        root = Path(temporary)
        models = root / 'models'
        models.mkdir()
        for model in MODELS.iterdir():
            (models / model.name).symlink_to(model)
        homes = {}
        for name in ('desk', 'laptop'):
            config = root / name / '.obey/agents/voice/obey-voice'
            config.mkdir(parents=True)
            (config / 'config.yaml').write_text(f'''models_dir: {models}
brain_provider: ollama
ollama_host: http://127.0.0.1:{server.server_port}
ollama_model: demo
active_persona: obey
tts_provider: kokoro
talk_hotkey_enabled: false
voice_workers_disabled: true
voice_work_enabled: false
voice_tools_enabled: false
skills_enabled: false
''')
            homes[name] = {**os.environ, 'HOME': str(root / name)}
        (root / 'script').write_text('wait 10m\n')

        def ask(*command):
            return subprocess.run([binary, 'host', *command], env=homes['desk'], capture_output=True, text=True).stdout

        def allow():
            for _ in range(60):
                for line in ask('devices').splitlines():
                    if 'not allowed' in line:
                        return ask('devices', 'grant', line.split()[0])
                time.sleep(.5)

        host = subprocess.Popen([binary, 'host', '--name', 'desk', '--bind', '127.0.0.1', '--port', PORT, '--no-mdns'], env=homes['desk'],
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            code = ''
            while not code and host.poll() is None:
                time.sleep(.5)
                code = next((line.split('--code ')[1].split()[0] for line in ask('code').splitlines() if '--code ' in line), '')
            threading.Thread(target=allow, daemon=True).start()
            subprocess.run([binary, 'connect', f'127.0.0.1:{PORT}', '--code', code, '--name', 'laptop', '--new', '--work-dir', str(root),
                            '--sound-script', str(root / 'script'), '--sound-out', str(root / 'out')], env=homes['laptop'])
        finally:
            host.terminate()
            host.wait()


if __name__ == '__main__':
    main()

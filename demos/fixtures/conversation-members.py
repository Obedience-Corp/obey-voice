#!/usr/bin/env python3
"""The real TUI with a persona who shares a name with somebody being talked about.

The model is a script on a loopback port and the home is disposable. --verify
checks who answered in the saved conversation.
"""
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import threading
from http.server import ThreadingHTTPServer

EVIDENCE = Path('bin/conversation-members-evidence.json')
REPLIES = [
    ('obey', 'Ask Milo what cake he likes, but keep the party quiet.'),
    ('milo', 'I like lemon cake. Wait, what party?'),
    ('obey', 'Lemon. Milo will never guess.'),
]


class Provider(runpy.run_path(str(Path(__file__).with_name('context-meter.py')))['Provider']):
    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers.get('Content-Length', 0))))
        self.begin()
        if request.get('format'):
            # What a small model makes of a reply that says a persona's name.
            asked = REPLIES[0][1] in json.dumps(request)
            to = {'kind': 'address' if asked else 'none', 'name': 'Milo' if asked else '', 'bare': False}
            self.reply({'message': {'role': 'assistant', 'content': json.dumps(to)}, 'done': True})
        elif (request.get('options') or {}).get('num_predict') == 1:
            self.reply({'message': {'role': 'assistant', 'content': 'Ready.'}, 'done': True})
        else:
            said = '\n'.join(m.get('content', '') for m in request.get('messages', []))
            text = REPLIES[1][1] if request.get('model') == 'demo-milo' else REPLIES[2][1] if 'Which cake' in said else REPLIES[0][1]
            self.reply({'message': {'role': 'assistant', 'content': text}, 'done': False})
            self.reply({'message': {'role': 'assistant', 'content': ''}, 'done': True, 'done_reason': 'stop'})

    def do_GET(self):
        self.begin()
        self.reply({'models': [{'name': name, 'model': name} for name in ('demo-obey', 'demo-milo')]})


def verify():
    sessions = json.loads(EVIDENCE.read_text())
    said = [(turn.get('persona_id'), turn['content']) for turn in sessions[0]['turns'] if turn['role'] == 'assistant']
    if len(sessions) != 1 or said != REPLIES:
        raise SystemExit(f'unexpected replies: {said}')
    members = sessions[0]['participation']['members']
    if 'milo' in members or 'obey' not in members:
        raise SystemExit(f'unexpected members: {members}')
    print('Milo answered while in the conversation and not once out of it.')


def main():
    if sys.argv[1:] == ['--verify']:
        return verify()
    binary, evidence = Path('bin/obey-voice').resolve(), EVIDENCE.resolve()
    evidence.unlink(missing_ok=True)
    server = ThreadingHTTPServer(('127.0.0.1', 0), Provider)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    with tempfile.TemporaryDirectory(prefix='obey-members-') as temporary:
        config = Path(temporary) / '.obey/agents/voice/obey-voice'
        config.mkdir(parents=True)
        (config / 'config.yaml').write_text(f'''brain_provider: ollama
ollama_host: http://127.0.0.1:{server.server_port}
ollama_model: demo-obey
agent_name: Obey
active_persona: obey
tts_provider: kokoro
talk_hotkey_enabled: false
voice_workers_disabled: true
voice_work_enabled: false
voice_tools_enabled: false
skills_enabled: false
''')
        for persona in ('obey', 'jarvis', 'veronica', 'samantha', 'santa', 'milo'):
            directory = config / 'personas' / persona
            directory.mkdir(parents=True)
            (directory / 'persona.yaml').write_text(f'''schema: obey-voice.persona.v1
id: {persona}
display_name: {persona.capitalize()}
brain: {{provider: ollama, model: demo-{'milo' if persona == 'milo' else 'obey'}}}
tts: {{provider: kokoro, voice: af_heart}}
prompts: {{persona: {'obey' if persona == 'milo' else persona}}}
''')
        environment = {'HOME': temporary, 'PATH': os.environ['PATH'], 'TERM': 'xterm-256color', 'COLORTERM': 'truecolor',
                       'CLICOLOR_FORCE': '1', 'FORCE_COLOR': '1', 'OBEY_VOICE_COLOR_PROFILE': 'ansi'}
        try:
            subprocess.run([str(binary), '-t', '-n'], cwd=temporary, env=environment)
        except KeyboardInterrupt:
            pass
        finally:
            evidence.write_text(json.dumps([json.loads(path.read_text()) for path in sorted((config / 'sessions').glob('*.json'))]))


if __name__ == '__main__':
    main()

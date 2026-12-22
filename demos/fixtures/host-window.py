#!/usr/bin/env python3
"""Three invented computers in one terminal, each with a disposable home.

"desk" runs the real `obey-voice host`, with a scripted model on loopback.
"laptop" and "tablet" are the real `obey-voice connect`. The laptop reaches
the desk through a relay on another port, which is what gets cut. This script
types what a person would, including the codes it reads off the desk's screen.
No personal config, clipboard, audio or live model is used.
"""
import json
import os
from pathlib import Path
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT, RELAY = 7263, 7300
ANSWERS = [
    ('three days in lisbon', 'Day one: Alfama on foot, then a tram up to Graça. Day two: Belém, early. '
     'Day three: the train to Sintra.'),
    ('soup', 'Leek and potato. Sweat two leeks in butter, add three potatoes and stock, simmer for '
     'twenty minutes, then blend.'),
    ('serve with', 'Toasted rye and a poached egg. A little chive oil on top if you have some.'),
    ('which day', 'Day three. Sintra is cooler than the city, so keep it for the hot one.'),
]


class Model(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def begin(self):
        self.send_response(200)
        self.send_header('Content-Type', 'application/x-ndjson')
        self.end_headers()

    def say(self, content, done=False):
        self.wfile.write(json.dumps({'model': 'demo', 'message': {'role': 'assistant', 'content': content},
                                     'done': done, 'done_reason': 'stop' if done else ''}).encode() + b'\n')
        self.wfile.flush()

    def do_GET(self):
        self.begin()
        self.wfile.write(json.dumps({'models': [{'name': 'demo', 'model': 'demo'}]}).encode())

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers.get('Content-Length', 0))) or b'{}')
        self.begin()
        asked = [m.get('content', '') for m in request.get('messages', []) if m.get('role') == 'user']
        latest = asked[-1].lower() if asked else ''
        answer = next((text for key, text in ANSWERS if key in latest), 'Ready.')
        try:
            for word in answer.split(' '):
                self.say(word + ' ')
                time.sleep(0.03)
            self.say('', done=True)
        except (BrokenPipeError, ConnectionResetError):
            pass


class Relay:
    """The laptop's network."""

    def __init__(self):
        self.up, self.open = True, set()
        self.listener = socket.create_server(('127.0.0.1', RELAY))
        threading.Thread(target=self.accept, daemon=True).start()

    def accept(self):
        while True:
            near, _ = self.listener.accept()
            if not self.up:
                near.close()
                continue
            far = socket.create_connection(('127.0.0.1', PORT))
            self.open |= {near, far}
            for a, b in ((near, far), (far, near)):
                threading.Thread(target=self.copy, args=(a, b), daemon=True).start()

    @staticmethod
    def copy(a, b):
        try:
            while data := a.recv(65536):
                b.sendall(data)
        except OSError:
            pass
        for end in (a, b):
            try:
                end.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass

    def cut(self):
        self.up = False
        for end in self.open:
            try:
                end.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
        self.open = set()


class Screen:
    """The terminal, as tmux panes."""

    def __init__(self, root):
        self.root = root
        self.panes = {}

    def tmux(self, *args):
        return subprocess.run(['tmux', '-f', '/dev/null', '-S', str(self.root / 'tmux'), *args],
                              check=True, capture_output=True, text=True).stdout

    def shell(self, home):
        tools = self.root / 'bin'
        return ('env', '-i', f'HOME={self.root / home}', f'PATH={tools}:/usr/bin:/bin', 'TERM=tmux-256color',
                'COLORTERM=truecolor', 'CLICOLOR_FORCE=1', 'FORCE_COLOR=1', 'OBEY_VOICE_COLOR_PROFILE=truecolor',
                'BASH_SILENCE_DEPRECATION_WARNING=1', f'XDG_RUNTIME_DIR={self.root / home}', 'LANG=en_US.UTF-8', r'PS1=\[\e[36m\]$\[\e[0m\] ',
                'bash', '--noprofile', '--norc')

    def build(self, size):
        def pane(name, title, *split):
            self.panes[name] = self.tmux(*split, '-P', '-F', '#{pane_id}', '-c', str(self.root / name.split('-')[0]),
                                         *self.shell(name.split('-')[0])).strip()
            self.tmux('select-pane', '-t', self.panes[name], '-T', title)
        columns, rows = size
        pane('desk-host', 'desk', 'new-session', '-d', '-x', str(columns), '-y', str(rows))
        for option in (('default-terminal', 'tmux-256color'), ('escape-time', '0')):
            self.tmux('set', '-sg', *option)
        self.tmux('set', '-sa', 'terminal-overrides', ',*:RGB')
        for option in (('status', 'off'), ('pane-border-status', 'top'), ('pane-border-lines', 'heavy'),
                       ('pane-border-format', ' #[bold]#{pane_title}#[nobold] '), ('allow-rename', 'off'),
                       ('pane-border-style', 'fg=#4b5263'), ('pane-active-border-style', 'fg=#8be9fd')):
            self.tmux('set', '-g', *option)
        self.tmux('set', '-g', 'allow-set-title', 'off')
        pane('laptop', 'laptop', 'split-window', '-v', '-l', str(rows - 17), '-t', self.panes['desk-host'])
        pane('tablet', 'tablet', 'split-window', '-h', '-t', self.panes['laptop'])
        pane('desk-shell', 'desk, another terminal', 'split-window', '-h', '-l', '58', '-t', self.panes['desk-host'])

    def title(self, pane, text):
        self.tmux('select-pane', '-t', self.panes[pane], '-T', text)

    def type(self, pane, text, enter=True, speed=0.028):
        self.tmux('select-pane', '-t', self.panes[pane])
        for letter in text:
            self.tmux('send-keys', '-t', self.panes[pane], '-l', letter)
            time.sleep(speed)
        if enter:
            time.sleep(0.25)
            self.tmux('send-keys', '-t', self.panes[pane], 'Enter')

    def key(self, pane, key):
        self.tmux('send-keys', '-t', self.panes[pane], key)

    def text(self, pane):
        return self.tmux('capture-pane', '-p', '-J', '-S', '-200', '-t', self.panes[pane])

    def until(self, pane, pattern, nth=1, wait=40):
        end = time.time() + wait
        while time.time() < end:
            found = re.findall(pattern, self.text(pane))
            if len(found) >= nth:
                return found[-1]
            time.sleep(0.1)
        raise SystemExit(f'{pane} never showed {pattern!r} (x{nth}):\n{self.text(pane)}')


def play(screen, relay):
    code = r'--code (\d{6}(?:-[A-Z2-7]{4}){4})'
    grant = r'(obey-voice host devices grant [0-9a-f]{16})'
    chat = 'Type a message'

    time.sleep(1)
    screen.type('desk-host', 'obey-voice host --name desk --bind 127.0.0.1 --no-mdns')
    first = screen.until('desk-host', code)
    time.sleep(1.5)
    screen.type('laptop', f'obey-voice connect 127.0.0.1:{RELAY} --code {first} --name laptop --text', speed=0.015)
    allow = screen.until('laptop', grant)
    time.sleep(2)
    screen.type('desk-shell', allow, speed=0.02)
    second = screen.until('desk-host', code, nth=2)
    screen.type('tablet', f'obey-voice connect 127.0.0.1 --code {second} --name tablet --text', speed=0.015)
    allow = screen.until('tablet', grant)
    time.sleep(0.8)
    screen.type('desk-shell', allow, speed=0.02)
    screen.until('laptop', chat)
    screen.until('tablet', chat)
    time.sleep(1)
    screen.type('laptop', 'Plan three days in Lisbon.')
    screen.type('tablet', 'A soup for tonight?')
    screen.until('laptop', 'train to Sintra')
    screen.until('tablet', 'then blend')
    time.sleep(3)

    screen.title('laptop', 'laptop, network cut')
    relay.cut()
    screen.until('laptop', 'Reconnecting to desk')
    time.sleep(1)
    screen.type('tablet', 'What do I serve with it?')
    screen.until('tablet', 'chive oil')
    time.sleep(2)
    relay.up = True
    screen.title('laptop', 'laptop, network back')
    end = time.time() + 20
    while 'Reconnecting' in screen.tmux('capture-pane', '-p', '-t', screen.panes['laptop']):
        if time.time() > end:
            raise SystemExit('the laptop never came back')
        time.sleep(0.1)
    time.sleep(1.2)
    screen.type('laptop', 'Which day suits the heat?')
    screen.until('laptop', 'for the hot one')
    time.sleep(2.5)
    # The first Ctrl+C on an empty draft copies the last reply.
    screen.key('laptop', 'C-c')
    time.sleep(0.4)
    screen.key('laptop', 'C-c')
    screen.until('laptop', 'Saved on desk')
    time.sleep(6)


def main():
    binary = Path(sys.argv[1] if len(sys.argv) > 1 else 'bin/obey-voice').resolve()
    size = shutil.get_terminal_size()
    # Short: a socket's path has to fit in about a hundred characters.
    with tempfile.TemporaryDirectory(prefix='ovd', dir='/tmp') as temporary:
        root = Path(temporary)
        model = ThreadingHTTPServer(('127.0.0.1', 0), Model)
        threading.Thread(target=model.serve_forever, daemon=True).start()
        for name in ('desk', 'laptop', 'tablet'):
            config = root / name / '.obey/agents/voice/obey-voice'
            config.mkdir(parents=True)
            (config / 'config.yaml').write_text(f'''brain_provider: ollama
ollama_host: http://127.0.0.1:{model.server_port}
ollama_model: demo
agent_name: Obey
active_persona: obey
tts_provider: kokoro
vad_enabled: false
talk_hotkey_enabled: false
voice_workers_disabled: true
voice_work_enabled: false
skills_enabled: false
''')
        tools = root / 'bin'
        tools.mkdir()
        (tools / 'obey-voice').symlink_to(binary)
        for name in ('pbcopy', 'wl-copy', 'xclip', 'osascript'):
            (tools / name).write_text('#!/bin/sh\ncat > /dev/null\n')
            (tools / name).chmod(0o755)
        screen, relay = Screen(root), Relay()
        screen.build(size)
        failed = []

        def run():
            try:
                play(screen, relay)
            except (SystemExit, subprocess.CalledProcessError) as error:
                failed.append(error)
            finally:
                # The host ends its conversations before it goes.
                screen.key('desk-host', 'C-c')
                time.sleep(2)
                screen.tmux('kill-server')
        script = threading.Thread(target=run)
        script.start()
        subprocess.run(['tmux', '-S', str(root / 'tmux'), 'attach'], check=False,
                       env={**os.environ, 'TERM': 'xterm-256color', 'TMUX': ''})
        script.join()
        model.shutdown()
        if failed:
            Path('demos/frames').mkdir(exist_ok=True)
            Path('demos/frames/host-window-failed.txt').write_text(str(failed[0]))
            raise failed[0]
    # The recording waits for this before it closes the terminal.
    print('The computers are off')


if __name__ == '__main__':
    main()

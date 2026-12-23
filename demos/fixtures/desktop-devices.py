#!/usr/bin/env python3
"""Obey Voice on another computer, inside the desktop app, as an MP4.

This computer is "Studio": it runs the real engine, host, voices and Ollama
model in a disposable home. Another one, with Linux, is "Laptop". It also draws
both apps, each on a display that nobody sees (desktop_screen.py), so that no
window opens anywhere. Studio's app is there too, with its engine here.

The laptop's microphone hears WAV files and its speaker is a WAV file, so no
device is opened and nothing is heard. The picture is what the two displays
showed, and the sound what the microphone heard and the speaker played, all
timed by the laptop's clock. The two real addresses are shown as 192.0.2.20.

    DEMO_LAPTOP=you@laptop DEMO_LAPTOP_DIR=/path/with/both/programs \\
      uv run --with pillow demos/fixtures/desktop-devices.py ENGINE OUT.mp4
    ... desktop-devices.py ENGINE failures     # checks, with no film

DEMO_LAPTOP_DIR holds `app`, the desktop app, and `engine`, its companion built
with `-tags desktopfixture`. ENGINE is the plain companion of this computer,
called `engine`. macOS asks before a login service may read an external drive,
so neither it, nor the libraries beside it, nor the models may be on one.
DEMO_VULKAN is a software Vulkan driver there (see desktop_screen.py),
DEMO_SIZE the size of each window, DEMO_NAMES what the two are called,
DEMO_MODELS the folder with the voice models here (only read), DEMO_MODEL the
Ollama model, DEMO_ADDRESS this computer's address on the network they share,
and DEMO_KEEP a folder for the pictures and recordings.
"""
import hashlib
import json
import os
from pathlib import Path
import secrets
import shlex
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time

HERE = Path(__file__).resolve().parent
PORT, RELAY = 17563, 17565
SIZE = os.environ.get('DEMO_SIZE', '900x760')
MODELS = Path(os.environ.get('DEMO_MODELS', Path.home() / '.cache/obey-voice/models'))
MODEL = os.environ.get('DEMO_MODEL', 'qwen3:8b')
LAPTOP, THERE = os.environ['DEMO_LAPTOP'], os.environ['DEMO_LAPTOP_DIR']
ADDRESS = os.environ['DEMO_ADDRESS']
KEEP = Path(os.environ['DEMO_KEEP']) if 'DEMO_KEEP' in os.environ else None
CONFIG = '.obey/agents/voice/obey-voice'
HOST, DEVICE = os.environ.get('DEMO_NAMES', 'Studio,Laptop').split(',')

SPOKEN = {
    'story': 'Tell me a long story about a lighthouse keeper and the sea.',
    'stop': 'Stop, that is enough. How many days are there in a week?',
}
# The first reply is to what is typed.
SCRIPT = '''wait speaking
wait quiet 2500ms
say story.wav
wait speaking
wait 5s
mark interrupt
say stop.wav
wait speaking
wait quiet 2s
mark talked
'''


class Studio:
    """This computer's engine, for an app that is drawn elsewhere."""

    def __init__(self, root, engine):
        self.root, self.home, self.secret = root, root / 'studio', secrets.token_hex(16)
        self.engine, self.children = root / 'engine', []
        for file in (engine, *engine.parent.glob('*.dylib')):
            shutil.copy2(file, root)
        config = self.home / CONFIG
        (config / 'host').mkdir(parents=True, mode=0o700)
        (root / 'models').mkdir()
        for model in MODELS.iterdir():
            # Named one by one, so that nothing is ever saved among them.
            if 'drama' not in model.name:
                (root / 'models' / model.name).symlink_to(model)
        (config / 'config.yaml').write_text(f'''models_dir: {root / "models"}
brain_provider: ollama
ollama_model: {MODEL}
active_persona: obey
tts_provider: kokoro
barge_in_enabled: true
voice_frontend: nlms
talk_hotkey_enabled: false
voice_workers_disabled: true
voice_work_enabled: false
skills_enabled: false
''')
        self.settings = config / 'host/settings.json'
        self.settings.write_text(json.dumps({'name': HOST, 'port': PORT, 'no_mdns': True}))
        self.env = {'HOME': str(self.home), 'PATH': '/usr/bin:/bin:/usr/sbin:/sbin', 'LANG': 'en_US.UTF-8', 'XDG_RUNTIME_DIR': str(self.home),
                    'OBEY_VOICE_LOG_DIR': str(self.home / 'logs')}
        if 'DBUS_SESSION_BUS_ADDRESS' in os.environ:  # systemd's way in
            self.env |= {k: os.environ[k] for k in ('DBUS_SESSION_BUS_ADDRESS', 'XDG_RUNTIME_DIR') if k in os.environ}
        self.server = socket.create_server(('127.0.0.1', RELAY))
        threading.Thread(target=self.accept, daemon=True).start()

    def run(self, *args, text=None):
        return subprocess.run([self.engine, *args], env=self.env, input=text, check=True, capture_output=True, text=True).stdout

    def accept(self):
        while True:
            link, _ = self.server.accept()
            threading.Thread(target=self.relay, args=(link,), daemon=True).start()

    def relay(self, link):
        with link, link.makefile('rwb') as wire:
            hello = json.loads(wire.readline())
            if not secrets.compare_digest(hello['secret'], self.secret):
                return
            if hello['args'] != ['--bridge']:
                done = subprocess.run([self.engine, *hello['args']], env=self.env, capture_output=True, stdin=subprocess.DEVNULL)
                wire.write(json.dumps({'code': done.returncode, 'out': done.stdout.decode(), 'err': done.stderr.decode()}).encode() + b'\n')
                return
            child = subprocess.Popen([self.engine, '--bridge'], env=self.env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=open(self.root / 'studio.log', 'ab'))
            self.children.append(child)

            def back():
                for line in child.stdout:
                    wire.write(line)
                    wire.flush()

            thread = threading.Thread(target=back)
            thread.start()
            for line in wire:
                child.stdin.write(line)
                child.stdin.flush()
            child.stdin.close()
            child.wait()
            thread.join()

    def close(self):
        """Ends the host whatever happened, and says so if it is still there."""
        subprocess.run([self.engine, 'host', 'off'], env=self.env, capture_output=True)
        for child in self.children:
            if child.poll() is None:
                child.terminate()
                child.wait(20)
        label = 'obey-voice-host-' + hashlib.sha256(str(self.home / CONFIG).encode()).hexdigest()[:8]
        look = ['launchctl', 'print', f'gui/{os.getuid()}/{label}'] if sys.platform == 'darwin' else ['systemctl', '--user', 'cat', label]
        gone = subprocess.run(look, capture_output=True).returncode != 0
        print(f'login service {label}: {"gone" if gone else "STILL THERE"}')


class Screen:
    """An app on a display of the laptop's. Its commands are desktop_screen.py's."""

    def __init__(self, laptop, name, display):
        self.name = name
        self.process = subprocess.Popen(laptop.ssh(f'DEMO_VULKAN={shlex.quote(os.environ.get("DEMO_VULKAN", ""))} exec python3 {laptop.at}/desktop_screen.py '
                                                   f'serve {laptop.at} {name} {SIZE} {display} {THERE}/app'), stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        self.answer()

    def answer(self):
        line = self.process.stdout.readline()
        if not line:
            raise SystemExit(f"{self.name}'s screen is gone")
        got = json.loads(line)
        if 'error' in got:
            raise RuntimeError(f'{self.name}: {got["error"]}')
        return got['ok']

    def __getattr__(self, name):
        def order(*args):
            self.process.stdin.write(json.dumps([name, *args]) + '\n')
            self.process.stdin.flush()
            return self.answer()
        return order

    def text(self):
        return [w['name'] for w in self.widgets()]

    def leave(self):
        self.process.stdin.close()
        self.process.wait(40)


class Laptop:
    def __init__(self, root):
        self.root, self.processes = root, []
        self.at = self.ask('mktemp -d /tmp/ovd.XXXXXX').strip()
        self.put(HERE / 'desktop_screen.py', 'desktop_screen.py')

    def ssh(self, command, *options):
        return ['ssh', '-o', 'BatchMode=yes', *options, LAPTOP, command]

    def ask(self, command):
        return subprocess.run(self.ssh(command), check=True, capture_output=True, text=True, stdin=subprocess.DEVNULL).stdout

    def put(self, source, name):
        with open(source, 'rb') as f:
            subprocess.run(self.ssh(f'cat > {self.at}/{name}'), stdin=f, check=True)

    def write(self, name, text):
        subprocess.run(self.ssh(f'cat > {self.at}/{name}'), input=text, text=True, check=True)

    def get(self, name, to):
        with open(to, 'wb') as f:
            subprocess.run(self.ssh(f'cat {self.at}/{name}'), stdout=f, check=True)

    def connect(self, secret):
        """The two ways between the computers: the app of one to its engine,
        and the network of the other, which `cut` interrupts."""
        self.ask(f'mkdir -m 700 {self.at}/config')
        self.write('config/config.yaml', 'voice_frontend: nlms\n')
        self.write('Studio.json', json.dumps({'address': ADDRESS, 'relay': RELAY, 'secret': secret, 'env': {}}))
        self.write('Laptop.json', json.dumps({'address': '127.0.0.1', 'engine': [f'{THERE}/engine'], 'env': {
            'OBEY_VOICE_TEST_CONFIG': f'{self.at}/config', 'OBEY_VOICE_SOUND_SCRIPT': f'{self.at}/talk.script', 'OBEY_VOICE_SOUND_OUT': f'{self.at}/out'}}))
        self.write('talk.script', SCRIPT)
        self.processes += [
            subprocess.Popen(self.ssh('cat', '-R', f'127.0.0.1:{RELAY}:127.0.0.1:{RELAY}', '-o', 'ExitOnForwardFailure=yes'), stdin=subprocess.PIPE),
            subprocess.Popen(self.ssh(f'python3 {self.at}/desktop_screen.py network {PORT} {ADDRESS}:{PORT} {self.at}/cut'), stdin=subprocess.PIPE),
        ]
        time.sleep(2)

    def cut(self, on):
        self.ask(f'{"touch" if on else "rm"} {self.at}/cut')

    def close(self):
        for process in self.processes:
            process.stdin.close()
            process.terminate()
        self.ask(f'pkill -f "^python3 {self.at}/desktop_screen.py" ; true')
        # The folder that mktemp made, by the name that it gave.
        self.ask(f'python3 -c "import shutil, sys; shutil.rmtree(sys.argv[1])" {shlex.quote(self.at)}')


class Play:
    def __init__(self, root, engine):
        self.studio, self.laptop, self.captions, self.count = Studio(root, engine), Laptop(root), [], 0
        self.a = self.b = None

    def open(self):
        for name, text in SPOKEN.items():
            wav = self.studio.root / f'{name}.wav'
            self.studio.run('render', '--stdin', '--tts-provider', 'kokoro', '--voice', 'am_michael', '--out', wav, text=text)
            self.laptop.put(wav, f'{name}.wav')
        self.laptop.connect(self.studio.secret)
        self.a, self.b = Screen(self.laptop, 'Studio', ':77'), Screen(self.laptop, 'Laptop', ':78')
        self.a.open()
        self.b.open()
        self.a.click('Keep my setup and go to Home')

    def say(self, caption):
        """What the film says is happening from now on."""
        print(f'  {caption}', flush=True)
        self.captions.append((self.b.time(), caption))

    def shots(self, name):
        if KEEP:
            KEEP.mkdir(exist_ok=True)
            self.count += 1
            for screen in (self.a, self.b):
                screen.shot(f'{self.laptop.at}/shot.png')
                self.laptop.get('shot.png', KEEP / f'{self.count:02}-{name}-{screen.name}.png')

    def turn_on(self):
        self.a.click('Use on another device', 'tab')
        self.a.click('Let my other devices connect', 'check')
        self.a.until('Expires in', 60)

    def shown_code(self):
        shown = [w['name'] for w in self.a.widgets()]
        return next(t for t in shown if t.startswith('192.0.2.20')), next(t for t in shown if len(t) == 26 and t[:6].isdigit())

    def enter(self, address, code, name=None):
        for field, text in (('Address', address), ('Code', code), ('What to call this device there', name)):
            if text:
                self.b.click(field, 'entry')
                self.b.key('a', False, True)
                self.b.type(text)
        self.b.click('Connect')

    def allow(self):
        self.a.until('Waiting for you to allow it', 30)
        self.a.click('Allow')
        self.b.until('+ New conversation', 30)

    def expect(self, screen, text, wait=30):
        screen.until(text, wait)
        print(f'ok  {screen.name}: {text}', flush=True)

    def failures(self):
        """What goes wrong between two computers, one after the other."""
        a, b, studio = self.a, self.b, self.studio
        if 'DEMO_DARK' in os.environ:
            for screen in (a, b):
                screen.click('Dark', 'toggle')
        b.click('Connect to another computer')

        print('- the port is in use')
        with socket.create_server((ADDRESS, PORT)):
            a.click('Use on another device', 'tab')
            a.click('Let my other devices connect', 'check')
            self.expect(a, f'Another program on this computer is using port {PORT}.')
            self.expect(a, 'instead')
            self.shots('port-in-use')
        self.turn_on()

        print('- it is running already')
        second = subprocess.run([studio.engine, 'host', '--no-mdns', '--port', str(PORT + 1)], env=studio.env, capture_output=True, text=True, timeout=30)
        print('ok ' if second.returncode else 'FAILED', 'a second host says:', ' '.join((second.stdout + second.stderr).split())[:200])

        print('- a wrong code')
        address, code = self.shown_code()
        self.enter(address, ('1' if code[0] == '0' else '0') + code[1:], DEVICE)
        b.until('Connecting', 5, True)
        time.sleep(1)
        self.shots('wrong-code')
        print('ok  Laptop:', [t for t in b.text() if 'code' in t.lower()][1:3])

        print('- not allowed yet')
        self.enter(address, code)
        self.expect(b, 'to allow this device')
        a.until('Waiting for you to allow it', 30)
        self.shots('not-allowed-yet')

        print('- the network is lost')
        self.allow()
        self.shots('allowed')
        b.click('+ New conversation')
        self.expect(b, 'On ' + HOST, 90)
        time.sleep(2)
        self.shots('conversation')
        self.laptop.cut(True)
        self.expect(b, 'Reconnecting to')
        self.expect(b, 'No connection for 3 s')
        self.shots('network-lost')
        self.laptop.cut(False)
        self.expect(b, 'On ' + HOST, 60)

        print('- the app is closed: the conversation waits, and the microphone is let go')
        b.close()
        log = self.laptop.ask(f'cat {self.laptop.at}/out/log.jsonl')
        print('ok ' if 'mic closed' in log else 'FAILED', log.splitlines()[-1])
        b.open()
        b.click('Other computers', 'tab')
        b.click('Go back to it')
        self.expect(b, 'On ' + HOST, 60)

        print('- it is removed while it is connected')
        a.click('Remove')
        a.click('Remove device')
        self.expect(b, 'no longer allows this device')
        self.shots('removed')
        b.click('Forget')
        b.click('Forget computer')
        a.click('New code')
        time.sleep(2)
        self.enter(*self.shown_code())
        self.allow()

        print('- it is turned off while a conversation is open')
        b.click('+ New conversation')
        b.until('On ' + HOST, 60)
        a.click('Let my other devices connect', 'check')
        self.expect(a, 'One conversation is open. Turning this off saves and ends it.')
        a.click('Turn off')
        self.expect(b, 'stopped letting devices connect')
        self.expect(b, 'did not answer', 60)
        self.shots('turned-off')

        print('- an expired code')
        a.click('Let my other devices connect', 'check')
        a.until('It stays on', 60)
        self.expect(b, 'Ready', 60)
        if 'DEMO_EXPIRY' in os.environ:
            a.click('New code' if a.seen('New code') else 'Show a code')
            a.until('Expires in')
            address, code = self.shown_code()
            self.expect(a, 'This code has expired.', 660)
            b.click('Forget')
            b.click('Forget computer')
            self.enter(address, code)
            b.until('Connecting', 5, True)
            time.sleep(1)
            self.shots('expired')
            print('ok  Laptop:', [t for t in b.text() if 'code' in t.lower()][1:3])

    def close(self):
        for screen in (self.a, self.b):
            if screen:
                screen.leave()
        if KEEP:
            KEEP.mkdir(exist_ok=True)
            for name in ('Studio', 'Laptop'):
                self.laptop.get(f'{name}/session.log', KEEP / f'{name}-session.log')
        self.studio.close()
        self.laptop.close()


def main():
    engine, out = Path(sys.argv[1]).resolve(), sys.argv[2]
    # Short: a socket's path has to fit in about a hundred characters.
    with tempfile.TemporaryDirectory(prefix='ovd', dir='/tmp', ignore_cleanup_errors=True) as temporary:
        play = Play(Path(temporary).resolve(), engine)
        try:
            play.open()
            if out == 'try':
                exec(sys.stdin.read())
            elif out == 'failures':
                play.failures()
        finally:
            play.close()


if __name__ == '__main__':
    main()

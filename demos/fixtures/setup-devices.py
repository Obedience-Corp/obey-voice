#!/usr/bin/env python3
"""Setting up a second computer from the terminal app's own screens, as an MP4.

Two terminals side by side, each the real start menu: "desk" does the work and
"laptop" is in front of you. Turning it on, finding it, comparing the digits,
talking, disconnecting, returning and turning it off are all done with the keys a
person would press. The host is the real background service, under a name of its
own for its disposable home, and it is gone afterwards. Speech recognition, the
voice and the Ollama model are real, and WAV files stand in for the laptop's
microphone and speaker.

    uv run --with pillow demos/fixtures/setup-devices.py [BINARY] [OUT.mp4]

The settings are those of connected-sound.py, DEMO_LAPTOP among them. "desk" is
announced in a file and not on the network, so that no other computer nearby is
ever in the picture. With DEMO_NEARBY=1 it is announced and found for real,
which is a test and no film.

On macOS the background service asks the person for what a program needs leave
for: the local network with DEMO_NEARBY=1, and an external drive if BINARY, its
libraries or DEMO_MODELS are on one.
"""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import time

from PIL import Image, ImageDraw

spec = importlib.util.spec_from_file_location('connected_sound', Path(__file__).with_name('connected-sound.py'))
sound = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sound)
sound.COLUMNS, sound.ROWS = 80, 24

LOOK = os.environ.get('DEMO_NEARBY') == '1'
SHOWN = '192.0.2.7'
QUESTION = 'What is the capital of France? Answer in one short sentence.'
SCRIPT = '''mark begin
wait 5s
say question.wav
wait speaking
wait quiet 2500ms
mark end
'''


class Pair(sound.Computers):
    def __init__(self, root, binary):
        super().__init__(root, binary)
        self.captions = []
        for name in self.at:
            config = self.at[name] / '.obey/agents/voice/obey-voice'
            for folder in ('host', 'connect'):
                (config / folder).mkdir(mode=0o700)
        settings = {'name': 'desk', 'bind': sound.ADDRESS, 'port': sound.PORT}
        (self.at['desk'] / '.obey/agents/voice/obey-voice/host/settings.json').write_text(json.dumps(settings))
        (self.at['laptop'] / '.obey/agents/voice/obey-voice/connect/device-name').write_text('laptop\n')

    def command(self, name, *args):
        command = super().command(name, *args)
        if not LOOK:
            command.insert(2, f'OBEY_VOICE_DEMO_NETWORK={self.at[name] / "network"}')
        return command

    def announce(self):
        if not LOOK:
            self.ask('laptop', 'tee', self.at['laptop'] / 'network', text=self.ask('desk', 'cat', self.at['desk'] / 'network'))

    def digits(self, name):
        return self.until(name, r'show (\d{3} \d{3})\?')

    def host(self, *args):
        return self.ask('desk', *self.command('desk', 'host', *args))

    def screen(self, name):
        return self.tmux(name, 'capture-pane', '-p', '-t', name)

    def keys(self, name, *keys):
        self.tmux(name, 'send-keys', '-t', name, *keys)

    def choose(self, name, label, chosen='▸', pause=0.9, press=True, step='Down'):
        """Moves to the row and chooses it. Nothing is chosen but that row."""
        for _ in range(40):
            if any(chosen in line and label in line for line in self.screen(name).split('\n')):
                time.sleep(pause)
                if press:
                    self.keys(name, 'Enter')
                return
            self.keys(name, step)
            time.sleep(0.28)
        raise SystemExit(f'{name} has no {label!r}:\n{self.screen(name)}')

    def menu(self, name, hint):
        """Chooses the start menu's item with this hint, which only the one under the cursor shows."""
        self.choose(name, hint, chosen=' ')

    def start(self, name, *args):
        # Typing only and silent: this computer's own microphone and speaker are never opened.
        self.open(name, *self.command(name, '--text', '--no-voice', *args))
        self.until(name, 'New conversation')

    def script(self, text):
        self.ask('laptop', 'tee', self.at['laptop'] / 'talk.script', text=text)

    def say(self, text):
        self.captions.append((time.time(), text))

    def watch(self, name, frames):
        camera = subprocess.Popen(self.on(name, 'python3', '-c', sound.CAMERA, sound.FPS, *self.tmux_command(name, 'capture-pane', '-e', '-p', '-t', name)),
                                  stdout=subprocess.PIPE, text=True)

        def read():
            for line in camera.stdout:
                at, screen = json.loads(line)
                frames.append((at, screen.replace(sound.ADDRESS, SHOWN)))
        reader = threading.Thread(target=read)
        reader.start()
        return reader

    def prepare(self, script=SCRIPT):
        self.ask('desk', *self.command('desk', 'render', '--stdin', '--tts-provider', 'kokoro', '--voice', 'am_michael',
                                       '--out', self.at['laptop'] / 'question.wav'), text=QUESTION)
        self.ask('desk', *self.command('desk', 'persona', 'edit', 'obey', '--tts-provider', 'kokoro', '--voice', 'af_heart'))
        (self.at['laptop'] / 'talk.script').write_text(script)
        if sound.LAPTOP:
            self.move_laptop()
        self.start('desk')
        self.start('laptop', '--sound-script', self.at['laptop'] / 'talk.script', '--sound-out', self.at['laptop'] / 'out')

    def film_all(self):
        self.prepare()
        frames = {'desk': [], 'laptop': []}
        readers = [self.watch(name, frames[name]) for name in frames]
        try:
            self.say('Two computers. The one on the left does the work.')
            time.sleep(2.5)
            self.say('On it, choose Use on another device, and turn it on.')
            self.menu('desk', 'Talk to this computer from your others')
            self.until('desk', 'Let my other')
            self.choose('desk', 'Let my other', pause=1.5)
            self.until('desk', 'It finds desk by itself')
            self.say('It runs in the background, and says what to do on the other one.')
            self.announce()
            time.sleep(4)
            self.say('There, choose Connect to another computer. The first one is listed by name.')
            self.menu('laptop', 'Use Obey Voice on one of your others')
            self.until('laptop', 'choose to connect')
            self.choose('laptop', 'desk   ', pause=2.5)
            here, there = self.digits('laptop'), self.digits('desk')
            if here != there:
                raise SystemExit(f'laptop shows {here} and desk {there}')
            self.say('Both show the same six digits. A person at the first computer allows it.')
            self.choose('desk', 'Allow', pause=5)
            self.until('laptop', 'allows this device')
            self.say('The other one goes on by itself.')
            time.sleep(1.5)
            self.choose('laptop', 'New conversation', pause=1.5)
            self.say('Talk here. The model, the voices and the files are over there.')
            out = self.at['laptop'] / 'out'
            self.ask('laptop', 'sh', '-c', 'n=0; until grep -qs "script done" "$1"; do n=$((n+1)); [ $n -lt 600 ] || exit 1; sleep 0.2; done', 'sh', out / 'log.jsonl')
            self.say('Disconnect closes its window from here. The laptop stays allowed.')
            self.choose('desk', 'connected now', step='Up', pause=1.2)
            self.choose('desk', 'Disconnect', pause=3)
            self.until('laptop', 'desk disconnected this device')
            time.sleep(1.5)
            log = [json.loads(line) for line in (self.fetch() / 'log.jsonl').read_text().splitlines()]
            (self.root / 'laptop/out').rename(self.root / 'laptop/first')
            self.script('wait 1s\n')
            self.say('Nothing comes back by itself. The conversation waits ten minutes.')
            time.sleep(4)
            if 'New conversation' not in self.screen('laptop'):
                raise SystemExit('the laptop went back by itself:\n' + self.screen('laptop'))
            self.until('laptop', 'Go back to the one left open')
            self.choose('laptop', 'Go back to the one left open', step='Up', pause=1.5)
            self.until('laptop', 'Paris')
            self.say('Go back to it, and end it from inside. It is saved over there.')
            time.sleep(2.5)
            self.keys('laptop', '-l', '/quit')
            time.sleep(0.8)
            self.keys('laptop', 'Enter')
            self.until('laptop', 'Conversation saved on desk')
            self.say('Turn it off when you do not need it.')
            time.sleep(1.5)
            self.choose('desk', 'Let my other', step='Up', pause=1.2)
            self.until('desk', 'can no longer connect')
            time.sleep(2.5)
            return frames, log, time.time()
        finally:
            for name in frames:
                self.tmux(name, 'kill-server')
            for reader in readers:
                reader.join()

    def leave(self):
        for undo in (lambda: self.host('off'), lambda: self.host('login', 'off'), super().leave):
            try:
                undo()
            except subprocess.CalledProcessError as failed:
                print('cleaning up:', failed.stderr, file=sys.stderr)


def film(pair, frames, log, end, target):
    begin = pair.captions[0][0]
    zero = sound.clock(log[0])
    terminal = sound.Terminal(17)
    margin, gap, foot = 24, 32, 78
    each = sound.COLUMNS * terminal.width
    width = (2 * each + 2 * margin + gap) // 2 * 2
    height = (sound.ROWS * terminal.height + 2 * margin + 34 + foot) // 2 * 2
    out = pair.root / 'laptop/first'
    delay = max(0, int((zero - begin) * 1000))
    target.parent.mkdir(parents=True, exist_ok=True)
    encode = subprocess.Popen(['ffmpeg', '-v', 'error', '-y', '-f', 'rawvideo', '-pix_fmt', 'rgb24', '-s', f'{width}x{height}', '-r', str(sound.FPS), '-i', '-',
                               '-i', str(out / 'mic.wav'), '-i', str(out / 'speaker.wav'),
                               '-filter_complex', f'[1:a]aresample=48000[m];[2:a]aresample=48000[s];[m][s]amix=inputs=2:normalize=0,adelay={delay}:all=1,apad,pan=stereo|c0=c0|c1=c0[a]',
                               '-map', '0:v', '-map', '[a]', '-t', f'{end - begin:.2f}', '-c:v', 'libx264', '-crf', '20', '-pix_fmt', 'yuv420p', '-c:a', 'aac', '-b:a', '160k',
                               '-movflags', '+faststart', str(target)], stdin=subprocess.PIPE)

    def last(changes, at):
        """The last of what had happened by then."""
        now = changes[0]
        for change in changes:
            if change[0] > at:
                break
            now = change
        return now

    drawn, data = None, b''
    for n in range(int((end - begin) * sound.FPS)):
        at = begin + n / sound.FPS
        now = [last(frames[name], at) for name in ('desk', 'laptop')] + [last(pair.captions, at)]
        if [change[0] for change in now] != drawn:
            drawn = [change[0] for change in now]
            picture = Image.new('RGB', (width, height), sound.BACK)
            canvas = ImageDraw.Draw(picture)
            for i, name in enumerate(('desk', 'laptop')):
                left = margin + i * (each + gap)
                canvas.text((left, 14), name, font=terminal.fonts[1], fill=sound.TEXT)
                terminal.draw(canvas, left, margin + 34, now[i][1])
            canvas.line((margin + each + gap // 2, margin, margin + each + gap // 2, height - foot), fill=sound.DIM)
            canvas.text((margin, height - foot + 26), now[2][1], font=terminal.fonts[1], fill=sound.MIC)
            data = picture.tobytes()
        encode.stdin.write(data)
    encode.stdin.close()
    if encode.wait():
        raise SystemExit('ffmpeg failed')
    print(target)


def main():
    binary = Path(sys.argv[1] if len(sys.argv) > 1 else 'bin/obey-voice').resolve()
    target = Path(sys.argv[2] if len(sys.argv) > 2 else 'bin/setup-devices.mp4')
    # Short: a socket's path has to fit in about a hundred characters.
    with tempfile.TemporaryDirectory(prefix='ovs', dir='/tmp', ignore_cleanup_errors=True) as temporary:
        pair = Pair(Path(temporary), binary)
        try:
            frames, log, end = pair.film_all()
        finally:
            pair.leave()
        if keep := os.environ.get('DEMO_KEEP'):
            subprocess.run(['cp', '-R', str(pair.root / 'laptop/first'), keep], check=True)
        film(pair, frames, log, end, target)


if __name__ == '__main__':
    main()

#!/usr/bin/env python3
"""A conversation on one computer, spoken to and heard at another, as an MP4.

"desk" runs the real `obey-voice host` and "laptop" the real `obey-voice
connect`, in disposable homes. Speech recognition, the voices
and the Ollama model are real. The laptop's microphone hears WAV files and its
speaker is a WAV file (`connect --sound-script`), so no device is opened and
nothing is heard while it runs.

The picture is the laptop's terminal, drawn from what was on it and when. The
sound is what the laptop's microphone heard and what its speaker played, mixed
as they are: all three are timed by the same clock.

    uv run --with pillow demos/fixtures/connected-sound.py [BINARY] [OUT.mp4]

DEMO_MODELS is the folder with the voice models (default: the installed one,
which is only read) and DEMO_MODEL the Ollama model.
DEMO_KEEP is a folder to be made for the recordings and their log,
DEMO_FONTS the one with JetBrainsMono Nerd Font, and DEMO_FALLBACK_FONT a font
for the symbols that one lacks.

Both run on this computer unless there is another to be the laptop:
DEMO_LAPTOP is where `ssh` finds it, DEMO_LAPTOP_BINARY the obey-voice there
and DEMO_ADDRESS this computer's address on the network they share. It needs
tmux and python3. A folder is made in its /tmp and removed afterwards.
"""
import array
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unicodedata
import wave

from PIL import Image, ImageDraw, ImageFont

PORT = 17463
COLUMNS, ROWS = 112, 34
FPS = 20
FONTS = Path(os.environ.get('DEMO_FONTS', Path.home() / 'Library/Fonts'))
MODELS = Path(os.environ.get('DEMO_MODELS', Path.home() / '.cache/obey-voice/models'))
MODEL = os.environ.get('DEMO_MODEL', 'qwen3:8b')
FALLBACKS = [os.environ.get('DEMO_FALLBACK_FONT', ''), '/System/Library/Fonts/Menlo.ttc', '/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf',
             '/usr/share/fonts/TTF/DejaVuSans.ttf']
LAPTOP = os.environ.get('DEMO_LAPTOP', '')
ADDRESS = os.environ.get('DEMO_ADDRESS', '127.0.0.1')

# Runs where the window is, so that its pictures and its sound have one clock.
CAMERA = '''
import json, subprocess, sys, time
last = None
while True:
    at = time.time()
    screen = subprocess.run(sys.argv[2:], capture_output=True, text=True)
    if screen.returncode:
        break
    if screen.stdout != last:
        last = screen.stdout
        print(json.dumps([(at + time.time()) / 2, last]), flush=True)
    time.sleep(max(0, at + 1 / int(sys.argv[1]) - time.time()))
'''

SPOKEN = {
    'capital': 'What is the capital of France? Answer in one short sentence.',
    'story': 'Tell me a long story about a lighthouse keeper and the sea.',
    'stop': 'Stop, that is enough. How many days are there in a week?',
    'jarvis': 'Jarvis, what is your name?',
}
SCRIPT = '''wait 14s
mark begin
wait 1500ms
say capital.wav
wait speaking
wait quiet 2500ms
say story.wav
wait speaking
wait 3500ms
mark interrupt
say stop.wav
wait speaking
wait quiet 2500ms
say jarvis.wav
wait speaking
wait quiet 3s
mark end
'''

BACK, TEXT = (13, 13, 17), (248, 248, 242)
MIC, SPEAKER, DIM = (139, 233, 253), (80, 250, 123), (107, 114, 128)
BASIC = [(22, 22, 26), (255, 95, 87), (80, 250, 123), (254, 188, 46), (87, 166, 255), (189, 147, 249), (139, 233, 253), (248, 248, 242),
         (107, 114, 128), (255, 110, 103), (105, 255, 148), (255, 210, 63), (122, 184, 255), (208, 169, 255), (164, 240, 255), (255, 255, 255)]


def palette(n):
    if n < 16:
        return BASIC[n]
    if n >= 232:
        return (8 + 10 * (n - 232),) * 3
    n -= 16
    return tuple(0 if v == 0 else 55 + 40 * v for v in (n // 36, n // 6 % 6, n % 6))


class Terminal:
    """Draws what `tmux capture-pane -e` prints."""

    def __init__(self, size=19):
        self.fonts = [ImageFont.truetype(str(FONTS / f'JetBrainsMonoNerdFont-{style}.ttf'), size) for style in ('Regular', 'Bold')]
        fallback = next((f for f in FALLBACKS if f and Path(f).exists()), None)
        if not fallback:
            raise SystemExit('no font for symbols: set DEMO_FALLBACK_FONT')
        self.fallback = ImageFont.truetype(fallback, size)
        self.missing = bytes(self.fonts[0].getmask('\U0010fffe'))
        self.width = round(self.fonts[0].getlength('M'))
        self.height = round(size * 1.32)

    def letter(self, canvas, x, y, letter, cells, bold, ink):
        letter = {'\U0001f399': '\uf130'}.get(letter, letter)
        if 0x2800 <= ord(letter) < 0x2900:
            # Braille draws pictures here, so its dots are spread over the cell.
            for bit, (column, row) in enumerate(((0, 0), (0, 1), (0, 2), (1, 0), (1, 1), (1, 2), (0, 3), (1, 3))):
                if ord(letter) >> bit & 1:
                    cx, cy = x + self.width * (2 * column + 1) / 4, y + self.height * (2 * row + 1) / 8
                    canvas.ellipse((cx - 1.5, cy - 1.5, cx + 1.5, cy + 1.5), fill=ink)
        elif bytes(self.fonts[0].getmask(letter)) != self.missing:
            canvas.text((x, y + 1), letter, font=self.fonts[bold], fill=ink)
        else:
            canvas.text((x + cells * self.width / 2, y + 1 + self.fonts[0].getmetrics()[0]), letter, font=self.fallback, fill=ink, anchor='ms')

    def draw(self, canvas, left, top, screen):
        fore, back, bold, dim, swap = TEXT, None, False, False, False
        for row, line in enumerate(screen.split('\n')[:ROWS]):
            column = 0
            for part in re.split(r'(\x1b\[[\d;:]*m)', line):
                if part.startswith('\x1b['):
                    codes = [int(c or 0) for c in re.split('[;:]', part[2:-1])]
                    while codes:
                        code = codes.pop(0)
                        if code == 0:
                            fore, back, bold, dim, swap = TEXT, None, False, False, False
                        elif code in (1, 2, 7, 22, 27):
                            bold, dim = (code == 1 or bold) and code != 22, (code == 2 or dim) and code != 22
                            swap = code == 7 or (swap and code != 27)
                        elif code in (38, 48):
                            if codes.pop(0) == 5:
                                colour = palette(codes.pop(0))
                            else:
                                colour, codes = tuple(codes[:3]), codes[3:]
                            fore, back = (colour, back) if code == 38 else (fore, colour)
                        elif code == 39:
                            fore = TEXT
                        elif code == 49:
                            back = None
                        elif 30 <= code <= 37 or 90 <= code <= 97:
                            fore = palette(code - 30 if code < 90 else code - 82)
                        elif 40 <= code <= 47 or 100 <= code <= 107:
                            back = palette(code - 40 if code < 100 else code - 92)
                    continue
                for letter in re.sub(r'\x1b\][^\x07\x1b]*(\x07|\x1b\\)', '', part):
                    cells = 2 if unicodedata.east_asian_width(letter) in 'WF' else 1
                    ink, paper = (back or BACK, fore) if swap else (fore, back)
                    if dim:
                        ink = tuple((a + b) // 2 for a, b in zip(ink, BACK))
                    x, y = left + column * self.width, top + row * self.height
                    if paper:
                        canvas.rectangle((x, y, x + cells * self.width - 1, y + self.height - 1), fill=paper)
                    if letter != ' ':
                        self.letter(canvas, x, y, letter, cells, bold, ink)
                    column += cells


class Computers:
    def __init__(self, root, binary):
        self.root, self.frames = root, []
        self.at = {'desk': root / 'desk', 'laptop': root / 'laptop'}
        (root / 'models').mkdir()
        for model in MODELS.iterdir():
            # Named one by one, so that nothing is ever saved among them, and
            # without the voice that needs most of the memory.
            if 'drama' not in model.name:
                (root / 'models' / model.name).symlink_to(model)
        for name, folder in self.at.items():
            config, tools = folder / '.obey/agents/voice/obey-voice', folder / 'bin'
            config.mkdir(parents=True)
            tools.mkdir()
            models = f'models_dir: {root / "models"}\n' if name == 'desk' else ''
            (config / 'config.yaml').write_text(f'''{models}brain_provider: ollama
ollama_model: {MODEL}
active_persona: obey
tts_provider: kokoro
voice_frontend: nlms
barge_in_enabled: true
talk_hotkey_enabled: false
voice_workers_disabled: true
voice_work_enabled: false
skills_enabled: false
''')
            (tools / 'obey-voice').symlink_to(os.environ['DEMO_LAPTOP_BINARY'] if name == 'laptop' and LAPTOP else binary)
            for tool in ('pbcopy', 'pbpaste', 'wl-copy', 'xclip', 'osascript'):
                (tools / tool).write_text('#!/bin/sh\ncat > /dev/null\n')
                (tools / tool).chmod(0o755)

    def on(self, name, *command):
        """The command that runs this one on that computer."""
        if name == 'laptop' and LAPTOP:
            return ['ssh', '-o', 'BatchMode=yes', '-o', 'ControlMaster=auto', '-o', f'ControlPath={self.root / "ssh"}', '-o', 'ControlPersist=60',
                    LAPTOP, shlex.join(map(str, command))]
        return list(map(str, command))

    def ask(self, name, *command, text=None):
        return subprocess.run(self.on(name, *command), input=text, check=True, capture_output=True, text=True).stdout

    def move_laptop(self):
        """Puts the laptop's folder on the other computer."""
        made = Path(self.ask('laptop', 'mktemp', '-d', '/tmp/ovs.XXXXXX').strip())
        packed = subprocess.run(['tar', '-C', str(self.at['laptop']), '-cf', '-', '.'], check=True, capture_output=True, env={**os.environ, 'COPYFILE_DISABLE': '1'}).stdout
        self.at['laptop'] = made
        subprocess.run(self.on('laptop', 'tar', '-C', made, '-xf', '-'), input=packed, check=True)

    def fetch(self):
        """The recordings, brought here."""
        out = self.root / 'laptop/out'
        if LAPTOP:
            packed = subprocess.run(self.on('laptop', 'tar', '-C', self.at['laptop'], '-cf', '-', 'out'), check=True, capture_output=True).stdout
            subprocess.run(['tar', '-C', str(self.root / 'laptop'), '-xf', '-'], input=packed, check=True)
        return out

    def leave(self):
        if LAPTOP and self.at['laptop'] != self.root / 'laptop':
            self.ask('laptop', 'python3', '-c', 'import shutil, sys; shutil.rmtree(sys.argv[1])', self.at['laptop'])

    def command(self, name, *args):
        home = self.at[name]
        return ['env', '-i', f'HOME={home}', f'PATH={home / "bin"}:/usr/bin:/bin:/usr/sbin', f'XDG_RUNTIME_DIR={home}',
                'TERM=tmux-256color', 'COLORTERM=truecolor', 'CLICOLOR_FORCE=1', 'FORCE_COLOR=1', 'OBEY_VOICE_COLOR_PROFILE=truecolor',
                'LANG=en_US.UTF-8', 'obey-voice', *args]

    def tmux_command(self, name, *args):
        tmux = 'tmux' if name == 'laptop' and LAPTOP else shutil.which('tmux')
        return ['env', '-u', 'TMUX', tmux, '-u', '-f', '/dev/null', '-S', self.at[name] / 'tmux', *args]

    def tmux(self, name, *args):
        return self.ask(name, *self.tmux_command(name, *args))

    def open(self, name, *args):
        self.tmux(name, 'new-session', '-d', '-s', name, '-x', COLUMNS, '-y', ROWS, '-c', self.at[name], *args,
                  ';', 'set', '-g', 'status', 'off', ';', 'set', '-g', 'remain-on-exit', 'on', ';', 'set', '-sa', 'terminal-overrides', ',*:RGB')

    def until(self, name, pattern, wait=60):
        end = time.time() + wait
        while time.time() < end:
            screen = self.tmux(name, 'capture-pane', '-p', '-J', '-S', '-100', '-t', name)
            if found := re.search(pattern, screen):
                return found[1] if found.groups() else found[0]
            time.sleep(0.1)
        raise SystemExit(f'{name} never showed {pattern!r}:\n{screen}')

    def film(self, camera):
        for line in camera.stdout:
            self.frames.append(json.loads(line))

    def run(self):
        """Holds the conversation, and returns when the recordings began and its log."""
        for name, text in SPOKEN.items():
            self.ask('desk', *self.command('desk', 'render', '--stdin', '--tts-provider', 'kokoro', '--voice', 'am_michael',
                                           '--out', self.at['laptop'] / f'{name}.wav'), text=text)
        for persona, voice in (('obey', 'af_heart'), ('jarvis', 'bm_george')):
            self.ask('desk', *self.command('desk', 'persona', 'edit', persona, '--tts-provider', 'kokoro', '--voice', voice))
        (self.at['laptop'] / 'talk.script').write_text(SCRIPT)
        if LAPTOP:
            self.move_laptop()
        out = self.at['laptop'] / 'out'
        self.open('desk', *self.command('desk', 'host', '--name', 'desk', '--bind', ADDRESS, '--port', PORT, '--no-mdns'))
        code = self.until('desk', r'--code (\d{6}(?:-[A-Z2-7]{4}){4})')
        self.open('laptop', *self.command('laptop', 'connect', f'{ADDRESS}:{PORT}', '--code', code, '--name', 'laptop',
                                          '--sound-script', self.at['laptop'] / 'talk.script', '--sound-out', out))
        device = self.until('laptop', r'obey-voice host devices grant ([0-9a-f]{16})')
        self.ask('desk', *self.command('desk', 'host', 'devices', 'grant', device))
        camera = subprocess.Popen(self.on('laptop', 'python3', '-c', CAMERA, FPS, *self.tmux_command('laptop', 'capture-pane', '-e', '-p', '-t', 'laptop')),
                                  stdout=subprocess.PIPE, text=True)
        filming = threading.Thread(target=self.film, args=(camera,))
        filming.start()
        try:
            self.ask('laptop', 'sh', '-c', 'n=0; until grep -qs "script done" "$1"; do n=$((n+1)); [ $n -lt 900 ] || exit 1; sleep 0.2; done', 'sh', out / 'log.jsonl')
        except subprocess.CalledProcessError:
            raise SystemExit('the conversation never finished:\n' + self.tmux('laptop', 'capture-pane', '-p', '-t', 'laptop'))
        finally:
            # The window goes first, which closes the recordings.
            self.tmux('laptop', 'send-keys', '-t', 'laptop', 'C-\\')
            time.sleep(2)
            self.tmux('desk', 'send-keys', '-t', 'desk', 'C-c')
            time.sleep(2)
            self.tmux('laptop', 'kill-server')
            self.tmux('desk', 'kill-server')
            filming.join()
        return [json.loads(line) for line in (self.fetch() / 'log.jsonl').read_text().splitlines()]


def clock(line):
    """When the recordings began, by a line's two times."""
    stamp = re.sub(r'\.(\d+)', lambda m: '.' + (m[1] + '000000')[:6], line['at'].replace('Z', '+00:00'))
    from datetime import datetime
    return datetime.fromisoformat(stamp).timestamp() - line['ms'] / 1000


def loudness(path, per):
    """The peak of each 1/per second."""
    with wave.open(str(path)) as f:
        samples, step = array.array('h', f.readframes(f.getnframes())), f.getframerate() // per
    return [max(map(abs, samples[i:i + step])) / 32768 for i in range(0, len(samples) - step, step)]


def film(computers, log, out):
    marks = {line['what']: line['ms'] / 1000 for line in log}
    begin, end = marks['begin'], marks['end']
    zero = clock(log[0])
    terminal = Terminal()
    margin, strip = 24, 116
    width = (COLUMNS * terminal.width + 2 * margin) // 2 * 2
    height = (ROWS * terminal.height + 2 * margin + 34 + strip) // 2 * 2
    label = terminal.fonts[1]
    tracks = [('microphone', MIC, loudness(out / 'mic.wav', 40)), ('speaker', SPEAKER, loudness(out / 'speaker.wav', 40))]
    target = Path(sys.argv[2] if len(sys.argv) > 2 else 'bin/connected-sound.mp4')
    target.parent.mkdir(exist_ok=True)
    encode = subprocess.Popen(['ffmpeg', '-v', 'error', '-y', '-f', 'rawvideo', '-pix_fmt', 'rgb24', '-s', f'{width}x{height}', '-r', str(FPS), '-i', '-',
                               '-ss', str(begin), '-t', str(end - begin), '-i', str(out / 'mic.wav'),
                               '-ss', str(begin), '-t', str(end - begin), '-i', str(out / 'speaker.wav'),
                               '-filter_complex', '[1:a]aresample=48000,apad[m];[2:a]aresample=48000,apad[s];[m][s]amix=inputs=2:normalize=0,pan=stereo|c0=c0|c1=c0[a]',
                               '-map', '0:v', '-map', '[a]', '-shortest', '-c:v', 'libx264', '-crf', '20', '-pix_fmt', 'yuv420p', '-c:a', 'aac', '-b:a', '160k',
                               '-movflags', '+faststart', str(target)], stdin=subprocess.PIPE)
    shown, picture = -1, None
    for n in range(int((end - begin) * FPS)):
        at = begin + n / FPS
        while shown + 1 < len(computers.frames) and (picture is None or computers.frames[shown + 1][0] - zero <= at):
            shown, picture = shown + 1, None
            if shown + 1 < len(computers.frames) and computers.frames[shown + 1][0] - zero <= at:
                continue
            picture = Image.new('RGB', (width, height), BACK)
            canvas = ImageDraw.Draw(picture)
            canvas.text((margin, 14), 'laptop', font=label, fill=TEXT)
            canvas.text((margin + 7 * terminal.width, 14), '$ obey-voice connect desk', font=terminal.fonts[0], fill=DIM)
            terminal.draw(canvas, margin, margin + 34, computers.frames[shown][1])
        frame = picture.copy()
        canvas = ImageDraw.Draw(frame)
        for i, (name, colour, levels) in enumerate(tracks):
            middle = height - strip + 26 + i * 50
            canvas.text((margin, middle - 13), f"the laptop's {name}", font=terminal.fonts[0], fill=colour)
            left = margin + 26 * terminal.width
            bars = (width - margin - left) // 6
            now = int(at * 40)
            for bar in range(bars):
                k = now - bars + bar
                tall = max(1, int(22 * min(1, 1.6 * levels[k]))) if 0 <= k < len(levels) else 1
                canvas.rectangle((left + bar * 6, middle - tall, left + bar * 6 + 3, middle + tall), fill=colour)
        encode.stdin.write(frame.tobytes())
    encode.stdin.close()
    if encode.wait():
        raise SystemExit('ffmpeg failed')
    print(target)


def main():
    binary = Path(sys.argv[1] if len(sys.argv) > 1 else 'bin/obey-voice').resolve()
    # Short: a socket's path has to fit in about a hundred characters.
    with tempfile.TemporaryDirectory(prefix='ovs', dir='/tmp', ignore_cleanup_errors=True) as temporary:
        root = Path(temporary)
        computers = Computers(root, binary)
        try:
            log = computers.run()
        finally:
            computers.leave()
        for line in log:
            print(f"{line['ms'] / 1000:8.3f}  {line['what']}")
        if keep := os.environ.get('DEMO_KEEP'):
            subprocess.run(['cp', '-R', str(root / 'laptop/out'), keep], check=True)
            (Path(keep) / 'frames.json').write_text(json.dumps(computers.frames))
        film(computers, log, root / 'laptop/out')


if __name__ == '__main__':
    main()

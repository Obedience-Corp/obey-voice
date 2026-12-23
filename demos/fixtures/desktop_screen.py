#!/usr/bin/env python3
"""One computer's screen for desktop-devices.py: the real desktop app on a
display of its own that nobody sees, on Linux.

It uses nothing of the desktop session of the computer it runs on: the display,
the D-Bus session and every XDG folder are its own, and with them there is no
clipboard, microphone or speaker to reach. Widgets are found by the names that
the app gives a screen reader, never by where they happen to be.

    desktop_screen.py serve FOLDER NAME WIDTHxHEIGHT DISPLAY APP
    desktop_screen.py engine FOLDER NAME ARGS...
    desktop_screen.py network PORT ADDRESS:PORT FLAG

The app is drawn by the processor: DEMO_VULKAN is the driver that does it, of
the package vulkan-swrast or mesa-vulkan-drivers.

serve reads a JSON array for each command, [name, argument...], and answers
each with one JSON line. engine stands between the app and its engine, and
network between the two computers, for as long as the file FLAG is not there.
"""
import ctypes
import json
import os
from pathlib import Path
import signal
import socket
import subprocess
import sys
import threading
import time

EXAMPLE = '192.0.2.20'
# None of these may ever reach an engine: each could open a real microphone or
# speaker. What is on another computer has files for both.
DEVICES = {'start', 'meeting_start', 'persona_preview', 'preview', 'enroll'}
# The commands that the app's screens read with, and the one setting shown.
COMMANDS = {('config', 'schema'), ('config', 'get'), ('config', 'set'), ('persona', 'list'), ('persona', 'camps'), ('models', 'catalog')}


def lines(source, sink, change):
    for line in source:
        if line := change(line):
            sink.write(line)
            sink.flush()


class Wire:
    """An engine on another computer, through a port that leads there."""

    def __init__(self, link):
        self.link, self.reader = link, link.makefile('rb')

    def write(self, data):
        self.link.sendall(data)

    def flush(self):
        pass

    def readline(self):
        return self.reader.readline()

    def __iter__(self):
        return iter(self.reader)

    def __enter__(self):
        return self

    def __exit__(self, *_):
        self.link.close()


def elsewhere(setup, args):
    wire = Wire(socket.create_connection(('127.0.0.1', setup['relay'])))
    wire.write(json.dumps({'secret': setup['secret'], 'args': args}).encode() + b'\n')
    return wire


def engine(folder, name, args):
    """Runs the engine that FOLDER/NAME.json names, with the network's real
    address on its side and an example one on the screen's."""
    setup = json.loads((Path(folder) / f'{name}.json').read_text())
    # Nor is what the computer is really called ever shown.
    changes = [(setup['address'].encode(), EXAMPLE.encode()), (socket.gethostname().split('.')[0].encode(), b'laptop')]

    def example(data):
        for real, shown in changes:
            data = data.replace(real, shown)
        return data

    if args != ['--bridge']:
        if tuple(args[:2]) not in COMMANDS:
            print(f'not in this demo: {args[:2]}', file=sys.stderr)
            raise SystemExit(1)
        if 'relay' in setup:
            with elsewhere(setup, args) as wire:
                done = json.loads(wire.readline())
            code, out, err = done['code'], done['out'].encode(), done['err'].encode()
        else:
            done = subprocess.run([*setup['engine'], *args], capture_output=True, env={**os.environ, **setup['env']})
            code, out, err = done.returncode, done.stdout, done.stderr
        sys.stdout.buffer.write(example(out))
        sys.stderr.buffer.write(example(err))
        raise SystemExit(code)
    if 'relay' in setup:
        wire = elsewhere(setup, args)
        sink, source = wire, wire
    else:
        child = subprocess.Popen([*setup['engine'], '--bridge'], stdin=subprocess.PIPE, stdout=subprocess.PIPE, env={**os.environ, **setup['env']})
        sink, source = child.stdin, child.stdout
    writing = threading.Lock()

    def request(line):
        asked = json.loads(line)
        if asked.get('method') in DEVICES:
            with writing:
                sys.stdout.buffer.write(json.dumps({'id': asked['id'], 'result': None, 'error': 'not in this demo'}).encode() + b'\n')
                sys.stdout.buffer.flush()
            return b''
        return line.replace(EXAMPLE.encode(), setup['address'].encode())

    def answer(line):
        with writing:
            sys.stdout.buffer.write(example(line))
            sys.stdout.buffer.flush()

    back = threading.Thread(target=lambda: [answer(line) for line in source])
    back.start()
    lines(sys.stdin.buffer, sink, request)
    if 'relay' in setup:
        sink.link.shutdown(socket.SHUT_WR)
    else:
        sink.close()
        child.wait()
    back.join()


def network(port, to, flag):
    host, _, there = to.rpartition(':')
    pairs = set()

    def end(pair):
        for one in pair:
            try:
                one.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass

    def pump(a, b):
        try:
            while data := a.recv(1 << 16):
                b.sendall(data)
        except OSError:
            pass
        end((a, b))

    def join(pair):
        back = threading.Thread(target=pump, args=pair[::-1])
        back.start()
        pump(*pair)
        back.join()
        pairs.discard(pair)
        for one in pair:
            one.close()

    def cut():
        while True:
            if os.path.exists(flag):
                for pair in list(pairs):
                    end(pair)
            time.sleep(0.05)

    threading.Thread(target=cut, daemon=True).start()
    with socket.create_server(('127.0.0.1', int(port))) as server:
        while True:
            near, _ = server.accept()
            try:
                if os.path.exists(flag):
                    raise OSError('cut')
                far = socket.create_connection((host, int(there)), 5)
                far.settimeout(None)
            except OSError:
                near.close()
                continue
            pairs.add((near, far))
            threading.Thread(target=join, args=((near, far),), daemon=True).start()


def widgets():
    """All that the app tells a screen reader, from the top."""
    import gi
    gi.require_version('Atspi', '2.0')
    from gi.repository import Atspi, GLib
    found = []

    def ask(what, otherwise=None):
        try:
            return what()
        except GLib.Error:  # it has none, or went while it was read
            return otherwise

    def walk(node):
        name, states = ask(node.get_name) or '', ask(node.get_state_set)
        text = ask(node.get_text_iface)
        value = ask(lambda: Atspi.Text.get_text(text, 0, -1), '') if text else ''
        area = ask(lambda: node.get_extents(Atspi.CoordType.WINDOW))
        if states and area and (name or value):
            found.append({'name': name or value, 'value': value, 'role': ask(node.get_role_name, ''), 'x': area.x, 'y': area.y, 'w': area.width, 'h': area.height,
                          'on': states.contains(Atspi.StateType.ENABLED), 'checked': states.contains(Atspi.StateType.CHECKED)})
        for i in range(ask(node.get_child_count, 0)):
            if child := ask(lambda: node.get_child_at_index(i)):
                walk(child)

    desktop = Atspi.get_desktop(0)
    for i in range(desktop.get_child_count()):
        one = ask(lambda: desktop.get_child_at_index(i))
        if one and ask(one.get_name) != 'kwin':
            walk(one)
    print(json.dumps(found))


class Keyboard:
    """Keys and clicks for one X display, through its test extension."""

    def __init__(self, display):
        self.x, self.t = ctypes.CDLL('libX11.so.6'), ctypes.CDLL('libXtst.so.6')
        self.x.XOpenDisplay.restype = ctypes.c_void_p
        self.x.XStringToKeysym.restype = self.x.XKeycodeToKeysym.restype = ctypes.c_ulong
        self.x.XDefaultRootWindow.restype = ctypes.c_ulong
        # A window can go or not be shown yet, which is no reason to end.
        self.ignore = ctypes.CFUNCTYPE(ctypes.c_int, ctypes.c_void_p, ctypes.c_void_p)(lambda *_: 0)
        self.x.XSetErrorHandler(self.ignore)
        self.d = ctypes.c_void_p(self.x.XOpenDisplay(display.encode()))
        if not self.d.value:
            raise SystemExit(f'no display {display}')

    def focus(self):
        """There is no window manager to give the one window the keyboard."""
        root, parent, children, count = ctypes.c_ulong(), ctypes.c_ulong(), ctypes.POINTER(ctypes.c_ulong)(), ctypes.c_uint()
        self.x.XQueryTree(self.d, ctypes.c_ulong(self.x.XDefaultRootWindow(self.d)), *map(ctypes.byref, (root, parent, children, count)))
        for i in range(count.value):
            size = [ctypes.c_uint() for _ in range(4)]
            at = [ctypes.c_int(), ctypes.c_int()]
            self.x.XGetGeometry(self.d, ctypes.c_ulong(children[i]), ctypes.byref(root), *map(ctypes.byref, at), *map(ctypes.byref, size))
            if size[0].value > 300:
                self.x.XMoveWindow(self.d, ctypes.c_ulong(children[i]), 0, 0)
                self.x.XSetInputFocus(self.d, ctypes.c_ulong(children[i]), 1, 0)
        self.x.XSync(self.d, 0)

    def move(self, x, y):
        self.t.XTestFakeMotionEvent(self.d, -1, int(x), int(y), 0)
        self.x.XFlush(self.d)

    def button(self, n, down):
        self.t.XTestFakeButtonEvent(self.d, n, int(down), 0)
        self.x.XFlush(self.d)

    def key(self, name, shift=False, control=False):
        names = {'\n': 'Return', ' ': 'space', '-': 'minus', '.': 'period', ',': 'comma', ':': 'colon', '?': 'question', "'": 'apostrophe', '/': 'slash', '!': 'exclam'}
        sym = self.x.XStringToKeysym(names.get(name, name).encode())
        code = self.x.XKeysymToKeycode(self.d, ctypes.c_ulong(sym))
        if not code:
            raise ValueError(f'no key for {name!r}')
        shift = shift or self.x.XKeycodeToKeysym(self.d, code, 0) != sym
        held = [self.x.XKeysymToKeycode(self.d, ctypes.c_ulong(self.x.XStringToKeysym(k))) for k, on in ((b'Shift_L', shift), (b'Control_L', control)) if on]
        for one in held:
            self.t.XTestFakeKeyEvent(self.d, one, 1, 0)
        self.t.XTestFakeKeyEvent(self.d, code, 1, 0)
        self.t.XTestFakeKeyEvent(self.d, code, 0, 0)
        for one in held:
            self.t.XTestFakeKeyEvent(self.d, one, 0, 0)
        self.x.XFlush(self.d)


class Screen:
    def __init__(self, folder, size, app, display):
        self.folder, self.size, self.display = folder, size, display
        self.width, self.height = map(int, size.split('x'))
        self.x = subprocess.Popen(['Xwayland', display, '-geometry', size, '-shm', '-nolisten', 'tcp'], stderr=open(folder / 'x.log', 'w'))
        for _ in range(100):
            if Path(f'/tmp/.X11-unix/X{display[1:]}').exists():
                break
            time.sleep(0.1)
        time.sleep(0.5)
        subprocess.run(['gdbus', 'call', '--session', '--dest', 'org.a11y.Bus', '--object-path', '/org/a11y/bus', '--method',
                        'org.freedesktop.DBus.Properties.Set', 'org.a11y.Status', 'IsEnabled', '<true>'], check=True, stdout=subprocess.DEVNULL)
        self.app_path, self.app, self.camera = app, None, None
        self.keyboard = Keyboard(display)
        self.at = (self.width / 2, self.height / 2)

    def do_open(self, *args):
        env = {k: v for k, v in os.environ.items() if k != 'WAYLAND_DISPLAY'}
        env |= {'DISPLAY': self.display, 'WINIT_X11_SCALE_FACTOR': '1', 'WGPU_BACKEND': 'vulkan'}
        self.app = subprocess.Popen([self.app_path, *args], env=env, stdout=open(self.folder / 'app.log', 'a'), stderr=subprocess.STDOUT)
        for _ in range(200):
            time.sleep(0.1)
            if self.app.poll() is not None:
                raise ValueError('the app ended: ' + (self.folder / 'app.log').read_text()[-1500:])
            self.keyboard.focus()
            if len(self.widgets()) > 5:
                return True
        raise ValueError('the app never showed anything')

    def do_close(self):
        if self.app and self.app.poll() is None:
            self.app.send_signal(signal.SIGTERM)
            self.app.wait(20)
        return True

    def widgets(self):
        # A process of its own each time: the library remembers what was there.
        return json.loads(subprocess.run([sys.executable, __file__, 'widgets'], check=True, capture_output=True).stdout)

    def do_widgets(self):
        return self.widgets()

    def seen(self, name, role=None):
        return [w for w in self.widgets() if (w['name'] == name if role else name in w['name']) and (not role or role in w['role'])]

    def do_seen(self, name, role=None):
        return self.seen(name, role)

    def do_until(self, name, wait=30, gone=False):
        end = time.time() + wait
        while time.time() < end:
            if bool(self.seen(name)) != gone:
                return True
            time.sleep(0.1)
        raise ValueError(f'{"still" if gone else "never"} shown: {name!r}. There is: ' + ' | '.join(w['name'] for w in self.widgets()))

    def glide(self, x, y, seconds=0.35):
        steps, (fromx, fromy) = max(1, int(seconds * 60)), self.at
        for t in (i / steps for i in range(1, steps + 1)):
            t = t * t * (3 - 2 * t)
            self.keyboard.move(fromx + (x - fromx) * t, fromy + (y - fromy) * t)
            time.sleep(1 / 60)
        self.at = (x, y)

    def place(self, name, role, nth, wait=20):
        """Where a widget is, once it is there, enabled and has stopped moving."""
        end, before = time.time() + wait, None
        while time.time() < end:
            shown = self.widgets()
            all_of_them = [w for w in shown if (w['name'] == name if 'entry' not in role else name in w['name']) and role in w['role'] and w['on'] and w['w'] > 0]
            # What scrolls ends above these.
            floor = {'page tab': 'Settings'}.get(all_of_them[nth]['role'], 'Diagnostics') if len(all_of_them) > nth else ''
            floor = min([w['y'] for w in shown if w['name'] == floor and w['name'] != name and w['role'] != 'label'], default=self.height)
            if len(all_of_them) > nth:
                w = all_of_them[nth]
                spot = (w['x'], w['y'])
                if spot == before and 0 <= w['y'] and w['y'] + w['h'] <= floor:
                    return w
                before = spot
                if not 0 <= w['y'] <= floor - w['h']:
                    self.glide(110 if 'tab' in w['role'] else self.width * 0.6, self.height * 0.45, 0.2)
                    self.do_scroll(2 if w['y'] > 0 else -2)
            time.sleep(0.15)
        raise ValueError(f'cannot use {role} {name!r} ({nth}). There is: ' + ' | '.join(f"{w['role']}:{w['name']}" for w in self.widgets()))

    def do_click(self, name, role='button', nth=0, hold=0.08):
        w = self.place(name, role, nth)
        self.keyboard.focus()
        self.glide(w['x'] + min(w['w'] / 2, 60), w['y'] + w['h'] / 2)
        time.sleep(0.1)
        self.keyboard.button(1, True)
        time.sleep(hold)
        self.keyboard.button(1, False)
        time.sleep(0.15)
        return w

    def do_point(self, x, y):
        self.glide(x, y)
        return True

    def do_press(self, x, y):
        self.glide(x, y)
        self.keyboard.button(1, True)
        time.sleep(0.08)
        self.keyboard.button(1, False)
        return True

    def do_type(self, text, pace=0.04):
        self.keyboard.focus()
        for letter in text:
            self.keyboard.key(letter)
            time.sleep(pace)
        return True

    def do_key(self, name, shift=False, control=False):
        self.keyboard.focus()
        self.keyboard.key(name, shift, control)
        time.sleep(0.1)
        return True

    def do_scroll(self, notches):
        for _ in range(abs(notches)):
            self.keyboard.button(5 if notches > 0 else 4, True)
            self.keyboard.button(5 if notches > 0 else 4, False)
            time.sleep(0.04)
        time.sleep(0.3)
        return True

    def grab(self):
        return ['ffmpeg', '-v', 'error', '-y', '-f', 'x11grab', '-draw_mouse', '1', '-video_size', self.size]

    def do_shot(self, path):
        subprocess.run([*self.grab(), '-i', self.display, '-frames:v', '1', '-update', '1', path], check=True)
        return True

    def do_record(self, path):
        self.camera = subprocess.Popen([*self.grab(), '-framerate', '30', '-use_wallclock_as_timestamps', '1', '-i', self.display, '-c:v', 'libx264', '-preset', 'veryfast',
                                        '-crf', '16', '-pix_fmt', 'yuv420p', '-copyts', '-fps_mode', 'passthrough', path], stdin=subprocess.PIPE)
        return time.time()

    def do_stop_recording(self):
        self.camera.stdin.write(b'q')
        self.camera.stdin.flush()
        self.camera.wait(30)
        return True

    def do_time(self):
        return time.time()

    def close(self):
        if self.camera and self.camera.poll() is None:
            self.do_stop_recording()
        self.do_close()
        self.x.terminate()


def inner(folder, size, app, display, control):
    screen = Screen(Path(folder), size, app, display)
    link = socket.socket(socket.AF_UNIX)
    link.connect(control)
    with link.makefile('rw') as orders:
        for line in orders:
            name, *args = json.loads(line)
            try:
                answer = {'ok': getattr(screen, 'do_' + name)(*args)}
            except Exception as why:
                answer = {'error': f'{type(why).__name__}: {why}'}
            orders.write(json.dumps(answer) + '\n')
            orders.flush()
    screen.close()


def serve(folder, name, size, display, app):
    folder = Path(folder)
    own = folder / name
    for part in ('home', 'x', 'config', 'cache', 'data', 'state'):
        (own / part).mkdir(parents=True, mode=0o700, exist_ok=True)
    launcher = own / 'engine'
    launcher.write_text(f'#!/bin/sh\nexec {sys.executable} {Path(__file__).resolve()} engine {folder} {name} "$@"\n')
    launcher.chmod(0o755)
    env = {'PATH': '/usr/bin:/bin', 'HOME': str(own / 'home'), 'LANG': 'en_US.UTF-8', 'TZ': 'UTC', 'XDG_RUNTIME_DIR': str(own / 'x'),
           'XDG_CONFIG_HOME': str(own / 'config'), 'XDG_CACHE_HOME': str(own / 'cache'), 'XDG_DATA_HOME': str(own / 'data'), 'XDG_STATE_HOME': str(own / 'state'),
           'VK_DRIVER_FILES': os.environ.get('DEMO_VULKAN', '/usr/share/vulkan/icd.d/lvp_icd.json'), 'KWIN_COMPOSE': 'Q', 'OBEY_VOICE_ENGINE': str(launcher), 'OBEY_VOICE_LOG_DIR': str(own / 'logs'), 'OBEY_VOICE_EVENT_FIXTURE': str(own / 'state')}
    script = own / 'inside'
    script.write_text(f'#!/bin/sh\nexec {sys.executable} {Path(__file__).resolve()} inside {own} {size} {app} {display} {own / "x/control"}\n')
    script.chmod(0o755)
    listener = socket.socket(socket.AF_UNIX)
    listener.bind(str(own / 'x/control'))
    listener.listen(1)
    listener.settimeout(30)
    width, height = size.split('x')
    session = subprocess.Popen(['dbus-run-session', '--', 'kwin_wayland', '--virtual', '--width', width, '--height', height, '--no-lockscreen', '--socket', 'only',
                                '--exit-with-session', str(script)], env=env, stdin=subprocess.DEVNULL, stdout=open(own / 'session.log', 'w'), stderr=subprocess.STDOUT)
    # Programs that D-Bus starts are left to this one when their parent ends.
    ctypes.CDLL(None).prctl(36, 1, 0, 0, 0)
    try:
        link, _ = listener.accept()
        link.settimeout(None)
        with link, link.makefile('rw') as orders:
            print(json.dumps({'ok': 'ready'}), flush=True)
            for line in sys.stdin:
                orders.write(line)
                orders.flush()
                print(orders.readline().strip(), flush=True)
            link.shutdown(socket.SHUT_WR)
            orders.read()
        session.wait(20)
    finally:
        if session.poll() is None:
            session.terminate()
            session.wait(10)
        for left in Path(f'/proc/self/task/{os.getpid()}/children').read_text().split():
            os.kill(int(left), signal.SIGTERM)


if __name__ == '__main__':
    what, *rest = sys.argv[1:]
    if what == 'engine':
        engine(rest[0], rest[1], rest[2:])
    elif what == 'network':
        network(*rest)
    elif what == 'widgets':
        widgets()
    elif what == 'inside':
        inner(*rest)
    else:
        serve(*rest)

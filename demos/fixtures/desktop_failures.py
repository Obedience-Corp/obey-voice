"""What goes wrong between two computers, one after the other, for
desktop-devices.py. It prints what each app showed, and stops at one that did
not show it."""
import os
import socket
import subprocess
import time


def failures(play, address, port, host, device):
    a, b, studio = play.a, play.b, play.studio
    if 'DEMO_DARK' in os.environ:
        for screen in (a, b):
            screen.click('Dark', 'toggle')
    b.click('Connect to another computer')

    print('- the port is in use')
    with socket.create_server((address, port)):
        a.click('Use on another device', 'tab')
        a.click('Let my other devices connect', 'check')
        play.expect(a, f'Another program on this computer is using port {port}.')
        play.expect(a, 'instead')
        play.shots('port-in-use')
    play.turn_on()

    print('- it is running already')
    second = subprocess.run([studio.engine, 'host', '--no-mdns', '--port', str(port + 1)], env=studio.env, capture_output=True, text=True, timeout=30)
    print('ok ' if second.returncode else 'FAILED', 'a second host says:', ' '.join((second.stdout + second.stderr).split())[:200])

    print('- not allowed, given up, and the screen left')
    b.click('Call this device', 'entry')
    b.key('a', False, True)
    b.type(device)
    play.ask()
    play.shots('digits')
    a.click("Don't allow")
    play.expect(b, 'did not allow')
    play.shots('declined')
    first = play.ask()
    b.click('Stop asking')
    a.until('wants to use this computer', 20, True)
    print('ok  Studio stopped asking')
    second = play.ask()
    print('ok ' if first != second else 'FAILED', 'other digits the next time')
    a.click('Home', 'tab')
    b.until('Stop asking', 30, True)
    play.shots('screen-left')
    b.click('Connect')
    play.expect(b, 'Use on another device')
    play.shots('screen-closed')
    a.click('Use on another device', 'tab')

    print('- a wrong code')
    at, code = play.shown_code()
    play.enter(at, ('1' if code[0] == '0' else '0') + code[1:], device)
    play.expect(b, 'That code is wrong')
    play.shots('wrong-code')

    print('- not allowed yet')
    play.enter(at, code)
    play.expect(b, 'to allow this device')
    a.until('Waiting for you to allow it', 30)
    play.shots('not-allowed-yet')

    print('- the network is lost')
    play.allow()
    play.shots('allowed')
    b.click('+ New conversation')
    play.expect(b, 'On ' + host, 90)
    time.sleep(2)
    play.shots('conversation')
    play.laptop.cut(True)
    play.expect(b, 'Reconnecting')
    play.expect(b, f'No connection to {host} for 3 s')
    play.shots('network-lost')
    play.laptop.cut(False)
    play.expect(b, 'On ' + host, 60)

    print('- the app is closed: the conversation waits, and the microphone is let go')
    b.close()
    log = play.laptop.ask(f'cat {play.laptop.at}/out/log.jsonl')
    print('ok ' if 'mic closed' in log else 'FAILED', log.splitlines()[-1])
    b.open()
    b.click('Other computers', 'tab')
    b.click('Go back to it')
    play.expect(b, 'On ' + host, 60)

    print('- it is disconnected: nothing comes back by itself')
    a.click('Disconnect')
    play.expect(b, 'disconnected this device')
    time.sleep(20)
    print('ok ' if b.seen('Go back to it') and not a.seen('Connected now') else 'FAILED', 'nothing came back in 20 s')
    play.shots('disconnected')
    b.click('Go back to it')
    play.expect(b, 'On ' + host, 60)

    print('- it is removed while it is connected')
    a.click('Remove')
    a.click('Remove device')
    play.expect(b, 'no longer allows this device')
    play.shots('removed')
    b.click('Forget')
    b.click('Forget computer')
    play.enter(*play.shown_code())
    play.allow()

    print('- it is turned off while a conversation is open')
    b.click('+ New conversation')
    b.until('On ' + host, 60)
    a.click('Let my other devices connect', 'check')
    play.expect(a, 'One conversation is open. Turning this off saves and ends it.')
    a.click('Turn off')
    play.expect(b, 'stopped letting devices connect')
    play.expect(b, 'did not answer', 60)
    play.shots('turned-off')

    print('- an expired code')
    a.click('Let my other devices connect', 'check')
    a.until('It runs in the background', 60)
    play.expect(b, 'Ready', 60)
    if 'DEMO_EXPIRY' in os.environ:
        at, code = play.shown_code()
        play.expect(a, 'This code has expired.', 660)
        b.click('Forget')
        b.click('Forget computer')
        play.enter(at, code)
        play.expect(b, 'used or expired')
        play.shots('expired')

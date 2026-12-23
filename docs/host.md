# Obey Voice on another computer

[Back to docs](README.md)

`obey-voice host` lets your other devices use Obey Voice on this computer as if
they were in front of it. `obey-voice connect` is the window: the terminal app
as it runs on that computer, with its conversations, personas, settings,
workers, files and models. Every device has conversations of its own.

You talk to it and hear it at the device you are at, with that device's
microphone and speaker. `--text` is typing only, and opens no microphone. See
[Sound from another computer](connected-sound.md).

![A laptop and a tablet, each with a conversation on the same computer](../demos/host-window.gif)

## Set it up

In the app, on the computer that does the work (macOS or Linux):

1. Choose **Use on another device**, and turn on **Let my other devices
   connect**. It goes on after you close the app, while the computer is awake. **Start when I log in** is
   beside it.
2. The screen shows an address and a code. **Copy address and code** copies
   both as one line.

On the other computer, which needs Obey Voice but no models:

3. Choose **Connect to another computer** and enter the two, or paste the line
   as the address.

Back on the first computer:

4. The device appears by itself. Choose **Allow**.

> A device that is allowed can do anything you can do at that computer,
> including running commands and reading files. Allow only your own devices.

The other computer's screen goes on by itself. It lists each computer you can
use, with a new conversation, the one you left open, and the saved ones.
Leaving a conversation returns to the menu.

## From a terminal

The same, on the computer that does the work:

```bash
obey-voice host on            # Let devices connect, with no window open
obey-voice host login on      # Start when you log in
obey-voice host code          # The command that pairs one device, once
obey-voice host status        # Is it on, where, and who is connected
obey-voice host off           # Stop. Every conversation is saved
```

`obey-voice host` alone does it in that terminal, until Ctrl+C. Run the command
it shows on the device:

```bash
obey-voice connect 192.0.2.20 --code 482913-ABCD-EFGH-JKLM-NPQR
```

Then allow the device, back on the first computer. `obey-voice host devices`
lists the IDs:

```bash
obey-voice host devices grant 5f0c0d3e8a9b1c2d
```

From then on the computer's name is enough:

```bash
obey-voice connect desk                      # A new conversation
obey-voice connect desk --continue           # The newest saved conversation
obey-voice connect desk --resume ID          # That saved conversation
obey-voice connect desk --work-dir ~/project # A folder on desk to work in
obey-voice connect desk --persona nova       # Start with this persona
obey-voice connect desk --text               # Type only
```

`obey-voice computers` lists the computers a device is paired with. All of
these print JSON for a program with `--json`.

## In the desktop app

The [desktop app](../apps/desktop/README.md) does all of this without a command.
**Use on another device** turns it on, shows the address and code, and lists
every device to allow or remove. It goes on after the app closes. **Other
computers** pairs with a computer and opens its conversations in the app's own
Conversation screen. There, **Leave** is closing the window and **End and save**
is quitting, in the table below. Both apps and the commands share one list of
devices and one of computers.

## In the background

What **Let my other devices connect** starts is a service of your user: a
LaunchAgent on macOS, and a systemd user service on Linux. On Linux without
systemd it is a plain process, and cannot start at login.

- **The computer has to be awake.** One that is asleep answers no device, and a
  laptop with its lid shut usually sleeps. While a device is connected to a
  conversation, the host keeps the computer from sleeping for want of use, with
  `caffeinate` on macOS and `systemd-inhibit` on Linux where there is one. It
  does not while it only waits for devices, and it cannot stop a shut lid or a
  flat battery. If devices should always reach it, change the computer's own
  sleep settings.
- **API keys set only in a shell** are not there. Conversations from your
  devices have your `PATH`, but no other variable that `.zshrc` or `export`
  sets, so a model that needs `CURSOR_API_KEY`, for example, fails in them and
  works in your terminal. Sign in to that provider's own program, or save the
  key in Obey Voice's settings. The screen and `host status` name the keys this
  affects. `obey-voice host` in a terminal does have them.
- **A models folder on another drive** may need your permission on macOS, also
  when the folder is a link. The host reads a little of it when you turn it on,
  so that macOS asks while you are there: choose **Allow**. If the host cannot
  read it, the screen and `host status` say so. Allow it later in **System
  Settings**, **Privacy & Security**, **Files and Folders**.
- **After an update** the host restarts into the new version by itself, once no
  conversation is open and no code is waiting to be used.
- **One host at a time** for each user. A second says that there is one.
- **A port in use** is said at once, with another that is free.
- What it prints is in `host/host.log` under the
  [config directory](configuration.md) on macOS, and in `journalctl --user` on
  Linux. Pairing codes are never printed there.

## Leaving and coming back

| What happens | The conversation |
|---|---|
| You quit, as in the terminal app | Ends, and is saved on the computer |
| The network drops | Goes on. The window says **Reconnecting** and returns to it by itself |
| You close the window, or press `Ctrl+\` | Waits ten minutes. `connect` returns to it, `--new` starts another |
| Nobody returns for ten minutes | Ends and is saved, once no job is running |
| `host` is stopped or turned off | Ends and is saved, and the window says so |

A saved conversation can be open on one device at a time. Opening it on another
is refused, and names the device that has it. This covers the conversations of
`host`. It does not know about one you have open in the terminal app at that
computer itself.

What you copy goes to the clipboard of the device you are at, and pictures you
paste or drop come from it.

## Devices

```bash
obey-voice host devices             # Paired devices, and which are allowed
obey-voice host devices grant ID    # Allow a device
obey-voice host devices revoke ID   # Stop allowing it
obey-voice host devices remove ID   # Forget it: it has to pair again
```

The app has all of this in the same screen, with what each device is doing
now. Taking access away closes that device's
windows at once, and saves and ends its conversations.

## Networks

`host` listens on this computer's private address, port 7263, and on
`127.0.0.1`. Choose others with `--bind` and `--port`. For
[Tailscale](https://tailscale.com), use `--bind` with this computer's Tailscale
address. An address that is not private is refused without `--allow-public`.

If this computer has a firewall, it has to let port 7263 in.

On the local network the host announces itself, so that a device finds it again
when its address changes. `--no-mdns` turns that off.

## Security

- All traffic is encrypted. The letters in the pairing code are the start of the
  fingerprint of the host's certificate. The device checks them before it sends
  the code, and remembers the certificate itself: it sends nothing to a computer
  that does not hold that certificate.
- The code works once, for ten minutes, and guesses are limited.
- Being paired allows nothing. Access is checked on every request and for as
  long as a window is open.
- A device can only reach its own conversations. It can open any saved
  conversation, as anyone at that computer can.
- `host` has its own certificate and devices, in `host/` under the
  [config directory](configuration.md). They are not those of `obey-voice serve`.
  Each conversation's log is in `host/logs/`.
- A device keeps what it needs to connect in `connect/` under its config
  directory, readable only by its user.

## For developers

| Request | Answer |
|---|---|
| `POST /v1/pair` `{code, device_name}` | `{token, id, name, host}` |
| `POST /v1/conversations` `{resume?, continue?, work_dir?, persona?, text?}` | `{id}` |
| `GET /v1/conversations` | `{conversations: [{id, device, started, links, yours}]}` |
| `GET /v1/saved` | `{saved: [{id, title, persona?, turns, updated, open_on?, yours?}]}`, the newest 200 |
| `GET /v1/conversations/{id}/link` | A WebSocket |

All but the first need the device's token and its grant. A refusal is
`{code, error, command?}`.

A link is a plain pipe to the conversation's agent socket (`internal/agentlink`):
each text message is one line of JSON, and the host does not read it. There can
be several links to one conversation. Both ends have to be the same agentlink
protocol version.

`internal/hostctl` is the host as its owner sees it, and `internal/connect` the
other computers as this one sees them. The command, the terminal app and the
desktop app are thin over both. The host answers this user's own programs on
the same computer at a Unix socket, which is how they get its state and a new
code.

Each conversation is a process of its own, so one that crashes takes no other
with it.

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

On the computer that does the work (macOS or Linux):

```bash
obey-voice host
```

It prints the command that pairs a device. Run it on the device, which needs
Obey Voice but no models:

```bash
obey-voice connect 192.0.2.20 --code 482913-ABCD-EFGH-JKLM-NPQR
```

Then allow the device, back on the first computer. `host` prints this command
with the device's ID:

```bash
obey-voice host devices grant 5f0c0d3e8a9b1c2d
```

> A device that is allowed can do anything you can do at that computer,
> including running commands and reading files. Allow only your own devices.

From then on the computer's name is enough:

```bash
obey-voice connect desk                      # A new conversation
obey-voice connect desk --continue           # The newest saved conversation
obey-voice connect desk --resume ID          # That saved conversation
obey-voice connect desk --work-dir ~/project # A folder on desk to work in
obey-voice connect desk --persona nova       # Start with this persona
obey-voice connect desk --text               # Type only
```

## In the desktop app

The [desktop app](../apps/desktop/README.md) does all of this without a command.
**Use on another device** turns it on, shows the address and code, and lists
every device to allow or remove. It goes on after the app closes. **Other
computers** pairs with a computer and opens its conversations in the app's own
Conversation screen. There, **Leave** is closing the window and **End and save**
is quitting, in the table below. Both apps and the commands share one list of
devices and one of computers.

A host that runs in the background does not see API keys that are set only in a
terminal. Save the key in Settings on that computer, or sign in to the provider's
own program there.

## Leaving and coming back

| What happens | The conversation |
|---|---|
| You quit, as in the terminal app | Ends, and is saved on the computer |
| The network drops | Goes on. The window says **Reconnecting** and returns to it by itself |
| You close the window, or press `Ctrl+\` | Waits ten minutes. `connect` returns to it, `--new` starts another |
| Nobody returns for ten minutes | Ends and is saved, once no job is running |
| `host` is stopped | Ends and is saved, and the window says so |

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

These work while `host` is running. Taking access away closes that device's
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
| `GET /v1/conversations/{id}/link` | A WebSocket |

All but the first need the device's token and its grant. A refusal is
`{code, error, command?}`.

A link is a plain pipe to the conversation's agent socket (`internal/agentlink`):
each text message is one line of JSON, and the host does not read it. There can
be several links to one conversation. Both ends have to be the same agentlink
protocol version.

Each conversation is a process of its own, so one that crashes takes no other
with it.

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

1. Choose **Use on another device**, turn on **Let my other devices connect**,
   and keep that screen open.

On the other computer, on the same network, which needs Obey Voice but no
models:

2. Choose **Connect to another computer**. The first one is listed by its name.
   Choose it.

Both screens now show the same six digits:

3. On the first computer, check that they are the same, and choose **Allow**.
   If they are not, choose **Don't allow**: something is between the two.

> A device that is allowed can do anything you can do at that computer,
> including running commands and reading files. Allow only your own devices.

The other computer's screen goes on by itself. It lists each computer you can
use, with a new conversation, the one you left open, and the saved ones.
Leaving a conversation returns to the menu.

**A computer that is not listed** is asleep, off, on another network, or has
not turned on **Let my other devices connect**. Some networks also keep devices
from finding each other. macOS asks once, at each computer, whether a program may
use the local network: choose **Allow** (later: **System Settings**, **Privacy &
Security**, **Local Network**). Until then the host's screen says that devices
cannot find it, and it is found within half a minute of being allowed. An address
and code work meanwhile.
There is always the other way: **Use a code to scan or type instead** on the first
computer shows a QR code, for an Obey Voice app with a camera, and under it the
same address and code to type, with **Copy address and code** for one line to
paste. The QR code is drawn as a picture in a terminal that shows pictures, and
with block characters in any other.
**Not listed? Use an address and code** on the other takes them. A device added
with a code then has to be allowed.

## From a terminal

The same, on the computer that does the work:

```bash
obey-voice host on            # Let devices connect, with no window open
obey-voice host login on      # Start when you log in
obey-voice host code          # The command that pairs one device, once
obey-voice host status        # Is it on, where, and who is connected
obey-voice host disconnect ID # Close a device's windows. It stays allowed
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
**Use on another device** turns it on, shows a device that asks with its six
digits, and lists every device to disconnect, stop allowing or remove. **Other
computers** finds a computer, asks it, and opens its conversations in the app's own
Conversation screen. There, **Leave** is closing the window and **End and save**
is quitting, in the table below. Both apps and the commands share one list of
devices and one of computers.

## In the background

What **Let my other devices connect** starts is a service of your user: a
LaunchAgent on macOS, and a systemd user service on Linux. On Linux without
systemd it is a plain process, and cannot start at login. Closing the app does
not stop it. The start menu and the desktop app's Home say how it is beside **Use
on another device**: **Off**, **On**, or **On** with the device that is
connected.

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
  read it, the screen and `host status` say so, and so does a device that tries
  to open a conversation. Allow it later in **System Settings**, **Privacy &
  Security**, **Files and Folders**.
- **After an update** the host restarts into the new version by itself, once no
  conversation is open and no code is waiting to be used.
- **One host at a time** for each user. A second says that there is one. A
  [product](configuration.md#tools-a-product-ships) built on Obey Voice has one
  of its own beside it, with its own port, devices and conversations. Devices
  see it by the product's name.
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
| Someone chooses **Disconnect** at the computer | Waits ten minutes, as above. The window closes, and does not return by itself |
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
obey-voice host devices remove ID   # Forget it: it has to be added again
obey-voice host disconnect DEVICE   # Close its windows now, by ID or name
```

**Disconnect** is for now, and takes nothing away. The device's windows close,
and none comes back by itself. What it had open waits ten minutes, and it can
connect again whenever the person at it chooses to. A device with an older
version cannot say that a person chose, so it has to wait 15 seconds.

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
when its address changes, and a new one can choose it by name. `--no-mdns`
turns that off: adding a device then takes an address and a code.

## Security

- The six digits come from the certificate each computer sees, a random number
  from each, and the device's name. The host commits to its number before it
  learns the device's. Something between the two has to show a certificate of its
  own, so the digits differ, but for a chance of one in a million for each
  request, and a person sees every request.
- The host takes such requests only while **Use on another device** is open on
  its screen, one at a time and six in a minute. A request ends after two
  minutes, or when the device stops asking. Nothing is stored or handed out
  before **Allow**.
- The names and addresses that computers announce on the network prove nothing.
  Only the digits do.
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
| `GET /v1/ask` | A WebSocket: a request to be added |
| `POST /v1/conversations` `{resume?, continue?, work_dir?, persona?, text?}` | `{id}` |
| `GET /v1/conversations` | `{conversations: [{id, device, started, links, yours}]}` |
| `GET /v1/saved` | `{saved: [{id, title, persona?, turns, updated, open_on?, yours?}]}`, the newest 200 |
| `GET /v1/conversations/{id}/link` | A WebSocket |
| `POST /v1/conversations/{id}/return` | `{}`. A person went back after **Disconnect** |
| `PUT /v1/recordings/{id}` `{title?, started_at, source?, marks?, bytes?}` | A recording, below. `bytes` is left out while it is still recorded |
| `POST /v1/recordings/{id}/sound?at=N` | A recording. The body is sound that begins at byte N, 16 MiB at most |
| `GET /v1/recordings/{id}` | A recording |
| `POST /v1/recordings/{id}/again` | A recording. One that failed is tried again |
| `DELETE /v1/recordings/{id}` | `{}`. A meeting made of it stays |
| `GET /v1/meetings` | `{meetings: [{id, title, started_at, seconds, speakers?, said, open?}]}`, the newest first |
| `GET /v1/meetings/{id}` | The meeting, with `lines: [{at_ms, kind, who?, text?}]` |
| `GET /v1/personas` | `{personas: [persona], same}`, below |
| `GET /v1/personas/{id}` | A persona, with `instructions: {text, locked?}` |
| `POST /v1/personas` `{display_name, …}` | The new persona. It is not made the active one |
| `PATCH /v1/personas/{id}` `{display_name?, instructions?, brain?, voice?, work?, folder?, hidden?}` | The persona. What is left out stays |
| `DELETE /v1/personas/{id}` | `{}`. Its conversations stay |
| `GET /v1/models` | `{providers: [{name, title, note?, models: [{name, obey_provider?, bytes?, works?}]}]}`. `works`: workers can use it |
| `GET /v1/voices` | `{providers: [{name, title, missing?, note?, voices: [{name, title, locale?, gender?, age?, kind?, description?}]}]}` |
| `GET /v1/voices/sample?provider=P&voice=V` | A WAV file, or 202 while it is made: ask again |
| `GET /v1/folders` | `{folders: [{name, path}], note?}` |
| `GET /v1/settings` | `{settings: [{key, type, group, title, help, unit?, min?, max?, options?: [{value, title?, note?}], default, value, fixed?, personas?}], brain, voice, worker, tiers?}` |
| `PATCH /v1/settings` `{set?: {key: value}, brain?, voice?, worker?}` | The settings. All of a change is made, or none. `null` is the default. Conversations that are open keep what they began with |

All but the first two need the device's token and its grant. A refusal is
`{code, error, command?}`.

A request to be added (`internal/host/requests.go`) is these messages: the host's
`{commitment}`, the device's `{number, device_name}`, the host's `{number}`, and
once a person has answered, the host's `{paired: {token, id, name, host}}` or
`{refusal}`. The device ends it with `{received: true}`, without which the host
forgets it again. An older host answers 404, and needs a code.

A link is a plain pipe to the conversation's agent socket (`internal/agentlink`):
each text message is one line of JSON, and the host does not read it. There can
be several links to one conversation. Both ends have to be the same agentlink
protocol version.

A conversation takes a few seconds to open. Until the state has a `session_id` it has
`starting` `{since, done?, step, percent?}`: the steps that are over, the one it is
at, and how far a download is. `voice_loading_since` is there while the voice is
still loading behind an open conversation, whose answers are text until it is gone;
the last of them is spoken then.

The state also has what goes on beside the talk, each only while there is something
to tell: `context` `{tokens, window, shorten_at, shortening?}`, how full the model's
memory of the conversation is; `todo` `{persona, name, items: [{text, status}]}`, a
persona's working list; and `stopwatches` `[{id, label, name, started_at}]`. An
`activity` entry has the time it came `at`, and the one a question begins with has
the question in `asked`. An answer among the `turns` has `times`, where its time went
in milliseconds: `heard` for turning speech into text, `reading`, `thinking`, `tools`
and `voice` until its `first` word, and `spoke` for how long it spoke.

A persona (`internal/host/personas.go`) is `{id, display_name, active?, builtin?,
hidden?, native?, brain: {provider, obey_provider?, model}, voice: {provider, voice},
work, folder, uses}`. What is empty follows the settings of the computer, and `uses`
is the same with the settings filled in. `same` in the list is what following them
gives. A change of name, folder, or whether it is hidden counts at once, new
instructions from the next answer, and a new model or voice from the next
conversation. A refused change writes nothing. A persona that came with Obey Voice, and
the last one, cannot be deleted. Instructions that are `locked` have sections that a
plain text would lose, and are changed on the computer.

A meeting recorded on a device (`internal/host/meetings.go`) is 16 kHz, one
channel, signed 16-bit, low byte first. The device chooses its ID, and can send it
while it is still recorded. A recording is `{id, state, step?, received, meeting?,
note?, problem?}`, where `state` is `receiving`, `waiting`, `working`, `done` or
`failed`, and `step` is `sound`, `transcript` or `speakers`. The device goes on from
byte `received`: what came before a connection broke is kept, a piece that overlaps
is cut, and one that leaves a gap is not taken. `marks` are `{kind, at_ms, text?}`
with the kind `note`, `bookmark`, `pause` or `resume`. An address gets 30 requests in
ten seconds, so a device sends larger pieces rather than more of them.

A recording can be ended by saying "stop recording", "end meeting" or "stop
listening". A device that ends it when told so describes it with
`"stoppable": true`. While it is recorded the computer then listens to what
comes in (`obey-voice host listen`, a process of its own), and the recording has
`"listening": true`. When somebody said it, `stop_at_ms` is the moment in the
recording. The device sends sound every second then, and not at longer
intervals, and does not act on a moment that is long past, as after the network
was away. The words are left out of the meeting.

A device can also be told to record by a conversation. It says `"records": true` in
`watch`, and is sent the event `record` `{title?}` when the person asks for it. It then
leaves the conversation, which waits as after any other loss of the connection, and
records. When it is back, or has resumed the conversation because that ended meanwhile,
and the state has a `session_id`, it sends
`{"method": "recorded", "recorded": {title?, seconds, meeting?}}`: once when the recording
is over, with 0 seconds when nothing was recorded, and once more with the ID of the
meeting when that is there. Without such a device the persona is not offered the
recording at all.

One recording after the other becomes a meeting, in a process of its own
(`obey-voice host meeting`), with the settings of this computer. Recordings wait in
`host/recordings/`. The sound is removed from there once the meeting has it, and kept
when making the meeting failed. A host that is started again goes on with them. A
device sees only its own recordings, and all meetings of this computer.

`internal/hostctl` is the host as its owner sees it, and `internal/connect` the
other computers as this one sees them. The command, the terminal app and the
desktop app are thin over both. The host answers this user's own programs on
the same computer at a Unix socket, which is how they get its state and a new
code.

Each conversation is a process of its own, so one that crashes takes no other
with it.

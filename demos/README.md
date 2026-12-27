# Demos

## first-run.gif — starting with nothing set up

`just demo-first-run` opens a new install while Ollama is stopped. The app says
what is missing and stays open. Ollama starts, **Try again** lists the models
that can hold a conversation, and the chosen one answers. Ollama is a stand-in
with invented models (`fixtures/first-run.py`), and the home is temporary.

![Starting with nothing set up](first-run.gif)

## host-window.gif — Obey Voice on another computer

`just demo-host-window` (needs `tmux`) shows three invented computers in one
terminal. "desk" runs the real `obey-voice host`; "laptop" and "tablet" pair
with it, are allowed, and each open a conversation of their own with the real
`obey-voice connect`. The laptop's network is then cut and comes back to the
same conversation, and quitting saves it. The laptop connects to another port
than the one the desk prints, because it goes through the relay that gets cut.
The model is scripted, every home is temporary, and no clipboard, audio or
personal config is used. An MP4 is written to `bin/host-window.mp4`.

![Obey Voice on another computer](host-window.gif)

See [Obey Voice on another computer](../docs/host.md). The reproducible source
is `host-window.tape`.

## connected-sound.mp4 — talking to a conversation on another computer

`just demo-connected-sound` (needs `tmux`, `ffmpeg`, `uv`, the voice models and
an Ollama model, `DEMO_MODEL`) writes `bin/connected-sound.mp4`, which has
sound. "desk" runs the real `obey-voice host` and "laptop" the real
`obey-voice connect`. A question is spoken and answered, a long reply is
interrupted by voice, and another persona is called by name.

Speech recognition, voices, model and link are real. The laptop's microphone
and speaker are files, so nothing is recorded or played while it runs. What the
microphone heard and what the speaker played are mixed at their true times, and
the picture is the laptop's terminal by the same clock. Pauses are not cut.

By default both run on one computer. To make it with two, give it the other one
as the laptop, which needs `tmux`, `python3` and its own build of `obey-voice`:

```bash
DEMO_LAPTOP=you@laptop DEMO_LAPTOP_BINARY=/path/on/laptop/obey-voice \
  DEMO_ADDRESS=192.0.2.20 just demo-connected-sound
```

`DEMO_ADDRESS` is this computer's address on the network they share.

See [Sound from another computer](../docs/connected-sound.md). The reproducible
source is `fixtures/connected-sound.py`.

## setup-devices.gif — setting up a second computer from the start menu

`just demo-setup-devices` writes `bin/setup-devices.mp4`, which has sound, and
`demos/setup-devices.gif`. Two terminals each run the real start menu. "desk" is
turned on, "laptop" finds it by name, both show the same six digits, and "desk"
allows it. A question is asked and answered by voice. "desk" disconnects the
laptop, which goes back to the conversation and ends it, and "desk" is turned off.

It needs what `demo-connected-sound` needs and takes the same settings,
`DEMO_LAPTOP` for a second computer among them. The host is the real background
service (launchd or systemd) for a temporary home, under a name of its own, and
is removed afterwards. No sound device is opened, and addresses are drawn as
`192.0.2.7`. "desk" is announced in a file (`OBEY_VOICE_DEMO_NETWORK`), so that no
other computer on the network is in the picture. `DEMO_NEARBY=1` uses the real
network instead, as a test; macOS then asks about the local network.

![Setting up a second computer](setup-devices.gif)

## desktop-devices.gif — the desktop app on another computer

`just demo-desktop-devices ENGINE` writes `bin/desktop-devices.mp4`, which has
sound, and `demos/desktop-devices.gif`. "Studio" is this computer, with the real host, voices and Ollama model;
"Laptop" is another one, with Linux. The desktop app of each is shown side by
side. Studio is turned on, the laptop finds it, both show the same six digits, and
Studio allows it. A question is typed and one is spoken, a long reply is
interrupted by voice, and the network goes and comes back. Studio disconnects the
laptop, and the conversation is gone back to, saved and opened again.

`just demo-desktop-devices ENGINE failures` makes no film. It goes through what
can go wrong: a port in use, a host already running, a device that is not
allowed or gives up, a wrong code, a device removed or disconnected, a lost
network, and turning the host off. `DEMO_EXPIRY=1`
also waits the ten minutes until a code expires.

Both apps are drawn on the laptop, on virtual displays that nobody sees, so no
window opens anywhere. It needs `kwin_wayland`, `Xwayland`, `ffmpeg`, a software
Vulkan driver, and both programs of the desktop app, built on it: `app`, and
`engine` with `go build -tags desktopfixture`. ENGINE is the companion of
this computer, from `go build` in `apps/desktop/bridge`. Homes are temporary, the service has a
name of its own and is removed, microphone and speaker are files, and the
clipboard is not used. Addresses are drawn as `192.0.2.20`, and the laptop's
own name as `laptop`.

```bash
DEMO_LAPTOP=you@laptop DEMO_LAPTOP_DIR=/path/with/both/programs \
  DEMO_ADDRESS=192.0.2.7 just demo-desktop-devices path/to/engine
```

`DEMO_ADDRESS` is this computer's address on the network they share. The other
settings are described in `fixtures/desktop-devices.py`.

![The desktop app on another computer](desktop-devices.gif)

See [Obey Voice on another computer](../docs/host.md). The reproducible source
is `fixtures/setup-devices.py`.

## add-voice.gif — a new Drama 3 voice from the Personas form

`just demo-add-voice` records choosing a microphone and a script, reading it
aloud, checking the words, and naming the voice. It is the real Personas form
with a simulated microphone, recogniser and speaker and a throwaway voice
folder, so nothing is recorded or played.

![Adding a voice](add-voice.gif)

See [Add a voice](../docs/narration.md#add-a-voice). The reproducible source is
`add-voice.tape`.

## chat-images.gif — image and GIF attachments

`just demo-chat-images` records image-path paste, bitmap import, removable draft
previews, GIF pause/play, sending two images, and thread scrolling in the real
Bubble Tea conversation UI. Its test provider and images are deterministic;
no microphone, audio, personal config, or external model is used.

![Chat image attachments](chat-images.gif)

See [chat images](../docs/chat-images.md) for controls, limits, and the isolated
native desktop fixture. The reproducible source is `chat-images.tape`.

## picture-actions.gif — the picture panel

`just demo-picture-actions` records `/image` opening the picture panel on the latest
picture, **Copy the picture**, Left to the earlier picture, and **Save a copy…** into
`~/Downloads`. The clipboard and desktop viewer are test fakes and the home folder is
temporary, so nothing reaches the real clipboard, a viewer or your Downloads folder.

![Picture panel](picture-actions.gif)

See [chat images](../docs/chat-images.md#picture-panel) for the keys and actions. The
reproducible source is `picture-actions.tape`.

## chat-path-completion.gif — @path completion in chat

`just demo-chat-path-completion` records, in a disposable campaign created under
the test's temp directory: `@p/` rewriting to `@projects/` with the directory
listed and Tab accepting an entry; `@` at the start of a message listing personas
and paths in one list; and a message starting with `@projects/obey-voice/`
routed through the real persona Selector and answered rather than refused. Only
the brain is a fixture; no microphone, audio, personal config, or model is used.

![@path completion](chat-path-completion.gif)

See [personas](../docs/personas.md) for the keys. The reproducible source is
`chat-path-completion.tape`.

## context-meter.gif — live usage beside the composer

`just demo-context-meter` records the real Bubble Tea app against a slow loopback
Ollama protocol fixture. A streamed story increases the context estimate during
generation; the actual `/compact` action shows progress and reduces retained
usage. The fixture uses a disposable home, an 8k window, and no microphone,
playback, downloaded models, or credentials. This verifies the UI/event path;
the scripted model response is not an inference or latency benchmark.

![Live context meter](context-meter.gif)

## README demo

`just demo` builds the current binary and records `demos/readme.tape` into
`docs/images/tui.gif`: launcher → persona picker → a conversation with Obey,
Jarvis, and Veronica. Leading `@` mentions select each responder; Obey then
picks up the other two agents' ideas from the shared thread.

The real Bubble Tea TUI uses its normal routing, streaming, and session storage
against a loopback provider with scripted replies. Each persona has a separate
model ID and voice in a temporary home. No microphone, playback, downloaded
models, credentials, or personal configuration are used. This silent UI demo
does not measure speech quality or inference latency.

The recipe checks that all four turns reached the expected model, that Obey
received Jarvis and Veronica's earlier replies, and that the saved conversation
retains each reply's persona. Evidence is written to the ignored
`bin/readme-demo-evidence.json`; a missing or incomplete conversation fails the
recipe before GIF optimization.

Color is forced in both the recorder and child process, including when the
calling shell sets `NO_COLOR`. The GIF uses the terminal palette and is optimized
for the README. Requirements: `vhs`, `ffmpeg`, `python3`, and the normal build tools.

## tool-calls.gif — main Obey Voice TUI + live tool call

Full Bubble Tea UI (not `--no-tui`):

1. **Launcher** — New conversation  
2. **Chat** — `Obey · Chat · Activity`  
3. **Tools** — `list_files` start/finish lines in the transcript  
4. Obey’s reply after the tool result  

Recorded from the real Bubble Tea binary in a VHS PTY, using the same dark
terminal palette and compact geometry as termcast. The checked-in GIF is the
palette-optimized 960px version; there is no fake shell transcript or static
mock screen.

```bash
just demo-tool-calls
```

The recipe builds `./bin/obey-voice`, runs `vhs demos/tool-calls.tape` against a
disposable `$HOME`, then applies the termcast-style 20fps/960px palette pass.

Still frames: `demos/frames/launcher.png`, `demos/frames/chat-tools.png`

## conversation-record.gif — /record talk seals a capture bundle

Full Bubble Tea conversation UI:

1. **Chat** — start a conversation (`-t -n`, no live mic)
2. **`/record talk`** — footer `rec` chip, bundle under `captures/`
3. **Admit error** — scripted `veronica` collision (WI-051146) lands in Activity
4. **`/record off`** — seals `events.jsonl` + `manifest.json`
5. **Shell** — `find captures` and `rg ambiguous events.jsonl`

`OBEY_VOICE_DEMO_CAPTURE=1` emits the admit error on the live bus. No live model.

```bash
just demo-conversation-record
```

## tool-failure.gif — a failed tool call while the turn carries on

`just demo-tool-failure` records the real Bubble Tea app against a loopback
Ollama protocol fixture (`fixtures/tool-failure.py`). The persona runs
`ls /no/such/dir` itself, the command fails, and the model retries with another
command and replies. The `✗ tool run_command failed` line stays in the chat
while the presence box keeps showing thinking, with no error state. Disposable
home, text mode, no microphone, playback, downloaded models, or credentials.

![Failed tool call mid-turn](tool-failure.gif)

## think-blocks.gif — show thinking in the thread

Full Bubble Tea conversation UI with a scripted thinking turn (no live model):

1. **Ask** — `Why is the sky blue?`
2. **Thinking, hidden** — the presence box animates; no thinking text is drawn
3. **Reply** — only the spoken answer appears
4. **Ctrl+K** — the finished turn's thinking appears above its reply
5. **Ask again** — with thinking shown, the dim `thinking` block streams in live
6. **Ctrl+K** — hide thinking again

`OBEY_VOICE_DEMO_THINK=1` emits the same `ThinkingDelta` / `ResponseReady`
events production turns use. Thinking text is hidden by default, live or
finished; the shortcut is a session toggle (`/think` is the slash-command twin).

```bash
just demo-think-blocks
```

Still frames: `demos/frames/think-live.png`, `demos/frames/think-hidden.png`, `demos/frames/think-shown.png`

## workers.gif — background job manager with pretty JSON

Full Bubble Tea workers screen:

1. **Launcher → Workers**
2. **List** — two jobs running on different models, each with an activity
   *summary* (not a JSON dump), and two queued jobs that say why they wait:
   the same model is busy, or the model would not fit in free memory
3. **Detail** — indented, syntax-colored tool JSON

`OBEY_VOICE_DEMO_WORKERS=1` injects fixture jobs. No live model.

```bash
just demo-workers
```

Still frames: `demos/frames/workers-list.png`, `demos/frames/workers-detail.png`

## workers-stopping.gif — a stopped task waits for its worker

1. **Launcher → Workers**, one running task
2. **s** stops it: the row reads `stopping` while its worker has not returned
3. The worker returns about three seconds later; the row reads `aborted` and
   the detail shows `Termination: confirmed (worker returned)`

`OBEY_VOICE_DEMO_WORKERS=stopping` runs one fixture job in a real job table.
There is no model: the job's run function waits for its cancel, then three
seconds, then returns. The states on screen come from the job table.

```bash
just demo-workers-stopping
```

Still frames: `demos/frames/workers-stopping.png`, `demos/frames/workers-stopped.png`, `demos/frames/workers-stopped-detail.png`

## work-tell.gif — correcting a running job

1. A job starts and reads `notes.txt`
2. `/work tell job-1 use notes-2.txt instead, the newer copy` is typed; the
   receipt line says the correction was sent
3. The job's row reads `correction included`, the job reads `notes-2.txt`, and
   its answer follows; the sealed row keeps `correction included`

`OBEY_VOICE_DEMO_WORK_CUE=tell` scripts the job's events and the worker's side
of the correction. The `/work tell` command, its receipt and the job row are
the real conversation TUI; there is no microphone or model.

```bash
just demo-work-tell
```

Still frames: `demos/frames/work-tell-running.png`,
`demos/frames/work-tell-accepted.png`, `demos/frames/work-tell-included.png`,
`demos/frames/work-tell-done.png`

## work-report.gif — asking a running job for its report

1. A job starts and reads `monday.txt`, `tuesday.txt`, then `wednesday.txt`
2. `/work report job-1` is typed; the receipt line prints what the job has
   done so far and says it stops using tools and writes its answer
3. The job's row reads `reporting`; the call already running finishes
4. The answer arrives, and the sealed row reads `cut short: report requested`

`OBEY_VOICE_DEMO_WORK_CUE=report` scripts the job's events and the worker's
side of the report. The `/work report` command, its receipt and the job row
are the real conversation TUI; there is no microphone or model.

```bash
just demo-work-report
```

Still frames: `demos/frames/work-report-running.png`,
`demos/frames/work-report-reporting.png`, `demos/frames/work-report-done.png`

## workers-same-output.gif — a task whose tools keep returning the same output

1. **Launcher → Workers**, one running task whose line reads
   `same output for N rounds`, with N rising once a second
2. **Enter** opens it: the reworded `ls` commands, and the same line in the
   detail header

`OBEY_VOICE_DEMO_WORKERS=same_output` shows a scripted fixture job with no
model or job table behind it: one more `run_command` round each second, all
returning the same listing. The job is not stopped. The fixture has fourteen
commands, so its count stops at 14 while its elapsed time keeps rising.

```bash
just demo-workers-same-output
```

Still frames: `demos/frames/workers-same-output.png`, `demos/frames/workers-same-output-detail.png`

## work-cue.gif — background work during conversation

The real conversation TUI shows an animated **Working** cue beside the
listening meter while Jarvis answers a follow-up. `Ctrl+W` opens the running
worker's detail. `OBEY_VOICE_DEMO_WORK_CUE=1` scripts bus events and uses the
workers fixture, so recording needs no live microphone or model.

```bash
just demo-work-cue
```

Still frames: `demos/frames/work-cue-listening.png`,
`demos/frames/work-cue-followup.png`, `demos/frames/work-cue-detail.png`

## launcher-notice.gif — one-line meeting notice

Launcher after notes route to camp:

1. One green line, `Meeting notes filed to camp:JobSearch`, with an `n` chip and the session count
2. `n` replaces the menu with the Notices log: note path, transcript, recorded length, new file
3. `q` returns to the menu

`OBEY_VOICE_DEMO_LAUNCHER_NOTICE=route` injects a saved bundle and the import receipt. `=path` is the speaker-labels variant.

```bash
just demo-launcher-notice
```

Still frames: `demos/frames/launcher-notice.png`, `demos/frames/launcher-notice-open.png`

`demos/launcher-notice-short.gif` is the same screen at a short terminal height. `OBEY_VOICE_DEMO_LAUNCHER_NOTICE=scroll` seeds 13 notices, and the list windows so the selected detail and the copy line stay on screen. Stills: `demos/frames/launcher-notice-short.png`, `demos/frames/launcher-notice-short-scrolled.png`.

The same tape is the opt-in integration test. It is not part of `go test ./...`:

```bash
go test -tags vhs ./internal/tui/ -run TestLauncherNoticeVHS -count=1 -timeout 10m
```

## voice-meter.gif — compact voice EQ (listen / hear / speak)

Full Bubble Tea conversation UI with a calm equalizer strip (not flame art):

1. **Listening** — soft pulse + thin waveform floor  
2. **Hearing** — level-reactive EQ driven by mic energy  
3. **Speaking** — EQ driven by playback energy  

`OBEY_VOICE_DEMO_VOICE_ANIM=1` scripts the same bus events production turns use
(so the GIF does not depend on a live mic). The binary and PTY are still real.
The tape unsets `NO_COLOR` and forces `OBEY_VOICE_COLOR_PROFILE=ansi` so VHS
paints bright theme colors.

```bash
just demo-voice-meter
```

## persona-model-view.gif — persona LLM providers, models, and voices

```bash
just demo-persona-model-view
```

Records the real persona manager with a disposable catalog and Settings file.
The list compares each persona's effective LLM provider/model and voice; the
selected detail panel distinguishes persona overrides from inherited Settings.
The Claude persona shows its saved model, `haiku`, which reaches the Claude CLI
as `--model`; the checked-in GIF predates that and still shows `CLI default`
until it is re-recorded. The walkthrough also opens the existing model editor
with `m`.

The fixture does not use the installed user configuration, credentials, audio,
or inference. Its Ollama endpoint is deliberately unavailable; the model editor
therefore shows the saved model alongside the discovery status. Claude's model
list comes from the installed `claude` CLI, which the fixture leaves on `PATH`:
recording asks it for its models at launch and each time the editor opens,
without a prompt, and what it lists under the fixture's disposable home depends
on that CLI. Colors are forced in both VHS and the application process.

![Persona model manager](persona-model-view.gif)

## persona-work-rows.gif — inline work and the Job control row

```bash
just demo-persona-work-rows
```

Edits a disposable persona in the real persona form. The **Work** row moves
from `own` through `worker` to `inline`, with the help line saying what each
does and the Worker row marked unused; the **Job control** row moves from
`(default)` to `on`; for an inline persona the row and its help line say it
governs only a reply moved to the background when you address another
persona. `ctrl+j` saves, and after the TUI
exits the fixture prints the saved `work` and `job_control` lines from the
persona's `persona.yaml`. The fixture runs the TUI with a fresh home and a
`PATH` without provider CLIs, so no installed configuration, credentials,
model or audio is used; its Ollama endpoint is deliberately unavailable. The
persona list behind the form also holds the shipped personas, which the app
seeds into the empty home.

![Persona Work and Job control rows](persona-work-rows.gif)

## persona-switch.gif — main menu Personas list / switch / create

Full Bubble Tea launcher flow for multi-persona voice agents:

1. **Launcher → Personas** (main menu item, not Settings)
2. **List** — Samantha (active ✓), Festival, and **+ Create new persona…**
3. **Switch** — select Festival; checkmark updates
4. **Create** — open the create form, type **Research Buddy**, enter
5. **Esc** — return to launcher; Personas hint shows the active agent

Uses a disposable `$HOME` with two pre-seeded profiles (no live mic or model
download). Create clones the current TTS provider/voice onto the new profile.
TTS fine-tuning stays in **Settings → Voice** (writes through to the
active persona).

```bash
just demo-persona-switch
```

## persona-form-ux.gif — voice preview and prompt variables

Create-form UX that Settings already had, now on the persona form:

1. **Voice row** — `p preview` appears in the help; the recording does not start playback
2. **System prompt** — Tab in INSERT lists `{agent_name}`, `{user_name}`, `{date}`, `{os}`; the demo resolves the user name to Alex

```bash
just demo-persona-form-ux
```

## persona-create.gif — one-screen create form with the vim prompt editor

The whole persona on one screen: a rounded box per field with the focused box
in accent, Model & voice visible from the start, and the system prompt edited
in a real vim modal editor when it is asked for:

1. **n** — open the create form; type **Research Buddy** into the Name box
   (the derived id updates live in the box title)
2. **Model & voice** — `↓` to the Brain row, `←/→` cycles the per-persona brain
   provider, model, TTS provider and voice; no editor in the way
3. **System prompt row** — shows the seeded prompt's opening line and size;
   **enter** hands it the screen, and the box title shows the vim mode
   (INSERT/NORMAL/VISUAL/COMMAND)
4. **Vim** — `dd` deletes a line, `u` undoes it, `v`+`e` selects, `y` yanks,
   `o` opens a line and types; `:w` back to the form, `:wq` saves, `:q` discards
5. **ctrl+j** — commits the form; **e** reopens the persona, **m** reopens it
   straight on Model & voice

Uses the same disposable `$HOME` seeding as persona-switch.

```bash
just demo-persona-create
```

## qwen-voices.gif — managed Qwen setup and voice selection

Full Bubble Tea Settings flow for the managed Qwen provider:

1. **Settings → Voice** (`4`) — the Engine list marks kokoro while the native
   0.6B package is already on disk
2. **↓ enter → Qwen3-TTS** — choosing Qwen persists the mode, default voice,
   and language (an engine that still needs a download is listed dim, and
   only `enter` on it installs)
3. **Voice list** — the nine model-native speakers appear under the engines
   with the Qwen default marked ✓
4. **↓ to Ryan → enter** — the ✓ moves, and the launcher badge updates to
   Qwen, CustomVoice, and Ryan

`demos/fixtures/fake-qwen-native` lays down the native package layout the
production `InspectNative` path verifies — worker, runtime libraries, the
0.6B GGUF pair, presets, and a manifest with matching sha256 sums — so nothing
is downloaded and the TUI is not mocked; inference remains covered by provider
fixtures and opt-in real-model testing.

```bash
just demo-qwen-voices
```

## settings-sidebar.gif — Settings: a sidebar of sections, lists drawn whole

Walkthrough of the Brain, Workers, Tools, Voice, and Meeting Settings
sections. The Audio section is omitted because its device list comes from the
recording host. The tape browses sections without changing settings:

1. **Brain** — providers and models on one screen, `✓` on the current ones,
   the sidebar naming all nine sections
2. **`2` `3` `4` `9`** — Workers, Tools, Voice, and Meeting; provider and
   voice values remain unchanged
3. **Meeting** — speaker options, routing controls, and destinations

```bash
just demo-settings-sidebar
```

## meeting.gif — main launcher + Meeting recorder

Full Bubble Tea app (not a CLI stub):

1. **Launcher** — brand plate, status chips, **Meeting** selection  
2. **Title** — meeting name entry  
3. **Recorder** — live voice EQ, scripted speech, typed **note**, **Ctrl+B** ★ bookmark  
4. **Stop** — return to launcher  

`OBEY_VOICE_DEMO_MEETING=1` scripts STT events (no live mic). Color: `env -u NO_COLOR`
plus `OBEY_VOICE_COLOR_PROFILE=ansi` so the termcast theme paints bright cyan/amber/magenta.

```bash
just demo-meeting
```

## library.gif — Calibre Library browser / viewer

Full Bubble Tea app with a deterministic fake `calibredb` (no real Calibre
install or library required for recording):

1. **Launcher** — select **Library**  
2. **Browse** — title-ordered catalog loads on open  
3. **Detail** — metadata + description for one book  
4. **Search** — `/` filter (`go`)  
5. **Audiobook** — `a` fills Create audiobook with an EPUB/PDF path  

Fixture: `demos/fixtures/fake-calibredb` (selected via `calibredb_binary` in a
disposable `$HOME` config). Color: `env -u NO_COLOR` + `OBEY_VOICE_COLOR_PROFILE=ansi`.

```bash
just demo-library
```

## meeting-route-speaker.gif — route picker + meeting diarization

Full Bubble Tea app demonstrating the meeting notes routing UX:

1. **Settings → Meeting** — refresh destinations (`camp list --json` + config)  
2. **Settings → Meeting** — speaker diarization + note routing  
3. **Meeting start** — title (1/2) → destination pick (2/2) with discovered campaigns  
4. **Recorder** — brief demo STT, then stop auto-routes to the chosen campaign  

Fixture: `demos/fixtures/camp` (selected via `PATH` ahead of a real camp).  
Color: `env -u NO_COLOR` + `OBEY_VOICE_COLOR_PROFILE=ansi`.

```bash
just demo-meeting-route-speaker
```

## meeting-speakers.gif — multi-voice meeting + diarization status

Scripts a multi-person product marketing conversation, shows speaker analysis
status moving **queued → running → complete**, then stops on the post-meeting
results screen with labeled turns (`speaker-1`, `speaker-2`, …) before routing.
Each speaker label uses a stable, distinct color both while the meeting is live
and on the results screen.

No live mic. Uses `OBEY_VOICE_DEMO_MEETING_SPEAKERS=1`.

```bash
just demo-meeting-speakers
```

Related: real multi-voice audio fixture + integration suite:

```bash
just fetch-meeting-fixture   # yt-dlp YouTube meeting clip → 16 kHz WAV
just speakerflow             # tests + refreshes this GIF when vhs is installed
just test full               # unit + integration + voiceflow + speakerflow + audio-crackle
just all                     # clean + build + test full
obey-voice meeting analyze tests/fixtures/meetings/product-marketing-meeting-90s.wav
```

`just speakerflow` auto-fetches the fixture if missing and, when `vhs` is on
PATH, re-records `demos/meeting-speakers.gif`. Set `SPEAKERFLOW_SKIP_VHS=1` to
skip the GIF step (useful in CI).

## Isolated worker and notice recordings

`just demo-workers` and `just demo-launcher-notice` compile a test-only terminal
entry point that runs the real text-mode launcher with an explicit disposable
config directory. These tapes do not change `HOME`, read personal persona files,
or acquire microphone/playback devices. The launcher notices use synthetic paths,
meeting names and campaign receipts. Other legacy tapes still need an isolation
and provenance review before use in public-release evidence.

## voice-load.gif — typing while the voice loads

A conversation with Drama 3 opens while the voice is still loading. The first
answer is text, the header counts the seconds, and the second answer is spoken.
The voice engine is a stand-in that takes 25 seconds to start, and the model is
one too.

![Typing while the voice loads](voice-load.gif)

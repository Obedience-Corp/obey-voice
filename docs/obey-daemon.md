# Obey daemon provider

Select `obey` as the brain provider to send conversations through
[obey-go-sdk](https://github.com/Obedience-Corp/obey-go-sdk). Install the Obey CLI
on `PATH`, start its daemon, and configure a provider and model in that daemon.
The SDK dependency is pinned to the tagged `v0.2.0` release.
Voice does not install or start the daemon or copy provider credentials.
Obey is optional: other brain providers, discovery, and batch transforms work
without its executable. Selecting an unavailable Obey backend gives installation
or alternate-provider guidance; it does not silently switch to a different model.

Configure the provider in Settings → Brain (terminal or desktop), or with:

```sh
obey-voice config set obey_provider YOUR_DAEMON_PROVIDER
obey-voice config set obey_model YOUR_DAEMON_MODEL
obey-voice config set obey_camp YOUR_CAMP
obey-voice config set brain_provider obey
```

`obey_provider` is the daemon's provider identifier, which can differ from
Voice's direct provider names. With Obey 0.5.0+, Settings → Brain (terminal or desktop) automatically
loads the selected daemon catalog. Select a daemon provider to load its models;
**Load daemon catalog** retries a failed lookup. **Refresh daemon models** explicitly fetches a fresh selected-provider
catalog. Manual provider/model fields remain available for older CLIs, an offline
daemon or incomplete catalogs. Catalog reads preserve saved IDs and never run
inference or create sessions. A changed route discards pending catalog results.
`obey_model` is required for execution. `obey_camp` may be a name or ID;
when empty, the CLI infers the camp from Voice's resolved working directory.
`obey_socket` optionally selects a daemon socket. Empty uses the CLI default.
The corresponding environment variables are `OBEY_PROVIDER`, `OBEY_MODEL`,
`OBEY_CAMP`, `OBEY_SOCKET`, and `OBEY_TOOL_POLICY`.

Readiness reports provider/model evidence and the selected permission policy.
Unknown evidence remains unknown; a catalog entry does not guarantee inference.
It does not validate the camp/working directory. Obey 0.5.0 remains final-only,
and strict tools-off requirements appear as unsupported. Other backends never
require an Obey catalog lookup.

## Tool policy

The default `obey_tool_policy: daemon` delegates tool permissions to your
daemon. Voice requests discussion mode for conversational/batch turns and
supervised mode when its native tools gate is enabled. **Discussion mode can
still use tools, including reading files.** It is not a substitute for a daemon
permission policy. Voice never automatically approves an SDK approval event: it
cancels that run with an actionable error. CLI compatibility paths without
approval events remain subject to the caller's cancellation and CLI timeout.

Set `obey_tool_policy: autonomous` to run tools without approval. It behaves like
`daemon`, except that Voice requests autonomous mode when its tools gate is
enabled. Anything Voice hears can then use whatever tools the daemon gives the
session, without asking. Autonomous mode does not add tools: which ones a session
gets depends on its daemon capabilities.

Set `obey_tool_policy: strict` to refuse requests for tools-off behavior
before starting a run. This includes ordinary voice router turns and batch
transforms. The current SDK cannot enforce a universal tools-off switch across
daemon providers, so strict fails a turn rather than claim it had no tools.
It is a fail-closed posture, not a working mode: with tiered workers, a
persona routed through the private route classifier has every conversational
turn refused, because the classifier runs a turn with no tools. `obey-voice
doctor` reports that setup, for the installation's own brain and for a persona
that selects Obey on its own, before a turn fails.

When Voice's tools are on, it creates sessions with the agent name `chat`, and
the daemon gives them the tools `obey chat` has: reading and writing files,
shell commands, network access and the campaign commands. With tools off the
session gets none of these.

`obey_agent_profile` names an agent profile from the daemon's `agent_profiles`
instead; the profile then decides the tools. Agent profiles are built for
delegated agents: each pins one provider, model and mode, and its workspace
mode removes shell and campaign commands, so leave it empty unless you need
that.

## Conversations and workers

Voice owns the canonical transcript and bounded working context. With
`obey_camp` set, the turns of a conversation go into one daemon session, so the
daemon keeps the tool calls and results of earlier turns. Voice creates that
session on the first turn and seeds it with the system prompt and the working
context, including speaker/persona identity. Later turns send only the new
request, plus any reply Voice recorded outside the session, such as an
announcement. In a conversation shared with other personas, the seed is only
the persona's share: see [Hosted backends](personas.md#hosted-backends).

Voice, not the daemon, decides what the session holds. It stops the session and
seeds a new one from its own history after `/clear`, compaction, a persona or
mode change, a failed, canceled or superseded turn, and after twice
`max_history` turns, so the session never keeps history Voice has dropped. The
daemon can still compact a session that fills its context window; Voice has no
setting to turn that off.

Transient requests, and configurations without `obey_camp`, use a new SDK-owned
run per request that the SDK stops afterward, as does any daemon too old for
session turns. Failed and canceled turns leave Voice's stored history
unchanged. Turns are not retried automatically because daemon-side work may
already have happened.

Pictures pasted into a conversation go to the daemon as files (`--file`), with
the pictures of earlier turns still in the working context, because each turn is
a new run. Whether the model can view them is the daemon's decision. When the
daemon refuses the pictures before the run starts (the model cannot view images,
or obey cannot count what they cost, as for a local OpenAI-style endpoint), Voice
sends the turn again once without them, says the pictures were withheld, and
sends no pictures to that provider and model for the rest of the conversation.
The pictures stay on the conversation record. A run that already produced output
or called a tool is never sent again.

The SDK selects live streaming when an explicit camp and compatible CLI/daemon
capabilities are available. Its v1 compatibility path delivers the completed
answer in one chunk. Reasoning, diagnostics and tool output are not spoken.
Barge-in cancellation flows through the SDK and drains bounded CLI cleanup;
local process exit does not prove remote provider work has stopped.

Personas can select `brain.provider: obey` and their own `brain.model`. Workers
can select `voice_worker_provider: obey` and `voice_worker_model`; they inherit
the daemon provider, camp, socket, and tool policy, with separate history per
job. Batch transforms use the same daemon configuration without persona or
conversation history. Complete SDK token usage is reported; incomplete usage
and cost stay unknown to worker accounting.

## Timers

The daemon gives a conversation session its own `timer` tool (Voice's local
timer tool is for the Ollama brain). Voice puts those timers into its own timer
system: they show in the timer panel beside Voice's, a reminder coming due
plays the same notice, chime and spoken line, and `/timers cancel` (or the
desktop panel) cancels them, by label or as `obey:<n>`.

So that the timers outlive the session Voice replaces after `/clear`,
compaction or a barge-in, the conversation's sessions share them under one
owner per persona (`obey-voice:<persona>`); workers keep none. While the timers
are bound Voice keeps a session open, opening one again after every drop, so a
reminder that comes due between turns has somewhere to fire. That session is
seeded on the next turn, as a new one is. A daemon older than the
`session_timers` protocol creates sessions without an owner and Voice shows no
daemon timers.

A timer with a prompt is run by Voice, not the daemon: Voice asks for its
timers' prompts (`session_timers` version 2), shows the timer as it comes due,
and at the next pause runs the prompt as its own turn, as it does for its own
timers, so the reply is spoken and kept in the conversation. With an older
daemon the daemon runs the prompt as a turn of its own, which Voice does not
speak.

## Verification

`go test -race ./pkg/voiceagent/brain ./pkg/voiceagent/config ./internal/persona
./internal/tui -run Obey` exercises streaming/final-only behavior, errors,
cancellation, history, persona/worker routing, and persisted terminal settings.
The transport fixture runs the actual pinned SDK against an isolated CLI
executable. It does not establish live daemon/model or microphone acceptance.


Run `just test obey` for a disposable, non-root integration against public Obey
installed by Festival. It verifies typed provider/model discovery, socket scope,
cancellation and old-CLI failure, strict refusal without inference/history changes,
and one Voice response with one persisted STOPPED turn through the released SDK.
CI runs the same check. It uses a deterministic loopback provider and no model
credentials; it does not establish microphone or external model acceptance.

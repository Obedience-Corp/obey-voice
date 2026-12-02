# Pi brain

Obey Voice uses [pi-go-sdk v0.1.1](https://github.com/Obedience-Corp/pi-go-sdk)
with the installed [`pi` coding harness](https://github.com/Obedience-Corp/pi).
Install and authenticate pi separately, then choose `pi` in **Settings → Brain**,
or run:

```sh
obey-voice config brain_provider pi
obey-voice config pi_model <model-id>
```

An empty `pi_model` uses the model configured in pi itself. `PI_MODEL` is the
environment override. Persona `brain.provider: pi` and `brain.model` overrides
use the same model setting. The `pi` binary is located through `PI_BIN`,
`OBEY_PI_BIN`, or `PATH`, in that order.

The adapter drives pi in its one-shot JSON mode. The first turn starts a session
and captures its id; later turns send only the new input and resume that session
through `--session-id`, so the CLI owns history server-side. A rejected or stale
session id drops the id and retries once from the flattened working view. Only
assistant `text_delta` events reach speech; reasoning and raw tool output are
excluded. Clear, load, and compaction seed a fresh session; a fresh worker job or
batch transform starts with no session at all.

Obey Voice keeps its own transcript for persistence and replay as well. When a
turn cannot resume pi (after a restore, a compaction, or a rejected session), the
adapter replays a bounded working view. In a conversation shared with other
personas, that view is only the persona's share: see [Hosted
backends](personas.md#hosted-backends). Persona and turn prompts resolve again at
each request boundary.

pi keeps its own harness system prompt; Obey Voice appends the persona, grounding
and turn instruction to it with `--append-system-prompt` rather than replacing
it. Tools follow `voice_tools_enabled`. Disabled turns pass `--no-tools` and
`--no-approve`, so built-in tools are off and project-local files are ignored
instead of prompting for trust. Enabled turns pass `--approve`, so pi's own tools
and skills run in the configured working directory without stalling. pi remains
an agentic harness: it may run several model requests and tool iterations inside
one turn, and the adapter cannot certify nested request counts, billing, or
descendant processes.

A successful turn reports provider-supplied token totals and cost when pi
supplies them; all-zero usage is reported as unknown rather than as a real spend.
Cancellation kills and reaps the pi process; remote model work is outside the
adapter's observation. pi routes to a provider Obey Voice cannot inspect, so a
persona on pi is classified as a hosted backend for the sharing notice.

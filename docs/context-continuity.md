# Ollama conversation continuity

The model reads every Ollama tool result whole, up to the tool's own cap
(16 KiB of command output, 32 KiB of a file), in the round that uses it and in
later turns, after a resume and after a persona switch. Nothing is cut until
the prompt nears the context window. Then the oldest turns move to the archive
first, and if the prompt still does not fit, the remaining results are cut,
oldest first, and a cut result says so. A worker summarizes its earlier rounds
instead. `read_skill` is the exception: its body is spliced into the
turn's context, so history keeps a note of it. Native tool roles and call IDs
remain paired on the wire and in session files, so a tool result does not
become an assistant instruction.

Each result also gets a note for the archive. A deterministic JSON projection
prioritizes identifiers, titles and status fields; a top-level text field such
as a command's output keeps up to the whole note, and each note is at most 2048
UTF-8 bytes. Non-JSON results use a bounded excerpt.

The original result is retained only in a session-local memory archive, capped
at 32 KiB per entry and 50 entries. Evicted conversation blocks are archived too.
When the archive fills, the two oldest summaries are folded into one bounded,
lossy note and their raw payloads are discarded. Ordinary hot history is
counted in user turns: a turn is your message plus everything after it up to
your next one, so a chat turn's route call and route result, any tool rounds
and the reply are kept or archived together. History is trimmed once it holds
more than 12 turns, back to the last 6, so a request carries 6 to 12 earlier
turns plus the one being answered. A trim, which shifts the cached prompt
prefix, happens once every seven turns. A smaller `max_history` lowers the high
mark to that many turns, with the low mark at half of it.

Messages are not counted while the token budget is on
(`continuity_soft_limit_ratio` above zero, with the archive on). Every tool call
and every tool result is a stored message, so one request answered after 55
commands is 112 messages and a small share of the window. Such a turn stays in
the window until the turn marks or the token budget move it out, and the
pipeline does not start a compaction on the message count.

With the budget trigger off (`continuity_soft_limit_ratio: 0`) the `max_history`
message marks apply as well (trim past `max_history × 2` messages, back to at
most `max_history`), which keeps a tool-heavy window below the message count
that starts a compaction. A routed chat turn stores four messages, so below
`max_history: 24` the message marks are reached first. A spawn or other routed
acknowledgement the host writes itself is trimmed the same way when its own
messages take the window past the message mark, so it cannot start a
compaction. A turn whose tool rounds alone are longer than the message window
is kept whole when it ends, with everything before it archived, so the next
request still carries that turn's request and reply.

A window never opens inside a tool-call group. Each automatic compaction writes
one line to the diagnostics log with what started it:
`compact.start reason=tokens|messages messages=<n> message_mark=<n>`.

Images stay attached only to the three most recent turns, counting the one
being answered. When a turn ages past that, once a reply is in, its images are
taken off the prompt and its line ends with `Attached image <id> (<name>): no
longer attached.`, the wording Claude sessions use for an image they leave out.
Its text stays for as long as the turn does. Earlier, a whole turn left the
window after two or three turns, so a request carried images from at most four
turns; it now carries them from at most three. Restored sessions and persona
switches apply the same rule. The saved transcript and the attachment store
keep every image. Taking an image off changes that one older message, so the
next request reads the history after it again once; the image is not encoded
again.

Every eviction, whether by the turn budget, the context guard, a failed
summary, continuation compaction or a worker's own compaction, archives whole
turns, several to a 2 KiB note; only a single turn longer than a note is cut
short. An archived chat turn reads as your line and the spoken reply: the route
call adds a line only for text the model wrote with it, route results are never
archived, and an image turn's line is archived without the no-longer-attached
note. Explicit references to `WI-…` or `job-…`, or requests containing
“earlier”, “previous”, or “what did we”, can recall matching notes as paired
tool data, newest first, up to 2 KiB in all, so the oldest note recalled can be
cut short.
Compaction also consumes recent archived notes when they fit the request budget.
This is bounded recall, not semantic search or durable memory. Clearing the
conversation clears the archive. The shared canonical transcript is persisted
separately from this bounded working context.

Each request repeats the one before it and adds to its end wherever it can,
so Ollama reads only the new part. On models whose cache resumes only at the
points it saved (Ollama's MLX runner saves at the end of each request), any
change before the end sends it back to an earlier save point, often the start.

- Within a turn the recall notes and the local time beside the request are
  chosen at the turn's first request and kept until the next input. Turns
  dropped for room during the turn are the exception: the notes are chosen
  again to cover them. A todo edit shows the new list.
- A turn that ran a tool keeps the lines its input was last sent with (the
  group responder, current-request reminder, todo list and local time) in
  later requests, so the next turn repeats its tool exchange as sent. Those
  lines are not saved and go at a resume. A turn without a tool result is
  short to read again; its input goes back to what was said.
- A tool call goes back with the reasoning the model wrote before it, in later
  turns too, including when another persona's reply rebuilds the context.
  Under context pressure that reasoning is dropped before any tool result is
  cut. The reasoning is not saved and goes at a resume.
- Once a turn has offered background work, its later requests keep the same
  tools and system prompt. After a tool that may have changed something, a
  `start_background_work` call is refused with a tool result instead of the
  tool being withdrawn.
- A worker is sent the archive notes as they stood at its last summary, the
  same notes until the next summary.

## Worker generation limits

When an Ollama worker receives `done_reason="length"`, the full-response loop
continues the same task with the partial answer and existing tool results. It
allows at most two continuation requests across the whole worker run, including
all tool rounds. Completed tool exchanges stay in context and are not replayed
by the harness. Calls from a truncated response are withheld entirely; the model
must reissue them in full before they can execute. Host continuation instructions
and partial drafts are private to the request; only the completed answer enters
conversation history.

Each continuation uses the same worker request, output-token, runtime and
admission budgets. A continuation is a new generation, so it does not spend the
transport-retry allowance. Unknown token usage under a capped output budget,
cancellation, insufficient context space, or exhausted job/continuation budgets
still stop the task with an error. Recovery attempts are logged. This recovery
does not restart foreground responses stopped by `ollama_response_tokens`,
group replies, result notifications, or internal compaction requests.

The private instructions are editable through the normal prompt resolver at
`system/worker-continuation.yaml` and `system/worker-truncated-tools.yaml` under
`prompts_dir`. They have no runtime placeholders; malformed edits fall back to
the packaged YAML with a diagnostic.

## Persona threads and shared conversation

The session owns one complete shared transcript, with the original persona and
response metadata on each reply. Each selected persona gets its own Ollama
conversation projection: its own replies are native assistant messages, while
other personas' contributions are attributed shared context. Switching transfers the current working context, including an existing
summary and newer messages, and reprojects ownership for the receiving persona.
The full transcript remains available for persistence; a switch does not replay
compacted-away history or request a fresh summary. Compaction still runs when
the receiving model's context budget or configured message-count limit requires
it.

In a group chat, the system prompt identifies the current persona and available
agents. Which agents have replied goes beside the newest input with the
responder line, so a persona joining does not change the system prompt before
the whole conversation. Other speakers use compact labels such as
`Santa agent:`, `Lance user:`, and `Unknown user:`. The human speaker-name
table supplies user names; persona aliases are not human identities. Own prior
replies keep their native assistant role.

On Ollama, consecutive turns by others go to the model as one block message.
An input the persona answered stays a message of its own, so later turns by
others start a new block instead of growing one already sent, and each
persona's next request repeats its previous one up to its last input.

Response IDs stay in application metadata. They are not inserted into model
conversation text. Resuming and compacting use the same ownership rules; a
continuity summary is shared context, not a new statement by the selected
persona. Existing saved transcript content is retained for review.

Older replies without persona metadata remain shared context when a named
persona is selected. Their authorship is unknown, so they are not assigned to
that persona. Legacy tool exchanges remain readable context, with their
original call pairing preserved in the saved transcript.

To exercise an installed local model through the real selector, pipeline, and
session persistence without microphone capture or playback:

```sh
OBEY_VOICE_LIVE_PERSONA=1 go test -tags=integration ./internal/persona/runtime \
  -run TestLivePersonaThreadHandoff -count=1 -v -timeout 5m
```

The default test model is `qwen3.8:latest`; set
`OBEY_VOICE_LIVE_PERSONA_MODEL` to use another installed model. The test fixes
sampling at temperature 0 and seed 42. It covers switching, restored legacy
markers, and compaction; normal model responses remain generative.

## Addressing and handing over the floor

The Ollama persona runtime classifies the finalized utterance before selecting
its responder. Names may occur anywhere: both “Santa, what do you think?” and
“What do you think, Santa?” can select Santa. The classifier uses the sentence
and recent conversation, not an invocation phrase list. Ordinary mentions,
quotations, and questions about a persona leave the current responder selected.
The user's original words remain unchanged in the transcript and model input.
Messages with no roster name and no acoustic name cue stay with the current
responder without a classifier call. A leading punctuated address gives that
listener the first turn, including requests to consult another persona.
Semantic routing selects only configured agent names and aliases. Human names,
model names such as LFM3, and other unlisted topics remain ordinary conversation
for the selected responder. The structured output schema constrains target names
to that roster; the host also ignores unlisted semantic targets if a backend
ignores the schema. Unknown exact `@id` and `switch to Name` controls, ambiguous
agent targets, unavailable configured personas, and classifier failures still
report an error without silently selecting a replacement.

This private structured request uses the current Ollama model, public names and
aliases, and up to eight recent conversational messages. It has no tools or
conversation-history side effects. Its deadline is set by
`persona_routing_timeout` (default 120 seconds), including model startup. Parent
cancellation still stops the request. It adds a model request before the reply;
its latency depends on the installed model.

That classifier exists only when the live brain is Ollama. When optional
decisions and `decision_addressee` are on and the runtime is ready, the decision
model answers the same question first (same inputs, same roster restriction and
validation), so natural addressing and agent handoffs also work while a persona
on Claude, Codex or another backend is live. A harness backend is never asked to
classify. If the decision model fails, abstains or is not ready, an Ollama live
brain classifies as above; any other brain falls back to the name grammar and
otherwise keeps the current persona, as it did before the decision model existed.
`persona_routing_timeout` bounds both models together. Accuracy of the decision
model on real speech has not been measured. See
[Who is being addressed](decision-routing.md#who-is-being-addressed).

After a successfully completed response containing a persona name, the same
classifier can recognize an
agent's deliberate question or invitation to another agent. The receiving agent
answers the shared thread without a fabricated user message. These follow-up
responses have tools disabled. Each user turn permits at most three additional
responses and no repeat responder, so agents cannot sustain a conversation loop.
Background notifications, failed or interrupted replies, and local greeting
acknowledgements do not initiate handoffs. User interruption retains priority.

Voice responses prepare the next listening buffer before classifying a handoff.
They retain up to `vad_pre_roll_ms` of recent processed microphone audio and keep
new samples arriving during classification. This prevents the next listen from
erasing the start of an utterance. Detected barge-in retains the in-progress
utterance; explicit close/cancel clears the retired listening scope. Both offline
and streaming STT require admitted speech evidence, so a noise-only VAD segment
cannot become a transcript through an RMS-only fallback.

An opt-in check for the local model's addressing decisions:

```sh
OBEY_VOICE_LIVE_ADDRESS_MODEL='<installed-model>' go test -tags=integration \
  ./pkg/voiceagent/brain -run TestLiveGroupAddressee -count=1 -v
```

## Stopped replies

A reply you stop is kept as you were given it, marked unfinished: text the
model had already sent but the conversation had not yet shown or spoken is
left out, and a stopped reply of which you were given nothing is dropped. A
reply still being delivered when you stopped it is marked unfinished even if
the model had finished generating it. The model's next request, and any
persona that answers next, receive the reply as it is kept. If the answer
had already used tools, its earlier rounds stay as the model left them: the
text it wrote before each tool call, the calls and their results, even if you
were given none of that text; only the last reply is cut to what you were
given. When the model chose to hand the request to a worker and the turn
stopped before it did, your line stays in the conversation.

The stopped turn waits for the request to end, up to five seconds, so a save
straight after it keeps the reply; this applies to Ollama as well as to
Codex, Muse Spark and Obey. A request that has not ended by then is given up
on: the turn ends, and the next line, a persona switch and an idle job
delivery go ahead without waiting for it again. Obey Voice does not record
such a request. On Codex, Muse Spark and Obey neither your line nor the part
of the reply you were given is kept, nothing the request does when it
finally ends changes the conversation, and a clear goes ahead at once. On
Ollama your line stays, and so does whatever reply Ollama itself writes when
the request ends, uncut; a clear waits up to five seconds more for it. A
stopped request that ends after you cleared the conversation is not added to
the new one, except on Ollama when it ends more than five seconds after the
clear. How long each stopped turn waited is recorded with the turn's metrics
as `stop_wait_s`.

## Repeated answers

Live Ollama replies check for a narrow replay pattern: the new answer starts
with the entire last completed answer from the same persona, at least 200
characters long. A matching prefix is held before synthesis; a fresh response
streams as soon as it diverges. Matching ignores whitespace but does not detect
paraphrases or repeated passages later in an otherwise new response.

Explicit repeat cues, requests of three words or fewer, and requests too long
for the intent check preserve the original response. Otherwise a private,
tools-free check of the latest message uses the selected model with a 30-second
deadline. Only an `unrequested` decision triggers one tools-free regeneration.
Uncertain or failed checks preserve the original output; a failed check emits
an informational diagnostic. The classifier remains model-dependent, so this
is a conservative mitigation rather than a guarantee against all repetition.

Rejected attempts never enter speech, displayed replies, or canonical history.
A second repeated attempt produces a short recovery message and a degraded
outcome. Cancellation stops recovery without speaking another line. Background
notifications, workers, internal summaries, and incomplete-answer continuations
do not use this guard. Matching replies can take longer to reach first audio
because they wait for the generation and intent check before being released.

```sh
OBEY_VOICE_LIVE_REPETITION_MODEL='<installed-model>' go test -tags=integration \
  ./pkg/voiceagent/brain -run TestLiveRepetitionIntent -count=1 -v
```

## Context budgets

`read_skill` is special: its full instructions remain in the existing transient
skill splice for the active turn, while its persisted tool result is projected.
Reading the same skill again in that turn does not add a second copy.
An instruction set that cannot fit the safe request budget causes an explicit
recovery response instead of silently omitting the tail of the skill.

Before a new turn, the pipeline checks estimated prompt size including incoming
text, in addition to its existing turn-count trigger. When compacting, voice
output says “Give me a moment to gather my notes.” once before the summary
request. A failed compact stops that incoming request and reports a degraded
response. Model requests have a final check including tool schemas, tool-call
arguments, archive recall and continuation instructions; the estimate remains
approximately four bytes per token and is not an exact model tokenizer.

Inside a live turn's tool loop, older turns are archived to make room for the
next tool round, measured the same way as that final check. When the turn's own
tool rounds leave no room for another, the next request offers no tools and
asks the model to answer from the results it has, saying what is done, what
remains and any blocker, instead of failing the turn. Ask it to continue in a
new turn; the usual compaction then applies. A request that does not fit even
without tools still fails as before. Workers compact their own context instead.
A live turn has no limit on its number of tool rounds, so this answer round, the
repeat guard (the same call with the same result three times, or the same
call five times in a row whatever it returned) and the user stopping the turn
are what end a long tool loop.

A truncated completion is marked incomplete in history. The same stream carries
a tools-disabled continuation after an attempted compact, without a spoken
recovery announcement. Trailing voice stage directions do not make a complete
sentence count as truncated. At most two continuations run. Exhaustion produces “I lost my train of
thought — can you repeat the last part?” and the pipeline marks the turn
degraded. Cancellation stops recovery without another fallback utterance.

| Setting | Default | Effect |
| --- | --- | --- |
| `continuity_projection_enabled` | `true` | Archive a note of each tool result for recall; tool results stay whole in history either way. |
| `continuity_archive_enabled` | `true` | Keep bounded in-memory archive and cap ordinary hot history at 6 to 12 user turns. |
| `continuity_soft_limit_ratio` | `0.80` | Token-estimate compact threshold; `0` disables this trigger. |
| `continuity_compact_filler` | `false` | Speak before automatic compaction. |
| `continuity_integrity_enabled` | `true` | Detect truncated completions. |
| `continuity_recovery_max` | `2` | Bounded continuation attempts; `0` preserves detection-only behavior. |
| `continuity_num_ctx_ceil` | `32768` | Opt-in adaptive context ceiling. |

The conversation window and adaptive ceiling default to `32768`. Existing
explicit settings are preserved. With an 8k floor and a larger configured
ceiling, expansion follows 8192 → 16384 → 32768 under remaining pressure after
older history is archived, or on the second continuation attempt. The expanded
size remains the session high-water mark for chat and warmup. These limits do
not imply a measured latency or hardware-memory result.

Worker integrations can call `AddDelegationNote(brief, jobID)` to use the same
projection and archive boundary. This change does not start or cancel workers.

Validation covers tool-result projection in streaming and full-response loops,
UTF-8 limits, paired session round trips, archive recall after eviction,
compaction filler/failure, continuation success/exhaustion/cancellation, and
sticky chat/warmup options. Microphone/speaker incident replay, live model
follow-up quality, RAM consumption and TTFT benchmarking require separate live
acceptance; they are not implied by these deterministic tests.

## Conversation memory and compaction display

Ollama conversations default to a 32k window with a matching 32k ceiling and
`max_history: 40` as its history setting. With the context archive on, the
turn marks above (12 and 6) and the token budget bound the window; the
80-message mark applies only with the budget trigger off.

Settings offers conversation memory from 8k to 1M. In a window above 32k the
turn marks do not apply: the conversation keeps every turn until the token
budget compacts it. The window is fitted to the conversation's model when the
conversation starts:

- A model on Ollama's MLX runner holds its whole advertised context whatever
  window is asked for, so the conversation uses that window.
- On other runners (CUDA, Vulkan, Metal or CPU through llama.cpp) the server
  sets aside memory for the window a model loads with. The configured window
  stands, lowered to the model's maximum when it asks for more.
- Native audio input keeps its 32k admission bound.

Workers use `voice_worker_num_ctx`:
the default `0` resolves the worker model's advertised window, with a 128k fallback
when metadata is absent. Positive values select an independent worker window,
including sizes above 32k. Workers compact between tool rounds at
`continuity_soft_limit_ratio` (80% by default), preserving the original task,
summarized progress and completed tool findings without replaying commands. Raw
tool evidence remains in the canonical transcript. Summary requests use the same
worker model and count toward its request/output/runtime budgets; incomplete
summaries fail without replacing the working context.

Existing explicit window settings are preserved, including saved `8192` values
from older installs. Use `obey-voice config unset voice_worker_num_ctx` to return
to automatic mode, or set a positive token count to choose your own window.
The next conversation uses the new setting. Settings → Brain →
Conversation memory offers 8k, 16k and 32k presets; selecting one writes the
conversation window and ceiling together in one atomic config update. It takes
effect in the next conversation.

The composer status row shows estimated context usage, effective window and
percentage, including session-only expansion. Usage updates during long streamed
replies and after each response, including full-response requests. The same row
shows trim, summarize and reseed progress. A `~` marks approximate counts; the
meter performs no model requests. Before the first usage event it says `waiting`
without drawing an empty bar. Providers without usage telemetry show
`Context unavailable`. Usage display remains enabled when optional truncation
detection is disabled. Narrow terminals shorten the meter; below 32 columns it
is hidden to preserve the input status.
Compaction is silent by default. `continuity_compact_filler: true` retains the
optional spoken notice.

Automatic compaction budgets its summary instruction before requesting it. If
summarization fails, complete old exchanges are archived and removed from the
working projection until the next prompt is below the soft limit. The saved
canonical transcript is preserved. The user turn then proceeds normally;
compaction cannot keep retrying against the same oversized working history.
Canceling the turn cancels compaction and clears its progress display. Explicit
`/compact` still reports a failed summary instead of silently claiming success.

`/compact model <name>` chooses the Ollama model that summarizes the current
conversation, without saving it; `/compact model` shows the one in use and
`/compact model default` returns to the setting. A conversation too long for
the compaction model is summarized by the conversation's own model.

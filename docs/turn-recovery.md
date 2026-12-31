# Turn recovery and token usage

[Back to README](../README.md)

Runtime errors are text-only. Chat shows an **Error** notice with the failing
stage and the actual error message, and Activity keeps the same details. The
notice stays in the conversation after the status changes. Desktop notices can
be selected and copied.

Failed turns preserve any reply already generated, but do not add an apology,
synthesize an error announcement, or save a fabricated assistant answer. A turn
can still be marked `completed (degraded)` so the conversation remains usable.
Narration failures and automatic worker failure/budget notifications are also
text-only; asking for job status still produces a normal spoken response.

## Ollama model outages

Ollama can remain reachable while its model worker is unavailable. An eligible
worker-exit, temporary service refusal, or connection failure gets one automatic
request retry after a short, cancellable delay. This retry shares the turn's
deadline and existing request, token, and retry budgets. Requests that already
delivered text, thinking, tool calls, or completion are not replayed. Compaction
summaries retain their existing single-attempt behavior.

If recovery fails, the conversation keeps the input and actual error. The TUI
header and desktop status retain a provider warning while microphone listening
continues. A healthy microphone, speaker, metadata response, or different model
does not establish recovery. Successful generation with the affected binding
clears the warning. Primary OpenAI-compatible speech health is tracked separately:
a Kokoro fallback can speak a reply while the primary speech provider remains
unavailable.

After checking or restarting Ollama on its host, type **`/retry`** in the TUI or
desktop composer to resume the
last eligible unanswered Ollama input. The command drains listening capture
before retrying and reuses the existing user turn in chat and saved history.
It does not append the slash command or another copy of the original input.
It is available for ordinary text and standard transcribed-voice inputs that
produced no answer, thinking, or tool effects. Partial replies, tool-using turns,
group discussions, image attachments, and native audio inputs require a new
request. New input, history clear/restore, or a changed provider/persona/prompt
invalidates the old retry. Pending retry actions are not restored after exit.

Obey Voice does not restart shared Ollama instances or switch brain providers
automatically. Raw diagnostics remain in Chat, Activity, and the existing log;
runtime errors are never spoken as persona replies.

## Other recovery and usage behavior

Ollama's private route recovery validates the complete JSON decision even when
the server reports a token-limit stop. A finished, schema-valid object is usable;
incomplete JSON, trailing content and invalid route fields remain failures. The
256-token recovery cap, retry limit and usage accounting still apply. Rejected
decisions report `json_complete` alongside completion and usage metadata without
exposing private routing content.

Typing to stop speech cancels synthesis and queued audio for that turn while
allowing its reply text to finish. This is an interrupted output, including when
typing happens before the first audio; it does not produce playback cancellation
errors. The next turn can speak normally. Actual playback failures remain errors
and mark the turn degraded.

An Ollama response stuck repeating a syllable inside an exceptionally long prose
word is stopped before it can flood chat and speech. Normal deltas, code blocks
and explicit literal-repetition requests are preserved. A repetition or output
limit stops queued speech immediately and reports the failure as text, without
automatically restarting the generation. Already displayed partial output remains
in the transcript and is marked incomplete for future model context.

For Ollama, Activity records per-request `prefill N tok · gen M tok`. Prefill
tracks the size of your new turn, not the whole transcript, and is bounded by
`ollama_num_ctx` (default `32768`). Workers have a separate window:
`voice_worker_num_ctx` defaults to `0`, which resolves the selected worker model's
advertised capacity (128k if metadata is absent). An explicit positive setting
overrides that capacity. Workers compact automatically between tool rounds at the
continuity soft limit, retaining the task and tool findings. Startup warmup sends that same `num_ctx` —
omitting it lets Ollama allocate the model's full window (262k on qwen3/kimi)
and a serve restart loop will pin a runner per spawn. `ollama_num_batch`
(default `128`) decides how much of the prompt is re-read each turn. Ollama
otherwise derives it mainly from the context window — 512 at or below 4096, 1024
above, 2048 above 32768, downgraded toward 512 if the model's predicted VRAM
will not fit — and llama.cpp keeps its last reusable checkpoint about one batch back
from the end of the prompt, so a large batch means a conversational turn reuses
almost nothing and re-reads the persona and history from scratch. On
`qwen3.8-uncensored:27b` that cost 4.3 s before every spoken word; `128` skips
89 % of the prompt instead of 14 % and cut the median first token to 864 ms
(`docs/benchmarks/B2-qwen-ttft-mechanism-2026-08-28.md`). Brand-new prompts read
slightly slower, so this trades the tail for the median. `0` restores Ollama's
own choice. `ollama_keep_alive`
(default `10m`) keeps the
model resident between turns; `ollama_think` (default `auto`) turns thinking
on for qwen3-family models so chain-of-thought is not spoken. Explicit `false`
on qwen3 dumps untagged CoT into Content, which can be spoken.

See [Configuration](configuration.md) for the matching keys.

## Speech stopped before the reply finished

Press **Ctrl+T** in the active conversation to inspect Activity. An
`interrupted: barge_in` entry means the microphone interruption detector stopped
playback; it does not prove that a person spoke. Playback leaking back into the
microphone can produce the same detector decision. Other stop/error entries help
distinguish cancellation, playback failure and a stalled turn.

The timing line keeps `interrupted`, `failed`, or `timed out` visible after
listening resumes. An unsuccessful local playback is labeled `playback stopped`,
not `playback done`. The displayed assistant text may be complete even when its
audio was interrupted.

The TUI writes low-rate lifecycle traces to its existing log, independently of
experimental work journaling:

```sh
tail -f ~/.obey/agents/voice/obey-voice/logs/native-diagnostics.log
```

Custom config roots and debug-audio runs place the log under their own directory.
`turn_trace` records capture/transcription phases, model/playback milestones,
response/session identifiers, interruption reason and terminal outcome.
A turn silenced by an explicit stop carries `speech_stop` on its
`turn_metrics` line: the first stop's source (`keystroke`, `text_submit`,
`talk_key`, `escape`, `desktop`, `narration`, `replay` or `unspecified`), how many stops
landed, whether the first came before playback began, and for a keystroke how many
runes its key message carried. A typed key is usually one rune and a paste is
flagged; several runes without the flag arrived in one terminal read (fast
typing, an input method, or input the terminal sent itself). Typed text is
never recorded.

The same log says what a turn did about background work, so "did a job start,
and which one" can be answered afterwards:

- `route.decided` is the host's decision on a turn: `kind`, `state`
  (`accepted`, `rejected` or `handled`), the `source` that chose the route
  (`phrase`, `intent`, `decision`, `router` for the persona's own call, or
  `repair`), the `job_id` once a job was accepted, and the `response_id` of the
  turn. The task and any message are left out.
- `turn_metrics` carries the turn's last decision as `route`. A turn the model
  answered with no hand-off has no `route`.
- `job_queued`, `job_started`, `job_finished`, `job_failed` and `job_aborted`
  each carry the `job_id`, the `parent_response_id` of the turn that started
  the job, and the `result_response_id` its report is saved under.

In a saved session, the line the host wrote for a routed turn, such as
"I'll work on that and report back.", has `host_line: true`, and `job_id` when
it acknowledges an accepted job. A model reply in the same words has neither.
`barge_in_decision` records the qualifying neural speech count, audibility,
startup state, speaker-gate decision and `kept_ms`, how much microphone audio the
next listen starts from. After a voice interruption outside the startup window
the next listen keeps only the interrupting speech: from the detector's onset
(at most 6 s back) plus `vad_pre_roll_ms`, and when the speech began in a pause
the pre-roll stops at the end of playback plus the tail guard (at least
100 ms is kept so the first syllable survives). A gap of up to 400 ms between
words does not move the onset. Speech heard in a pause that never tripped
(near-miss) is kept the same way; without onset evidence it keeps what arrived
after playback last stopped, less the tail guard. With
`enrolled_only` the kept speech also starts no earlier than the speaker window
that admitted the interruption, so reply echo that began the detector's run is
not kept ahead of your words. Audio buffered before that, while the reply played
or while tools ran, is dropped. With `barge_in_speakers=enrolled_only`,
automatic interruption and pause-audio retention require a healthy, fresh enrolled
match from an analysis window that began after the reply started playing; a
window that began earlier heard your question, not the interrupting sound, and is
refused as `before_playback`. The cost: no voice interruption during at least the reply's
first `speaker.live.window_ms` (1.5 s at the default). `barge_in_decision` logs
`verdict_window_after_playback_ms`, where the admitting verdict's window began
relative to the reply's playback start. Disabled, unavailable, unknown or stale recognition cannot admit playback
as a new user turn through these paths. Enable live speakers and enroll your voice
to use this policy; typed/manual interruption remains available. `anyone` retains
its permissive behavior. Older logs showing `stale_fail_open` identify the previous
fallback that allowed interruptions without a fresh speaker match. These records
contain no audio, transcript, model output or tool output.
They describe the detector's evidence, not a verified acoustic source.

The voice match cannot tell you from a persona that sounds like you. So with
`enrolled_only`, once a voice interruption passes that match, the newest 4 s of
microphone audio heard since the reply began is recognized and compared with
the words the reply has spoken. If they are the reply's own words, it keeps
talking and the check repeats while speech continues, at most every 0.4 s. Two
new words together stop it at once; a single new word must be heard in two
checks, since one misheard word is common. This works from the words alone, so
it covers any persona voice, including ones added later. It needs a recognizer
that can decode a finite span (Parakeet, Whisper and transcribe.cpp; not
`sherpa` streaming); without one, or if recognition fails or takes over 1.5 s,
the voice match decides alone. One short word spoken over a loud reply may not
be recognized: repeat it, or use the talk key. `barge_in_decision` records
`word_gate` (`new_words`, `timeout` or `error`), and `barge_in_echo_held` counts
the checks that kept a reply talking. `anyone` is not checked this way.

A voice transcript may start with the persona's own words: the persona's
sentences that played in the last 60 s are compared with it, without case or
punctuation, with number words up to twenty and the tens matched to digits
("ten" and "10"; "twenty five" and "25" do not match). Only a sentence's played
part counts when playback was cut off. Echo is a leading run of the transcript
with at least four matched words, made of runs of three or more words found
word for word in that speech (one misheard word between matches is allowed).

- When echo audio can be in the buffer (after a voice interruption, near-miss
  pause speech, or speech that stopped a handoff), the echo is removed. Two or
  more words after it are admitted as your words, or one when the word check
  above confirmed the interruption; otherwise the transcript is dropped.
- On an ordinary listen after the reply finished, a read-back such as "delete
  the feature branch" is admitted. The transcript is dropped only when it is
  entirely echo, has at least eight matched words, and covers at least two
  thirds of one spoken sentence.

Short replies never match, and quoting the persona inside a new sentence is
kept. Typed input is never checked. The log line `echo_transcript_dropped`
carries word counts only, `after_barge_in` and `kept_capture`; when the echo
followed a voice interruption and nothing else was said, the screen says the
reply was stopped by its own echo. A new or cleared conversation forgets the
spoken sentences.

Older binaries do not write these trace records; installing an update cannot
reconstruct an earlier interruption. For a suspected feedback loop, headphones
can isolate speaker playback from the microphone while investigating.

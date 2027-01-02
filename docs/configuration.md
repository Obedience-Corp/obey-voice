# Configuration

[Back to README](../README.md)

Config lives at `~/.obey/agents/voice/obey-voice/config.yaml`. Values can also be overridden with environment variables where listed.

`obey-voice config set <key> <value>` rewrites only that key's line: comments,
blank lines and key order survive, a timestamped `.bak` is kept (newest five),
and the replacement is atomic. It is the writer the TUI and the Obey Voice Mac
app both use, so three front ends cannot clobber each other's edits.

The value is read according to the key's type, which `obey-voice config schema`
publishes along with the bounds, accepted values, help text, and whether a
change needs an agent restart. A `list<string>` value is a JSON array:

```bash
obey-voice config set skills_disabled '["pdf-fill","calibre"]'
obey-voice config set skills_disabled '[]'
```

`obey-voice config unset <key>` is the way back: it removes the key's lines from
config.yaml — as surgically as `set` writes them — so the built-in default, or
the key's environment variable, applies again and `config get` reports the
value's source as `default`. Removing a key the file does not hold changes
nothing and reports `changed: false`.

Clearing a key is not the same as writing an empty value to it. `config set
stt_mode ""` stores an empty string, which pins the key; `config unset
stt_mode` removes it, so a future default change or an exported `STT_MODE` is
free to take effect.

`config schema` marks every key that accepts an empty value `allows_empty:
true`: all the text keys, plus the enums whose own default is blank
(`stt_mode`, `meeting.route.default`, `qwen_tts_mode`, …). A bool, a number, a
list, or an enum with a real default (`tts_provider`) refuses one. For the
enums, blank *is* the unset state, so writing it back returns the key to it —
a front end offering an "(App default)" choice wants `allows_empty` together
with an empty `default`.

`config schema` and `config get` never write to the install root, and never
fail on a config the loader would reject. Add `--json` to any of them for a
machine-readable payload; `config set` and `config unset` exit 0 on success, 1
when the operation fails (with an error `code` in the payload), and 2 when
called with the wrong number of arguments.

Persona **profiles** live under `~/.obey/agents/voice/obey-voice/personas/<id>/persona.yaml`.
On load, the active profile overlays `agent_name`, the persona prompt name, and per-persona TTS
(`tts.provider` + `tts.voice` → `tts_provider` and either `tts_voice` or `qwen_tts_voice`).
Each persona can use any supported TTS backend and any voice for that backend.
Prompt bodies stay in `prompts/` (see `obey-voice prompts`).

Shipped personas live in the catalog (`internal/persona/shipped/*.yaml` plus a
matching `pkg/voiceagent/prompts/defaults/persona.<id>.yaml`, with Obey's prompt
in `persona.yaml`). Adding a companion requires those two files.
**obey** is the startup persona on a fresh install. All shipped profiles inherit
the application brain and pin distinct voices: Obey / Phonon Harper,
Samantha / Phonon Juniper, Jarvis / Phonon Edwin, Veronica / Phonon Zoey,
Dylan / Phonon Fennick the Young Elf, and Santa / Kokoro `am_santa`.
**Obey (default)** loads the complete saved Obey profile; unset fields inherit
Settings. Existing profiles are preserved;
see [shipped personas](personas.md#shipped-personas) to adopt the new voices.

On every load, empty catalog slots are filled and occupied slots are left
alone. A fresh install starts on `obey`. An install that already named
`active_persona` keeps that choice. A user-authored profile at a shipped id
(`obey`, `veronica`, …) is never overwritten.

`builtin: true` in a profile is a provenance record — it marks a file this
product wrote, and it is what makes a profile undeletable. A persona you create
is never marked builtin, including one you name `obey`: a persona of your own at
a shipped id keeps its own prompt, pins and deletability, and is only activated
when you select it.

> **Upgrading:** installs that saved settings while `claude_max_session_tokens` defaulted to `60000` still carry that value in `config.yaml` and keep the silent session drops. Delete the key (or set `0`) to adopt the warn-only default. `obey-voice doctor` flags this.

| Key | Default | Environment | Description |
|-----|---------|-------------|-------------|
| `active_persona` | `obey` | `ACTIVE_PERSONA` | Default persona for new conversations: the profile id under `personas/<id>/` a start uses when none is chosen. Set by `persona use`; it does not say which persona a running conversation is speaking as. |
| `agent_name` | `Obey` | | Display name (overlaid from active persona) |
| `user_display_name` | empty | | Your name in prompts and chat labels. Empty keeps `speaker-1` and `{user_name}` as the OS login |
| `persona` | `obey` | `PERSONA` | Prompt document name for kind=persona (overlaid from active persona) |
| `compact_prompt` | *(embedded default)* | `COMPACT_PROMPT` | Prompt document name for kind=compact — the `/compact` summarize-turn instruction |
| `brain_provider` | `ollama` | `BRAIN_PROVIDER` | Brain backend: `ollama`, `claude`, `codex`, `cursor`, `grok`, `muse-spark`, `obey`, or `pi` |
| `ollama_model` | empty | `OLLAMA_MODEL` | Ollama model name. Live worker routing requires a model with tool support; a model that rejects routing tools reports a compatibility error instead of silently answering without them. |
| `cursor_model` | empty | `CURSOR_MODEL` | Model `cursor-agent` is asked for. Empty uses the CLI's own default. |
| `grok_model` | empty | `GROK_MODEL` | Model the Grok CLI is asked for. Empty uses the CLI's own default. |
| `pi_model` | empty | `PI_MODEL` | Model the pi CLI is asked for. Empty uses the CLI's own default. |
| `claude_model` | empty | `CLAUDE_MODEL` | Model the Claude CLI is asked for (`--model`), such as `sonnet`, `opus` or `haiku`. Empty uses the CLI's own default. A persona's brain model on Claude lands here. Settings → Model and the persona form list the models the installed `claude` CLI reports for its version, account and settings (it is asked without a prompt, so no model is called), plus this value when the CLI does not list it. Settings uses the list read when the app starts; the persona form asks again each time it opens. A CLI too old to list models, or one that does not answer within 3 seconds, offers only `default` and this value. |
| `ollama_embedding_model` | `builtin` | `OLLAMA_EMBEDDING_MODEL` | Model used to match each user prompt to relevant Agent Skills. `builtin` is a small one that runs inside Obey Voice; any other name is an embedding model on the Ollama server. Set empty to disable semantic routing and retain model-driven `read_skill` fallback. |
| `skills_similarity_threshold` | `0` | `SKILLS_SIMILARITY_THRESHOLD` | Minimum cosine similarity for skill candidates; applicability is confirmed before activation. `0` uses the cutoff made for the model: 0.20 for `builtin`, 0.55 for one on the Ollama server. Tune when using an embedding model with a different score distribution. |
| `ollama_host` | `http://localhost:11434` | `OLLAMA_HOST` | Ollama server URL |
| `ollama_num_ctx` | `32768` | `OLLAMA_NUM_CTX` | Talk conversation window. 32k is a real session; 8k is the old lab cap. `0` uses the server model default, which silently truncates long prompts from the top (system prompt first). Larger windows are fitted to the model; see [context continuity](context-continuity.md#conversation-memory-and-compaction-display) |
| `ollama_num_parallel` | `1` | `OLLAMA_NUM_PARALLEL` | How many requests the Ollama server runs at once for one model. Set it to the server's own `OLLAMA_NUM_PARALLEL`; Ollama runs GGUF models one request at a time unless that is set, and does not report the number to clients. When background jobs hold every slot of the model a live request needs, the live request cancels the newest job request and goes first; the job's request waits for live requests to finish and is sent again from the start, losing its partial generation and prompt cache. A job request that has already streamed output is never cancelled. Warmups never take a slot. |
| `ollama_response_tokens` | `16384` | `OLLAMA_RESPONSE_TOKENS` | What one round of a foreground Ollama reply may generate, reasoning included (Ollama counts thinking against `num_predict`). Every request, including one that offers tools, gets all that remains; each tool round starts with the full amount, and the first malformed tool-call repair in a round gets the failed request's allowance back once. Reaching it stops the reply without automatic continuation. Workers use their own budgets. |
| `voice_worker_num_ctx` | `0` | `VOICE_WORKER_NUM_CTX` | Ollama worker window: `0` uses the selected worker model's advertised capacity (128k when metadata is absent). A positive token count overrides it independently of the voice window. Workers automatically compact at `continuity_soft_limit_ratio` (default 80%). |
| `ollama_num_batch` | `128` | `OLLAMA_NUM_BATCH` | How many prompt tokens Ollama re-reads per pass. Unset, Ollama picks it mainly from the context window (512 at or below 4096, 1024 above, 2048 above 32768), downgrading toward 512 if the model's predicted VRAM will not fit — it weighs the model's memory footprint but not its architecture. Values above `ollama_num_ctx` are clamped to it at load. This is a prefix-**reuse** control, not a speed one: llama.cpp keeps its last reusable checkpoint about one batch back from the end of the prompt, so a smaller batch skips more of an unchanged conversation (14% skipped at 1024 vs 89% at 128 on `qwen3.8-uncensored:27b`, 4.4 s to 0.8 s) while reading brand-new prompts slightly slower. Models with sliding-window attention (Gemma, LFM GGUF builds; `<arch>.attention.sliding_window` in `ollama show`) follow a different rule: llama.cpp keeps only the window plus about two batches, so a prompt that changes more than two batches before its end is re-read from the start. When this key is left at its default those models are sent `512`; a value set in the config file or environment is sent as written. `0` restores Ollama's choice. See `docs/benchmarks/B2-qwen-ttft-mechanism-2026-08-28.md`. |
| `ollama_keep_alive` | `10m` | `OLLAMA_KEEP_ALIVE` | How long Ollama keeps the model resident between turns (Go duration; empty = server default). |
| `ollama_think` | `auto` | `OLLAMA_THINK` | Model thinking: `auto` and `false` disable it; `true` enables it. `low`/`medium`/`high`/`max` depend on model support. A model that rejects thinking is retried without it once, then asked without it for the rest of the conversation. Available in Settings → Brain → Thinking; applies to the next conversation. Ctrl+K only controls visibility. |
| `claude_max_session_tokens` | `0` | `CLAUDE_MAX_SESSION_TOKENS` | Opt-in fuse: caps the prompt the `claude` CLI replays on `--resume`. Past it the brain starts a fresh CLI session from recent history. `0` (default) trusts the CLI session and resumes forever — recommended for interactive use; set a cap for unattended/serve setups. |
| `claude_session_warn_tokens` | `60000` | `CLAUDE_SESSION_WARN_TOKENS` | Replayed-prompt size at which a visible warning appears (log + activity feed), once per CLI session. Nothing is dropped. `0` disables the warning. |
| `voice_tools_enabled` | `true` | `VOICE_TOOLS_ENABLED` | Local tools (`list_files` / `read_file` / `write_file` / `run_command` / `web_search` / `fetch_url` for Ollama). Default on; set `false` to disable. Switching brain provider to Ollama also re-enables when the key was dumped false. Remote `obey-voice serve` still uses `remote_tools_enabled` (default off). |
| `tool_command_timeout` | `30` (clamped 1–120) | `TOOL_COMMAND_TIMEOUT` | Maximum seconds for one local `run_command` invocation. The whole brain turn has its own timeout. |
| `image_generation` | `off` | `IMAGE_GENERATION` | The picture maker behind the `generate_image` tool: `off` or `comfyui`. Workers and personas on the direct router are always offered `generate_image`, so a model asked for a picture learns why it cannot make one: while this is `off` the tool returns an error saying picture making is off, that it needs a running ComfyUI, and the `obey-voice config set` commands that turn it on. A ComfyUI that does not answer, or a model file it lacks (named with the ComfyUI folder it belongs in), is reported the same way. With `comfyui`, the model describes the picture and picks square (1024×1024), portrait (832×1216) or landscape (1216×832), and the PNG is saved at the top of the work directory. The tool result gives the Markdown image line that attaches it. The wait has no time limit; cancelling the turn removes or interrupts only that picture's job. Strict worker budgets do not offer the tool. CLI brains (Claude, Codex, Cursor, Grok) are not affected. Obey Voice does not install ComfyUI or its models. |
| `comfyui_url` | `http://127.0.0.1:8188` | `COMFYUI_URL` | Where ComfyUI is running when `image_generation` is `comfyui`. |
| `image_workflow` | empty | `IMAGE_WORKFLOW` | A ComfyUI workflow in API format (Export (API) in ComfyUI) for `generate_image`, read on every call. String inputs equal to `{{width}}`, `{{height}}` or `{{seed}}` become those numbers and `{{prompt}}` is replaced inside any string; the graph must contain `{{prompt}}`. The first picture any output node produces is used, so a `PreviewImage` node keeps pictures out of ComfyUI's output folder. Empty uses the built-in Z-Image Turbo graph, which needs `z_image_turbo_bf16.safetensors` (diffusion_models), `qwen_3_4b.safetensors` (text_encoders) and `ae.safetensors` (vae) installed in ComfyUI. |
| `voice_work_enabled` | `false` | `VOICE_WORK_ENABLED` | Opt into the experimental conversation work inbox. Saves pending background results with the conversation; paid tiers require explicit advisory uncapped consent in Workers Settings; story-writing narration is unavailable. Restored updates remain held until explicitly resumed. Reading existing files aloud remains available. |
| `voice_work_narration` | `status_only` | `VOICE_WORK_NARRATION` | How much a spawned worker narrates itself. `status_only` stays quiet until you ask what's happening; `milestones` speaks one short line each time the worker moves from one kind of work to another (a closed fold row), gated on the mic being idle. Never one line per tool call. See [delegation](delegation.md#what-the-worker-is-doing). |
| `voice_worker_max_concurrent` | `4` (1–8) | `VOICE_WORKER_MAX_CONCURRENT` | **Legacy mode only.** The most spawned jobs that run at the same time. Jobs on different models run side by side; jobs on the same local Ollama model run one at a time, and a local job whose model would not fit in free memory waits while another job runs (an estimate that fails open). A saved value is kept as written. Tiered Workers Settings use `voice_workers.policy.concurrent_workers` instead. See [delegation](delegation.md#which-jobs-run-together). |
| `voice_worker_job_budget` | `0` (-1 to 86400) | `VOICE_WORKER_JOB_BUDGET` | Optional limit, in seconds, on how long a spawned job may run before it is stopped and you are told once. It applies to the configured worker in legacy mode and to a local tier's jobs in tiered mode (a paid tier uses its `runtime_seconds` instead), and `0`, the default, means no limit: a job runs until it finishes or you cancel it. A job a persona on a hosted backend does itself is held to it in both modes, and with `0` to 15 minutes. `-1` means no limit for either, on purpose, apart from a paid tier's `runtime_seconds`, or a hosted persona's own job held to its routed tier's, in tiered mode; `obey-voice doctor` warns about it in legacy mode for every persona on a hosted backend that does its own work. See [delegation](delegation.md#who-does-the-work). |
| `voice_worker_boundary` | `false` | `VOICE_WORKER_BOUNDARY` | **Keep jobs in the project folder.** On, a background job stays inside the directory it was launched in, or that directory's campaign root when it is inside one. Off, it can go wherever you can. Folders with keys, passwords and saved conversations are closed to it either way. Its prompt says so, and the Ollama worker's file tools and shell refuse what is closed. Settings → Workers in the terminal; a persona can have its own choice (`brain.worker_boundary`). See [delegation](delegation.md#where-a-worker-may-go). |
| `custom_agent` | `false` | `CUSTOM_AGENT` | Run an Ollama persona on its own prompt and your custom tools only; see [Custom agent](#custom-agent-custom_agent). |
| `remote_tools_enabled` | `false` | | Allow network-triggered turns from `obey-voice serve` to invoke tools; keep off unless remote clients are trusted. |
| `calibre_enabled` | `false` | `CALIBRE_ENABLED` | Opt in to Calibre library browse/search, TUI Library + picker, and `--from-library` |
| `calibre_library_path` | empty | `CALIBRE_LIBRARY_PATH` | Calibre library path (empty uses Calibre's default library) |
| `calibredb_binary` | empty | `CALIBREDB_BINARY` | `calibredb` path; empty uses PATH then macOS app bundle / `/opt/calibre` |
| `calibre_convert_binary` | empty | `CALIBRE_CONVERT_BINARY` | `ebook-convert` path used to convert MOBI/AZW-family books to EPUB |
| `calibre_prefer_format` | `epub` | `CALIBRE_PREFER_FORMAT` | Preferred book format when resolving (`epub`, `pdf`, then convertible MOBI/AZW-family formats) |
| `tts_provider` | `kokoro` | `TTS_PROVIDER` | TTS backend: `kokoro`, `qwen3-tts`, `audio8` (experimental quality preview; needs the Audio8 export under `models_dir/audio8-tts`), `openai-speech` (any OpenAI-compatible `/v1/audio/speech` server; Phonon via Ollama by default, see [OpenAI-compatible speech](openai-speech.md)), or `drama-3` (expressive speech in your registered voices; see [Drama 3 in a conversation](narration.md#drama-3-in-a-conversation)) |
| `openai_speech_runtime` | `auto` | `OPENAI_SPEECH_RUNTIME` | `auto` uses managed native Phonon for an unconfigured Linux endpoint and Ollama on macOS; `native` owns a local server; `external` preserves the configured server |
| `openai_speech_backend` | `auto` | `OPENAI_SPEECH_BACKEND` | Native Phonon device: `auto`, `cpu`, `vulkan`, `cuda`, or `metal`; startup checks the actual device |
| `openai_speech_native_binary` | empty | `OPENAI_SPEECH_NATIVE_BINARY` | Optional absolute path to a compatible native server; otherwise setup builds pinned source |
| `openai_speech_url` | `http://localhost:11434/v1` | `OPENAI_SPEECH_URL` | External speech API base URL; explicit URLs/models prevent automatic native selection |
| `openai_speech_multilingual` | `false` | `OPENAI_SPEECH_MULTILINGUAL` | Use the [full Phonon catalog](openai-speech.md#choose-the-full-phonon-catalog) on Ollama or managed native Phonon (102 named voices, noncommercial CC BY-NC 4.0) |
| `openai_speech_model` | `phonon` | `OPENAI_SPEECH_MODEL` | External server's model ID (`phonon` on Ollama). By default the managed native runtime uses pinned `gradium/phonon-31m-en` |
| `openai_speech_voice` | `default` | `OPENAI_SPEECH_VOICE` | Voice name on that server. Phonon on Ollama 0.40.11+ offers named voices after setup; `default` remains available. Settings → Voice and the Personas form list the server's catalog when it publishes one (see [Voices and personas](openai-speech.md#voices-and-personas)); a name it does not list can still be set here and stays listed in both. `obey-voice voices` lists what the server has. Persona-overridable |
| `openai_speech_api_key` | empty | `OPENAI_SPEECH_API_KEY` | Bearer token for a speech API that needs one. Ollama does not |
| `openai_speech_timeout` | `60` | `OPENAI_SPEECH_TIMEOUT` | Seconds one speech request may take before it is abandoned |
| `voice_fallback_provider` | `kokoro` | `VOICE_FALLBACK_PROVIDER` | One-sentence runtime fallback after the selected provider fails; set empty/disabled to turn it off |
| `tts_voice` | `af_heart` | `TTS_VOICE` | Kokoro voice name |
| `audio8_voice` | empty | `AUDIO8_VOICE` | Which Audio8 voice speaks. Empty uses the reference packaged with the export; otherwise a voice registered with `obey-voice voices register` (see [Audio8 voices](audio8-voices.md)). Not an enum: registered names are yours, so an unknown one is reported by the provider rather than by `config set`. Switching voices re-pays the ~1.0 s prefix prime |
| `drama3_voice` | empty | `DRAMA3_VOICE` | Which registered voice Drama 3 speaks in, for conversations and for renders without `--voice` (see [Expressive speech with Drama 3](narration.md#expressive-speech-with-drama-3)). Persona-overridable |
| `drama3_keep_minutes` | `5` | `DRAMA3_KEEP_MINUTES` | Minutes Drama 3 stays in memory after a conversation, so the next one can speak at once. It holds about 25 GB meanwhile; `0` frees it as soon as the conversation ends |
| `tts_place` | `local` | | Where Qwen speech runs: `local` (this computer) or `lan` (a `speech-serve` host — see [speech-serve.md](speech-serve.md)). Host topology, never a persona field |
| `tts_worker_url` | empty | | Speech worker address when `tts_place: lan`, e.g. `https://studio:7263`. `http://` only to loopback; never carries the token |
| `tts_worker_token` | empty | `OBEY_SPEECH_TOKEN` | Shared secret the speech worker requires. **Required** whenever `tts_place: lan` — a missing token is refused at validation, not at connect time. `config get` reports only whether it is set |
| `tts_lan_strict` | `false` | | Refuse to start a conversation when the speech worker is unreachable, instead of speaking with Kokoro here |
| `tts_lan_timeout_ms` | `200` | | Dial and handshake budget for the speech worker. It never bounds the worker's model load |
| `tts_lookahead` | `2` (1–8) | `TTS_LOOKAHEAD` | How many admitted speech segments a reply may hold ahead of the one playing. `2` is one segment playing while the next is synthesized, which is what the pipeline has always done. It is raised to the speech engine's own concurrency when that is higher; every shipped engine synthesizes one request at a time, so raising it alone buys nothing |
| `speech_speed` | `0.95` | | Playback speed |
| `output_keep_awake` | `false` | | Turn on if the first word of spoken replies is cut off. Some DACs mute their output during digital silence and take a few hundred milliseconds to unmute. When on, the player sends noise about 90 dB below full volume between replies instead of exact silence, so the device stays unmuted. It is not in recordings or the echo canceller's reference. A DAC kept unmuted may let its own faint hiss be heard. Takes effect on the next start |
| `playback_volume` | `1` | | Linear playback gain. `1` is unchanged; `0` is silent; values up to `4` boost a quiet speaker. Settings → Audio has a slider; takes effect immediately |
| `qwen_tts_binary` | empty | `QWEN_TTS_BINARY` | Empty uses the native package worker under `models_dir/qwen3-tts`; set with `qwen_tts_model` for an explicit external worker |
| `qwen_tts_model` | empty | `QWEN_TTS_MODEL` | Empty uses the native package model dir; otherwise an external worker model directory |
| `qwen_tts_model_tier` | `0.6b` | `QWEN_TTS_MODEL_TIER` | Preferred native tier (`0.6b` or `1.7b` when present) |
| `qwen_tts_native_url` | platform release | `QWEN_TTS_NATIVE_URL` / `OBEY_VOICE_QWEN_NATIVE_URL` | Empty uses the published `qwen3-tts-native` release for this OS/arch; override for custom builds |
| `qwen_tts_native_sha256` | platform release | `QWEN_TTS_NATIVE_SHA256` / `OBEY_VOICE_QWEN_NATIVE_SHA256` | Archive digest matching the default or configured URL |
| `qwen_tts_stream` | `auto` | `QWEN_TTS_STREAM` | Whether Qwen's PCM chunks are played as they arrive instead of after the whole sentence. `auto` streams only where it was measured not to break up: `tts_place: lan`, or a local package whose `backend_hint` is `cuda`. `on` / `off` force it. A worker that cannot stream ignores all three. See [Chunk playback](#chunk-playback-qwen-stage-b) |
| `qwen_tts_workers` | `1` (1–4) | `QWEN_TTS_WORKERS` | How many native Qwen worker subprocesses synthesize at once. Each one loads its own copy of the model at start, so this buys throughput with memory. Only the local native path honours it: a LAN worker's parallelism is the speech host's setting, and the managed Python path stays at one session. Above `1` it is an experiment — the default moves only when the run in [docs/benchmarks/README.md](benchmarks/README.md#qwen-worker-count-1-vs-2) clears its thresholds |
| `qwen_tts_timeout` | `120` | `QWEN_TTS_TIMEOUT` | Per-request native/external worker timeout in seconds |
| `qwen_tts_mode` | empty | `QWEN_TTS_MODE` | Product setup resolves empty to `customvoice` |
| `qwen_tts_voice` | empty | `QWEN_TTS_VOICE` | CustomVoice preset (`Vivian`, `Serena`, …) or shipped clone (`Veronica`). Empty resolves to `Veronica`. **A clone voice cannot travel to a speech worker** — its throat is a recording on this computer — so under `tts_place: lan` that computer speaks in its own voice and Obey Voice warns at conversation start and in `doctor`. Pick a preset voice for LAN speech |
| `qwen_tts_language` | empty | `QWEN_TTS_LANGUAGE` | Synthesis language; setup resolves empty to `Auto` |
| `qwen_tts_instruction` | empty | `QWEN_TTS_INSTRUCTION` | Reserved for an installable instruction-capable Qwen model tier |
| `qwen_tts_reference_audio` | empty | `QWEN_TTS_REFERENCE_AUDIO` | Authorized local reference WAV for an approved clone workflow |
| `qwen_tts_reference_text` | empty | `QWEN_TTS_REFERENCE_TEXT` | Transcript required by the approved clone workflow |
| `qwen_tts_consent` | `false` | `QWEN_TTS_CONSENT` | Explicit consent/authorization gate for reference voice use |
| `output_device` | empty | `OUTPUT_DEVICE` | Playback device name; empty follows the system default |
| `stt_provider` | `sherpa-parakeet` | `STT_PROVIDER` | STT backend: `sherpa-parakeet` (NVIDIA Parakeet TDT — default; the best in-process option, and the most accurate), `sherpa` (Whisper), `sherpa-streaming`, `sherpa-offline`, `whispercpp`, or `transcribecpp` (optional; see below) |
| `input_device` | empty | `INPUT_DEVICE` | Capture device name; empty follows the system default |
| `stt_mode` | empty | `STT_MODE` | STT mode for the preferred provider+mode schema: `offline` or `streaming` for `sherpa`, `offline` for `parakeet`, `cli` for `whispercpp`, `offline` for `transcribecpp` |
| `sherpa_streaming_model` | `en-2023-06-26` | `SHERPA_STREAMING_MODEL` | sherpa-onnx streaming model |
| `whisper_model` | `small` | `WHISPER_MODEL` | sherpa-onnx Whisper model size |
| `parakeet_model` | `tdt-0.6b-v2` | `PARAKEET_MODEL` | Parakeet model for `sherpa-parakeet`: `tdt-0.6b-v2` (English), `tdt-0.6b-v3` (25 languages), `tdt-110m` (small, fast) |
| `whisper_quantized` | `true` | | Prefer quantized Whisper models |
| `whispercpp_binary` | `whisper-cli` | `WHISPERCPP_BINARY` | whisper.cpp CLI executable |
| `whispercpp_model` | `base.en` | `WHISPERCPP_MODEL` | Downloadable whisper.cpp model name |
| `whispercpp_model_path` | `~/.cache/obey-voice/models/whispercpp/ggml-base.en.bin` | `WHISPERCPP_MODEL_PATH` | whisper.cpp model path |
| `transcribecpp_binary` | `transcribe-cli` | `TRANSCRIBECPP_BINARY` | transcribe.cpp CLI executable. A path is used as given; a bare name is looked up on `PATH`, then in the copy `models ensure` manages |
| `transcribecpp_model` | `parakeet-tdt-0.6b-v2` | `TRANSCRIBECPP_MODEL` | GGUF the `transcribecpp` provider loads. This is upstream's full model slug, so it is spelled longer than `parakeet_model`'s `tdt-0.6b-v2` — not a typo |
| `stt_custom_words` | *(empty)* | | Names and jargon the transcriber restores after decoding: `Samantha`; `Claude=clawed,cloud` names misheard forms that map to it exactly; `Ollama!` also catches near-misses when the word is rare (five or more letters and not an everyday word). Config file only, e.g. `["Samantha", "Claude=clawed,cloud", "Ollama!"]`. See [Custom words](#custom-words) |
| `stt_custom_words_from_personas` | `true` | | Adds every persona's display name to the custom words; rare names also catch near-misses |
| `stt_word_correction_threshold` | `0.12` | | Fuzzy acceptance score, 0.01–0.45; lower is stricter. Raise it only after `obey-voice stt audit` shows no wrong replacements |
| `stt_filler_removal` | `false` | | Drops um, uh and hmm from final transcripts before they are written down or answered. Answers such as `uh-huh` stay, and a lone `Hmm.` stays. See [Fillers and numbers](#fillers-and-numbers) |
| `stt_numbers` | `false` | | Writes spoken numbers as digits where a reader would: `thirty five` → 35, `five percent` → 5%, `twenty thousand dollars` → $20,000, `twenty twenty two` → 2022. Small counts stay words |
| `stt_postprocess_enabled` | `false` | | Runs a language model over each final transcript after the deterministic corrections. See [Post-processing model](#post-processing-model) |
| `stt_postprocess_provider` | `ollama` | | Provider for that model: any registered brain provider, independent of `brain_provider` |
| `stt_postprocess_model` | *(empty)* | | Model on that provider. Empty uses the provider's configured model (`ollama_model`, `grok_model`, `claude_model`, `cursor_model`); a small local model such as `qwen3.5:0.8b` answers fastest. With `stt_postprocess_provider: claude`, an empty value runs every final transcript on `claude_model`, so set this to pin a cheaper Claude model |
| `stt_postprocess_mode` | `patch` | | `patch` confirms near-miss names the custom words found, a few tokens per call and no call when there is nothing to ask; `rewrite` cleans the whole line under fidelity guards |
| `stt_postprocess_timeout_ms` | `1000` | | Deadline per call; on timeout the transcript goes on without the model and the timeout is counted |
| `stt_postprocess_keep_alive` | *(empty)* | | Ollama residency for this model, e.g. `10m` or `-1`; empty follows `ollama_keep_alive` |
| `stt_postprocess_candidate_threshold` | `0.45` | | Upper fuzzy score for a phrase to be offered to the model as a possible name in patch mode |
| `vad_enabled` | `true` | | Enable voice activity detection |
| `vad_silence_duration` | `1.2` | | Seconds of silence before ending speech (raise to stop being cut off) |
| `vad_threshold` | `0.6` | `VAD_THRESHOLD` | Speech-detection confidence (raise to ignore background noise) |
| `vad_min_speech_duration` | `0.1` | `VAD_MIN_SPEECH_DURATION` | Minimum speech length in seconds; keeps brief yes/no replies while audible-speech and noise checks still apply |
| `voice_frontend_enabled` | `false` | `VOICE_FRONTEND_ENABLED` | Local AEC/NS/AGC on mic input (off by default: the noise suppressor currently over-suppresses normal-volume speech; enable only with barge-in) |
| `talk_hotkey_enabled` | `true` | `TALK_HOTKEY_ENABLED` | A system-wide key that starts and ends one spoken turn from whatever app has focus. macOS (Carbon) and Windows (`RegisterHotKey`) register the combo themselves; everywhere else the conversation opens a private local endpoint and you bind your own shortcut tool to `obey-voice talk down` / `up` / `press`. The endpoint opens on every OS. `Ctrl+L` remains the mute |
| `talk_hotkey_mode` | `hold` | `TALK_HOTKEY_MODE` | How a press maps onto a turn: `hold` (press to talk, release to send), `toggle` (tap to start, tap to send), or `automatic` (a tap toggles, a press longer than 300 ms behaves as a hold) |
| `talk_hotkey` | *(empty — platform default)* | `TALK_HOTKEY` | The combo itself, e.g. `alt+space`, `ctrl+alt+t`, `f13`. Modifier names: `ctrl`/`control`, `alt`/`option`/`opt`, `shift`, `cmd`/`command`/`super` (glyphs work too). Needs at least one of ctrl, alt or cmd, or a bare function key — `shift` alone would swallow a typed character. Empty means the platform default: `ctrl+space` on macOS (the Obey Voice Mac app's key), `ctrl+alt+space` on Windows (where Ctrl+Space switches input methods and Alt+Space is the window menu). It is not used on Linux, where the key is whatever you bind to `obey-voice talk`. Also a row in Settings → Tools. A combo another app already owns is reported in the conversation, and `Ctrl+L` still works |
| `background_notifications` | `true` | | For a product's background assistant (`background run`): show a desktop notification when a piece of background work starts and ends, and when the assistant cannot start. Uses `notify-send` on Linux and `osascript` on macOS; does nothing where neither exists |
| `name_summon_enabled` | `false` | `NAME_SUMMON_ENABLED` | With the microphone open, only a finalized turn that **starts** with the agent's name is answered; everything else is dropped before the model sees it. The name is `agent_name`, its first word when the name has several (`Uncle Fu` also answers to `Uncle`), or any `name_summon_aliases` entry, matched case-insensitively and whole-word, optionally after one filler (`hey`, `ok`, `okay`, `hi`, `hello`, `yo`). The talk key always bypasses it and `Ctrl+L` mute keeps it deaf. Requires `voice_frontend` to be `nlms` or `webrtc`: with no echo cancellation the agent hears its own name in its own playback and summons itself, so `obey-voice doctor` reports an error, the Settings toggle refuses, and a conversation started that way runs without the gate. Applies to the next conversation |
| `name_summon_aliases` | *(empty)* | | Extra wake words beyond `agent_name` and its first word, e.g. `["computer"]`. Config file only — Settings has no row for a list. Same matching rules as the name itself |
| `tui_mouse_enabled` | `false` | `TUI_MOUSE_ENABLED` | Claim the mouse so the wheel/trackpad is routed to the transcript viewport. Off by default so the terminal keeps click-drag selection and copy; turning it on means selecting needs a modifier (option/fn/shift). Either way `Page Up`/`Page Down` scroll, and with it off the wheel scrolls whenever the composer is empty. Applies on next enter/leave of conversation (Settings → Tools toggle or re-entry); no full process restart required for the TUI claim |
| `tui_vim_enabled` | `false` | `TUI_VIM_ENABLED` | Start each new TUI conversation with modal Vim editing, in NORMAL mode. `/vim` still toggles it for the current conversation. Also a row in Settings → Tools (Vim input). Applies to the next conversation |
| `agent_name` | `Obey` | | Display name |
| `persona` | `obey` | `PERSONA` | Prompt document name for the interactive persona |
| `prompts_dir` | empty | `PROMPTS_DIR` | Prompt document directory; defaults to `~/.obey/agents/voice/obey-voice/prompts` when unset |
| `skills_enabled` | `true` | `SKILLS_ENABLED` | Agent Skills (`SKILL.md`) discovery for Ollama. Default on; set `false` to disable. Discovers working-directory/project/workspace skill frontmatter into the system prompt; not a pre-activation sandbox. Claude/Grok already discover skills via their CLIs. |
| `skills_folder_only` | `false` | `SKILLS_FOLDER_ONLY` | Read skills from `skills_dir` (or its default) alone, and not from `.agents/skills` in the working directory or its nearest ancestor, so the assistant knows the same skills wherever it is started. |
| `skills_dir` | empty | `SKILLS_DIR` | Extra Obey Voice skills root (after working-directory/project/workspace dirs); defaults to `~/.obey/agents/voice/obey-voice/skills` when unset. |
| `work_dir` | empty | `OBEY_VOICE_WORK_DIR` | Directory the agent's file and shell tools start in. **A default, not a sandbox** — a tool may still reach an absolute path outside it. A product built on Obey Voice can ship a folder of its own as this default, which is created the first time it is needed; a folder you set yourself is never created for you. Empty uses the directory Obey Voice was launched from; the binary's own folder, `/`, and any path that is not an existing directory fall back to your home folder. `obey-voice serve --work-dir DIR` overrides it for one process, and an override that is not an existing directory is a startup error rather than a silent fallback. The bare `WORK_DIR` is still honored for compatibility but `OBEY_VOICE_WORK_DIR` wins when both are set — see [Where the working directory came from](#where-the-working-directory-came-from). |
| `models_dir` | `~/.cache/obey-voice/models` | `MODELS_DIR` | Model download directory |
| `language` | `en-US` | | Recognition language |
| `max_history` | `40` | | Cap on the history sent to the model. On Ollama it counts your turns (12 at most, and none in a window above 32k), and counts messages only when the token budget trigger is off; see [context continuity](context-continuity.md) |
| `listen_timeout` | `10` | | Listen timeout in seconds |
| `phrase_time_limit` | `30` | | Maximum phrase length in seconds |

In Settings → STT, choose the recognizer and its model. Parakeet offers
**English — Parakeet v2 (600M)**, **Multilingual (25 languages) — Parakeet v3 (600M)**,
and **English — Parakeet small (110M)**. The English default remains v2.
The desktop's **Save and install**, or selecting a model in the terminal,
downloads the selected STT assets and enabled voice activity detector through
the shared installer. Existing verified files are reused. Progress, cancellation,
and **Install / repair selected model** for retries are available in STT settings;
changes apply to a new conversation. Whisper.cpp requires its executable to be
installed separately; choosing its managed model clears the previous model-file
override. If `WHISPERCPP_MODEL_PATH` selects an external file, STT settings show
that file and disable managed model selection and installation until the variable
is unset. Whisper model suggestions are listed, while custom supported names
remain accepted.

## Seeded prompt files

On startup Obey Voice copies the shipped prompt documents into `prompts_dir`
as `<kind>/<name>.yaml`, so you have a real file to edit. A file there takes
precedence over the built-in text.

- A missing file is written.
- A file that is byte-for-byte a copy this product wrote earlier is replaced
  with the current shipped text when an upgrade changes it. Copies from before
  this check existed are recognised too.
- Any other file, including one you changed by a single character, a file with
  a name the product does not ship, and a symlink, is never touched.

`prompts_dir/.seeded.json` records what was last written at each path. If it
is lost, only copies of versions built into the binary are recognised. To get
the shipped text back after editing a file, delete the file; it is rewritten on
the next start.

## Where the working directory came from

The agent's working directory decides where every file tool, shell tool and
`camp` call lands — and therefore which campaign workspace it acts on. It is
resolved in one order, and the layer that won is reported everywhere the
directory is:

1. `--work-dir DIR` (serve; a path that does not exist is a startup error)
2. `OBEY_VOICE_WORK_DIR`, else the legacy bare `WORK_DIR` (both reach the same
   setting; the prefixed name wins when both are set)
3. `work_dir` in config.yaml
4. the directory Obey Voice was launched from
5. your home directory, then the temp directory, when none of the above is a
   usable directory

**The environment outranks config.yaml.** Values are layered env-over-file, so
pinning `work_dir` in config.yaml does *not* protect you from a stray
`WORK_DIR` — with `work_dir: /tmp/A` in the file and `WORK_DIR=/tmp/B`
exported, the agent works in `/tmp/B`. That is why the source is reported
rather than assumed:

```
$ WORK_DIR=/tmp/B obey-voice paths
  Work dir           /tmp/B
  Work dir source    env (the WORK_DIR environment variable)
```

Steps 2 and 5 are the silent ones: config.yaml shows nothing, and a generic
`WORK_DIR` exported by a shell profile or an `.envrc` for its own purposes
moves the agent for every launch. So they are reported by name:

```bash
obey-voice paths          # Work dir source + Campaign rows (--json: work_dir_source, campaign)
obey-voice doctor         # work-dir-source: WARN for an env var or a fallback,
                          #   naming the variable — including the one whose bad
                          #   path caused the fallback
obey-voice config get work_dir --json   # source: env when a bound variable decides it
obey-voice serve          # Work dir / Campaign lines on the banner (--banner-json: same fields)
```

The campaign is detected by walking up from the working directory to the first
`.campaign/campaign.yaml` and reading its `name` and `id`. Nothing is executed
to learn it — the file read is the detection — and the same line is injected
into the model's grounding block, so the agent states which workspace it is in
rather than assuming:

```
- Working directory: /Users/you/Dev/My_Tools
- Campaign: My_Tools (root: /Users/you/Dev/My_Tools)
```

The block also says what an `@path` typed in the chat box is relative to: the
campaign root of the conversation's starting directory, or that directory
outside a campaign. It is the same root the composer completes `@` against, so
`@projects/app/` means one place whichever persona answers. The wording is the
`path-mentions` prompt document (`prompts/system/path-mentions.yaml`), with the
root supplied as `{mention_root}`.

With `environment_context_enabled: false` the block is not sent, so nothing
tells the model what a relative `@path` means. In that case the composer
inserts the full path instead: the list still shows `@projects/app/`, and Tab
writes `@/Users/you/Dev/My_Tools/projects/app/`. A path typed out by hand is
sent as typed.

### The environment block

Every provider's system prompt carries the same `Environment:` block right
after the persona: user, working directory, campaign, hostname and OS, then the
model the brain runs on, today's date, and one sentence telling the model that
its own knowledge stops at its training cutoff and that these facts win over
what it remembers. On Ollama it also lists the chat models installed on the
server:

```
- Running on: muse-glimmer:30b-mlx via ollama
- Installed local models: hf.co/The-freezer/Muse-Glimmer-30B-Abli…, smollm2:135m, huihui_ai/gemma-4-abliterated:12b, …, and 12 more
- Today's date: Monday, 16 November 2026
- Your built-in knowledge stops at your training cutoff, so trust today's date and the installed models listed here over what you remember, and for anything newer than your training say you may be out of date instead of presenting old information as current.
```

- The block sits near the start of the prompt, so it is kept byte-identical
  from turn to turn to keep the server's prompt cache warm. The date has day
  granularity, so the cache goes cold at most once, at midnight.
- The installed list comes from the `/api/tags` response the brain already reads
  when it starts. It is read once per brain and never refreshed mid-conversation,
  so a model pulled during a chat shows up in the next session. Models whose
  reported capabilities exclude chat (embedding, speech) are left out. The list
  is ordered newest first, then by name, capped at 20 names of at most 40
  characters, with "and N more" for the rest. With 36 models installed, the
  new lines measured 321 prompt tokens on `muse-glimmer:30b-mlx`: about 1.8 s
  of a cold prompt read at 180 tokens/s, and nothing on turns that hit the
  cache.
- Workers get the date and their own model, but not the installed list.
- `environment_context_enabled: false` removes the whole block, including the
  `@path` line.
- Apart from the `@path` line, the block is built in code, not from a prompt
  document, so no other file under `prompts/` can override it.

An embedder that passes its own `voiceagent.Options.Env` controls these lines
too: `Location` sets the zone the date is reckoned in, `OmitDate` and
`OmitBrain` drop those lines, and `Models` is the installed list. Once an Env is
supplied, the host's installed models are never listed: a server answering for
someone else must not reveal what the host has installed just because a field
was left empty.

## Qwen persona voices

When creating a persona with `tts_provider: qwen3-tts`, an explicit
`qwen_tts_voice` is preserved. An unset Qwen voice inherits the provider default;
the Kokoro `tts_voice` value is not copied into the new profile. Older configs
that stored a recognized Qwen preset or shipped clone in `tts_voice` still copy
that selection.

Older versions could save a Qwen persona with a Kokoro voice such as `af_heart`
or `af_sky`. That saved voice overrides `qwen_tts_voice`, so changing the global
setting alone does not repair the persona. Existing profiles are kept intact.
To repair one, replace `my-persona` below with its ID and select a Qwen voice:

```bash
obey-voice persona edit my-persona --tts-provider qwen3-tts --voice Ryan
```

Alternatively, `obey-voice persona edit my-persona --voice ""` clears its saved
voice so it inherits `qwen_tts_voice` again. Ensure that global setting is empty
or a valid Qwen voice, then start a new conversation.

## Chunk playback (Qwen Stage B)

A Stage B `qwen3-tts-worker` emits PCM while it is still synthesizing, one
numbered `pcm_meta` chunk at a time, instead of one blob at the end. When Obey
Voice plays those chunks as they arrive, a reply starts speaking on the first
chunk rather than on the finished sentence.

That is only safe where synthesis runs **faster than realtime**. Streaming
changes when the first sample arrives; it does not change how fast samples are
produced. If the engine produces audio more slowly than the speaker consumes
it, the player drains the buffer and the sentence breaks up mid-word — which is
worse than waiting, because a whole-utterance segment never runs dry.

Measured 2026-08-27 (`qwen3-tts-native` `docs/latency/stage_b_streaming_2026-08-27.json`,
0.6b, multi-sentence fixture, 15 runs each):

| Backend | TTFA p50 | RTF | Underruns | Gate |
|---------|----------|-----|-----------|------|
| CUDA (RTX 5060 Ti) | 435 ms | 0.55 | 0 | pass |
| Metal (M4 Max) | 1295 ms | 1.66 | 120 | **fail** |

Metal's RTF gets *worse* when streaming (1.40 whole-utterance → 1.66), and the
pre-buffer that would prevent its dropouts is 15.6 s on a 23 s reply — so the
effective time to first audio would be ~16 s, not the 1.3 s the TTFA column
suggests. `auto` therefore streams over `tts_place: lan` (the CUDA offload
target this exists for) and on a local package whose install manifest reports
`backend_hint: cuda`, and keeps whole sentences everywhere else, including any
backend nobody has measured.

`doctor` prints the decision as the `qwen3-tts-streaming` row. If a reply does
break up, the turn's metrics count it (`Underruns`, per segment and per turn)
and the session says so once — set `qwen_tts_stream: off` to go back to whole
sentences.

Two things worth knowing about a **local CUDA** package: Obey Voice does not
set `QWEN3_TTS_BACKEND`, and the worker's own auto backend selection does not
always reach the fast all-CUDA placement (~3.5× slower when it misses; see
`docs/benchmarks/F8-qwen-tts-cuda-2026-08-27.json`). The worker inherits the
environment Obey Voice was started in, so exporting `QWEN3_TTS_BACKEND=cuda`
before launching is what makes the measured numbers the ones you get.

### Measuring it here (E9 follow-up)

The numbers above are the worker's, measured in `qwen3-tts-native`'s own
harness. The product number is the full turn, and it is measured with the
existing bench, not a new one: run `just bench` against a conversation fixture
twice on the same machine and the same worker — once with `qwen_tts_stream:
off` and once with `on` — and compare `PlaybackStartElapsed`, which is the
listener's actual wait, plus per-segment `RealtimeFactor` and `Underruns` from
the turn metrics. A `PlaybackStartElapsed` that does not move means STT and the
brain dominate and the TTS win is invisible; any non-zero `Underruns` on the
streamed run means that machine must not stream, whatever its TTFA says. The
two-machine Topology B run (host here, CUDA worker over `speech-serve`) is the
one that exercises the LAN default and needs both computers.

## Custom words

Speech-to-text spells names and jargon the way its training data did: a
persona called Veronica comes back as "veronika", Ollama as "olama", a product
name as two words. The correction runs after decoding, in the STT layer, on
every path that produces a final transcript — the conversation, meetings, the
remote pipeline and the benchmark — and it is deterministic: no model, no
network, well under a millisecond.

Terms come from `stt_custom_words` and, with `stt_custom_words_from_personas`
on (the default), from every persona's display name. Each term matches its own
spelling exactly however it was split, hyphenated or cased ("sam antha",
"obey voice"), and each alias maps a misheard form to it exactly:

```yaml
stt_custom_words:
  - Samantha
  - Claude=clawed,cloud
  - obey-voice
  - Ollama!
```

A trailing `!` opts a term into fuzzy matching, which also catches spellings
that were never listed. It is honored only for rare words — at least five
letters and not an everyday English word or common name — because replacing
real words is how a matcher turns "worked" into a product name. Persona names
get the same treatment automatically: Samantha and Veronica catch near-misses;
Santa and Joker match exactly. Fuzzy replacement never touches a span made only
of everyday words, and `stt_word_correction_threshold` (default `0.12`) sets
how close a near-miss must be.

Before trusting a term, replay it over what you have already said:

```bash
obey-voice stt audit                      # saved conversations and meeting bundles
obey-voice stt audit --terms 'Kokoro!'    # try an addition without editing config
obey-voice stt audit --threshold 0.2 --json
```

The audit lists every replacement it would make as phrase → term × count with
an example line, plus the near misses it would leave alone. A phrase that
should not change is a term to remove, to alias exactly, or to drop the `!`
from. The word list behind the rare-word rule is derived from SCOWL; its
notice ships with the binary's source under
`pkg/voiceagent/stt/correct/SCOWL-COPYRIGHT.txt`.

## Fillers and numbers

Two further stages run in the same place as custom words, each behind its own
key and off by default. They exist for meeting notes: the model you talk to
tolerates "um" and "thirty five" perfectly well, but a transcript you read back
does not.

`stt_filler_removal` drops hesitation sounds — um, uh, uhm, hmm and their
stretched spellings — and tidies what they leave behind: "Um, yeah, I think"
becomes "Yeah, I think", "and, uh, we'll go" becomes "and we'll go". A word
said three or more times in a row keeps one copy. Answers such as "uh-huh" and
"mm-hmm" stay, "oh" and "ah" stay because they carry meaning, and "like" is
never touched. A transcript is never emptied: a lone "Hmm." stays.

`stt_numbers` writes numbers the way a reader would and leaves the rest as
words. Compounds become digits ("thirty five" → 35), so do values of ten and
above, decimals ("three point five" → 3.5), years ("twenty twenty two" → 2022,
"nineteen ninety nine" → 1999), ordinals from the tenth ("twenty first" → 21st),
and any percentage or amount of money ("five percent" → 5%, "twenty thousand
dollars" → $20,000, "six million dollars" → $6 million). Small counts stay words
("two years", "one thing"), and a run that does not read as one number is left
alone ("one seventy to one ninety", "two three four", "a few hundred").

See what either stage would do before turning it on:

```bash
obey-voice stt audit --fillers --numbers          # over saved conversations and meetings
obey-voice stt preview --fillers --numbers --diff # the latest meeting, changed lines only
obey-voice stt preview --fillers --numbers        # the latest meeting, rendered as meeting.md
```

## Post-processing model

An optional language model runs after the deterministic corrections, off by
default. It has its own provider and model keys, so changing the conversation's
brain never changes it, and its own editable instruction documents. It fails
open: a timeout, a transport error or a reply that fails a guard keeps the
transcript as it was, and every such event is counted.

**Patch mode** (the default, for the talk loop) asks one question: of the
near-miss names the custom words stage found but did not apply, which did the
speaker mean? The model receives the transcript and the candidates, answers
with a JSON substitution list, and only a substitution whose span and name
were both offered is applied. When there are no candidates, which is nearly
every turn, the model is not called at all.

**Rewrite mode** (for stored transcripts) asks for a full cleanup: punctuation,
casing, mis-heard names, spoken numbers, fillers and self-corrections. Lines
are numbered; a reply that drops or merges lines keeps the whole window raw,
and a line is kept raw when it changes length by more than half, shares fewer
than half its words with the original, or gains more than one word that was
not spoken (digits and known names excepted): that is writing, not cleaning. Small
local models do less here than the deterministic stages: measured on real
meetings, a 3B model removed 11 of 26 fillers and converted 1 of 46 numbers
that `stt_filler_removal` and `stt_numbers` handle for free.

```yaml
stt_postprocess_enabled: true
stt_postprocess_provider: ollama
stt_postprocess_model: qwen3.5:0.8b   # empty means ollama_model
stt_postprocess_mode: patch
stt_postprocess_timeout_ms: 1000
```

If the model is not pulled, the stage does not run and `obey-voice stt audit
--model` says which `ollama pull` to run. Thinking is turned off for this
model's requests regardless of `ollama_think`, and Ollama is asked to load the
model as soon as the stage is built, off the critical path, so the first
transcript that needs it does not pay the load inside its deadline.

The instructions are prompt documents of kind `postprocess`, seeded to
`prompts/postprocess/patch.yaml` and `prompts/postprocess/rewrite.yaml` on
first start. Edit the file; the next turn uses it. `{known_names}` is filled
with the persona names and custom words, and the transcript is always the user
message, never part of the instruction, so a transcript cannot rewrite it.
`obey-voice prompts show postprocess` prints the one in use.

Try it before turning it on, on what you have already said:

```bash
obey-voice stt audit --model --sessions                          # patch over saved conversations
obey-voice stt audit --model --model-name qwen3:8b               # try another model on the provider
obey-voice stt preview --model --mode rewrite --diff              # rewrite the latest meeting, changed lines only
obey-voice stt audit --model --mode rewrite --sample 40           # rewrite 40 utterances, with the guard counts
```

Both commands report the model's counters: calls, turns skipped for want of
candidates, timeouts, substitutions applied and rejected, lines changed and
lines kept raw. Off the loop a rewrite run gets a 120 s deadline per window
unless `--timeout-ms` says otherwise. Read the counters before turning the
stage on: on one machine's saved transcripts an 8B general model confirmed two
of three false candidates in patch mode, and in rewrite mode fixed stutters and
casing the deterministic stages cannot, while inventing one sentence subject
the guard now catches.

## transcribe.cpp (optional STT)

`stt_provider: transcribecpp` runs the same NVIDIA Parakeet TDT 0.6B v2 weights as
the default, but as a GGUF through the external [transcribe.cpp](https://github.com/handy-computer/transcribe.cpp)
CLI, which puts them on a GPU (Metal or CUDA) instead of CPU ONNX. It is opt-in: the
default stays `sherpa-parakeet`, and nothing downloads or checks the GGUF until
you select the provider. Utterance-final only — there is no streaming mode.

**It requires a GPU and refuses to run without one.** Measured on the same
weights, transcribe.cpp on Metal decodes 3.1x faster than the default, but on CPU
it is *slower* than the default. `--backend auto` would fall back to CPU silently,
so obey-voice probes `transcribe-cli --list-devices` at startup and fails with an
error naming the remedy if no GPU lane is listed. On a CPU-only machine, stay on
`sherpa-parakeet`.

Two things are needed: the `transcribe-cli` executable and the GGUF. On Apple
Silicon `obey-voice models ensure` installs both — it fetches a pinned
transcribe.cpp **0.2.2** CLI build alongside the weights, so there is nothing to
compile. Upstream publishes no Homebrew formula and its release tarballs carry
only the shared libraries (the CLI is a `cmake` `examples/` target), which is why
the build is vendored rather than pointed at.

On every other platform the CLI is not bundled yet. Build
[transcribe.cpp](https://github.com/handy-computer/transcribe.cpp) v0.2.2 from
source and set `transcribecpp_binary` to the resulting `transcribe-cli`;
`models ensure` still fetches the GGUF. `doctor` says which of the two cases you
are in.

The binary is resolved in that order of authority: an explicit
`transcribecpp_binary` path wins, then `transcribe-cli` on `PATH`, then the
managed copy under `<models_dir>/transcribecpp/bin/`. Managed comes last, so
installing your own CLI keeps overriding the vendored one. The binary, the GGUF
and the GPU lane are all checked at startup and by `obey-voice doctor`, which
reports them as `transcribecpp-binary`.

The GGUF weights are Parakeet TDT 0.6B v2, licensed **CC BY 4.0** and
redistributed as GGUF by
[handy-computer/parakeet-tdt-0.6b-v2-gguf](https://huggingface.co/handy-computer/parakeet-tdt-0.6b-v2-gguf);
the transcribe.cpp runtime and its vendored CLI build are **MIT**. `models
ensure` and `models status` print both attributions alongside the assets. The
licenses cover what you download, not this project.

Each utterance is one short-lived CLI process with its own model load, so the
per-utterance cost includes loading the GGUF — the win measured in the A/B is
compute, not end-to-end warm latency.

## Sortformer meeting diarizer (optional)

`speaker.meeting.diarizer` picks the engine behind the **offline meeting review
pass** — the timeline meeting speaker labels are read from.

| Value | What runs |
|---|---|
| `sherpa` (default) | Managed pyannote segmentation 3.0 + NeMo TitaNet, in process. Every install gets this |
| `sortformer` | NVIDIA Streaming Sortformer through the same transcribe.cpp CLI as above (`transcribecpp_binary`), plus a managed 139 MB GGUF |

It is opt-in, and independent of `stt_provider`: either engine pairs with any
recognizer, and unlike the STT provider it does **not** require a GPU — Sortformer
on CPU still beats the sherpa review path it replaces. Live labels, embeddings
and enrolled names stay on the sherpa path either way.

`models ensure` plans that GGUF only when all three of these hold: `speaker.enabled`
is on, meeting diarization is on (`speaker.meeting.enabled`, **Settings → Meeting →
Speaker diarization**), and this key is `sortformer`. With any of them off nothing
downloads and nothing is checked — doctor and the settings row stay quiet about
weights that the plan would not fetch. (Weights already downloaded keep their claim
even when meetings are switched off, so `models clean` will not offer to delete
them.)

Set it in **Settings → Meeting → Diarization engine**, or in the config file. An
unrecognised value is a config error, not a silent fall back. `obey-voice doctor`
reports the CLI and the weights as `sortformer-diarizer`, and adds a
`sortformer-expected-speakers` warning when a count is configured that this
engine cannot use: Sortformer has no speaker-count input and resolves up to four
speakers on its own, so `speaker.meeting.num_speakers` has no effect while it is
selected (switch back to `sherpa` and the count applies again).

What it changes about a meeting — and what it deliberately does not — is in
[meetings.md](meetings.md). The weights are under the **NVIDIA Open Model
License** (the runtime and CLI stay MIT), and `models ensure` / `models status`
print that attribution with the asset. Measured against the sherpa path in
[`benchmarks/T3-diar-ab-sortformer-2026-08-26.json`](benchmarks/T3-diar-ab-sortformer-2026-08-26.json).

## Agent Skills (Ollama)

With `skills_enabled=true` (the product default unless explicitly disabled), the
Ollama provider discovers Agent Skills via the
cross-client **`.agents/skills`** convention
([agentskills.io](https://agentskills.io/client-implementation/adding-skills-support))
— **working directory and project/workspace** — plus Obey Voice's own skills root:

1. `<cwd>/.agents/skills/*/SKILL.md` — project skills (shared with Codex, VS Code, camp, …)
2. `<nearest ancestor>/.agents/skills/*/SKILL.md` — workspace/project-root skills
3. `skills_dir` (default `~/.obey/agents/voice/obey-voice/skills`) — Obey Voice-only
4. Embedded `obey-voice` skill — app and persona configuration guidance

With `skills_folder_only=true`, 1 and 2 are skipped and only the skills root
(and the embedded skill) is read.

Shared global `~/.agents/skills` is not imported automatically. Ancestor
discovery stops before the home directory, and launching from home does not
activate its global skill collection. To deliberately include a shared folder,
set `skills_dir` to that folder. Individual project skill symlinks remain
supported.

The shipped skill is available without a checkout or a skill installation. It
explains the installed CLI's persona/config commands and requires reading back
saved changes. Filesystem skills named `obey-voice` override this fallback for
Ollama. Native-tool providers receive the shipped configuration instructions
directly in their app context. `skills_enabled=false` or disabling `obey-voice`
removes those detailed instructions; basic knowledge of the hosting app remains.
Ask the assistant to create a persona or change its voice; it can inspect the
CLI and perform requested changes through its worker/tools.

Ollama does **not** scan `.claude/skills`; the Claude Code provider owns that
path, and dual-scanning would duplicate skills when both trees are projected.
Duplicate skill names resolve with **project first**. Ollama advertises each
skill's name and description in the system prompt and offers a `read_skill` tool
to load full instructions on demand (progressive disclosure).

Obey Voice also performs harness-side skill selection. At startup it batches
skill names and descriptions through `ollama_embedding_model` and caches the
vectors. On a user turn, the closest matches above `skills_similarity_threshold`
are candidates, rather than instructions to activate them. A private, bounded
model check confirms that their procedures apply to the actual request before
full `SKILL.md` bodies enter the request's `<activated_skills>` block. Shared
words such as "web" do not turn a weather lookup into a website audit or a
Cloudflare setup task. Peer/group replies do not activate skills automatically.
The check leaves conversation history unchanged and uses the existing request
and output budget when one applies; it skips optional selection if doing so
would consume the task's last request or output allowance.

The selection instructions, activated-skill wrapper, and live/worker tool
guidance are editable system YAML documents named `skill-selection`,
`activated-skills`, `tool-surface-live` and `tool-surface-legacy` under
`<prompts_dir>/system/`. Inspect one with
`obey-voice prompts show system --name tool-surface-live`. With direct tools, live Ollama conversations can use `web_search` and
`fetch_url` to answer questions about current information. Routed conversations
can send those questions to a worker.

The built-in model (all-MiniLM-L6-v2, Apache-2.0, 23 MB) needs no setup: it is
downloaded in the background when a conversation with Ollama starts, or with
`obey-voice models ensure`, and until then skills are not activated
automatically. It runs on the processor and is not one of the models Ollama
keeps loaded, of which there are three at most by default, so matching a skill
never makes Ollama unload the model you talk with. To use an embedding model on
the Ollama server instead, pull it and name it in `ollama_embedding_model`.

If matching or confirmation is unavailable or invalid, automatic activation is
skipped. The catalog and model-driven/explicit `read_skill` remain available,
and the conversation continues.

Optional frontmatter `allowed-tools` (Agent Skills experimental field) is
retained as catalog metadata but does not restrict Obey Voice's Ollama runtime.
Skills add instructions rather than capabilities, all implemented tools remain
available after a skill is loaded, and the model may load multiple skills in one
turn. The global safety gates still apply: `voice_tools_enabled` /
`remote_tools_enabled` must allow tools before any tool call can run.

Claude and Grok pick up skills via their own CLIs. Remote `obey-voice serve` still
gates all tools (including `read_skill`) behind `remote_tools_enabled`.

The TUI Settings screen exposes local tools under **Tools**, and Agent Skills
when the brain provider is Ollama. Changes are persisted immediately and take
effect when the conversation runtime is re-entered or restarted.

```text
# project (conversation working directory)
./.agents/skills/hello/SKILL.md

# workspace/project root (nearest ancestor)
<workspace>/.agents/skills/campaign-context/SKILL.md

# Obey Voice config root
~/.obey/agents/voice/obey-voice/skills/hello/SKILL.md
```

```markdown
---
name: hello
description: Greet the user warmly.
---

# Hello skill
Say hello to the user.
```

## Custom tools (Ollama)

A custom tool is something of your own the model can call beside the built-in
tools: switch a light, read a sensor, ask a service on your network. There are
two ways to add one. Both are offered by the local Ollama provider only; the
other providers run their own tools.

**A custom tool is your own program. It runs when the model calls it, without
asking you first, with everything your user account may do. The fence that
keeps a worker's file and shell tools inside its working folder does not apply
to it.** Add only programs you would let the assistant run by itself.

### The tools folder

One YAML file per tool in the install's `tools` folder, beside `skills`:
`~/.obey/agents/voice/obey-voice/tools/` for Obey Voice, and
`~/.obey/agents/voice/<slug>/tools/` for a product.

```yaml
# ~/.obey/agents/voice/obey-voice/tools/lights.yaml
name: lights
description: Turn the living-room lights on or off.
arguments:
  state:
    type: string
    enum: [on, off]
    description: Whether the lights should be on or off.
    required: true
run: [/home/me/bin/lights, "{state}"]
timeout: 10
```

| Key | Meaning |
|-----|---------|
| `name` | What the model calls. Lower-case letters, digits and underscores. Not the name of a built-in tool or of another custom tool. |
| `description` | What the tool does and when to use it. The model chooses by this text. |
| `arguments` | Optional. Each has a `type` (`string`, the default, or `number`, `integer`, `boolean`), a `description`, and optionally `required: true`, `enum` (the only values a string may take) and `positional: true`. |
| `run` | The program, then each of its arguments, as a list. |
| `timeout` | Optional, in seconds. Without it a call gets `tool_command_timeout`. No call gets more than 120 seconds. |

`run` is a list and never a shell line. The program is started directly, with
no shell. `{state}` is replaced by the value the model sent, inside its own
item, so a value such as `on; rm -rf /` reaches the program as one argument and
is never a second command. An item that names an argument the model left out
is dropped. The program is a full path or a name found on `PATH`; a leading
`~/` is your home directory.

A value that starts with `-` could still be read by your program as an option.
Mark the argument `positional: true` and `--` is put before the first item
that uses it, which most programs take as the end of their options.

Every argument is also passed as JSON on standard input, and as an environment
variable named `TOOL_ARG_<NAME>` (`TOOL_ARG_STATE`), for a script that prefers
those. The program runs in the assistant's working directory.

What the program prints, on standard output and standard error together, is
what the model reads, cut at 16 KiB. A non-zero exit is an error, given to the
model with the output. What the model sends is checked against the declared
types and `enum` first, and a call that does not fit never starts the program.

Only this folder is read, and only its own `*.yaml` and `*.yml` files. Nothing
in a working directory or a cloned repository can add a tool. Files are read
when the assistant starts, so a change takes effect at the next start. A file
that cannot be used is left out, the reason is printed at start, and the
assistant starts without it.

### MCP servers

Tools can also come from [MCP](https://modelcontextprotocol.io) servers.
Add one with the command its own instructions give:

```sh
obey-voice mcp add fs -- npx -y @modelcontextprotocol/server-filesystem ~/notes
obey-voice mcp add github --env GITHUB_PERSONAL_ACCESS_TOKEN --tool get_issue -- github-mcp-server stdio
obey-voice mcp list
obey-voice mcp remove fs
obey-voice serve restart   # the running assistant picks up a change at its next start
```

`mcp add` starts the server once, lists the tools it offers, and adds it only
if it starts (`--no-check` adds it without starting it). `--env NAME=VALUE`
sets a variable for the server; `--env NAME` alone copies the current value of
`NAME`, which keeps a secret out of shell history. `--tool` offers only the
tools named, `--cwd` sets the folder it starts in, and `--replace` replaces a
server of the same name. `mcp list` names each server's variables, never their
values.

The servers are kept in `mcp.json` beside `config.yaml`
(`~/.obey/agents/voice/obey-voice/mcp.json`, or `<slug>/mcp.json` for a
product). The file uses the `mcpServers` shape other MCP clients use, so a
server's entry can usually be copied from its own instructions.

```json
{
  "mcpServers": {
    "github": {
      "command": "github-mcp-server",
      "args": ["stdio"],
      "env": { "GITHUB_PERSONAL_ACCESS_TOKEN": "${GITHUB_TOKEN}" },
      "tools": ["search_issues", "get_issue"]
    },
    "fs": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/home/me/notes"]
    }
  }
}
```

| Key | Meaning |
|-----|---------|
| `command`, `args` | The server program and its arguments. Only local servers, spoken to over standard input and output, are supported so far; an entry with only a `url` is reported and left out. |
| `env` | Optional. Variables set for the server, on top of the assistant's own. |
| `cwd` | Optional. The folder the server starts in. |
| `tools` | Optional. The only tools of the server offered. Without it, all of them. |
| `disabled` | Optional. `true` leaves the server out. |

A value written `${NAME}` is read from the assistant's environment, and a
server whose variable is not set is left out and reported. A service started
at login does not get variables set in a shell profile, so a secret can also
be written in `env` directly; keep the file readable only by you
(`chmod 600 mcp.json`). The assistant never prints the file's values.

A server's tools are named `<server>__<tool>` (`github__get_issue`), with any
character other than a letter, digit, `-` or `_` made `_`. They follow the
folder's tools, by server name and then tool name, and are offered and
withheld exactly where other custom tools are. A call gets the same time limit
and 16 KiB output cap. What the server checks is up to the server; the
assistant only checks that required arguments are present. Text in a result
is what the model reads; an image or other content is named, not shown.

Servers are started once, when the assistant starts, and stay running: a
change of model or persona reuses them. A server that does not start within
30 seconds is left out and reported, and the assistant starts without it. One
that stops is started again at its next call, waiting 2 seconds after a
failed restart and doubling the wait up to 2 minutes. Its tools are read once,
at start, so a server's new tools appear at the next start.

Past 20 custom tools in all, `doctor` and the start-up log warn that a small
local model may choose among them badly. All of them are still offered.

These servers are for the local Ollama provider. A provider that runs its own
tools, such as `claude` or `codex`, keeps the MCP servers configured for it
and is not given these.

### Checking and trying tools

```sh
obey-voice tools                      # every tool, where it came from, and what did not load (starts MCP servers)
obey-voice tools run lights state=on  # run a custom tool as a turn would
obey-voice doctor                     # the custom-tools row names files that did not load
```

`tools run` applies the same argument checks, time limit and output limit as a
turn, and prints what the model would read.

### Tools a product ships

A product built on `pkg/voiceapp` gives its tools as Go functions in
`Product.Tools`; see [`examples/product`](../examples/product/main.go).

```go
Tools: []voiceapp.Tool{{
    Name:        "weather",
    Description: "Current weather and today's forecast for a place.",
    Args:        voiceapp.Args{{Name: "place", Type: "string", Required: true}},
    Run:         weather, // func(ctx context.Context, args map[string]any) (string, error)
}},
```

`Run` receives the checked arguments (a string, `float64` or `bool` each) and
returns the text the model reads; an error is shown to the model as
`error: …`. `ctx` ends when the call runs out of time, which is
`tool_command_timeout` unless the tool sets `Timeout`, and never more than 120
seconds. A product's tools are offered before the folder's, and a folder tool
cannot take a product tool's name.

### Where custom tools are offered

Wherever the full built-in tool list is: a live turn with
`voice_router_tools: direct`, and a background worker. They follow the
built-in tools in a fixed order, the product's by name and then the folder's
by name, and the system prompt lists them with the built-in ones.

They are not offered on a `route_only` live turn, which has only `route`; to a
worker on a strict budget, which keeps its file tools; in a group discussion;
or where `voice_tools_enabled` (and `remote_tools_enabled` for `serve`) turns
tools off.

On a live `direct` turn a custom tool call is answered in the turn. It does
not hand the turn to a background worker, and a later hand-off in the same
turn is still possible. A worker that takes over is given the original request
and may call the tool again.

The built-in tool paragraph (`tool-surface-legacy`) tells the model to use a
listed tool that is made for the request before it reaches for `web_search`.

## Live routing (`voice_router_tools`)

Ordinary speaking turns can use their enabled tools directly. For example, when
asked what is in the workspace, Ollama can list the directory, read a relevant
file and answer from the result. Direct tool calls run as part of the current turn.
The local and remote tool switches still control access. Tiered worker mode uses
routing to apply the configured admission policy and limits.

In routed mode, a live Ollama turn first decides whether the request is
conversation (`chat`), work for a worker (`spawn`) or reading aloud (`narrate`).
Other brains decide the same question with a private classifier; for them
`json_route` behaves exactly like `route_only`.

A persona whose `brain.work` is `inline` has no worker to route to, so its
live turns use their tools directly whatever this setting, its `brain.router`
or tiered worker mode says. The strict tiered policy refuses inline work, and
then the persona routes like any other (see
[Who does the work](delegation.md#who-does-the-work)).

| Value | What a live Ollama turn does |
| --- | --- |
| `direct` (default) | Offers file, command and lookup tools on the first request. |
| `route_only` | Offers only the `route` tool. A chat decision is followed by a tools-free reply. |
| `json_route` (experimental) | Asks for the same route as a JSON object, with no tools, on the reply's own messages. |
| `single_call` | Offers only the `route` tool, and the model answers conversation in that same request. A route call hands the turn off. See [Single-call routing](#single-call-routing-single_call). |

Existing configurations that select `legacy` use the same direct tool execution path.
The CLI rejects unknown mode names on write. An unrecognized value loaded from
a file or environment variable (for example, `route-only`) logs a warning once
and uses `route_only`.

When a built-in worker is available, the live Ollama model can choose
`start_background_work` on its first tool round. The model writes the worker's
task as the call's `task`; the worker gets that task beside the user's words and
recent conversation. With `route_only`, the route tool's `goal` is the task the
same way. Workers are never offered `start_background_work`. Choosing `web_search` or
`fetch_url` on that round also hands the entire request to the worker before
any tool in the batch runs. The conversation can then accept another message
or persona while the job runs. A quick local inspection can finish inline. If
the model requests another tool after that inspection, the worker takes over.
After any tool that may change state runs inline, the turn keeps ownership
to avoid repeating completed actions. With workers disabled
or unavailable, lookup tools run inline.

With direct tools, accepted microphone transcripts have the same tool access as
typed requests. A transcription mistake or another voice within microphone range
can trigger a command. Direct calls run with the speaking provider’s permissions
and outside worker admission, budgets and spending records. Tool replies share
the conversation context and consume its token budget. Remote serve sessions
use `remote_tools_enabled` for direct tool access. With that setting off,
tool-capable tiered jobs are also unavailable in the remote session. Use `route_only` to keep
tool output in a separate worker context, especially with small context windows.

`json_route` is about prompt-cache reuse. Under `route_only` the route request
carries the route tool schema and the reply does not. Ollama renders tool schemas
into the prompt next to the system text, so the reply reads the conversation
history again. Under `json_route` both requests carry the same system message,
history and newest user message, no tools, and the same model, thinking setting
and runner options. The route request puts its instruction after the newest user
message and constrains the answer with the route schema; the reply adds only a
one-line "routing is complete, answer now" instruction at that same point. Whether
Ollama actually reuses the cached prefix depends on the model's chat template
and runner, and has not been measured on real models yet.

Everything else matches `route_only`:

- `spawn` and `narrate` dispatch exactly as with the route tool, including the
  worker effort tier when tiered workers are on.
- The decision is private. Neither the JSON nor the exchange is spoken or kept in
  history. The turn shows it as a `route` tool event with the outcome and how
  long the decision took.
- A reply that is not a valid route object counts as a missing route: one retry
  through the existing recovery request, then the turn fails with the existing
  `recover missing route` error and nothing is dispatched. It is never treated as
  chat. Each rejected attempt shows as a failed `route` event.
- The route request is bounded by `persona_routing_timeout`.
- When background tasks (`delegation_enabled`) add tools to the turn, or the
  request does not end with the user's message, the turn uses the route tool as
  under `route_only`.
- With `voice_tools_enabled: false` and no tiered workers there is no route step
  in any mode, `single_call` included. Decision shortcuts and skill selection run before routing and
  are unchanged.

### Single-call routing (`single_call`)

Under `route_only` every chat turn is two requests: the route call, then a
tools-free reply. Under `single_call` the model either answers in plain speech,
and that text is the reply, or calls `route` with `kind=spawn` or
`kind=narrate`. A chat turn is one request, and its reply streams to speech and
the transcript as it is generated. Another persona's turns, and other brain
providers, are unaffected; non-Ollama brains treat `single_call` as
`route_only`.

Enable it for one persona in its `personas/<id>/persona.yaml`:

```yaml
brain:
  provider: ollama
  model: muse-glimmer:30b-mlx
  router: single_call
```

or for every persona in `config.yaml` with `voice_router_tools: single_call`
(`obey-voice config set voice_router_tools single_call`). A persona's
`brain.router` takes any `voice_router_tools` value and wins over the app
setting; an empty one inherits it. Changes apply from the next conversation or
persona switch.

Coming from `direct` (the default), this is a change of mode, not only of
speed: the speaking model no longer runs file, command or lookup tools itself.
Those go to a worker, as under `route_only`.

Measured routing accuracy depends on the model. It held on muse-glimmer and
gemma4 and fell on qwen3.8, which also speaks tool syntax and writes text
before its hand-off calls; keep qwen-family models on `route_only` or
`json_route`.

How each case is handled:

- **Text, no tool call**: the text is the reply. Nothing else is sent.
- **`route(spawn)` or `route(narrate)`**: dispatched exactly as under
  `route_only`, including the worker effort tier and the spoken
  acknowledgement. Text the model spoke before the call is treated like
  pre-route speech in `direct` mode: a voice turn stops its playback and speaks
  the acknowledgement.
- **Text and `route(chat)`**: the text is the reply.
- **`route(chat)` with no text**: a tools-free reply request follows, as under
  `route_only`.
- **No text and no tool call, or tool-call markup written as text**: the
  existing route-recovery request decides, as for a missing route under
  `route_only`. Recovered chat then gets the tools-free reply.
- **Markup after text has already been spoken**: the turn fails as a
  recoverable error with nothing dispatched, as in `direct` mode. A malformed
  tool call Ollama itself rejects is retried once before anything is delivered.
- **Activated skills**: the routing request leaves skill text out, as under
  `route_only`, so on a turn that activated a skill the model's text only
  selects chat. It is not spoken, and a tools-free reply that carries the skill
  follows. These turns cost two requests, as today.
- **Pictures**: replies on picture turns are held and checked for attachment
  claims as under `route_only`.
- **Failed-route repair** (`voice_failed_route_repair`) can act on a
  single-call chat reply, as it does on `direct` replies, because no `route`
  tool event fires on a chat turn.
- **Unchanged**: skill selection, Layer 1 phrase routing, the decision model,
  group discussions and turns with tools disabled. Those turns never reach the
  routing request.

The startup warmup sends the single-call request shape twice, differing only
in the user's words, instead of a routed and a tools-free request. Ollama's MLX
runner resumes only from a point where an earlier request left the cached
prompt; the second warmup leaves that point where turn 1's own words begin.
Each request is traced with the `route_reply` purpose.

The wording lives in its own prompt document, `tool-surface-single-call`,
together with the route tool's description. Overriding `tool-surface-live` does
not change it. To customise it, copy that document into
`prompts/system/tool-surface-single-call.yaml`.

Conversation history written under `route_only` holds `route(chat)` exchanges,
and a model may imitate them. Each one costs a second request; nothing breaks.

### `json_route` with thinking models: unverified

The route request keeps the turn's `ollama_think` setting, so it renders the
same prompt as the reply. Nobody has run `json_route` against a real model with
thinking on; the tests use a fake Ollama server.

- The route request constrains the answer with the route schema (`format`). If
  Ollama applies that grammar from the first generated token, the model cannot
  write its reasoning first and may return empty or invalid content. Every turn
  would then be rejected and pay a second request: the existing recovery call,
  which turns thinking off.
- In the Ollama source this repository builds against (v0.32.3), a model with
  the thinking capability and a thinking parser first generates with no
  grammar. At the first answer token Ollama stops and runs a second, constrained
  generation over the prompt plus the reasoning. This is a reading of that
  source, not of the server you run. If that first generation writes no
  reasoning, the second never starts and the answer is not constrained by the
  schema at all; only the route validation checks it. A model whose thinking
  Ollama does not parse may be constrained from the first token. Ollama's
  native chat path passes `format` and `think` to the runner together; that
  path was not read.
- Ollama counts reasoning against `num_predict`, and in that source each of the
  two generations gets the full limit. With thinking on, the route request is
  capped at 1024 tokens instead of the 256 used with thinking off, so a short
  deliberation fits. Longer reasoning is cut off, the decision is rejected and
  the turn moves on to the recovery call. A smaller limit already on the request
  is kept. `persona_routing_timeout` (120 seconds by default) bounds the whole
  request.

Run the comparison below with a thinking model before relying on `json_route`
with `ollama_think` on.

### Comparing `route_only` and `json_route`

`just bench worker-decision -compare router -cases cases.json -out new.jsonl -model <model>`
replays labelled requests under both values against a local Ollama, alternating
which runs first. Add `-think true` to run the speaking model with thinking on.
See [the bench README](../scripts/worker_decision_bench/README.md) for the case
format, the run order and its remaining bias. Compare per mode:

- **Routing accuracy**: the share of samples with `correct: true`, and any `error`.
- **The reply's prompt read**: in each sample's `requests`, the `plain` entry is
  the reply. Compare its `prompt_eval_ms` between modes. Do not rely on
  `prompt_eval_count`: it can include tokens served from the cache (in the
  Ollama source this repository builds against, the llama.cpp server backend
  reports cached plus newly read tokens; the MLX runner is unchecked), so it
  may barely move when the prefix is reused.
- **Latency**: `first_text_ms` and `elapsed_ms`.

The run ends with a `router_summary` line of these means for each mode and run
position. The mode that runs second on a case can reuse the prompt the first
one just read, so compare modes at the same position.

When comparing the two routed modes, keep `route_only` unless routing accuracy holds on the models you use.

### Persona job control

While background workers are on, a speaking Ollama persona on the direct
router (which includes a persona working inline) is offered the `job_control`
tool on every live turn, with which it can cancel, ask a report of, or correct
one of its own background jobs when you ask. It is offered whether or not the
persona has a job, so what the model is sent stays the same from turn to turn;
a persona with no job of its own that calls it is told it has no job running.
With workers off it is not offered. Small local models have been measured
misusing it, including cancelling a job on a bare "stop", so a bare "stop" said
aloud never ends a job.

`voice_job_control` and a persona's `brain.job_control` are retired: configs
and profiles that still set them load, and the values are ignored. The tool is
never offered under `route_only`, `json_route` or `single_call` (including
where tiered mode keeps routing; see [Handing work to a
tier](delegation.md#handing-work-to-a-tier)), or to a persona on another
provider; there, as with workers off, a model that calls `job_control` anyway
gets nothing run. What the host checks before
acting, and what it says, is in [A persona controlling its own jobs](delegation.md#a-persona-controlling-its-own-jobs).

### Timers and reminders (`voice_timers`)

`voice_timers: true`, the default, offers a speaking Ollama persona on the
direct router a `timer` tool. With it the persona can set a timer ("in 10
minutes"), a reminder ("at 3pm", "tomorrow 9am"), read out the pending ones,
change one, or cancel one by its number or label. Asking to move, rename,
extend or shorten a timer, or change its prompt, edits it in place: it keeps
its number ("Moved the reminder for tea to 3:15 PM."). A new length counts
from now. Obey Voice, not the model, reads the time, so the model never works
out a date. A timer call runs like any other tool: Obey Voice carries it out
and hands the persona what happened ("Timer set for 10 minutes: tea. Timer 1
is set, due 4:10 PM."), and the persona can make more calls, timers or
anything else, before it answers. You hear the persona's answer, not a
separate confirmation; if it says nothing after setting timers, you hear what
the calls did. One turn may make at most 30 timer calls; after that the
persona is asked to answer. Turns that offer the tool carry the local date and
time beside your message.

Pending timers are kept in `timers.json` in the config directory, so they
survive a restart. When one comes due, a notice shows in the chat at once, and
the persona's voice says it at the next pause, the way a finished job is
reported: once nothing is being said or heard, without waiting for your next
turn. It never talks over you. One that fell due while the app was closed
is announced once when the app starts, with the time it was due ("Reminder
from 3:00 PM: call the vet."). With speech muted or unavailable, only the
notice shows.

A timer can also carry a prompt: something to do when it comes due, such as
"in 10 minutes, draw me a cat" or "at 9am, summarize the news". The persona
passes your request as the tool's `prompt`, and Obey Voice tells it
"Scheduled in 10 minutes: draw a cat." When it comes due, the notice shows ("Scheduled
prompt: draw a cat.") and, at the next pause, the prompt runs as a turn of its
own. The chat shows it under ⏰ Scheduled rather than as your words. It is
answered by the persona that set it, even if you have switched since, and the
conversation stays with that persona afterwards, as after an @mention. If
that persona is gone, or switching to it could not be undone, the selected
persona answers instead. That turn is not offered the timer tool, so a prompt
cannot keep setting itself again. One that fell due while the app was closed
runs once when the app starts, labelled with the time it was due. A prompt
that has come due but not yet run, because the app was quit before the
pause, or Esc stopped it, does not run again.

Several timers can be set, edited or cancelled in one request ("tea in 10
minutes and laundry at 5"): the persona can make several calls, or set a list
of timers in one call ("Set 2 timers: tea and laundry."). In a list, one that
cannot be read is named and the rest are still set. A timer can
also repeat: "every 15 minutes for the next 5 hours", "every hour until 6pm"
or "every 2 hours starting at 9am, three times". A repeating timer is one timer with one
number: it is listed once with its schedule, cancelling it stops the rest, and
editing its time moves its next time, with the rest following on from that.
Its label and prompt go with it each time. It can repeat at most once a
minute. The timers one turn sets may go off at most 100 times in all; a
repeat given no end goes off as many times as that leaves. Times missed while the app was closed
are announced once, and the repeat still ends when it said it would. When a
repeating prompt's last turn has not run yet, the next time does not queue
another one behind it.

The same tool runs a stopwatch, for timing something you are doing rather
than being told when time is up: "time my run" starts one, and "stop the
stopwatch" stops it and says how long it ran ("Stopped the stopwatch for run
at 12 minutes 5 seconds."). Asking for your timers also reads out each running
stopwatch with its time so far. A cancel that names a stopwatch's number or label
stops it, since timers and stopwatches never share a number. A stopwatch counts from the wall-clock time it
started, so it keeps counting across a restart or while the computer sleeps,
and it never fires or makes a sound. It has no pause or laps. In the terminal,
`/stopwatch [label]` starts one, `/stopwatch stop [N|label]` stops one (the
only one running when no number is given), and `/timers` lists them. Running
stopwatches show under the timers, counting up.

`voice_timer_sound: true`, the default, plays a short chime just before the
line is said, so a timer is noticed even across the room. It is part of the
announcement, so it waits for the same pause and never plays over you or a
reply. Timers that fall due together, as at startup, chime once. Where
nothing will be said (a text-only terminal, or voice work on) the terminal
bell rings when the notice shows instead. With speech muted there is no
sound. `obey-voice config set voice_timer_sound false`, `VOICE_TIMER_SOUND`,
or Settings → Timer sound turns it off.

`obey-voice config set voice_timers false` stops offering the tool, and
`VOICE_TIMERS` sets it from the environment. Timers already set still fire.
The tool is never offered under `route_only`, `json_route` or `single_call`
(including where tiered mode keeps routing), to a worker, or to a persona on
another provider. With tiered workers and the default router the persona has
it, and sets its own reminders rather than handing them to a worker.

### Persona todo list (`voice_todos`)

`voice_todos: true`, the default, offers a speaking Ollama persona on the
direct router a `todo` tool: a short working checklist it keeps while it works
through something with several steps, the way a coding agent keeps one during
a task. It is the persona's own plan, not your errand list.

- **One list per persona per conversation session.** In a group chat each
  persona keeps its own. Resuming a session brings its lists back; a new
  session, or clearing the conversation, starts them empty. The lists are kept
  in `sessions/<id>.todos.json` beside the session and deleted with it.
- **Items** are pending, in progress or completed, and at most one is in
  progress: starting an item puts the one before it back to pending.
- **The tool** takes `add` with `text`, and `start`, `done` and `remove` with
  `item`, the item's number or its words. It returns the updated list and the
  persona carries on with its answer in the same turn, so an update costs one
  more model round. Words that match more than one item return an error that
  lists them, and nothing changes.
- **Limits:** a list holds at most 20 items of at most 200 characters, and an
  item already on the list is not added again. Each refusal returns an error
  and changes nothing, so a model that keeps repeating the same `add` is
  stopped by the repeated-tool guard.
- **What the persona sees:** while its list has items, the list goes beside
  your newest message on each turn, not into the system prompt.
- **What you see:** each change shows as a small checklist in the chat, with
  the item in progress marked, and a line in the activity log. Nothing is
  spoken about it.

`obey-voice config set voice_todos false` stops offering the tool, and
`VOICE_TODOS` sets it from the environment. Like the timer tool, it is not
offered under the routed policies, to a worker, or to a persona on another
provider.

### Recording a meeting when asked (`voice_meetings`)

`voice_meetings: true`, the default, starts a meeting recording from a
conversation in the terminal app when you ask for one. "Record this meeting"
and phrases close to it work with every persona and start at once, without
the model. A speaking Ollama persona on the direct router also has a
`record_meeting` tool for other wordings, such as "take notes on this call",
and can give the meeting the name you said. [Meetings](meetings.md#recording-a-meeting-from-a-conversation)
describes what happens then.

`obey-voice config set voice_meetings false`, `VOICE_MEETINGS`, or Settings →
Record meetings when asked turns it off. Like the timer tool, `record_meeting`
is not offered under the routed policies, to a worker, or to a persona on
another provider. Neither the phrases nor the tool do anything where no
recorder can open: `--no-tui`, the background agent, and a terminal connected
to another computer.

### Playing an audio file (`play_audio`)

A speaking Ollama persona on the direct router can play an audio file to you.
Ask to hear one, or ask for something that makes one. The sound comes out of
the device you are talking on, so a file on your computer is heard on your
phone or iPad when that is where the conversation is.

- **When:** after the reply has been spoken. Several files play in order.
- **Stopping:** talk over it, where voice barge-in works, or stop it as you
  would a reply. The files after it do not play.
- **Formats:** a 16-bit WAV always works. MP3, M4A, FLAC and others work when
  `ffmpeg` is installed on the computer the conversation runs on. Stereo is
  played as mono.
- **With sound off,** nothing plays and the persona says where the file is.

There is no setting: the tool comes with the persona's other tools
(`voice_tools_enabled`). It is not offered under the routed policies, to a
worker, in a group discussion, or to a persona on another provider.

### Custom agent (`custom_agent`)

`custom_agent: true` runs an Ollama persona as a voice agent you define, for a
program that hosts Obey Voice rather than for everyday use.

- **The model sees** the persona prompt, the turn instruction and the
  conversation. Braces in the persona prompt are plain text, so `{date}` is not
  filled in. Machine context, the skills menu, group-chat and picture
  guidance, the local time and the todo list are left out.
- **The tools are yours:** only custom tools, from the `tools` folder or
  `mcp.json`, are offered. A call to a built-in tool such as `run_command` is
  refused even when the model names one. `serve` still needs
  `remote_tools_enabled: true` before any tool runs.
- **The conversation has one persona.** Every message goes to the model,
  including its own name, another persona's name or an `@name`. Background
  workers are off.

It applies to the Ollama provider's prompt and tools. Other providers run
their own tools and keep the prompt they build.

## STT schema migration

The preferred STT schema is `stt_provider` + `stt_mode` (e.g. `stt_provider: sherpa` with `stt_mode: streaming`). The legacy compound aliases (`sherpa-streaming`, `sherpa-offline`) still work with `stt_mode` unset and are never rewritten; combining a compound alias with a conflicting `stt_mode` is a config error.

**Settings → STT** writes this schema directly: picking a recognizer stores the
canonical `stt_provider` plus its `stt_mode`, never a compound alias, and keeps
the mode you already had when the recognizer still supports it. A change takes
effect on the next conversation — the running one keeps the recognizer it
started with.

Use `obey-voice config migrate --dry-run` to preview the explicit
`stt_provider`/`stt_mode` values that would preserve the current STT behavior.
Dry runs report the config path and proposed values without writing files. Use
`obey-voice config migrate --write` to apply the migration; it creates a
timestamped `.bak` file before replacing an existing config. The write path
updates YAML via `yaml.v3`, so comments and unrelated keys are preserved where
possible, but scalar formatting around touched keys may be normalized.

Ollama tool-result projection, bounded archive, automatic compaction, and
continuation recovery settings are described in [Context continuity](context-continuity.md).

## Background tasks

Ollama can delegate managed work to Obey with `delegation_enabled: true`. Setup,
backend requirements, and scheduled result delivery are documented in
[Background tasks](delegation.md). The feature is off by default.

When Workers Settings are in **tiered** mode, the saved
`voice_workers.policy.concurrent_workers` / `queued_workers` are the effective
scheduling limits. A paid tier's `runtime_seconds`, `model_requests` and
`tool_calls` bound its jobs; a local tier (`billing: local`) has none of those
limits, whatever is saved, and its jobs run until done unless
`voice_worker_job_budget` is set. The legacy `voice_worker_max_concurrent` key
is for legacy mode only. `voice_worker_job_budget` (with its 15-minute default
for a persona on a hosted backend) also caps work a persona does itself, and
for a hosted persona the routed tier's `runtime_seconds` caps it when shorter;
enabling tiered mode does not silently migrate or reinterpret those explicit
singleton values.

Existing saved `queued_workers: 1` remains an explicit one-job queue bound.
Increase it in Workers Settings if desired; loading an older policy does not
silently replace that saved value with a newer default. The same holds for
`concurrent_workers`: a new policy defaults to `4`, and a saved `1` stays `1`.
In both modes the concurrency limit is a ceiling. Below it, jobs on different
models run side by side; jobs on the same model on a local Ollama server run
one at a time; and a job whose local model would not fit in free system memory
beside running work waits, rechecked when a job ends and every 10 seconds. The
memory figure is an estimate, the check applies to an Ollama server on this
computer only, and it fails open: when anything is unknown the job starts and
Ollama decides. `/workers` shows why a queued job waits. See
[delegation](delegation.md#which-jobs-run-together).

Who runs a persona's background work is a persona setting, not a config key:
`brain.work` in its `persona.yaml` (`own` or `worker`), set with
`obey-voice persona edit <id> --work own` or the **Work** row of the persona
form. Empty takes the default: a persona on Ollama, or one whose profile
names a worker of its own (`brain.worker`), hands it to the worker, as
before; any other persona on Claude, Codex, Cursor, Grok, Muse Spark or Obey
does its own work on its own backend and model. A worker chosen only with
`voice_worker_provider` does not change that default; the first job such a
persona does itself shows a one-time line saying so and how to hand its work
to the worker. The `voice_worker_*`
keys and the tier assignments in `voice_workers` apply only to work handed to
the worker. `voice_worker_job_budget`, the concurrency limit
(`voice_worker_max_concurrent`, or the tiered policy's),
`voice_workers_disabled`, `voice_tools_enabled` and, in tiered mode, the
charge policy apply to both, and the routed tier's runtime limit applies to
paid tiers and to a hosted persona's own work; which other
tier limits a backend enforces is in
[Who does the work](delegation.md#who-does-the-work). `obey-voice doctor`
lists who does each persona's work.

### Who is in a conversation

`conversation_members` lists the persona IDs in a new conversation, besides the
one that answers it. Empty, the default, is every enabled persona. Choose them
with `Space` in **Personas** on the main menu. Config file only: it has no
environment variable. See
[Who is in a conversation](personas.md#who-is-in-a-conversation).

### Experimental group participation

`group_participation_enabled` defaults to `false` and takes effect in a new
conversation/runtime. It requires local Ollama inference.
`group_participation_mode` sets a new conversation's initial mode: `invited`
(default), `off`, or `open`. The corresponding environment variables are
`GROUP_PARTICIPATION_ENABLED` and `GROUP_PARTICIPATION_MODE`.

Conversation controls save mode and member changes with that session, without
changing global defaults. See [Group participation](personas.md#group-participation-experimental).

### Hosted persona sharing

`hosted_persona_sharing` (environment `HOSTED_PERSONA_SHARING`) chooses what a
persona on a hosted backend receives when it joins a conversation shared with
other personas: `from_invite` (default) sends only what is said from the point
the persona is first addressed on that backend, plus the task and result of
each background job it started earlier, on any backend; `whole_conversation`
sends the spoken lines from the start. Tool calls, tool output and attachment names of
other personas are never sent in either mode. Changing it applies to personas
first addressed after the change and does not widen a session that has already
started. A running conversation picks the change up only when its settings
reload; it has no Settings row, so set it with
`obey-voice config set hosted_persona_sharing whole_conversation`. It governs
personas on Claude, Codex, Cursor, Grok, Muse Spark and Obey. Only
`whole_conversation` widens what is sent; any other value, including an
unrecognised one from the environment or a hand-edited file, sends from the
invitation. See
[Hosted backends](personas.md#hosted-backends) for what each receives and for
how hosted personas are marked.

### Decision model

`decision_enabled` (default `false`) turns on the optional decision model, and
three switches choose what it answers: `decision_voice_work` and
`decision_text_work` (worker routing) and `decision_addressee` (which persona a
message naming one is for). All three default to `true`. With all three off,
nothing is prepared even when `decision_enabled` is on: no credential is read and
no model is installed, loaded or contacted. These keys have no environment
variables; `DECISION_API_KEY` is read only for an enabled hosted provider.

The addressee question sends the message (or a persona's reply, when checking
for a handoff), up to eight earlier messages (each cut
to 1,000 characters and labelled with its speaker's name), the speaker's name,
the current persona's name, and every persona name and alias in the conversation
to the configured `decision_provider`. With `local` that stays on this computer;
with `jev` or `openai` the hosted service receives it. Turn the question off with
`obey-voice config set decision_addressee false`. The full list, thresholds and
fallback order are in [Decision routing](decision-routing.md#who-is-being-addressed),
and why the question is on by default is in its
[upgrade note](decision-routing.md#upgrade-note-on-by-default).

### Ollama thinking in the terminal

In Settings → Brain → Thinking, select `false` to disable model thinking or
`true` to enable it. `auto` currently resolves to off. The `low`, `medium`,
`high`, and `max` levels are available for models that support those values.
The selection saves `ollama_think` and applies to the next conversation.
This controls generation; Ctrl+K and `/think` only show or hide thinking text
in the conversation. With it hidden, a reply that is still thinking shows the
thinking animation and no text; with it shown, the thinking streams in as it
is written.

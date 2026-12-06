package config

import "path/filepath"

// Key specs for the groups Settings does not render itself: advanced (collapsed
// under Settings), models (rendered by the Models screen) and hidden (rendered
// nowhere — owned by a verb).

func advancedKeys() []KeySpec {
	return []KeySpec{
		{
			Key: "language", Type: TypeString, Default: "en-US",
			Group: GroupAdvanced, Title: "Language",
			Help: "The locale speech recognition and speech synthesis assume. Changing it needs models for that language.",
		},
		{
			Key: "listen_timeout", Type: TypeInt, Default: 10, Unit: "seconds", Min: num(1), Max: num(120),
			Group: GroupAdvanced, Title: "Wait for speech",
			Help: "How long she waits for you to start talking before giving up on the turn.",
		},
		{
			Key: "phrase_time_limit", Type: TypeInt, Default: 30, Unit: "seconds", Min: num(1), Max: num(300),
			Group: GroupAdvanced, Title: "Longest utterance",
			Help: "The longest single stretch of speech she will transcribe before ending the turn for you.",
		},
		{
			Key: "agent_name", Type: TypeString, Default: "Obey",
			Group: GroupAdvanced, Title: "Agent name",
			Help:               "What the agent calls itself. The active persona overrides this when one sets a display name.",
			PersonaOverridable: true,
		},
		{
			Key: "compact_prompt", Type: TypeString, Default: "",
			Group: GroupAdvanced, Title: "Compact instruction",
			Help: "The prompt document used when a conversation is compacted. Empty uses the built-in one.",
		},
		{
			Key: "prompts_dir", Type: TypeString, Default: "",
			Group: GroupAdvanced, Title: "Prompts folder",
			Help: "Where prompt documents are read from. Empty uses the folder inside Obey Voice's install root.",
		},
		{
			Key: "calibre_enabled", Type: TypeBool, Default: false,
			Group: GroupAdvanced, Title: "Calibre library",
			Help: "Lets her read books out of your Calibre library for audiobook narration.",
		},
		{
			Key: "calibre_library_path", Type: TypeString, Default: "",
			Group: GroupAdvanced, Title: "Calibre library folder",
			Help: "The library Calibre commands run against. Empty uses Calibre's own default library.",
		},
		{
			Key: "calibredb_binary", Type: TypeString, Default: "",
			Group: GroupAdvanced, Title: "calibredb path",
			Help: "Where the calibredb command lives. Empty looks it up on PATH.",
		},
		{
			Key: "calibre_convert_binary", Type: TypeString, Default: "",
			Group: GroupAdvanced, Title: "ebook-convert path",
			Help: "Where the ebook-convert command lives. Empty looks it up on PATH.",
		},
		{
			Key: "calibre_prefer_format", Type: TypeEnum, Default: "epub", Enum: calibreFormatEnum(),
			Group: GroupAdvanced, Title: "Preferred book format",
			Help: "Which format she reads when a book has several. Anything else is converted first.",
		},
	}
}

func modelKeys() []KeySpec {
	return []KeySpec{
		{
			Key: "stt_provider", Type: TypeEnum, Default: "sherpa-parakeet", Enum: sttProviderEnum(),
			Group: GroupModels, Title: "Transcription engine",
			Help: "Which engine turns your speech into text. Sherpa runs locally and fastest.",
		},
		{
			Key: "stt_mode", Type: TypeEnum, Default: "", Enum: sttModeEnum(),
			Group: GroupModels, Title: "Transcription mode",
			Help: "Streaming transcribes as you speak; offline waits for the end of your turn and is more accurate.",
		},
		{
			Key: "stt_custom_words", Type: TypeStringList, Default: []string{},
			Group: GroupModels, Title: "Custom words",
			Help: "Names and jargon the transcriber should spell your way: `Samantha`; `Claude=clawed,cloud` to name misheard forms; `Ollama!` to also catch near-misses of a rare word. Config file only; `obey-voice stt audit` shows what a list would change.",
		},
		{
			Key: "stt_custom_words_from_personas", Type: TypeBool, Default: true,
			Group: GroupModels, Title: "Correct persona names",
			Help: "Adds every persona's display name to the custom words, so a misheard Veronica comes back spelled right.",
		},
		{
			Key: "stt_word_correction_threshold", Type: TypeFloat, Default: 0.12, Min: num(0.01), Max: num(0.45),
			Group: GroupModels, Title: "Fuzzy match threshold",
			Help: "How far a misheard word may be from a custom word and still be replaced. Lower is stricter; raise it only after the audit shows no wrong replacements.",
		},
		{
			Key: "stt_filler_removal", Type: TypeBool, Default: false,
			Group: GroupModels, Title: "Drop hesitation sounds",
			Help: "Removes um, uh and hmm from what you said before it is written down or answered. Answers such as uh-huh stay, and a lone Hmm stays.",
		},
		{
			Key: "stt_numbers", Type: TypeBool, Default: false,
			Group: GroupModels, Title: "Numbers as digits",
			Help: "Writes spoken numbers the way a reader would: thirty five becomes 35, five percent 5%, twenty thousand dollars $20,000, twenty twenty two 2022. Small counts stay words.",
		},
		{
			Key: "stt_postprocess_enabled", Type: TypeBool, Default: false,
			Group: GroupModels, Title: "Post-processing model",
			Help: "Runs a language model over each final transcript after the deterministic corrections. In patch mode it only confirms near-miss names the custom words found; in rewrite mode it cleans the whole line. Off keeps transcripts as the transcriber wrote them.",
		},
		{
			Key: "stt_postprocess_provider", Type: TypeEnum, Default: "ollama", Enum: brainProviderEnum(),
			Group: GroupModels, Title: "Post-processing provider",
			Help: "Which provider the post-processing model runs on. Independent of the conversation's provider; a local one keeps the call under the deadline.",
		},
		{
			Key: "stt_postprocess_model", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Post-processing model name",
			Help: "The model on that provider. Empty uses the provider's configured model; a small local model such as qwen3.5:0.8b answers fastest.",
		},
		{
			Key: "stt_postprocess_mode", Type: TypeEnum, Default: "patch", Enum: []string{"patch", "rewrite"},
			Group: GroupModels, Title: "Post-processing mode",
			Help: "Patch confirms near-miss names only and costs a few tokens; rewrite cleans punctuation, fillers, numbers and self-corrections but costs a full reply per line.",
		},
		{
			Key: "stt_postprocess_timeout_ms", Type: TypeInt, Default: 1000, Unit: "ms", Min: num(50), Max: num(30000),
			Group: GroupModels, Title: "Post-processing deadline",
			Help: "How long the model may take before the transcript goes on without it. Timeouts are counted, never fatal.",
		},
		{
			Key: "stt_postprocess_keep_alive", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Post-processing model residency",
			Help: "How long Ollama keeps the post-processing model in memory, e.g. 10m or -1 for always. Empty follows the conversation model's setting.",
		},
		{
			Key: "stt_postprocess_candidate_threshold", Type: TypeFloat, Default: 0.45, Min: num(0.12), Max: num(0.9),
			Group: GroupModels, Title: "Near-miss band",
			Help: "How far a phrase may be from a custom word and still be offered to the model as a possible name. Wider offers more, and the model decides.",
		},
		{
			Key: "sherpa_streaming_model", Type: TypeString, Default: "en-2023-06-26",
			Group: GroupModels, Title: "Streaming model",
			Help: "The zipformer model used in streaming mode.",
		},
		{
			Key: "whisper_model", Type: TypeString, Default: "small", Suggestions: copyStrings(sherpaWhisperKnownModels),
			Group: GroupModels, Title: "Whisper size",
			Help: "Which Whisper model size sherpa loads. Bigger is more accurate and slower.",
		},
		{
			Key: "parakeet_model", Type: TypeEnum, Default: DefaultParakeetModel, Enum: ParakeetModelNames(), EnumLabels: parakeetModelLabels(),
			Group: GroupModels, Title: "Parakeet model",
			Help: "Which NVIDIA Parakeet TDT model the sherpa-parakeet provider loads. tdt-0.6b-v2 is English and the most accurate; tdt-0.6b-v3 adds 25 languages; tdt-110m is small and fast.",
		},
		{
			Key: "whisper_quantized", Type: TypeBool, Default: true,
			Group: GroupModels, Title: "Quantized weights",
			Help: "Prefers int8 weights: much less memory, marginally less accurate.",
		},
		{
			Key: "whispercpp_binary", Type: TypeString, Default: "whisper-cli",
			Group: GroupModels, Title: "whisper.cpp path",
			Help: "Where the whisper.cpp command lives. A bare name is looked up on PATH.",
		},
		{
			Key: "whispercpp_model", Type: TypeString, Default: "base.en", Suggestions: []string{"base.en", "small.en"},
			Group: GroupModels, Title: "whisper.cpp model",
			Help: "Which ggml model whisper.cpp loads.",
		},
		{
			Key: "whispercpp_model_path", Type: TypeString, Default: defaultWhisperCPPModelPath(),
			Group: GroupModels, Title: "whisper.cpp model file",
			Help: "The exact ggml file to load, when it is not in the models folder.",
		},
		{
			Key: "transcribecpp_binary", Type: TypeString, Default: TranscribeCPPCLIName,
			Group: GroupModels, Title: "transcribe.cpp path",
			Help: "Where the transcribe.cpp command lives. A bare name is looked up on PATH, then in the copy models ensure installs; a path set here wins over both.",
		},
		{
			Key: "transcribecpp_model", Type: TypeEnum, Default: DefaultTranscribeCPPModel, Enum: TranscribeCPPModelNames(),
			Group: GroupModels, Title: "transcribe.cpp model",
			Help: "Which GGUF the optional transcribecpp provider loads. The value is upstream's full model slug, so it reads longer than parakeet_model's — that is not a typo.",
		},
		{
			Key: "models_dir", Type: TypeString, Default: DefaultModelsDir(),
			Group: GroupModels, Title: "Models folder",
			Help: "Where every speech, voice and decision model is stored. Setting a folder here uses the models already in it and moves nothing; `obey-voice models move <folder>` takes the files along.",
		},
		{
			Key: "qwen_tts_binary", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Qwen worker path",
			Help: "An external Qwen worker to use instead of the installed one. Empty uses Obey Voice's own.",
		},
		{
			Key: "qwen_tts_model", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Qwen model folder",
			Help: "The model an external Qwen worker loads. Empty uses the installed package.",
		},
		{
			Key: "qwen_tts_timeout", Type: TypeInt, Default: 120, Unit: "seconds", Min: num(1), Max: num(600),
			Group: GroupModels, Title: "Qwen request timeout",
			Help: "How long one Qwen synthesis may take before it is abandoned and the fallback engine speaks.",
		},
		{
			Key: "qwen_tts_mode", Type: TypeEnum, Default: "", Enum: qwenVoiceModeEnum(),
			Group: GroupModels, Title: "Qwen voice mode",
			Help: "How the Qwen voice is chosen. Empty means the built-in presets.",
		},
		{
			Key: "qwen_tts_voice", Type: TypeEnum, Default: "", Enum: qwenVoiceEnum(),
			Group: GroupModels, Title: "Qwen voice",
			Help:               "Which Qwen voice speaks. Empty uses Veronica (shipped clone).",
			PersonaOverridable: true,
		},
		{
			Key: "qwen_tts_language", Type: TypeEnum, Default: "", Enum: qwenLanguageEnum(),
			Group: GroupModels, Title: "Qwen language",
			Help: "The language Qwen speaks. Auto follows the text.",
		},
		{
			Key: "qwen_tts_instruction", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Qwen delivery notes",
			Help: "Free-text direction for how Qwen performs a line. The 0.6b tier ignores it.",
		},
		{
			Key: "qwen_tts_reference_audio", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Reference recording",
			Help: "A WAV of the voice to clone. Only used by the cloning modes.",
		},
		{
			Key: "qwen_tts_reference_text", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Reference transcript",
			Help: "Exactly what is said in the reference recording. A wrong transcript degrades the clone.",
		},
		{
			Key: "qwen_tts_consent", Type: TypeBool, Default: false,
			Group: GroupModels, Title: "Cloning consent",
			Help: "Confirms you have permission to clone the reference voice. Cloning refuses without it.",
		},
		{
			Key: "qwen_tts_model_tier", Type: TypeEnum, Default: "0.6b", Enum: qwenTierEnum(),
			Group: GroupModels, Title: "Qwen model size",
			Help:               "Which installed Qwen model speaks. 1.7b sounds better and is slower.",
			PersonaOverridable: true,
		},
		{
			Key: "qwen_tts_stream", Type: TypeEnum, Default: QwenStreamAuto, Enum: qwenStreamEnum(),
			Group: GroupModels, Title: "Qwen chunk playback",
			Help: "Whether Qwen starts speaking on its first chunk instead of the finished sentence. Auto only does it where that was measured not to stutter.",
		},
		{
			Key: "qwen_tts_workers", Type: TypeInt, Default: DefaultQwenTTSWorkers, Unit: "workers",
			Min: num(MinQwenTTSWorkers), Max: num(MaxQwenTTSWorkers),
			Group: GroupModels, Title: "Qwen speech workers",
			Help: "How many Qwen worker programs run at once. Each one loads its own copy of the model and speaks one piece of a reply, so more of them costs memory. 1 unless a measurement says otherwise.",
		},
		{
			Key: "qwen_tts_native_url", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Qwen package URL",
			Help: "Where the Qwen package is fetched from. Empty uses the release Obey Voice pins.",
		},
		{
			Key: "qwen_tts_native_sha256", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Qwen package digest",
			Help: "Checksum the downloaded Qwen package must match. Empty skips the check.",
		},
		{
			Key: "speaker.models.embedding", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Voice embedding model",
			Help: "Overrides the model that turns a voice into a fingerprint. Empty uses the bundled one.",
		},
		{
			Key: "speaker.models.segmentation", Type: TypeString, Default: "",
			Group: GroupModels, Title: "Speaker segmentation model",
			Help: "Overrides the model that splits a recording by speaker. Empty uses the bundled one.",
		},
	}
}

func hiddenKeys() []KeySpec {
	return []KeySpec{
		{
			Key: "active_persona", Type: TypeString, Default: "obey",
			Group: GroupHidden, Title: "Default persona",
			Help:               "The default persona for new conversations: the one a start uses when none is chosen. It does not say which persona is speaking in a running conversation. Set by persona use.",
			PersonaOverridable: true, ManagedBy: "persona use",
		},
		{
			Key: "persona", Type: TypeString, Default: "obey",
			Group: GroupHidden, Title: "Persona prompt",
			Help:               "Set by the Personas screen.",
			PersonaOverridable: true, ManagedBy: "persona use",
		},
		{
			Key: "tui_mouse_enabled", Type: TypeBool, Default: false,
			Group: GroupHidden, Title: "TUI mouse capture",
			Help: "Set from the terminal app; it has no effect on this Mac app.", ManagedBy: "obey-voice TUI",
		},
		{
			Key: "tui_vim_enabled", Type: TypeBool, Default: false,
			Group: GroupHidden, Title: "TUI Vim input",
			Help: "Set from the terminal app; it has no effect on this Mac app.", ManagedBy: "obey-voice TUI",
		},
		{
			// Superseded by voice_frontend (D8), but still read: an unmigrated
			// config.yaml's true/false here decides voice_frontend's effective
			// value (nlms/off) whenever the new key is absent. Stays editable —
			// old tooling that only knows this key still works.
			Key: "voice_frontend_enabled", Type: TypeBool, Default: false,
			Group: GroupHidden, Title: "Voice front-end (legacy)",
			Help: "Superseded by voice_frontend (webrtc/nlms/off). Ignored once voice_frontend is set explicitly.",
		},
	}
}

func defaultWhisperCPPModelPath() string {
	return filepath.Join(DefaultModelsDir(), "whispercpp", "ggml-base.en.bin")
}

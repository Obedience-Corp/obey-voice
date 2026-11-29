# Testing
BUILDTOOL := "go run ./internal/buildutil"

[private]
default:
    @just --list --unsorted --justfile {{source_file()}}

# Unit + Docker integration only (CI-friendly core).
# Prefer `just test full` for the complete local suite.
[no-cd]
all: unit integration

# Full local suite: unit, Docker integration, voiceflow, speaker diarization
# (fixture + optional VHS), and audio crackle. Requires Docker for integration.
[no-cd]
full: unit integration voiceflow speakerflow audio-crackle
    @echo ""
    @echo "✓ just test full complete (unit + integration + voiceflow + speakerflow + audio-crackle)"

# Run unit tests only with dashboard
[no-cd]
unit:
    @{{BUILDTOOL}} test

# Managed decision lifecycle, including filesystem-backed startup fixtures.
# No models, Python, or inference dependencies are installed.
[no-cd]
decider-lifecycle:
    docker build -t obey-voice-decision-lifecycle:local tests/decider
    docker run --init --rm --read-only --memory=2g --cpus=2 --pids-limit=128 \
        --user 10001:10001 --tmpfs /tmp:rw,exec,size=2g,mode=1777 \
        -e HOME=/tmp/decision-home \
        -v "{{justfile_directory()}}:/workspace:ro" \
        obey-voice-decision-lifecycle:local \
        sh -c 'mkdir -p "$HOME" "$GOCACHE" "$GOMODCACHE" && exec go test -mod=readonly -p=2 -parallel=2 -race -count=1 -timeout=2m ./pkg/voiceagent/decider'

# Filesystem-free native proof, including SIGKILL and stopped inference workers.
[no-cd]
decider-lifecycle-native:
    GOMAXPROCS=2 go test -mod=readonly -p=2 -race -count=1 -timeout=60s -run '^(TestOwnedWorker|TestNativeSupervisor)' ./pkg/voiceagent/decider

# Run tests for a specific package
[no-cd]
pkg PACKAGE:
    go test ./internal/{{PACKAGE}}/... -v

# Run integration tests with dashboard (requires Docker)
[no-cd]
integration:
    @{{BUILDTOOL}} integration

# Run integration tests with verbose output
[no-cd]
integration-verbose:
    #!/usr/bin/env bash
    set -euo pipefail
    echo "Building Linux binary for containers..."
    mkdir -p bin/linux
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go build -tags=integration -o bin/linux/obey-voice ./cmd/obey-voice
    echo "Running container-based integration tests..."
    go test -v -tags=integration ./tests/integration/... -timeout 5m 2>&1

# Run fixture-audio voice flow tests (tagged integration, no Docker).
[no-cd]
voiceflow:
    #!/usr/bin/env bash
    set -euo pipefail
    go test -race -tags integration ./tests/voiceflow/... -count=1 -timeout 5m

# Multi-voice meeting diarization (real YouTube fixture + optional VHS GIF).
# Delegates to the root recipe so fixture fetch / demo stay in one place.
[no-cd]
speakerflow:
    just speakerflow

# Software crackle + playback layout regression suite (no hardware).
# Pins Studio Display mono-client crackle class: stereo upmix, expand, and
# underrun/impulse metrics. Also covered by CI: go test -race ./...
[no-cd]
audio-crackle:
    go test -race ./pkg/voiceagent/audio/... -count=1 -run 'Crackle|Expand|Choose|Pick|StudioDisplay|CallbackExpand|MultiChannelExpand|Whole|Chunk|FinalizeSegmentThen|Early|Pump|Analyze|Layout|DebugMetadataRecords'

# Live Kokoro regression: real model, real WAV sample counts for contractions.
# Requires Kokoro assets under models_dir (config.yaml / MODELS_DIR). Skips if missing.
# Pins: U+0329 token alias, no text mangling of wasn't/isn't/don't, full audio vs stock tokens.
[no-cd]
kokoro-contractions:
    go test -tags=integration ./pkg/voiceagent/tts/ -count=1 -run 'LiveKokoro' -timeout 5m -v

# Physical speaker → microphone acceptance. Requires a prebuilt convoflow
# binary and a scenario whose capture.microphone path is enabled. Runs are
# intentionally serial: two acoustic measurements cannot share a room.
[no-cd]
acoustic SCENARIO CONFIG RUNS:
    #!/usr/bin/env bash
    set -euo pipefail
    bin="${CONVOFLOW_BIN:-bin/convoflow}"
    [[ -x "$bin" ]] || { echo "error: $bin is not executable (set CONVOFLOW_BIN to the pinned convoflow binary)" >&2; exit 1; }
    for i in $(seq 1 {{RUNS}}); do
        "$bin" -scenario "{{SCENARIO}}" -fixture-config "{{CONFIG}}"
    done

# Compare two completed acoustic/work latency conditions. This is reported
# evidence only; the harness itself applies the population/provenance checks.
[no-cd]
work-latency-compare BASELINE WORKER:
    go run ./tests/convoflow -compare "{{BASELINE}},{{WORKER}}"

# Opt-in hardware playback on the real default device (Studio Display, etc.).
# Requires speakers; plays a short tone. Use after any pkg/voiceagent/audio change.
[no-cd]
audio-hardware:
    #!/usr/bin/env bash
    set -euo pipefail
    OBEY_VOICE_HARDWARE_AUDIO=1 go test -race ./pkg/voiceagent/audio/... -count=1 -run 'Hardware' -v -timeout 60s

# Build a pinned harness and reproducible local Kokoro fixtures/scenarios.
# Explicit model directory; does not read or change the installed user config.
[no-cd]
acoustic-prepare MODELS_DIR SUITE_DIR PROFILE="full":
    #!/usr/bin/env bash
    set -euo pipefail
    profile="{{PROFILE}}"
    case "$profile" in
        full|latency-brief) ;;
        *) echo "error: unknown acoustic fixture profile: $profile (expected full or latency-brief)" >&2; exit 2 ;;
    esac
    suite="{{SUITE_DIR}}"
    mkdir -p "$suite/bin" "$suite/fixtures"
    go build -tags "${CONVOFLOW_GO_TAGS:-}" -o "$suite/bin/convoflow" ./tests/convoflow
    go build -o "$suite/bin/golden-tts" ./cmd/golden-tts
    math_text="What is two plus two? Answer with just the number."
    if [[ "$profile" == latency-brief ]]; then
        math_text="What is two plus two?"
    fi
    texts=("What is the capital of France? Answer in one word." "$math_text" "Say hello in exactly three words." "Count from one to one hundred slowly and say every number.")
    names=(synth-01 synth-02 synth-03 counting)
    for i in 0 1 2 3; do
        "$suite/bin/golden-tts" -models-dir "{{MODELS_DIR}}" -voice af_heart -speed 1 -text "${texts[$i]}" -out "$suite/fixtures/${names[$i]}.wav"
    done
    "$suite/bin/golden-tts" -models-dir "{{MODELS_DIR}}" -voice af_heart -speed 1.25 -text "Wait." -out "$suite/fixtures/startup-short.wav"
    "$suite/bin/convoflow" -prepare-acoustic-suite "$suite/scenarios" -fixture-dir "$suite/fixtures"
    printf '%s\n' "$profile" > "$suite/bin/fixture-profile.txt"
    shasum -a 256 "$suite/bin/convoflow" > "$suite/binary.sha256"

# Collect 3 warmups + 30 physical turns per condition, serially, then compare.
# Use a different explicit CONFIG for each shared/independent endpoint pair.
[no-cd]
acoustic-pair CONFIG SUITE_DIR:
    #!/usr/bin/env bash
    set -euo pipefail
    suite="{{SUITE_DIR}}"
    mkdir -p "$suite/runs"
    pair="$(mktemp -d "$suite/runs/pair.XXXXXX")"
    trap 'echo "Acoustic pair artifacts: $pair"' EXIT
    "$suite/bin/convoflow" -scenario "$suite/scenarios/baseline-33.yaml" -fixture-config "{{CONFIG}}" -runs-dir "$pair/baseline"
    "$suite/bin/convoflow" -scenario "$suite/scenarios/worker-33.yaml" -fixture-config "{{CONFIG}}" -runs-dir "$pair/worker"
    baseline=("$pair"/baseline/*/metrics.json)
    worker=("$pair"/worker/*/metrics.json)
    "$suite/bin/convoflow" -compare "${baseline[0]},${worker[0]}" > "$pair/comparison.json"
    cat "$pair/comparison.json"

# Echo-only response, completion handoff and production barge-in controls.
[no-cd]
acoustic-controls CONFIG SUITE_DIR:
    #!/usr/bin/env bash
    set -euo pipefail
    suite="{{SUITE_DIR}}"
    for scenario in response completion interruption; do
        "$suite/bin/convoflow" -scenario "$suite/scenarios/$scenario.yaml" -fixture-config "{{CONFIG}}" -runs-dir "$suite/runs/controls"
    done

# Ordinary response echo-only control, then a bounded next listen with no stimulus.
[no-cd]
acoustic-response CONFIG SUITE_DIR STIMULUS_DEVICE="":
    "{{SUITE_DIR}}/bin/convoflow" -scenario "{{SUITE_DIR}}/scenarios/response.yaml" -fixture-config "{{CONFIG}}" -stimulus-device "{{STIMULUS_DEVICE}}" -runs-dir "{{SUITE_DIR}}/runs/response"

# One near-only full-question/short-word calibration; no synthesis or retries.
[no-cd]
acoustic-calibrate CONFIG SUITE_DIR STIMULUS_DEVICE="" DECODE_INPUTS="false":
    #!/usr/bin/env bash
    set -euo pipefail
    suite="{{SUITE_DIR}}"
    scenario=calibration
    case "{{DECODE_INPUTS}}" in
        false) ;;
        true) scenario=calibration-decodes ;;
        *) echo "error: DECODE_INPUTS must be true or false" >&2; exit 2 ;;
    esac
    if [[ ! -f "$suite/scenarios/$scenario.yaml" ]]; then
        echo "error: missing $scenario.yaml; prepare a suite with startup-short.wav and matching Wait. metadata using just test acoustic-prepare MODELS_DIR NEW_SUITE, or regenerate scenarios from complete retained fixtures" >&2
        exit 2
    fi
    mkdir -p "$suite/runs/calibration"
    attempt="$(mktemp -d "$suite/runs/calibration/attempt.XXXXXX")"
    trap 'echo "Calibration artifacts: $attempt"' EXIT
    "$suite/bin/convoflow" -scenario "$suite/scenarios/$scenario.yaml" -fixture-config "{{CONFIG}}" -stimulus-device "{{STIMULUS_DEVICE}}" -runs-dir "$attempt"

# Run both immediate-onset controls with the prepared binary and explicit config.
[no-cd]
acoustic-startup CONFIG SUITE_DIR:
    #!/usr/bin/env bash
    set -euo pipefail
    suite="{{SUITE_DIR}}"
    for scenario in startup-full startup-short; do
        if [[ ! -f "$suite/scenarios/$scenario.yaml" ]]; then
            echo "error: missing $scenario.yaml; run just test acoustic-prepare MODELS_DIR '$suite' to prepare startup controls" >&2
            exit 2
        fi
    done
    for scenario in startup-full startup-short; do
        "$suite/bin/convoflow" -scenario "$suite/scenarios/$scenario.yaml" -fixture-config "{{CONFIG}}" -runs-dir "$suite/runs/startup"
    done

# One physical turn with the explicitly configured TTS provider (e.g. native Qwen).
[no-cd]
acoustic-smoke CONFIG SUITE_DIR:
    "{{SUITE_DIR}}/bin/convoflow" -scenario "{{SUITE_DIR}}/scenarios/smoke.yaml" -fixture-config "{{CONFIG}}" -runs-dir "{{SUITE_DIR}}/runs/smoke"

# Offline detector diagnostics; offsets are seconds from the start of mic-in.wav.
# A successful command means replay completed, not that interruption passed.
[no-cd]
acoustic-vad ARTIFACT CONFIG ARM STIMULUS:
    OBEY_VOICE_VAD_CAPTURE="{{ARTIFACT}}" OBEY_VOICE_VAD_CONFIG="{{CONFIG}}" OBEY_VOICE_VAD_ARM_OFFSET="{{ARM}}" OBEY_VOICE_VAD_STIMULUS_OFFSET="{{STIMULUS}}" go test ./tests/convoflow -run '^TestReplaySavedBargeVAD$' -count=1 -v

# Replay saved ordered capture/reference operations through the current frontend.
# RUN_DIR may be a legacy run root or a direct acoustic artifact directory.
# Reports detector behavior; does not replace the physical interruption gate.
[no-cd]
acoustic-reprocess RUN_DIR CONFIG:
    OBEY_VOICE_FRONTEND_REPROCESS_RUN="{{RUN_DIR}}" OBEY_VOICE_VAD_CONFIG="{{CONFIG}}" go test ./tests/convoflow -run '^TestReprocessSavedFrontendTrace$' -count=1 -v

# Decode a complete saved WAV with local Parakeet, bypassing VAD/endpointing.
# Successful execution is diagnostic, not an acoustic acceptance pass.
[no-cd]
acoustic-transcribe MODELS_DIR WAV MODEL="tdt-0.6b-v2":
    env -u OBEY_VOICE_DECODE_F32LE OBEY_VOICE_DECODE_MODELS_DIR="{{MODELS_DIR}}" OBEY_VOICE_DECODE_WAV="{{WAV}}" OBEY_VOICE_DECODE_MODEL="{{MODEL}}" go test -tags=integration ./pkg/voiceagent/stt -run '^TestDecodeSavedParakeetWAV$' -count=1 -v

# Replay exact 16kHz mono float32 decoder input without WAV quantization.
[no-cd]
acoustic-transcribe-exact MODELS_DIR PCM MODEL="tdt-0.6b-v2":
    env -u OBEY_VOICE_DECODE_WAV OBEY_VOICE_DECODE_MODELS_DIR="{{MODELS_DIR}}" OBEY_VOICE_DECODE_F32LE="{{PCM}}" OBEY_VOICE_DECODE_MODEL="{{MODEL}}" go test -tags=integration ./pkg/voiceagent/stt -run '^TestDecodeSavedParakeetWAV$' -count=1 -v

# Replay processed WAV through production STT admission, endpointing and decoding.
# GAIN describes amplification already applied; OUTPUT_DIR must be a new directory.
[no-cd]
acoustic-stt MODELS_DIR WAV OUTPUT_DIR GAIN="1" CHUNK_SAMPLES="1600":
    OBEY_VOICE_STT_REPLAY_MODELS_DIR="{{MODELS_DIR}}" OBEY_VOICE_STT_REPLAY_WAV="{{WAV}}" OBEY_VOICE_STT_REPLAY_OUTPUT_DIR="{{OUTPUT_DIR}}" OBEY_VOICE_STT_REPLAY_GAIN="{{GAIN}}" OBEY_VOICE_STT_REPLAY_CHUNK_SAMPLES="{{CHUNK_SAMPLES}}" go test -tags=integration ./pkg/voiceagent/stt -run '^TestReplaySavedSTTLoop$' -count=1 -v

# Real Bubble Tea/pipeline host boundaries with controlled STT, 30 samples each.
# Hardware capture, inference and spoken acknowledgement are separate gates.
[no-cd]
work-host-timing:
    go test -race ./internal/tui -run '^TestWork(AdmissionToNextCaptureHostOverhead|QuietCompletionHostOverhead)$' -count=1 -v -timeout=60s

# Real native Silero reset across two streams, without devices or transcription.
[no-cd]
vad-reset MODELS_DIR FIXTURE:
    OBEY_VOICE_VAD_RESET_MODELS_DIR="{{MODELS_DIR}}" OBEY_VOICE_VAD_RESET_FIXTURE="{{FIXTURE}}" go test -race ./pkg/voiceagent/audio -run '^TestVADClearRestartsNativeTimeline$' -count=1 -v

# Repeated physical completion or interruption controls, using the existing pinned
# binary. NEW_OUTPUT must not exist; failures stop and retain the population.
[no-cd]
acoustic-control-population CONFIG SUITE_DIR SCENARIO NEW_OUTPUT STIMULUS_DEVICE="":
    "{{SUITE_DIR}}/bin/convoflow" -control-population "{{NEW_OUTPUT}}" -scenario "{{SUITE_DIR}}/scenarios/{{SCENARIO}}.yaml" -fixture-config "{{CONFIG}}" -stimulus-device "{{STIMULUS_DEVICE}}"

# Ordinary muted input/unmute and injected provider error/recovery, with real
# microphone and speaker evidence. These do not simulate a remote outage.
[no-cd]
acoustic-boundaries CONFIG SUITE_DIR STIMULUS_DEVICE="":
    #!/usr/bin/env bash
    set -euo pipefail
    suite="{{SUITE_DIR}}"
    for scenario in mute failure; do
        "$suite/bin/convoflow" -scenario "$suite/scenarios/$scenario.yaml" -fixture-config "{{CONFIG}}" -stimulus-device "{{STIMULUS_DEVICE}}" -runs-dir "$suite/runs/boundaries"
    done

# Pending recorded result held while muted, then real microphone speech revoking
# completion generation. Retains source provenance, scoped receipts and no replay.
[no-cd]
acoustic-completion-boundaries CONFIG SUITE_DIR STIMULUS_DEVICE="":
    #!/usr/bin/env bash
    set -euo pipefail
    suite="{{SUITE_DIR}}"
    for scenario in completion-mute completion-speech; do
        "$suite/bin/convoflow" -scenario "$suite/scenarios/$scenario.yaml" -fixture-config "{{CONFIG}}" -stimulus-device "{{STIMULUS_DEVICE}}" -runs-dir "$suite/runs/completion-boundaries"
    done

# A new directory per condition; no retry/replacement of failed observations.
acoustic-interruption-pair CONFIG SUITE_DIR RUNTIME_MANIFEST NEW_OUTPUT STIMULUS_DEVICE="":
    #!/usr/bin/env bash
    set -euo pipefail
    suite="{{SUITE_DIR}}"
    output="{{NEW_OUTPUT}}"
    mkdir "$output"
    "$suite/bin/convoflow" -control-population "$output/baseline" -scenario "$suite/scenarios/interruption.yaml" -fixture-config "{{CONFIG}}" -population-runtime "{{RUNTIME_MANIFEST}}" -stimulus-device "{{STIMULUS_DEVICE}}"
    "$suite/bin/convoflow" -control-population "$output/worker" -scenario "$suite/scenarios/interruption-worker.yaml" -fixture-config "{{CONFIG}}" -population-runtime "{{RUNTIME_MANIFEST}}" -stimulus-device "{{STIMULUS_DEVICE}}"
    "$suite/bin/convoflow" -compare-control-populations "$output/baseline,$output/worker" > "$output/comparison.json"

# Codex protocol, cancellation, history, worker routing and settings (no login).
[no-cd]
codex:
    go test -race ./pkg/voiceagent/brain ./pkg/voiceagent/config ./internal/discovery ./internal/persona ./internal/persona/runtime ./internal/tui -run 'Codex' -count=1

# Opt-in: real Codex login/inference, temporary workspace, no audio/config edits.
[no-cd]
codex-live:
    OBEY_VOICE_CODEX_LIVE=1 go test ./pkg/voiceagent/brain -run '^TestCodexLive' -count=1 -v

# Real TUI model/effort selection with disposable config and a metadata fixture.
[no-cd]
codex-ui:
    mkdir -p /tmp/obey-codex-settings
    vhs demos/codex-settings.tape

# Actual TUI /record with a finite acoustic fixture and local providers. Fresh
# ROOT isolates config/session/capture artifacts; no HOME override. F6 releases
# one utterance when PAIRS=0. PAIRS>0 runs the predeclared paired population.
[no-cd]
capture-terminal root fixture_config wav work="off" pairs="0" seed="7007":
    mkdir -p "{{root}}"
    go test -c -o "{{root}}/terminal.test" ./internal/tui
    OBEY_VOICE_CAPTURE_SOURCE_REVISION="$(git rev-parse HEAD)" OBEY_VOICE_CAPTURE_PROVIDER_ROOT="{{root}}" OBEY_VOICE_CAPTURE_PROVIDER_CONFIG="{{fixture_config}}" OBEY_VOICE_CAPTURE_PROVIDER_WAV="{{wav}}" OBEY_VOICE_CAPTURE_PROVIDER_WORK="{{work}}" OBEY_VOICE_CAPTURE_PROVIDER_PAIRS="{{pairs}}" OBEY_VOICE_CAPTURE_PROVIDER_SEED="{{seed}}" "{{root}}/terminal.test" -test.run '^TestRecordProviderTerminalHarness$' -test.v

# skills/comfyui-video against a fake localhost ComfyUI; no real server, models or GPU.
[no-cd]
comfyui-video-skill:
    python3 -I -B -m unittest discover -s scripts -p 'test_comfyui_video_skill.py'

# Optional-provider catalog, policy refusal and one real released-daemon Voice turn.
[no-cd]
obey:
    bash tests/obeydaemon/run.sh

# Quiet finite audio-artifact validation and cancellation (no devices or models).
[no-cd]
audio-jobs:
    go test -race ./pkg/voiceagent/audiojob ./cmd/obey-voice/cmd -run 'Test(Audio|Translation|Dubbing|Conversion|Waveform|LocalAudio|CancelOnArtifact|PublishExact|FailureAndCancellation|RejectBeforeInference|TerminalClassifies)'

# Guarded persona native audio contracts and existing Standard regressions.
# All live model/device checks remain explicit opt-ins.
[no-cd]
native-audio:
    go test -race ./pkg/voiceagent ./pkg/voiceagent/utterance/... ./pkg/voiceagent/chatmedia/... ./pkg/voiceagent/stt/... ./pkg/voiceagent/brain/... ./pkg/voiceagent/nativeaudio/... ./pkg/voiceagent/pipeline/... ./pkg/voiceagent/session/... ./internal/persona/... ./internal/tui/... ./internal/transcript/...

# Quiet finite-runtime lifecycle proof using explicit installed local assets.
[no-cd]
managed-audio-proof WORKER CONFIG REQUEST OUTPUT PROFILE:
    python3 docs/audio-jobs/probe/managed_runtime.py --worker "{{WORKER}}" --config "{{CONFIG}}" --request "{{REQUEST}}" --output "{{OUTPUT}}" --sandbox-profile "{{PROFILE}}"

# Quiet translation + reviewed dubbing round trip; fixture approval only.
[no-cd]
dubbing-proof WORKER CONFIG REQUEST OUTPUT PROFILE:
    sandbox-exec -f "{{PROFILE}}" python3 docs/audio-jobs/probe/dubbing_probe.py --worker "{{WORKER}}" --config "{{CONFIG}}" --request "{{REQUEST}}" --out "{{OUTPUT}}" --fixture-review-only

# Native waveform conversion and owned-process cancellation; no device or network.
[no-cd]
waveform-proof WORKER CONFIG REQUEST OUTPUT PROFILE:
    python3 docs/audio-jobs/probe/waveform_probe.py --worker "{{WORKER}}" --config "{{CONFIG}}" --request "{{REQUEST}}" --out "{{OUTPUT}}" --sandbox-profile "{{PROFILE}}"

# Opt-in ordinary native persona pipeline with synthetic recordings/software sink.
# Requires installed selected local Ollama; no model installation or device use.
[no-cd]
native-persona-proof FIXTURES RECEIPT COVERAGE:
    OBEY_NATIVE_AGENT_FIXTURE_DIR="{{FIXTURES}}" OBEY_NATIVE_AGENT_RECEIPT="{{RECEIPT}}" go test -count=1 -timeout 4m -covermode=atomic -coverpkg=./pkg/voiceagent/stt/...,./pkg/voiceagent/tts/...,./pkg/voiceagent/phonon/... -coverprofile="{{COVERAGE}}" ./internal/persona/runtime -run '^TestLiveNativeOrdinaryAgentAndHistory$' -v
    go run ./docs/native-audio/probe/factory-coverage --profile "{{COVERAGE}}" --receipt "{{RECEIPT}}" --out "{{RECEIPT}}.factories.json"

# Actual local Native invalid-voice/cancellation proof. Uses installed Ollama,
# synthetic input and software-only output; never starts a daemon or devices.
[no-cd]
native-persona-negative-proof RECEIPT:
    OBEY_NATIVE_NEGATIVE_RECEIPT="{{RECEIPT}}" go test -count=1 -timeout 2m ./pkg/voiceagent -run '^TestLiveNativeProviderNegativePaths$' -v

# Pinned installed Ollama/LFM3 context geometry and hard rejection. Synthetic
# WAVs only; no installs, daemon changes, config or audio devices.
[no-cd]
native-context-contract-proof RECEIPT:
    python3 docs/native-audio/probe/context_contract.py "{{RECEIPT}}"

# Identical licensed recording windows; text recognition only, no devices/downloads.
[no-cd]
audio-recognition WORKER SPEECH_CONFIG AUDIO_CONFIG AUDIO_DIR ANNOTATIONS OUTPUT PROFILE:
    python3 -m unittest discover -s scripts -p 'test_compare_audio_recognition.py'
    python3 scripts/compare-audio-recognition.py --worker "{{WORKER}}" --speech-config "{{SPEECH_CONFIG}}" --audio-config "{{AUDIO_CONFIG}}" --audio-dir "{{AUDIO_DIR}}" --annotations "{{ANNOTATIONS}}" --output "{{OUTPUT}}" --sandbox-profile "{{PROFILE}}"

# Explicit installed reference environment/models; geometry is not qualification.
[no-cd]
audio-alignment PYTHON PROVIDER MODEL COMPARISON OUTPUT PROFILE:
    "{{PYTHON}}" -m unittest discover -s scripts -p 'test_ctc_path.py'
    "{{PYTHON}}" -m unittest discover -s scripts -p 'test_alignment_metrics.py'
    sandbox-exec -f "{{PROFILE}}" "{{PYTHON}}" docs/audio-jobs/probe/compare_alignment.py --provider "{{PROVIDER}}" --model "{{MODEL}}" --comparison "{{COMPARISON}}" --output "{{OUTPUT}}"

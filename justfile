#!/usr/bin/env just --justfile
# Obey Voice — ultra-low-latency voice assistant for AI coding (engine; formerly samantha)

set dotenv-load := true

BUILDTOOL := "go run ./internal/buildutil"
binary_name := "obey-voice"
bin_dir := "bin"

# Modules
[doc('Native desktop builds, checks, and isolated UI fixtures')]
mod desktop '.justfiles/desktop.just'

[doc('Testing (unit, integration, dashboard)')]
mod test '.justfiles/test.just'

[doc('Voice & audio setup')]
mod voice '.justfiles/voice.just'

[doc('Release (tag, publish, formula sha)')]
mod release '.justfiles/release.just'

[doc('Latency benchmarks and the recorded utterance corpus')]
mod bench '.justfiles/bench.just'

[doc('Opt-in local conversation flow (real Ollama live+worker, kept artifacts)')]
mod convoflow '.justfiles/convoflow.just'

# Flat dev utilities
import '.justfiles/dev.just'

[private]
default:
    #!/usr/bin/env bash
    echo "Obey Voice — Give Claude a voice (Go)"
    echo ""
    just --list --unsorted

# Build (vet + compile via dashboard)
build:
    @{{BUILDTOOL}} build

# Color README walkthrough with disposable data and scripted voice activity.
demo: demo-readme

# Original live Ollama/tool-call recording (requires an installed local model).
demo-tool-calls: build
    #!/usr/bin/env bash
    set -euo pipefail
    vhs demos/tool-calls.tape
    just _optimize-demo-gif demos/tool-calls.gif

# Voice meter animation demo (listening / hearing / speaking).
# Matches festival/termcast tapes: shell-exported color env, raw VHS GIF.
# Important: clear NO_COLOR from the parent env — agent/CI shells often set it
# and lipgloss then emits monochrome frames.
demo-voice-meter: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/voice-meter.tape
    ls -lh demos/voice-meter.gif

# Managed Qwen provider selection + nine model-native voices in Settings.
# Uses a disposable completion-marker fixture; no model download is required.
demo-qwen-voices: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/qwen-voices.tape
    just _optimize-demo-gif demos/qwen-voices.gif
    ls -lh demos/qwen-voices.gif

# A new install with nothing set up: Ollama off, started, then a choice of
# models. Stand-in Ollama with invented models, disposable HOME.
demo-first-run: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/first-run.tape
    just _optimize-demo-gif demos/first-run.gif
    ls -lh demos/first-run.gif

# Settings walkthrough: the sidebar of sections, lists drawn whole, choice
# rows, the volume slider. Fake Qwen fixture; no download.
demo-settings-sidebar: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/settings-sidebar.tape
    just _optimize-demo-gif demos/settings-sidebar.gif
    ls -lh demos/settings-sidebar.gif

# Two devices with conversations of their own on one computer: pairing, and a
# cut network coming back. Real host and windows, scripted model, needs tmux.
# Also writes bin/host-window.mp4.
demo-host-window: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR -u TMUX \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/host-window.tape
    ls -lh demos/host-window.gif bin/host-window.mp4

# A conversation on one computer spoken to and heard at another, with its sound:
# bin/connected-sound.mp4. Real speech recognition, voices and Ollama model, with
# files for the microphone and speaker. Needs tmux, ffmpeg and uv.
demo-connected-sound: build
    uv run --with pillow demos/fixtures/connected-sound.py bin/obey-voice bin/connected-sound.mp4

# Turning a computer on for the others, and pairing, allowing and talking from a
# second one, all from the start menu: bin/setup-devices.mp4. Needs what
# demo-connected-sound needs, and starts a background service of its own.
demo-setup-devices: build
    uv run --with pillow demos/fixtures/setup-devices.py bin/obey-voice bin/setup-devices.mp4
    ffmpeg -v error -y -i bin/setup-devices.mp4 -vf "fps=5,scale=1260:-1:flags=lanczos,split[a][b];[a]palettegen=max_colors=48:stats_mode=diff[p];[b][p]paletteuse=dither=none:diff_mode=rectangle" demos/setup-devices.gif
    ls -lh bin/setup-devices.mp4 demos/setup-devices.gif

# The desktop app on two computers: turned on, paired, talked to, left, saved.
# Needs a Linux computer to draw both on and be the second: demos/README.md.
demo-desktop-devices engine what="bin/desktop-devices.mp4":
    uv run --with pillow demos/fixtures/desktop-devices.py {{ quote(engine) }} {{ quote(what) }}
    [ ! -f {{ quote(what) }} ] || ffmpeg -v error -y -i {{ quote(what) }} -vf "fps=4,scale=1248:-1:flags=lanczos,split[a][b];[a]palettegen=max_colors=128:stats_mode=full[p];[b][p]paletteuse=dither=none:diff_mode=rectangle" demos/desktop-devices.gif

# Muse Spark Settings: Model lists the Muse catalog and saves the choice.
# Stand-in muse with an invented catalog; no inference or audio.
demo-muse-settings: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/muse-settings.tape
    grep -q '^muse_spark_model: demo-small-1$' /tmp/obey-muse-settings/config.yaml
    just _optimize-demo-gif demos/muse-settings.gif
    ls -lh demos/muse-settings.gif

# Conversation TUI: live thinking, then Ctrl+K to keep it in the thread.
# Scripts bus events (no live mic/model). Unsets NO_COLOR so VHS paints color.
# Conversation TUI: /record talk seals events.jsonl (scripted admit error).
demo-conversation-record: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/conversation-record.tape
    just _optimize-demo-gif demos/conversation-record.gif
    ls -lh demos/conversation-record.gif

demo-think-blocks: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/think-blocks.tape
    just _optimize-demo-gif demos/think-blocks.gif
    ls -lh demos/think-blocks.gif

demo-think-empty: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/think-empty.tape
    just _optimize-demo-gif demos/think-empty.gif
    ls -lh demos/think-empty.gif

demo-launcher-notice: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    go test -c -o bin/demo-terminal.test ./cmd/obey-voice/cmd
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/launcher-notice.tape
    vhs demos/launcher-notice-short.tape
    just _optimize-demo-gif demos/launcher-notice.gif
    just _optimize-demo-gif demos/launcher-notice-short.gif
    ls -lh demos/launcher-notice.gif demos/launcher-notice-short.gif demos/frames/launcher-notice.png demos/frames/launcher-notice-open.png demos/frames/launcher-notice-short.png demos/frames/launcher-notice-short-scrolled.png

demo-workers: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    go test -c -o bin/demo-terminal.test ./cmd/obey-voice/cmd
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/workers.tape
    just _optimize-demo-gif demos/workers.gif
    ls -lh demos/workers.gif demos/frames/workers-list.png demos/frames/workers-detail.png

# Workers manager: stop a task whose fixture worker is slow to return (real job table, no model).
demo-workers-stopping: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    go test -c -o bin/demo-terminal.test ./cmd/obey-voice/cmd
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/workers-stopping.tape
    just _optimize-demo-gif demos/workers-stopping.gif
    ls -lh demos/workers-stopping.gif demos/frames/workers-stopping.png demos/frames/workers-stopped.png demos/frames/workers-stopped-detail.png

# Workers manager: a job whose tools keep returning the same output (fixture, no model).
demo-workers-same-output: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    go test -c -o bin/demo-terminal.test ./cmd/obey-voice/cmd
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/workers-same-output.tape
    just _optimize-demo-gif demos/workers-same-output.gif
    ls -lh demos/workers-same-output.gif demos/frames/workers-same-output.png demos/frames/workers-same-output-detail.png

# Browse sessions: view a saved conversation read-only, then delete one.
# Fixture sessions in a disposable install; nothing is opened or spoken.
demo-sessions-browse: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    go test -c -o bin/demo-terminal.test ./cmd/obey-voice/cmd
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/sessions-browse.tape
    just _optimize-demo-gif demos/sessions-browse.gif
    ls -lh demos/sessions-browse.gif demos/frames/sessions-browse-*.png

# Conversation: animated background work beside listening, then Ctrl+W detail.
# Scripted bus events and a fixture worker; no mic or model required.
demo-work-cue: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/work-cue.tape
    just _optimize-demo-gif demos/work-cue.gif
    ls -lh demos/work-cue.gif demos/frames/work-cue-*.png

# Conversation: a background job made to answer early, its row marked cut short.
# Scripted bus events; no mic or model required.
demo-work-cut-short: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/work-cut-short.tape
    just _optimize-demo-gif demos/work-cut-short.gif
    ls -lh demos/work-cut-short.gif demos/frames/work-cut-short.png

# Conversation: a running job corrected with /work tell, its row marked "correction included".
# Scripted bus events; no mic or model required.
demo-work-tell: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/work-tell.tape
    ls -lh demos/work-tell.gif demos/frames/work-tell-accepted.png demos/frames/work-tell-included.png demos/frames/work-tell-done.png

# Conversation: a running job asked for its report with /work report, its row marked "reporting".
# Scripted bus events; no mic or model required.
demo-work-report: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/work-report.tape
    ls -lh demos/work-report.gif demos/frames/work-report-running.png demos/frames/work-report-reporting.png demos/frames/work-report-done.png

# Settings → Persona: list seeded agents and switch active persona.
demo-persona-switch: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/persona-switch.tape
    just _optimize-demo-gif demos/persona-switch.gif
    ls -lh demos/persona-switch.gif

# Duet harness: scripted multi-instance conversation in tmux with full
# artifact capture (tests/duet/README.md). Usage: just duet crosstalk
duet scenario="crosstalk" *flags="": build
    go run ./tests/duet -scenario tests/duet/scenarios/{{scenario}}.yaml {{flags}}

# Persona form: p previews the selected voice; Tab lists prompt variables.
demo-persona-form-ux: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/persona-form-ux.tape
    just _optimize-demo-gif demos/persona-form-ux.gif
    # Keep the documented variable-picker still in sync with the sanitized GIF.
    ffmpeg -y -loglevel error -sseof -0.2 -i demos/persona-form-ux.gif -frames:v 1 demos/frames/persona-variable-picker.png
    ls -lh demos/persona-form-ux.gif

# Personas → Create: boxed form wizard + vim system-prompt editor.
demo-persona-create: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/persona-create.tape
    just _optimize-demo-gif demos/persona-create.gif
    ls -lh demos/persona-create.gif

# Typed "Hey Obey, …" while Anika writes: her reply keeps going as a job
# and arrives later. Live local Ollama (inkling-2-mini-uncensored), text only.
demo-talk-while-working: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/talk-while-working.tape
    just _optimize-demo-gif demos/talk-while-working.gif
    ls -lh demos/talk-while-working.gif

# A failed foreground tool call while the turn carries on (loopback model, disposable HOME).
demo-tool-failure: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/tool-failure.tape
    just _optimize-demo-gif demos/tool-failure.gif
    ls -lh demos/tool-failure.gif

# Opt-in live managed-Qwen gate. Requires the managed model to have already
# been installed with `obey-voice models ensure --tts`; outputs remain available
# for listening instead of disappearing with the Go test temp directory.
qwen-live:
    #!/usr/bin/env bash
    set -euo pipefail
    cache="${XDG_CACHE_HOME:-$HOME/.cache}"
    out="${OBEY_VOICE_QWEN_SMOKE_DIR:-$cache/obey-voice/smoke/qwen}"
    mkdir -p "$out"
    OBEY_VOICE_QWEN_REAL_MODEL=1 OBEY_VOICE_QWEN_SMOKE_DIR="$out" \
        go test -tags=integration -count=1 -timeout 30m -v ./pkg/voiceagent/tts \
        -run '^TestLiveManagedQwenVoiceMatrix$'
    echo "Qwen smoke WAVs: $out"

# Main launcher + Meeting recorder (notes, ★ bookmarks, voice EQ). Full color.
demo-meeting: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/meeting.tape
    ls -lh demos/meeting.gif

# Calibre Library browser/viewer (browse → detail → search → audiobook).
# Uses demos/fixtures/fake-calibredb so recording does not need a real library.
demo-library: build
    #!/usr/bin/env bash
    set -euo pipefail
    chmod +x demos/fixtures/fake-calibredb
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/library.tape
    just _optimize-demo-gif demos/library.gif
    ls -lh demos/library.gif

# Meeting route picker + Speaker settings (camp discovery UX). Full color.
# Uses demos/fixtures/camp so recording does not need a real camp registry.
demo-meeting-route-speaker: build
    #!/usr/bin/env bash
    set -euo pipefail
    chmod +x demos/fixtures/camp
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/meeting-route-speaker.tape
    ls -lh demos/meeting-route-speaker.gif

# Multi-voice meeting conversation + speaker analysis status (VHS).
demo-meeting-speakers: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR \
        CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor \
        vhs demos/meeting-speakers.tape
    ls -lh demos/meeting-speakers.gif

# Download the multi-speaker YouTube meeting clip (first 90s only, 16 kHz mono).
# Source: https://www.youtube.com/watch?v=lBVtvOpU80Q (~43 min full video — we
# only pull 0:00–1:30). Stored in a shared user cache so worktrees reuse it:
#   ${XDG_CACHE_HOME:-$HOME/.cache}/obey-voice/fixtures/meetings/
# Override with OBEY_VOICE_FIXTURE_CACHE=… or FORCE_FETCH=1 to re-download.
fetch-meeting-fixture:
    #!/usr/bin/env bash
    set -euo pipefail
    chmod +x scripts/fetch-meeting-fixture.sh
    ./scripts/fetch-meeting-fixture.sh

# Download a multi-speaker Zoom clip (source 4:00–5:30, 16 kHz mono).
# Source: https://www.youtube.com/watch?v=DQlWDqosj0E
# Roster: tests/speakerflow/zoom-call-roster.json
fetch-zoom-fixture:
    #!/usr/bin/env bash
    set -euo pipefail
    chmod +x scripts/fetch-zoom-fixture.sh
    ./scripts/fetch-zoom-fixture.sh

# Diarization integration against real multi-voice meeting audio.
#
# 1. Ensures the shared-cache YouTube fixture (auto-fetch once if missing)
# 2. Runs tests/speakerflow
# 3. Refreshes demos/meeting-speakers.gif when `vhs` is installed
#    (skip with SPEAKERFLOW_SKIP_VHS=1)
#
# Also available as: just test speakerflow  (and as part of just test full)
speakerflow:
    #!/usr/bin/env bash
    set -euo pipefail
    # Resolve shared cache path (same rules as scripts/fetch-meeting-fixture.sh).
    if [[ -n "${OBEY_VOICE_MEETING_FIXTURE:-}" ]]; then
        fixture="$OBEY_VOICE_MEETING_FIXTURE"
    else
        # App cache slug matches config.AppSlug / fetch-meeting-fixture.sh —
        # never the retired `obey-voice` slug (WI-afaf92).
        if [[ -n "${OBEY_VOICE_FIXTURE_CACHE:-}" ]]; then
            cache="${OBEY_VOICE_FIXTURE_CACHE}"
        elif [[ -n "${XDG_CACHE_HOME:-}" ]]; then
            cache="${XDG_CACHE_HOME}/obey-voice/fixtures/meetings"
        else
            cache="${HOME}/.cache/obey-voice/fixtures/meetings"
        fi
        fixture="${cache}/product-marketing-meeting-90s.wav"
    fi
    if [[ ! -f "$fixture" ]]; then
        echo "shared fixture missing — fetching once into cache…"
        just fetch-meeting-fixture
    fi
    if [[ ! -f "$fixture" ]]; then
        echo "fixture still missing after fetch: $fixture" >&2
        exit 1
    fi
    echo "==> speakerflow: using $fixture"
    echo "==> speakerflow: native fixture tests"
    go test -tags=speakerflow -count=1 -timeout 3m -v ./tests/speakerflow/...
    if [[ "${SPEAKERFLOW_SKIP_VHS:-}" == "1" ]]; then
        echo "==> speakerflow: skipping VHS (SPEAKERFLOW_SKIP_VHS=1)"
        exit 0
    fi
    if ! command -v vhs >/dev/null 2>&1; then
        echo "==> speakerflow: vhs not installed — skip meeting-speakers.gif refresh"
        echo "    install vhs to auto-update demos/meeting-speakers.gif"
        exit 0
    fi
    echo "==> speakerflow: refreshing demos/meeting-speakers.gif"
    just demo-meeting-speakers

[private]
_optimize-demo-gif path:
    #!/usr/bin/env bash
    set -euo pipefail
    gif="{{path}}"
    demo_tmp="$(mktemp -d /tmp/obey-voice-demo.XXXXXX)"
    palette="$demo_tmp/palette.png"
    optimized="$demo_tmp/output.gif"
    trap 'rm -rf "$demo_tmp"' EXIT
    # Optional compact pass for README weight — prefer full palette.
    ffmpeg -y -loglevel error -i "$gif" \
        -vf "fps=20,scale=1000:-1:flags=lanczos,palettegen=max_colors=256:stats_mode=full" \
        "$palette"
    ffmpeg -y -loglevel error -i "$gif" -i "$palette" \
        -lavfi "fps=20,scale=1000:-1:flags=lanczos,paletteuse=dither=bayer:bayer_scale=3:diff_mode=rectangle" \
        "$optimized"
    mv "$optimized" "$gif"
    ls -lh "$gif"

# Install this checkout with bundled native libraries; no tag or release required.
# Set OBEY_VOICE_SKIP_MODELS_ENSURE=1 to reuse existing models without downloading.
install:
    @{{BUILDTOOL}} install

# Dev install replacement, incomplete payload, and startup-failure regression tests.
install-test:
    go test ./internal/buildutil/...

# Build and run with any args
run *ARGS: build
    ./{{bin_dir}}/{{binary_name}} {{ARGS}}

# Talk to Obey Voice (full voice mode)
talk: build
    ./{{bin_dir}}/{{binary_name}}

# Full pipeline: clean, build, then the complete test suite
# (unit + Docker integration + voiceflow + speakerflow/VHS + audio-crackle).
all:
    just clean
    just build
    just test full

# Clean build artifacts
clean:
    @{{BUILDTOOL}} clean

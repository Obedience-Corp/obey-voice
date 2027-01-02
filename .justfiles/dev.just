# Development utilities (imported flat into root)

# Regenerate public synthetic audio controls without personal config or playback.
public-audio-fixtures MODELS_DIR:
    python3 scripts/generate_public_audio_fixtures.py --models-dir "{{MODELS_DIR}}"

# Lint and format (golangci-lint enabled set lives in .golangci.yml)
lint:
    #!/usr/bin/env bash
    set -euo pipefail
    go fmt ./...
    go vet ./...
    if command -v golangci-lint >/dev/null 2>&1; then
        golangci-lint run ./...
    else
        echo "golangci-lint not installed — skipping (install: https://golangci-lint.run/welcome/install/)"
    fi

# Update and tidy dependencies
deps:
    go get -u ./...
    go mod tidy

# Watch for changes and rerun (requires entr)
watch:
    find . -name '*.go' | entr -r go run ./cmd/obey-voice

# Live context growth and compaction in the real TUI, using a loopback fixture.
demo-context-meter: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/context-meter.tape
    just _optimize-demo-gif demos/context-meter.gif

# Timer row in the real TUI with seeded timers; one fires on camera.
demo-timers: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/timers.tape
    just _optimize-demo-gif demos/timers.gif

# Esc stops a running reply in the real TUI, using the loopback fixture.
demo-esc-stop: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/esc-stop.tape
    just _optimize-demo-gif demos/esc-stop.gif
    ls -lh demos/esc-stop.gif

# A reply spoken once its voice has loaded, and a second conversation that has it at once.
demo-voice-stays-loaded: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/voice-stays-loaded.tape
    just _optimize-demo-gif demos/voice-stays-loaded.gif
    ls -lh demos/voice-stays-loaded.gif

# Take a persona out of a conversation, so its name is only a name.
demo-conversation-members: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/conversation-members.tape
    python3 demos/fixtures/conversation-members.py --verify
    just _optimize-demo-gif demos/conversation-members.gif
    ls -lh demos/conversation-members.gif

# Ctrl+L stops and starts listening in the real TUI, with a microphone that is a script.
demo-mic-key: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/mic-key.tape
    just _optimize-demo-gif demos/mic-key.gif

# Record a meeting from a chat and come back to it, with a scripted recorder.
demo-meeting-from-chat: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/meeting-from-chat.tape
    just _optimize-demo-gif demos/meeting-from-chat.gif
    ls -lh demos/meeting-from-chat.gif

# Persona form: inline work and the Job control row, on a disposable persona.
demo-persona-work-rows: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/persona-work-rows.tape
    just _optimize-demo-gif demos/persona-work-rows.gif
    ls -lh demos/persona-work-rows.gif

# Keep jobs in the project folder: the Settings switch and a persona's own choice.
demo-jobs-folder: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/jobs-folder.tape
    just _optimize-demo-gif demos/jobs-folder.gif
    ls -lh demos/jobs-folder.gif

# Color recording of the real persona model list, using disposable Settings.
demo-persona-model-view: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p demos/frames
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/persona-model-view.tape
    # Extract settled frames from the recording; browser screenshots can catch a repaint.
    ffmpeg -y -loglevel error -ss 1 -i demos/persona-model-view.gif -frames:v 1 demos/frames/persona-model-view.png
    ffmpeg -y -loglevel error -ss 5 -i demos/persona-model-view.gif -frames:v 1 demos/frames/persona-model-inherited.png
    ffmpeg -y -loglevel error -ss 13 -i demos/persona-model-view.gif -frames:v 1 demos/frames/persona-model-claude.png
    ffmpeg -y -loglevel error -ss 18 -i demos/persona-model-view.gif -frames:v 1 demos/frames/persona-model-edit.png
    ls -lh demos/persona-model-view.gif

# Persona form lists pi and Obey models while ollama is the app's brain.
# Stand-in pi and obey serve invented catalogs; disposable HOME under /tmp.
demo-persona-provider-models: build
    #!/usr/bin/env bash
    set -euo pipefail
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/persona-provider-models.tape
    saved=/tmp/obey-persona-provider-models/.obey/agents/voice/obey-voice/personas/scout/persona.yaml
    grep -q '^    obey_provider: router$' "$saved"
    grep -q '^    model: vendor-a/small-2$' "$saved"
    just _optimize-demo-gif demos/persona-provider-models.gif
    ls -lh demos/persona-provider-models.gif

# Record the README hero in color without user config, audio, or inference.
demo-readme: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p docs/images
    env -u NO_COLOR -u CLICOLOR CLICOLOR_FORCE=1 FORCE_COLOR=1 \
        TERM=xterm-256color COLORTERM=truecolor vhs demos/readme.tape
    python3 demos/fixtures/readme.py --verify
    just _optimize-demo-gif docs/images/tui.gif

# Review image/GIF pasting and conversation display with a silent fixture provider.
[no-cd]
demo-chat-images:
    mkdir -p bin demos/frames
    go test -c -o bin/chat-media.test ./internal/tui
    vhs demos/chat-images.tape

# Add a Drama 3 voice from the Personas form, with a simulated microphone.
[no-cd]
demo-add-voice:
    mkdir -p bin
    go test -c -o bin/add-voice.test ./internal/tui
    vhs demos/add-voice.tape
    vhs demos/add-voice-computer-sound.tape
    just _optimize-demo-gif demos/add-voice.gif
    just _optimize-demo-gif demos/add-voice-computer-sound.gif

# Add a phone with the QR code in Use on another device: an invented computer and phone.
[no-cd]
demo-host-scan:
    mkdir -p bin
    go test -c -o bin/host-scan.test ./internal/tui
    vhs demos/host-scan.tape
    just _optimize-demo-gif demos/host-scan.gif

# Install Drama 3 from Settings in a throwaway HOME; needs DRAMA3_MODEL, a complete model file.
[no-cd]
demo-install-drama-3: build
    vhs demos/install-drama-3.tape
    just _optimize-demo-gif demos/install-drama-3.gif

# Review the picture panel (/image, copy, save) with a fake clipboard and viewer.
[no-cd]
demo-picture-actions:
    mkdir -p bin demos/frames
    go test -c -o bin/chat-media.test ./internal/tui
    vhs demos/picture-actions.tape

# Review the Settings → Tools picture-maker rows in a throwaway HOME.
[no-cd]
demo-picture-settings:
    mkdir -p demos/frames
    go build -o bin/obey-voice ./cmd/obey-voice
    vhs demos/picture-settings.tape

# Review worker image/GIF replies using the real TUI with silent fixtures.
[no-cd]
demo-agent-images:
    mkdir -p bin demos/frames
    go test -c -o bin/chat-media.test ./internal/tui
    vhs demos/agent-images.tape

# Review a worker reply whose picture references end its line.
[no-cd]
demo-agent-images-end-of-line:
    mkdir -p bin
    go test -c -o bin/chat-media.test ./internal/tui
    vhs demos/agent-images-end-of-line.tape

# Review a task's picture in the worker view using the real TUI.
[no-cd]
demo-worker-pictures:
    mkdir -p bin
    go test -c -o bin/chat-media.test ./internal/tui
    vhs demos/worker-pictures.tape
    just _optimize-demo-gif demos/worker-pictures.gif

# Review @path completion and @path routing with a disposable campaign fixture.
[no-cd]
demo-chat-path-completion:
    mkdir -p bin
    go test -c -o bin/chat-path-completion.test ./internal/tui
    vhs demos/chat-path-completion.tape

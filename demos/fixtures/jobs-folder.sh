#!/usr/bin/env bash
# Launch the real TUI with one disposable persona. No model, audio, or credentials:
# the child gets a fresh HOME and a PATH without provider CLIs.
set -euo pipefail
demo_home=/tmp/obey-voice-jobs-folder-demo
rm -rf /tmp/obey-voice-jobs-folder-demo
demo_config="$demo_home/.obey/agents/voice/obey-voice"
mkdir -p "$demo_home/project" "$demo_config/personas/lumen"
cat > "$demo_config/config.yaml" <<YAML
brain_provider: ollama
ollama_host: http://127.0.0.1:1
ollama_model: local-model
user_display_name: Alex
work_dir: $demo_home/project
tts_provider: kokoro
tts_voice: af_heart
active_persona: lumen
agent_name: Lumen
voice_worker_provider: ollama
voice_worker_model: worker-model
voice_tools_enabled: true
YAML
cat > "$demo_config/personas/lumen/persona.yaml" <<'YAML'
schema: obey-voice.persona.v1
id: lumen
display_name: Lumen
brain:
  provider: ollama
  model: local-model
tts:
  provider: kokoro
  voice: af_heart
prompts:
  persona: obey
YAML
env -i HOME="$demo_home" PATH="$PWD/bin:/usr/bin:/bin" TERM=xterm-256color \
    COLORTERM=truecolor CLICOLOR_FORCE=1 FORCE_COLOR=1 OBEY_VOICE_COLOR_PROFILE=truecolor \
    ./bin/obey-voice -t -n || true
grep voice_worker_boundary "$demo_config/config.yaml" || echo "voice_worker_boundary: not saved"
cd "$demo_config/personas" && grep -r worker_boundary . || echo "worker_boundary: not saved"

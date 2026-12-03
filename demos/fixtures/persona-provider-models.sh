#!/usr/bin/env bash
# Persona form: pi and Obey models while ollama is the app's brain. Disposable
# HOME; stand-in pi and obey serve invented catalogs. No model, audio or
# credentials, and no real provider CLI is on PATH.
set -euo pipefail
repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
rm -rf /tmp/obey-persona-provider-models
demo_home=/tmp/obey-persona-provider-models
demo_config="$demo_home/.obey/agents/voice/obey-voice"
mkdir -p "$demo_config/personas/scout" "$demo_home/work"
cat > "$demo_config/config.yaml" <<YAML
brain_provider: ollama
ollama_host: http://127.0.0.1:1
ollama_model: local-model
user_display_name: Alex
work_dir: $demo_home/work
tts_provider: kokoro
tts_voice: af_heart
active_persona: scout
agent_name: Scout
YAML
cat > "$demo_config/personas/scout/persona.yaml" <<'YAML'
schema: obey-voice.persona.v1
id: scout
display_name: Scout
tts:
  provider: kokoro
  voice: af_heart
prompts:
  persona: obey
YAML
env -i HOME="$demo_home" PATH="$repo/demos/fixtures/persona-provider-models:/usr/bin:/bin" \
    TERM=xterm-256color COLORTERM=truecolor CLICOLOR_FORCE=1 FORCE_COLOR=1 OBEY_VOICE_COLOR_PROFILE=truecolor \
    OBEY_VOICE_WORK_DIR="$demo_home/work" \
    "$repo/bin/obey-voice" -t -n

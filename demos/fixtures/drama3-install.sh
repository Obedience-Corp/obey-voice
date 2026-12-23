#!/usr/bin/env bash
# Open the app in a throwaway HOME where Drama 3 is chosen and its model file is 300 MB short of complete.
# The install is real: the engine comes from its release and the rest of the model from Hugging Face.
# Set DEMO_DIR to a folder on the model's drive, so the copy is instant and takes no space.
#   DEMO_DIR=/path DRAMA3_MODEL=path/to/drama-3-backbone-8bit-experts-Q4_K_S.gguf demos/fixtures/drama3-install.sh
set -euo pipefail
app="$(cd "$(dirname "$0")/../.." && pwd)/bin/obey-voice"
model="${DRAMA3_MODEL:?set it to a complete Drama 3 model file}"
home="$(mktemp -d "${DEMO_DIR:-/tmp}/obey-voice-drama3-demo.XXXXXX")"
trap 'rm -f "$part" "${part%.part}"' EXIT
export HOME="$home" OBEY_VOICE_COLOR_PROFILE=truecolor
mkdir -p "$home/.obey/agents/voice/obey-voice/sessions" "$home/models/drama-3"
part="$home/models/drama-3/$(basename "$model").part"
if [[ "$(uname)" == Darwin ]]; then cp -c "$model" "$part"; else cp --reflink=auto "$model" "$part"; fi
python3 -c 'import os, sys; os.truncate(sys.argv[1], os.path.getsize(sys.argv[1]) - 300_000_000)' "$part"
cat > "$home/.obey/agents/voice/obey-voice/config.yaml" <<EOF
brain_provider: ollama
ollama_host: http://127.0.0.1:1
ollama_model: demo-model
tts_provider: kokoro
models_dir: $home/models
agent_name: Samantha
EOF
cd "$home"
"$app" -t -n

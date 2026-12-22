package config

import (
	"path/filepath"
	"slices"
)

// Drama3ProviderName selects Fish Audio's Drama 3 for one batch render. It is
// not a tts_provider value: beside a chat model that is writing, it generates
// speech slower than it plays.
const Drama3ProviderName = "drama-3"

// Drama3VoicesSubdir is where registered Drama 3 voices live under models_dir.
const Drama3VoicesSubdir = "drama-3-voices"

// Drama3VoicesDir is the registered-voice store under modelsDir.
func Drama3VoicesDir(modelsDir string) string { return filepath.Join(modelsDir, Drama3VoicesSubdir) }

// RenderTTSProviders is every engine --tts-provider accepts on a batch render:
// the ones a conversation can use, plus Drama 3.
func RenderTTSProviders() []string {
	return append(slices.Clone(ttsProviderEnum()), Drama3ProviderName)
}

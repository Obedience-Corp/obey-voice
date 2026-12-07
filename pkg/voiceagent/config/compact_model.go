package config

import "strings"

// CompactModelOf is the Ollama model that summarizes cfg's conversation when
// it is compacted, or "" for the conversation's own model. compact_model
// wins. Empty uses the worker model when the worker runs on Ollama on the
// same server: it is the smaller model already chosen for background work,
// and a compaction reads the whole conversation.
func CompactModelOf(cfg *Config) string {
	if cfg == nil {
		return ""
	}
	if model := strings.TrimSpace(cfg.CompactModel); model != "" {
		return model
	}
	if VoiceWorkerProviderOf(cfg) != "ollama" {
		return ""
	}
	if host := strings.TrimSpace(cfg.VoiceWorkerOllamaHost); host != "" && !sameOllamaHost(host, cfg.OllamaHost) {
		return ""
	}
	return strings.TrimSpace(cfg.VoiceWorkerModel)
}

func sameOllamaHost(a, b string) bool {
	trim := func(s string) string { return strings.TrimRight(strings.TrimSpace(s), "/") }
	return strings.EqualFold(trim(a), trim(b))
}

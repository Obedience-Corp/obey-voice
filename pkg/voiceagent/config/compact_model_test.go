package config

import "testing"

func TestCompactModelOf(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  *Config
		want string
	}{
		{name: "no config", cfg: nil, want: ""},
		{name: "set", cfg: &Config{CompactModel: " small:1b ", VoiceWorkerProvider: "ollama", VoiceWorkerModel: "worker:2b"}, want: "small:1b"},
		{name: "worker model on the same server", cfg: &Config{BrainProvider: "ollama", OllamaHost: "http://127.0.0.1:11434", VoiceWorkerProvider: "ollama", VoiceWorkerModel: "worker:2b", VoiceWorkerOllamaHost: "http://127.0.0.1:11434/"}, want: "worker:2b"},
		{name: "worker inherits the live ollama brain", cfg: &Config{BrainProvider: "ollama", VoiceWorkerModel: "worker:2b"}, want: "worker:2b"},
		{name: "worker on another server", cfg: &Config{BrainProvider: "ollama", OllamaHost: "http://127.0.0.1:11434", VoiceWorkerProvider: "ollama", VoiceWorkerModel: "worker:2b", VoiceWorkerOllamaHost: "http://10.0.0.2:11434"}, want: ""},
		{name: "worker not on ollama", cfg: &Config{BrainProvider: "ollama", VoiceWorkerProvider: "claude", VoiceWorkerModel: "sonnet"}, want: ""},
		{name: "worker model unset", cfg: &Config{BrainProvider: "ollama", VoiceWorkerProvider: "ollama"}, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CompactModelOf(tc.cfg); got != tc.want {
				t.Fatalf("CompactModelOf = %q, want %q", got, tc.want)
			}
		})
	}
}

// Package config_test holds the schema checks that must import packages which
// themselves import config. config sits below tts, brain and calibre in the
// import graph, so those enums cannot be sourced from the owning package at
// runtime; sourcing them here means a provider, voice or format added upstream
// fails this build until the schema lists it.
package config_test

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/calibre"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/qwen"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

func TestSchemaEnumsMatchOwningPackages(t *testing.T) {
	brainProviders := make([]string, 0, 3)
	for _, spec := range brain.Providers() {
		brainProviders = append(brainProviders, spec.Name)
	}
	if len(brainProviders) == 0 {
		t.Fatal("brain.Providers() is empty; the schema enum has nothing to track")
	}
	ttsProviders := make([]string, 0, 2)
	for _, spec := range tts.Providers() {
		ttsProviders = append(ttsProviders, spec.Name)
	}
	qwenVoices := make([]string, 0, 10)
	for _, voice := range qwen.SelectableVoices() {
		qwenVoices = append(qwenVoices, voice.Name)
	}

	cases := []struct {
		key   string
		owner string
		want  []string
	}{
		{"tts_provider", "tts.Providers", ttsProviders},
		{"voice_fallback_provider", "tts.Providers+disabled", append(slices.DeleteFunc(slices.Clone(ttsProviders), func(p string) bool {
			return p == config.Drama3ProviderName // too heavy to keep loaded as a spare
		}), "disabled")},
		{"tts_voice", "tts.VoiceNames", tts.VoiceNames()},
		{"brain_provider", "brain.Providers", brainProviders},
		{"qwen_tts_voice", "qwen.SelectableVoices", qwenVoices},
		{"qwen_tts_language", "qwen.SupportedLanguages", qwen.SupportedLanguages()},
		{"qwen_tts_model_tier", "qwen.ModelTiers", qwen.ModelTiers()},
		{"qwen_tts_mode", "tts.VoiceMode constants", []string{
			string(tts.VoiceModeCustomVoice),
			string(tts.VoiceModeVoiceDesign),
			string(tts.VoiceModeApprovedClone),
		}},
		{"calibre_prefer_format", "calibre.SupportedFormats", calibre.SupportedFormats()},
		{"ollama_think", "brain.ThinkLevels", brain.ThinkLevels()},
	}

	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			spec, ok := config.SpecFor(tc.key)
			if !ok {
				t.Fatalf("%s missing from the schema", tc.key)
			}
			if spec.Type != config.TypeEnum {
				t.Fatalf("%s is %s, expected enum", tc.key, spec.Type)
			}
			if !sameSet(spec.Enum, tc.want) {
				t.Errorf("%s enum drifted from %s:\n schema: %v\n  owner: %v",
					tc.key, tc.owner, spec.Enum, tc.want)
			}
		})
	}
}

// The set equality above pins what the schema offers against what brain
// publishes. This pins that list against the parser itself, so a level nobody
// can actually select cannot survive in either table.
func TestSchemaThinkEnumIsAcceptedByTheParser(t *testing.T) {
	spec, ok := config.SpecFor("ollama_think")
	if !ok {
		t.Fatal("ollama_think missing from the schema")
	}
	if len(spec.Enum) == 0 {
		t.Fatal("ollama_think has no offered values")
	}
	for _, value := range spec.Enum {
		if !brain.ThinkLevelAccepted(value) {
			t.Errorf("ollama_think offers %q, which the think-level parser rejects", value)
		}
	}
	if brain.ThinkLevelAccepted("sometimes") {
		t.Error("the parser accepts anything, so this check proves nothing")
	}
}

func sameSet(got, want []string) bool {
	g := append([]string(nil), got...)
	w := append([]string(nil), want...)
	sort.Strings(g)
	sort.Strings(w)
	return strings.Join(g, "\x00") == strings.Join(w, "\x00")
}

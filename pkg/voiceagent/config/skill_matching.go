package config

import (
	"context"
	"path/filepath"
	"strings"
)

// SkillMatchingBuiltin as ollama_embedding_model matches skills with a small
// model inside Obey Voice, so it takes no place among Ollama's loaded models.
const SkillMatchingBuiltin = "builtin"

const (
	skillMatchingDir = "skill-matching/all-MiniLM-L6-v2"
	skillMatchingURL = "https://huggingface.co/Xenova/all-MiniLM-L6-v2/resolve/751bff37182d3f1213fa05d7196b954e230abad9/"
)

// BuiltinSkillMatching reports whether cfg matches skills with the built-in model.
func BuiltinSkillMatching(cfg *Config) bool {
	if cfg == nil || !cfg.SkillsEnabled {
		return false
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.BrainProvider))
	return (provider == "" || provider == "ollama") &&
		strings.EqualFold(strings.TrimSpace(cfg.OllamaEmbeddingModel), SkillMatchingBuiltin)
}

// SkillMatchingDir is the folder of the built-in model.
func SkillMatchingDir(cfg *Config) string {
	return filepath.Join(ModelsDirFrom(cfg), filepath.FromSlash(skillMatchingDir))
}

// SkillMatchingAsset is the built-in model's download.
func SkillMatchingAsset() Asset {
	file := func(name, source, sum string, size int64) AssetFile {
		return AssetFile{Path: skillMatchingDir + "/" + name, URL: skillMatchingURL + source, SHA256: sum, Size: size}
	}
	return Asset{
		ID:       "skills.matching.all-minilm-l6-v2",
		Provider: "onnx",
		Kind:     AssetKindSkills,
		Name:     "skill matching",
		Files: []AssetFile{
			file("vocab.txt", "vocab.txt", "07eced375cec144d27c900241f3e339478dec958f92fddbc551f295c992038a3", 231508),
			file("model.onnx", "onnx/model_int8.onnx", "afdb6f1a0e45b715d0bb9b11772f032c399babd23bfc31fed1c170afc848bdb1", 22972370),
		},
		License: "Apache-2.0",
		Source:  "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2",
	}
}

// EnsureSkillMatching downloads the built-in model if cfg uses it and it is missing.
func EnsureSkillMatching(ctx context.Context, cfg *Config) error {
	if !BuiltinSkillMatching(cfg) {
		return nil
	}
	return EnsureRuntimeAssets(ctx, cfg, AssetRequest{NeedSkills: true}, nil)
}

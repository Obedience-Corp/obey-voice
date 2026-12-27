package brain

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/sentence"
)

// builtinSkillEmbedder answers like Ollama, from the model in this process.
type builtinSkillEmbedder struct{ model *sentence.Model }

// builtinSkillEmbedders has one model for each folder, shared by all brains.
var builtinSkillEmbedders sync.Map

// skillEmbedderFor gives what matches skills under cfg, and where it runs.
func skillEmbedderFor(cfg *config.Config, ollama skillEmbedder) (skillEmbedder, string) {
	if !strings.EqualFold(strings.TrimSpace(cfg.OllamaEmbeddingModel), config.SkillMatchingBuiltin) {
		return ollama, cfg.OllamaHost
	}
	dir := config.SkillMatchingDir(cfg)
	shared, _ := builtinSkillEmbedders.LoadOrStore(dir, builtinSkillEmbedder{sentence.New(dir)})
	return shared.(builtinSkillEmbedder), dir
}

func (e builtinSkillEmbedder) Embed(ctx context.Context, req *api.EmbedRequest) (*api.EmbedResponse, error) {
	var texts []string
	switch input := req.Input.(type) {
	case string:
		texts = []string{input}
	case []string:
		texts = input
	default:
		return nil, fmt.Errorf("cannot embed %T", input)
	}
	vectors, err := e.model.Embed(ctx, texts)
	if err != nil {
		return nil, err
	}
	return &api.EmbedResponse{Model: req.Model, Embeddings: vectors}, nil
}

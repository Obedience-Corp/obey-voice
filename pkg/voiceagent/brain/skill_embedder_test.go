package brain

import (
	"context"
	"errors"
	"testing"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/sentence"
)

func TestSkillEmbedderFollowsTheSetting(t *testing.T) {
	t.Parallel()
	ollama := &routingEmbedder{}
	cfg := &config.Config{OllamaHost: "http://ollama", ModelsDir: t.TempDir(), OllamaEmbeddingModel: "nomic-embed-text"}
	if got, where := skillEmbedderFor(cfg, ollama); got != skillEmbedder(ollama) || where != "http://ollama" {
		t.Fatalf("a named model runs in %T at %q", got, where)
	}
	cfg.OllamaEmbeddingModel = " Builtin "
	first, where := skillEmbedderFor(cfg, ollama)
	if _, ok := first.(builtinSkillEmbedder); !ok || where != config.SkillMatchingDir(cfg) {
		t.Fatalf("builtin runs in %T at %q", first, where)
	}
	if second, _ := skillEmbedderFor(cfg, ollama); second != first {
		t.Fatal("two brains load the model twice")
	}
}

// notYet is a model that is still downloading for its first calls.
type notYet struct {
	routingEmbedder
	calls int
}

func (e *notYet) Embed(ctx context.Context, req *api.EmbedRequest) (*api.EmbedResponse, error) {
	if e.calls--; e.calls >= 0 {
		return nil, sentence.ErrNotInstalled
	}
	return e.routingEmbedder.Embed(ctx, req)
}

func TestSkillsMatchOnceTheModelHasArrived(t *testing.T) {
	t.Parallel()
	embedder := &notYet{calls: 2, routingEmbedder: routingEmbedder{
		catalog: [][]float32{{1, 0}, {0, 1}, {0, 1}},
		queries: map[string][]float32{"navigate": {1, 0}},
	}}
	router, err := newSemanticSkillRouter(t.Context(), embedder, config.SkillMatchingBuiltin, 0, routingCatalog(), nil)
	if err != nil || router == nil {
		t.Fatalf("router = %v, %v", router, err)
	}
	if got, err := router.Match(t.Context(), "navigate"); err != nil || got != nil {
		t.Fatalf("before it is there: %v, %v", got, err)
	}
	got, err := router.Match(t.Context(), "navigate")
	if err != nil || len(got) != 1 || got[0].Name != "campaign-navigation" {
		t.Fatalf("once it is there: %v, %v", got, err)
	}
	if errors.Is(router.ready(t.Context()), sentence.ErrNotInstalled) {
		t.Fatal("the catalog was not kept")
	}
}

func TestBuiltinSkillCutoff(t *testing.T) {
	t.Parallel()
	if got := semanticSkillThreshold(config.SkillMatchingBuiltin, 0); got != builtinSkillMinScore {
		t.Fatalf("cutoff = %v", got)
	}
	if got := semanticSkillThreshold(config.SkillMatchingBuiltin, 0.4); got != 0.4 {
		t.Fatalf("a cutoff of one's own = %v", got)
	}
}

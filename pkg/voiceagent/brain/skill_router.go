package brain

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/sentence"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/skills"
)

const (
	defaultSemanticSkillMinScore = 0.55
	// The built-in model gives lower scores than Ollama's embedding models.
	builtinSkillMinScore  = 0.20
	semanticSkillTopBand  = 0.06
	semanticSkillMaxMatch = 3
)

type skillEmbedder interface {
	Embed(context.Context, *api.EmbedRequest) (*api.EmbedResponse, error)
}

// semanticSkillRouter caches embeddings for the Tier 1 skill catalog and
// matches each user prompt to that catalog. Only selected Tier 2 instructions
// are injected, preserving Agent Skills progressive disclosure.
type semanticSkillRouter struct {
	embedder  skillEmbedder
	model     string
	catalog   []skills.Skill
	minScore  float64
	keepAlive *api.Duration
	load      func(context.Context) ([][]float32, error)

	mu      sync.Mutex
	vectors [][]float32
}

func newSemanticSkillRouter(ctx context.Context, embedder skillEmbedder, model string, minScore float64, catalog []skills.Skill, keepAlive *api.Duration) (*semanticSkillRouter, error) {
	return buildSemanticSkillRouter(ctx, embedder, model, minScore, catalog, keepAlive, embedSkillCatalog)
}

// newSharedSemanticSkillRouter reuses catalog embeddings across routers built
// for the same host, embedding model and catalog text.
func newSharedSemanticSkillRouter(ctx context.Context, host string, embedder skillEmbedder, model string, minScore float64, catalog []skills.Skill, keepAlive *api.Duration) (*semanticSkillRouter, error) {
	model = strings.TrimSpace(model)
	return buildSemanticSkillRouter(ctx, embedder, model, minScore, catalog, keepAlive, func(ctx context.Context, embedder skillEmbedder, model string, catalog []skills.Skill, keepAlive *api.Duration) ([][]float32, error) {
		return sharedCatalogVectors.get(ctx, catalogVectorKey(host, model, catalog), func(ctx context.Context) ([][]float32, error) {
			return embedSkillCatalog(ctx, embedder, model, catalog, keepAlive)
		})
	})
}

type catalogEmbedFunc func(context.Context, skillEmbedder, string, []skills.Skill, *api.Duration) ([][]float32, error)

func buildSemanticSkillRouter(ctx context.Context, embedder skillEmbedder, model string, minScore float64, catalog []skills.Skill, keepAlive *api.Duration, embed catalogEmbedFunc) (*semanticSkillRouter, error) {
	model = strings.TrimSpace(model)
	if embedder == nil || model == "" || len(catalog) == 0 {
		return nil, nil
	}
	r := &semanticSkillRouter{
		embedder:  embedder,
		model:     model,
		catalog:   catalog,
		minScore:  semanticSkillThreshold(model, minScore),
		keepAlive: keepAlive,
		load: func(ctx context.Context) ([][]float32, error) {
			return embed(ctx, embedder, model, catalog, keepAlive)
		},
	}
	// The built-in model may still be downloading; Match asks again.
	if err := r.ready(ctx); err != nil && !errors.Is(err, sentence.ErrNotInstalled) {
		return nil, err
	}
	return r, nil
}

// ready embeds the catalog once.
func (r *semanticSkillRouter) ready(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.vectors != nil {
		return nil
	}
	vectors, err := r.load(ctx)
	r.vectors = vectors
	return err
}

func embedSkillCatalog(ctx context.Context, embedder skillEmbedder, model string, catalog []skills.Skill, keepAlive *api.Duration) ([][]float32, error) {
	inputs := make([]string, len(catalog))
	for i, skill := range catalog {
		inputs[i] = skillRoutingText(skill)
	}
	resp, err := embedder.Embed(ctx, &api.EmbedRequest{Model: model, Input: inputs, KeepAlive: keepAlive})
	if err != nil {
		return nil, fmt.Errorf("embedding skill catalog with model %q: %w", model, err)
	}
	if len(resp.Embeddings) != len(catalog) {
		return nil, fmt.Errorf("embedding skill catalog with model %q: got %d vectors for %d skills", model, len(resp.Embeddings), len(catalog))
	}
	for i, vector := range resp.Embeddings {
		if len(vector) == 0 {
			return nil, fmt.Errorf("embedding skill catalog with model %q: skill %q returned an empty vector", model, catalog[i].Name)
		}
	}
	return resp.Embeddings, nil
}

func semanticSkillThreshold(model string, value float64) float64 {
	if value <= 0 {
		if strings.EqualFold(model, config.SkillMatchingBuiltin) {
			return builtinSkillMinScore
		}
		return defaultSemanticSkillMinScore
	}
	return min(value, 1)
}

func skillRoutingText(skill skills.Skill) string {
	return strings.TrimSpace(skill.Name) + ": " + strings.TrimSpace(skill.Description)
}

type scoredSkill struct {
	index int
	score float64
}

func (r *semanticSkillRouter) Match(ctx context.Context, prompt string) ([]skills.Skill, error) {
	if r == nil || strings.TrimSpace(prompt) == "" {
		return nil, nil
	}
	if err := r.ready(ctx); errors.Is(err, sentence.ErrNotInstalled) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	resp, err := r.embedder.Embed(ctx, &api.EmbedRequest{Model: r.model, Input: prompt, KeepAlive: r.keepAlive})
	if err != nil {
		return nil, fmt.Errorf("embedding user prompt with model %q: %w", r.model, err)
	}
	if len(resp.Embeddings) != 1 || len(resp.Embeddings[0]) == 0 {
		return nil, fmt.Errorf("embedding user prompt with model %q: expected one non-empty vector", r.model)
	}

	query := resp.Embeddings[0]
	scores := make([]scoredSkill, 0, len(r.catalog))
	for i, vector := range r.vectors {
		score := cosineSimilarity(query, vector)
		if score >= r.minScore {
			scores = append(scores, scoredSkill{index: i, score: score})
		}
	}
	if len(scores) == 0 {
		return nil, nil
	}
	sort.Slice(scores, func(i, j int) bool { return scores[i].score > scores[j].score })

	top := scores[0].score
	matches := make([]skills.Skill, 0, min(len(scores), semanticSkillMaxMatch))
	for _, candidate := range scores {
		if len(matches) >= semanticSkillMaxMatch || candidate.score < top-semanticSkillTopBand {
			break
		}
		matches = append(matches, r.catalog[candidate.index])
	}
	return matches, nil
}

func cosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return -1
	}
	var dot, normA, normB float64
	for i := range a {
		av, bv := float64(a[i]), float64(b[i])
		dot += av * bv
		normA += av * av
		normB += bv * bv
	}
	if normA == 0 || normB == 0 {
		return -1
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// ActivatedSkillContext wraps automatically selected skill bodies separately
// from the static catalog so the model can distinguish discovered metadata
// from instructions activated for the current user prompt.
func ActivatedSkillContext(matched []skills.Skill) string { return activatedSkillContext(nil, matched) }

func activatedSkillContext(cfg *config.Config, matched []skills.Skill) string {
	if len(matched) == 0 {
		return ""
	}
	var b strings.Builder
	for _, skill := range matched {
		body := strings.TrimSpace(skill.Body)
		if len(body) > skillBodyMaxBytes {
			body = body[:skillBodyMaxBytes] + "\n... (truncated)"
		}
		fmt.Fprintf(&b, "\n<skill name=%q directory=%q>\n%s\n</skill>\n", skill.Name, skill.Dir, body)
	}
	return "\n" + systemPrompt(cfg, "activated-skills", map[string]string{"skills": b.String()}) + "\n"
}

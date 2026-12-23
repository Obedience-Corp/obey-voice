package discovery

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/ollamamem"
)

// Fit is whether a model fits in the memory that is free now.
type Fit int

const (
	FitUnknown Fit = iota
	FitYes
	FitNo
)

// ChatModel is an installed Ollama model that can hold a conversation.
type ChatModel struct {
	Name string
	Size int64
	// Hosted models run on a service elsewhere, reached through Ollama.
	Hosted bool
	Fit    Fit
}

// ChatModels lists the models on host that can chat and use tools, largest
// first with hosted ones last. Embedding and speech models are left out.
func ChatModels(ctx context.Context, host string) ([]ChatModel, error) {
	base, err := url.Parse(host)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	client := api.NewClient(base, http.DefaultClient)
	resp, err := client.List(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(resp.Models))
	for i, m := range resp.Models {
		names[i] = m.Name
	}
	suitable := ollamaWorkerModels(ctx, client, names)
	if err := ctx.Err(); err != nil {
		// Some were not asked about, so "the only one" cannot be told.
		return nil, err
	}

	var free uint64
	known := false
	if _, local := ollamamem.NormalizeHost(host); local {
		free, known = ollamamem.FreeMemory(ctx)
	}
	var out []ChatModel
	for _, m := range resp.Models {
		name := strings.TrimSuffix(m.Name, ":latest")
		if !slices.Contains(suitable, name) {
			continue
		}
		model := ChatModel{Name: name, Size: m.Size, Hosted: m.RemoteHost != "" || m.RemoteModel != ""}
		if known && !model.Hosted {
			model.Fit = FitNo
			// A fifth more than the weights, for the conversation itself.
			if uint64(m.Size)/5*6 <= free {
				model.Fit = FitYes
			}
		}
		out = append(out, model)
	}
	slices.SortStableFunc(out, func(a, b ChatModel) int {
		if a.Hosted != b.Hosted {
			if a.Hosted {
				return 1
			}
			return -1
		}
		return cmp.Compare(b.Size, a.Size)
	})
	return out, nil
}

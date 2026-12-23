package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// warnMissingModel says so when the model just set is not in Ollama. An Ollama
// that does not answer proves nothing, and is left for the start to report.
func warnMissingModel(ctx context.Context, w io.Writer) {
	cfg, err := config.Load()
	if err != nil {
		return
	}
	cfg.BrainProvider = "ollama"
	if problem, ok := errors.AsType[*brain.NotReadyError](brain.CheckReady(ctx, cfg)); ok && problem.Reason == brain.ModelMissing {
		fmt.Fprintf(w, "  Saved, but Ollama does not have it yet. Download it with: ollama pull %s\n", cfg.OllamaModel)
	}
}

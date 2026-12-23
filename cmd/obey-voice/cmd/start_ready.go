package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

// readyToAnswer checks that cfg's provider has what it needs. With no Ollama
// model set and exactly one suitable, it saves that one as the setting and
// returns it. A model that runs on a hosted service is never picked unasked.
func readyToAnswer(ctx context.Context, cfg *config.Config) (chose string, err error) {
	err = brain.CheckReady(ctx, cfg)
	problem, ok := errors.AsType[*brain.NotReadyError](err)
	if !ok || problem.Reason != brain.NoModel {
		return "", err
	}
	models, listErr := discovery.ChatModels(ctx, cfg.OllamaHost)
	if listErr != nil {
		return "", err
	}
	for _, model := range models {
		if model.Hosted {
			continue
		}
		if chose != "" {
			return "", err
		}
		chose = model.Name
	}
	if chose == "" {
		return "", err
	}
	if saveErr := config.SetAndSave("ollama_model", chose); saveErr != nil {
		fmt.Fprintf(os.Stderr, "%s: could not save ollama_model: %v\n", config.CurrentProduct().Command, saveErr)
	}
	return chose, nil
}

// explainStart adds to a failed start what the app needs to offer a way on.
// Errors that already say where to go are left as they are.
func explainStart(ctx context.Context, err error, resumed *session.Session, binding *persona.SessionBinding) error {
	if err == nil || ctx.Err() != nil {
		return err
	}
	if _, ok := errors.AsType[*appTUI.PersonaBindingError](err); ok {
		return err
	}
	if _, ok := errors.AsType[*appTUI.SessionOpenError](err); ok {
		return err
	}
	failed := &appTUI.BuildError{Err: err}
	if resumed != nil {
		failed.SessionID = resumed.ID
	}
	if binding == nil {
		return failed
	}
	failed.PersonaID = binding.PersonaID
	problem, notReady := errors.AsType[*brain.NotReadyError](err)
	wantsModel := notReady && (problem.Reason == brain.NoModel || problem.Reason == brain.ModelMissing)
	if profile, loadErr := persona.Load(binding.PersonaID); loadErr == nil {
		failed.PinsBrain = strings.TrimSpace(profile.Brain.Model) != "" ||
			(!wantsModel && strings.TrimSpace(profile.Brain.Provider) != "")
	}
	if wantsModel {
		failed.Models, _ = discovery.ChatModels(ctx, problem.Host)
	}
	return failed
}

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

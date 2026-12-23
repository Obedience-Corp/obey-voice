package brain

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/Obedience-Corp/cursor-agent-go/pkg/cursor"
	"github.com/Obedience-Corp/muse-spark-go/pkg/muse"
	"github.com/Obedience-Corp/pi-go-sdk/pkg/pi"
	"github.com/lancekrogers/grok-go-sdk/pkg/grok"
	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// NotReadyReason is what a provider is missing before it can answer.
type NotReadyReason string

const (
	// NoModel: no model is chosen.
	NoModel NotReadyReason = "no-model"
	// ModelMissing: the chosen model is not on the server.
	ModelMissing NotReadyReason = "model-missing"
	// Unreachable: the model server does not answer.
	Unreachable NotReadyReason = "unreachable"
	// ProgramMissing: the provider's command-line program is not installed.
	ProgramMissing NotReadyReason = "program-missing"
)

// NotReadyError is a provider that needs something from the user before it can
// answer. It reads as Err does; the other fields let a host offer the fix.
type NotReadyError struct {
	Reason   NotReadyReason
	Provider string
	Model    string
	Host     string
	Err      error
}

func (e *NotReadyError) Error() string { return e.Err.Error() }
func (e *NotReadyError) Unwrap() error { return e.Err }

func ollamaNotReady(cfg *config.Config, model string, reason NotReadyReason, cause error) error {
	e := &NotReadyError{Reason: reason, Provider: "ollama", Model: model, Host: cfg.OllamaHost, Err: cause}
	switch reason {
	case NoModel:
		e.Err = fmt.Errorf("ollama_model not configured — run: %s config ollama_model <model>", config.CurrentProduct().Command)
	case ModelMissing:
		e.Err = fmt.Errorf("model %q not found in ollama — run: ollama pull %s", model, model)
	case Unreachable:
		e.Err = fmt.Errorf("cannot connect to ollama at %s: %w", cfg.OllamaHost, cause)
	}
	return e
}

func programMissing(provider string, err error) error {
	return &NotReadyError{Reason: ProgramMissing, Provider: provider, Err: err}
}

// CheckReady reports what would stop cfg's provider from being constructed for
// want of a model, a server or a program, without loading anything. The error
// is a *NotReadyError when the user can fix it. Nil does not promise that the
// provider answers: sign-in and the model itself are not tried.
func CheckReady(ctx context.Context, cfg *config.Config) error {
	var err error
	switch name := normalizeProvider(cfg.BrainProvider); name {
	case "", "ollama":
		return checkOllama(ctx, cfg)
	case "claude":
		_, err = newClaudeClient()
	case "codex":
		_, err = newCodexClient()
	case "cursor":
		if _, err = cursor.LocateBinary(); err != nil {
			err = cursorMissing(err)
		}
	case "grok":
		if _, err = grok.LocateBinary(); err != nil {
			err = grokMissing(err)
		}
	case "muse-spark":
		if _, err = muse.NewClientFromPath(); err != nil {
			err = museMissing(err)
		}
	case "pi":
		if _, err = pi.LocateBinary(); err != nil {
			err = piMissing(err)
		}
	case "obey":
		err = checkObeyInstalled()
	}
	return err
}

func cursorMissing(err error) error {
	return programMissing("cursor", fmt.Errorf("cursor-agent CLI not found: %w", err))
}

func grokMissing(err error) error {
	return programMissing("grok", fmt.Errorf("grok CLI not found on PATH: %w", err))
}

func museMissing(err error) error {
	return programMissing("muse-spark", fmt.Errorf("muse CLI not found: %w", err))
}

func piMissing(err error) error {
	return programMissing("pi", fmt.Errorf("pi CLI not found on PATH: %w", err))
}

func checkOllama(ctx context.Context, cfg *config.Config) error {
	base, err := url.Parse(cfg.OllamaHost)
	if err != nil {
		return fmt.Errorf("invalid ollama_host %q: %w", cfg.OllamaHost, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	models, err := api.NewClient(base, http.DefaultClient).List(ctx)
	switch {
	case err != nil:
		return ollamaNotReady(cfg, cfg.OllamaModel, Unreachable, err)
	case cfg.OllamaModel == "":
		return ollamaNotReady(cfg, "", NoModel, nil)
	case !ollamaListsModel(models, cfg.OllamaModel):
		return ollamaNotReady(cfg, cfg.OllamaModel, ModelMissing, nil)
	}
	return nil
}

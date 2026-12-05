package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/ollama/ollama/api"
)

// turnMarkWindow is the largest window that keeps the turn marks
// (archiveHistoryTurnsHigh/Low). A larger one holds the conversation until
// tokens fill it.
const turnMarkWindow = 32768

// listedModel is what /api/tags says about a model's runner and window. The
// api client this module pins predates both fields.
type listedModel struct {
	Name    string `json:"name"`
	Details struct {
		Runner        string `json:"runner"`
		ContextLength int    `json:"context_length"`
	} `json:"details"`
}

// tagsRecorder keeps the body of the /api/tags reply the model check reads,
// so the fields the pinned client drops are read from the same request.
type tagsRecorder struct {
	next http.RoundTripper
	body []byte
}

func (t *tagsRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	resp, err := next.RoundTrip(req)
	if err != nil || !strings.HasSuffix(req.URL.Path, "/api/tags") {
		return resp, err
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	t.body = body
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// recordingTags returns a copy of client that records /api/tags replies.
func recordingTags(client *http.Client) (*http.Client, *tagsRecorder) {
	if client == nil {
		client = http.DefaultClient
	}
	recorder := &tagsRecorder{next: client.Transport}
	c := *client
	c.Transport = recorder
	return &c, recorder
}

func (t *tagsRecorder) model(name string) (listedModel, bool) {
	var list struct {
		Models []listedModel `json:"models"`
	}
	if json.Unmarshal(t.body, &list) != nil {
		return listedModel{}, false
	}
	for _, m := range list.Models {
		if m.Name == name || strings.TrimSuffix(m.Name, ":latest") == name {
			return m, true
		}
	}
	return listedModel{}, false
}

// conversationWindow fits the configured conversation window to the model.
//
// A model on Ollama's MLX runner holds its whole advertised context whatever a
// request asks for, so the conversation uses all of it. Other runners (CUDA,
// Vulkan, Metal or CPU through llama.cpp) set aside memory for the window a
// model is loaded with, so the configured window stands there, lowered to the
// model's own maximum when it asks for more. Anything that cannot be read
// keeps the configured window. The shared config is never changed.
func conversationWindow(ctx context.Context, probe *api.Client, listed listedModel, cfg *config.Config) *config.Config {
	if cfg.OllamaNumCtx <= 0 {
		return cfg
	}
	if listed.Details.Runner == "mlx" {
		window := showContextLength(ctx, probe, cfg.OllamaModel)
		if window <= 0 || (window == cfg.OllamaNumCtx && window == cfg.ContinuityNumCtxCeil) {
			return cfg
		}
		w := *cfg
		w.OllamaNumCtx, w.ContinuityNumCtxCeil = window, window
		return &w
	}
	window := listed.Details.ContextLength
	if window <= 0 || (cfg.OllamaNumCtx <= window && cfg.ContinuityNumCtxCeil <= window) {
		return cfg
	}
	w := *cfg
	w.OllamaNumCtx = min(cfg.OllamaNumCtx, window)
	w.ContinuityNumCtxCeil = min(cfg.ContinuityNumCtxCeil, window)
	return &w
}

func showContextLength(ctx context.Context, probe *api.Client, model string) int {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	show, err := probe.Show(ctx, &api.ShowRequest{Model: model})
	if err != nil {
		return 0
	}
	architecture, _ := show.ModelInfo["general.architecture"].(string)
	encoded, err := json.Marshal(show.ModelInfo[architecture+".context_length"])
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(string(encoded))
	return n
}

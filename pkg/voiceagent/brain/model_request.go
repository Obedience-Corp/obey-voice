package brain

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/ollama/ollama/api"
)

// Purposes reported for a model request. Readers treat the set as open.
const (
	PurposeWarmup        = "warmup"
	PurposeSkillCheck    = "skill_check"
	PurposeRoute         = "route"
	PurposeRouteRecovery = "route_recovery"
	// PurposeRouteReply is a single_call request: its text is the reply, or
	// it calls route to hand the turn off.
	PurposeRouteReply        = "route_reply"
	PurposeReply             = "reply"
	PurposeAnnouncement      = "announcement"
	PurposeDelegationSummary = "delegation_summary"
	PurposeDiscussion        = "discussion"
	PurposeCompaction        = "compaction"
	PurposeOther             = "other"
)

// ModelRequest identifies one request as it is sent to a model provider.
type ModelRequest struct {
	Purpose  string
	Provider string
	Model    string
	Sent     time.Time
}

// ModelRequestResult is what is known when a model request finishes. A zero
// time or nil value was not measured. The durations are the provider's own
// report and are independent of the observer's wall clock.
type ModelRequestResult struct {
	Finished     time.Time
	FirstChunk   time.Time
	PromptTokens *int
	OutputTokens *int
	Load         *time.Duration
	Prefill      *time.Duration
	Generation   *time.Duration
	Err          error
}

// ModelRequestObserver is called with the caller's context when a request is
// sent. The returned func is called exactly once when that request finishes.
type ModelRequestObserver func(context.Context, ModelRequest) func(ModelRequestResult)

type modelRequestPurposeKey struct{}

func withModelRequestPurpose(ctx context.Context, purpose string) context.Context {
	return context.WithValue(ctx, modelRequestPurposeKey{}, purpose)
}

func modelRequestPurpose(ctx context.Context) string {
	if purpose, ok := ctx.Value(modelRequestPurposeKey{}).(string); ok {
		return purpose
	}
	return PurposeOther
}

// SetModelRequestObserver reports each request this brain sends to Ollama.
func (o *OllamaBrain) SetModelRequestObserver(fn ModelRequestObserver) {
	if fn == nil {
		o.requestObserver.Store(nil)
		return
	}
	o.requestObserver.Store(&fn)
}

// clientChat is the single place an Ollama chat request leaves this brain.
func (o *OllamaBrain) clientChat(ctx context.Context, req *api.ChatRequest, fn api.ChatResponseFunc) error {
	if modelRequestPurpose(ctx) != PurposeWarmup {
		o.turnStarted.Store(true)
	}
	if modelRequestPurpose(ctx) == PurposeCompaction {
		return o.compactionChat(ctx, req, fn)
	}
	return o.gatedChat(ctx, req, fn)
}

type compactModelKey struct{}

// WithCompactModel names the model for compactions run under ctx, over the
// configured one. An empty model leaves the configured one in place.
func WithCompactModel(ctx context.Context, model string) context.Context {
	return context.WithValue(ctx, compactModelKey{}, model)
}

// ConfiguredCompactModel is the model that compacts this conversation when no
// other was chosen for it.
func (o *OllamaBrain) ConfiguredCompactModel() string {
	if model := config.CompactModelOf(o.cfg); model != "" {
		return model
	}
	return o.model
}

// compactionChat summarizes with the compaction model, and with the
// conversation's own model when the summary does not fit the compaction
// model's window.
func (o *OllamaBrain) compactionChat(ctx context.Context, req *api.ChatRequest, fn api.ChatResponseFunc) error {
	compact := o.compactionRequest(ctx, req)
	if compact == req {
		return o.gatedChat(ctx, req, fn)
	}
	delivered := false
	err := o.gatedChat(ctx, compact, func(resp api.ChatResponse) error {
		delivered = true
		return fn(resp)
	})
	if delivered || !promptTooLong(err) {
		return err
	}
	o.emitInfo(events.Info{Message: fmt.Sprintf("compact: the conversation is too long for %s; summarizing with %s instead", compact.Model, req.Model)})
	return o.gatedChat(ctx, req, fn)
}

// promptTooLong reports Ollama refusing a prompt that exceeds the model's
// window. Its runners word this differently and share no error code.
func promptTooLong(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "exceed") && strings.Contains(message, "context") && !strings.Contains(message, "context deadline")
}

// compactionRequest sends a compaction summary to the compaction model, when
// one other than the conversation's own is set. The prompt batch follows the
// model, since it depends on the model's attention.
func (o *OllamaBrain) compactionRequest(ctx context.Context, req *api.ChatRequest) *api.ChatRequest {
	model, _ := ctx.Value(compactModelKey{}).(string)
	if model == "" {
		model = config.CompactModelOf(o.cfg)
	}
	if model == "" || model == req.Model {
		return req
	}
	r := *req
	r.Model = model
	// A llama.cpp model would otherwise drop the oldest messages to fit and
	// summarize only what is left.
	r.Truncate = new(false)
	if _, ok := req.Options["num_batch"]; ok {
		client := o.client
		if !o.modelLookup {
			client = nil
		}
		r.Options = maps.Clone(req.Options)
		if batch := promptBatch(client, model, o.cfg); batch > 0 {
			r.Options["num_batch"] = batch
		}
	}
	return &r
}

// errRequestPanicked ends the observation of a request whose response
// callback panicked; the panic itself continues unchanged.
var errRequestPanicked = errors.New("model request callback panicked")

// observedChat sends one chat request, reporting it to the observer when one
// is bound, and to the context's ModelActivity when it carries one. The
// finish is deferred so a panicking callback still ends the observation.
func observedChat(ctx context.Context, observer *atomic.Pointer[ModelRequestObserver], client *api.Client, req *api.ChatRequest, fn api.ChatResponseFunc) (err error) {
	if activity := modelActivityFrom(ctx).sent(); activity != nil {
		defer activity.end()
		inner := fn
		fn = func(resp api.ChatResponse) error {
			activity.output()
			return inner(resp)
		}
	}
	var observe *ModelRequestObserver
	if observer != nil {
		observe = observer.Load()
	}
	if observe == nil {
		return client.Chat(ctx, req, fn)
	}
	finish := (*observe)(ctx, ModelRequest{Purpose: modelRequestPurpose(ctx), Provider: "ollama", Model: req.Model, Sent: time.Now()})
	if finish == nil {
		finish = func(ModelRequestResult) {}
	}
	var result ModelRequestResult
	returned := false
	defer func() {
		result.Finished, result.Err = time.Now(), err
		if !returned {
			result.Err = errRequestPanicked
		}
		finish(result)
	}()
	err = client.Chat(ctx, req, func(resp api.ChatResponse) error {
		if result.FirstChunk.IsZero() && (resp.Message.Content != "" || resp.Message.Thinking != "" || len(resp.Message.ToolCalls) > 0) {
			result.FirstChunk = time.Now()
		}
		if resp.Done {
			result.reportMetrics(resp.Metrics)
		}
		return fn(resp)
	})
	returned = true
	return err
}

// Ollama omits zero metrics from its responses, so zero is reported as not
// measured rather than as a measured zero.
func (r *ModelRequestResult) reportMetrics(m api.Metrics) {
	count := func(n int) *int {
		if n <= 0 {
			return nil
		}
		return new(n)
	}
	duration := func(d time.Duration) *time.Duration {
		if d <= 0 {
			return nil
		}
		return new(d)
	}
	r.PromptTokens, r.OutputTokens = count(m.PromptEvalCount), count(m.EvalCount)
	r.Load, r.Prefill, r.Generation = duration(m.LoadDuration), duration(m.PromptEvalDuration), duration(m.EvalDuration)
}

// roundPurpose labels one round of a turn's tool loop. A continuation of a
// truncated reply is reported as other.
func roundPurpose(routing, continuation bool) string {
	switch {
	case continuation:
		return PurposeOther
	case routing:
		return PurposeRoute
	default:
		return PurposeReply
	}
}

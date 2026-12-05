package brain

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/ollama/ollama/api"
)

// ErrResponseLimit is terminal for this response: automatic continuation would
// restart the very generation this limit is meant to stop.
var ErrResponseLimit = errors.New("response output limit reached; generation stopped")

// defaultResponseTokens fits a thinking model's reasoning and its reply or tool
// call in one round; Ollama counts reasoning against num_predict.
const defaultResponseTokens = 16384

// responseBudget bounds what the model generates for one round of a
// foreground turn: its request and any automatic continuation share the
// allowance. A malformed tool-call repair is charged the failed request's cap,
// and the first repair of a round gets that cap back once, so a round
// generates at most twice the allowance. A round whose tool calls ran starts
// the next with a full allowance, so a long tool loop is bounded by its rounds,
// not by the sum of them.
type responseBudget struct {
	limit, remaining, byteLimit, requestBytes, requestLimit int
	repairRefilled                                          bool
}

func newResponseBudget(cfg *config.Config, opts StreamOptions) *responseBudget {
	if opts.workerBudget() != nil || opts.OmitTurnInstruction {
		return nil
	}
	limit := defaultResponseTokens
	if cfg != nil && cfg.OllamaResponseTokens > 0 {
		limit = min(cfg.OllamaResponseTokens, 131072)
	}
	// A per-request byte fuse also stops servers that ignore num_predict or omit
	// terminal usage. This is a generous transport bound, not a tokenizer.
	return &responseBudget{limit: limit, remaining: limit, byteLimit: limit * 16}
}

// refill gives the next round a full allowance after a round's tool calls ran.
func (b *responseBudget) refill() {
	if b != nil {
		b.remaining, b.repairRefilled = b.limit, false
	}
}

type responseBudgetContextKey struct{}

func withResponseBudget(ctx context.Context, budget *responseBudget) context.Context {
	if budget == nil {
		return ctx
	}
	return context.WithValue(ctx, responseBudgetContextKey{}, budget)
}

func responseBudgetFromContext(ctx context.Context) *responseBudget {
	budget, _ := ctx.Value(responseBudgetContextKey{}).(*responseBudget)
	return budget
}

func (b *responseBudget) apply(req *api.ChatRequest) error {
	if b == nil {
		return nil
	}
	if b.remaining <= 0 {
		return ErrResponseLimit
	}
	if req.Options == nil {
		req.Options = map[string]any{}
	}
	limit, ok := req.Options["num_predict"].(int)
	if !ok || limit <= 0 || limit > b.remaining {
		limit = b.remaining
	}
	req.Options["num_predict"] = limit
	b.requestLimit, b.requestBytes = limit, 0
	return nil
}

func (b *responseBudget) observe(resp api.ChatResponse) error {
	if b == nil {
		return nil
	}
	n := len(resp.Message.Content) + len(resp.Message.Thinking)
	if len(resp.Message.ToolCalls) > 0 {
		encoded, _ := json.Marshal(resp.Message.ToolCalls)
		n += len(encoded)
	}
	b.requestBytes += n
	if b.requestBytes > b.byteLimit {
		return ErrResponseLimit
	}
	if resp.Done {
		spent := resp.Metrics.EvalCount
		if spent <= 0 {
			spent = max(1, (b.requestBytes+3)/4)
		}
		// A smaller per-request cap (e.g. a discussion) keeps its own outcome.
		limited := resp.DoneReason == "length" && b.requestLimit == b.remaining &&
			(resp.Metrics.EvalCount <= 0 || spent >= b.requestLimit)
		b.remaining -= spent
		if limited || b.remaining < 0 {
			return ErrResponseLimit
		}
	}
	return nil
}

// repair budgets the one-shot retry of a rejected malformed tool generation.
// That generation can have no usage response, so it is charged its full issued
// cap. The first repair of a round is a do-over with that same cap refunded;
// a later one has only what remains.
func (b *responseBudget) repair(req *api.ChatRequest) error {
	if b == nil {
		return nil
	}
	b.remaining -= b.requestLimit
	if !b.repairRefilled {
		b.remaining += b.requestLimit
		b.repairRefilled = true
	}
	return b.apply(req)
}

package brain

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/pi-go-sdk/pkg/pi"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
)

// piRunner is the slice of the pi client the brain needs: streaming for
// voice/TUI turns and the blocking path for text turns. Narrowing it to an
// interface lets tests inject a fake without shelling out to a real pi CLI.
// *pi.Client satisfies it.
type piRunner interface {
	StreamPrompt(ctx context.Context, prompt string, opts *pi.RunOptions) (<-chan pi.Event, <-chan error)
	RunPromptCtx(ctx context.Context, prompt string, opts *pi.RunOptions) (*pi.Result, error)
}

// PiBrain manages conversation with the pi coding harness via pi-go-sdk,
// driving the local pi CLI the same way the Grok provider drives the grok CLI.
type PiBrain struct {
	groupContext
	client          piRunner
	cfg             *config.Config
	systemPrompt    string
	turnInstruction string
	personaReloader *promptReloader
	turnReloader    *promptReloader
	// speakerNames resolves stable speaker ids for flatten prompts (optional).
	speakerNames SpeakerNames

	// mu guards the conversation state below, as Brain.mu does.
	mu          sync.Mutex
	history     []Turn
	hostContext string
	// sessionID is the pi session captured on the first turn and reused via
	// --session-id thereafter, so subsequent turns send only the new input.
	// Empty until the first turn captures it; scoped to this PiBrain, which is
	// constructed per conversation.
	sessionID string
	// seed is a compaction summary that stands in for what the dropped session
	// held, until a request starts a new session from it.
	seed *Turn
}

// SetSpeakerNames attaches a rename table for user-turn prompt attribution.
func (p *PiBrain) SetSpeakerNames(names SpeakerNames) { p.speakerNames = names }

func (p *PiBrain) agentName() string {
	if p.cfg != nil {
		return p.cfg.AgentName
	}
	return ""
}

// NewPi creates a pi brain provider backed by the pi CLI.
func NewPi(cfg *config.Config) (*PiBrain, error) {
	bin, err := pi.LocateBinary()
	if err != nil {
		return nil, fmt.Errorf("pi CLI not found on PATH: %w", err)
	}

	systemPrompt, err := personaSystemPrompt(cfg)
	if err != nil {
		return nil, err
	}
	turn, err := turnInstruction(cfg)
	if err != nil {
		return nil, err
	}

	p := &PiBrain{
		client:          pi.NewClient(bin),
		cfg:             cfg,
		systemPrompt:    systemPrompt,
		turnInstruction: turn,
		personaReloader: newPromptReloader(prompts.KindPersona, cfg.Persona, systemPrompt, func(hash string) {
			fmt.Fprintf(os.Stderr, "obey-voice: persona prompt changed (hash %s)\n", hash)
		}),
		turnReloader: newPromptReloader(prompts.KindTurn, cfg.TurnPrompt, turn, nil),
	}
	p.systemPrompt = p.assembleSystem(systemPrompt)
	return p, nil
}

// Available returns true if the pi CLI can be located.
func (p *PiBrain) Available() bool {
	_, err := pi.LocateBinary()
	return err == nil
}

// assembleSystem builds pi's appended system prompt through the shared policy,
// so it receives the same machine grounding every other provider does. pi keeps
// its own harness system prompt; this is appended to it rather than replacing
// it, which is what the SDK's --append-system-prompt flag is for.
func (p *PiBrain) assembleSystem(persona string) string {
	workDir := config.WorkDirFrom(p.cfg)
	return AssembleSystemPrompt(SystemPromptInput{
		Provider: providerPi,
		Persona:  persona,
		WorkDir:  workDir,
		Cfg:      p.cfg,
	})
}

// refreshPrompts re-resolves the bound persona and turn documents each turn.
func (p *PiBrain) refreshPrompts(onWarn func(string)) {
	if persona, _, err := p.personaReloader.resolve(p.cfg); err == nil {
		p.systemPrompt = p.assembleSystem(persona)
	} else if onWarn != nil {
		onWarn(err.Error())
	}
	if turn, _, err := p.turnReloader.resolve(p.cfg); err == nil {
		p.turnInstruction = turn
	} else if onWarn != nil {
		onWarn(err.Error())
	}
}

// ThinkStream sends input to pi and returns a channel of streaming text
// chunks. Only assistant text deltas are forwarded; reasoning and tool
// activity are dropped so Samantha never voices her chain of thought.
func (p *PiBrain) ThinkStream(ctx context.Context, input string, streamOpts StreamOptions) (*Stream, error) {
	p.refreshPrompts(streamOpts.OnPromptWarn)
	p.mu.Lock()
	// A handoff from another agent is not a user turn.
	if !streamOpts.AgentContinuation {
		p.history = append(p.history, Turn{Role: "user", Content: input, Speaker: streamOpts.Speaker, At: time.Now().UTC()})
	}
	p.prepareCatchUp(streamOpts)
	first, fresh := p.attempts(streamOpts)
	p.mu.Unlock()

	out := make(chan string, 8)
	done := make(chan StreamResult, 1)
	go func() {
		defer close(out)
		defer close(done)

		raw, streamedAny, err := p.streamAttempt(ctx, out, streamOpts, first)
		// A stale/rejected --session-id errors before any text streams. Drop
		// the id and retry once via the flatten path so one bad CLI session file
		// can't wedge the conversation. Guard on !streamedAny to avoid
		// re-speaking already-emitted audio, and on a live context so a user
		// barge-in cancel is not mistaken for a resume failure.
		if err != nil && first.err == nil && fresh != nil && !streamedAny && p.dropForRetry(ctx) {
			fmt.Fprintf(os.Stderr, "obey-voice: pi resume failed, retrying without session: %v\n", err)
			raw, _, err = p.streamAttempt(ctx, out, streamOpts, *fresh)
		}
		if err == nil {
			// However the CLI ends a stopped request, it leaves this provider
			// alone: the next request may already be running.
			err = ctx.Err()
		}
		if err != nil {
			done <- StreamResult{Err: err}
			return
		}

		response, finErr := finalizeStreamedText(ctx, out, stripReplyConventions(p.agentName(), raw))
		if finErr != nil {
			done <- StreamResult{Err: finErr}
			return
		}
		p.mu.Lock()
		if err := ctx.Err(); err != nil {
			p.mu.Unlock()
			done <- StreamResult{Err: err}
			return
		}
		p.history = append(p.history, Turn{Role: "samantha", Content: response, At: time.Now().UTC()})
		p.hostContext, p.seed = "", nil
		p.trimHistory()
		p.mu.Unlock()
		done <- StreamResult{}
	}()

	return &Stream{Chunks: out, Done: done}, nil
}

// piAttempt is one CLI request as the provider's state stood when its request
// started. err is set when the request cannot be passed to the CLI; it is then
// not run.
type piAttempt struct {
	prompt string
	opts   *pi.RunOptions
	err    error
}

// attempts is Brain.attempts for pi. The caller holds p.mu.
func (p *PiBrain) attempts(streamOpts StreamOptions) (piAttempt, *piAttempt) {
	build := func() piAttempt {
		prompt, err := argPrompt(providerPi, p.request(streamOpts), p.argOthers()...)
		return piAttempt{prompt: prompt, opts: p.runOptions(liveCLITools(streamOpts)), err: err}
	}
	first := build()
	if p.sessionID == "" {
		return first, nil
	}
	session := p.sessionID
	p.sessionID = ""
	fresh := build()
	p.sessionID = session
	return first, &fresh
}

// noteSession records the CLI session a request reported, unless the request
// was stopped.
func (p *PiBrain) noteSession(ctx context.Context, id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() == nil && id != "" {
		p.sessionID = id
	}
}

// dropForRetry is Brain.dropForRetry for pi.
func (p *PiBrain) dropForRetry(ctx context.Context) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	p.dropSession()
	return true
}

// streamAttempt runs a single pi streaming turn: it sends the attempt's prompt,
// forwards spoken text to out, and captures the CLI session id for resume. It
// returns the raw assistant text, whether any chunk reached out, and any
// terminal stream error. The caller finalizes once, after any resume-failure
// retry, so a failed first attempt never emits the fallback.
func (p *PiBrain) streamAttempt(ctx context.Context, out chan<- string, streamOpts StreamOptions, attempt piAttempt) (string, bool, error) {
	if attempt.err != nil {
		return "", false, attempt.err
	}
	strip := newLabelStripper(p.agentName())

	events, errs := p.client.StreamPrompt(ctx, attempt.prompt, attempt.opts)

	var fullResponse strings.Builder
	streamedAny := false
	var streamErr error
	var usage *pi.Usage

	for ev := range events {
		switch e := ev.(type) {
		case *pi.SessionHeader:
			// The first record of a json-mode run stamps the session id the
			// next turn resumes.
			if e.ID != "" {
				p.noteSession(ctx, e.ID)
			}
		case *pi.MessageUpdate:
			if e.Usage != nil {
				usage = e.Usage
			}
			// Only spoken assistant text is forwarded: the discriminated
			// update also carries reasoning and tool-call deltas.
			if e.AssistantMessageEvent == nil || e.AssistantMessageEvent.Type != "text_delta" {
				continue
			}
			text := e.AssistantMessageEvent.Delta
			if text == "" {
				continue
			}
			fullResponse.WriteString(text)
			if emit := strip.Feed(text); emit != "" {
				if err := sendChunk(ctx, out, emit); err != nil {
					return fullResponse.String(), streamedAny, err
				}
				streamedAny = true
			}
		case *pi.MessageEnd:
			if e.Message == nil || e.Message.Role != "assistant" {
				continue
			}
			if e.Message.Usage != nil {
				usage = e.Message.Usage
			}
			// A terminal error/aborted/length stop reason surfaces on the
			// message, not the process exit; keeping it terminal lets the
			// resume-failure retry run.
			switch e.Message.StopReason {
			case "error", "aborted", "length":
				if streamErr == nil {
					streamErr = fmt.Errorf("pi stream: assistant response ended with stop reason %q", e.Message.StopReason)
				}
			}
		}
	}

	// Drain errors.
	for err := range errs {
		if err != nil && streamErr == nil {
			streamErr = fmt.Errorf("pi stream: %w", err)
		}
	}
	reportPiUsage(usage, streamOpts)

	// Release a short reply the label check still holds — but only on success.
	// On a failed attempt nothing was emitted, so streamedAny stays false and
	// the resume retry can re-stream the reply from the top.
	if streamErr == nil {
		if held := strip.Flush(); held != "" {
			if err := sendChunk(ctx, out, held); err != nil {
				return fullResponse.String(), streamedAny, err
			}
			streamedAny = true
		}
	}

	return fullResponse.String(), streamedAny, streamErr
}

// ThinkFull sends input and waits for the complete response.
func (p *PiBrain) ThinkFull(ctx context.Context, input string, streamOpts StreamOptions) (string, error) {
	// Same append-then-roll-back contract as Claude: the prompt comes from
	// history, and a turn that never answered must not leave its input behind.
	p.mu.Lock()
	restore := len(p.history)
	if !streamOpts.AgentContinuation {
		p.history = append(p.history, Turn{Role: "user", Content: input, Speaker: streamOpts.Speaker, At: time.Now().UTC()})
	}
	p.prepareCatchUp(streamOpts)
	first, fresh := p.attempts(streamOpts)
	p.mu.Unlock()

	response, err := p.thinkFullAttempt(ctx, streamOpts, first)
	// Same stale-session guard as ThinkStream: a rejected --session-id fails the
	// whole call, so drop the id and retry once via the flatten path. The live
	// context check keeps a user cancellation from being treated as a resume
	// failure.
	if err != nil && first.err == nil && fresh != nil && p.dropForRetry(ctx) {
		fmt.Fprintf(os.Stderr, "obey-voice: pi resume failed, retrying without session: %v\n", err)
		response, err = p.thinkFullAttempt(ctx, streamOpts, *fresh)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		// The caller waits for this call, so no later request has started.
		p.history = p.history[:restore]
		return "", err
	}

	p.history = append(p.history, Turn{Role: "samantha", Content: response, At: time.Now().UTC()})
	p.hostContext, p.seed = "", nil
	p.trimHistory()

	return response, nil
}

// thinkFullAttempt runs a single blocking pi turn and captures the session id
// for resume.
func (p *PiBrain) thinkFullAttempt(ctx context.Context, streamOpts StreamOptions, attempt piAttempt) (string, error) {
	if attempt.err != nil {
		return "", attempt.err
	}
	result, err := p.client.RunPromptCtx(ctx, attempt.prompt, attempt.opts)
	if err != nil {
		return "", fmt.Errorf("pi error: %w", err)
	}
	if result == nil {
		return "", fmt.Errorf("pi completed without a result")
	}
	p.noteSession(ctx, result.SessionID)
	reportPiUsage(result.Usage, streamOpts)

	// Strip the label and think block, clean, then fall back, so the fallback
	// is spoken verbatim.
	return spokenOrFallback(cleanForVoice(stripReplyConventions(p.agentName(), result.Text))), nil
}

// reportPiUsage forwards pi's provider-reported usage to the host. pi does not
// expose a completeness flag, so an all-zero usage is reported as unknown
// rather than as a real zero to spend.
func reportPiUsage(usage *pi.Usage, opts StreamOptions) {
	if usage == nil || (usage.Input == 0 && usage.Output == 0 && (usage.Cost == nil || usage.Cost.Total == 0)) {
		if opts.OnWorkerUsage != nil {
			opts.OnWorkerUsage(WorkerUsage{})
		}
		return
	}
	in, out := usage.Input, usage.Output
	if opts.OnUsage != nil {
		opts.OnUsage(in, out)
	}
	wu := WorkerUsage{InputTokens: &in, OutputTokens: &out}
	if usage.Cost != nil && usage.Cost.Total != 0 {
		micro := int64(usage.Cost.Total * 1_000_000)
		wu.ChargeMicroUSD = &micro
	}
	if opts.OnWorkerUsage != nil {
		opts.OnWorkerUsage(wu)
	}
}

// dropSession clears the CLI resume id. Call whenever the session is
// intentionally abandoned (clear/load history, or a rejected --session-id).
func (p *PiBrain) dropSession() {
	p.sessionID = ""
}

// prepareCatchUp is Brain.prepareCatchUp for pi, with the catch-up held to what
// fits beside the rest of the request in one argument. The caller holds p.mu and
// has recorded the request.
func (p *PiBrain) prepareCatchUp(opts StreamOptions) {
	if opts.CatchUp == nil || p.sessionID == "" {
		return
	}
	// A request too large even without its catch-up fails, and keeps the session.
	budget := argCatchUpBudget(p.request(opts), p.argOthers()...)
	if budget >= 0 && catchUpOverflows(providerPi, opts.CatchUp, true, opts.TransientHistory, p.speakerNames, budget) {
		p.dropSession()
	}
}

// Fresh is a sibling with no history and no session to resume: the same CLI,
// prompts and reloaders, a conversation of its own. One per worker job.
func (p *PiBrain) Fresh() Provider {
	return &PiBrain{
		client:          p.client,
		cfg:             p.cfg,
		systemPrompt:    p.systemPrompt,
		turnInstruction: p.turnInstruction,
		personaReloader: p.personaReloader,
		turnReloader:    p.turnReloader,
		speakerNames:    p.speakerNames,
	}
}

// runOptions builds the pi run options shared by the streaming and blocking
// paths. Tool execution is gated by voice_tools_enabled: disabled removes all
// built-in tools and ignores project-local files, so a headless turn never
// waits on a trust prompt; enabled trusts project-local files so pi's own tools
// and skills run without stalling.
func (p *PiBrain) runOptions(toolsEnabled bool) *pi.RunOptions {
	opts := &pi.RunOptions{
		// Appended to pi's own harness system prompt, not a replacement.
		AppendSystemPrompt: p.systemPrompt,
		// The pi CLI runs its own tools, so the working directory must reach
		// the subprocess, not just the prompt text.
		Cwd: config.WorkDirFrom(p.cfg),
		// Empty until the first turn captures a session; once set, the SDK
		// emits --session-id so the CLI owns history server-side. The system
		// prompt is still passed on resume (harmless; dropping flattened
		// history is the win).
		SessionID: p.sessionID,
	}
	if toolsEnabled {
		opts.Approve = true
	} else {
		opts.NoTools = true
		// Headless: ignore project-local files rather than prompt for trust.
		opts.NoApprove = true
	}
	if p.cfg.PiModel != "" {
		opts.Model = p.cfg.PiModel
	}
	return opts
}

// request renders the whole next request, its conversation record held to
// budget. The caller holds p.mu.
func (p *PiBrain) request(opts StreamOptions) func(budget int) string {
	return func(budget int) string {
		return p.buildPrompt(opts, budget) + harnessRoutingContext(p.cfg, opts) + currentRequestContext(p.cfg, opts)
	}
}

// argOthers are the pi CLI's arguments besides the request that vary with the
// conversation.
func (p *PiBrain) argOthers() []string {
	return []string{p.systemPrompt, config.WorkDirFrom(p.cfg)}
}

// buildPrompt renders the next turn for the CLI, as Brain.buildPrompt does.
func (p *PiBrain) buildPrompt(opts StreamOptions, budget int) string {
	return cliSessionPrompt{
		cfg: p.cfg, provider: providerPi, history: p.history, live: p.sessionID != "",
		hostContext: p.hostContext, seed: p.seed, names: p.speakerNames, group: &p.groupContext,
		turnInstruction: p.turnInstruction, budget: budget, boundRecent: true,
	}.render(opts)
}

func (p *PiBrain) trimHistory() {
	// High/low water trim: drop nothing until MaxHistory*2, then cut to
	// MaxHistory, so the retained prefix stays stable between trims instead of
	// sliding every turn.
	if len(p.history) > p.cfg.MaxHistory*2 {
		p.history = p.history[len(p.history)-p.cfg.MaxHistory:]
	}
}

// History returns the conversation history.
func (p *PiBrain) History() []Turn {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.history
}

// ClearHistory wipes conversation history. The CLI session id is dropped too so
// a fresh conversation starts a fresh CLI session instead of resuming the old
// one. The on-disk CLI session is left behind — same ghost policy as Claude:
// harmless and never referenced again.
func (p *PiBrain) ClearHistory() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hostContext, p.seed = "", nil
	p.history = nil
	p.dropSession()
}

// SessionInfo reports the live CLI session for /session display.
func (p *PiBrain) SessionInfo() SessionState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return SessionState{Kind: SessionKindHarness, ID: p.sessionID, Turns: len(p.history)}
}

// LoadHistory restores conversation history from a saved samantha session. No
// live CLI session exists for persisted history, so the id is cleared: the
// first turn after load runs the flatten path, then captures a new session id
// and resumes from there.
func (p *PiBrain) LoadHistory(turns []Turn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loadHistory(turns)
}

func (p *PiBrain) loadHistory(turns []Turn) {
	p.hostContext, p.seed = "", nil
	p.history = normalizePromptHistory(turns)
	p.dropSession()
}

// ReseedContinuity is Brain.ReseedContinuity for pi. turns must lead with the
// compaction summary, as the compaction seed does; the next session starts
// from it.
func (p *PiBrain) ReseedContinuity(turns []Turn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loadHistory(turns)
	if len(turns) > 0 {
		seed := turns[0]
		p.seed = &seed
	}
}

// piPromptRunner is the slice of the pi client the batch adapter needs.
type piPromptRunner interface {
	RunPromptCtx(ctx context.Context, prompt string, opts *pi.RunOptions) (*pi.Result, error)
}

// piBatch adapts the pi CLI client to BatchProvider.
type piBatch struct {
	runner piPromptRunner
	model  string
}

// newPiBatch reuses the interactive constructor for its pi-CLI lookup (and its
// "pi CLI not found" error shape), then keeps only the client — batch calls
// inject no persona and touch no history.
func newPiBatch(cfg *config.Config) (*piBatch, error) {
	b, err := NewPi(cfg)
	if err != nil {
		return nil, err
	}
	return &piBatch{runner: b.client, model: cfg.PiModel}, nil
}

func (p *piBatch) Transform(ctx context.Context, req BatchRequest) (BatchResult, error) {
	if err := ctx.Err(); err != nil {
		return BatchResult{}, err
	}

	opts := &pi.RunOptions{
		// Caller-supplied system prompt only — no persona.
		AppendSystemPrompt: req.SystemPrompt,
		// Batch is a pure text transform: ephemeral, no tools, no trust prompt.
		NoSession: true,
		NoTools:   true,
		NoApprove: true,
	}
	if p.model != "" {
		opts.Model = p.model
	}

	result, err := p.runner.RunPromptCtx(ctx, batchPromptBody(req), opts)
	if err != nil {
		return BatchResult{}, fmt.Errorf("pi batch: %w", err)
	}
	if result == nil {
		return BatchResult{}, fmt.Errorf("pi batch: empty result from model %s", modelIDOrDefault(p.model))
	}

	text := strings.TrimSpace(result.Text)
	if text == "" {
		return BatchResult{}, fmt.Errorf("pi batch: empty response from model %s", modelIDOrDefault(p.model))
	}
	return BatchResult{Text: text, Provider: "pi", Model: modelIDOrDefault(p.model)}, nil
}

func init() {
	register(config.BrainProviderSpec{
		Name: "pi", Description: "Pi CLI", CLIBinary: "pi",
	}, func(cfg *config.Config) (Provider, error) {
		return NewPi(cfg)
	}, func(cfg *config.Config) (BatchProvider, error) {
		return newPiBatch(cfg)
	})
}

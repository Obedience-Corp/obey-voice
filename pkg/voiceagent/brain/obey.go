package brain

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-go-sdk/pkg/obey"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
)

// obeyRunner keeps the SDK transport replaceable without reimplementing its
// protocol. Every operation owns its client and its one-shot daemon session.
type obeyRunner interface {
	run(context.Context, string, *obey.RunOptions, func(obey.Event) error) (*obey.Result, error)
}

type obeySDKRunner struct{ cfg *config.Config }

func (r obeySDKRunner) run(ctx context.Context, prompt string, opts *obey.RunOptions, event func(obey.Event) error) (*obey.Result, error) {
	client, err := obey.NewClientFromPath(obey.WithSocket(r.cfg.ObeySocket), obey.WithWorkingDirectory(config.WorkDirFrom(r.cfg)))
	if err != nil {
		return nil, fmt.Errorf("obey CLI not available; install Obey or select another brain provider: %w", err)
	}
	defer client.Close()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := client.StreamPrompt(runCtx, prompt, opts)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	var callbackErr error
	for stream.Next() {
		if err := event(stream.Event()); err != nil {
			callbackErr = err
			cancel()
			break
		}
	}
	// Result drains bounded cleanup even after cancellation. Never replay a run:
	// a failed response may follow completed daemon-side tool effects.
	result, err := stream.Result()
	if callbackErr != nil {
		return result, callbackErr
	}
	return result, err
}

// ObeyBrain retains Voice's transcript and bounded working history. Voice owns
// the conversation: conversation turns go into one long-lived daemon session
// seeded from the working history, so the daemon keeps tool calls and results
// between turns. Clearing, compaction, a persona or mode switch, or any turn
// voice did not record drops that session, and the next turn seeds a new one,
// so the daemon never carries conversation state voice does not have.
// Transient turns, and configurations without a camp, run one-shot.
type ObeyBrain struct {
	groupContext
	client                                       obeyRunner
	sessions                                     obeySessions
	cfg                                          *config.Config
	personaPrompt, systemPrompt, turnInstruction string
	personaReloader, turnReloader                *promptReloader
	speakerNames                                 SpeakerNames

	// mu guards the conversation state below, which a request's goroutine
	// and the host both reach.
	mu                 sync.Mutex
	canonical, working []Turn
	snapshot           ContinuitySnapshot
	// request is the last streamed request, until it is recorded, abandoned
	// or the conversation is replaced.
	request *streamedRequest
	// live is the daemon session conversation turns go into, nil until the
	// next conversation turn creates one.
	live *obeyLive

	// turnMu keeps one conversation turn at a time in the daemon session.
	turnMu sync.Mutex

	// timerOwner is the owner the conversation's daemon sessions keep timers
	// under; empty on worker siblings, which must not receive the timers.
	timerOwner string
	// timerSink, guarded by mu, takes the daemon's reminders and timer list
	// while bound (BindTimers); remoteTimers is the list last reported.
	timerSink    TimerSink
	remoteTimers []RemoteTimer
	// toolsOff records that the last conversation turn ran without tools, so
	// a session opened ahead of the next turn matches it.
	toolsOff bool
	// closed is set by Close: no session is opened after it.
	closed bool

	// noImages holds the provider and model pairs whose runs refused
	// pictures; their pictures stay on the record but are not sent.
	noImages map[string]bool
}

func init() {
	register(config.BrainProviderSpec{Name: "obey", Description: "Obey daemon", CLIBinary: "obey"},
		func(cfg *config.Config) (Provider, error) { return NewObey(cfg) },
		func(cfg *config.Config) (BatchProvider, error) { return newObeyBatch(cfg) })
}

func validateObeyConfig(cfg *config.Config) error {
	if cfg == nil || strings.TrimSpace(cfg.ObeyProvider) == "" || strings.TrimSpace(cfg.ObeyModel) == "" {
		return fmt.Errorf("obey requires obey_provider and obey_model configured in the daemon")
	}
	switch config.ObeyToolPolicyOf(cfg) {
	case config.ObeyToolPolicyStrict, config.ObeyToolPolicyDaemon, config.ObeyToolPolicyAutonomous:
		return nil
	}
	return fmt.Errorf("unsupported obey_tool_policy %q", cfg.ObeyToolPolicy)
}

func checkObeyInstalled() error {
	client, err := obey.NewClientFromPath()
	if err != nil {
		return programMissing("obey", fmt.Errorf("obey CLI not found on PATH; install Obey or select another brain provider: %w", err))
	}
	return client.Close()
}

func NewObey(cfg *config.Config) (*ObeyBrain, error) {
	if err := checkObeyInstalled(); err != nil {
		return nil, err
	}
	if err := validateObeyConfig(cfg); err != nil {
		return nil, err
	}
	persona, err := personaSystemPrompt(cfg)
	if err != nil {
		return nil, err
	}
	turn, err := turnInstruction(cfg)
	if err != nil {
		return nil, err
	}
	cfg = cfg.Clone()
	b := &ObeyBrain{client: obeySDKRunner{cfg: cfg}, sessions: obeySDKSessions{cfg: cfg}, cfg: cfg, personaPrompt: persona, turnInstruction: turn,
		personaReloader: newPromptReloader(prompts.KindPersona, cfg.Persona, persona, nil),
		turnReloader:    newPromptReloader(prompts.KindTurn, cfg.TurnPrompt, turn, nil)}
	b.systemPrompt = b.assembleSystem(persona)
	b.timerOwner = obeyTimerOwner(cfg.ActivePersona)
	return b, nil
}

func (b *ObeyBrain) assembleSystem(persona string) string {
	return AssembleSystemPrompt(SystemPromptInput{Provider: "obey", Persona: persona, WorkDir: config.WorkDirFrom(b.cfg), Cfg: b.cfg})
}
func (b *ObeyBrain) refreshPrompts(warn func(string)) {
	if b.personaReloader != nil {
		if p, _, err := b.personaReloader.resolve(b.cfg); err == nil {
			b.personaPrompt = p
			b.systemPrompt = b.assembleSystem(p)
		} else if warn != nil {
			warn(err.Error())
		}
	}
	if b.turnReloader != nil {
		if p, _, err := b.turnReloader.resolve(b.cfg); err == nil {
			b.turnInstruction = p
		} else if warn != nil {
			warn(err.Error())
		}
	}
}
func (b *ObeyBrain) ThinkStream(ctx context.Context, input string, opts StreamOptions) (*Stream, error) {
	b.refreshPrompts(opts.OnPromptWarn)
	b.mu.Lock()
	req := newStreamedRequest(b.canonical, input, opts)
	b.request = req
	b.mu.Unlock()
	if _, err := b.runOptions(liveCLITools(opts)); err != nil {
		return nil, err
	}
	out := make(chan string, 8)
	done := make(chan StreamResult, 1)
	go func() {
		defer close(out)
		defer close(done)
		_, err := b.think(ctx, input, opts, req, func(s string) error { return sendChunk(ctx, out, s) })
		done <- StreamResult{Err: err}
	}()
	return &Stream{Chunks: out, Done: done}, nil
}
func (b *ObeyBrain) ThinkFull(ctx context.Context, input string, opts StreamOptions) (string, error) {
	b.refreshPrompts(opts.OnPromptWarn)
	return b.think(ctx, input, opts, nil, func(string) error { return nil })
}

// obeyDelegatesTools reports whether the policy leaves tool permissions to the
// daemon, so a tools-off turn may run.
func obeyDelegatesTools(policy string) bool {
	return policy == config.ObeyToolPolicyDaemon || policy == config.ObeyToolPolicyAutonomous
}

// obeyChatAgent is the agent name the daemon grants obey chat's tools.
const obeyChatAgent = "chat"

func (b *ObeyBrain) runOptions(tools bool) (*obey.RunOptions, error) {
	policy := config.ObeyToolPolicyOf(b.cfg)
	if !tools && !obeyDelegatesTools(policy) {
		return nil, fmt.Errorf("obey: cannot enforce tools off: set obey_tool_policy to daemon to use daemon-managed permissions, or select another brain provider")
	}
	mode := "discussion"
	if tools {
		mode = "supervised"
		// A voice run cannot answer an approval request, so supervised tool
		// use fails; autonomous is the operator's choice to run tools unasked.
		if policy == config.ObeyToolPolicyAutonomous {
			mode = "autonomous"
		}
	}
	profile := strings.TrimSpace(b.cfg.ObeyAgentProfile)
	// The daemon gives a session named "chat" the tools obey chat has: files,
	// shell, network and fest/camp, as the Ollama brain has files and shell.
	// Without it a session gets only the campaign tools. An agent profile,
	// when set, decides the tools instead.
	agent := ""
	if tools && profile == "" {
		agent = obeyChatAgent
	}
	return &obey.RunOptions{SessionOptions: obey.SessionOptions{
		Provider: strings.TrimSpace(b.cfg.ObeyProvider), Model: strings.TrimSpace(b.cfg.ObeyModel),
		Camp: strings.TrimSpace(b.cfg.ObeyCamp), WorkingDirectory: config.WorkDirFrom(b.cfg), Mode: mode,
		Agent: agent, AgentProfile: profile,
	}}, nil
}

// think runs one request. A streamed request req is recorded when it
// completes only while it is still b.request.
func (b *ObeyBrain) think(ctx context.Context, input string, opts StreamOptions, req *streamedRequest, emit func(string) error) (string, error) {
	options, err := b.runOptions(liveCLITools(opts))
	if err != nil {
		return "", err
	}
	if err = opts.workerBudget().AllowTool("Obey daemon tools"); err != nil {
		return "", err
	}
	var raw strings.Builder
	strip := newLabelStripper(b.cfg.AgentName)
	feed := func(text string) error {
		raw.WriteString(text)
		if s := strip.Feed(text); s != "" {
			return emit(s)
		}
		return nil
	}
	files, cleanupFiles, err := b.obeyImageFiles(opts)
	if err != nil {
		return "", err
	}
	defer cleanupFiles()
	options.Files = files
	calls := make(map[string]ToolCall)
	recorded := false
	var live *obeyLive
	// A daemon session that ran a turn voice does not record holds history
	// voice lacks; drop it so the next turn reseeds.
	defer func() {
		if live != nil && !recorded {
			b.mu.Lock()
			b.dropLiveLocked(live)
			b.mu.Unlock()
		}
	}()
	observed := false
	handler := func(ev obey.Event) error {
		if ev.Delta != nil || ev.ToolCall != nil || ev.ToolResult != nil || ev.Approval != nil {
			observed = true
		}
		// Never send reasoning, tool output, diagnostics or approval text to TTS.
		if ev.Delta != nil && ev.Delta.ContentKind == "assistant" {
			return feed(ev.Delta.Text)
		}
		if call := ev.ToolCall; call != nil {
			tool := ToolCall{ID: call.CallID, Name: call.Name, Kind: KindFor(call.Name), Summary: call.Name}
			calls[call.CallID] = tool
			if opts.OnToolStart != nil {
				opts.OnToolStart(tool)
			}
		}
		if result := ev.ToolResult; result != nil && opts.OnToolEnd != nil {
			tool, ok := calls[result.CallID]
			if !ok {
				tool = ToolCall{ID: result.CallID, Kind: KindOther}
			}
			outcome := &events.ToolOutcome{Status: events.ToolOutcomeUnknown}
			if result.Success != nil {
				outcome.Status = events.ToolOutcomeFailed
				if *result.Success {
					outcome.Status = events.ToolOutcomeSucceeded
				}
			}
			if result.Error != "" {
				outcome.Status = events.ToolOutcomeFailed
			}
			opts.OnToolEnd(ToolResult{ToolCall: tool, Err: result.Error, Outcome: outcome})
			delete(calls, result.CallID)
		}
		if ev.Approval != nil {
			return fmt.Errorf("obey: requires approval for %s; resolve daemon permissions before retrying", ev.Approval.ToolName)
		}
		return nil
	}
	result, live, err := b.dispatch(ctx, input, opts, options, handler)
	// A daemon that cannot take this model's pictures refuses the run before
	// it starts. Send the turn again without them, once, and keep pictures
	// from this model from now on. Only a refusal before any event is resent:
	// a run that produced output or called a tool may have had effects.
	if err != nil && len(options.Files) > 0 && !observed && ctx.Err() == nil && obeyRefusedImages(err) {
		b.withholdObeyImages(options.Provider, options.Model)
		if opts.OnImagesWithheld != nil && len(opts.Attachments) > 0 {
			opts.OnImagesWithheld(options.Model, opts.Attachments)
		}
		options.Files = nil
		// dispatch dropped a session that refused them; the resend seeds a
		// new one without pictures.
		result, live, err = b.dispatch(ctx, input, opts, options, handler)
	}
	if result != nil {
		if result.Cleanup == obey.CleanupStopFailed && opts.OnPromptWarn != nil {
			opts.OnPromptWarn("Obey could not stop its owned session " + result.Session.SessionID + "; inspect it in the daemon")
		}
		reportObeyUsage(result.Usage, opts)
	}
	if err != nil {
		return "", fmt.Errorf("obey: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if result == nil {
		return "", fmt.Errorf("obey completed without a result")
	}
	// v1 has no live deltas. v2 final text repeats deltas; emit only a missing
	// suffix, and reject a conflicting final rather than speaking it twice.
	final := result.Text
	if raw.Len() == 0 {
		if err = feed(final); err != nil {
			return "", err
		}
	} else if strings.HasPrefix(final, raw.String()) {
		if err = feed(strings.TrimPrefix(final, raw.String())); err != nil {
			return "", err
		}
	} else if final != "" {
		return "", fmt.Errorf("obey completion disagrees with streamed text")
	}
	if s := strip.Flush(); s != "" {
		if err = emit(s); err != nil {
			return "", err
		}
	}
	response := cleanForVoice(stripReplyConventions(b.cfg.AgentName, raw.String()))
	if strings.TrimSpace(response) == "" {
		return "", fmt.Errorf("obey completed without assistant text")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !opts.TransientHistory && (req == nil || b.request == req) {
		if !opts.AgentContinuation {
			t := Turn{Role: "user", Content: input, Speaker: opts.Speaker, At: time.Now().UTC()}
			if opts.OriginalInput != "" {
				t.Content = opts.OriginalInput
				t.RoutedInput = input
			}
			b.appendTurn(t)
		}
		reply := Turn{Role: "assistant", Content: response, At: time.Now().UTC(), PersonaID: b.cfg.ActivePersona, PersonaDisplayName: b.cfg.AgentName}
		if i := opts.Identity; i != nil {
			reply.PersonaID = i.PersonaID
			reply.PersonaDisplayName = i.PersonaDisplayName
			reply.PromptHash = i.PromptHash
			reply.ResponseID = i.ResponseID
		}
		b.appendTurn(reply)
		b.recordLiveLocked(live)
		recorded = true
	}
	return response, nil
}

func reportObeyUsage(usage obey.Usage, opts StreamOptions) {
	// SDK zeroes can mean missing fields. Only complete accounting establishes
	// exact totals; partial/missing usage stays unknown to budget enforcement.
	if usage.Complete == nil || !*usage.Complete {
		if opts.OnWorkerUsage != nil {
			opts.OnWorkerUsage(WorkerUsage{})
		}
		return
	}
	in, out := int(usage.InputTokens), int(usage.OutputTokens)
	if opts.OnUsage != nil {
		opts.OnUsage(in, out)
	}
	if opts.OnWorkerUsage != nil {
		opts.OnWorkerUsage(WorkerUsage{InputTokens: &in, OutputTokens: &out})
	}
}

// buildPrompt is the seeding prompt over the working view; see
// buildTurnPrompt. Called with b.mu held.
func (b *ObeyBrain) buildPrompt(input string, opts StreamOptions) string {
	return b.buildTurnPrompt(input, opts, b.working, true)
}

// buildTurnPrompt is called with b.mu held. A seeding prompt starts a daemon
// session or one-shot run: it carries the system prompt and history. A
// follow-up prompt goes into a session that already has both, so history holds
// only turns voice recorded without it.
func (b *ObeyBrain) buildTurnPrompt(input string, opts StreamOptions, history []Turn, seed bool) string {
	var parts []string
	if seed {
		parts = append(parts, b.systemPrompt)
	}
	if !opts.AgentContinuation {
		parts = append(parts, ApplicationRequestContext(b.cfg, "obey", input))
	}
	parts = append(parts, b.groupContext.promptWith(b.cfg, b.cfg.AgentName, b.snapshot.Speakers, b.working))
	if len(history) > 0 {
		parts = append(parts, systemPrompt(b.cfg, "daemon-history", nil))
		for _, t := range history {
			parts = append(parts, cliHistoryRecord(unviewedTurn(t), b.speakerNames))
		}
	}
	parts = append(parts, WorkResultsPrompt(opts.WorkResults))
	if opts.AgentContinuation {
		parts = append(parts, systemPrompt(b.cfg, "daemon-continuation", nil), input)
	} else {
		parts = append(parts, promptUserLine(Turn{Role: "user", Content: input, Speaker: opts.Speaker}, b.cfg.AgentName, b.speakerNames))
	}
	if !opts.OmitTurnInstruction {
		parts = append(parts, b.turnInstruction)
	}
	return joinPromptParts(parts...) + harnessRoutingContext(b.cfg, opts) + currentRequestContext(b.cfg, opts)
}

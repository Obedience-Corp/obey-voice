package brain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/utterance"
	"io"
	"math"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"

	"github.com/lancekrogers/claude-code-go/pkg/claude"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/textclean"
)

func init() {
	register(config.BrainProviderSpec{
		Name: "claude", Description: "Claude CLI", CLIBinary: "claude",
	}, func(cfg *config.Config) (Provider, error) {
		return New(cfg)
	}, func(cfg *config.Config) (BatchProvider, error) {
		return newClaudeBatch(cfg)
	})
}

// claudeRunner is the slice of the claude client the interactive Brain needs:
// the streaming path for voice/TUI turns and the blocking path for text turns,
// each with a content-block variant for requests that carry images.
// Narrowing it to an interface lets tests inject a fake without shelling out to
// a real claude CLI. *claude.ClaudeClient satisfies it.
type claudeRunner interface {
	StreamPrompt(ctx context.Context, prompt string, opts *claude.RunOptions) (<-chan claude.Message, <-chan error)
	RunPromptCtx(ctx context.Context, prompt string, opts *claude.RunOptions) (*claude.ClaudeResult, error)
	RunFromStdinCtx(ctx context.Context, stdin io.Reader, prompt string, opts *claude.RunOptions) (*claude.ClaudeResult, error)
	StreamContent(ctx context.Context, blocks []claude.ContentBlock, opts *claude.RunOptions) (<-chan claude.Message, <-chan error)
	RunContentCtx(ctx context.Context, blocks []claude.ContentBlock, opts *claude.RunOptions) (*claude.ClaudeResult, error)
}

// maxInlinePromptBytes is where the SDK's streaming path stops passing the
// prompt as an argument and pipes it on stdin: Linux refuses one argument of
// 128 KiB or more. The blocking path switches at the same size.
const maxInlinePromptBytes = 100 << 10

// Brain manages conversation with Claude via claude-code-go.
type Brain struct {
	groupContext
	client          claudeRunner
	cfg             *config.Config
	systemPrompt    string
	personaReloader *promptReloader
	turnReloader    *promptReloader
	turnInstruction string
	// speakerNames resolves stable speaker ids for flatten prompts (optional).
	speakerNames SpeakerNames

	// mu guards the conversation state below. A request its turn stopped can
	// still be ending while the next one runs, so a request reads this state
	// only as it starts and changes it only while its context is live.
	mu          sync.Mutex
	history     []Turn
	hostContext string // queued host-authored context for the next resumed CLI request
	// sessionID is the claude CLI session captured on the first turn and reused
	// via --resume thereafter, so subsequent turns send only the new input and
	// get Anthropic-side prompt caching. Empty until the first turn captures it;
	// scoped to this Brain, which is constructed per conversation.
	sessionID string
	// promptTokens is the prompt size the CLI reported for the most recent
	// request: new input plus whatever the cache served. Resuming replays the
	// whole transcript, so this is the number that grows without bound and the
	// one the session budget watches. ThinkFull falls back to a local estimate
	// because ClaudeResult drops usage.
	promptTokens int
	// sessionWarned marks that the warn threshold fired for the current CLI
	// session, so a long session warns once instead of every turn. Re-armed by
	// dropSession.
	sessionWarned bool
	// seed is a compaction summary that stands in for what the dropped session
	// held, until a request starts a new session from it.
	seed *Turn
}

// SetSpeakerNames attaches a rename table for user-turn prompt attribution.
func (b *Brain) SetSpeakerNames(names SpeakerNames) { b.speakerNames = names }

func (b *Brain) agentName() string {
	if b.cfg != nil {
		return b.cfg.AgentName
	}
	return ""
}

// claudeUsage is the token accounting the CLI reports on each assistant
// message. Prompt tokens are split across three fields depending on what the
// cache served, so the real prompt size is their sum.
type claudeUsage struct {
	InputTokens         int `json:"input_tokens"`
	CacheReadTokens     int `json:"cache_read_input_tokens"`
	CacheCreationTokens int `json:"cache_creation_input_tokens"`
	OutputTokens        int `json:"output_tokens"`
}

func (u claudeUsage) prompt() int {
	return u.InputTokens + u.CacheReadTokens + u.CacheCreationTokens
}

// Turn represents a single conversation exchange.
type Turn struct {
	TypedInput    string               `json:"typed_input,omitempty"`
	Utterance     *utterance.Finalized `json:"utterance,omitempty"`
	AudioRetained bool                 `json:"audio_retained,omitempty"`
	Attachments   []chatmedia.Ref      `json:"attachments,omitempty"`
	// OpenedImages are the pictures a persona opened with view_image while
	// answering this user turn. They are not the user's attachments, and the
	// chat never shows them as sent by the user.
	OpenedImages []chatmedia.Ref `json:"opened_images,omitempty"`
	// PostedImages are the pictures on the replies before this user turn,
	// which a local-model request carries on it. They are not the user's
	// attachments, and the chat never shows them as sent by the user.
	PostedImages []PostedImage `json:"posted_images,omitempty"`
	// RoutedInput is the request sent to the model after a direct address was
	// removed. Content retains the original finalized input for the transcript.
	RoutedInput string `json:"routed_input,omitempty"`
	Role        string `json:"role"`
	Content     string `json:"content"`
	// Disposition marks an incomplete assistant response without rewriting the
	// authentic transcript. Model projections can bound its unfinished tail.
	Disposition string `json:"disposition,omitempty"`
	// HostNote is something the host recorded with an assistant turn for the
	// model to read later. It is not part of what was said: it is never shown
	// or spoken, and Content stays the authentic reply.
	HostNote string `json:"host_note,omitempty"`
	// HostLine marks the reply the host wrote for a routed turn, such as a
	// hand-off acknowledgement, so it is not mistaken for the model's. JobID
	// is the job that acknowledgement is for; empty when none was accepted.
	HostLine bool   `json:"host_line,omitempty"`
	JobID    string `json:"job_id,omitempty"`
	// Speaker is the stable live label for user turns (speaker-1). Empty for
	// assistant turns and unlabeled single-user chat. Optional on disk so
	// older sessions load unchanged.
	Speaker string `json:"speaker,omitempty"`
	// ToolCalls is the assistant tool-call payload. Empty assistants that
	// requested tools used to persist as content-only, so a resume sent
	// stranded tool results and Ollama 500'd with "no user query found".
	ToolCalls []TurnToolCall `json:"tool_calls,omitempty"`
	// ToolName / ToolCallID belong on role=tool results (Ollama wire fields).
	ToolName   string `json:"tool_name,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	// At is when this turn was appended to history, stamped at every
	// append site in this provider and in grok.go. It is the zero value
	// (and so does not survive a round-trip through this field's own
	// omitempty — encoding/json never omits a zero struct) for every turn
	// that predates this field or came from a provider that does not stamp
	// it (ollama, for now); session.go's own JSON consumers treat a zero
	// time as "no timestamp" explicitly rather than trusting omitempty here.
	At                 time.Time `json:"at,omitempty"`
	PersonaID          string    `json:"persona_id,omitempty"`
	PersonaDisplayName string    `json:"persona_display_name,omitempty"`
	PromptHash         string    `json:"prompt_hash,omitempty"`
	ResponseID         string    `json:"response_id,omitempty"`
	// SentLines are the lines a local model's requests set after this user
	// input, kept as last sent once the turn ran a tool, so later requests
	// repeat them and the server can reuse what it read. Not saved.
	SentLines string `json:"-"`
	// Thinking is the reasoning a local model wrote before this turn's tool
	// calls, sent back with them for the same reason. Not saved.
	Thinking string `json:"-"`
}

// PostedImage is a picture on a reply, with who wrote the reply.
type PostedImage struct {
	Ref                chatmedia.Ref `json:"ref"`
	PersonaID          string        `json:"persona_id,omitempty"`
	PersonaDisplayName string        `json:"persona_display_name,omitempty"`
}

// TurnIdentity is immutable historical assistant identity.
type TurnIdentity struct {
	PersonaID          string `json:"persona_id,omitempty"`
	PersonaDisplayName string `json:"persona_display_name,omitempty"`
	PromptHash         string `json:"prompt_hash,omitempty"`
	ResponseID         string `json:"response_id,omitempty"`
}

// TurnToolCall is the persistable form of an Ollama assistant tool call.
type TurnToolCall struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// newClaudeClient finds the claude CLI the way every Claude brain does.
func newClaudeClient() (*claude.ClaudeClient, error) {
	binPath, err := exec.LookPath("claude")
	if err != nil {
		return nil, programMissing("claude", fmt.Errorf("claude CLI not found on PATH: %w", err))
	}
	return claude.NewClient(binPath), nil
}

// ClaudeModels returns the model values the installed claude CLI offers, in
// its order and including its own "default" entry. It asks the same binary
// from the same working directory a Claude brain runs in, so project settings
// such as availableModels apply. No prompt is sent and no model is called.
func ClaudeModels(ctx context.Context, cfg *config.Config) ([]string, error) {
	client, err := newClaudeClient()
	if err != nil {
		return nil, err
	}
	models, err := client.SupportedModels(ctx, &claude.RunOptions{WorkingDirectory: config.WorkDirFrom(cfg)})
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(models))
	for _, m := range models {
		values = append(values, m.Value)
	}
	return values, nil
}

// New creates a Brain instance.
func New(cfg *config.Config) (*Brain, error) {
	client, err := newClaudeClient()
	if err != nil {
		return nil, err
	}

	systemPrompt, err := personaSystemPrompt(cfg)
	if err != nil {
		return nil, err
	}
	turn, err := turnInstruction(cfg)
	if err != nil {
		return nil, err
	}

	b := &Brain{
		client:          client,
		cfg:             cfg,
		systemPrompt:    systemPrompt,
		turnInstruction: turn,
		personaReloader: newPromptReloader(prompts.KindPersona, cfg.Persona, systemPrompt, func(hash string) {
			fmt.Fprintf(os.Stderr, "obey-voice: persona prompt changed (hash %s)\n", hash)
		}),
		turnReloader: newPromptReloader(prompts.KindTurn, cfg.TurnPrompt, turn, nil),
	}
	b.systemPrompt = b.assembleSystem(systemPrompt)
	return b, nil
}

// Available returns true if the claude CLI is on PATH.
func (b *Brain) Available() bool {
	_, err := exec.LookPath("claude")
	return err == nil
}

// runOptions builds the per-turn claude run options. Tool execution is gated
// by voice_tools_enabled: disabled removes every built-in tool and uses the
// default permission mode, while enabled keeps the default tool set with
// bypassPermissions so hands-free tool calls don't stall on permission
// prompts.
func (b *Brain) runOptions(format claude.OutputFormat, toolsEnabled bool) *claude.RunOptions {
	mode := claude.PermissionModeDefault
	var tools []string
	if toolsEnabled {
		mode = claude.PermissionModeBypassPermissions
	} else {
		// The Claude CLI reserves an empty --tools value for disabling all
		// built-ins. A one-element slice makes the SDK emit `--tools ""`;
		// a nil/empty slice would omit the flag and leave all tools available.
		tools = []string{""}
	}
	return &claude.RunOptions{
		Format: format,
		// A worker's pin reaches claude_model through WorkerBrainConfig, so
		// live turns, workers, routing and catch-up all read one field.
		Model:          claudeModel(b.cfg),
		SystemPrompt:   b.systemPrompt,
		PermissionMode: mode,
		Tools:          tools,
		// A worker's fence, as far as the CLI can hold it: the prompt names
		// the boundary, and the one command that turns a boundary slip into
		// another campaign's checkout is denied outright.
		DisallowedTools: workerDeniedTools(b.cfg),
		// The CLI owns its own tools, so the agent's working directory has to
		// reach it as a real cwd — telling it in the prompt only would leave
		// every Read/Bash rooted wherever this process happens to be.
		WorkingDirectory: config.WorkDirFrom(b.cfg),
		// Empty until the first turn captures a session; once set, the SDK emits
		// --resume so the CLI owns history server-side. The system prompt is still
		// passed on resume (harmless; dropping flattened history is the win).
		ResumeID: b.sessionID,
		// A worker job is one conversation that nobody resumes, and its
		// transcript has no business in ~/.claude/projects next to the
		// user's own sessions for that directory.
		NoSessionPersistence: b.cfg != nil && b.cfg.IsWorker,
	}
}

// claudeFailure wraps a failed CLI run with the last line it printed on
// stderr. The SDK keeps stderr out of its message, which for an unknown
// --model says only "Input validation failed".
func claudeFailure(what string, err error) error {
	var cliErr *claude.ClaudeError
	if errors.As(err, &cliErr) {
		if stderr, ok := cliErr.Details["stderr"].(string); ok {
			lines := strings.Split(strings.TrimSpace(stderr), "\n")
			if line := strings.TrimSpace(lines[len(lines)-1]); line != "" {
				if runes := []rune(line); len(runes) > 240 {
					line = string(runes[:240]) + "…"
				}
				return fmt.Errorf("%s: %w: %s", what, err, line)
			}
		}
	}
	return fmt.Errorf("%s: %w", what, err)
}

// claudeModel is the --model value for cfg; empty and "default" leave the
// choice to the CLI.
func claudeModel(cfg *config.Config) string {
	return config.BrainModelFor(cfg, providerClaude)
}

// ThinkStream sends input to Claude and returns a channel of streaming message chunks.
// Each message on the channel may contain partial text.
// assembleSystem builds Claude's system prompt through the shared policy.
// R-P3: Claude previously received the persona prompt alone, with no machine
// grounding, so it could not answer "what directory am I in" that ollama could.
func (b *Brain) assembleSystem(persona string) string {
	workDir := config.WorkDirFrom(b.cfg)
	return AssembleSystemPrompt(SystemPromptInput{
		Provider: providerClaude,
		Persona:  persona,
		WorkDir:  workDir,
		Cfg:      b.cfg,
	})
}

// refreshPrompts re-resolves the persona and turn documents this session is
// bound to, so an edit lands on the next turn. Resolution failures keep the
// last good text and surface as a warning rather than ending the turn.
func (b *Brain) refreshPrompts(onWarn func(string)) {
	if persona, _, err := b.personaReloader.resolve(b.cfg); err == nil {
		b.systemPrompt = b.assembleSystem(persona)
	} else if onWarn != nil {
		onWarn(err.Error())
	}
	if turn, _, err := b.turnReloader.resolve(b.cfg); err == nil {
		b.turnInstruction = turn
	} else if onWarn != nil {
		onWarn(err.Error())
	}
}

func (b *Brain) ThinkStream(ctx context.Context, input string, streamOpts StreamOptions) (*Stream, error) {
	b.refreshPrompts(streamOpts.OnPromptWarn)
	b.mu.Lock()
	b.prepareCatchUp(streamOpts.CatchUp, streamOpts.TransientHistory)
	// A summary request is not sent earlier images: the record carries their lines.
	earlier, replay := userAttachments(b.history), b.sessionID == "" && !streamOpts.TransientHistory
	b.mu.Unlock()
	images, err := requestImages(earlier, replay, streamOpts.Attachments)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	held := len(b.history)
	line := Turn{Role: "user", Content: input, Speaker: streamOpts.Speaker, At: time.Now().UTC()}
	// A handoff from another agent is not a user turn.
	if !streamOpts.AgentContinuation {
		b.history = append(b.history, line)
	}
	first, fresh := b.attempts(claude.StreamJSONOutput, streamOpts)
	b.mu.Unlock()

	out := make(chan string, 8)
	done := make(chan StreamResult, 1)
	go func() {
		defer close(out)
		defer close(done)

		raw, streamedAny, err := b.streamAttempt(ctx, out, streamOpts, first, images)
		// A stale/rejected --resume session errors before any text streams. Drop
		// the id and retry once via the flatten path so one bad CLI session file
		// can't wedge the conversation. Guard on !streamedAny to avoid re-speaking
		// already-emitted audio, and on a live context so a user barge-in cancel
		// is not mistaken for a resume failure.
		if err != nil && fresh != nil && !streamedAny && !errors.Is(err, errImageRefused) && b.dropForRetry(ctx) {
			fmt.Fprintf(os.Stderr, "obey-voice: claude resume failed, retrying without session: %v\n", err)
			var retry []claude.ContentBlock
			if retry, err = requestImages(earlier, !streamOpts.TransientHistory, streamOpts.Attachments); err == nil {
				raw, _, err = b.streamAttempt(ctx, out, streamOpts, *fresh, retry)
			}
		}
		if err == nil {
			// However the CLI ends a stopped request, it leaves this
			// provider alone: the next request may already be running.
			err = ctx.Err()
		}
		if err != nil {
			done <- StreamResult{Err: err}
			return
		}

		response, finErr := finalizeStreamedText(ctx, out, stripReplyConventions(b.agentName(), raw))
		if finErr != nil {
			done <- StreamResult{Err: finErr}
			return
		}
		b.mu.Lock()
		if err := ctx.Err(); err != nil {
			b.mu.Unlock()
			done <- StreamResult{Err: err}
			return
		}
		// Only an answered line keeps its images for a later fresh session.
		if len(streamOpts.Attachments) > 0 && !streamOpts.AgentContinuation && held < len(b.history) &&
			b.history[held].At.Equal(line.At) && b.history[held].Content == line.Content {
			b.history[held].Attachments = slices.Clone(streamOpts.Attachments)
		}
		b.history = append(b.history, Turn{Role: "samantha", Content: response, At: time.Now().UTC()})
		b.hostContext, b.seed = "", nil
		b.trimHistory()
		// Checked after the turn lands so a reset never costs the turn in flight.
		b.enforceSessionBudget()
		warn := b.sessionWarning()
		b.mu.Unlock()
		warn.report(streamOpts)
		done <- StreamResult{}
	}()

	return &Stream{Chunks: out, Done: done}, nil
}

// claudeAttempt is one CLI request as the provider's state stood when its
// request started.
type claudeAttempt struct {
	prompt string
	opts   *claude.RunOptions
}

// attempts builds a request's attempt and, when it resumes a session, the
// attempt without one that a rejected resume falls back to. The caller holds
// b.mu.
func (b *Brain) attempts(format claude.OutputFormat, streamOpts StreamOptions) (claudeAttempt, *claudeAttempt) {
	build := func() claudeAttempt {
		return claudeAttempt{
			prompt: b.buildPrompt(streamOpts) + harnessRoutingContext(b.cfg, streamOpts) + currentRequestContext(b.cfg, streamOpts),
			opts:   b.runOptions(format, liveCLITools(streamOpts)),
		}
	}
	first := build()
	if b.sessionID == "" {
		return first, nil
	}
	session := b.sessionID
	b.sessionID = ""
	fresh := build()
	b.sessionID = session
	return first, &fresh
}

// noteSession records the CLI session and prompt size a request reported,
// unless the request was stopped.
func (b *Brain) noteSession(ctx context.Context, id string, promptTokens int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if id != "" {
		b.sessionID = id
	}
	if promptTokens > 0 {
		b.promptTokens = promptTokens
	}
}

// dropForRetry drops a session the CLI rejected so the request can retry
// without it, and reports false when the request was stopped meanwhile.
func (b *Brain) dropForRetry(ctx context.Context) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	b.dropSession()
	return true
}

// enforceSessionBudget drops the CLI session once the transcript it replays
// grows past claude_max_session_tokens. Resuming hands the whole session back to
// the model every turn, so prompt size — and with it TTFT and cache-write cost —
// climbs for as long as the conversation lives. Dropping the id makes the next
// turn start a fresh CLI session from flattened history (the same bounded window
// the pre-resume code always sent), which re-floors the cost.
//
// Local history is untouched: the reset changes only which prefix the model
// sees, never what the user said.
func (b *Brain) enforceSessionBudget() {
	budget := b.cfg.ClaudeMaxSessionTokens
	if budget <= 0 || b.sessionID == "" || b.promptTokens < budget {
		return
	}
	// Log every reset: each one floors the model back to the flatten window and
	// is a real context change the user should be able to see in the log.
	fmt.Fprintf(os.Stderr, "obey-voice: claude session past claude_max_session_tokens=%d; starting a fresh session from recent history\n", budget)
	b.dropSession()
}

// dropSession clears the CLI resume id and the budget counter. Call whenever the
// session is intentionally abandoned (budget reset, clear/load history, or a
// rejected --resume), so a stale high promptTokens cannot force an immediate
// re-reset on the next successful turn.
func (b *Brain) dropSession() {
	b.sessionID = ""
	b.promptTokens = 0
	b.sessionWarned = false
}

// Fresh is a sibling with no history and no session to resume: the same CLI,
// prompts and reloaders, a conversation of its own. One per worker job.
func (b *Brain) Fresh() Provider {
	return &Brain{
		client:          b.client,
		cfg:             b.cfg,
		systemPrompt:    b.systemPrompt,
		personaReloader: b.personaReloader,
		turnReloader:    b.turnReloader,
		turnInstruction: b.turnInstruction,
		speakerNames:    b.speakerNames,
	}
}

// sessionWarning surfaces the replayed prompt size once per CLI session when
// it crosses claude_session_warn_tokens. Warning is the default posture — the
// fuse above is opt-in — so a runaway session is visible without being
// silently dropped. Runs after enforceSessionBudget: a fuse reset clears the
// id, which also suppresses a warning about a session that no longer exists.
// The caller holds b.mu and reports the warning once it is released.
func (b *Brain) sessionWarning() sessionWarning {
	threshold := b.cfg.ClaudeSessionWarnTokens
	if threshold <= 0 || b.sessionWarned || b.sessionID == "" || b.promptTokens < threshold {
		return sessionWarning{}
	}
	b.sessionWarned = true
	return sessionWarning{tokens: b.promptTokens, threshold: threshold}
}

type sessionWarning struct{ tokens, threshold int }

func (w sessionWarning) report(streamOpts StreamOptions) {
	if w.threshold == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "obey-voice: claude session prompt is %d tokens (claude_session_warn_tokens=%d); consider clearing the conversation\n", w.tokens, w.threshold)
	if streamOpts.OnSessionWarn != nil {
		streamOpts.OnSessionWarn(w.tokens, w.threshold)
	}
}

// streamAttempt runs a single Claude streaming turn: it sends the attempt's
// prompt and images, forwards assistant text to out, and captures the CLI
// session id for resume. It returns the raw (uncleaned) assistant text,
// whether any chunk reached out, and any terminal stream error. It does not
// touch b.history or the fallback text — the caller finalizes once, after any
// resume-failure retry, so a failed first attempt never emits the fallback.
func (b *Brain) streamAttempt(ctx context.Context, out chan<- string, streamOpts StreamOptions, attempt claudeAttempt, images []claude.ContentBlock) (string, bool, error) {
	strip := newLabelStripper(b.agentName())

	// Partial (stream_event) messages are not requested: chunking is
	// per-assistant-message, so deltas would be discarded anyway.
	var messages <-chan claude.Message
	var errs <-chan error
	if len(images) > 0 {
		messages, errs = b.client.StreamContent(ctx, contentBlocks(attempt.prompt, images), attempt.opts)
	} else {
		messages, errs = b.client.StreamPrompt(ctx, attempt.prompt, attempt.opts)
	}

	var fullResponse strings.Builder
	streamedAny := false
	var streamErr error
	var resultErr error
	var usageInputTotal, usageOutputTotal int
	var haveInput, haveOutput bool

	for msg := range messages {
		// The CLI stamps session_id on its init and result messages; capture it
		// from whichever arrives so the next turn can resume.
		if msg.SessionID != "" {
			b.noteSession(ctx, msg.SessionID, 0)
		}

		// Extract text content from assistant messages
		if msg.Type == "assistant" {
			var content struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				// The CLI stamps per-request usage on the assistant message. The
				// SDK keeps it because Message is raw JSON; the result message's
				// copy is dropped by the SDK's typed struct, so read it here.
				Usage *claudeUsage `json:"usage"`
			}
			if err := json.Unmarshal(msg.Message, &content); err == nil {
				if u := content.Usage; u != nil {
					// Budget watches the full prompt (input + cache reads +
					// cache writes): that is what --resume replays next turn.
					b.noteSession(ctx, "", u.prompt())
					// OnUsage "prefill" is the tokens the server actually
					// processed this turn — exclude cache reads so a warm
					// prefix still shows a small prefill and cache regressions
					// stay visible in the activity feed.
					prefill := u.InputTokens + u.CacheCreationTokens
					if streamOpts.OnUsage != nil && prefill+u.OutputTokens > 0 {
						streamOpts.OnUsage(prefill, u.OutputTokens)
					}
					usageInputTotal += u.prompt()
					usageOutputTotal += u.OutputTokens
					haveInput, haveOutput = usageInputTotal > 0, usageOutputTotal > 0
				}
				for _, c := range content.Content {
					if c.Type == "text" && c.Text != "" {
						fullResponse.WriteString(c.Text)
						if emit := strip.Feed(c.Text); emit != "" {
							if err := sendChunk(ctx, out, emit); err != nil {
								return fullResponse.String(), streamedAny, err
							}
							streamedAny = true
						}
					}
				}
			}
		}

		// Check for final result
		if msg.Type == "result" {
			if streamOpts.OnWorkerUsage != nil {
				var input, output *int
				if haveInput {
					v := usageInputTotal
					input = &v
				}
				if haveOutput {
					v := usageOutputTotal
					output = &v
				}
				charge := chargeMicroUSD(msg.CostUSD)
				streamOpts.OnWorkerUsage(WorkerUsage{InputTokens: input, OutputTokens: output, ChargeMicroUSD: charge})
			}
			// The CLI can report failure with exit 0 and is_error on the result
			// (max turns, execution error, some session rejections). Without this
			// the error text would be spoken as the reply and a stale --resume
			// would never reach the flatten retry.
			if msg.IsError && fullResponse.Len() == 0 {
				resultErr = resultError("claude", msg.Subtype, msg.Result)
			}
			if msg.Result != "" && fullResponse.Len() == 0 && !msg.IsError {
				fullResponse.WriteString(msg.Result)
				if emit := strip.Feed(msg.Result); emit != "" {
					if err := sendChunk(ctx, out, emit); err != nil {
						return fullResponse.String(), streamedAny, err
					}
					streamedAny = true
				}
			}
		}
	}

	// Drain errors
	for err := range errs {
		if err != nil {
			if streamErr == nil {
				streamErr = claudeFailure("claude stream", err)
			}
		}
	}
	switch {
	case streamErr == nil:
		streamErr = resultErr
	case resultErr != nil:
		// A CLI that exits non-zero after an is_error result may print nothing
		// on stderr; the result is then the only text naming the cause.
		streamErr = fmt.Errorf("%w: %w", streamErr, resultErr)
	}
	if refused := imageRefusal(images, resultErr); refused != nil {
		streamErr = refused
	} else if refused := imageRefusal(images, streamErr); refused != nil {
		streamErr = refused
	}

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

// resultError turns a CLI result marked is_error into a Go error attributed to
// the named provider, preserving the CLI's own text so the log and degraded
// path can show it.
func resultError(provider, subtype, text string) error {
	detail := strings.TrimSpace(text)
	switch {
	case subtype != "" && detail != "":
		return fmt.Errorf("%s result error (%s): %s", provider, subtype, detail)
	case subtype != "":
		return fmt.Errorf("%s result error (%s)", provider, subtype)
	case detail != "":
		return fmt.Errorf("%s result error: %s", provider, detail)
	}
	return fmt.Errorf("%s result error", provider)
}

// ThinkFull sends input and waits for the complete response.
func (b *Brain) ThinkFull(ctx context.Context, input string, streamOpts StreamOptions) (string, error) {
	// The prompt is built from history, so the input has to be appended before
	// the call — and rolled back if the turn never produced an answer, or the
	// unanswered prompt stays in the transcript as a user turn.
	b.mu.Lock()
	b.prepareCatchUp(streamOpts.CatchUp, streamOpts.TransientHistory)
	earlier, replay := userAttachments(b.history), b.sessionID == "" && !streamOpts.TransientHistory
	b.mu.Unlock()
	images, err := requestImages(earlier, replay, streamOpts.Attachments)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	restore := len(b.history)
	if !streamOpts.AgentContinuation {
		b.history = append(b.history, Turn{Role: "user", Content: input, Speaker: streamOpts.Speaker, At: time.Now().UTC(), Attachments: slices.Clone(streamOpts.Attachments)})
	}
	first, fresh := b.attempts(claude.JSONOutput, streamOpts)
	b.mu.Unlock()

	response, err := b.thinkFullAttempt(ctx, streamOpts, first, images)
	// Same stale-session guard as ThinkStream: a rejected --resume fails the
	// whole call, so drop the id and retry once via the flatten path. The live
	// context check keeps a user cancellation from being treated as a resume
	// failure.
	if err != nil && fresh != nil && !errors.Is(err, errImageRefused) && b.dropForRetry(ctx) {
		fmt.Fprintf(os.Stderr, "obey-voice: claude resume failed, retrying without session: %v\n", err)
		if images, err = requestImages(earlier, !streamOpts.TransientHistory, streamOpts.Attachments); err == nil {
			response, err = b.thinkFullAttempt(ctx, streamOpts, *fresh, images)
		}
	}
	b.mu.Lock()
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		// The caller waits for this call, so no later request has started.
		b.history = b.history[:restore]
		b.mu.Unlock()
		return "", err
	}

	b.history = append(b.history, Turn{Role: "samantha", Content: response, At: time.Now().UTC()})
	b.hostContext, b.seed = "", nil
	b.trimHistory()
	// ClaudeResult has no usage fields, so estimate the replayed session size
	// from local history and enforce the same cap as ThinkStream. Stream turns
	// overwrite promptTokens with real CLI usage when available.
	b.promptTokens = b.estimateSessionTokens()
	b.enforceSessionBudget()
	warn := b.sessionWarning()
	b.mu.Unlock()
	warn.report(streamOpts)

	return response, nil
}

// estimateSessionTokens approximates the CLI-replayed prompt size when usage is
// unavailable (blocking path). chars/4 is a coarse but stable stand-in for
// Anthropic tokenization; the stream path replaces it with real numbers.
func (b *Brain) estimateSessionTokens() int {
	n := len(b.systemPrompt)
	for _, t := range b.history {
		n += len(t.Content)
	}
	if n == 0 {
		return 0
	}
	return (n + 3) / 4
}

// thinkFullAttempt runs a single blocking Claude turn and captures the session
// id for resume. JSON output is required here (not plain text): the SDK only
// populates ClaudeResult.SessionID when it parses a JSON transcript.
func (b *Brain) thinkFullAttempt(ctx context.Context, streamOpts StreamOptions, attempt claudeAttempt, images []claude.ContentBlock) (string, error) {
	prompt, opts := attempt.prompt, attempt.opts
	var result *claude.ClaudeResult
	var err error
	switch {
	case len(images) > 0:
		// Content blocks go on stdin as stream-json, whatever their size.
		result, err = b.client.RunContentCtx(ctx, contentBlocks(prompt, images), opts)
	case len(prompt) >= maxInlinePromptBytes:
		result, err = b.client.RunFromStdinCtx(ctx, strings.NewReader(prompt), "", opts)
	default:
		result, err = b.client.RunPromptCtx(ctx, prompt, opts)
	}
	if err != nil {
		err = claudeFailure("claude error", err)
		if refused := imageRefusal(images, err); refused != nil {
			return "", refused
		}
		return "", err
	}
	b.noteSession(ctx, result.SessionID, 0)
	// Same exit-0 failure shape as the streaming path: never speak the CLI's
	// error text, and let a rejected --resume fall through to the flatten retry.
	if result.IsError {
		if streamOpts.OnWorkerUsage != nil {
			streamOpts.OnWorkerUsage(WorkerUsage{ChargeMicroUSD: chargeMicroUSD(result.CostUSD)})
		}
		err := resultError("claude", result.Subtype, result.Result)
		if refused := imageRefusal(images, err); refused != nil {
			return "", refused
		}
		return "", err
	}
	if streamOpts.OnWorkerUsage != nil {
		streamOpts.OnWorkerUsage(WorkerUsage{ChargeMicroUSD: chargeMicroUSD(result.CostUSD)})
	}

	// Strip the label and think block, clean, then fall back, so the fallback
	// is spoken verbatim.
	return spokenOrFallback(cleanForVoice(stripReplyConventions(b.agentName(), result.Result))), nil
}

func chargeMicroUSD(cost float64) *int64 {
	if cost <= 0 || math.IsNaN(cost) || math.IsInf(cost, 0) || math.Ceil(cost*1e6) >= float64(math.MaxInt64) {
		return nil
	}
	v := int64(math.Ceil(cost * 1e6))
	return &v
}

// buildPrompt renders the next turn for the CLI. OmitTurnInstruction leaves off
// the per-turn instruction so a meta turn's own instruction is the last thing
// the model reads.
func (b *Brain) buildPrompt(opts StreamOptions) string {
	return cliSessionPrompt{
		cfg: b.cfg, provider: providerClaude, history: b.history, live: b.sessionID != "",
		hostContext: b.hostContext, seed: b.seed, names: b.speakerNames, group: &b.groupContext,
		turnInstruction: b.turnInstruction, budget: b.catchUpBudget(),
	}.render(opts)
}

func (b *Brain) trimHistory() {
	// High/low water trim: drop nothing until MaxHistory*2, then cut to
	// MaxHistory, so the retained prefix stays stable between trims instead
	// of sliding every turn.
	if len(b.history) > b.cfg.MaxHistory*2 {
		b.history = b.history[len(b.history)-b.cfg.MaxHistory:]
	}
}

// History returns the conversation history.
func (b *Brain) History() []Turn {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.history
}

// SessionInfo reports the live CLI session for /session display.
func (b *Brain) SessionInfo() SessionState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return SessionState{
		Kind:         SessionKindHarness,
		ID:           b.sessionID,
		PromptTokens: b.promptTokens,
		Turns:        len(b.history),
	}
}

// ClearHistory wipes conversation history. The CLI session id is dropped too so
// a fresh conversation starts a fresh CLI session instead of resuming the old
// one.
func (b *Brain) ClearHistory() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hostContext, b.seed = "", nil
	b.history = nil
	b.dropSession()
}

// LoadHistory restores conversation history from a saved samantha session. No
// live CLI session exists for persisted history, so the id is cleared: the
// first turn after load runs the flatten path, then captures a new session id
// and resumes from there.
func (b *Brain) LoadHistory(turns []Turn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadHistory(turns)
}

// loadHistory keeps no attachments: only a line this provider answered itself
// keeps its images for a later fresh session, so a loaded line never sends one.
func (b *Brain) loadHistory(turns []Turn) {
	b.hostContext, b.seed = "", nil
	b.history = normalizePromptHistory(turns)
	for i := range b.history {
		b.history[i].Attachments = nil
	}
	b.dropSession()
}

// ReseedContinuity ends the session after a compaction. When the host
// supplies the conversation, the next session starts from the summary that
// leads the seed and the lines after it.
func (b *Brain) ReseedContinuity(turns []Turn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadHistory(turns)
	if len(turns) > 0 {
		seed := turns[0]
		b.seed = &seed
	}
}

// normalizePromptHistory maps persisted roles onto the prompt-based providers'
// native scheme: "assistant" becomes "samantha" and tool results (which only
// ollama produces) are dropped.
func normalizePromptHistory(turns []Turn) []Turn {
	out := make([]Turn, 0, len(turns))
	for _, t := range turns {
		switch t.Role {
		case "tool":
			continue
		case "assistant":
			t.Role = "samantha"
		}
		out = append(out, t)
	}
	return out
}

// fallbackResponse is spoken verbatim when a provider returns nothing, and is
// substituted after cleaning rather than passed through it — see
// spokenOrFallback. Its "Hmm, " prefix would now survive cleaning anyway ("hmm"
// is a voiced filler), but the substitution stays after cleaning so the recovery
// line is never at the mercy of whatever the cleaning rules become.
const fallbackResponse = "Hmm, I lost my train of thought for a second. What were you saying?"

// IsFallbackReply reports the line a provider gives for an empty reply.
func IsFallbackReply(text string) bool { return text == fallbackResponse }

// Vocal fillers fall into two tiers.
//
// voicedFillers reach TTS untouched. Deleting them threw away the beat of
// thought that makes a spoken reply sound like a person considering the
// question — "Hmm, good question" jumped straight to "good question".
//
// strippedFillers are still removed. These are dead-air stalls (umm, uhh),
// not sounds. ahh / mmm / heh used to live here; they express recognition,
// thought, or amusement. Stripping them removed spoken content while the
// transcript still showed the words.
// They are ordinary speakable content now, not a filler tier: a turn that is
// only "Ahh." must still be spoken, not replaced by the recovery line.
//
// What the evidence actually shows (docs/audio/golden/N2/provenance.json):
// synthesizing all seven fillers in isolation produced 0.58-0.80s of audio at
// -22 to -24 dBFS for every one of them. Nothing is silent and nothing is being
// spelled out letter by letter, so **duration and loudness do not discriminate
// the tiers**. umm/uhh stay stripped as a product choice for dead air, not
// because they failed to render.
//
// To move a filler between tiers, play it through Kokoro, listen, and record the
// verdict in the golden provenance. Do not move one on the theory that it
// "should" sound fine — that theory is what this comment used to assert, and the
// measurement did not support it.
var (
	voicedFillers   = []string{`hmm+`, `haha`}
	strippedFillers = []string{`umm+`, `uhh+`}
)

var (
	markdownReplacer = strings.NewReplacer("**", "", "```", "", "##", "", "# ", "")
	// Whole words only, plus a trailing comma, so "Umm, hello" cleans to "hello"
	// while "The hummingbird" and "a summary" survive intact.
	fillerRE = regexp.MustCompile(`(?i)\b(?:` + strings.Join(strippedFillers, "|") + `)\b,?\s*`)
	// Used to decide whether a reply carries content, not to remove anything.
	voicedFillerRE = regexp.MustCompile(`(?i)\b(?:` + strings.Join(voicedFillers, "|") + `)\b,?\s*`)
)

func cleanForVoice(s string) string {
	// Chain-of-thought goes first: everything below reasons about spoken prose,
	// and a <think> block is not that. It is stripped here rather than only at
	// the synthesis boundary for the same reason emoji are (below) — every
	// provider records this function's output as the assistant turn, so leaving
	// the block in teaches the model its reasoning belongs in the reply and
	// re-bills those tokens on every turn that follows.
	s = textclean.StripThinkBlocks(s)
	s, _ = textclean.StripToolMarkup(s)
	s = chatmedia.ProtectImageExamples(s)
	s = fillerRE.ReplaceAllString(markdownReplacer.Replace(s), "")
	// Emoji go here rather than at the synthesis boundary alone, for two reasons.
	// The persona document bans them, so a reply containing one is already out of
	// contract and echoing it back into conversation history teaches the model to
	// keep doing it. And the pipeline decides whether a segment is worth speaking
	// by testing this function's output — if emoji survived here, an emoji-only
	// segment would pass that gate and only become empty inside the synthesiser.
	s = textclean.StripEmoji(s)
	return strings.TrimSpace(textclean.StripUnsupportedKokoroMarks(s))
}

// hasSpeakableContent reports whether cleaned text carries anything beyond voiced
// fillers and punctuation.
//
// Voiced fillers reach TTS on purpose, which means cleaning no longer empties a
// reply of nothing but "Hmm." — and a turn that ends on a bare hesitation with no
// content is exactly the degraded turn the recovery line exists for. Emptiness is
// therefore no longer the right question to ask; this is.
func hasSpeakableContent(s string) bool {
	stripped := voicedFillerRE.ReplaceAllString(s, "")
	return strings.TrimFunc(stripped, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	}) != ""
}

// spokenOrFallback substitutes the recovery line when a cleaned reply carries no
// content. The fallback is returned rather than cleaned, so it is always spoken
// verbatim.
func spokenOrFallback(cleaned string) string {
	if hasSpeakableContent(cleaned) {
		return cleaned
	}
	return fallbackResponse
}

// finalizeStreamedText cleans a streamed assistant reply and guarantees a
// speakable/displayable string. When the model finished tool calls (or the
// stream) with no usable text, the canned fallback is streamed so the TUI and
// TTS do not silently end the turn with an empty ResponseReady.
func finalizeStreamedText(ctx context.Context, out chan<- string, raw string) (string, error) {
	cleaned := cleanForVoice(raw)
	// Not "cleaned != """: a reply of nothing but "Hmm." now survives cleaning,
	// because hmm is a voiced filler. It is still a turn that said nothing, and
	// ending on a bare hesitation is precisely what the recovery line is for.
	if hasSpeakableContent(cleaned) {
		return cleaned, nil
	}
	// Nothing usable: always stream the fallback. Progressive consumers discard
	// filler-only chunks with HasSpeakableContent, so this is the single audible
	// and displayable reply for both empty tool turns and bare hesitations.
	streamedFallback := fallbackResponse
	if strings.TrimSpace(raw) != "" {
		// Preserve a token boundary for sentence segmenters that still hold the
		// final filler chunk in their buffer.
		streamedFallback = " " + streamedFallback
	}
	if err := sendChunk(ctx, out, streamedFallback); err != nil {
		return "", err
	}
	return fallbackResponse, nil
}

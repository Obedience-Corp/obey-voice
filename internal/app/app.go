package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/admission"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
)

const (
	maxVoiceFailures = 3
	// RetryBackoff is the pause between voice-turn retries after a transient
	// failure.
	RetryBackoff = 500 * time.Millisecond
)

// VoiceFailureAction is the policy decision after a failed voice turn.
type VoiceFailureAction int

const (
	VoiceRetry VoiceFailureAction = iota
	VoiceFallback
	VoiceShutdown
)

// ClassifyVoiceFailure decides whether a failed voice turn should retry,
// fall back to text input, or shut the loop down.
func ClassifyVoiceFailure(err, ctxErr error, consecutiveFailures int) VoiceFailureAction {
	return ClassifyVoiceTurnFailure(err, ctxErr, "", consecutiveFailures)
}

// ClassifyVoiceTurnFailure applies the voice fallback policy with the result
// of the capture step. RunTurn returns the recognized transcript when a later
// admission or response stage fails, so that error proves the microphone and
// STT path succeeded and must not consume an input-failure retry.
func ClassifyVoiceTurnFailure(err, ctxErr error, transcript string, consecutiveFailures int) VoiceFailureAction {
	if errors.Is(err, context.Canceled) || ctxErr != nil {
		return VoiceShutdown
	}
	if category, ok := admissionFailureCategory(err); ok && category == admission.FailureParentCancellation {
		return VoiceShutdown
	}
	if strings.TrimSpace(transcript) != "" {
		return VoiceRetry
	}
	if consecutiveFailures >= maxVoiceFailures {
		return VoiceFallback
	}
	return VoiceRetry
}

func admissionFailureCategory(err error) (admission.FailureCategory, bool) {
	var boundary *pipeline.AdmissionError
	if !errors.As(err, &boundary) {
		return "", false
	}
	return admission.FailureCategoryOf(err)
}

// IsResumeVoiceCommand matches the command that re-enables voice turns after
// a fallback to text.
func IsResumeVoiceCommand(cmd string) bool {
	return cmd == "/voice" || cmd == "/v"
}

// IsExitCommand matches a normalized transcript against the exit phrases.
func IsExitCommand(cmd string) bool {
	return exitPhrases[cmd]
}

// NormalizeCommand prepares a transcript for command matching: Whisper output
// carries casing and trailing punctuation ("Goodbye.") that exact matches miss.
func NormalizeCommand(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.TrimSpace(strings.TrimRight(s, ".,!?"))
}

// IsClearCommand matches exactly — substring matching wiped history on
// sentences that merely mentioned "reset".
func IsClearCommand(cmd string) bool {
	return cmd == "/clear" || cmd == "/c" || slices.Contains(clearPhrases, cmd)
}

var exitPhrases = map[string]bool{
	"exit": true, "quit": true, "bye": true, "goodbye": true, "stop": true,
	"/exit": true, "/q": true, "gotta go": true, "got to go": true,
	"i'm out": true, "i'm done": true, "wrap up": true, "talk later": true,
	"see you later": true, "see ya": true, "good night": true,
	"signing off": true, "peace out": true, "catch you later": true,
	"bye bye": true, "that's all": true, "we're done": true,
	// Name-addressed goodbyes, for both the current default persona and the
	// one that shipped before the rebrand — an install still talking to
	// Samantha still says goodbye to her by name.
	"bye obey": true, "obey exit": true, "obey quit": true, "obey bye": true,
	"bye samantha": true, "samantha exit": true, "samantha quit": true,
	"samantha bye": true,
}

var clearPhrases = []string{
	"forget everything", "start over", "clear the conversation",
	"fresh start", "new conversation", "reset",
}

// Run drives the conversation loop until the user exits or ctx is cancelled.
// Text input is read from in cancellably so a stdin read never blocks shutdown.
func Run(ctx context.Context, p *pipeline.Pipeline, in io.Reader, textMode, noVoice bool) error {
	return RunPausable(ctx, p, in, textMode, noVoice, nil)
}

// Pauser takes the voice loop out of the way for a while without ending it:
// another program has the user's attention and the microphone.
type Pauser interface {
	// Park is called between voice turns. It returns at once unless the loop
	// is being held aside, and then only when it is let go. False means ctx
	// ended first.
	Park(ctx context.Context) bool
	// Turn returns the context for one voice turn, which ends when the loop
	// is asked to stand aside. done reports whether that is what ended it.
	Turn(ctx context.Context) (turnCtx context.Context, done func() (interrupted bool))
}

// Rester keeps the voice loop from recognising speech until there is a reason
// to: an assistant left running that is asleep until it hears its name.
type Rester interface {
	// Rest is called before each voice turn, with that turn's context. It
	// returns when the loop should listen, with the context to listen under,
	// which ends if nobody turns out to be speaking to the assistant. While
	// it waits it calls idle about once a second. lapsed reports whether
	// that is how the listening ended. ok is false when ctx ended first.
	Rest(ctx context.Context, idle func()) (listen context.Context, lapsed func() bool, ok bool)
}

// Hooks are the optional parts of the voice loop.
type Hooks struct {
	Pause Pauser
	Rest  Rester
	// StayRunning makes spoken goodbyes ("stop", "goodbye", "good night")
	// ordinary speech. They end a conversation someone sat down to have; an
	// assistant left running as a service must not quit on one, least of
	// all "stop" said over a reply.
	StayRunning bool
}

// endsOn reports whether saying cmd, already normalized, ends the loop.
func (h Hooks) endsOn(cmd string) bool {
	return exitPhrases[cmd] && !h.StayRunning
}

// RunPausable is Run with a voice loop that pause can hold aside. A nil pause
// is Run.
func RunPausable(ctx context.Context, p *pipeline.Pipeline, in io.Reader, textMode, noVoice bool, pause Pauser) error {
	return RunWith(ctx, p, in, textMode, noVoice, Hooks{Pause: pause})
}

// RunWith is Run with hooks. The zero Hooks is Run.
func RunWith(ctx context.Context, p *pipeline.Pipeline, in io.Reader, textMode, noVoice bool, hooks Hooks) error {
	pause, rest := hooks.Pause, hooks.Rest
	var input *lineReader // started lazily so voice mode never touches stdin
	voiceAvailable := p.HasCaptureProvider()
	voiceFailures := 0

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		var text string

		if textMode {
			if input == nil {
				input = newLineReader(ctx, in)
			}
			fmt.Print("  You: ")
			line, ok := input.nextWithBackground(ctx, func() error {
				if err := runPendingBackground(ctx, p); err != nil && !errors.Is(err, context.Canceled) {
					p.Events.Emit(events.Error{Message: err.Error()})
				}
				return nil
			})
			if !ok {
				return nil
			}
			text = strings.TrimSpace(line)
			if text == "" {
				continue
			}
		} else {
			turnCtx, turnDone := ctx, func() bool { return false }
			if pause != nil {
				if !pause.Park(ctx) {
					return nil
				}
				turnCtx, turnDone = pause.Turn(ctx)
			}
			background := func() {
				if err := runPendingBackground(turnCtx, p); err != nil && !errors.Is(err, context.Canceled) {
					p.Events.Emit(events.Error{Message: err.Error()})
				}
			}
			listenCtx, lapsed := turnCtx, func() bool { return false }
			if rest == nil {
				background()
			} else {
				var ok bool
				if listenCtx, lapsed, ok = rest.Rest(turnCtx, background); !ok {
					if turnDone() {
						continue // asked to stand aside while resting
					}
					return nil
				}
			}
			turnText, err := runVoiceTurn(listenCtx, p)
			nobody := lapsed()
			if turnDone() || nobody {
				// Asked to stand aside mid-turn, or listened and nobody was
				// speaking to the assistant. Neither is a failure or a
				// shutdown, and whatever was half heard is dropped.
				continue
			}
			if err != nil {
				if strings.TrimSpace(turnText) != "" {
					// STT captured speech successfully; response-stage errors
					// must not inherit earlier input-failure strikes.
					voiceFailures = 0
				}
				switch ClassifyVoiceTurnFailure(err, ctx.Err(), turnText, voiceFailures+1) {
				case VoiceShutdown:
					return nil
				case VoiceFallback:
					p.Events.Emit(events.Error{Message: err.Error()})
					if notice, ok := BuildAdmissionRetryNotice(err, turnText); ok {
						p.Events.Emit(events.Info{Message: notice.Message})
					}
					p.Events.Emit(events.Info{Message: "Voice input keeps failing — switching to text. Type /voice to switch back."})
					textMode = true
					voiceFailures = 0
					continue
				case VoiceRetry:
					if strings.TrimSpace(turnText) == "" {
						voiceFailures++
					}
					p.Events.Emit(events.Error{Message: err.Error()})
					if notice, ok := BuildAdmissionRetryNotice(err, turnText); ok {
						p.Events.Emit(events.Info{Message: notice.Message})
					}
					select {
					case <-ctx.Done():
						return nil
					case <-time.After(RetryBackoff):
					}
					continue
				}
			}
			voiceFailures = 0
			if turnText == "" {
				continue // silence, keep listening
			}
			text = turnText
		}

		cmd := NormalizeCommand(text)

		// Exit check
		if hooks.endsOn(cmd) {
			return nil
		}

		// Resume voice after a fallback.
		if textMode && voiceAvailable && IsResumeVoiceCommand(cmd) {
			textMode = false
			voiceFailures = 0
			p.Events.Emit(events.Info{Message: "Switching back to voice mode."})
			continue
		}

		// Clear check
		if IsClearCommand(cmd) {
			if err := p.ClearConversation(); err != nil {
				p.Events.Emit(events.Error{Message: err.Error()})
				continue
			}
			if p.OnTurn != nil {
				p.OnTurn()
			}
			p.Events.Emit(events.ConversationCleared{})
			continue
		}

		// In text mode, we need to run the turn manually
		if textMode {
			if err := p.RunTurnTextMode(ctx, text); err != nil {
				p.Events.Emit(events.Error{Message: err.Error()})
				if notice, ok := BuildAdmissionRetryNotice(err, text); ok {
					p.Events.Emit(events.Info{Message: notice.Message})
				}
			}
		}
	}
}

func runPendingBackground(ctx context.Context, p *pipeline.Pipeline) error {
	if (p.WorkCoordinator() == nil && !p.DuePromptWaiting() && !p.LateReplyWaiting()) || !p.BackgroundPending() || p.HasCapturedInput() || !p.BackgroundCaptureReady() {
		return nil
	}
	return p.RunBackgroundTurn(ctx)
}

func runVoiceTurn(ctx context.Context, p *pipeline.Pipeline) (string, error) {
	if p.WorkCoordinator() == nil {
		return p.RunTurn(ctx)
	}
	done := make(chan struct{})
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		ready := p.BackgroundReady()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ready:
				_, _ = p.PauseForCompletion(ctx)
			case <-ticker.C:
				_, _ = p.PauseForCompletion(ctx)
			}
		}
	}()
	text, err := p.RunTurn(ctx)
	close(done)
	<-monitorDone
	return text, err
}

// lineReader reads lines in a background goroutine so the loop can wait on input
// and ctx cancellation at once; a blocking stdin read can't be interrupted in
// place.
type lineReader struct {
	lines chan string
}

func newLineReader(ctx context.Context, r io.Reader) *lineReader {
	lr := &lineReader{lines: make(chan string, 1)}
	go func() {
		defer close(lr.lines)
		scanner := bufio.NewScanner(r)
		for scanner.Scan() {
			select {
			case lr.lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	return lr
}

// next returns the next line, or ok=false if input is exhausted or ctx is
// cancelled.
func (lr *lineReader) next(ctx context.Context) (string, bool) {
	select {
	case <-ctx.Done():
		return "", false
	case line, ok := <-lr.lines:
		return line, ok
	}
}

func (lr *lineReader) nextWithBackground(ctx context.Context, background func() error) (string, bool) {
	// A queued line always wins over an unsolicited completion.
	select {
	case line, ok := <-lr.lines:
		return line, ok
	default:
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case line, ok := <-lr.lines:
			return line, ok
		case <-ctx.Done():
			return "", false
		case <-ticker.C:
			select {
			case line, ok := <-lr.lines:
				return line, ok
			default:
			}
			if background != nil {
				if err := background(); err != nil && !errors.Is(err, context.Canceled) {
					return "", false
				}
			}
		}
		select {
		case line, ok := <-lr.lines:
			return line, ok
		default:
		}
	}
}

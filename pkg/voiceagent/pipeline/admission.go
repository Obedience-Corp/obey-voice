package pipeline

import (
	"context"
	"errors"
	"fmt"
	"time"

	admissionpolicy "github.com/Obedience-Corp/obey-voice/pkg/voiceagent/admission"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// ResponseAdmission separates the finalized input from its routed request.
// LocalReply uses normal speech stages without invoking a model.
type ResponseAdmission struct {
	Discussion *discussion.Directive
	Skip       bool
	Request    string
	// Command is Request with a recognized address taken off, for the host's
	// own checks; the model is sent Request. Empty when nothing was taken off.
	Command    string
	LocalReply string
	Envelope   events.ResponseEnvelope
	// AgentMentionName is a frozen roster lookup for this response's speech:
	// the name to say for an @handle that addresses a persona. Nil, and any
	// handle it does not confirm, leaves the @mention spoken as written.
	AgentMentionName func(target string) (name string, ok bool)
}

// ErrInputBindingChanged requires a fresh capture after a response-boundary
// mode/policy replacement. Old finalized input must not inherit new controls.
var ErrInputBindingChanged = errors.New("audio input binding changed; repeat the recording")

func (p *Pipeline) validateCapturedBinding(metrics *turnMetrics) error {
	if metrics != nil && metrics.captureBound && metrics.capturePolicy != p.Native {
		return ErrInputBindingChanged
	}
	return nil
}

type responseVoices struct {
	primary, fallback tts.Provider
	revision          uint64
}
type responseVoicesKey struct{}
type responseMentionsKey struct{}

func (p *Pipeline) admitInput(ctx context.Context, input string, background bool, metrics *turnMetrics) (context.Context, ResponseAdmission, error) {
	endTrace := p.startTrace(ctx, "admission")
	traceStatus := "failed"
	defer func() {
		if ctx.Err() != nil {
			traceStatus = "cancelled"
		}
		endTrace(traceStatus)
	}()
	if err := p.validateCapturedBinding(metrics); err != nil {
		return ctx, ResponseAdmission{}, err
	}
	if err := p.awaitStopped(ctx); err != nil {
		return ctx, ResponseAdmission{}, err
	}
	// A provider whose request was moved to a background job is not written
	// to before admission has had the chance to replace it.
	busy := p.liveBrainBusy()
	if !busy {
		if err := p.commitWorkerReplies(); err != nil {
			return ctx, ResponseAdmission{}, err
		}
	}
	admitted := ResponseAdmission{Request: input}
	if p.AdmitInput != nil {
		var err error
		name := ""
		if !background {
			name = metrics.acousticName
		}
		// Keep evidence scoped to this call, out of the returned context used
		// for brain responses, agent handoffs, and continuations.
		admitCtx := admissionpolicy.WithSpeaker(admissionpolicy.WithAcousticName(ctx, name), metrics.speaker)
		admitted, err = p.AdmitInput(admitCtx, input, background)
		if err != nil {
			// The moved request keeps running; the next admission tries again
			// to replace the provider it runs on.
			return ctx, admitted, err
		}
		if busy {
			p.reclaimMovedBrain()
		}
	} else if busy {
		p.reclaimMovedBrain()
	}
	if busy {
		if err := p.commitWorkerReplies(); err != nil {
			return ctx, admitted, err
		}
	}
	if err := p.validateCapturedBinding(metrics); err != nil {
		return ctx, admitted, err
	}
	traceStatus = "completed"
	return p.bindAdmission(ctx, input, admitted, metrics), admitted, nil
}

func (p *Pipeline) bindAdmission(ctx context.Context, input string, admitted ResponseAdmission, metrics *turnMetrics) context.Context {
	if completion := completionFromContext(ctx); completion != nil {
		completion.discussion = admitted.Discussion
	}
	metrics.response = admitted.Envelope
	metrics.originalInput = input
	metrics.trace = responseTrace(metrics.trace, admitted.Envelope)
	ctx = events.WithTrace(ctx, metrics.trace)
	if t := p.transcriptFor(p.Brain); t != nil {
		metrics.historyAtAdmission = len(t.Turns())
	} else if p.Brain != nil {
		metrics.historyAtAdmission = len(p.Brain.History())
	}
	p.ttsMu.RLock()
	voices := responseVoices{primary: p.TTS, fallback: p.TTSFallback, revision: p.inputBindingRevision.Load()}
	p.ttsMu.RUnlock()
	ctx = context.WithValue(events.WithResponse(ctx, admitted.Envelope), responseVoicesKey{}, voices)
	ctx = context.WithValue(ctx, responseMentionsKey{}, admitted.AgentMentionName)
	ctx = p.withTurnWork(ctx)
	p.bindBrainInfo()
	return ctx
}

func responseMentionName(ctx context.Context) func(string) (string, bool) {
	lookup, _ := ctx.Value(responseMentionsKey{}).(func(string) (string, bool))
	return lookup
}

func (p *Pipeline) responseTTS(ctx context.Context) (tts.Provider, tts.Provider) {
	if voices, ok := ctx.Value(responseVoicesKey{}).(responseVoices); ok {
		return voices.primary, voices.fallback
	}
	return p.ttsProviders()
}

func (m *turnMetrics) responseIdentity() *brain.TurnIdentity {
	if m == nil || m.response.ResponseID == "" {
		return nil
	}
	e := m.response
	return &brain.TurnIdentity{PersonaID: e.PersonaID, PersonaDisplayName: e.DisplayName, PromptHash: e.PromptHash, ResponseID: e.ResponseID}
}

func (p *Pipeline) emitResponse(metrics *turnMetrics, event events.Event) {
	if _, ready := event.(events.ResponseReady); ready && metrics != nil {
		ctx := context.Background()
		if metrics.inputPolicy != nil && metrics.inputPolicy.Lifetime != nil {
			ctx = metrics.inputPolicy.Lifetime
		}
		if err := p.persistCanonicalNativeInput(ctx, metrics); err != nil {
			metrics.degraded = true
			p.emit(events.Error{Stage: "session_audio", Message: err.Error()})
		}
	}
	event = p.replyMediaEvent(metrics, event)
	if metrics != nil {
		event = events.Attribute(event, metrics.response)
		event = events.AttributeTrace(event, p.stampTrace(metrics.trace))
	}
	p.emit(event)
}

func (p *Pipeline) emitResponseContext(ctx context.Context, event events.Event) {
	event = events.Attribute(event, events.ResponseFromContext(ctx))
	trace := events.TraceFromContext(ctx)
	if trace.RuntimeID != "" {
		event = events.AttributeTrace(event, p.stampTrace(trace))
	}
	p.emit(event)
}

func appendResponse(provider brain.Provider, response string, identity *brain.TurnIdentity) error {
	if identity != nil {
		if appender, ok := provider.(brain.IdentityHistoryAppender); ok {
			return appender.AppendAssistantResponseWithIdentity(response, *identity)
		}
		return fmt.Errorf("provider cannot append attributed canonical reply")
	}
	if appender, ok := provider.(brain.HistoryAppender); ok {
		return appender.AppendAssistantResponse(response)
	}
	return fmt.Errorf("provider cannot append canonical reply")
}

func appendContinuityHistory(provider brain.ContinuityTransferProvider, additions []brain.Turn) error {
	snapshot := provider.ContinuitySnapshot()
	canonical := append([]brain.Turn(nil), snapshot.Canonical...)
	working := append([]brain.Turn(nil), snapshot.Working...)
	if snapshot.Working == nil {
		working = append([]brain.Turn(nil), canonical...)
	}
	snapshot.Canonical = append(canonical, additions...)
	snapshot.Working = append(working, additions...)
	return provider.ImportContinuity(snapshot)
}

func (p *Pipeline) completeLocalReply(ctx context.Context, input, reply string, metrics *turnMetrics, turn *turnConductor) error {
	now := time.Now().UTC()
	response := brain.Turn{Role: "assistant", Content: reply, At: now}
	if identity := metrics.responseIdentity(); identity != nil {
		response.PersonaID, response.PersonaDisplayName, response.PromptHash, response.ResponseID = identity.PersonaID, identity.PersonaDisplayName, identity.PromptHash, identity.ResponseID
	}
	user := brain.Turn{Role: "user", Content: input, Speaker: metrics.speaker, At: now, Utterance: metrics.input.Clone(), AudioRetained: metrics.audioRetained}
	additions := []brain.Turn{user, response}
	if continuity, ok := p.Brain.(brain.ContinuityTransferProvider); ok {
		if err := appendContinuityHistory(continuity, additions); err != nil {
			return err
		}
	} else if t := p.transcriptFor(p.Brain); t != nil {
		if err := p.appendTranscript(t, additions...); err != nil {
			return err
		}
	} else {
		projection, ok := p.Brain.(brain.HistoryProjectionProvider)
		if !ok {
			return fmt.Errorf("local acknowledgement requires canonical history projection")
		}
		turns := append(p.Brain.History(), additions...)
		if err := projection.ImportHistory(turns); err != nil {
			return err
		}
	}
	if err := p.speakStandalone(ctx, turn, metrics, reply); err != nil {
		metrics.degraded = true
		p.emit(events.Error{Stage: "tts", Message: err.Error()})
	}
	p.emitResponse(metrics, events.ResponseReady{Response: reply, Degraded: metrics.degraded, Interrupted: ctx.Err() != nil})
	if ctx.Err() != nil {
		turn.finish(TurnInterrupted)
	} else {
		turn.finish(TurnCompleted)
	}
	if p.OnTurn != nil {
		p.OnTurn()
	}
	return ctx.Err()
}

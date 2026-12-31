package pipeline

import (
	"context"
	"errors"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/work"
)

// lateReply is a finished answer whose voice was still loading.
type lateReply struct {
	text     string
	envelope events.ResponseEnvelope
	voices   responseVoices
	scope    work.WorkScope
	release  func()
}

// voiceLate reports whether speech is missing only because its voice is loading.
func (p *Pipeline) voiceLate(ctx context.Context) bool {
	primary, _ := p.responseTTS(ctx)
	_, _, loading := tts.StillLoading(primary)
	return loading && p.Player != nil && !p.OutputMuted()
}

// speakWhenLoaded keeps text for the idle point after its voice has loaded.
// Several personas can answer one input, so answers are kept in order.
func (p *Pipeline) speakWhenLoaded(ctx context.Context, metrics *turnMetrics, text string) {
	if text == "" {
		return
	}
	primary, fallback := p.responseTTS(ctx)
	reply := lateReply{
		text: text, envelope: metrics.response, scope: p.ConversationScope(),
		voices:  responseVoices{primary: primary, fallback: fallback},
		release: p.RetainTTS(primary, fallback),
	}
	p.lateMu.Lock()
	defer p.lateMu.Unlock()
	p.lateReplies = append(p.lateReplies, reply)
}

// takeLateReplies hands over the kept answers, which leaves none waiting.
func (p *Pipeline) takeLateReplies() []lateReply {
	p.lateMu.Lock()
	defer p.lateMu.Unlock()
	late := p.lateReplies
	p.lateReplies = nil
	return late
}

// dropLateReplies forgets answers the conversation has moved on from.
func (p *Pipeline) dropLateReplies() {
	for _, r := range p.takeLateReplies() {
		r.release()
	}
}

// LateReplyWaiting reports an answer whose voice has now loaded, to be spoken
// at the next idle point.
func (p *Pipeline) LateReplyWaiting() bool {
	if p.OutputMuted() {
		return false
	}
	p.lateMu.Lock()
	defer p.lateMu.Unlock()
	return len(p.lateReplies) > 0 && p.lateReplies[0].voices.primary.Available()
}

// watchLateReply ticks for a turn that listens while an answer waits for its
// voice, and never otherwise.
func (p *Pipeline) watchLateReply() (<-chan time.Time, func()) {
	p.lateMu.Lock()
	defer p.lateMu.Unlock()
	if len(p.lateReplies) == 0 {
		return nil, func() {}
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	return ticker.C, ticker.Stop
}

// speakLateReplies speaks the kept answers. They are already in the chat, so
// only the speech is new.
func (p *Pipeline) speakLateReplies(ctx context.Context) error {
	late := p.takeLateReplies()
	defer func() {
		for _, r := range late {
			r.release()
		}
	}()
	for _, r := range late {
		if r.scope != p.ConversationScope() || p.ConversationRetired() {
			continue
		}
		if err := p.speakLateReply(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

func (p *Pipeline) speakLateReply(ctx context.Context, r lateReply) error {
	p.incActiveTurn()
	defer p.decActiveTurn()
	metrics := newTurnMetrics()
	metrics.response = r.envelope
	defer p.trackMetrics(metrics)()
	turn := p.newTurnConductor(metrics, ctx)
	ctx = context.WithValue(events.WithResponse(ctx, r.envelope), responseVoicesKey{}, r.voices)
	ctx, cancel := metrics.speechContext(events.WithTrace(ctx, metrics.trace))
	defer cancel()
	turn.to(TurnThinking)
	metrics.ttsEngine = ttsIdentityFor(r.voices.primary)
	metrics.sinkAtArm = p.sinkKind()
	metrics.audibleSink = metrics.sinkAtArm
	err := p.speakStandalone(ctx, turn, metrics, r.text)
	if metrics.speechStopped() || metrics.interrupted || ctx.Err() != nil {
		turn.finish(TurnInterrupted)
		return context.Canceled
	}
	metrics.degraded = err != nil && !errors.Is(err, context.Canceled)
	turn.finish(TurnCompleted)
	return nil
}

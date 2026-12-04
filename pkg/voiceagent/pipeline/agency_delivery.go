package pipeline

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// pendingDelivery is one completed job waiting to be spoken when the pipeline
// is idle. A slice, not a single string: queued jobs finish sequentially, but
// playback or a foreground turn can delay delivery, and a later completion
// must not overwrite an earlier one.
type pendingDelivery struct {
	JobID        string
	Text         string
	origin       *workerOrigin
	releaseVoice func()
	// result marks a job's answer, as opposed to a milestone line: starting
	// or giving up on its speech delivers the held reply.
	result *events.JobResultDelivered
	// announcement marks a fired timer's line. Like a held answer, it makes
	// the host's next idle point a background turn that speaks it, so it
	// does not wait for the next conversation turn to end.
	announcement bool
	// chime plays the timer chime before the announcement.
	chime bool
}

// queueResult queues a finished job's answer for history and idle speech and
// returns its JobFinished. History takes an answer when the chat shows it: at
// once for image results, otherwise when playback starts or is given up.
func (a *Agency) queueResult(id, task, result string, refs []chatmedia.Ref, elapsed time.Duration) events.JobFinished {
	a.mu.Lock()
	origin, ok := a.workerOrigins[id]
	a.mu.Unlock()
	primary, _ := a.pipeline.ttsProviders()
	if ok {
		primary = origin.Voices.primary
	}
	finishedEnvelope, deliveredEnvelope := origin.Envelope, origin.Envelope
	finished := events.JobFinished{ID: id, Task: task, Summary: result, Attachments: refs, Elapsed: elapsed, Envelope: &finishedEnvelope, Scope: origin.Scope, CutShort: origin.incomplete != nil, CutShortReason: brain.ForcedAnswerReason(origin.incomplete), NoImage: origin.noImage}
	if origin.continued && strings.TrimSpace(result) == "" && len(refs) == 0 {
		// The part of the reply given before it moved was all of it.
		return finished
	}
	if origin.unspoken {
		a.queueWorkerReply(id, result, refs, false, true)
		return finished
	}
	finished.SpeechPending = a.pipeline.canSpeak(primary)
	a.queueWorkerReply(id, result, refs, finished.SpeechPending, finished.ShownAtFinish())
	var delivered *events.JobResultDelivered
	if finished.SpeechPending {
		delivered = &events.JobResultDelivered{ID: id, Task: task, Summary: result, Attachments: refs, Envelope: &deliveredEnvelope, Scope: origin.Scope}
	}
	a.enqueueSpeech(id, a.cleanSummary(result), delivered)
	return finished
}

// deliverResult releases a held answer once: the chat shows it and history
// may take it, unless it already did when shown. Later calls for the same job
// do nothing.
func (a *Agency) deliverResult(d pendingDelivery, spoken bool) {
	if d.result == nil {
		return
	}
	a.mu.Lock()
	reply, held := a.heldReplies[d.JobID]
	if held {
		delete(a.heldReplies, d.JobID)
		if !reply.saved && strings.TrimSpace(reply.Text) != "" {
			a.workerReplies = append(a.workerReplies, reply)
		}
	}
	a.mu.Unlock()
	if !held {
		return
	}
	event := *d.result
	event.Spoken = spoken
	a.emitJobTrace(d.JobID, event)
}

// heldResultWaiting reports a held answer or a timer's line that an idle
// flush would speak now.
func (a *Agency) heldResultWaiting() bool {
	if a == nil || a.workEnabled() {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.canSpeakIdleSummary() && slices.ContainsFunc(a.pending, func(d pendingDelivery) bool { return d.result != nil || d.announcement })
}

func (a *Agency) enqueueSummary(id, text string) { a.enqueueSpeech(id, text, nil) }

// enqueueAnnouncement queues a timer's line for the next idle point, after
// the timer chime when chime is set.
func (a *Agency) enqueueAnnouncement(id, text string, chime bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pending = append(a.pending, pendingDelivery{JobID: id, Text: strings.TrimSpace(text), announcement: true, chime: chime})
}

func (a *Agency) enqueueSpeech(id, text string, result *events.JobResultDelivered) {
	text = strings.TrimSpace(text)
	if text == "" {
		text = "That finished with nothing to report."
	}
	a.mu.Lock()
	next := pendingDelivery{JobID: id, Text: text, result: result}
	if origin, ok := a.workerOrigins[id]; ok {
		next.origin = &origin
		next.releaseVoice = a.pipeline.RetainTTS(origin.Voices.primary, origin.Voices.fallback)
	}
	a.pending = append(a.pending, next)
	a.mu.Unlock()
}

func (a *Agency) cleanSummary(raw string) string {
	cleaned := strings.TrimSpace(brain.CleanForVoice(raw))
	if speakableSegment(cleaned) {
		return cleaned
	}
	if strings.TrimSpace(raw) == "" {
		return "That finished with nothing to report."
	}
	return cleaned
}

func (a *Agency) tryFlushPending() {
	if a.workEnabled() {
		return
	}
	for {
		a.mu.Lock()
		if len(a.pending) == 0 {
			a.mu.Unlock()
			return
		}
		if !a.canSpeakIdleSummary() {
			a.mu.Unlock()
			return
		}
		next := a.pending[0]
		a.pending = a.pending[1:]
		chime := next.chime && a.takeChimeLocked(time.Now())
		a.mu.Unlock()
		ctx := context.Background()
		if chime {
			a.pipeline.playTimerChime(ctx)
		}
		var metrics *turnMetrics
		if origin := next.origin; origin != nil {
			if origin.Scope.Valid() && (origin.Scope != a.pipeline.ConversationScope() || a.pipeline.ConversationRetired()) {
				next.releaseVoice()
				a.deliverResult(next, false)
				continue
			}
			ctx = context.WithValue(events.WithResponse(ctx, origin.Envelope), responseVoicesKey{}, origin.Voices)
			metrics = newTurnMetrics()
			metrics.response = origin.Envelope
			metrics.ttsEngine = ttsIdentityFor(origin.Voices.primary)
		}
		if next.result != nil {
			if metrics == nil {
				metrics = newTurnMetrics()
			}
			metrics.onAudible = func() { a.deliverResult(next, true) }
		}
		a.speakingSummary.Add(1)
		err := a.pipeline.speakStandalone(ctx, nil, metrics, next.Text)
		a.speakingSummary.Add(-1)
		if next.releaseVoice != nil {
			next.releaseVoice()
		}
		a.deliverResult(next, false)
		if err != nil {
			a.pipeline.emit(events.Info{Message: fmt.Sprintf("job %s summary speech failed: %v", next.JobID, err)})
		}
	}
}

// SummarySpeaking reports a finished job's result being spoken with no turn
// in flight: the agency speaks it itself when the conversation is idle. A
// voice turn stops whatever is playing as it begins, so a host that starts
// turns by itself (one that sleeps until named) waits for this to end.
func (p *Pipeline) SummarySpeaking() bool {
	return p != nil && p.Agency != nil && p.Agency.speakingSummary.Load() > 0
}

func (a *Agency) canSpeakIdleSummary() bool {
	if a.pipeline.NarrationActive != nil && a.pipeline.NarrationActive() {
		return false
	}
	if a.pipeline.Player != nil && a.pipeline.Player.IsPlaying() {
		return false
	}
	if a.pipeline.activeTurns.Load() > 0 {
		return false
	}
	return true
}

// activeTurns counts in-flight RunTurn / RunTurnTextMode calls for idle summary gating.
func (p *Pipeline) incActiveTurn() {
	if p == nil {
		return
	}
	p.activeTurns.Add(1)
	p.StartTimers()
}

func (p *Pipeline) decActiveTurn() {
	if p == nil {
		return
	}
	p.activeTurns.Add(-1)
	if p.Agency != nil {
		p.Agency.AfterTurn()
	}
}

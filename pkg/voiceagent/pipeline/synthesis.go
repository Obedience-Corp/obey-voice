package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// softCancelTTS asks the primary provider to abandon in-flight synthesis without
// process kill when it implements tts.SoftCanceler (native qwen3-tts-worker).
func (p *Pipeline) softCancelTTS(reason string) {
	primary, _ := p.ttsProviders()
	if sc, ok := primary.(tts.SoftCanceler); ok {
		_ = sc.SoftCancel(reason)
	}
}

// discardPCMStream drains a synthesized stream that will not be played so the
// producer goroutine is not left blocked on a full frames channel. Drain runs
// asynchronously: the caller must not wait on synth completion after mute.
func discardPCMStream(stream *audio.PCMStream) {
	if stream == nil {
		return
	}
	go func() {
		for range stream.Frames() {
		}
	}()
}

// synthesizeSegment is the synth scheduler stage, run on a synth worker: it
// announces the segment, synthesizes it, starts playback, and hands the
// playback to the watcher goroutine, returning true when a playback was
// enqueued so the loop can track it as pending. TTS/playback failures surface as
// Error events; failures after the turn context is canceled (cancel or barge-in)
// are swallowed so teardown stays quiet. It never blocks on a full queue —
// backpressure is the loop's job via the pending count.
//
// stickFallback, when non-nil, is turn-scoped sticky Kokoro fallback: after the
// first successful primary→fallback switch, later sentences skip the primary so
// one reply cannot alternate persona voice and Kokoro.
//
// This single-segment form takes no gate: one segment is already in order.
func (p *Pipeline) synthesizeSegment(ctx context.Context, loopDone <-chan struct{}, sentence string, index int, audioStarted *atomic.Bool, out chan<- playbackEvent, stickFallback *fallbackLatch, realAudioQueued ...*atomic.Bool) bool {
	now := time.Now()
	work := synthWork{sentence: sentence, index: index, textReady: now, queuedAt: now}
	return p.synthesizeSegmentObserved(ctx, loopDone, work, nil, audioStarted, out, stickFallback, realAudioQueued...).enqueued
}

type segmentSynthesisOutcome struct {
	enqueued bool
	failure  *playbackEvent
	// silent marks a segment that had nothing to speak.
	silent bool
}

// synthWork is one admitted segment. index is its position in admission order
// and is fixed the moment the loop queues it, so it cannot depend on which
// worker picks the job up or on completion order.
type synthWork struct {
	sentence  string
	index     int
	textReady time.Time
	queuedAt  time.Time
	// joinBeats marks a group the turn loop assembled from a held short beat
	// plus the sentence it belongs to. Only that group may have its sentence
	// punctuation rewritten for an engine that re-splits it (see
	// prepareSpeechForTTS); every other utterance is spoken as written.
	joinBeats bool
}

type synthesisObservation struct {
	attemptID     string
	engine        ttsEngineIdentity
	warmState     string
	wholeSentence bool
	exclusions    []string
	stream        *audio.PCMStream
	textReady     time.Time
	queuedAt      time.Time
	synthStarted  time.Time
}

func (p *Pipeline) synthesizeSegmentObserved(ctx context.Context, loopDone <-chan struct{}, work synthWork, gate *orderGate, audioStarted *atomic.Bool, out chan<- playbackEvent, stickFallback *fallbackLatch, realAudioQueued ...*atomic.Bool) segmentSynthesisOutcome {
	ctx = audio.BindPlaybackContext(ctx, p.Player)
	sentence, index := work.sentence, work.index
	ctx = withSegmentTrace(ctx, index)
	trace := events.TraceFromContext(ctx)
	queueID := traceID(trace, "queue") + ":" + fmt.Sprint(index)
	queueStatus := "completed"
	if ctx.Err() != nil || p.OutputMuted() {
		queueStatus = "cancelled"
	}
	p.traceSpan(trace, queueID, "segment_queue", "end", queueStatus, work.queuedAt, time.Now(), &index, nil)
	// Release this index before any return — error, skip, mute, cancel — or
	// the segments behind it never reach the player.
	defer gate.done(index)
	if ctx.Err() != nil || p.OutputMuted() {
		return segmentSynthesisOutcome{} // canceled while queued: drain without synthesizing
	}
	if work.queuedAt.IsZero() {
		work.queuedAt = time.Now()
	}
	seg := events.SpeechSegmentReady{Text: sentence}
	if index == 0 {
		p.activeMu.Lock()
		m := p.activeMetrics
		p.activeMu.Unlock()
		if m != nil && !m.firstAdmit.IsZero() && !m.firstAdmit.Equal(m.firstSpeakable) {
			seg.Elapsed = m.elapsedFromEOU(m.firstAdmit)
		}
	}
	p.emitResponseContext(ctx, seg)
	p.emitResponseContext(ctx, events.GeneratingVoice{Sentence: sentence})

	synthStarted := time.Now()
	stream, usedFallback, observation, err := p.synthUtteranceObserved(ctx, sentence, stickFallback, work.joinBeats)
	if errors.Is(err, errNothingToSpeak) {
		return segmentSynthesisOutcome{silent: true}
	}
	if err != nil {
		if ctx.Err() == nil {
			p.emit(events.Error{Stage: "tts", Message: fmt.Sprintf("TTS: %v", err)})
		}
		if observation.synthStarted.IsZero() {
			return segmentSynthesisOutcome{}
		}
		observation.textReady = work.textReady
		observation.queuedAt = work.queuedAt
		failure := synthesisFailureEvent(sentence, index, observation, err)
		failure.fallback = usedFallback
		return segmentSynthesisOutcome{failure: failure}
	}
	handedOff := false
	defer func() {
		if !handedOff && observation.attemptID != "" {
			status := "cancelled"
			end := time.Time{}
			if stream != nil && !stream.ClosedAt().IsZero() {
				end = stream.ClosedAt()
				status = "completed"
				if stream.Err() != nil {
					status = "failed"
				}
			}
			p.traceSpan(trace, observation.attemptID, "synthesis", "end", status, observation.synthStarted, end, &index, &observation.attemptID)
		}
	}()
	if observation.synthStarted.IsZero() {
		observation.synthStarted = synthStarted
	}
	synthStarted = observation.synthStarted
	observation.textReady = work.textReady
	observation.queuedAt = work.queuedAt
	if observation.stream == nil {
		observation.stream = stream
	}
	if p.OutputMuted() {
		// Synthesize already started a producer goroutine. Drain so it is not
		// left blocked on the buffered frames channel until turn cancel.
		discardPCMStream(stream)
		return segmentSynthesisOutcome{}
	}

	// await sits above the CAS so the backchannel stop and the first-real-audio
	// stamp below follow playback order, not finish order.
	if err := gate.await(ctx, index); err != nil {
		// Barged in or canceled while parked: nothing above the playing index
		// is handed off, and the stream's producer must not be left blocked.
		discardPCMStream(stream)
		return segmentSynthesisOutcome{}
	}

	firstRealAudio := true
	if len(realAudioQueued) > 0 && realAudioQueued[0] != nil {
		firstRealAudio = realAudioQueued[0].CompareAndSwap(false, true)
	}
	if firstRealAudio {
		p.stopBackchannel()
	}
	if !usedFallback {
		p.limitReplyGap(ctx, stream, gate.lastEnded())
	}
	playback, err := p.Player.PlayStream(ctx, stream)
	if err != nil {
		p.traceSpan(trace, observation.attemptID, "synthesis", "end", "failed", observation.synthStarted, time.Now(), &index, &observation.attemptID)
		if !usedFallback {
			var fallbackObservation synthesisObservation
			playback, usedFallback, fallbackObservation, err = p.playFallbackObserved(ctx, sentence, err, stickFallback, work.joinBeats)
			if usedFallback {
				observation = fallbackObservation
			}
		}
		if err == nil {
			// The fallback playback is ready; continue to enqueue its watcher.
		} else {
			// PlayStream owns stream once invoked (real Player pumps even when
			// waitReady fails); do not discard here or two consumers race.
			if ctx.Err() == nil {
				p.emit(events.Error{Stage: "playback", Message: fmt.Sprintf("playback: %v", err)})
			}
			observation.textReady = work.textReady
			observation.queuedAt = work.queuedAt
			failure := synthesisFailureEvent(sentence, index, observation, err)
			failure.fallback = usedFallback
			return segmentSynthesisOutcome{failure: failure}
		}
	}
	// Player failure may replace the primary stream with a fallback stream.
	// Keep queue/text-ready boundaries from work, but use the final provider's
	// start and stream lifecycle for synthesis telemetry.
	if observation.stream != nil && observation.stream != stream {
		stream = observation.stream
		synthStarted = observation.synthStarted
	}
	observation.textReady = work.textReady
	observation.queuedAt = work.queuedAt
	if observation.stream == nil {
		observation.stream = stream
	}
	// For a whole-utterance engine PlayStream returns once the audio is
	// buffered, so this is where synthesis ended. A streamed segment becomes
	// audible long before that; watchPlayback replaces this with the player's
	// own stamp of when the last frame arrived.
	engineElapsed := time.Since(synthStarted)

	// PlayStream buffers a complete sentence before enqueueing it. Muting can
	// race that wait, so the initial Stop may see nothing; close the race by
	// checking once more after enqueue and stopping the late segment.
	if p.OutputMuted() {
		p.Player.Stop()
		return segmentSynthesisOutcome{}
	}

	handedOff = true
	frozenTrace := events.TraceFromContext(ctx)
	ended := make(chan struct{})
	gate.playing(ended)
	observed := playbackObservation{
		traceEvent: func(event playbackEvent) { p.tracePlayback(&turnMetrics{trace: frozenTrace}, event) },
		attemptID:  observation.attemptID, engine: observation.engine, textReady: work.textReady, queuedAt: work.queuedAt,
		synthStarted: synthStarted, stream: stream,
		warmState: observation.warmState, wholeSentence: observation.wholeSentence,
		exclusions: observation.exclusions,
	}
	go func() {
		defer close(ended)
		watchPlayback(loopDone, sentence, index, usedFallback, observed, engineElapsed, playback, audioStarted, out)
	}()
	return segmentSynthesisOutcome{enqueued: true}
}

// errReplyGap is written for the person waiting: it is shown to them.
type errReplyGap struct{ limit time.Duration }

func (e errReplyGap) Error() string {
	return fmt.Sprintf("the voice engine made no sound for %.0f seconds; another program may be using the GPU or most of the memory", e.limit.Seconds())
}

func (errReplyGap) Unwrap() error { return audio.ErrStreamStalled }

// limitReplyGap gives stream's sentence up when the reply has been quiet for too
// long since the one before it, so the fallback voice can finish the reply.
func (p *Pipeline) limitReplyGap(ctx context.Context, stream *audio.PCMStream, previous <-chan struct{}) {
	primary, fallback := p.responseTTS(ctx)
	limit := tts.ReplyGapLimitOf(primary)
	if limit <= 0 || previous == nil || !p.canUseFallback(ctx, primary, fallback) {
		return
	}
	go func() {
		select {
		case <-previous:
		case <-ctx.Done():
			return
		}
		select {
		case <-time.After(limit):
			stream.Abandon(errReplyGap{limit})
		case <-ctx.Done():
		}
	}()
}

func synthesisFailureEvent(sentence string, index int, observation synthesisObservation, err error) *playbackEvent {
	event := &playbackEvent{
		attemptID: observation.attemptID, kind: playbackNotEnqueued, sentence: sentence, index: index,
		engine: observation.engine, textReady: observation.textReady,
		queuedAt: observation.queuedAt, synthStarted: observation.synthStarted,
		warmState: synthesisWarmState(observation.stream, observation.warmState), wholeSentence: observation.wholeSentence,
		synthFirstPCM: firstPCMAt(observation.stream), synthEnded: synthesisEnd(observation.stream, audio.PlaybackResult{}),
		exclusions: append([]string(nil), observation.exclusions...),
	}
	if !event.synthStarted.IsZero() && event.synthEnded.After(event.synthStarted) {
		event.engineElapsed = event.synthEnded.Sub(event.synthStarted)
	}
	if err != nil {
		event.error = err.Error()
		event.result = audio.PlaybackResult{Err: err, Interrupted: errors.Is(err, context.Canceled)}
	}
	return event
}

// synthesizeWithFallback retries a synchronous provider failure once with the
// configured fallback. A Qwen worker failure is surfaced by PlayStream instead
// and is handled by playFallback below because Player owns that stream.
//
// stickFallback, when non-nil, latches true after the first successful switch so
// later sentences in the same turn stay on Kokoro (one voice switch max per
// reply, not uncle-fu / af_heart / uncle-fu thrashing).
func (p *Pipeline) synthesizeWithFallback(ctx context.Context, text string, stickFallback *fallbackLatch) (*audio.PCMStream, bool, error) {
	stream, fallback, _, err := p.synthesizeWithFallbackObserved(ctx, text, stickFallback, false)
	return stream, fallback, err
}

func (p *Pipeline) synthesizeWithFallbackObserved(ctx context.Context, text string, stickFallback *fallbackLatch, joinBeats bool) (*audio.PCMStream, bool, synthesisObservation, error) {
	primary, fallback := p.responseTTS(ctx)
	if primary == nil {
		return nil, false, synthesisObservation{warmState: events.WarmStateUnknown}, errors.New("TTS provider is not configured")
	}
	if stickFallback.latched() && p.canUseFallback(ctx, primary, fallback) {
		stream, observation, err := p.synthesizePrepared(ctx, fallback, text, joinBeats)
		return stream, true, observation, err
	}
	stream, primaryObservation, err := p.synthesizePrepared(ctx, primary, text, joinBeats)
	if err == nil {
		boundPrimarySilence(primary, stream, len(prepareSpeechForTTS(text, primary, p.vocals, joinBeats)))
		return stream, false, primaryObservation, nil
	}
	if errors.Is(err, errNothingToSpeak) || !p.canUseFallback(ctx, primary, fallback) || !shouldFallback(err) {
		if !errors.Is(err, errNothingToSpeak) {
			primaryObservation.exclusions = []string{fmt.Sprintf("primary synthesis failed: %v", err)}
		}
		return nil, false, primaryObservation, err
	}
	p.emit(events.Error{Stage: events.StageTTSFallback, Message: ttsFallbackMessage("primary TTS failed", err, stickFallback != nil)})
	fallbackStream, fallbackObservation, fallbackErr := p.synthesizePrepared(ctx, fallback, text, joinBeats)
	if fallbackErr != nil {
		return nil, true, fallbackObservation, fmt.Errorf("primary TTS: %v; Kokoro fallback: %w", err, fallbackErr)
	}
	stickFallback.latch()
	return fallbackStream, true, fallbackObservation, nil
}

func (p *Pipeline) synthesizePrepared(ctx context.Context, provider tts.Provider, sentence string, joinBeats bool) (*audio.PCMStream, synthesisObservation, error) {
	observation := p.observeProvider(provider)
	prepared := prepareSpeechForTTS(sentence, provider, p.vocals, joinBeats)
	if strings.TrimSpace(prepared) == "" {
		return nil, observation, errNothingToSpeak
	}
	observation.synthStarted = time.Now()
	observation.attemptID = newWorkID()
	trace := events.TraceFromContext(ctx)
	index := segmentTraceIndex(ctx)
	p.traceSpan(trace, observation.attemptID, "synthesis", "start", "running", observation.synthStarted, time.Time{}, index, &observation.attemptID)
	stream, err := provider.Synthesize(ctx, prepared)
	if err != nil {
		p.traceSpan(trace, observation.attemptID, "synthesis", "end", "failed", observation.synthStarted, time.Now(), index, &observation.attemptID)
	}
	if err != nil {
		return nil, observation, err
	}
	return stream, observation, nil
}

func (p *Pipeline) observeProvider(provider tts.Provider) synthesisObservation {
	return synthesisObservation{
		engine:        ttsIdentityFor(provider),
		warmState:     ttsWarmStateOf(provider),
		wholeSentence: ttsWholeSentenceOf(provider),
	}
}

func ttsWholeSentenceOf(provider tts.Provider) bool {
	d, ok := provider.(tts.AdviceCapability)
	return ok && d.WholeSentencePlayback()
}

// ttsFallbackMessage describes a Kokoro fallback switch. When sticky is true
// the turn will stay on fallback for later sentences; otherwise only this
// utterance is affected (speakBestEffort / text-mode paths).
func ttsFallbackMessage(prefix string, err error, sticky bool) string {
	if sticky {
		return fmt.Sprintf("%s; speaking with Kokoro (different voice) for the rest of the reply: %v", prefix, err)
	}
	return fmt.Sprintf("%s; retrying this sentence with Kokoro (different voice): %v", prefix, err)
}

// playFallback retries an error returned after Player takes ownership of the
// primary stream. This covers file-oriented native workers whose failure is
// reported when the stream becomes ready.
func (p *Pipeline) playFallback(ctx context.Context, text string, primaryErr error, stickFallback *fallbackLatch) (*audio.Playback, bool, error) {
	playback, fallback, _, err := p.playFallbackObserved(ctx, text, primaryErr, stickFallback, false)
	return playback, fallback, err
}

// playFallbackObserved re-prepares the utterance for the fallback engine, so it
// carries the same joinBeats decision the primary synthesis was given: a group
// the loop joined stays joined when the fallback speaks it mid-turn.
func (p *Pipeline) playFallbackObserved(ctx context.Context, text string, primaryErr error, stickFallback *fallbackLatch, joinBeats bool) (*audio.Playback, bool, synthesisObservation, error) {
	ctx = audio.BindPlaybackContext(ctx, p.Player)
	primary, fallback := p.responseTTS(ctx)
	if !p.canUseFallback(ctx, primary, fallback) || !shouldFallback(primaryErr) {
		return nil, false, p.observeProvider(primary), primaryErr
	}
	p.emit(events.Error{Stage: events.StageTTSFallback, Message: ttsFallbackMessage("primary playback TTS failed", primaryErr, stickFallback != nil)})
	stream, fallbackObservation, err := p.synthesizePrepared(ctx, fallback, text, joinBeats)
	fallbackObservation.exclusions = []string{fmt.Sprintf("primary playback failed: %v", primaryErr)}
	if err != nil {
		return nil, true, fallbackObservation, fmt.Errorf("primary playback TTS: %v; Kokoro fallback: %w", primaryErr, err)
	}
	fallbackObservation.stream = stream
	stickFallback.latch()
	playback, err := p.Player.PlayStream(ctx, stream)
	return playback, true, fallbackObservation, err
}

// shouldFallback limits Kokoro recovery to provider failures that may be
// transient or caused by an unusable worker output. Permanent request/config
// errors must reach the user instead of being silently converted into a
// different voice policy.
func shouldFallback(err error) bool {
	if err == nil {
		return false
	}
	// A stalled engine is precisely what the fallback voice exists for.
	if errors.Is(err, audio.ErrStreamStalled) {
		return true
	}
	// An explicit provider classification outranks the raw cause. A worker that
	// times out reports ProviderErrorWorker while still unwrapping to
	// context.DeadlineExceeded, so sniffing the cause first refused the
	// fallback for the exact failure it should have covered. Turn-level
	// cancellation is still refused below, and canUseFallback re-checks the
	// turn context before anything is synthesized.
	if tts.IsProviderErrorKind(err, tts.ProviderErrorCanceled) {
		return false
	}
	if tts.IsProviderErrorKind(err, tts.ProviderErrorUnavailable) ||
		tts.IsProviderErrorKind(err, tts.ProviderErrorWorker) ||
		tts.IsProviderErrorKind(err, tts.ProviderErrorMalformed) {
		return true
	}
	return false
}

// boundPrimarySilence arms the primary engine's stall budget on a synthesis
// stream so a worker that produces no audio fails the segment over to the
// fallback voice instead of holding the turn until the watchdog abandons it.
//
// Only the primary is bounded. The fallback is the last voice available, so
// failing it would produce silence rather than another retry. Providers that
// publish no grace leave the stream unbounded.
func boundPrimarySilence(primary tts.Provider, stream *audio.PCMStream, chars int) {
	if stream == nil {
		return
	}
	first := ttsFirstAudioGrace(primary, chars)
	if first <= 0 {
		return
	}
	gap := first
	if provider, ok := primary.(tts.FrameGapGracer); ok {
		if d := provider.FrameGapGrace(); d > 0 {
			gap = d
		}
	}
	stream.SetStallBudgets(first, gap)
}

func (p *Pipeline) canUseFallback(ctx context.Context, primary, fallback tts.Provider) bool {
	return ctx.Err() == nil && !p.OutputMuted() && fallback != nil && fallback != primary && fallback.Available()
}

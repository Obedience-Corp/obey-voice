package pipeline

import (
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
)

const (
	// bargeInArmDelay holds off interrupt *emission* after the turn's first
	// playback starts so the echo of Obey Voice's own first words doesn't trip
	// barge-in. Detector state is still collected during that window so a short
	// command that finishes inside it can qualify once the fence lifts. Keep
	// this short enough that "stop" / "wait" still interrupt promptly once
	// armed; AEC reference timing (not a long speech threshold) is what
	// suppresses self-echo.
	//
	// The delay applies once per turn (see applyPlaybackEvent), not once per
	// sentence: re-arming on every playback start left sentences shorter than
	// the window uninterruptible and kept barge-in permanently disarmed across
	// back-to-back short sentences (WI-dc9e33 B3 / F3.2).
	bargeInArmDelay = 600 * time.Millisecond
	// bargeInMinSpeechChunks requires sustained neural speech beginning at the
	// run's first audible callback. Earlier inaudible votes cannot let a single
	// later burst qualify immediately. One chunk is one
	// capture callback, whose negotiated size varies by device (for example,
	// 10ms or 60ms). Neural speech must also pass STT's audibility check; quiet
	// residual echo can sustain neural votes without containing audible speech.
	bargeInMinSpeechChunks = 6
	// bargeInStartupMinChunks is enough neural callbacks inside the emission
	// fence to keep a short "wait"/"stop" that AEC rendered inaudible.
	// Echo-only APM residuals in that window do not reach this count. A
	// NearEnd hop during the fence also qualifies; that verdict latches
	// through silence until the fence lifts so a 526ms Wait is not erased.
	bargeInStartupMinChunks = 3
	// bargeInBufferSize is the capture subscription depth for the controller.
	bargeInBufferSize = 8
	// bargeInOnsetGapTolerance (in samples, 400 ms) lets a speech run that
	// resumes after a short gap between words keep the earlier onset.
	bargeInOnsetGapTolerance = audio.SampleRate * 4 / 10
	// bargeInPauseTailGuardDefault skips capture chunks for a short window
	// after playback stops, when Pipeline.BargeInTailGuard is unset (zero).
	// Speaker echo keeps hitting the mic briefly after the player drains
	// between sentences; now that pauses stay armed, that tail must not
	// accumulate toward a trip. Chunks inside the guard are skipped, not
	// cleared — an utterance spanning the gap keeps its speech streak.
	// Config-driven via barge_in_tail_guard_ms (200-800ms); see
	// Pipeline.bargeInTailGuard.
	bargeInPauseTailGuardDefault = 200 * time.Millisecond
	// bargeInNearMissWindow bounds how recent below-threshold pause speech must
	// be for the turn to keep the capture buffer for the next listen (F3.3):
	// the user spoke during a pause but the turn completed before the trip
	// threshold, so their utterance is sitting in the capture ring buffer and
	// Reset() would delete it right before STT opens.
	bargeInNearMissWindow = 1500 * time.Millisecond
	// bargeInSpeakerVerdictMaxAgeDefault is the fallback staleness bound when
	// Pipeline.BargeInSpeakerVerdictMaxAge is unset (zero): 2x
	// speaker.live.window_ms's own default (1500ms). See
	// Pipeline.bargeInSpeakerVerdictMaxAge and config.BargeInSpeakerVerdictMaxAgeOf,
	// which computes the configured value from the real window.
	bargeInSpeakerVerdictMaxAgeDefault = 3 * time.Second
)

// SpeakerVerdict is the interrupt controller's narrow view of the live
// speaker analyzer's most recent window result (S3, D7). It mirrors the
// fields ownerVerifyGate already checks on internal/speaker.LiveStats
// (Status/LastLabel/LastEnrollRev) rather than importing that package, the
// same decoupling SpeakerGate and CurrentSpeaker already use.
type SpeakerVerdict struct {
	// Healthy reports the analyzer is confidently running — mirrors
	// ownerVerifyGate's LiveHealthy/LiveRunning check.
	Healthy bool
	// HasVerdict reports at least one window has been analyzed. False during
	// the cold-start window after arming (~1.5s) before LiveFeed's first
	// window lands.
	HasVerdict bool
	// Enrolled reports the most recent window matched an enrolled profile.
	Enrolled bool
	// Label is the most recent speaker label. Diagnostics only; the trip
	// decision uses Enrolled, not the label itself.
	Label string
	// Confidence is the most recent match confidence. Diagnostics only.
	Confidence float32
	// At is when this verdict was produced, used for the staleness check
	// (Pipeline.bargeInSpeakerVerdictMaxAge). A zero value is always stale.
	At time.Time
	// WindowStart is when the analyzed audio window began. A verdict whose
	// window began before the reply's playback started is refused; zero is
	// treated the same way.
	WindowStart time.Time
}

// interruptRequest is the typed barge-in signal the interrupt controller reports
// to the turn runtime, which owns the decision to act on it.
type interruptRequest struct {
	Reason     string
	At         time.Time
	Source     interruptSourceEvidence
	Diagnostic interruptDiagnostic
}

// interruptSourceEvidence describes the callback that qualified a request and
// the detector's onset of the speech run behind it, not a verified user
// interval. Gap and discontinuity state cover every frame observed by this
// watcher, including unarmed/skipped frames. CallbackSpans is copied only when
// emitting the request and is then immutable.
type interruptSourceEvidence struct {
	// OnsetSamples counts capture samples from the first callback of the
	// qualifying speech run through the qualifying callback.
	OnsetSamples int
	// PreRollBounded is true when that run began while nothing was playing.
	// Pre-roll before the onset then stops at playback end plus the tail
	// guard: PreRollRoom samples were heard in between.
	PreRollBounded bool
	PreRollRoom    int
	// VerdictWindowStart is where the admitting speaker verdict's window
	// began (enrolled_only). Speech before it was heard by windows the gate
	// refused, so the kept onset span does not reach back past it.
	VerdictWindowStart  time.Time
	CallbackSequence    int64
	CallbackSamples     int
	CallbackSpans       []audio.CaptureSpan
	CallbackKnown       bool
	UnknownObserved     bool
	Gap                 audio.CaptureGap
	DeviceDiscontinuity bool
	// DuringArm is true when audible neural speech was collected after the
	// turn's first playback started and before the emission fence elapsed.
	DuringArm bool
}

// frameCaptureMonitor is optional: remote and legacy capture monitors keep
// their PCM subscription and report unknown source coverage.
type frameCaptureMonitor interface {
	SubscribeFrames(buffer int) (int, <-chan audio.Frame)
}

// observe accumulates metadata only. It never changes the interruption policy
// or copies callback PCM/spans. A gap cannot be hidden by a later intact frame.
func (e *interruptSourceEvidence) observe(frame audio.Frame, typed bool) {
	e.CallbackSequence = frame.Sequence
	e.CallbackSamples = len(frame.Samples)
	gap := frame.CaptureGap
	e.Gap.OverflowSamples += gap.OverflowSamples
	e.Gap.DiscardedSamples += gap.DiscardedSamples
	e.Gap.Reset = e.Gap.Reset || gap.Reset
	e.Gap.DeviceDiscontinuity = e.Gap.DeviceDiscontinuity || gap.DeviceDiscontinuity
	e.Gap.SubscriptionDroppedSamples += gap.SubscriptionDroppedSamples
	e.Gap.SubscriptionDroppedCallbacks += gap.SubscriptionDroppedCallbacks
	e.Gap.SubscriptionDeviceDiscontinuity = e.Gap.SubscriptionDeviceDiscontinuity || gap.SubscriptionDeviceDiscontinuity
	e.DeviceDiscontinuity = e.DeviceDiscontinuity || gap.DeviceDiscontinuity || gap.SubscriptionDeviceDiscontinuity
	known := typed && frame.Sequence > 0 && len(frame.Samples) > 0 && len(frame.CaptureSpans) > 0
	remaining := len(frame.Samples)
	var nextOffset, generation uint64
	for i, span := range frame.CaptureSpans {
		e.DeviceDiscontinuity = e.DeviceDiscontinuity || span.DeviceDiscontinuity
		if span.SampleCount <= 0 || span.SampleCount > remaining || span.DeviceGeneration == 0 ||
			span.CallbackAt.IsZero() || span.EstimatedStart.IsZero() ||
			(i > 0 && (span.SampleOffset != nextOffset || span.DeviceGeneration != generation)) {
			known = false
		}
		remaining -= span.SampleCount
		nextOffset = span.SampleOffset + uint64(max(0, span.SampleCount))
		generation = span.DeviceGeneration
	}
	e.CallbackKnown = known && remaining == 0
	e.UnknownObserved = e.UnknownObserved || !e.CallbackKnown
}

// playbackState is the narrow view of playback the interrupt controller needs —
// only whether audio is currently playing — keeping it decoupled from playback
// internals.
type playbackState interface {
	IsPlaying() bool
}

// interruptController watches the capture stream for sustained user speech
// during playback and reports a single barge-in request. It owns its capture
// subscription and VAD lifecycle; its thresholds are explicit fields so tests
// can drive the arm delay and speech threshold deterministically.
type interruptController struct {
	capture    CaptureMonitor
	vad        VoiceDetector
	playback   playbackState
	armDelay   time.Duration
	tailGuard  time.Duration
	minSpeech  int
	bufferSize int

	// speakerVerdict is nil for barge_in_speakers=anyone (never consulted).
	// Set, it gates a trip through allowsInterrupt (D7).
	speakerVerdict func() SpeakerVerdict
	verdictMaxAge  time.Duration
	// words confirms an admitted interruption against the reply's own words.
	// Nil admits on the speaker verdict alone.
	words *replyWords
	// playbackStart is the turn's first playback start (monotonic), nil until
	// then; speaker verdicts must come from windows that began after it.
	playbackStart atomic.Pointer[time.Time]

	// lastPauseSpeech is the UnixNano of the newest speech chunk heard while
	// armed but not playing — the near-miss evidence sawPauseSpeechWithin
	// reports after the watcher goroutine has been joined.
	lastPauseSpeech atomic.Int64
	// pauseOnset is the onset evidence of the speech run behind the newest
	// lastPauseSpeech, so near-miss retention can keep only that run.
	pauseOnset atomic.Pointer[interruptRequest]
}

type interruptWatch struct {
	requests <-chan interruptRequest
	done     <-chan struct{}
}

// newInterruptController builds the controller from the pipeline's collaborators
// and the package barge-in tuning constants.
func (p *Pipeline) newInterruptController() *interruptController {
	return &interruptController{
		capture:        p.Capture,
		vad:            p.BargeInVAD,
		playback:       p.Player,
		armDelay:       bargeInArmDelay,
		tailGuard:      p.bargeInTailGuard(),
		minSpeech:      bargeInMinSpeechChunks,
		bufferSize:     bargeInBufferSize,
		speakerVerdict: p.BargeInSpeakerVerdict,
		verdictMaxAge:  p.bargeInSpeakerVerdictMaxAge(),
		words:          p.replyWordCheck(),
	}
}

// bargeInSpeakerVerdictMaxAge returns Pipeline.BargeInSpeakerVerdictMaxAge
// when set (positive), otherwise the built-in default. Mirrors
// bargeInTailGuard's override pattern.
func (p *Pipeline) bargeInSpeakerVerdictMaxAge() time.Duration {
	if p.BargeInSpeakerVerdictMaxAge > 0 {
		return p.BargeInSpeakerVerdictMaxAge
	}
	return bargeInSpeakerVerdictMaxAgeDefault
}

// bargeInTailGuard returns Pipeline.BargeInTailGuard when set (positive),
// otherwise the built-in default. Mirrors stallTimeout's override pattern in
// watchdog.go.
func (p *Pipeline) bargeInTailGuard() time.Duration {
	if p.BargeInTailGuard > 0 {
		return p.BargeInTailGuard
	}
	return bargeInPauseTailGuardDefault
}

// enabled reports whether every collaborator required for barge-in is present.
func (c *interruptController) enabled() bool {
	return c.capture != nil && c.vad != nil && c.playback != nil
}

// allowsInterrupt requires a healthy, fresh enrolled match when a speaker
// verdict source is configured. Anyone mode leaves the source nil. The same
// policy gates pause retention so rejected echo cannot seed the next turn.
func (c *interruptController) allowsInterrupt() bool {
	return c.speakerDecision().allowed
}

// watch subscribes to capture and reports one barge-in request once sustained
// speech is detected, but only after playback is active and the arm window
// (tracked via armAt) has elapsed. The returned channel is nil when barge-in is
// disabled. The goroutine always unsubscribes from capture and clears the VAD on
// exit, and stops promptly on ctx cancellation.
func (c *interruptController) watch(ctx context.Context, armAt *atomic.Int64) <-chan interruptRequest {
	return c.watchWithDone(ctx, armAt).requests
}

func (c *interruptController) watchWithDone(ctx context.Context, armAt *atomic.Int64) interruptWatch {
	if !c.enabled() {
		return interruptWatch{}
	}

	out := make(chan interruptRequest, 1)
	done := make(chan struct{})
	var subscriptionID int
	var chunks <-chan []float32
	var frames <-chan audio.Frame
	typed, hasFrames := c.capture.(frameCaptureMonitor)
	if hasFrames {
		subscriptionID, frames = typed.SubscribeFrames(c.bufferSize)
	} else {
		subscriptionID, chunks = c.capture.Subscribe(c.bufferSize)
	}

	go func() {
		defer close(done)
		defer c.capture.Unsubscribe(subscriptionID)
		defer c.vad.Clear()

		consecutiveSpeech := 0
		var audibility stt.SpeechAudibility
		segmentQueued := false
		pendingAdmit := false
		collectedDuringArm := false
		nearEndDuringArm := false
		startupQualified := false
		var gapStart time.Time
		var source interruptSourceEvidence
		// Onset bookkeeping for retention: samples since the run began, and
		// samples heard after the tail guard of the current playback pause.
		onsetSamples, quietSamples := 0, 0
		preRollRoom, preRollBounded := 0, false
		// Samples since the last speech frame: a run that restarts within
		// bargeInOnsetGapTolerance keeps the earlier onset (a gap between words).
		sinceSpeech := 0
		send := func(req interruptRequest, wordGate string) {
			req.Diagnostic.WordGate = wordGate
			select {
			case out <- req:
			default:
			}
		}
		check := newWordCheck(c.words)
		var checked <-chan heardWords
		if check != nil {
			checked = check.results
			defer check.trace()
		}
		// Reports an interruption when the reply ends while its words are
		// still being checked, and never leaves a recognition running.
		defer func() {
			if gate := check.close(); gate != "" {
				send(*check.candidate, gate)
			}
		}()
		emit := func(duringArm bool, frame audio.Frame) bool {
			decision := c.speakerDecision()
			if !decision.allowed {
				return false
			}
			source.DuringArm = duringArm
			source.OnsetSamples = onsetSamples
			source.PreRollBounded = preRollBounded
			source.PreRollRoom = preRollRoom
			source.VerdictWindowStart = decision.windowStart
			source.CallbackSpans = slices.Clone(frame.CaptureSpans)
			req := interruptRequest{Reason: "barge_in", At: time.Now(), Source: source, Diagnostic: interruptDiagnostic{
				SpeakerGate: decision.gate, DuringArm: duringArm, NeuralChunks: consecutiveSpeech,
				Audible: audibility.Audible(), StartupQualified: startupQualified,
				NearEndDuringArm: nearEndDuringArm, Playing: c.playback.IsPlaying(),
				VerdictWindowMS: decision.windowMS,
			}}
			if check != nil {
				if check.due() {
					check.candidate = &req
					check.start(ctx, &c.playbackStart)
				}
				return false
			}
			send(req, "")
			return true
		}
		for {
			var frame audio.Frame
			var ok bool
			select {
			case <-ctx.Done():
				return
			case frame, ok = <-frames:
			case samples, received := <-chunks:
				frame.Samples, ok = samples, received
			case heard := <-checked:
				if gate := check.finish(heard); gate != "" {
					send(*check.candidate, gate)
					return
				}
				continue
			}
			if !ok {
				return
			}
			samples := frame.Samples
			source.observe(frame, hasFrames)
			if check != nil {
				check.hear(samples, &c.playbackStart)
				if check.overdue() {
					send(*check.candidate, wordGateTimeout)
					return
				}
				// A new word is confirmed even if its speaker has gone quiet.
				if len(check.previous) > 0 && check.due() {
					check.start(ctx, &c.playbackStart)
				}
			}
			if onsetSamples > 0 {
				// Frames this subscription dropped are still in the ring.
				onsetSamples += len(samples) + int(frame.CaptureGap.SubscriptionDroppedSamples)
			}
			sinceSpeech += len(samples) + int(frame.CaptureGap.SubscriptionDroppedSamples)

			// Thinking-phase barge-in is a separate product call (F3.4).
			// Once the turn's first playback has armed the clock, collect
			// detector state during the remaining emission fence so a short
			// command that ends inside that window is not erased.
			at := armAt.Load()
			if at == 0 {
				consecutiveSpeech = 0
				audibility.Reset()
				segmentQueued = false
				pendingAdmit = false
				collectedDuringArm = false
				nearEndDuringArm = false
				startupQualified = false
				onsetSamples, quietSamples, sinceSpeech = 0, 0, 0
				c.vad.Clear()
				continue
			}
			armed := time.Now().UnixNano() >= at
			if armed && pendingAdmit {
				if emit(collectedDuringArm, frame) {
					return
				}
			}
			pendingAdmit = false

			// Armed for the rest of the turn. Playback pauses no longer
			// disarm (WI-dc9e33 B3): an utterance spanning a queue-drain
			// gap keeps its streak instead of restarting from zero. Only
			// the brief echo tail right after playback stops is skipped —
			// skipped, not cleared, so a spanning streak survives it.
			playing := c.playback.IsPlaying()
			quietBefore := quietSamples
			if playing {
				gapStart = time.Time{}
				quietSamples = 0
			} else {
				now := time.Now()
				if gapStart.IsZero() {
					gapStart = now
					quietSamples = 0
				}
				if now.Sub(gapStart) < c.tailGuard {
					continue
				}
				quietBefore = quietSamples
				quietSamples += len(samples)
			}

			c.vad.AcceptWaveform(samples)
			speech := c.vad.IsSpeech()
			if !armed {
				if n, ok := c.capture.(interface{ NearEnd() bool }); ok && n.NearEnd() {
					speech = true
					nearEndDuringArm = true
				}
			}
			if speech {
				gain := 1.0
				if armed {
					if reporter, ok := c.capture.(audio.GainReporter); ok {
						gain = reporter.InputGain()
					}
				}
				audibility.Observe(samples, gain)
				// Begin qualification at first audibility, then count softer
				// neural continuation too. Keep the current audibility check
				// below: starting the count is not a permanent audible verdict.
				runStarting := consecutiveSpeech == 0
				if !armed {
					collectedDuringArm = true
					consecutiveSpeech++
				} else if consecutiveSpeech > 0 || audibility.Audible() {
					consecutiveSpeech++
				}
				wordGap := onsetSamples > 0 && sinceSpeech-len(samples) <= bargeInOnsetGapTolerance
				if runStarting && consecutiveSpeech == 1 && !wordGap {
					onsetSamples = len(samples)
					preRollBounded = !playing
					preRollRoom = quietBefore
				}
				sinceSpeech = 0
				if audibility.Audible() && !gapStart.IsZero() {
					if decision := c.speakerDecision(); decision.allowed {
						now := time.Now()
						c.lastPauseSpeech.Store(now.UnixNano())
						c.pauseOnset.Store(&interruptRequest{At: now, Source: interruptSourceEvidence{
							OnsetSamples: onsetSamples, PreRollBounded: preRollBounded, PreRollRoom: preRollRoom,
							VerdictWindowStart: decision.windowStart, CallbackSpans: slices.Clone(frame.CaptureSpans),
						}})
					}
				}
			}

			// A completed segment can arrive on the first non-speech frame.
			// Judge it using its originating run before clearing that run.
			// A queued segment remains latched in the detector: only its
			// arrival may use this shortcut, never a later unrelated run.
			queued := c.vad.IsSpeechDetected()
			completed := queued && !segmentQueued
			segmentQueued = queued
			startupReady := collectedDuringArm && (consecutiveSpeech >= bargeInStartupMinChunks || nearEndDuringArm)
			if startupReady {
				startupQualified = true
			}
			admit := (audibility.Audible() && (completed || consecutiveSpeech >= c.minSpeech)) || startupReady || startupQualified
			if completed {
				// Consume evaluated native segments, including quiet rejected
				// ones, so later completions can use their own speech run.
				// Clear would also erase the next onset's detector state.
				if consumer, ok := c.vad.(interface{ Pop() }); ok {
					consumer.Pop()
					segmentQueued = false
				}
				// Detectors without Pop retain the rising-edge guard: their
				// stale queue level cannot authorize unrelated speech.
			}
			if !speech {
				consecutiveSpeech = 0
				audibility.Reset()
			}

			if !armed {
				pendingAdmit = admit
				continue
			}
			if admit {
				if emit(collectedDuringArm, frame) {
					return
				}
			}
		}
	}()

	return interruptWatch{requests: out, done: done}
}

// notePlaybackStart records the turn's first playback start; later calls
// keep the first, as the arm clock does.
func (c *interruptController) notePlaybackStart(at time.Time) {
	if c == nil {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	c.playbackStart.CompareAndSwap(nil, &at)
}

// pauseSpeechOnset is the onset evidence for the newest near-miss pause
// speech, nil when none was heard. Only meaningful after the watcher joined.
func (c *interruptController) pauseSpeechOnset() *interruptRequest {
	if c == nil {
		return nil
	}
	return c.pauseOnset.Load()
}

// sawPauseSpeechWithin reports whether the watcher heard speech during a
// playback pause within the last window — the F3.3 near-miss signal: real user
// speech that never reached the trip threshold but is sitting in the capture
// ring buffer. Only meaningful after the watcher goroutine has been joined.
func (c *interruptController) sawPauseSpeechWithin(window time.Duration) bool {
	at := c.lastPauseSpeech.Load()
	if at == 0 {
		return false
	}
	return time.Since(time.Unix(0, at)) <= window
}

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// TestShouldFallbackCoversSlowEngines is the regression for turns that produced
// text and no audio at all. A worker that times out is classified
// ProviderErrorWorker but still unwraps to context.DeadlineExceeded, and the
// old cause-first check refused the fallback for exactly that error — so a
// merely slow Qwen never reached the configured Kokoro voice.
func TestShouldFallbackCoversSlowEngines(t *testing.T) {
	workerTimeout := &tts.ProviderError{
		Provider:  "qwen3-tts",
		Operation: "run worker",
		Kind:      tts.ProviderErrorWorker,
		Err:       fmt.Errorf("worker timed out: %w", context.DeadlineExceeded),
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"stalled stream", fmt.Errorf("segment: %w", audio.ErrStreamStalled), true},
		{"worker timeout wrapping a deadline", workerTimeout, true},
		{"worker failure", &tts.ProviderError{Kind: tts.ProviderErrorWorker, Err: errors.New("boom")}, true},
		{"unavailable", &tts.ProviderError{Kind: tts.ProviderErrorUnavailable, Err: errors.New("closed")}, true},
		{"malformed", &tts.ProviderError{Kind: tts.ProviderErrorMalformed, Err: errors.New("bad pcm")}, true},
		// Cancellation is the user's decision, not an engine fault: speaking
		// after a barge-in is worse than staying quiet.
		{"provider canceled", &tts.ProviderError{Kind: tts.ProviderErrorCanceled, Err: context.Canceled}, false},
		{"bare cancel", context.Canceled, false},
		{"unclassified", errors.New("something else"), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldFallback(tc.err); got != tc.want {
				t.Fatalf("shouldFallback(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestBoundPrimarySilenceUsesProviderGrace checks the budget only lands on
// engines that publish one.
func TestBoundPrimarySilenceUsesProviderGrace(t *testing.T) {
	ctx := context.Background()

	p := &Pipeline{TTS: &graceTTS{grace: 12 * time.Second}}
	stream := audio.NewPCMStream(ctx)
	boundPrimarySilence(p.TTS, stream, 40)
	if got := stream.StallBudget(); got != 12*time.Second {
		t.Fatalf("StallBudget() = %v, want the provider grace 12s", got)
	}

	p = &Pipeline{TTS: &fakeTTS{}}
	stream = audio.NewPCMStream(ctx)
	boundPrimarySilence(p.TTS, stream, 40)
	if got := stream.StallBudget(); got != 0 {
		t.Fatalf("StallBudget() = %v, want 0 for a provider that publishes no grace", got)
	}

	boundPrimarySilence(p.TTS, nil, 40) // must not panic
}

type coldStartTTS struct{ fakeTTS }

func (*coldStartTTS) FirstAudioGrace() time.Duration { return 30 * time.Second }
func (*coldStartTTS) FrameGapGrace() time.Duration   { return 5 * time.Second }

func TestAdmittedVoiceSetsPlaybackBudgets(t *testing.T) {
	// The selected persona changed after admission. This reply still uses
	// its captured primary and fallback for synthesis and recovery.
	p := &Pipeline{TTS: &fakeTTS{}}
	voices := responseVoices{primary: &coldStartTTS{}, fallback: &fakeTTS{}}
	ctx := context.WithValue(t.Context(), responseVoicesKey{}, voices)
	const sentence = "Hello there."
	stream, fallback, _, err := p.synthesizeWithFallbackObserved(ctx, sentence, nil, false)
	if err != nil || fallback || stream == nil {
		t.Fatalf("expected primary synthesis, got fallback=%v, err=%v", fallback, err)
	}
	for range stream.Frames() {
	}
	if first, gap := stream.FirstAudioBudget(), stream.StallBudget(); first != 30*time.Second || gap != 5*time.Second {
		t.Errorf("stream startup and gap budgets = %v and %v", first, gap)
	}
	if got := p.stallTimeout(ctx, len(sentence)); got != 30*time.Second+fallbackSpeakAllowance {
		t.Errorf("turn watchdog = %v", got)
	}
}

// TestStallTimeoutLeavesRoomForTheFallbackVoice pins the ordering between the
// two recovery mechanisms. The stream budget fails a silent primary over to the
// fallback at the provider grace; if the watchdog abandoned the turn at that
// same instant it would race the rescue, and a lost race is a turn with no
// audio — the bug this is all fixing.
func TestStallTimeoutLeavesRoomForTheFallbackVoice(t *testing.T) {
	graceful := &graceTTS{grace: 40 * time.Second}

	withFallback := &Pipeline{TTS: graceful, TTSFallback: &fakeTTS{}}
	got := withFallback.stallTimeout(t.Context(), 0)
	if got <= 40*time.Second {
		t.Fatalf("stallTimeout() = %v, want more than the 40s grace so the fallback can speak first", got)
	}
	if want := 40*time.Second + fallbackSpeakAllowance; got != want {
		t.Fatalf("stallTimeout() = %v, want %v", got, want)
	}

	// With no fallback configured there is nothing to wait for, so the budget
	// stays at the provider grace rather than delaying recovery.
	noFallback := &Pipeline{TTS: graceful}
	if got := noFallback.stallTimeout(t.Context(), 0); got != 40*time.Second {
		t.Fatalf("stallTimeout() = %v, want the bare 40s grace without a fallback", got)
	}
	graceful.grace = 7 * time.Second
	if got := withFallback.stallTimeout(t.Context(), 0); got != graceful.grace+fallbackSpeakAllowance {
		t.Fatalf("watchdog with a 7s request timeout = %v", got)
	}
}

// TestPlayFallbackRescuesAStalledPrimary is the end of the chain this change
// builds: the real player fails a silent segment with ErrStreamStalled (see
// TestPumpSegmentFailsStalledStream), and the pipeline must answer that by
// speaking the same sentence in the fallback voice instead of dropping it.
// Before this change the stall arrived as a cancellation and the sentence was
// simply never heard.
func TestPlayFallbackRescuesAStalledPrimary(t *testing.T) {
	ctx := context.Background()
	fallback := &fakeTTS{}
	player := newFakePlayer(time.Millisecond)
	defer player.Close()

	p := &Pipeline{TTS: &graceTTS{grace: time.Second}, TTSFallback: fallback, Player: player}

	var stick fallbackLatch
	stalled := fmt.Errorf("segment: %w", audio.ErrStreamStalled)
	playback, usedFallback, err := p.playFallback(ctx, "the sentence that stalled", stalled, &stick)
	if err != nil {
		t.Fatalf("playFallback() error = %v, want the fallback voice to take over", err)
	}
	if !usedFallback {
		t.Fatal("playFallback() reported no fallback; the stalled sentence would be silently dropped")
	}
	if playback == nil {
		t.Fatal("playFallback() returned no playback handle")
	}
	if !stick.latched() {
		t.Fatal("stickFallback did not latch; the rest of the reply would flip between voices")
	}
	if got := fallback.Texts(); len(got) != 1 || got[0] != "the sentence that stalled" {
		t.Fatalf("fallback spoke %q, want the stalled sentence", got)
	}
}

// quietTTS speaks its first sentence and then never makes a sound.
type quietTTS struct {
	fakeTTS
	limit   time.Duration
	stopped chan struct{}
}

func (q *quietTTS) ReplyGapLimit() time.Duration { return q.limit }

func (q *quietTTS) Synthesize(ctx context.Context, text string) (*audio.PCMStream, error) {
	if len(q.Texts()) == 0 {
		return q.fakeTTS.Synthesize(ctx, text)
	}
	stream := audio.NewPCMStream(ctx)
	go func() {
		<-stream.Abandoned()
		close(q.stopped)
	}()
	return stream, nil
}

func TestAReplyThatGoesQuietIsFinishedByTheFallback(t *testing.T) {
	const played = 300 * time.Millisecond
	primary := &quietTTS{limit: 200 * time.Millisecond, stopped: make(chan struct{})}
	fallback := &fakeTTS{}
	player := newFakePlayer(played)
	defer player.Close()
	p := &Pipeline{TTS: primary, TTSFallback: fallback, Player: player}

	var started atomic.Bool
	var stick fallbackLatch
	loopDone := make(chan struct{})
	defer close(loopDone)
	gate, out := newOrderGate(), make(chan playbackEvent, 16)
	began := time.Now()
	for i, sentence := range []string{"One.", "Two.", "Three."} {
		now := time.Now()
		outcome := p.synthesizeSegmentObserved(t.Context(), loopDone, synthWork{sentence: sentence, index: i, textReady: now, queuedAt: now}, gate, &started, out, &stick)
		if !outcome.enqueued {
			t.Fatalf("%q was not spoken", sentence)
		}
		if i == 1 {
			if waited := time.Since(began); waited < played+primary.limit {
				t.Errorf("gave up after %v, while the first sentence still played", waited)
			}
		}
	}
	<-primary.stopped
	if got := fallback.Texts(); !slices.Equal(got, []string{"Two.", "Three."}) {
		t.Errorf("fallback spoke %q", got)
	}
}

func TestOnlyAQuietGapWithAFallbackIsLimited(t *testing.T) {
	ended := make(chan struct{})
	close(ended)
	quiet := &quietTTS{limit: 20 * time.Millisecond}
	for name, tt := range map[string]struct {
		p        *Pipeline
		previous <-chan struct{}
		spoken   bool
	}{
		"first sentence":  {&Pipeline{TTS: quiet, TTSFallback: &fakeTTS{}}, nil, false},
		"no fallback":     {&Pipeline{TTS: quiet}, ended, false},
		"no limit":        {&Pipeline{TTS: &fakeTTS{}, TTSFallback: &fakeTTS{}}, ended, false},
		"already playing": {&Pipeline{TTS: quiet, TTSFallback: &fakeTTS{}}, ended, true},
	} {
		t.Run(name, func(t *testing.T) {
			stream := audio.NewPCMStream(t.Context())
			if tt.spoken {
				if err := errors.Join(stream.SetSampleRate(24000), stream.Write([]float32{0})); err != nil {
					t.Fatal(err)
				}
			}
			tt.p.limitReplyGap(t.Context(), stream, tt.previous)
			select {
			case <-stream.Abandoned():
				t.Error("the sentence was given up")
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

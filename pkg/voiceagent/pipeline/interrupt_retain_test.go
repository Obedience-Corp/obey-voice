package pipeline

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

const retainChunk = audio.SampleRate / 10 // 100 ms

func filled(n int, v float32) []float32 {
	s := make([]float32, n)
	for i := range s {
		s[i] = v
	}
	return s
}

// The incident shape: a long turn with tool rounds leaves 25 s of the reply's
// own sound unread in the ring, then the user speaks 1 s during a pause after
// playback. The next listen must start at that speech, with pre-roll taken
// only from the quiet pause, never from the reply.
func TestRetainOutsideArmKeepsOnlyTheInterruptingSpeech(t *testing.T) {
	const echo, quiet, speech = float32(0.2), float32(0), float32(0.9)
	capture := newBufferedCapture()
	playing := &alwaysPlaying{}
	c := newTestController(capture, &fakeVAD{}, playing, 3)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out := c.watch(ctx, armedNow())

	capture.ring.Write(filled(25*audio.SampleRate, echo))
	publish := func(v float32) {
		chunk := filled(retainChunk, v)
		capture.ring.Write(chunk)
		capture.Publish(chunk)
		time.Sleep(5 * time.Millisecond)
	}
	for range 5 {
		publish(quiet)
	}
	for range 3 {
		publish(speech)
	}
	var req interruptRequest
	select {
	case req = <-out:
	case <-time.After(2 * time.Second):
		t.Fatal("pause speech did not trip")
	}
	if req.Source.DuringArm {
		t.Fatal("trip after the arm window reported DuringArm")
	}
	if req.Source.OnsetSamples != 3*retainChunk || !req.Source.PreRollBounded || req.Source.PreRollRoom != 5*retainChunk {
		t.Fatalf("onset evidence = %+v", req.Source)
	}

	p := &Pipeline{Capture: capture, STT: &fakeSTT{}, CapturePreRoll: 300 * time.Millisecond}
	kept := p.retainInterruptedCapture(req, 0, false)
	if kept < 600*time.Millisecond || kept > 800*time.Millisecond {
		t.Fatalf("kept %v, want onset span 300ms + pre-roll 300ms + small lag", kept)
	}
	for range 7 {
		capture.ring.Write(filled(retainChunk, speech))
	}
	session, generation, err := p.startCaptureSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer p.finishCaptureSession(session, generation, false)

	got := capture.ring.Read(capture.ring.Available())
	counts := map[float32]int{}
	for _, s := range got {
		counts[s]++
	}
	if counts[echo] != 0 {
		t.Fatalf("next listen kept %d samples of the reply's own sound", counts[echo])
	}
	if counts[speech] != audio.SampleRate {
		t.Fatalf("next listen kept %d speech samples, want all %d", counts[speech], audio.SampleRate)
	}
	if d := audio.SamplesDuration(len(got)); d < 1300*time.Millisecond || d > 1500*time.Millisecond {
		t.Fatalf("next listen holds %v, want about 1s of speech plus 300ms pre-roll", d)
	}
}

func TestInterruptKeepBoundsPreRollAndOnsetSpan(t *testing.T) {
	now := time.Now()
	at := now.Add(-50 * time.Millisecond)
	cases := []struct {
		name   string
		source interruptSourceEvidence
		want   time.Duration
	}{
		{"during playback keeps full pre-roll",
			interruptSourceEvidence{OnsetSamples: 8000}, 500*time.Millisecond + 300*time.Millisecond + 50*time.Millisecond},
		{"pause pre-roll stops at playback end plus tail guard",
			interruptSourceEvidence{OnsetSamples: 8000, PreRollBounded: true, PreRollRoom: 1600}, 500*time.Millisecond + 100*time.Millisecond + 50*time.Millisecond},
		{"pause onset right at the guard keeps the minimal pre-roll",
			interruptSourceEvidence{OnsetSamples: 8000, PreRollBounded: true}, 500*time.Millisecond + bargeInMinPreRoll + 50*time.Millisecond},
		{"onset span is bounded",
			interruptSourceEvidence{OnsetSamples: 20 * audio.SampleRate}, bargeInOnsetMaxKeep + 300*time.Millisecond + 50*time.Millisecond},
		{"lag runs from the qualifying callback when known",
			interruptSourceEvidence{OnsetSamples: 8000, CallbackSpans: []audio.CaptureSpan{{CallbackAt: now.Add(-200 * time.Millisecond)}}},
			500*time.Millisecond + 300*time.Millisecond + 200*time.Millisecond},
	}
	for _, tc := range cases {
		got := interruptKeep(interruptRequest{At: at, Source: tc.source}, 300*time.Millisecond, now)
		if got != tc.want {
			t.Errorf("%s: keep = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRetainDuringArmDoesNotTrimToOnset(t *testing.T) {
	capture := newBufferedCapture()
	capture.ring.Write(filled(10*audio.SampleRate, 0.2))
	p := &Pipeline{Capture: capture, CapturePreRoll: 300 * time.Millisecond}
	p.retainInterruptedCapture(interruptRequest{Source: interruptSourceEvidence{DuringArm: true, OnsetSamples: retainChunk}}, 600*time.Millisecond, false)
	if !p.keepCapture.Load() {
		t.Fatal("during-arm interruption must keep capture")
	}
	if got := capture.ring.Available(); got != 10*audio.SampleRate {
		t.Fatalf("during-arm path trimmed a ring it never trimmed before: %d samples left", got)
	}
}

// A yielded completion session owns the unread capture; trimming it under
// that owner is left alone, as for a key stop.
func TestRetainOutsideArmLeavesOwnedCapture(t *testing.T) {
	capture := newBufferedCapture()
	capture.ring.Write(filled(10*audio.SampleRate, 0.2))
	p := &Pipeline{Capture: capture}
	if kept := p.retainInterruptedCapture(interruptRequest{At: time.Now(), Source: interruptSourceEvidence{OnsetSamples: retainChunk}}, 0, true); kept != 0 {
		t.Fatalf("kept = %v under a capture owner, want no trim", kept)
	}
	if !p.keepCapture.Load() || capture.ring.Available() != 10*audio.SampleRate {
		t.Fatal("owned capture was trimmed or not kept")
	}
}

// Speech that starts while the reply plays is interrupting speech; its
// pre-roll is not bounded by a pause.
func TestInterruptOnsetDuringPlaybackIsNotPauseBounded(t *testing.T) {
	capture := newFakeCapture()
	playing := &alwaysPlaying{}
	playing.playing.Store(true)
	c := newTestController(capture, &fakeVAD{}, playing, 3)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out := c.watch(ctx, armedNow())
	for range 3 {
		capture.Publish(filled(retainChunk, 0.9))
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case req := <-out:
		if req.Source.PreRollBounded || req.Source.OnsetSamples != 3*retainChunk {
			t.Fatalf("onset evidence = %+v", req.Source)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("speech over playback did not trip")
	}
}

func TestBargeInDecisionLogsKeptSpan(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	traceInterrupt(interruptRequest{Diagnostic: interruptDiagnostic{SpeakerGate: "enrolled", KeptMS: 1300}}, events.ResponseEnvelope{})
	if !strings.Contains(buf.String(), `"kept_ms":1300`) {
		t.Fatalf("barge_in_decision = %q, want kept_ms", buf.String())
	}
}

// Speech heard in a pause that never tripped (a near-miss) keeps only that
// speech run, not the reply audio still unread in the ring.
func TestNearMissKeepsOnlyThePauseSpeech(t *testing.T) {
	const echo, quiet, speech = float32(0.2), float32(0), float32(0.9)
	capture := newBufferedCapture()
	c := newTestController(capture, &fakeVAD{}, &alwaysPlaying{}, 1000)
	ctx, cancel := context.WithCancel(t.Context())
	watch := c.watchWithDone(ctx, armedNow())

	capture.ring.Write(filled(25*audio.SampleRate, echo))
	publish := func(v float32) {
		chunk := filled(retainChunk, v)
		capture.ring.Write(chunk)
		capture.Publish(chunk)
		time.Sleep(3 * time.Millisecond)
	}
	for range 5 {
		publish(quiet)
	}
	for range 10 {
		publish(speech)
	}
	time.Sleep(20 * time.Millisecond)
	cancel()
	<-watch.done
	if !c.sawPauseSpeechWithin(bargeInNearMissWindow) {
		t.Fatal("pause speech was not recorded")
	}
	p := &Pipeline{Capture: capture, CapturePreRoll: 300 * time.Millisecond}
	if kept := p.retainPauseSpeech(c, &turnMetrics{}, false); kept <= 0 {
		t.Fatalf("kept %v", kept)
	}
	if !p.keepCapture.Load() || p.echoRisk.Load() != echoRiskKept {
		t.Fatal("near-miss speech not kept for the next listen or not marked as echo risk")
	}
	counts := map[float32]int{}
	for _, v := range capture.ring.Read(capture.ring.Available()) {
		counts[v]++
	}
	if counts[echo] != 0 || counts[speech] != audio.SampleRate || counts[quiet] == 0 {
		t.Fatalf("kept echo=%d speech=%d quiet=%d; want only pre-roll and all 1s of speech", counts[echo], counts[speech], counts[quiet])
	}
}

// Without onset evidence, near-miss retention cuts at the last playback end
// plus the tail guard, as a key stop does.
func TestNearMissWithoutOnsetCutsAtPlaybackEnd(t *testing.T) {
	capture := &keepingCapture{}
	p := &Pipeline{Capture: capture}
	ended := time.Now().Add(-time.Second)
	kept := p.retainPauseSpeech(&interruptController{}, &turnMetrics{playbackComplete: ended}, false)
	want := time.Second - bargeInPauseTailGuardDefault
	if len(capture.kept) != 1 || capture.kept[0] < want || capture.kept[0] > want+100*time.Millisecond || kept != capture.kept[0] {
		t.Fatalf("kept %v (%v), want about %v", capture.kept, kept, want)
	}
}

// A short gap between words does not move the onset to the second word;
// a longer silence starts a new run.
func TestInterruptOnsetSurvivesAWordGap(t *testing.T) {
	for _, tc := range []struct {
		gap  int
		want int
	}{{1, 3 + 1 + 5}, {5, 5}} {
		capture := newFakeCapture()
		playing := &alwaysPlaying{}
		playing.playing.Store(true)
		c := newTestController(capture, &fakeVAD{}, playing, 5)
		ctx, cancel := context.WithCancel(t.Context())
		out := c.watch(ctx, armedNow())
		publish := func(v float32, n int) {
			for range n {
				capture.Publish(filled(retainChunk, v))
				time.Sleep(3 * time.Millisecond)
			}
		}
		publish(0.9, 3)
		publish(0, tc.gap)
		publish(0.9, 5)
		select {
		case req := <-out:
			if req.Source.OnsetSamples != tc.want*retainChunk {
				t.Errorf("gap of %d chunks: onset span %d chunks, want %d", tc.gap, req.Source.OnsetSamples/retainChunk, tc.want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("gap of %d chunks: no trip", tc.gap)
		}
		cancel()
	}
}

type droppingFrameCapture struct {
	*fakeCapture
	frames chan audio.Frame
}

func (c *droppingFrameCapture) SubscribeFrames(int) (int, <-chan audio.Frame) { return 1, c.frames }
func (c *droppingFrameCapture) Unsubscribe(int)                               {}

// Frames the watcher's subscription dropped are still in the ring; the onset
// span counts them.
func TestInterruptOnsetCountsDroppedSubscriptionFrames(t *testing.T) {
	capture := &droppingFrameCapture{fakeCapture: newFakeCapture(), frames: make(chan audio.Frame, 8)}
	playing := &alwaysPlaying{}
	playing.playing.Store(true)
	c := newTestController(capture, &fakeVAD{}, playing, 3)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out := c.watch(ctx, armedNow())
	for i := range 3 {
		frame := audio.Frame{Samples: filled(retainChunk, 0.9)}
		if i == 1 {
			frame.CaptureGap.SubscriptionDroppedSamples = retainChunk
		}
		capture.frames <- frame
	}
	select {
	case req := <-out:
		if req.Source.OnsetSamples != 4*retainChunk {
			t.Fatalf("onset span %d samples, want %d including the dropped frame", req.Source.OnsetSamples, 4*retainChunk)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no trip")
	}
}

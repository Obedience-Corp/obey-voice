package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// stopReplyWithKey speaks one sentence, stops it with a key while it plays,
// waits, and lets the reply finish. It returns when the stop was asked for.
func stopReplyWithKey(t *testing.T, p *Pipeline, engine *stopGenerationEngine, metrics *turnMetrics, wait time.Duration) time.Time {
	t.Helper()
	release := engine.HoldPlayback()
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx = audio.BindPlaybackContext(ctx, engine)
	speaking := signalOn[events.SpeakingStarted](p.Events)
	reply := newReplyStream(t, ctx)
	finished := runReply(p, ctx, reply.stream(), metrics)
	reply.send("The first sentence is long enough to stand on its own.\n\n")
	waitFor(t, ctx, speaking, "first sentence was not spoken")
	stopped := time.Now()
	p.StopPlaybackFrom(StopSource{Name: StopSourceKeystroke, KeyRunes: 1})
	time.Sleep(wait)
	reply.finish()
	if result := awaitReply(t, ctx, finished); result.err != nil || !result.interrupted {
		t.Fatalf("interrupted=%v err=%v", result.interrupted, result.err)
	}
	return stopped
}

// A reply stopped with a key was not interrupted by speech. What the
// microphone holds from before the stop is the reply's own sound, and the
// next listen must not transcribe it as the user's words.
func TestKeyStoppedReplyIsNotHeardByTheNextListen(t *testing.T) {
	p, engine, metrics := newStopTestPipeline(t, &fakeTTS{})
	capture := newBufferedCapture()
	p.Capture, p.STT = capture, &fakeSTT{}
	capture.ring.Write(make([]float32, audio.SampleRate))

	stopReplyWithKey(t, p, engine, metrics, 0)
	// Every caller keeps the buffer after an interrupted reply.
	p.keepCapture.Store(true)
	session, generation, err := p.startCaptureSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer p.finishCaptureSession(session, generation, false)
	if n := capture.ring.Available(); n != 0 {
		t.Fatalf("the next listen starts with %d samples of the stopped reply", n)
	}
}

// Someone who stops a reply and then speaks is heard from after the stop.
func TestKeyStopKeepsWhatWasSaidAfterIt(t *testing.T) {
	p, engine, metrics := newStopTestPipeline(t, &fakeTTS{})
	capture := &keepingCapture{}
	p.Capture, p.BargeInTailGuard = capture, time.Millisecond

	stopped := stopReplyWithKey(t, p, engine, metrics, 40*time.Millisecond)
	since := time.Since(stopped)
	if len(capture.kept) != 1 || capture.kept[0] <= 0 || capture.kept[0] > since {
		t.Fatalf("kept %v, want one trim to the audio since the stop (%v ago)", capture.kept, since)
	}
	if n := capture.resets.Load(); n != 0 {
		t.Fatalf("capture was reset %d times", n)
	}
}

// A reply that ran to its end keeps its buffer for the caller to trim.
func TestUnstoppedReplyLeavesTheBufferAlone(t *testing.T) {
	p, engine, metrics := newStopTestPipeline(t, &fakeTTS{})
	capture := &keepingCapture{}
	p.Capture = capture
	ctx := audio.BindPlaybackContext(t.Context(), engine)
	if _, interrupted, err := p.streamResponse(ctx, nil, scriptedStream(ctx, []string{"A reply that is heard."}, nil), false, metrics, p.newTurnConductor(metrics), nil); err != nil || interrupted {
		t.Fatalf("interrupted=%v err=%v", interrupted, err)
	}
	if len(capture.kept) != 0 {
		t.Fatalf("an unstopped reply trimmed the buffer: %v", capture.kept)
	}
}

// A reply stopped before any of it played put no sound in the buffer.
func TestReplyStoppedBeforeItPlayedLeavesTheBufferAlone(t *testing.T) {
	p, engine, metrics := newStopTestPipeline(t, &fakeTTS{})
	capture := &keepingCapture{}
	p.Capture = capture
	ctx := audio.BindPlaybackContext(t.Context(), engine)
	p.StopPlaybackFrom(StopSource{Name: "talk_key"})
	if _, interrupted, err := p.streamResponse(ctx, nil, scriptedStream(ctx, []string{"A reply nobody hears."}, nil), false, metrics, p.newTurnConductor(metrics), nil); err != nil || !interrupted {
		t.Fatalf("interrupted=%v err=%v", interrupted, err)
	}
	if len(capture.kept) != 0 {
		t.Fatalf("a reply that never played trimmed the buffer: %v", capture.kept)
	}
}

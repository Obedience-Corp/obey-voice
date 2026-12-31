package pipeline

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
)

const wordCheckReply = "The old lighthouse was built on the north side of the island because the harbor there freezes last. " +
	"Every winter the keeper carried oil up two hundred steps, and in the spring he painted the railings again."

func TestCompareWithReply(t *testing.T) {
	cases := []struct {
		name, heard string
		fresh       int
		clear       bool
	}{
		{"the reply's own words", "side of the island because the harbor there freezes last", 0, false},
		{"misheard and respelled words", "because the harbour their freezes last every winter the keepers carried oil", 0, false},
		{"numbers written differently", "the keeper carried oil up 200 steps and in the spring", 0, false},
		{"first word cut in half", "land because the harbor there freezes last", 0, false},
		{"last word cut in half", "in the spring he painted the rowdy", 1, false},
		{"nothing recognized", "", 0, false},
		{"someone talks over it", "every winter the keeper hold on a second carried oil up", 4, true},
		{"one word over it", "every winter the keeper stop carried oil up", 1, false},
		{"only the user is heard", "wait stop", 2, true},
		{"only one word is heard", "stop", 1, false},
		{"common words the reply also used", "hold on a second there", 5, true},
		{"a short sentence of the reply", "sure", 0, false},
	}
	spoken := [][]string{normalizeWords("Sure."), normalizeWords(wordCheckReply)}
	for _, tc := range cases {
		got := compareWithReply(normalizeWords(tc.heard), spoken)
		if len(got.fresh) != tc.fresh || got.clear != tc.clear {
			t.Errorf("%s: new words %q clear=%v, want %d clear=%v", tc.name, got.fresh, got.clear, tc.fresh, tc.clear)
		}
	}
	if got := compareWithReply([]string{"wait", "stop"}, nil); !got.clear {
		t.Error("words heard with nothing spoken must be new")
	}
}

// wordCheckRun drives an enrolled_only watcher with sustained speech whose
// speaker verdict always matches, as a persona with the user's own voice does.
type wordCheckRun struct {
	capture *fakeCapture
	out     <-chan interruptRequest
	done    <-chan struct{}
	cancel  context.CancelFunc
	decodes atomic.Int32
}

func startWordCheck(t *testing.T, words *replyWords) *wordCheckRun {
	t.Helper()
	run := &wordCheckRun{capture: newFakeCapture()}
	playing := &alwaysPlaying{}
	playing.playing.Store(true)
	c := newTestController(run.capture, &fakeVAD{}, playing, 1)
	started := time.Now().Add(-5 * time.Second)
	c.notePlaybackStart(started)
	c.speakerVerdict = func() SpeakerVerdict {
		return SpeakerVerdict{Healthy: true, HasVerdict: true, Enrolled: true, At: time.Now(), WindowStart: started.Add(time.Second)}
	}
	if words != nil {
		decode := words.decode
		words.decode = func(ctx context.Context, samples []float32) (string, error) {
			run.decodes.Add(1)
			return decode(ctx, samples)
		}
		if words.spoken == nil {
			words.spoken = func(time.Time) [][]string { return [][]string{normalizeWords(wordCheckReply)} }
		}
	}
	c.words = words
	ctx, cancel := context.WithCancel(t.Context())
	run.cancel = cancel
	watch := c.watchWithDone(ctx, armedNow())
	run.out, run.done = watch.requests, watch.done
	t.Cleanup(func() { cancel(); <-watch.done })
	return run
}

// speak publishes speech until a request arrives or enough checks have run.
func (r *wordCheckRun) speak(t *testing.T, checks int32) (interruptRequest, bool) {
	t.Helper()
	chunk := make([]float32, audio.SampleRate/10)
	for i := range chunk {
		chunk[i] = 0.9
	}
	deadline := time.After(5 * time.Second)
	for r.decodes.Load() < checks {
		r.capture.Publish(chunk)
		select {
		case req := <-r.out:
			return req, true
		case <-deadline:
			t.Fatalf("only %d checks ran", r.decodes.Load())
		case <-time.After(2 * time.Millisecond):
		}
	}
	select {
	case req := <-r.out:
		return req, true
	case <-time.After(50 * time.Millisecond):
		return interruptRequest{}, false
	}
}

func hears(texts ...string) *replyWords {
	var call atomic.Int32
	return &replyWords{decode: func(context.Context, []float32) (string, error) {
		return texts[min(int(call.Add(1)), len(texts))-1], nil
	}}
}

func TestWordCheckKeepsReplyThatOnlyHearsItself(t *testing.T) {
	run := startWordCheck(t, hears("the north side of the island because the harbor", "the keeper carried oil up 200 steps"))
	if req, stopped := run.speak(t, 5); stopped {
		t.Fatalf("the reply stopped on its own words: %+v", req.Diagnostic)
	}
}

func TestWordCheckStopsForNewWords(t *testing.T) {
	run := startWordCheck(t, hears("the north side of the island", "north side hold on a second of the island"))
	req, stopped := run.speak(t, 4)
	if !stopped || req.Diagnostic.WordGate != wordGateNew || req.Diagnostic.SpeakerGate != "enrolled" {
		t.Fatalf("stopped=%v diagnostic=%+v, want a stop for new words", stopped, req.Diagnostic)
	}
	if req.echoRisk() != echoRiskNewWords {
		t.Fatalf("echo risk = %d, want new words", req.echoRisk())
	}
}

func TestWordCheckConfirmsASingleWordTwice(t *testing.T) {
	once := startWordCheck(t, hears("the north side stop of the island", "the north side of the island"))
	if req, stopped := once.speak(t, 5); stopped {
		t.Fatalf("one misheard word stopped the reply: %+v", req.Diagnostic)
	}
	twice := startWordCheck(t, hears("the north side stop of the island"))
	if _, stopped := twice.speak(t, 3); !stopped {
		t.Fatal("a word heard in two checks did not stop the reply")
	}
}

// The user says one word and goes quiet: no speech admits a second check, so
// the first must schedule it.
func TestWordCheckConfirmsAWordFollowedBySilence(t *testing.T) {
	run := startWordCheck(t, hears("the north side stop"))
	if _, stopped := run.speak(t, 1); stopped {
		t.Fatal("stopped on an unconfirmed word")
	}
	silence := make([]float32, audio.SampleRate/10)
	deadline := time.After(5 * time.Second)
	for {
		run.capture.Publish(silence)
		select {
		case <-run.out:
			return
		case <-deadline:
			t.Fatal("the word was never confirmed")
		case <-time.After(2 * time.Millisecond):
		}
	}
}

func TestWordCheckFailureFallsBackToTheSpeakerVerdict(t *testing.T) {
	run := startWordCheck(t, &replyWords{decode: func(context.Context, []float32) (string, error) {
		return "", errors.New("recognizer failed")
	}})
	req, stopped := run.speak(t, 2)
	if !stopped || req.Diagnostic.WordGate != wordGateError || req.echoRisk() != echoRiskBargeIn {
		t.Fatalf("stopped=%v diagnostic=%+v, want the previous behavior", stopped, req.Diagnostic)
	}
}

func TestWordCheckTimeoutFallsBackToTheSpeakerVerdict(t *testing.T) {
	w := newWordCheck(hears(""))
	w.running, w.started = true, time.Now().Add(-2*wordCheckTimeout)
	if !w.overdue() {
		t.Fatal("a recognition past the limit is not overdue")
	}
}

// The reply finishes while the user's words are still being recognized.
func TestWordCheckReportsWhenTheReplyEndsDuringACheck(t *testing.T) {
	for _, tc := range []struct {
		heard string
		stops bool
	}{{"hold on a second", true}, {"the north side of the island", false}} {
		release := make(chan struct{})
		run := startWordCheck(t, &replyWords{decode: func(context.Context, []float32) (string, error) {
			<-release
			return tc.heard, nil
		}})
		run.speak(t, 1)
		run.cancel()
		close(release)
		<-run.done
		select {
		case <-run.out:
			if !tc.stops {
				t.Errorf("%q: the reply's own words were reported", tc.heard)
			}
		default:
			if tc.stops {
				t.Errorf("%q: the user's words were lost", tc.heard)
			}
		}
	}
}

type decodingSTT struct {
	fakeSTT
	heard   string
	decodes atomic.Int32
}

func (s *decodingSTT) DecodeSegment(context.Context, []float32) (string, error) {
	s.decodes.Add(1)
	return s.heard, nil
}

// Through a real turn, with a persona whose voice always passes for the user:
// its own sentence keeps playing and other words stop it.
func TestRunTurnStopsOnNewWordsOnly(t *testing.T) {
	for _, tc := range []struct {
		name, heard string
		stops       bool
	}{
		{"its own words", "the keeper carried oil up two hundred steps", false},
		{"new words", "hold on a second", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			player := newFakePlayer(5 * time.Second)
			defer player.Close()
			capture := newFakeCapture()
			recognizer := &decodingSTT{fakeSTT: fakeSTT{text: "hello"}, heard: tc.heard}
			p := &Pipeline{
				STT:        recognizer,
				Brain:      &fakeBrain{chunks: []string{"Every winter the keeper carried oil up two hundred steps."}},
				TTS:        &fakeTTS{delay: time.Millisecond},
				Player:     player,
				Capture:    capture,
				VAD:        &fakeVAD{},
				BargeInVAD: &fakeVAD{},
				Events:     events.NewBus(),
				BargeInSpeakerVerdict: func() SpeakerVerdict {
					return SpeakerVerdict{Healthy: true, HasVerdict: true, Enrolled: true, At: time.Now(), WindowStart: time.Now()}
				},
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := p.RunTurn(ctx)
				done <- err
			}()
			select {
			case <-player.StartedSignal():
			case <-time.After(5 * time.Second):
				t.Fatal("playback never started")
			}
			base := player.StopCount()
			chunk := make([]float32, audio.SampleRate/10)
			for i := range chunk {
				chunk[i] = 0.9
			}
			stopped := false
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) && !stopped && recognizer.decodes.Load() < 5 {
				capture.Publish(chunk)
				time.Sleep(5 * time.Millisecond)
				stopped = player.StopCount() > base
			}
			if recognizer.decodes.Load() == 0 {
				t.Fatal("the words were never checked")
			}
			if stopped != tc.stops {
				t.Errorf("reply stopped = %v, want %v", stopped, tc.stops)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("turn did not finish")
			}
		})
	}
}

func TestReplyWordCheckNeedsEnrolledOnlyAndADecoder(t *testing.T) {
	verdict := func() SpeakerVerdict { return SpeakerVerdict{} }
	for _, tc := range []struct {
		name string
		p    *Pipeline
		want bool
	}{
		{"enrolled only", &Pipeline{STT: &decodingSTT{}, BargeInSpeakerVerdict: verdict}, true},
		{"anyone", &Pipeline{STT: &decodingSTT{}}, false},
		{"streaming recognizer", &Pipeline{STT: &fakeSTT{}, BargeInSpeakerVerdict: verdict}, false},
		{"no recognizer", &Pipeline{BargeInSpeakerVerdict: verdict}, false},
	} {
		if got := tc.p.replyWordCheck() != nil; got != tc.want {
			t.Errorf("%s: word check = %v, want %v", tc.name, got, tc.want)
		}
	}
	var _ stt.SegmentDecoder = (*decodingSTT)(nil)
}

func TestEchoFilterKeepsOneConfirmedWord(t *testing.T) {
	p := &Pipeline{}
	now := time.Now()
	p.noteSpoken(wordCheckReply, now)
	heard := "the north side of the island stop"
	if got := p.filterEchoTranscript(heard, now, echoRiskNewWords); got != "stop" {
		t.Errorf("confirmed interruption kept %q, want stop", got)
	}
	if got := p.filterEchoTranscript(heard, now, echoRiskBargeIn); got != "" {
		t.Errorf("unconfirmed interruption kept %q, want nothing", got)
	}
}

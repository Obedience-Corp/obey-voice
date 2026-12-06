package pipeline

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func TestSpeakerDecisionRequiresWindowAfterPlaybackStart(t *testing.T) {
	played := time.Now().Add(-3 * time.Second)
	fresh := SpeakerVerdict{Healthy: true, HasVerdict: true, Enrolled: true, At: time.Now()}
	cases := []struct {
		name    string
		start   time.Time
		window  time.Time
		allowed bool
		gate    string
		offset  int64
	}{
		{"window after playback start", played, played.Add(1500 * time.Millisecond), true, "enrolled", 1500},
		{"window just before playback start", played, played.Add(-time.Millisecond), false, "before_playback", -1},
		{"window from the user's question", played, played.Add(-2 * time.Second), false, "before_playback", -2000},
		{"no window start", played, time.Time{}, false, "before_playback", 0},
		{"no playback yet", time.Time{}, played, false, "before_playback", 0},
	}
	for _, tc := range cases {
		c := &interruptController{verdictMaxAge: time.Second}
		v := fresh
		v.WindowStart = tc.window
		c.speakerVerdict = func() SpeakerVerdict { return v }
		if !tc.start.IsZero() {
			c.notePlaybackStart(tc.start)
		}
		allowed, gate, offset := c.speakerDecision()
		if allowed != tc.allowed || gate != tc.gate {
			t.Errorf("%s: decision = %v %q, want %v %q", tc.name, allowed, gate, tc.allowed, tc.gate)
		}
		if tc.offset != 0 && (offset == nil || *offset != tc.offset) {
			t.Errorf("%s: offset = %v, want %d", tc.name, offset, tc.offset)
		}
	}
	anyone := &interruptController{}
	if allowed, gate, offset := anyone.speakerDecision(); !allowed || gate != "not_configured" || offset != nil {
		t.Fatalf("anyone mode decision = %v %q %v, want unchanged", allowed, gate, offset)
	}
}

func TestNotePlaybackStartKeepsTheFirstPlayback(t *testing.T) {
	c := &interruptController{}
	first := time.Now().Add(-time.Minute)
	c.notePlaybackStart(first)
	c.notePlaybackStart(time.Now())
	if got := c.playbackStart.Load(); got != first.UnixNano() {
		t.Fatalf("playback start moved to a later sentence: %v", time.Unix(0, got))
	}
	var nilController *interruptController
	nilController.notePlaybackStart(time.Now())
}

// Through a real turn: the reply's playback start reaches the gate, so a
// verdict from a window that began during the reply admits the interruption
// and one from before the reply (the user's own question) does not.
func TestRunTurnEnrolledOnlyGatesOnPlaybackStart(t *testing.T) {
	for _, windowAfter := range []bool{true, false} {
		name := "window before the reply"
		if windowAfter {
			name = "window during the reply"
		}
		t.Run(name, func(t *testing.T) {
			player := newFakePlayer(5 * time.Second)
			defer player.Close()
			capture := newFakeCapture()
			question := time.Now()
			var gates atomic.Value
			bus := events.NewBus()
			p := &Pipeline{
				STT:        &fakeSTT{text: "hello"},
				Brain:      &fakeBrain{chunks: []string{strings.Join(standaloneSentences[:2], " ")}},
				TTS:        &fakeTTS{delay: time.Millisecond},
				Player:     player,
				Capture:    capture,
				VAD:        &fakeVAD{},
				BargeInVAD: &fakeVAD{},
				Events:     bus,
				BargeInSpeakerVerdict: func() SpeakerVerdict {
					v := SpeakerVerdict{Healthy: true, HasVerdict: true, Enrolled: true, At: time.Now(), WindowStart: question}
					if windowAfter {
						v.WindowStart = time.Now()
					}
					gates.Store(v)
					return v
				},
				BargeInSpeakerVerdictMaxAge: time.Second,
			}
			ctx, cancel := context.WithCancel(context.Background())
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
			// RunTurn stops any earlier playback on entry; count from here.
			base := player.StopCount()
			time.Sleep(bargeInArmDelay + 80*time.Millisecond)
			for range bargeInMinSpeechChunks + 2 {
				capture.Publish([]float32{0.9, 0.9, 0.9})
				time.Sleep(30 * time.Millisecond)
			}
			stopped := false
			for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if player.StopCount() > base {
					stopped = true
					break
				}
			}
			if gates.Load() == nil {
				t.Fatal("speaker verdict was never consulted")
			}
			if stopped != windowAfter {
				t.Fatalf("reply stopped = %v, want %v", stopped, windowAfter)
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

// Speech inside the arm fence latches startup qualification. In enrolled_only
// the first verdict window of the reply has not landed yet, so the trip waits
// until a verdict from inside the reply arrives, and then still takes the
// during-arm path (its bounded startup keep).
func TestStartupQualifiedTripWaitsForAVerdictFromTheReply(t *testing.T) {
	capture := newFakeCapture()
	playing := &alwaysPlaying{}
	playing.playing.Store(true)
	played := time.Now()
	var landed atomic.Bool
	c := newTestController(capture, &fakeVAD{}, playing, bargeInMinSpeechChunks)
	c.verdictMaxAge = time.Second
	c.notePlaybackStart(played)
	c.speakerVerdict = func() SpeakerVerdict {
		v := SpeakerVerdict{Healthy: true, HasVerdict: true, Enrolled: true, At: time.Now(), WindowStart: played.Add(-time.Second)}
		if landed.Load() {
			v.WindowStart = played.Add(100 * time.Millisecond)
		}
		return v
	}
	var armAt atomic.Int64
	armAt.Store(time.Now().Add(150 * time.Millisecond).UnixNano())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out := c.watch(ctx, &armAt)

	for range bargeInStartupMinChunks {
		capture.Publish([]float32{0.9, 0.9})
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	capture.Publish([]float32{0})
	select {
	case <-out:
		t.Fatal("startup speech tripped on a verdict from before the reply")
	case <-time.After(100 * time.Millisecond):
	}

	landed.Store(true)
	capture.Publish([]float32{0})
	select {
	case req := <-out:
		if !req.Source.DuringArm || req.Diagnostic.SpeakerGate != "enrolled" || req.Diagnostic.VerdictWindowMS == nil || *req.Diagnostic.VerdictWindowMS != 100 {
			t.Fatalf("late startup trip = %+v / %+v", req.Source, req.Diagnostic)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("startup speech never tripped once a verdict from the reply landed")
	}
}

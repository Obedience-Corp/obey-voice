package pipeline

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// filePlayingBrain asks for files with play_audio, then replies.
type filePlayingBrain struct {
	fakeBrain
	paths []string
	mu    sync.Mutex
	told  []string
}

func (b *filePlayingBrain) ThinkStream(ctx context.Context, input string, opts brain.StreamOptions) (*brain.Stream, error) {
	for _, path := range b.paths {
		text, err := opts.AudioPlayer.Queue(ctx, path)
		if err != nil {
			text = "error: " + err.Error()
		}
		b.mu.Lock()
		b.told = append(b.told, text)
		b.mu.Unlock()
	}
	return b.fakeBrain.ThinkStream(ctx, input, opts)
}

type spokenOrder struct {
	mu     sync.Mutex
	texts  []string
	errors []string
}

func (s *spokenOrder) subscribe(bus *events.Bus) {
	events.Subscribe(bus, func(e events.SpeakingStarted) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.texts = append(s.texts, e.Text)
	})
	events.Subscribe(bus, func(e events.Error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.errors = append(s.errors, e.Message)
	})
}

func (s *spokenOrder) started() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.texts...)
}

func soundFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := audio.WriteWAVFloat32(path, 8000, make([]float32, 4000)); err != nil {
		t.Fatal(err)
	}
	return path
}

func fileTurn(t *testing.T, player *fakePlayer, chunks []string, paths ...string) (*Pipeline, *filePlayingBrain, *spokenOrder, *fakeCapture) {
	t.Helper()
	t.Cleanup(func() { player.Close() })
	b := &filePlayingBrain{fakeBrain: fakeBrain{chunks: chunks}, paths: paths}
	order, bus, capture := &spokenOrder{}, events.NewBus(), newFakeCapture()
	order.subscribe(bus)
	return &Pipeline{
		STT: &fakeSTT{text: "play it"}, Brain: b, TTS: &fakeTTS{delay: time.Millisecond}, Player: player,
		Capture: capture, VAD: &fakeVAD{}, BargeInVAD: &fakeVAD{}, Events: bus,
	}, b, order, capture
}

func TestFilesPlayInOrderAfterTheReply(t *testing.T) {
	p, b, order, _ := fileTurn(t, newFakePlayer(20*time.Millisecond), []string{"Here is the mix you asked for."}, soundFile(t, "one.wav"), soundFile(t, "two.wav"))
	if _, err := p.RunTurn(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"Here is the mix you asked for.", "Playing one.wav", "Playing two.wav"}
	if got := order.started(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("heard %q, want %q", got, want)
	}
	if !strings.HasPrefix(b.told[0], "Queued: one.wav") {
		t.Fatalf("the model was told %q", b.told[0])
	}
}

func TestAFilePlaysWhenNothingIsSaid(t *testing.T) {
	p, _, order, _ := fileTurn(t, newFakePlayer(20*time.Millisecond), nil, soundFile(t, "one.wav"))
	_, _ = p.RunTurn(t.Context())
	if got := order.started(); len(got) != 1 || got[0] != "Playing one.wav" {
		t.Fatalf("heard %q", got)
	}
}

func TestTalkingStopsAFileAndTheOnesAfterIt(t *testing.T) {
	player := newFakePlayer(30 * time.Second)
	p, _, order, capture := fileTurn(t, player, nil, soundFile(t, "one.wav"), soundFile(t, "two.wav"))
	done := make(chan struct{})
	go func() { defer close(done); _, _ = p.RunTurn(t.Context()) }()
	select {
	case <-player.StartedSignal():
	case <-time.After(5 * time.Second):
		t.Fatal("the file never started")
	}
	deadline := time.After(5 * time.Second)
	for {
		capture.Publish([]float32{0.9, 0.9, 0.9})
		select {
		case <-done:
			if got := order.started(); len(got) != 1 {
				t.Fatalf("heard %q after the interruption", got)
			}
			return
		case <-deadline:
			t.Fatal("talking did not stop the file")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestStopEndsAFile(t *testing.T) {
	player := newFakePlayer(30 * time.Second)
	p, _, order, _ := fileTurn(t, player, nil, soundFile(t, "one.wav"), soundFile(t, "two.wav"))
	done := make(chan struct{})
	go func() { defer close(done); _, _ = p.RunTurn(t.Context()) }()
	select {
	case <-player.StartedSignal():
	case <-time.After(5 * time.Second):
		t.Fatal("the file never started")
	}
	p.StopPlaybackFrom(StopSource{Name: StopSourceKeystroke})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn went on after the stop")
	}
	if got := order.started(); len(got) != 1 {
		t.Fatalf("heard %q after the stop", got)
	}
}

func TestFilesAreRefusedWithoutSoundOrAFile(t *testing.T) {
	p, b, order, _ := fileTurn(t, newFakePlayer(20*time.Millisecond), []string{"I could not find it."}, filepath.Join(t.TempDir(), "gone.wav"))
	if _, err := p.RunTurn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.told[0], "no file at") || len(order.started()) != 1 {
		t.Fatalf("told %q, heard %q", b.told, order.started())
	}
	muted := turnAudioPlayer{p: &Pipeline{}, metrics: newTurnMetrics()}
	if _, err := muted.Queue(t.Context(), soundFile(t, "one.wav")); err == nil || !strings.Contains(err.Error(), "no sound on") {
		t.Fatalf("no speaker: %v", err)
	}
	if (&Pipeline{}).turnAudio(nil, true) != nil || p.turnAudio(nil, false) != nil {
		t.Fatal("offered where nothing can be played")
	}
}

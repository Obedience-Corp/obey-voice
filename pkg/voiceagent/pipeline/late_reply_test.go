package pipeline

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
)

const lateAnswer = "It rained all morning. The garden loved it."

func loadingHarness(t *testing.T) (*personaControlHarness, *loadingTTS) {
	h := newPersonaControlHarness(t)
	voice := &loadingTTS{over: make(chan struct{})}
	h.p.ReplaceTTS(voice, nil)
	return h, voice
}

func (h *personaControlHarness) idle() {
	h.t.Helper()
	if !h.p.BackgroundPending() {
		return
	}
	if err := h.p.RunBackgroundTurn(h.t.Context()); err != nil {
		h.t.Fatal(err)
	}
}

func TestAReplyBeforeItsVoiceIsSpokenOnceTheVoiceIsThere(t *testing.T) {
	for name, voiceTurn := range map[string]bool{"typed": false, "spoken": true} {
		t.Run(name, func(t *testing.T) {
			h, voice := loadingHarness(t)
			shown := 0
			events.Subscribe(h.p.Events, func(events.ResponseReady) { shown++ })
			for _, answer := range []string{"This one is overtaken.", lateAnswer} {
				if r := h.turn(voiceTurn, "How was the weather?", replies(said(answer))); r.err != nil {
					t.Fatal(r.err)
				}
			}
			if h.p.BackgroundPending() || len(voice.Texts()) != 0 {
				t.Fatalf("while loading: pending %v, spoken %q", h.p.BackgroundPending(), voice.Texts())
			}
			close(voice.over)
			h.idle()
			if got := strings.Join(voice.Texts(), " "); got != lateAnswer {
				t.Errorf("spoken %q, want only the last answer", got)
			}
			if shown != 2 || h.p.BackgroundPending() || len(h.p.TTSRetentions(voice, nil)) != 0 {
				t.Errorf("shown %d times, pending %v", shown, h.p.BackgroundPending())
			}
		})
	}
}

func TestALateReplyIsForgotten(t *testing.T) {
	for name, act := range map[string]func(*personaControlHarness, *loadingTTS){
		"after muting": func(h *personaControlHarness, _ *loadingTTS) {
			h.p.SetOutputMuted(true)
			h.p.SetOutputMuted(false)
		},
		"in another conversation": func(h *personaControlHarness, _ *loadingTTS) {
			if err := h.p.BeginConversationIdentity("another-session"); err != nil {
				h.t.Fatal(err)
			}
		},
		"when the voice fails": func(_ *personaControlHarness, v *loadingTTS) { v.err = errors.New("no memory") },
	} {
		t.Run(name, func(t *testing.T) {
			h, voice := loadingHarness(t)
			if r := h.turn(false, "How was the weather?", replies(said(lateAnswer))); r.err != nil {
				t.Fatal(r.err)
			}
			act(h, voice)
			close(voice.over)
			h.idle()
			if slices.Contains(voice.Texts(), lateAnswer) || h.p.BackgroundPending() {
				t.Errorf("spoken %q, pending %v", voice.Texts(), h.p.BackgroundPending())
			}
		})
	}
}

// openMic is a microphone nobody finishes a sentence into.
type openMic struct{ phase string }

func (m openMic) Available() bool { return true }
func (m openMic) Start(context.Context) (stt.Session, error) {
	out := make(chan stt.Event, 1)
	out <- stt.PhaseEvent{Phase: m.phase}
	return &fakeSTTSession{events: out}, nil
}

func TestListeningGivesWayToALateReplyUnlessSomeoneIsTalking(t *testing.T) {
	for phase, gives := range map[string]bool{"listening": true, "hearing": false} {
		t.Run(phase, func(t *testing.T) {
			h, voice := loadingHarness(t)
			if r := h.turn(false, "How was the weather?", replies(said(lateAnswer))); r.err != nil {
				t.Fatal(r.err)
			}
			h.p.STT, h.p.VAD, h.p.Capture = openMic{phase}, &fakeVAD{}, newFakeCapture()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			time.AfterFunc(300*time.Millisecond, func() { close(voice.over) })
			_, err := h.p.RunTurn(ctx)
			if gave := err == nil; gave != gives {
				t.Fatalf("listening ended with %v", err)
			}
			if gives {
				if !h.p.BackgroundCaptureReady() {
					t.Error("the host is told to keep waiting")
				}
				h.idle()
				if got := strings.Join(voice.Texts(), " "); got != lateAnswer {
					t.Errorf("spoken %q", got)
				}
			}
		})
	}
}

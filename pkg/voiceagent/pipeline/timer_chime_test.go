package pipeline

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// chimeSpy records each chime the player is given, with what had been
// synthesized by then.
type chimeSpy struct {
	audio.Engine
	tts interface{ Calls() []string }

	mu     sync.Mutex
	chimes [][]string
}

func (s *chimeSpy) PlayStream(ctx context.Context, stream *audio.PCMStream) (*audio.Playback, error) {
	n := 0
	for frames := range stream.Frames() {
		n += len(frames)
	}
	if n == len(timerChime()) {
		s.mu.Lock()
		s.chimes = append(s.chimes, s.tts.Calls())
		s.mu.Unlock()
	}
	return s.Engine.PlayStream(ctx, stream)
}

func (s *chimeSpy) played() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.chimes)
}

func newChimeHarness(t *testing.T, sound bool) (*timerHarness, *chimeSpy) {
	h := newTimerHarness(t)
	h.p.TimerSound = sound
	spy := &chimeSpy{Engine: h.p.Player, tts: h.tts}
	h.p.Player = spy
	return h, spy
}

func TestDueTimerChimesBeforeItsLine(t *testing.T) {
	h, spy := newChimeHarness(t, true)
	h.p.StartTimers()
	if _, err := h.p.Timers.Set(h.clock.Now().Add(time.Minute), "tea", time.Minute); err != nil {
		t.Fatal(err)
	}
	h.clock.jump(time.Minute)
	h.awaitSpoken("Timer: tea.")
	chimes := spy.played()
	if len(chimes) != 1 || slices.Contains(chimes[0], "Timer: tea.") {
		t.Fatalf("chimes = %q, want one before the line was said", chimes)
	}
	if got := h.firedEvents(); len(got) != 1 || got[0].Sound != events.TimerChime {
		t.Fatalf("fired = %+v, want the chime sound", got)
	}
}

// Timers that fell due while the app was closed fire together at startup
// and chime once.
func TestTimersDueTogetherChimeOnce(t *testing.T) {
	h, spy := newChimeHarness(t, true)
	for _, label := range []string{"stretch", "water"} {
		if _, err := h.p.Timers.Set(h.clock.Now().Add(15*time.Minute), label, 0); err != nil {
			t.Fatal(err)
		}
	}
	h.clock.mu.Lock()
	h.clock.now = h.clock.now.Add(time.Hour)
	h.clock.mu.Unlock()
	h.p.StartTimers()
	h.awaitSpoken("Reminder from 4:15 PM: stretch.")
	h.awaitSpoken("Reminder from 4:15 PM: water.")
	if n := len(spy.played()); n != 1 {
		t.Fatalf("chimed %d times, want once", n)
	}
}

func TestTimerSoundOffSaysTheLineWithoutAChime(t *testing.T) {
	h, spy := newChimeHarness(t, false)
	h.p.StartTimers()
	if _, err := h.p.Timers.Set(h.clock.Now().Add(time.Minute), "tea", time.Minute); err != nil {
		t.Fatal(err)
	}
	h.clock.jump(time.Minute)
	h.awaitSpoken("Timer: tea.")
	if n := len(spy.played()); n != 0 {
		t.Fatalf("chimed %d times with the sound off", n)
	}
	if got := h.firedEvents(); len(got) != 1 || got[0].Sound != events.TimerSilent {
		t.Fatalf("fired = %+v, want no sound", got)
	}
}

// With nothing to say the line, the display is asked to ring its bell; with
// output muted there is no sound at all.
func TestUnspokenTimerAsksForTheBell(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*timerHarness)
		want  events.TimerSound
	}{
		{"no voice", func(h *timerHarness) { h.p.TTS = nil }, events.TimerBell},
		{"muted", func(h *timerHarness) { h.p.SetOutputMuted(true) }, events.TimerSilent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, spy := newChimeHarness(t, true)
			tc.setup(h)
			h.p.StartTimers()
			if _, err := h.p.Timers.Set(h.clock.Now().Add(time.Minute), "", time.Minute); err != nil {
				t.Fatal(err)
			}
			h.clock.jump(time.Minute)
			if got := h.firedEvents(); len(got) != 1 || got[0].Sound != tc.want {
				t.Fatalf("fired = %+v, want sound %q", got, tc.want)
			}
			time.Sleep(20 * time.Millisecond)
			if n := len(spy.played()); n != 0 {
				t.Fatalf("chimed %d times", n)
			}
		})
	}
}

func TestTimerChimeIsShortAndEndsInSilence(t *testing.T) {
	samples := timerChime()
	if d := time.Duration(len(samples)) * time.Second / chimeRate; d < 300*time.Millisecond || d > 1500*time.Millisecond {
		t.Fatalf("chime lasts %v", d)
	}
	var peak float32
	for _, s := range samples {
		peak = max(peak, s, -s)
	}
	if peak < 0.05 || peak > 0.5 {
		t.Fatalf("chime peak = %v", peak)
	}
	if last := samples[len(samples)-1]; last > 0.001 || last < -0.001 {
		t.Fatalf("chime ends at %v, want silence", last)
	}
}

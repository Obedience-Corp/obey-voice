package pipeline

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
)

const chimeRate = 24000

// chimeGap is how soon after one chime another is left out, so timers that
// fall due together, as at startup, ring once.
const chimeGap = 2 * time.Second

var timerChime = sync.OnceValue(func() []float32 { return renderChime(880, 1318.5) })

// renderChime is two soft bell notes, one after the other, about 0.8 s long.
func renderChime(first, second float64) []float32 {
	notes := []struct {
		freq  float64
		start float64
	}{{first, 0}, {second, 0.18}}
	const length, attack, decay, peak = 0.8, 0.006, 0.22, 0.28
	samples := make([]float32, int(length*chimeRate))
	for i := range samples {
		t := float64(i) / chimeRate
		var v float64
		for _, n := range notes {
			nt := t - n.start
			if nt < 0 {
				continue
			}
			env := math.Exp(-nt/decay) * min(nt/attack, 1)
			v += env * (math.Sin(2*math.Pi*n.freq*nt) + 0.25*math.Sin(4*math.Pi*n.freq*nt))
		}
		// Fade the tail so the last sample meets silence.
		if rest := length - t; rest < 0.05 {
			v *= rest / 0.05
		}
		samples[i] = float32(peak * v / 1.25)
	}
	return samples
}

// takeChimeLocked reports whether a chime may play now, and if so, marks it
// played. The caller holds a.mu.
func (a *Agency) takeChimeLocked(now time.Time) bool {
	if !a.lastChime.IsZero() && now.Sub(a.lastChime) < chimeGap {
		return false
	}
	a.lastChime = now
	return true
}

// playTimerChime plays the timer chime and waits for it to finish, so the
// line that follows is not queued behind it as if it were still playing.
func (p *Pipeline) playTimerChime(ctx context.Context) {
	if p.OutputMuted() {
		return
	}
	p.playChime(ctx, timerChime())
}

// playChime plays samples and waits for them to finish.
func (p *Pipeline) playChime(ctx context.Context, samples []float32) {
	if p.Player == nil {
		return
	}
	var speech speechPriority
	speech.hold(p)
	defer speech.release()
	ctx = audio.BindPlaybackContext(ctx, p.Player)
	stream := audio.NewPCMStream(ctx)
	if err := stream.SetSampleRate(chimeRate); err != nil {
		stream.Close()
		return
	}
	err := stream.Write(samples)
	stream.Close()
	if err != nil {
		return
	}
	playback, err := p.Player.PlayStream(ctx, stream)
	if err != nil || playback == nil {
		return
	}
	select {
	case <-playback.Done():
	case <-ctx.Done():
	}
}

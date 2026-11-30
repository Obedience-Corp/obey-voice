package audio

import (
	"math"
	"math/rand"
	"testing"
)

// fullNLMS is the canceller with no shortcut: every sample walks every tap.
// It is what the shortcut for silence has to agree with.
type fullNLMS struct {
	coeffs, hist []float64
	pos          int
	step, leak   float64
}

func (n *fullNLMS) Process(mic, ref float64) float64 {
	n.hist[n.pos] = ref
	n.pos = (n.pos + 1) % len(n.hist)
	estimated, energy := 0.0, 1e-6
	for i := range n.coeffs {
		x := n.hist[(n.pos-1-i+len(n.hist))%len(n.hist)]
		estimated += n.coeffs[i] * x
		energy += x * x
	}
	err := mic - estimated
	adaptScale := n.step / energy
	if math.Abs(err) > math.Abs(estimated)*2.5 {
		adaptScale *= 0.2
	}
	for i := range n.coeffs {
		x := n.hist[(n.pos-1-i+len(n.hist))%len(n.hist)]
		n.coeffs[i] = n.coeffs[i]*n.leak + adaptScale*err*x
	}
	return err
}

// A conversation is replies with silence between them. The canceller skips
// its work during the silence, and must come out of every stretch of it in
// the state the full computation would have reached.
func TestEchoCancellerSkippingSilenceChangesNothing(t *testing.T) {
	const taps = 96
	fast := newNLMSEchoCanceller(taps, echoCancellerStep, echoCancellerLeak)
	full := &fullNLMS{coeffs: make([]float64, taps), hist: make([]float64, taps), step: echoCancellerStep, leak: echoCancellerLeak}
	rng := rand.New(rand.NewSource(7))

	// Playback, a gap shorter than the filter, playback, long silences, and
	// playback again, with an echo of the reference in the microphone.
	var skipped, worst float64
	playing := []bool{true, false, true, false, true, false, true}
	lengths := []int{600, taps / 2, 400, taps * 5, 700, taps * 40, 600}
	echo := make([]float64, 8)
	for part, n := range lengths {
		for i := 0; i < n; i++ {
			ref := 0.0
			if playing[part] {
				ref = rng.Float64()*2 - 1
			}
			copy(echo[1:], echo)
			echo[0] = ref
			mic := 0.6*echo[3] + 0.2*echo[7] + (rng.Float64()*2-1)*0.01
			before := fast.owed
			got, want := fast.Process(mic, ref), full.Process(mic, ref)
			if fast.owed > before {
				skipped++
			}
			worst = math.Max(worst, math.Abs(got-want))
		}
	}
	if worst > 1e-9 {
		t.Fatalf("output differs from the full computation by %g", worst)
	}
	fast.settle()
	for i := range fast.coeffs {
		if diff := math.Abs(fast.coeffs[i] - full.coeffs[i]); diff > 1e-9 {
			t.Fatalf("coefficient %d differs from the full computation by %g", i, diff)
		}
	}
	// The gap shorter than the filter still has playback in its history and
	// may not be skipped; the long silences must be, less one filter length.
	if want := float64(taps*5 + taps*40 - 2*taps); skipped < want {
		t.Fatalf("skipped %v samples of silence, want at least %v", skipped, want)
	}
	if limit := float64(taps*5 + taps*40); skipped > limit {
		t.Fatalf("skipped %v samples, more than there was silence (%v)", skipped, limit)
	}
}

func BenchmarkEchoCancellerSecondOfAudio(b *testing.B) {
	for _, bench := range []struct {
		name string
		ref  float64
	}{{"silence", 0}, {"playback", 0.3}} {
		b.Run(bench.name, func(b *testing.B) {
			aec := newNLMSEchoCanceller(echoCancellerTaps, echoCancellerStep, echoCancellerLeak)
			for i := 0; i < echoCancellerTaps; i++ {
				aec.Process(0.1, bench.ref)
			}
			b.ResetTimer()
			for range b.N {
				for i := 0; i < SampleRate; i++ {
					aec.Process(0.1, bench.ref)
				}
			}
		})
	}
}

package audio

import (
	"math"
	"testing"
)

// speechAfterPause is a pause long enough for the AGC to reach its maximum
// gain, then frames of a 220 Hz tone peaking at peak: the onset of loud speech.
func speechAfterPause(peak float64) (pause, speech [][]float32) {
	for range 20 {
		pause = append(pause, make([]float32, ChunkSize))
	}
	n := 0
	for range 12 {
		frame := make([]float32, ChunkSize)
		for i := range frame {
			frame[i] = float32(peak * math.Sin(2*math.Pi*220*float64(n)/SampleRate))
			n++
		}
		speech = append(speech, frame)
	}
	return pause, speech
}

func outputPeak(t *testing.T, process func([]float32) []float32, pause, speech [][]float32) float64 {
	t.Helper()
	for _, frame := range pause {
		process(frame)
	}
	peak := 0.0
	for _, frame := range speech {
		peak = math.Max(peak, framePeak(process(frame)))
	}
	return peak
}

// Before the ceiling, speech peaking at 0.5 right after a pause came out of
// the AGC at ±1 with its peaks clamped flat: crackling in STT input and in
// captures (a synthetic voice played into a loopback mic, 2026-12-10).
func TestAGCDoesNotClipSpeechAfterAPause(t *testing.T) {
	t.Parallel()
	pause, speech := speechAfterPause(0.5)

	agc := NewAGC(DefaultAGCTargetRMS, DefaultAGCMinGain, DefaultAGCMaxGain)
	agcProcess := func(frame []float32) []float32 {
		out := append([]float32(nil), frame...)
		agc.Process(out)
		return out
	}
	for name, process := range map[string]func([]float32) []float32{
		"agc":            agcProcess,
		"voice frontend": NewVoiceFrontend().ProcessCapture,
		"listen gain":    NewListenGain().ProcessCapture,
	} {
		if got := outputPeak(t, process, pause, speech); got > agcPeakCeiling+1e-6 {
			t.Errorf("%s: output peak %.3f, want at most %.2f (no clipping)", name, got, agcPeakCeiling)
		}
	}
}

func TestAGCReportsTheGainItApplied(t *testing.T) {
	t.Parallel()
	pause, speech := speechAfterPause(0.5)
	g := NewListenGain()
	for _, frame := range pause {
		g.ProcessCapture(frame)
	}
	out := g.ProcessCapture(speech[0])
	in := framePeak(speech[0])
	if got, want := g.InputGain(), framePeak(out)/in; math.Abs(got-want) > 1e-3 {
		t.Fatalf("InputGain = %.3f, but the frame was lifted %.3f", got, want)
	}
}

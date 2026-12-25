package voicesample

import (
	"math"
	"math/rand/v2"
	"testing"
)

// fan is hiss with a motor's hum in it.
func fan(n int, rate, level float64) []float32 {
	r := rand.New(rand.NewPCG(1, 2))
	out := make([]float32, n)
	for i := range out {
		t := float64(i) / rate
		out[i] = float32(level * (r.NormFloat64() + math.Sin(2*math.Pi*120*t)))
	}
	return out
}

func rms(samples []float32) float64 {
	var sum float64
	for _, v := range samples {
		sum += float64(v) * float64(v)
	}
	return 10 * math.Log10(sum/float64(len(samples))+1e-12)
}

func TestPrepareTakesOutAFan(t *testing.T) {
	voice := talk(12, 0.3, 0)
	in := fan(len(voice), testRate, 0.01)
	for i, v := range voice {
		in[i] += v
	}
	got, err := Prepare(in, testRate)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Uncleaned) != len(got.Samples) {
		t.Fatalf("%d samples before cleaning, %d after", len(got.Uncleaned), len(got.Samples))
	}
	// The voice speaks for 0.8 s of each second.
	pause := func(s []float32) []float32 { return s[int(5.88*testRate):int(5.96*testRate)] }
	speech := func(s []float32) []float32 { return s[int(5.2*testRate):int(5.6*testRate)] }
	if drop := rms(pause(got.Uncleaned)) - rms(pause(got.Samples)); drop < 15 {
		t.Errorf("the fan is only %.1f dB quieter", drop)
	}
	if change := math.Abs(rms(speech(got.Uncleaned)) - rms(speech(got.Samples))); change > 1 {
		t.Errorf("the voice changed by %.1f dB", change)
	}
}

func TestPrepareLeavesAQuietRoomAlone(t *testing.T) {
	got, err := Prepare(talk(12, 0.3, 0.0001), testRate)
	if err != nil || got.Uncleaned != nil {
		t.Errorf("cleaned a clean recording: %v", err)
	}
}

func TestReduceNoiseKeepsTheVoiceAtEveryRate(t *testing.T) {
	for _, rate := range []int{16000, 44100, 48000, 96000} {
		voice := fan(rate*2, float64(rate), 0.0001)
		for i := range voice {
			if i/(rate/4)%2 == 0 {
				voice[i] += float32(0.3 * math.Sin(2*math.Pi*220*float64(i)/float64(rate)))
			}
		}
		got := reduceNoise(voice, rate)
		var difference []float32
		for i := range voice {
			difference = append(difference, got[i]-voice[i])
		}
		if left := rms(difference) - rms(voice); left > -25 {
			t.Errorf("%d Hz: the voice changed by %.1f dB", rate, left)
		}
	}
	if got := reduceNoise(make([]float32, 100), 48000); len(got) != 100 || rms(got) > -100 {
		t.Error("silence did not stay silence")
	}
}

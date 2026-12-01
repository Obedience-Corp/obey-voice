package playback

import (
	"encoding/binary"
	"testing"
)

// onlyKeepAwakeNoise reports that an S16LE device buffer carries no speech:
// every sample is within one step of zero.
func onlyKeepAwakeNoise(out []byte) bool {
	for i := 0; i+1 < len(out); i += 2 {
		if v := int16(binary.LittleEndian.Uint16(out[i:])); v < -1 || v > 1 {
			return false
		}
	}
	return true
}

// A DAC that mutes on digital silence must never be handed a run of zeros
// while the stream is open: with nothing to say, the device still gets noise
// one step either side of zero, and only the device does.
func TestIdleOutputIsNeverDigitalSilence(t *testing.T) {
	p := NewPlayer()
	p.SetKeepAwake(true)
	p.channels = 6
	const frames = 512
	longestZeroRun, run, nonZero := 0, 0, 0
	for range 20 {
		out := make([]byte, frames*6*2)
		for i := range out {
			out[i] = 0x55 // whatever the device handed over
		}
		p.onData(out, nil, frames)
		if !onlyKeepAwakeNoise(out) {
			t.Fatal("idle output is louder than one step from zero")
		}
		for f := range frames {
			left := int16(binary.LittleEndian.Uint16(out[f*12:]))
			right := int16(binary.LittleEndian.Uint16(out[f*12+2:]))
			if left != right {
				t.Fatalf("frame %d: left %d, right %d", f, left, right)
			}
			for c := 2; c < 6; c++ {
				if out[f*12+c*2] != 0 || out[f*12+c*2+1] != 0 {
					t.Fatalf("frame %d: channel %d is not silent", f, c)
				}
			}
			if left == 0 {
				run++
				longestZeroRun = max(longestZeroRun, run)
			} else {
				run = 0
				nonZero++
			}
		}
	}
	if nonZero < 20*frames/2 {
		t.Errorf("only %d of %d idle frames were non-zero", nonZero, 20*frames)
	}
	// 24 frames is 1 ms at 24 kHz; automute timers run for tens of milliseconds.
	if longestZeroRun > 24 {
		t.Errorf("idle output held zero for %d frames", longestZeroRun)
	}
	if p.IsPlaying() {
		t.Error("keep-awake noise counts as playing")
	}
}

// The echo canceller and the recording hear what was said, not the noise.
func TestKeepAwakeNoiseStaysOutOfTheReferenceAndRecording(t *testing.T) {
	p := NewPlayer()
	p.SetKeepAwake(true)
	p.channels = 2
	recorded, _ := p.SubscribeRecording(4, func() bool { return true })
	out := make([]byte, 256*2*2)
	p.onData(out, nil, 256)
	for _, b := range p.monoScratch {
		if b != 0 {
			t.Fatal("the mono buffer the reference is taken from carries noise")
		}
	}
	select {
	case frame := <-recorded:
		for _, s := range frame.Samples {
			if s != 0 {
				t.Fatal("the recording carries keep-awake noise")
			}
		}
	default:
	}
}

// Unless it is asked for, silence is exact silence.
func TestIdleOutputIsSilentUnlessKeepAwakeIsOn(t *testing.T) {
	p := NewPlayer()
	p.channels = 2
	out := make([]byte, 256*2*2)
	for i := range out {
		out[i] = 0x55
	}
	p.onData(out, nil, 256)
	for _, b := range out {
		if b != 0 {
			t.Fatal("idle output is not silent with keep-awake off")
		}
	}
}

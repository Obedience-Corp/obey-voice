package voicesample

import (
	"math"
	"math/bits"
	"math/cmplx"
	"slices"
)

const (
	// noiseFrameSeconds is about how much sound each spectrum covers.
	noiseFrameSeconds = 0.04
	// noiseHops is how many frames overlap at any moment.
	noiseHops = 4
	// quietShare is how much of a recording is taken to be pauses, where the
	// noise is heard alone.
	quietShare = 0.05
	// noiseMargin allows for the quietest moments being a little quieter than
	// the noise usually is.
	noiseMargin = 1.6
	// noiseSmoothing holds a frequency's reduction steady from frame to frame,
	// which is what keeps leftover noise from warbling.
	noiseSmoothing = 0.98
	// noiseFloor is the most a frequency is turned down, 24 dB. A little of the
	// room left in sounds more natural than none.
	noiseFloor = 0.063
	// rumbleHz is below any voice.
	rumbleHz = 60
)

// reduceNoise returns a copy with steady background noise, such as a fan or
// hiss, turned down. The noise is learned from the recording's own pauses.
func reduceNoise(samples []float32, rate int) []float32 {
	size := 1 << bits.Len(uint(noiseFrameSeconds*float64(rate))-1)
	hop := size / noiseHops
	window := make([]float64, size)
	for i := range window {
		window[i] = math.Sin(math.Pi * (float64(i) + 0.5) / float64(size))
	}
	// Frames start before the recording and end after it, so every sample is
	// covered by the same number of them.
	frames := (len(samples)+size-hop)/hop + 1
	at := func(frame int) int { return frame*hop - (size - hop) }
	spectrum := func(frame int, buf []complex128) {
		start := at(frame)
		for i := range buf {
			buf[i] = 0
			if j := start + i; j >= 0 && j < len(samples) {
				buf[i] = complex(float64(samples[j])*window[i], 0)
			}
		}
		fft(buf)
	}
	bins, rumble := size/2+1, int(math.Ceil(rumbleHz*float64(size)/float64(rate)))
	buf := make([]complex128, size)

	type heard struct {
		frame int
		power float64
	}
	var levels []heard
	for f := range frames {
		if at(f) < 0 || at(f)+size > len(samples) {
			continue
		}
		spectrum(f, buf)
		var power float64
		for k := rumble; k < bins; k++ {
			power += sqAbs(buf[k])
		}
		// Digital silence says nothing about the noise.
		if power/float64(size*size) > 1e-11 {
			levels = append(levels, heard{f, power})
		}
	}
	if len(levels) == 0 {
		return slices.Clone(samples)
	}
	slices.SortFunc(levels, func(a, b heard) int {
		if a.power < b.power {
			return -1
		}
		return 1
	})
	quiet := levels[:max(int(quietShare*float64(len(levels))), 1)]
	noise := make([]float64, bins)
	for _, q := range quiet {
		spectrum(q.frame, buf)
		for k := range noise {
			noise[k] += sqAbs(buf[k]) * noiseMargin / float64(len(quiet))
		}
	}

	out := make([]float64, len(samples))
	voice := make([]float64, bins)
	for f := range frames {
		spectrum(f, buf)
		for k := range bins {
			power, gain := sqAbs(buf[k]), 1.0
			if noise[k] > 0 {
				// How far the voice is over the noise, mostly from the frame before.
				over := noiseSmoothing*voice[k]/noise[k] + (1-noiseSmoothing)*max(power/noise[k]-1, 0)
				gain = max(over/(1+over), noiseFloor)
			}
			if k < rumble {
				gain = noiseFloor
			}
			voice[k] = gain * gain * power
			buf[k] *= complex(gain, 0)
			if k > 0 && k < size/2 {
				buf[size-k] = cmplx.Conj(buf[k])
			}
		}
		// The inverse transform of a real signal's spectrum is the forward one
		// of its conjugate.
		for i, v := range buf {
			buf[i] = cmplx.Conj(v)
		}
		fft(buf)
		start := at(f)
		for i, v := range buf {
			if j := start + i; j >= 0 && j < len(out) {
				out[j] += real(v) * window[i]
			}
		}
	}
	cleaned := make([]float32, len(out))
	for i, v := range out {
		cleaned[i] = float32(v / float64(size) / (noiseHops / 2))
	}
	return cleaned
}

func sqAbs(c complex128) float64 { return real(c)*real(c) + imag(c)*imag(c) }

// fft transforms x in place. Its length must be a power of two.
func fft(x []complex128) {
	n := len(x)
	shift := 64 - bits.Len(uint(n)-1)
	for i := range x {
		if j := int(bits.Reverse64(uint64(i)) >> shift); j > i {
			x[i], x[j] = x[j], x[i]
		}
	}
	for span := 2; span <= n; span *= 2 {
		step := cmplx.Rect(1, -2*math.Pi/float64(span))
		for start := 0; start < n; start += span {
			turn := complex(1, 0)
			for i := start; i < start+span/2; i++ {
				a, b := x[i], x[i+span/2]*turn
				x[i], x[i+span/2] = a+b, a-b
				turn *= step
			}
		}
	}
}

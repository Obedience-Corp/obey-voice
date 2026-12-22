// Package voicesample turns a recording of someone talking into a reference a
// voice can be copied from: trimmed, levelled and checked for problems.
package voicesample

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
)

const (
	// MaxSeconds is the longest reference kept; longer recordings are cut at a
	// pause before it.
	MaxSeconds = 30
	// MinSeconds is the least speech a voice can be copied from.
	MinSeconds  = 5
	goodSeconds = 10

	windowSeconds = 0.02
	edgePad       = 0.2
	targetLevel   = -20.0
	peakCeiling   = -1.0
	// A frame this far under the loud frames is a pause, not speech.
	speechRange = 25.0
)

var (
	// ErrSilent is a recording with nothing in it, which is also what a
	// microphone the system has not allowed looks like.
	ErrSilent = errors.New("no sound was recorded: check the microphone, and that this app is allowed to use it")
	// ErrTooQuiet is a recording whose speech is too faint to copy.
	ErrTooQuiet = errors.New("the speech is too quiet: move closer to the microphone, or turn it up")
)

// Sample is a prepared reference.
type Sample struct {
	Samples []float32
	Rate    int
	// Warnings are problems that will be heard in the copy but do not stop it.
	Warnings []string
}

// Seconds is the sample's length.
func (s Sample) Seconds() float64 { return float64(len(s.Samples)) / float64(s.Rate) }

// Prepare trims, shortens and levels a mono recording, or says why it cannot
// be used. The input is not modified.
func Prepare(samples []float32, rate int) (Sample, error) {
	if rate <= 0 {
		return Sample{}, errors.New("the recording has no sample rate")
	}
	window := max(int(windowSeconds*float64(rate)), 1)
	levels := windowLevels(samples, window)
	if len(levels) == 0 || slices.Max(levels) <= -90 {
		return Sample{}, ErrSilent
	}
	loud, quiet := percentile(levels, 0.9), percentile(levels, 0.05)
	if loud < -50 {
		return Sample{}, ErrTooQuiet
	}
	isSpeech := func(level float64) bool { return level > loud-speechRange }
	first := slices.IndexFunc(levels, isSpeech)
	last := len(levels) - 1
	for last > first && !isSpeech(levels[last]) {
		last--
	}
	pad := int(edgePad / windowSeconds)
	first, last = max(first-pad, 0), min(last+pad, len(levels)-1)

	out := Sample{Rate: rate}
	if maxWindows := int(MaxSeconds / windowSeconds); last-first+1 > maxWindows {
		last = pauseBefore(levels, first+maxWindows*2/3, first+maxWindows)
		out.Warnings = append(out.Warnings, fmt.Sprintf("Long recording: using the first %.0f seconds.", float64(last-first+1)*windowSeconds))
	}
	kept := samples[first*window : min((last+1)*window, len(samples))]
	levels = levels[first : last+1]
	if seconds := float64(len(kept)) / float64(rate); seconds < MinSeconds {
		return Sample{}, fmt.Errorf("only %.1f seconds of speech: use at least %d, and 10 to %d works best", seconds, MinSeconds, MaxSeconds)
	} else if seconds < goodSeconds {
		out.Warnings = append(out.Warnings, "Short: 10 seconds or more copies better.")
	}
	if clipped(kept) {
		out.Warnings = append(out.Warnings, "Distorted: it was too loud. Move back or turn the microphone down.")
	}
	if loud-quiet < 15 {
		out.Warnings = append(out.Warnings, "Background noise: the copy may include it.")
	}
	if rate < 24000 {
		out.Warnings = append(out.Warnings, "This microphone records at low quality, so the copy may sound muffled.")
	}
	out.Samples = level(kept, levels, isSpeech)
	return out, nil
}

func windowLevels(samples []float32, window int) []float64 {
	levels := make([]float64, 0, len(samples)/window)
	for block := range slices.Chunk(samples, window) {
		if len(block) < window {
			break
		}
		var sum float64
		for _, v := range block {
			sum += float64(v) * float64(v)
		}
		levels = append(levels, 10*math.Log10(sum/float64(window)+1e-12))
	}
	return levels
}

func percentile(levels []float64, p float64) float64 {
	sorted := slices.Sorted(slices.Values(levels))
	return sorted[int(p*float64(len(sorted)-1))]
}

// pauseBefore finds the middle of the quietest 200 ms between two windows.
func pauseBefore(levels []float64, from, to int) int {
	const span = 10
	best, at := math.Inf(1), to-1
	for i := from; i+span <= to; i++ {
		if sum := sumOf(levels[i : i+span]); sum < best {
			best, at = sum, i+span/2
		}
	}
	return at
}

func sumOf(values []float64) (sum float64) {
	for _, v := range values {
		sum += v
	}
	return sum
}

// clipped reports flat tops at full scale. Float recordings pass 1.0 without
// clipping, so only a run stuck at the limit counts.
func clipped(samples []float32) bool {
	run, tops := 0, 0
	for _, v := range samples {
		if a := math.Abs(float64(v)); a > 0.998 && a <= 1.0001 {
			if run++; run == 3 {
				tops++
			}
			continue
		}
		run = 0
	}
	return tops >= 5
}

func level(samples []float32, levels []float64, isSpeech func(float64) bool) []float32 {
	var power float64
	var n int
	for _, l := range levels {
		if isSpeech(l) {
			power += math.Pow(10, l/10)
			n++
		}
	}
	gain := math.Pow(10, (targetLevel-10*math.Log10(power/float64(max(n, 1))+1e-12))/20)
	var peak float64
	for _, v := range samples {
		peak = max(peak, math.Abs(float64(v)))
	}
	gain = min(gain, math.Pow(10, peakCeiling/20)/max(peak, 1e-9))
	out := make([]float32, len(samples))
	for i, v := range samples {
		out[i] = v * float32(gain)
	}
	return out
}

// Matches reports whether what was heard is the script, allowing for the few
// words a recogniser gets wrong.
func Matches(script, heard string) bool {
	want, got := words(script), words(heard)
	return len(want) > 0 && float64(editDistance(want, got)) <= 0.15*float64(len(want))
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(strings.NewReplacer("'", "", "’", "").Replace(s)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func editDistance(a, b []string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i, x := range a {
		diagonal := row[0]
		row[0] = i + 1
		for j, y := range b {
			cost := diagonal
			if x != y {
				cost++
			}
			diagonal = row[j+1]
			row[j+1] = min(cost, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}

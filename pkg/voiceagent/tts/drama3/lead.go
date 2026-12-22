package drama3

import (
	"time"
	"unicode/utf8"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

const (
	// leadBurst groups the reads that carry the engine's first block.
	leadBurst = 50 * time.Millisecond
	// leadMeasure is how long the engine's speed is watched before playing.
	leadMeasure = 250 * time.Millisecond
	// leadMargin plans for the engine slowing down from what was measured.
	leadMargin = 0.85
)

// lead decides when a sentence may start playing. An engine sharing the GPU
// can make speech slower than it plays, and starting at once then runs dry
// over and over, which sounds like crackling.
type lead struct {
	expected float64 // seconds of speech in the sentence, on the long side
	first    time.Time
	burst    float64
}

func newLead(text string) lead {
	return lead{expected: float64(utf8.RuneCountInString(tts.StripVocalTags(text))) / tts.SpeechCharsPerSecond}
}

// ready reports whether the audio made so far is enough to play the sentence
// through while the engine makes the rest.
func (l *lead) ready(now time.Time, made float64) bool {
	if l.first.IsZero() {
		l.first = now
	}
	elapsed := now.Sub(l.first)
	if elapsed <= leadBurst {
		l.burst = made
	}
	if made >= l.expected {
		return true
	}
	if elapsed < leadMeasure {
		return false
	}
	speed := leadMargin * (made - l.burst) / elapsed.Seconds()
	return made >= l.expected*(1-speed)
}

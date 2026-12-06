package pipeline

import (
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// A voice transcript that repeats what the persona just said is its own
// voice coming back through the mic, whatever the audio path let through.
// Matching is on normalized words (case, punctuation and apostrophes
// dropped): a transcript of at least echoMinWords words is echo when runs of
// at least echoMinRun words, each found word for word in the persona's
// recent speech, cover echoCoverage of it and at least echoMinWords words.
// A user quoting a few of the persona's
// words inside a new sentence stays below that share; a user repeating four
// or more of its words and nothing else is taken as echo.
const (
	echoWindow    = 60 * time.Second
	echoMinWords  = 4
	echoMinRun    = 3
	echoCoverage  = 2.0 / 3
	echoMaxSpoken = 256 // sentences kept; older ones also age out of echoWindow
)

type spokenLine struct {
	words []string
	at    time.Time
}

// spokenLog holds sentences that started playing, with their start time.
type spokenLog struct {
	mu    sync.Mutex
	lines []spokenLine
}

func (l *spokenLog) add(text string, at time.Time) {
	words := normalizeWords(text)
	if len(words) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, spokenLine{words: words, at: at})
	if len(l.lines) > echoMaxSpoken {
		l.lines = append([]spokenLine(nil), l.lines[len(l.lines)-echoMaxSpoken:]...)
	}
}

// since joins, in order, the words of sentences that started at or after cut.
func (l *spokenLog) since(cut time.Time) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var words []string
	for _, line := range l.lines {
		if !line.at.Before(cut) {
			words = append(words, line.words...)
		}
	}
	return words
}

func normalizeWords(s string) []string {
	var words []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			words = append(words, b.String())
			b.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case r == '\'' || r == '’':
		default:
			flush()
		}
	}
	flush()
	return words
}

// echoMatch reports how many transcript words lie in runs of at least
// echoMinRun words that also occur contiguously in spoken, and whether that
// makes the transcript echo.
func echoMatch(transcript, spoken []string) (covered int, echo bool) {
	n, m := len(transcript), len(spoken)
	if n < echoMinWords || m == 0 {
		return 0, false
	}
	// run[i] is the longest common run starting at transcript[i].
	run := make([]int, n)
	next := make([]int, m+1)
	cur := make([]int, m+1)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if transcript[i] == spoken[j] {
				cur[j] = next[j+1] + 1
				run[i] = max(run[i], cur[j])
			} else {
				cur[j] = 0
			}
		}
		next, cur = cur, next
	}
	for i := 0; i < n; {
		if run[i] >= echoMinRun {
			covered += run[i]
			i += run[i]
			continue
		}
		i++
	}
	covered = min(covered, n)
	return covered, covered >= echoMinWords && float64(covered) >= echoCoverage*float64(n)
}

func (p *Pipeline) noteSpoken(text string, at time.Time) {
	if at.IsZero() {
		at = time.Now()
	}
	p.spoken.add(text, at)
}

// dropEchoTranscript reports whether a voice transcript is the persona's own
// recent speech. afterBargeIn is the mark a voice interruption left for the
// listen that produced this transcript.
func (p *Pipeline) dropEchoTranscript(text string, now time.Time, afterBargeIn bool) bool {
	words := normalizeWords(text)
	spoken := p.spoken.since(now.Add(-echoWindow))
	covered, echo := echoMatch(words, spoken)
	if !echo {
		return false
	}
	record := struct {
		TranscriptWords int  `json:"transcript_words"`
		MatchedWords    int  `json:"matched_words"`
		SpokenWords     int  `json:"spoken_words"`
		AfterBargeIn    bool `json:"after_barge_in"`
	}{len(words), covered, len(spoken), afterBargeIn}
	// Counts only: no transcript or reply text.
	if data, err := json.Marshal(record); err == nil {
		log.Printf("obey-voice: echo_transcript_dropped %s", data)
	}
	if afterBargeIn {
		p.emit(events.Info{Message: "The reply was stopped by its own echo: the mic heard the reply, not you."})
	} else {
		p.emit(events.Info{Message: "Ignored speech that repeated the reply (echo)."})
	}
	return true
}

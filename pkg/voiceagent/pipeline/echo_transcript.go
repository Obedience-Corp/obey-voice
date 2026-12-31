package pipeline

import (
	"encoding/json"
	"log"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// A voice transcript that repeats what the persona just said may be its own
// voice coming back through the mic. Words are compared normalized: case,
// punctuation and apostrophes dropped, and number words up to twenty plus the
// tens mapped to digits ("ten" and "10" match; "twenty five" and "25" do not).
//
// Echo is matched as a leading run of the transcript: kept microphone audio
// holds the reply first and the user's speech after it. The echo prefix is
// built from runs of at least echoMinRun words found word for word in the
// persona's speech of the last echoWindow; once started it also takes shorter
// runs and one misheard word between matched words. It needs echoMinWords
// matched words.
//
// When echo audio can be in the buffer (the listen follows a voice
// interruption or a kept capture), the prefix is removed: if at least
// echoMinRemainder words follow it they are the user's words, otherwise the
// transcript is dropped. On a fresh listen the user may read back what the
// persona offered ("delete the feature branch"), so the transcript is dropped
// only when it is entirely echo, has at least echoFreshMinWords matched words
// and covers at least echoSentenceShare of one spoken sentence.
const (
	echoWindow        = 60 * time.Second
	echoMinWords      = 4
	echoMinRun        = 3
	echoMinRemainder  = 2
	echoFreshMinWords = 8
	echoSentenceShare = 2.0 / 3
	echoMaxSpoken     = 256 // sentences kept; older ones also age out of echoWindow
)

// Why the next voice listen may hold reply audio. Consumed by that listen.
const (
	echoRiskNone uint32 = iota
	echoRiskKept
	echoRiskBargeIn
	// echoRiskNewWords: the interruption was confirmed to hold words the
	// reply did not say, so even one word after the echo is the user's.
	echoRiskNewWords
)

type spokenLine struct {
	text  string
	words []string
	at    time.Time
}

// spokenLog holds sentences that started playing, with their start time. A
// sentence cut off mid-play keeps only about the share that played.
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
	l.lines = append(l.lines, spokenLine{text: text, words: words, at: at})
	if len(l.lines) > echoMaxSpoken {
		l.lines = append([]spokenLine(nil), l.lines[len(l.lines)-echoMaxSpoken:]...)
	}
}

// played keeps the first share of the newest line with this text, plus one
// word for timing slack.
func (l *spokenLog) played(text string, share float64) {
	if share >= 1 || share < 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.lines) - 1; i >= 0; i-- {
		if l.lines[i].text != text {
			continue
		}
		keep := min(len(l.lines[i].words), int(math.Ceil(share*float64(len(l.lines[i].words))))+1)
		l.lines[i].words = l.lines[i].words[:keep]
		return
	}
}

func (l *spokenLog) clear() {
	l.mu.Lock()
	l.lines = nil
	l.mu.Unlock()
}

// since returns the words of each sentence that started at or after cut.
func (l *spokenLog) since(cut time.Time) [][]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out [][]string
	for _, line := range l.lines {
		if !line.at.Before(cut) {
			out = append(out, line.words)
		}
	}
	return out
}

var numberWords = map[string]string{
	"zero": "0", "one": "1", "two": "2", "three": "3", "four": "4", "five": "5",
	"six": "6", "seven": "7", "eight": "8", "nine": "9", "ten": "10",
	"eleven": "11", "twelve": "12", "thirteen": "13", "fourteen": "14",
	"fifteen": "15", "sixteen": "16", "seventeen": "17", "eighteen": "18",
	"nineteen": "19", "twenty": "20", "thirty": "30", "forty": "40",
	"fifty": "50", "sixty": "60", "seventy": "70", "eighty": "80", "ninety": "90",
}

type echoWord struct {
	word  string
	field int // index in strings.Fields of the original text
}

func echoWords(s string) []echoWord {
	var words []echoWord
	for i, field := range strings.Fields(s) {
		for _, w := range normalizeWords(field) {
			words = append(words, echoWord{word: w, field: i})
		}
	}
	return words
}

func normalizeWords(s string) []string {
	var words []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			w := b.String()
			if d, ok := numberWords[w]; ok {
				w = d
			}
			words = append(words, w)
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

// echoPrefix measures the leading echo of transcript against spoken. It
// returns how many transcript words the prefix spans, how many of them
// matched, and the largest share of a single spoken sentence that one matched
// run covers.
func echoPrefix(transcript []string, spoken [][]string) (span, matched int, sentenceShare float64) {
	n := len(transcript)
	if n == 0 || len(spoken) == 0 {
		return 0, 0, 0
	}
	var joined []string
	for _, line := range spoken {
		joined = append(joined, line...)
	}
	run := longestRuns(transcript, joined)
	i := 0
	if run[0] < echoMinRun && n > 1 && run[1] >= echoMinRun {
		i = 1 // one misheard first word
	}
	if run[i] < echoMinRun {
		return 0, 0, 0
	}
	for i < n {
		switch {
		case run[i] >= 2 || (run[i] == 1 && i+1 == n):
			matched += run[i]
			i += run[i]
			span = i
		case i+1 < n && run[i+1] >= 2:
			i++ // one misheard word between matched words
		default:
			return finish(transcript, spoken, span, matched)
		}
	}
	return finish(transcript, spoken, span, matched)
}

func finish(transcript []string, spoken [][]string, span, matched int) (int, int, float64) {
	if matched < echoMinWords {
		return 0, 0, 0
	}
	best := 0.0
	for _, line := range spoken {
		if len(line) == 0 {
			continue
		}
		longest := 0
		for _, r := range longestRuns(transcript[:span], line) {
			longest = max(longest, r)
		}
		best = max(best, float64(longest)/float64(len(line)))
	}
	return span, matched, best
}

// longestRuns returns, for each transcript word, the longest run starting
// there that also occurs contiguously in spoken.
func longestRuns(transcript, spoken []string) []int {
	n, m := len(transcript), len(spoken)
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
	return run
}

// forgetSpoken drops echo state when a conversation begins or is cleared.
// A persona switch keeps it: the same speakers still carry the last reply.
func (p *Pipeline) forgetSpoken() {
	p.spoken.clear()
	p.echoRisk.Store(echoRiskNone)
}

func (p *Pipeline) noteSpoken(text string, at time.Time) {
	if at.IsZero() {
		at = time.Now()
	}
	p.spoken.add(text, at)
}

// notePlayed trims a sentence cut off mid-play to the share that was heard.
func (p *Pipeline) notePlayed(event playbackEvent) {
	if !event.result.Interrupted || event.result.AudioSeconds <= 0 {
		return
	}
	p.spoken.played(event.sentence, event.playElapsed.Seconds()/event.result.AudioSeconds)
}

// filterEchoTranscript removes the persona's own recent speech from a voice
// transcript. It returns the text to admit; empty means the transcript was
// echo only. risk says whether the listen could hold reply audio.
func (p *Pipeline) filterEchoTranscript(text string, now time.Time, risk uint32) string {
	words := echoWords(text)
	plain := make([]string, len(words))
	for i, w := range words {
		plain[i] = w.word
	}
	spoken := p.spoken.since(now.Add(-echoWindow))
	span, matched, share := echoPrefix(plain, spoken)
	if matched == 0 {
		return text
	}
	remaining := len(words) - span
	minRemainder := echoMinRemainder
	if risk == echoRiskNewWords {
		minRemainder = 1
	}
	var kept string
	switch {
	case risk != echoRiskNone && remaining >= minRemainder:
		kept = strings.Join(strings.Fields(text)[words[span].field:], " ")
	case risk != echoRiskNone && remaining < minRemainder:
		kept = ""
	case remaining == 0 && matched >= echoFreshMinWords && share >= echoSentenceShare:
		kept = ""
	default:
		return text
	}
	record := struct {
		TranscriptWords int  `json:"transcript_words"`
		MatchedWords    int  `json:"matched_words"`
		KeptWords       int  `json:"kept_words"`
		AfterBargeIn    bool `json:"after_barge_in"`
		KeptCapture     bool `json:"kept_capture"`
	}{len(words), matched, len(normalizeWords(kept)), risk == echoRiskBargeIn, risk != echoRiskNone}
	// Counts only: no transcript or reply text.
	if data, err := json.Marshal(record); err == nil {
		log.Printf("obey-voice: echo_transcript_dropped %s", data)
	}
	switch {
	case kept != "":
		p.emit(events.Info{Message: "Dropped the reply's own echo from the start of what was heard."})
	case risk == echoRiskBargeIn:
		p.emit(events.Info{Message: "The reply was stopped by its own echo: the mic heard the reply, not you."})
	default:
		p.emit(events.Info{Message: "Ignored speech that repeated the reply (echo)."})
	}
	return kept
}

// markEchoRisk records that the next voice listen may hold reply audio. A
// voice interruption outranks a plain kept capture.
func (p *Pipeline) markEchoRisk(risk uint32) {
	for {
		old := p.echoRisk.Load()
		if old >= risk || p.echoRisk.CompareAndSwap(old, risk) {
			return
		}
	}
}

package pipeline

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
)

// The speaker verdict cannot tell the user from a persona that sounds like
// them, so in enrolled_only an admitted interruption is confirmed by words:
// the newest microphone audio is recognized and compared with what the reply
// has said. Only the reply's own words keep it playing. This needs no
// knowledge of any persona's voice.
const (
	wordCheckWindow   = 4 * audio.SampleRate
	wordCheckInterval = audio.SampleRate * 4 / 10
	// wordCheckTimeout bounds one recognition. A recognizer slower than this
	// falls back to the speaker verdict alone.
	wordCheckTimeout = 1500 * time.Millisecond
	// wordCheckLookback includes a filler or a previous sentence whose sound
	// may still be in the window when this reply starts.
	wordCheckLookback = 10 * time.Second
	// wordNear is how alike two words must be to count as one misheard word;
	// wordSame is how alike a new word must be in two checks to be the same.
	wordNear = 0.5
	wordSame = 0.75
)

const (
	wordGateNew     = "new_words"
	wordGateTimeout = "timeout"
	wordGateError   = "error"
)

// replyWords recognizes microphone audio and knows what the reply has said.
type replyWords struct {
	decode func(context.Context, []float32) (string, error)
	spoken func(since time.Time) [][]string
}

// replyWordCheck is nil when interruptions are not limited to enrolled
// speakers, or when the recognizer cannot decode a finite span.
func (p *Pipeline) replyWordCheck() *replyWords {
	if p.BargeInSpeakerVerdict == nil {
		return nil
	}
	decoder, ok := stt.FiniteDecoder(p.STT)
	if !ok {
		return nil
	}
	return &replyWords{decode: decoder.DecodeSegment, spoken: p.spoken.since}
}

func (r interruptRequest) echoRisk() uint32 {
	if r.Diagnostic.WordGate == wordGateNew {
		return echoRiskNewWords
	}
	return echoRiskBargeIn
}

type heardWords struct {
	total int
	fresh []string
	// clear means the new words stand on their own; otherwise they must be
	// heard again in the next check, since a word cut off by the end of the
	// window or misheard once is common.
	clear bool
	err   error
}

// wordCheck runs one recognition at a time for a single interrupt watcher.
// Only results crosses goroutines.
type wordCheck struct {
	words     *replyWords
	results   chan heardWords
	audio     []float32
	sinceLast int
	running   bool
	started   time.Time
	previous  []string
	candidate *interruptRequest
	held      int
}

func newWordCheck(words *replyWords) *wordCheck {
	if words == nil {
		return nil
	}
	return &wordCheck{words: words, results: make(chan heardWords, 1), sinceLast: wordCheckInterval}
}

// hear keeps the newest audio since the reply began, so the question before
// it is never taken for new words.
func (w *wordCheck) hear(samples []float32, playing *atomic.Pointer[time.Time]) {
	if w == nil || playing.Load() == nil {
		return
	}
	w.sinceLast += len(samples)
	w.audio = append(w.audio, samples...)
	if len(w.audio) >= 2*wordCheckWindow {
		w.audio = append(w.audio[:0], w.audio[len(w.audio)-wordCheckWindow:]...)
	}
}

// due reports whether another recognition may start.
func (w *wordCheck) due() bool {
	return !w.running && w.sinceLast >= wordCheckInterval
}

func (w *wordCheck) start(ctx context.Context, playing *atomic.Pointer[time.Time]) {
	w.running, w.started, w.sinceLast = true, time.Now(), 0
	samples := append([]float32(nil), w.audio[max(0, len(w.audio)-wordCheckWindow):]...)
	since := time.Now().Add(-wordCheckLookback)
	if began := playing.Load(); began != nil {
		since = began.Add(-wordCheckLookback)
	}
	// The reply can end during a check. Let it finish so speech over the
	// last words is still admitted by the join that follows.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wordCheckTimeout)
	go func() {
		defer cancel()
		text, err := w.words.decode(ctx, samples)
		if err != nil {
			w.results <- heardWords{err: err}
			return
		}
		w.results <- compareWithReply(normalizeWords(text), w.words.spoken(since))
	}()
}

// finish applies one result and returns why the reply should stop, or "" to
// keep it playing.
func (w *wordCheck) finish(heard heardWords) string {
	w.running = false
	previous := w.previous
	w.previous = heard.fresh
	switch {
	case heard.err != nil:
		return wordGateError
	case heard.clear || sharesWord(previous, heard.fresh):
		return wordGateNew
	}
	w.held++
	return ""
}

func (w *wordCheck) overdue() bool {
	return w.running && time.Since(w.started) > wordCheckTimeout
}

// close waits for a running recognition so it cannot outlive its recognizer.
func (w *wordCheck) close() (gate string) {
	if w == nil {
		return ""
	}
	if w.running {
		gate = w.finish(<-w.results)
		if gate == wordGateError {
			gate = ""
		}
	}
	return gate
}

func (w *wordCheck) trace() {
	if w == nil || w.held == 0 {
		return
	}
	// Counts only: no samples, transcript or speaker name.
	if data, err := json.Marshal(map[string]int{"checks_held": w.held}); err == nil {
		log.Printf("obey-voice: barge_in_echo_held %s", data)
	}
}

func compareWithReply(heard []string, spoken [][]string) heardWords {
	result := heardWords{total: len(heard)}
	if len(heard) == 0 {
		return result
	}
	var reply []string
	for _, line := range spoken {
		reply = append(reply, line...)
	}
	fresh, matched := newWords(heard, reply)
	if shortLine(heard, spoken) {
		return result
	}
	if len(heard) > 1 && fresh[0] && !fresh[1] {
		fresh[0] = false // cut in half by the start of the window
	}
	run := 0
	for i, isNew := range fresh {
		if !isNew {
			run = 0
			continue
		}
		run++
		result.fresh = append(result.fresh, heard[i])
		if run >= 2 && (i < len(heard)-1 || matched == 0) {
			result.clear = true
		}
	}
	return result
}

// shortLine reports a reply sentence of a word or two heard on its own, too
// short to recognize by its neighbors.
func shortLine(heard []string, spoken [][]string) bool {
	return len(heard) <= 2 && slices.ContainsFunc(spoken, func(line []string) bool {
		return slices.Equal(heard, line)
	})
}

// newWords aligns heard with a stretch of reply and reports, per heard word,
// whether the reply does not account for it, plus how many matched exactly.
// A misheard word is accounted for when it resembles the one it lines up
// with; numbers are written too many ways to compare. Common words match
// almost any reply, so a stretch counts as the reply's own only when it holds
// two exact matches close together.
func newWords(heard, reply []string) (fresh []bool, matched int) {
	const (
		costNear  = 0.4
		costOther = 1.1
		costExtra = 1.0
		costSkip  = 0.35
		maxSkip   = 2 // reply words a recognizer may drop within a stretch
	)
	const (
		stepExtra = iota
		stepSkip
		stepMatch
		stepNear
		stepOther
	)
	n, m := len(heard), len(reply)
	cost := make([]float64, m+1)
	steps := make([][]uint8, n+1)
	steps[0] = make([]uint8, m+1)
	for i := 1; i <= n; i++ {
		steps[i] = make([]uint8, m+1)
		diagonal := cost[0]
		cost[0] = float64(i) * costExtra
		for j := 1; j <= m; j++ {
			best, step := diagonal+costOther, uint8(stepOther)
			switch {
			case heard[i-1] == reply[j-1]:
				best, step = diagonal, stepMatch
			case isNumeric(heard[i-1]) && isNumeric(reply[j-1]), alike(heard[i-1], reply[j-1]) >= wordNear:
				best, step = diagonal+costNear, stepNear
			}
			if c := cost[j] + costExtra; c < best {
				best, step = c, stepExtra
			}
			if c := cost[j-1] + costSkip; c < best {
				best, step = c, stepSkip
			}
			diagonal, cost[j] = cost[j], best
			steps[i][j] = step
		}
	}
	end := 0
	for j := range cost {
		if cost[j] < cost[end] {
			end = j
		}
	}
	fresh = make([]bool, n)
	at := make([]int, n) // reply position per heard word, -1 when none
	exact := make([]bool, n)
	for i, j := n, end; i > 0; {
		step := steps[i][j]
		if step == stepSkip {
			j--
			continue
		}
		i--
		at[i] = -1
		if step != stepExtra {
			j--
			at[i] = j
		}
		exact[i] = step == stepMatch
		fresh[i] = step == stepExtra || step == stepOther
	}
	for from := 0; from < n; {
		to, matches := from, 0
		for ; to < n && (to == from || (at[to] >= 0 && at[to-1] >= 0 && at[to]-at[to-1] <= maxSkip+1)); to++ {
			if exact[to] {
				matches++
			}
		}
		if matches >= 2 {
			matched += matches
		} else {
			for i := from; i < to; i++ {
				fresh[i] = true
			}
		}
		from = to
	}
	for i, word := range heard {
		if isNumeric(word) {
			fresh[i] = false
		}
	}
	return fresh, matched
}

func isNumeric(word string) bool {
	switch word {
	case "hundred", "thousand", "million", "billion", "dollar", "dollars", "percent":
		return true
	}
	return strings.ContainsFunc(word, unicode.IsDigit)
}

// alike is the share of letters two words have in common, in order.
func alike(a, b string) float64 {
	x, y := []rune(a), []rune(b)
	if len(x)+len(y) == 0 {
		return 1
	}
	row := make([]int, len(y)+1)
	for i := range x {
		diagonal := 0
		for j := range y {
			above := row[j+1]
			if x[i] == y[j] {
				row[j+1] = diagonal + 1
			} else {
				row[j+1] = max(above, row[j])
			}
			diagonal = above
		}
	}
	return 2 * float64(row[len(y)]) / float64(len(x)+len(y))
}

func sharesWord(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if alike(x, y) >= wordSame {
				return true
			}
		}
	}
	return false
}

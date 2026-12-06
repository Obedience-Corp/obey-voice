package pipeline

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func resultInterrupted(audioSeconds float64) audio.PlaybackResult {
	return audio.PlaybackResult{Interrupted: true, AudioSeconds: audioSeconds}
}

var spokenSentences = []string{
	"I found it.",
	"The problem is in chaining.",
	"Let me test the fix before I change anything else.",
	"Should I delete the feature branch?",
	"I'll set a timer for ten minutes.",
}

func spokenPipeline(at time.Time) *Pipeline {
	p := &Pipeline{Events: events.NewBus()}
	for _, s := range spokenSentences {
		p.noteSpoken(s, at)
	}
	return p
}

func TestFilterEchoTranscript(t *testing.T) {
	cases := []struct {
		name, transcript string
		risk             uint32
		want             string
	}{
		// Echo audio can be in the buffer.
		{"exact echo", "the problem is in chaining", echoRiskBargeIn, ""},
		{"punctuation and case", "The Problem... is IN chaining!", echoRiskKept, ""},
		{"across sentences", "in chaining, let me test the fix", echoRiskBargeIn, ""},
		{"one misheard word", "let me test the fix before I changed anything else", echoRiskBargeIn, ""},
		{"echo then the user's words", "the problem is in chaining, no wait cancel", echoRiskBargeIn, "no wait cancel"},
		{"echo then one stray word", "the problem is in chaining okay", echoRiskBargeIn, ""},
		{"quoted inside a new sentence", "no wait the problem is in chaining because the parser drops tokens", echoRiskBargeIn,
			"no wait the problem is in chaining because the parser drops tokens"},
		{"short reply", "yes", echoRiskBargeIn, "yes"},
		{"three echoed words", "test the fix", echoRiskBargeIn, "test the fix"},
		{"answer sharing three words", "yes delete the branch", echoRiskBargeIn, "yes delete the branch"},
		{"number words match digits", "set a timer for 10 minutes", echoRiskKept, ""},
		// A fresh listen after the reply finished.
		{"confirmation read-back", "delete the feature branch", echoRiskNone, "delete the feature branch"},
		{"repeated command", "set a timer for ten minutes", echoRiskNone, "set a timer for ten minutes"},
		{"short echo on a fresh listen", "the problem is in chaining", echoRiskNone, "the problem is in chaining"},
		{"whole long sentence on a fresh listen", "let me test the fix before I change anything else", echoRiskNone, ""},
		{"long echo plus words on a fresh listen", "let me test the fix before I change anything else and then ship it", echoRiskNone,
			"let me test the fix before I change anything else and then ship it"},
	}
	now := time.Now()
	for _, tc := range cases {
		p := spokenPipeline(now)
		if got := p.filterEchoTranscript(tc.transcript, now, tc.risk); got != tc.want {
			t.Errorf("%s: kept %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFilterEchoTranscriptOnlyWithinWindow(t *testing.T) {
	now := time.Now()
	p := spokenPipeline(now.Add(-echoWindow - time.Second))
	if got := p.filterEchoTranscript("the problem is in chaining", now, echoRiskBargeIn); got == "" {
		t.Fatal("speech older than the window matched as echo")
	}
	p = spokenPipeline(now.Add(-30 * time.Second))
	if got := p.filterEchoTranscript("the problem is in chaining", now, echoRiskBargeIn); got != "" {
		t.Fatal("recent speech did not match as echo")
	}
}

func TestInterruptedSentenceKeepsOnlyWhatPlayed(t *testing.T) {
	now := time.Now()
	p := &Pipeline{}
	sentence := "Let me test the fix before I change anything else."
	p.noteSpoken(sentence, now)
	p.notePlayed(playbackEvent{sentence: sentence, playElapsed: 500 * time.Millisecond})
	p.notePlayed(playbackEvent{sentence: sentence, playElapsed: time.Second, result: resultInterrupted(4)})
	if got := p.filterEchoTranscript("before I change anything else", now, echoRiskBargeIn); got == "" {
		t.Fatal("the unplayed end of an interrupted sentence matched as echo")
	}
	if got := p.filterEchoTranscript("let me test the", now, echoRiskBargeIn); got != "" {
		t.Fatalf("the played start of the sentence was kept: %q", got)
	}
}

func TestEchoAfterBargeInSaysTheReplyStoppedItself(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	var infos []string
	p := spokenPipeline(time.Now())
	events.Subscribe(p.Events, func(e events.Info) { infos = append(infos, e.Message) })
	if got := p.filterEchoTranscript("The problem is in chaining.", time.Now(), echoRiskBargeIn); got != "" {
		t.Fatal("echo was not dropped")
	}
	if len(infos) != 1 || !strings.Contains(infos[0], "stopped by its own echo") {
		t.Fatalf("Info = %v, want the stopped-by-echo notice", infos)
	}
	logged := buf.String()
	if !strings.Contains(logged, "echo_transcript_dropped") || !strings.Contains(logged, `"after_barge_in":true`) {
		t.Fatalf("log = %q", logged)
	}
	if strings.Contains(logged, "chaining") {
		t.Fatal("echo log carried transcript text")
	}
}

func TestRunTurnStripsEchoAndKeepsUserSpeech(t *testing.T) {
	brainProvider := &countingBrain{fakeBrain: fakeBrain{chunks: []string{"ok"}}}
	stt := &fakeSTT{text: "The problem is in chaining."}
	var inputs []string
	p := spokenPipeline(time.Now())
	p.STT, p.Brain, p.VAD, p.Capture = stt, brainProvider, &fakeVAD{}, newFakeCapture()
	events.Subscribe(p.Events, func(e events.UserInput) { inputs = append(inputs, e.Text) })

	p.markEchoRisk(echoRiskBargeIn)
	if text, err := p.RunTurn(context.Background()); err != nil || text != "" {
		t.Fatalf("echo turn = %q, %v; want dropped", text, err)
	}
	if brainProvider.streams.Load() != 0 || len(inputs) != 0 {
		t.Fatal("echo transcript was admitted as the user's words")
	}

	p.markEchoRisk(echoRiskBargeIn)
	stt.text = "The problem is in chaining. No wait, cancel that."
	if _, err := p.RunTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 1 || inputs[0] != "No wait, cancel that." {
		t.Fatalf("admitted %q, want only the user's words", inputs)
	}
}

// The listen after an interruption consumes its mark even when it heard
// nothing, so a later listen counts as fresh.
func TestEmptyListenAfterBargeInConsumesTheMark(t *testing.T) {
	stt := &fakeSTT{}
	brainProvider := &countingBrain{fakeBrain: fakeBrain{chunks: []string{"ok"}}}
	p := spokenPipeline(time.Now())
	p.STT, p.Brain, p.VAD, p.Capture = stt, brainProvider, &fakeVAD{}, newFakeCapture()
	p.markEchoRisk(echoRiskBargeIn)
	if text, err := p.RunTurn(context.Background()); err != nil || text != "" {
		t.Fatalf("empty listen = %q, %v", text, err)
	}
	if p.echoRisk.Load() != echoRiskNone {
		t.Fatal("an empty listen left the echo mark set")
	}
	stt.text = "the problem is in chaining"
	if _, err := p.RunTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	if brainProvider.streams.Load() != 1 {
		t.Fatal("a fresh short read-back was dropped as echo")
	}
}

func TestTypedInputIsNeverEchoFiltered(t *testing.T) {
	brainProvider := &countingBrain{fakeBrain: fakeBrain{chunks: []string{"ok"}}}
	p := spokenPipeline(time.Now())
	p.Brain = brainProvider
	p.markEchoRisk(echoRiskBargeIn)
	if err := p.RunTurnTextMode(context.Background(), "Let me test the fix before I change anything else."); err != nil {
		t.Fatal(err)
	}
	if brainProvider.streams.Load() != 1 {
		t.Fatal("typed text repeating the reply was filtered")
	}
	if p.echoRisk.Load() != echoRiskNone {
		t.Fatal("typed input left the echo mark for a later voice transcript")
	}
}

func TestClearConversationForgetsSpokenText(t *testing.T) {
	p := spokenPipeline(time.Now())
	p.markEchoRisk(echoRiskKept)
	if err := p.BeginConversationIdentity("echo-test"); err != nil {
		t.Fatal(err)
	}
	if got := p.filterEchoTranscript("the problem is in chaining", time.Now(), echoRiskBargeIn); got == "" {
		t.Fatal("a new conversation still matched the old reply")
	}
	if p.echoRisk.Load() != echoRiskNone {
		t.Fatal("a new conversation kept the echo mark")
	}
}

// The spoken record comes from playback itself: a reply that played in one
// turn is echo when the next voice transcript repeats a whole sentence of it.
func TestPlayedReplyIsRecordedForEchoMatching(t *testing.T) {
	player := newFakePlayer(5 * time.Millisecond)
	defer player.Close()
	brainProvider := &countingBrain{fakeBrain: fakeBrain{chunks: []string{strings.Join(spokenSentences, " ")}}}
	stt := &fakeSTT{text: "hello there"}
	p := &Pipeline{STT: stt, Brain: brainProvider, TTS: &fakeTTS{delay: time.Millisecond}, Player: player, VAD: &fakeVAD{}, Capture: newFakeCapture(), Events: events.NewBus()}
	if _, err := p.RunTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	stt.text = "let me test the fix before I change anything else"
	if text, err := p.RunTurn(context.Background()); err != nil || text != "" {
		t.Fatalf("echo of the played reply = %q, %v; want dropped", text, err)
	}
	if brainProvider.streams.Load() != 1 {
		t.Fatal("echo of the played reply reached the model")
	}
}

package pipeline

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

const spokenReply = "I found it. The problem is in chaining. Let me test the fix before I change anything else. Do you want me to run the tests?"

func TestEchoMatch(t *testing.T) {
	spoken := normalizeWords(spokenReply)
	cases := []struct {
		name, transcript string
		echo             bool
	}{
		{"exact echo", "the problem is in chaining", true},
		{"punctuation and case", "The Problem... is IN chaining!", true},
		{"across sentences", "in chaining, let me test the fix", true},
		{"one misheard word", "let me test the fix before i changed anything else", true},
		{"quoted inside a new sentence", "no wait the problem is in chaining because the parser drops tokens", false},
		{"short reply", "yes", false},
		{"short words from the reply", "test the fix", false},
		{"new words", "can you also check the logs from yesterday", false},
		{"four-word answer sharing three words", "yes run the tests", false},
	}
	for _, tc := range cases {
		if _, echo := echoMatch(normalizeWords(tc.transcript), spoken); echo != tc.echo {
			t.Errorf("%s: echo = %v, want %v", tc.name, echo, tc.echo)
		}
	}
}

func TestDropEchoTranscriptOnlyWithinWindow(t *testing.T) {
	now := time.Now()
	p := &Pipeline{}
	p.noteSpoken(spokenReply, now.Add(-echoWindow-time.Second))
	if p.dropEchoTranscript("the problem is in chaining", now, false) {
		t.Fatal("speech older than the window matched as echo")
	}
	p.noteSpoken(spokenReply, now.Add(-30*time.Second))
	if !p.dropEchoTranscript("the problem is in chaining", now, false) {
		t.Fatal("recent speech did not match as echo")
	}
}

func TestEchoAfterBargeInSaysTheReplyStoppedItself(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	var infos []string
	bus := events.NewBus()
	events.Subscribe(bus, func(e events.Info) { infos = append(infos, e.Message) })
	p := &Pipeline{Events: bus}
	p.noteSpoken(spokenReply, time.Now())
	if !p.dropEchoTranscript("The problem is in chaining.", time.Now(), true) {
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

// The listen after an interruption consumes its mark even when it heard
// nothing, so a later echo is not reported as that interruption's cause.
func TestEmptyListenAfterBargeInConsumesTheMark(t *testing.T) {
	var infos []string
	bus := events.NewBus()
	events.Subscribe(bus, func(e events.Info) { infos = append(infos, e.Message) })
	stt := &fakeSTT{}
	p := &Pipeline{STT: stt, Brain: &countingBrain{}, VAD: &fakeVAD{}, Capture: newFakeCapture(), Events: bus}
	p.noteSpoken(spokenReply, time.Now())
	p.bargedIn.Store(true)
	if text, err := p.RunTurn(context.Background()); err != nil || text != "" {
		t.Fatalf("empty listen = %q, %v", text, err)
	}
	if p.bargedIn.Load() {
		t.Fatal("an empty listen left the barge-in mark set")
	}
	stt.text = "the problem is in chaining"
	if _, err := p.RunTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || strings.Contains(infos[0], "stopped by its own echo") {
		t.Fatalf("Info = %v, want the plain echo notice", infos)
	}
}

func TestRunTurnDropsEchoTranscriptAndKeepsUserSpeech(t *testing.T) {
	brainProvider := &countingBrain{fakeBrain: fakeBrain{chunks: []string{"ok"}}}
	stt := &fakeSTT{text: "The problem is in chaining."}
	var inputs []string
	bus := events.NewBus()
	events.Subscribe(bus, func(e events.UserInput) { inputs = append(inputs, e.Text) })
	p := &Pipeline{STT: stt, Brain: brainProvider, VAD: &fakeVAD{}, Capture: newFakeCapture(), Events: bus}
	p.noteSpoken(spokenReply, time.Now())

	text, err := p.RunTurn(context.Background())
	if err != nil || text != "" {
		t.Fatalf("echo turn = %q, %v; want dropped", text, err)
	}
	if brainProvider.streams.Load() != 0 || len(inputs) != 0 {
		t.Fatal("echo transcript was admitted as the user's words")
	}

	stt.text = "Stop, the problem is in chaining because the parser drops tokens."
	if text, err = p.RunTurn(context.Background()); err != nil || text == "" {
		t.Fatalf("user turn = %q, %v; want admitted", text, err)
	}
	if brainProvider.streams.Load() != 1 || len(inputs) != 1 {
		t.Fatal("a user quoting part of the reply was not admitted")
	}
}

func TestTypedInputIsNeverEchoFiltered(t *testing.T) {
	brainProvider := &countingBrain{fakeBrain: fakeBrain{chunks: []string{"ok"}}}
	p := &Pipeline{Brain: brainProvider, Events: events.NewBus()}
	p.noteSpoken(spokenReply, time.Now())
	p.bargedIn.Store(true)
	if err := p.RunTurnTextMode(context.Background(), "The problem is in chaining."); err != nil {
		t.Fatal(err)
	}
	if brainProvider.streams.Load() != 1 {
		t.Fatal("typed text repeating the reply was filtered")
	}
	if p.bargedIn.Load() {
		t.Fatal("typed input left the barge-in mark for a later voice transcript")
	}
}

// The spoken record comes from playback itself: a reply that played in one
// turn is echo when the next voice transcript repeats it.
func TestPlayedReplyIsRecordedForEchoMatching(t *testing.T) {
	player := newFakePlayer(5 * time.Millisecond)
	defer player.Close()
	brainProvider := &countingBrain{fakeBrain: fakeBrain{chunks: []string{spokenReply}}}
	stt := &fakeSTT{text: "hello there"}
	p := &Pipeline{STT: stt, Brain: brainProvider, TTS: &fakeTTS{delay: time.Millisecond}, Player: player, VAD: &fakeVAD{}, Capture: newFakeCapture(), Events: events.NewBus()}
	if _, err := p.RunTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	stt.text = "let me test the fix before I change"
	if text, err := p.RunTurn(context.Background()); err != nil || text != "" {
		t.Fatalf("echo of the played reply = %q, %v; want dropped", text, err)
	}
	if brainProvider.streams.Load() != 1 {
		t.Fatal("echo of the played reply reached the model")
	}
}

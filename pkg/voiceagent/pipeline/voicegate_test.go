package pipeline

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/textclean"
)

func TestVoiceGateRegions(t *testing.T) {
	cases := map[string]struct {
		segments   []string // fed in order to one gate, as a turn would
		wantKept   []string
		wantLeaked int
	}{
		"clean text untouched": {
			segments: []string{"I think efficiency is overrated, honestly."},
			wantKept: []string{"I think efficiency is overrated, honestly."},
		},
		"tool payload suppressed with its marker": {
			segments: []string{
				"Called the Bash tool with the following input: {\"command\":\"grep -rn x\"}\n" +
					"Result of calling the Bash tool:\n" +
					"internal/brain/brain.go:269: fallback\n" +
					"Process exited with code 0\n" +
					"Final output: nothing",
			},
			wantKept:   []string{""},
			wantLeaked: 5,
		},
		"prose after payload resumes speech": {
			segments: []string{
				"Called the Bash tool with input x\nProcess exited with code 0\nSo it turns out there is nothing there.",
			},
			wantKept:   []string{"So it turns out there is nothing there."},
			wantLeaked: 2,
		},
		"fenced body suppressed": {
			segments: []string{"Here is the fix.\n```go\nfmt.Println(secret)\n```\nThat should do it."},
			wantKept: []string{"Here is the fix.\nThat should do it."},
			// fence open, body, fence close
			wantLeaked: 3,
		},
		"inline fenced span suppressed": {
			segments:   []string{"Run ```rm -rf /``` now."},
			wantKept:   []string{""},
			wantLeaked: 1,
		},
		"region spans segments": {
			// The B4 streaming shape: the marker and its payload arrive as
			// separate sentence segments, so the region must persist.
			segments:   []string{"Called the Bash tool with input x.", "Process exited with code 0", "Anyway, what were you saying?"},
			wantKept:   []string{"", "", "Anyway, what were you saying?"},
			wantLeaked: 2,
		},
		"fence spans segments": {
			segments:   []string{"Look at this.", "```", "rm -rf /", "```", "Pretty bad, right?"},
			wantKept:   []string{"Look at this.", "", "", "", "Pretty bad, right?"},
			wantLeaked: 3,
		},
		// A payload line that happens to read like a sentence closes the
		// region early. Default-deny has to catch what follows on its own
		// merits, or the leak simply moves one line down.
		"payload after an early prose exit stays unspoken": {
			segments: []string{
				"Result of calling the Read tool:\n" +
					"The user has admin access to the system.\n" +
					"root:x:0:0:root:/root\n" +
					"AWS_SECRET_KEY=abc123",
			},
			wantKept:   []string{"The user has admin access to the system."},
			wantLeaked: 3,
		},
		// Enumerating narration phrasings is a losing game; these are caught
		// as non-speech rather than as known markers.
		"unanticipated narration phrasing": {
			segments:   []string{"Let me run that.\nTool result: root:x:0:0:root\nRunning: cat /etc/shadow\nDone."},
			wantKept:   []string{"Let me run that.\nDone."},
			wantLeaked: 2,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			g := &voiceGate{}
			leaked := 0
			for i, seg := range tc.segments {
				kept, n := g.filter(seg)
				leaked += n
				if kept != tc.wantKept[i] {
					t.Fatalf("segment %d kept = %q, want %q", i, kept, tc.wantKept[i])
				}
			}
			if leaked != tc.wantLeaked {
				t.Fatalf("leaked = %d, want %d", leaked, tc.wantLeaked)
			}
		})
	}
}

// The whole-reply speech path, exercised through the real function rather than
// a copy of its body, so the two cannot drift.
func TestThinkBlockIsNotSpoken(t *testing.T) {
	text := "<think>The user says \"speaker-2: Hi santa\". Plan a greeting.</think>\nHello speaker-2! It's a wonderful day."
	p := &Pipeline{Events: events.NewBus()}
	kept := p.gateForSpeech(text, newTurnMetrics())
	if strings.Contains(kept, "Plan a greeting") || strings.Contains(strings.ToLower(kept), "<think") {
		t.Fatalf("think leaked into speech: %q", kept)
	}
	if !strings.Contains(kept, "Hello speaker-2") {
		t.Fatalf("spoken reply missing: %q", kept)
	}
}

func TestThinkFilterSpansSegmentsLikeAFence(t *testing.T) {
	var f textclean.ThinkFilter
	g := &voiceGate{}
	segs := []string{
		`<think>The user says "speaker-2: Hi santa".`,
		"This is a greeting.",
		"</think>",
		"Hello speaker-2! It's a wonderful day.",
	}
	var spoken []string
	for _, seg := range segs {
		kept, _ := g.filter(f.Feed(seg))
		if strings.TrimSpace(kept) != "" {
			spoken = append(spoken, kept)
		}
	}
	if len(spoken) != 1 || spoken[0] != "Hello speaker-2! It's a wonderful day." {
		t.Fatalf("spoken = %q, want only the reply", spoken)
	}
}

// The transcript streamResponse returns becomes the assistant turn in history.
// Reasoning that survives there is read back by the model on every following
// turn — it pays the tokens again and learns the block belongs in its reply.
func TestStreamResponseKeepsThinkOutOfTranscript(t *testing.T) {
	provider := &progressiveFakeTTS{}
	player := newFakePlayer(time.Millisecond)
	defer player.Close()
	p := &Pipeline{TTS: provider, Player: player, Events: events.NewBus()}

	metrics := newTurnMetrics()
	turn := p.newTurnConductor(metrics)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stream := scriptedStream(ctx, []string{
		`<think>The user says "speaker-2: Hi santa". `,
		"Plan a warm greeting. ",
		"</think>\n",
		"Hello speaker-2! ",
		"It's a wonderful day.",
	}, nil)

	response, interrupted, err := p.streamResponse(ctx, cancel, stream, false, metrics, turn, nil)
	if err != nil {
		t.Fatalf("streamResponse: %v", err)
	}
	if interrupted {
		t.Fatal("unexpected interrupt")
	}
	for _, leak := range []string{"<think", "</think", "Plan a warm greeting", "The user says"} {
		if strings.Contains(response, leak) {
			t.Errorf("transcript carries %q: %q", leak, response)
		}
	}
	if !strings.Contains(response, "Hello speaker-2") || !strings.Contains(response, "wonderful day") {
		t.Fatalf("transcript lost the spoken reply: %q", response)
	}
	for _, call := range provider.Calls() {
		if strings.Contains(call, "Plan a warm greeting") || strings.Contains(strings.ToLower(call), "<think") {
			t.Errorf("think reached TTS: %q", call)
		}
	}
}

// ThinkFilter.Feed holds a trailing tag prefix across segments. When the turn
// ends on one, streamResponse must drain it rather than leave it stranded — and
// must not speak a tag the model never finished writing.
func TestStreamResponseDrainsHeldThinkPrefix(t *testing.T) {
	tests := map[string]struct {
		chunks []string
		want   string
	}{
		"unfinished tag is not spoken": {
			chunks: []string{"The answer is ready. ", "<thi"},
			want:   "The answer is ready.",
		},
		"trailing comparison keeps the reply": {
			chunks: []string{"The threshold is <"},
			want:   "The threshold is",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			provider := &progressiveFakeTTS{}
			player := newFakePlayer(time.Millisecond)
			defer player.Close()
			p := &Pipeline{TTS: provider, Player: player, Events: events.NewBus()}

			metrics := newTurnMetrics()
			turn := p.newTurnConductor(metrics)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			response, _, err := p.streamResponse(ctx, cancel, scriptedStream(ctx, tt.chunks, nil), false, metrics, turn, nil)
			if err != nil {
				t.Fatalf("streamResponse: %v", err)
			}
			if response != tt.want {
				t.Fatalf("transcript = %q, want %q", response, tt.want)
			}
			for _, call := range provider.Calls() {
				if strings.Contains(call, "<") {
					t.Errorf("half-written tag reached TTS: %q", call)
				}
			}
		})
	}
}

func TestVoiceGateToolRegionCapEndsSuppression(t *testing.T) {
	// A model that never returns to prose must not mute the rest of the turn.
	g := &voiceGate{}
	g.filter("Called the Bash tool with input x")
	for range regionLineCap + 1 {
		g.filter("noise")
	}
	if g.inTool {
		t.Fatal("tool region never closed; the rest of the turn would be silent")
	}
}

func TestVoiceGateUnclosedFenceDoesNotMuteTheTurn(t *testing.T) {
	// Models emit unbalanced fences (truncation, a cancelled stream). Staying
	// in the fence region would silence every later segment of the turn — a
	// worse failure than the leak the gate exists to stop.
	g := &voiceGate{}
	g.filter("Here is the code.\n```\nsecret")
	kept, _ := g.filter("Anyway, what were you saying about lunch?")
	if kept != "Anyway, what were you saying about lunch?" {
		t.Fatalf("speech after an unclosed fence = %q, want it spoken", kept)
	}
}

func TestVoiceGateSpeaksOrdinaryConversation(t *testing.T) {
	// Default-deny is only acceptable if normal speech passes untouched —
	// including short interjections, numeric shapes that resemble machine
	// output, and coding-agent dialogue (money, comparisons, inline code,
	// single-segment paths, H:M:S times).
	for _, line := range []string{
		"I think efficiency is overrated, honestly.",
		"Sure!",
		"Okay.",
		"The meeting is at 3:30 tomorrow, right?",
		"You said you wanted the ratio to be 3:1.",
		"I read chapter 4 last night — it was good.",
		"She/they pronouns, by the way.",
		"Call me back at 555-1234.",
		"The answer is 42.",
		"No — I disagree completely.",
		// Review-requested false positives on #207 — must keep speaking.
		"That costs $5.",
		"Use the `grep` command carefully.",
		"If the temperature is > 100, stop.",
		"When n < 3 we bail out.",
		"The race finished at 1:23:45.",
		"Meet me at 12:30:00 sharp.",
		"I put the file in /tmp for now.",
	} {
		g := &voiceGate{}
		kept, dropped := g.filter(line)
		if kept != line || dropped != 0 {
			t.Errorf("ordinary speech was filtered: %q -> kept %q, dropped %d", line, kept, dropped)
		}
	}
}

func TestVoiceGateSpeaksStandaloneNumericReply(t *testing.T) {
	for _, line := range []string{"4.", "+4", "-4.5", "$5", "12.5%", "+25%", "12:30", "1:23:45", "1000", "1,000"} {
		g := &voiceGate{}
		kept, dropped := g.filter(line)
		if kept != line || dropped != 0 {
			t.Errorf("numeric speech was filtered: %q -> kept %q, dropped %d", line, kept, dropped)
		}
	}
	g := &voiceGate{}
	if kept, _ := g.filter("```\n4.\n```"); kept != "" {
		t.Fatalf("numeric fenced payload leaked: %q", kept)
	}
	g = &voiceGate{}
	if kept, _ := g.filter("Called the Bash tool\n4.\nThat is all I have."); strings.Contains(kept, "4.") {
		t.Fatalf("numeric tool payload leaked: %q", kept)
	}
	for _, line := range []string{"4...", "1:2", "12..5"} {
		if kept, _ := (&voiceGate{}).filter(line); kept != "" {
			t.Errorf("malformed numeric output was spoken: %q -> %q", line, kept)
		}
	}
}

func TestRunTurnVoiceGateSpeaksStandaloneNumericReply(t *testing.T) {
	player := newFakePlayer(time.Millisecond)
	defer player.Close()
	tts := &fakeTTS{}
	p := &Pipeline{STT: &fakeSTT{text: "choose"}, Brain: &fakeBrain{chunks: []string{"4."}}, TTS: tts, Player: player, Capture: newFakeCapture(), VAD: &fakeVAD{}, Events: events.NewBus()}
	if _, err := p.RunTurn(context.Background()); err != nil {
		t.Fatalf("RunTurn() error = %v", err)
	}
	if got := strings.Join(tts.Texts(), " "); !strings.Contains(got, "4.") {
		t.Fatalf("voice numeric reply was not synthesized: %q", got)
	}
}

func TestRunTurnTextModeVoiceGateSpeaksStandaloneNumericReply(t *testing.T) {
	player := newFakePlayer(time.Millisecond)
	defer player.Close()
	tts := &fakeTTS{}
	p := &Pipeline{Brain: &fakeBrain{chunks: []string{"4."}}, TTS: tts, Player: player, Events: events.NewBus()}
	if err := p.RunTurnTextMode(context.Background(), "choose"); err != nil {
		t.Fatalf("RunTurnTextMode() error = %v", err)
	}
	if got := strings.Join(tts.Texts(), " "); !strings.Contains(got, "4.") {
		t.Fatalf("text-mode numeric reply was not synthesized: %q", got)
	}
}

// TestRunTurnVoiceGateKeepsPayloadOutOfTTS is the B4 invariant end-to-end over
// the real streaming path: a multi-line tool transcript and a fenced block are
// narrated into the reply, and none of their payload may reach TTS while the
// reply itself still lands in the transcript.
func TestRunTurnVoiceGateKeepsPayloadOutOfTTS(t *testing.T) {
	bus := events.NewBus()
	var response events.ResponseReady
	responseSeen := make(chan struct{}, 1)
	events.Subscribe(bus, func(e events.ResponseReady) {
		response = e
		select {
		case responseSeen <- struct{}{}:
		default:
		}
	})
	var metrics events.TurnMetrics
	metricsSeen := make(chan struct{}, 1)
	events.Subscribe(bus, func(e events.TurnMetrics) {
		metrics = e
		select {
		case metricsSeen <- struct{}{}:
		default:
		}
	})

	player := newFakePlayer(10 * time.Millisecond)
	defer player.Close()
	tts := &fakeTTS{}

	reply := "Let me look into that for you. " +
		"Called the Bash tool with the following input: {\"command\":\"cat /etc/passwd\"}\n" +
		"Result of calling the Bash tool:\n" +
		"root:x:0:0:root:/root:/bin/bash\n" +
		"Process exited with code 0\n" +
		"So there was nothing interesting in there. " +
		"Here is the snippet.\n```go\nfmt.Println(apiKey)\n```\nThat is all I have."

	p := &Pipeline{
		STT:     &fakeSTT{text: "check that file"},
		Brain:   &fakeBrain{chunks: []string{reply}},
		TTS:     tts,
		Player:  player,
		Capture: newFakeCapture(),
		VAD:     &fakeVAD{},
		Events:  bus,
	}

	if _, err := p.RunTurn(context.Background()); err != nil {
		t.Fatalf("RunTurn() error = %v", err)
	}

	select {
	case <-responseSeen:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for ResponseReady")
	}
	if !strings.Contains(response.Response, "Called the Bash tool") {
		t.Fatalf("transcript must keep the reply, got %q", response.Response)
	}

	spoken := strings.Join(tts.Texts(), "\n")
	if spoken == "" {
		t.Fatal("clean sentences should still be spoken")
	}
	// Markers, payload lines, and fenced bodies alike.
	for _, leak := range []string{
		"Called the", "Result of calling", "cat /etc/passwd",
		"root:x:0:0", "exited with code", "fmt.Println", "apiKey",
	} {
		if strings.Contains(spoken, leak) {
			t.Fatalf("tool/fence content reached TTS: %q in %q", leak, spoken)
		}
	}
	for _, want := range []string{"Let me look into that", "nothing interesting", "That is all I have"} {
		if !strings.Contains(spoken, want) {
			t.Fatalf("conversational text was not spoken: %q missing from %q", want, spoken)
		}
	}

	select {
	case <-metricsSeen:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for TurnMetrics")
	}
	if metrics.ToolLeakLines == 0 {
		t.Fatal("TurnMetrics.ToolLeakLines = 0, want the suppressed lines counted")
	}
}

// The chat-only contract (send-code-blocks-and-paths-20261204-223706): a
// streamed reply's fenced code and file paths land in the transcript for the
// user to read and copy, while the voice gate keeps them out of the spoken
// batch. The bubble and the speech are judged by different destinations, not
// by one cleaned string.
func TestStreamedReplyKeepsCodeBlocksAndPathsInTranscript(t *testing.T) {
	bus := events.NewBus()
	var response events.ResponseReady
	responseSeen := make(chan struct{}, 1)
	events.Subscribe(bus, func(e events.ResponseReady) {
		response = e
		select {
		case responseSeen <- struct{}{}:
		default:
		}
	})

	player := newFakePlayer(10 * time.Millisecond)
	defer player.Close()
	tts := &fakeTTS{}

	reply := "Here is the fix.\n```go\nfmt.Println(apiKey)\n```\n" +
		"It lives in pkg/voiceagent/pipeline/voicegate.go.\nThat is all I have."

	p := &Pipeline{
		STT:     &fakeSTT{text: "show me the fix"},
		Brain:   &fakeBrain{chunks: []string{reply}},
		TTS:     tts,
		Player:  player,
		Capture: newFakeCapture(),
		VAD:     &fakeVAD{},
		Events:  bus,
	}

	if _, err := p.RunTurn(context.Background()); err != nil {
		t.Fatalf("RunTurn() error = %v", err)
	}

	select {
	case <-responseSeen:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for ResponseReady")
	}
	// The segmenter splits on the period inside fmt.Println and rejoins with
	// a space; the assertion is that the code survives, not its exact spacing.
	for _, want := range []string{"```go", "Println(apiKey)", "pkg/voiceagent/pipeline/voicegate.go"} {
		if !strings.Contains(response.Response, want) {
			t.Fatalf("transcript lost %q: %q", want, response.Response)
		}
	}
	spoken := strings.Join(tts.Texts(), "\n")
	for _, leak := range []string{"```", "fmt.Println", "apiKey", "voicegate.go"} {
		if strings.Contains(spoken, leak) {
			t.Fatalf("code/path content reached TTS: %q in %q", leak, spoken)
		}
	}
	for _, want := range []string{"Here is the fix", "That is all I have"} {
		if !strings.Contains(spoken, want) {
			t.Fatalf("conversational text was not spoken: %q missing from %q", want, spoken)
		}
	}
}

// TestRunTurnTextModeVoiceGateSkipsAllLeakReply: a reply that is entirely tool
// syntax is not spoken at all, but the turn still completes with the raw text.
func TestRunTurnTextModeVoiceGateSkipsAllLeakReply(t *testing.T) {
	bus := events.NewBus()
	var response events.ResponseReady
	responseSeen := make(chan struct{}, 1)
	events.Subscribe(bus, func(e events.ResponseReady) {
		response = e
		select {
		case responseSeen <- struct{}{}:
		default:
		}
	})

	player := newFakePlayer(10 * time.Millisecond)
	defer player.Close()
	tts := &fakeTTS{}

	p := &Pipeline{
		Brain:  &fakeBrain{chunks: []string{"Called the Bash tool with the following input: {\"command\":\"ls\"}\nProcess exited with code 0"}},
		TTS:    tts,
		Player: player,
		Events: bus,
	}

	if err := p.RunTurnTextMode(context.Background(), "list files"); err != nil {
		t.Fatalf("RunTurnTextMode() error = %v", err)
	}

	select {
	case <-responseSeen:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for ResponseReady")
	}
	if !strings.Contains(response.Response, "Called the Bash tool") {
		t.Fatalf("transcript must keep the reply, got %q", response.Response)
	}
	if got := tts.Texts(); len(got) != 0 {
		t.Fatalf("all-leak reply must not be synthesized, TTS got %q", got)
	}
}

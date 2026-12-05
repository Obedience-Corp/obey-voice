package personaruntime

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/testmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
)

// stopAfterFirstText runs input as a turn and stops it once its first text
// is read. It returns the text the turn read.
func (c *localConversation) stopAfterFirstText(input string) string {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 30*time.Second)
	defer cancel()
	turnCtx, interrupt := context.WithCancel(ctx)
	var once sync.Once
	var mu sync.Mutex
	var read strings.Builder
	unsubscribe := events.SubscribeDetachable(c.p.Events, func(e events.ResponseDelta) {
		mu.Lock()
		read.WriteString(e.Text)
		mu.Unlock()
		once.Do(interrupt)
	})
	defer unsubscribe()
	if err := c.p.RunTurnTextMode(turnCtx, input); err == nil {
		c.t.Fatal("stopped turn reported success")
	}
	mu.Lock()
	defer mu.Unlock()
	return read.String()
}

// stopOnceSent runs input as a turn and stops it once sent reports that its
// request reached the provider.
func (c *localConversation) stopOnceSent(input string, sent func() bool) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 30*time.Second)
	defer cancel()
	turnCtx, interrupt := context.WithCancel(ctx)
	go func() {
		for !sent() && turnCtx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
		}
		interrupt()
	}()
	if err := c.p.RunTurnTextMode(turnCtx, input); err == nil {
		c.t.Fatal("stopped turn reported success")
	}
}

// lastOllamaRequest renders the last request Ollama was sent.
func (c *localConversation) lastOllamaRequest() string {
	c.t.Helper()
	bodies := c.requests()
	if len(bodies) == 0 {
		c.t.Fatal("Ollama was sent nothing")
	}
	return requestLog(c.t, bodies[len(bodies)-1:])
}

func (c *localConversation) sayWith(refs []chatmedia.Ref, input string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 30*time.Second)
	defer cancel()
	if err := c.p.RunTurnTextMode(chatmedia.WithInput(ctx, refs), input); err != nil {
		c.t.Fatalf("%q: %v", input, err)
	}
}

func countTurns(turns []brain.Turn, match func(brain.Turn) bool) int {
	n := 0
	for _, turn := range turns {
		if match(turn) {
			n++
		}
	}
	return n
}

// saidLine is a line of the conversation as its speaker said it.
type saidLine struct{ Speaker, Content string }

// spokenLines are the user's lines and the personas' replies, without the
// tool traffic between them.
func spokenLines(turns []brain.Turn) []saidLine {
	var out []saidLine
	for _, t := range turns {
		switch {
		case t.Role == "user":
			out = append(out, saidLine{"user", t.Content})
		case t.Role == "assistant" && strings.TrimSpace(t.Content) != "":
			out = append(out, saidLine{t.PersonaID, t.Content})
		}
	}
	return out
}

func TestEveryLineIsRecordedOnceInOrderWithItsSpeakerAcrossBackends(t *testing.T) {
	c := newLocalConversation(t, 20, "ember", "scout", "mira=codex")
	c.say("Note that the vault code is cobalt.", "switch to Scout", "The door is teal.", "switch to Mira", "What do you know?", "switch to Ember", "And now?")
	want := []saidLine{
		{"user", "Note that the vault code is cobalt."}, {"ember", "Reply 2."},
		{"user", "switch to Scout"}, {"scout", "Scout here."},
		{"user", "The door is teal."}, {"scout", "Reply 4."},
		{"user", "switch to Mira"}, {"mira", "Mira here."},
		{"user", "What do you know?"}, {"mira", "I remember cobalt."},
		{"user", "switch to Ember"}, {"ember", "Ember here."},
		{"user", "And now?"}, {"ember", "Reply 6."},
	}
	transcript := c.selector.Transcript()
	for name, turns := range map[string][]brain.Turn{"transcript": transcript, "saved": c.saved().Turns} {
		if got := spokenLines(turns); !slices.Equal(got, want) {
			t.Fatalf("%s = %+v\nwant %+v", name, got, want)
		}
	}
	for _, turn := range transcript {
		if turn.Role == "assistant" && (turn.ResponseID == "" || turn.PromptHash == "") {
			t.Fatalf("reply without its response identity: %+v", turn)
		}
	}
	sent := c.lastOllamaRequest()
	for _, line := range want[:len(want)-1] {
		if strings.Count(sent, line.Content) != 1 {
			t.Fatalf("Ember was sent %q %d times:\n%s", line.Content, strings.Count(sent, line.Content), sent)
		}
	}

	contexts := c.selector.ContextSnapshots()
	c.resume()
	if got := c.selector.Transcript(); !reflect.DeepEqual(spokenLines(got), want) || len(got) != len(transcript) {
		t.Fatalf("resumed transcript = %+v", got)
	}
	if got := c.selector.ContextSnapshots(); got["ember"].PrefixHash != contexts["ember"].PrefixHash || got["scout"].PrefixHash != contexts["scout"].PrefixHash || got["mira"].Session == nil {
		t.Fatalf("resumed views = %+v, want %+v", got, contexts)
	}
}

func TestCompactedLocalConversationContinuesWithEveryLineKept(t *testing.T) {
	c := newLocalConversation(t, 20, "ember", "scout")
	c.say("Note that the vault code is cobalt.", "And the door is teal.", "switch to Scout", "The key is under the mat.")
	c.p.CompactPrompt = "Summarize the conversation."
	if err := c.p.CompactConversation(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.say("What do you remember?", "switch to Ember", "And you?")
	if errs := c.errorEvents(); len(errs) > 0 {
		t.Fatalf("errors: %+v", errs)
	}
	lines := spokenLines(c.saved().Turns)
	for _, want := range []string{"Note that the vault code is cobalt.", "And the door is teal.", "The key is under the mat.", "What do you remember?", "And you?"} {
		if !slices.Contains(lines, saidLine{"user", want}) {
			t.Fatalf("saved conversation lost %q: %+v", want, lines)
		}
	}
	assertRequestGolden(t, "compacted_local_conversation_requests.golden", c.requests())
}

func TestImageReachesTheOllamaPersonaItWasNotSaidTo(t *testing.T) {
	c := newLocalConversation(t, 20, "ember", "scout")
	ref, err := chatmedia.DefaultStore().Import("diagram.png", append(slices.Clone(testmedia.PNG()), 7))
	if err != nil {
		t.Fatal(err)
	}
	c.sayWith([]chatmedia.Ref{ref}, "What is in this diagram?")
	c.say("switch to Scout", "What did I show?")
	if turns := c.selector.Transcript(); !slices.Equal(turns[0].Attachments, []chatmedia.Ref{ref}) {
		t.Fatalf("recorded line = %+v", turns[0])
	}
	if sent := c.lastOllamaRequest(); !strings.Contains(sent, `"images":[`) {
		t.Fatalf("Scout was not sent the image:\n%s", sent)
	}
}

// A picture sent while a persona that cannot view images is selected goes into
// the conversation. That persona answers without it, and the persona that
// views images receives it.
func TestPictureSentToATextOnlyPersonaReachesThePersonaThatViewsImages(t *testing.T) {
	c := newLocalConversation(t, 20, "ember", "scout")
	blind := testProfile("ember", "Ember", "ember")
	blind.Brain.Model = textOnlyModel
	writeTestProfile(t, c.catalog.Dir, blind)
	c.start("ember", nil, nil)
	ref, err := chatmedia.DefaultStore().Import("diagram.png", append(slices.Clone(testmedia.PNG()), 9))
	if err != nil {
		t.Fatal(err)
	}

	c.sayWith([]chatmedia.Ref{ref}, "What is in this diagram?")
	if sent := c.lastOllamaRequest(); strings.Contains(sent, `"images":[`) || !strings.Contains(sent, "(diagram.png): not shown, because this model cannot view images.") {
		t.Fatalf("Ember, who cannot view images, was sent:\n%s", sent)
	}
	c.say("switch to Scout", "What did I show?")
	if sent := c.lastOllamaRequest(); !strings.Contains(sent, `"images":[`) || strings.Contains(sent, "not shown") {
		t.Fatalf("Scout was not sent the image:\n%s", sent)
	}
	if turns := c.selector.Transcript(); !slices.Equal(turns[0].Attachments, []chatmedia.Ref{ref}) {
		t.Fatalf("recorded line = %+v", turns[0])
	}
	if errs := c.errorEvents(); len(errs) > 0 {
		t.Fatalf("errors: %+v", errs)
	}
}

// The message names a persona whose provider takes no image input. Its turn
// is refused over the picture before anything is sent or recorded, and is
// marked so the host can give the draft back.
func TestPictureForANamedPersonaThatCannotTakeItIsRefusedWithoutARecord(t *testing.T) {
	c := newLocalConversation(t, 20, "ember", "scout=muse-spark")
	blind := testProfile("ember", "Ember", "ember")
	blind.Brain.Model = textOnlyModel
	writeTestProfile(t, c.catalog.Dir, blind)
	c.start("ember", nil, nil)
	ref, err := chatmedia.DefaultStore().Import("diagram.png", append(slices.Clone(testmedia.PNG()), 11))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	err = c.p.RunTurnTextMode(chatmedia.WithInput(ctx, []chatmedia.Ref{ref}), "Scout, what is in this diagram?")
	if !pipeline.ImagesRefused(err) {
		t.Fatalf("turn: %v", err)
	}
	if turns := c.selector.Transcript(); len(turns) != 0 {
		t.Fatalf("a refused turn was recorded: %+v", turns)
	}
	if sent := c.requests(); len(sent) != 0 {
		t.Fatalf("a refused turn sent %d requests", len(sent))
	}
}

func TestLocalConversationWithAToolRoundSendsOllamaWhatItWasSentBefore(t *testing.T) {
	c := newLocalConversationWithTools(t, 6, "", "ember", "scout")
	if err := os.WriteFile(filepath.Join(c.root, "notes.txt"), []byte("The vault code is cobalt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.say("Read the notes, please.", "switch to Scout", "What did the notes say?", "switch to Ember", "Read the notes again.", "Thanks.")
	if errs := c.errorEvents(); len(errs) > 0 {
		t.Fatalf("errors: %+v", errs)
	}
	turns := c.selector.Transcript()
	read := func(t brain.Turn) bool {
		return t.Role == "tool" && t.ToolName == "read_file" && strings.Contains(t.Content, "cobalt")
	}
	if n := countTurns(turns, read); n != 2 {
		t.Fatalf("recorded %d read_file results: %+v", n, turns)
	}
	// Ember's file read stays in Ember's context: Scout is not sent it, and
	// Ember still has it after the conversation comes back.
	sent := c.requests()
	for i, body := range sent {
		scout := bytes.Contains(body, []byte("You are Scout"))
		read := bytes.Contains(body, []byte("vault code is cobalt"))
		if scout && read {
			t.Fatalf("request %d sent Scout Ember's tool result", i+1)
		}
		if !scout && i >= 3 && !read {
			t.Fatalf("request %d: Ember lost its own tool result", i+1)
		}
	}
	assertRequestGolden(t, "tool_local_conversation_requests.golden", sent)
}

func TestJobResultForAnOllamaPersonaIsDeliveredAndRecordedOnce(t *testing.T) {
	c := newConversation(t, 20, "ember", "codex", "")
	c.work = true
	c.start("ember", nil, nil)
	c.say("Note that the vault code is cobalt.")
	job := c.startJob("ember-job", "ember", "Check the build")
	c.finishJob(job, "The build is green.")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := c.p.RunBackgroundTurn(ctx); err != nil {
		t.Fatal(err)
	}
	if c.resultWaiting(job) {
		t.Fatal("the result is still waiting after an idle delivery")
	}
	c.say("Any news?")
	delivered := func(t brain.Turn) bool {
		return t.Role == "assistant" && t.PersonaID == "ember" && strings.Contains(t.Content, "The build is green.")
	}
	for name, turns := range map[string][]brain.Turn{"transcript": c.selector.Transcript(), "saved": c.saved().Turns} {
		if n := countTurns(turns, delivered); n != 1 {
			t.Fatalf("%s holds the delivered result %d times: %+v", name, n, turns)
		}
	}
	requests := c.ollamaRequests()
	var sent strings.Builder
	for _, m := range requests[len(requests)-1] {
		sent.WriteString(m.Content + "\n")
	}
	if strings.Count(sent.String(), "The build is green.") != 1 {
		t.Fatalf("Ember was sent the result other than once:\n%s", sent.String())
	}
}

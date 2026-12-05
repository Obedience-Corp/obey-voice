package brain

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/ollama/ollama/api"
)

func TestOllamaGroupProjectionUsesCompactWireLabels(t *testing.T) {
	o := &OllamaBrain{cfg: &config.Config{
		ActivePersona: "samantha",
		AgentName:     "Samantha",
	}}
	o.SetGroupParticipants([]GroupParticipant{
		{Name: "Samantha", Aliases: []string{"sam"}},
		{Name: "Alex"},
	})
	o.SetSpeakerNames(testNames{"speaker-2": "Lance"})
	turns := []Turn{
		{Role: "user", Speaker: "speaker-2", Content: "hello"},
		{Role: "assistant", PersonaID: "alex", PersonaDisplayName: "Alex", Content: "checking"},
		{Role: "assistant", PersonaID: "samantha", PersonaDisplayName: "Samantha", Content: "I can help"},
		{Role: "tool", PersonaID: "alex", PersonaDisplayName: "Alex", ToolName: "lookup", Content: "cobalt"},
		{Role: "user", Speaker: "speaker-3", Content: "anyone there?"},
	}
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	messages := o.buildMessages("")
	if !strings.Contains(messages[0].Content, "This is a group chat") ||
		!strings.Contains(messages[0].Content, "Samantha") ||
		!strings.Contains(messages[0].Content, "Alex") {
		t.Fatalf("group system guidance = %q", messages[0].Content)
	}
	// Alex's reply is the input Samantha answered, so it stays a message of
	// its own, as it was sent.
	if len(messages) != 5 {
		t.Fatalf("messages = %d, want system, the user, the input answered, own reply and the current message", len(messages))
	}
	if messages[1].Content != "Lance user:\nhello" || messages[2].Content != "Alex agent:\nchecking" {
		t.Fatalf("earlier turns lost their labels = %+v %+v", messages[1], messages[2])
	}
	if messages[3].Role != "assistant" || messages[3].Content != "I can help" {
		t.Fatalf("own assistant was not native = %+v", messages[3])
	}
	// Another persona's tool result stays in its own context.
	for _, m := range messages {
		if strings.Contains(m.Content, "cobalt") {
			t.Fatalf("peer tool result reached the wire: %+v", m)
		}
	}
	if messages[4].Content != "Unknown user:\nanyone there?"+groupReplyInstruction(nil, "Samantha")+"\n\n[Agents with replies recorded in this thread: [\"Alex\",\"Samantha\"].]" {
		t.Fatalf("the current message must stay on its own = %q", messages[3].Content)
	}
}

func TestBlockSharedContextLeavesAOneToOneChatAlone(t *testing.T) {
	msgs := []api.Message{{Role: "system", Content: "s"}, {Role: "user", Content: "one"}, {Role: "user", Content: "two"}, {Role: "assistant", Content: "reply"}, {Role: "user", Content: "three"}}
	got := blockSharedContext(msgs, map[int]bool{}, map[int]bool{4: true})
	if len(got) != len(msgs) {
		t.Fatalf("a chat with no other speaker was rewritten: %+v", got)
	}
}

func TestBlockSharedContextGrowsOnlyAtItsEnd(t *testing.T) {
	sys := api.Message{Role: "system", Content: "s"}
	a, b, c := api.Message{Role: "user", Content: "Lance user:\nhi"}, api.Message{Role: "user", Content: "Alex agent:\nhello"}, api.Message{Role: "user", Content: "Mira agent:\nhey"}
	ask := api.Message{Role: "user", Content: "Lance user:\nSam?"}
	earlier := blockSharedContext([]api.Message{sys, a, b, ask}, map[int]bool{2: true}, map[int]bool{3: true})
	later := blockSharedContext([]api.Message{sys, a, b, c, ask}, map[int]bool{2: true, 3: true}, map[int]bool{4: true})
	if len(earlier) != 3 || len(later) != 3 || !strings.HasPrefix(later[1].Content, earlier[1].Content) {
		t.Fatalf("the later block does not extend the earlier one:\n%q\n%q", earlier[1].Content, later[1].Content)
	}
	withImage := blockSharedContext([]api.Message{sys, a, {Role: "user", Content: "Alex agent:\nlook", Images: []api.ImageData{{1}}}, ask}, map[int]bool{2: true}, map[int]bool{3: true})
	if len(withImage) != 4 {
		t.Fatalf("a message carrying an image was folded into text: %+v", withImage)
	}
}

func TestOllamaGroupRosterIsCopied(t *testing.T) {
	roster := []GroupParticipant{{Name: "Alex", Aliases: []string{"a"}}}
	o := &OllamaBrain{cfg: &config.Config{ActivePersona: "sam"}}
	o.SetGroupParticipants(roster)
	roster[0].Name = "Changed"
	roster[0].Aliases[0] = "changed"
	if got := o.groupParticipants[0].Name; got != "Alex" {
		t.Fatalf("roster name changed through caller slice: %q", got)
	}
	if got := o.groupParticipants[0].Aliases[0]; got != "a" {
		t.Fatalf("roster alias changed through caller slice: %q", got)
	}
}

func TestOllamaAgentContinuationDoesNotInventUserTurn(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"model":"m","message":{"role":"assistant","content":"my reply"},"done":true,"done_reason":"stop"}`+"\n")
	}))
	t.Cleanup(srv.Close)
	base, _ := url.Parse(srv.URL)
	o := &OllamaBrain{
		client: api.NewClient(base, http.DefaultClient),
		model:  "m",
		cfg:    &config.Config{ActivePersona: "samantha", AgentName: "Samantha", MaxHistory: 10, PromptsDir: t.TempDir()},
	}
	o.SetGroupParticipants([]GroupParticipant{{Name: "Samantha"}, {Name: "Alex"}})
	o.LoadHistory([]Turn{
		{Role: "user", Content: "start", Speaker: "speaker-2"},
		{Role: "assistant", Content: "Alex's latest thought", PersonaID: "alex", PersonaDisplayName: "Alex"},
	})
	identity := &TurnIdentity{PersonaID: "samantha", PersonaDisplayName: "Samantha", ResponseID: "r1"}
	stream, err := o.ThinkStream(t.Context(), "this must not be persisted", StreamOptions{
		AgentContinuation: true,
		Identity:          identity,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = drainStream(t, stream)
	if result := <-stream.Done; result.Err != nil {
		t.Fatalf("continuation result = %v", result.Err)
	}
	var request struct {
		Messages []api.Message `json:"messages"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatal(err)
	}
	for _, message := range request.Messages {
		if strings.Contains(message.Content, "this must not be persisted") {
			t.Fatalf("fabricated input reached Ollama: %+v", message)
		}
	}
	if !strings.Contains(request.Messages[0].Content, "agent has handed you the floor") {
		t.Fatalf("continuation system instruction missing: %q", request.Messages[0].Content)
	}
	history := o.CanonicalHistory()
	if len(history) != 3 || history[2].Role != "assistant" || history[2].ResponseID != "r1" {
		t.Fatalf("continuation canonical history = %+v", history)
	}
}

func TestOllamaThinkFullAgentContinuationDoesNotAcknowledgeBackground(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"model":"m","message":{"role":"assistant","content":"full reply"},"done":true,"done_reason":"stop"}`+"\n")
	}))
	t.Cleanup(srv.Close)
	base, _ := url.Parse(srv.URL)
	o := &OllamaBrain{
		client: api.NewClient(base, http.DefaultClient),
		model:  "m",
		cfg:    &config.Config{ActivePersona: "samantha", AgentName: "Samantha", MaxHistory: 10},
	}
	o.SetGroupParticipants([]GroupParticipant{{Name: "Samantha"}, {Name: "Alex"}})
	o.LoadHistory([]Turn{{Role: "assistant", Content: "Alex said this", PersonaID: "alex", PersonaDisplayName: "Alex"}})
	const fabricated = "do not persist this input"
	if got, err := o.ThinkFull(t.Context(), fabricated, StreamOptions{
		AgentContinuation: true,
		Background:        true,
		Identity:          &TurnIdentity{PersonaID: "samantha", PersonaDisplayName: "Samantha"},
	}); err != nil {
		t.Fatal(err)
	} else if got != "full reply" {
		t.Fatalf("continuation reply = %q", got)
	}
	if strings.Contains(string(body), fabricated) ||
		strings.Contains(string(body), "newly arrived background task result") ||
		strings.Contains(string(body), "Report the newly arrived") {
		t.Fatalf("background instruction leaked into continuation request: %s", body)
	}
	history := o.CanonicalHistory()
	if len(history) != 2 || history[1].Role != "assistant" {
		t.Fatalf("full continuation history = %+v", history)
	}
}

// The input a persona answered stays a message of its own after its turn, so
// the next request repeats everything up to the newest exchange.
func TestAnsweredInputStaysOutOfTheNextBlock(t *testing.T) {
	sys := api.Message{Role: "system", Content: "s"}
	a, b := api.Message{Role: "user", Content: "Lance user:\nMira?"}, api.Message{Role: "user", Content: "Mira agent:\nhello"}
	ask, reply := api.Message{Role: "user", Content: "Lance user:\nSam?"}, api.Message{Role: "assistant", Content: "Here."}
	c, next := api.Message{Role: "user", Content: "Mira agent:\nme too"}, api.Message{Role: "user", Content: "Lance user:\nSam again?"}
	earlier := blockSharedContext([]api.Message{sys, a, b, ask}, map[int]bool{2: true}, map[int]bool{3: true})
	later := blockSharedContext([]api.Message{sys, a, b, ask, reply, c, next}, map[int]bool{2: true, 5: true}, map[int]bool{6: true})
	if len(earlier) != 3 || len(later) < 4 {
		t.Fatalf("earlier=%+v later=%+v", earlier, later)
	}
	for i := range earlier {
		if later[i].Role != earlier[i].Role || later[i].Content != earlier[i].Content {
			t.Fatalf("message %d changed:\n%q\n%q", i, earlier[i].Content, later[i].Content)
		}
	}
}

// Who has replied goes beside the newest input. The system prompt comes
// before the whole conversation and stays the same as agents join.
func TestNewSpeakerLeavesTheSystemPromptAlone(t *testing.T) {
	o := &OllamaBrain{cfg: &config.Config{ActivePersona: "samantha", AgentName: "Samantha"}}
	o.SetGroupParticipants([]GroupParticipant{{Name: "Samantha"}, {Name: "Alex"}, {Name: "Mira"}})
	turns := []Turn{
		{Role: "user", Content: "hello"},
		{Role: "assistant", PersonaID: "alex", PersonaDisplayName: "Alex", Content: "hi"},
		{Role: "user", Content: "Samantha?"},
	}
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	before := o.buildMessagesForTurn("", false, StreamOptions{})
	turns = append(turns, Turn{Role: "assistant", PersonaID: "samantha", PersonaDisplayName: "Samantha", Content: "Here."},
		Turn{Role: "assistant", PersonaID: "mira", PersonaDisplayName: "Mira", Content: "me too"}, Turn{Role: "user", Content: "Samantha again?"})
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	after := o.buildMessagesForTurn("", false, StreamOptions{})
	if before[0].Content != after[0].Content {
		t.Fatalf("a new speaker changed the system prompt:\n%q\n%q", before[0].Content, after[0].Content)
	}
	if last := after[len(after)-1].Content; !strings.Contains(last, `Agents with replies recorded in this thread: ["Alex","Samantha","Mira"]`) {
		t.Fatalf("the newest input does not say who has replied: %q", last)
	}
}

// A handoff the persona answered stays a message of its own, so the agent's
// later turns do not fold it into the block before it.
func TestAnsweredHandoffStaysOutOfTheBlock(t *testing.T) {
	sys := api.Message{Role: "system", Content: "s"}
	a, b := api.Message{Role: "user", Content: "Lance user:\nhi"}, api.Message{Role: "user", Content: "Lance user:\nObey, ask Sam."}
	handoff, reply := api.Message{Role: "user", Content: "Obey agent:\n@Sam?"}, api.Message{Role: "assistant", Content: "Yes."}
	c, next := api.Message{Role: "user", Content: "Obey agent:\nthanks"}, api.Message{Role: "user", Content: "Lance user:\nSam, more?"}
	earlier := blockSharedContext([]api.Message{sys, a, b, handoff}, map[int]bool{3: true}, map[int]bool{3: true})
	later := blockSharedContext([]api.Message{sys, a, b, handoff, reply, c, next}, map[int]bool{3: true, 5: true}, map[int]bool{6: true})
	for i := range earlier {
		if later[i].Role != earlier[i].Role || later[i].Content != earlier[i].Content {
			t.Fatalf("message %d changed:\n%q\n%q", i, earlier[i].Content, later[i].Content)
		}
	}
}

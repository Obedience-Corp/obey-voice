package brain

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	"github.com/ollama/ollama/api"
)

// The sentence one session gave to six different messages running.
const stuckReply = "You can hear me, but I still can't hear you yet. I'm still loading speech recognition — it's not ready yet."

const owlReply = "Owls have a facial disc that helps them hear prey moving under the snow."

// shortRepetitionBrain answers each request with the next of replies and
// records what it was sent.
func shortRepetitionBrain(t *testing.T, history []Turn, replies ...string) (*OllamaBrain, *[]api.ChatRequest) {
	t.Helper()
	var requests []api.ChatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		requests = append(requests, req)
		if len(requests) > len(replies) {
			t.Errorf("request %d was not expected", len(requests))
			http.Error(w, "extra", 500)
			return
		}
		reply := replies[len(requests)-1]
		for len(reply) > 0 {
			n := min(17, len(reply))
			_ = json.NewEncoder(w).Encode(api.ChatResponse{Message: api.Message{Role: "assistant", Content: reply[:n]}})
			reply = reply[n:]
		}
		_ = json.NewEncoder(w).Encode(api.ChatResponse{Done: true, DoneReason: "stop"})
	}))
	t.Cleanup(server.Close)
	host, _ := url.Parse(server.URL)
	o := &OllamaBrain{client: api.NewClient(host, server.Client()), model: "fixture", cfg: &config.Config{ActivePersona: "nora", AgentName: "Nora", MaxHistory: 40, OllamaNumCtx: 8192}}
	if err := o.ImportHistory(byNora(history)); err != nil {
		t.Fatal(err)
	}
	return o, &requests
}

// byNora marks the answers as the persona's own. Another persona's are never
// candidates.
func byNora(history []Turn) []Turn {
	for i := range history {
		if history[i].Role == "assistant" {
			history[i].PersonaID, history[i].PersonaDisplayName = "nora", "Nora"
		}
	}
	return history
}

func said(pairs ...string) []Turn {
	var turns []Turn
	for i, text := range pairs {
		turns = append(turns, Turn{Role: []string{"user", "assistant"}[i%2], Content: text})
	}
	return turns
}

func copiesIn(req api.ChatRequest, reply string) int {
	n := 0
	for _, m := range req.Messages {
		if m.Role == "assistant" {
			n += strings.Count(m.Content, reply)
		}
	}
	return n
}

// An answer of a sentence or two never reaches the long-answer rule, so a
// persona told to be brief had no protection: the same sentence to whatever
// was said next. A short whole answer given again to a different message is
// retried without asking the classifier, which calls such messages uncertain.
func TestShortReplyRepeatedToADifferentMessageIsRetried(t *testing.T) {
	fresh := "Yes, I can hear you now."
	for _, tc := range []struct {
		name     string
		history  []Turn
		input    string
		replies  []string
		want     string
		degraded bool
	}{
		{"different message", said("You can't hear me?", stuckReply), "Well no, it is loaded. It is working now.", []string{stuckReply, fresh}, fresh, false},
		{"replay and new tail", said("You can't hear me?", stuckReply), "It is working now, I promise you.", []string{stuckReply + " Give it a moment.", fresh}, fresh, false},
		{"greeting in front", said("You can't hear me?", stuckReply), "It is working now, I promise you.", []string{"Hey Lance, " + stuckReply, fresh}, fresh, false},
		{"greeting only before", said("You can't hear me?", "Hi there! "+stuckReply), "It is working now, I promise you.", []string{stuckReply, fresh}, fresh, false},
		{"greeting and a fresh answer", said("You can't hear me?", stuckReply), "It is working now, I promise you.", []string{"Hey Lance, " + fresh}, "Hey Lance, " + fresh, false},
		{"retry repeats too", said("You can't hear me?", stuckReply), "It is working now, I promise you.", []string{stuckReply, stuckReply}, "", true},
		{"fresh answer", said("You can't hear me?", stuckReply), "It is working now, I promise you.", []string{fresh}, fresh, false},
		{"shared opening", said("You can't hear me?", stuckReply), "It is working now, I promise you.", []string{stuckReply[:40] + " that changed just now."}, stuckReply[:40] + " that changed just now.", false},
		// Asked the same thing, the same answer is fair. A recogniser does
		// not punctuate a sentence the same way twice.
		{"same message", said("You can't hear me?", stuckReply), "you cant hear me", []string{stuckReply}, stuckReply, false},
		{"asked to repeat", said("Tell me about owls.", owlReply), "Could you say that one again please?", []string{owlReply}, owlReply, false},
		// Below the floor a repeat is ordinary conversation.
		{"brief answer", said("Mumble mumble.", "I'm not sure what you mean, could you say that again?"), "Garble garble garble garble.", []string{"I'm not sure what you mean, could you say that again?"}, "I'm not sure what you mean, could you say that again?", false},
		// One fresh reply does not end it: the model goes back to the
		// sentence it has said twice. "Say that again" asks for the last
		// answer, not for that one.
		{"returns to an earlier answer", said("One?", stuckReply, "Two?", stuckReply, "Tell me about owls.", owlReply), "What do owls eat in the winter?", []string{stuckReply, fresh}, fresh, false},
		{"asked the same thing a third time", said("What do owls hear with?", owlReply, "Thanks.", "Sure.", "What do owls hear with?", owlReply, "Thanks.", "Sure."), "what do owls hear with", []string{owlReply}, owlReply, false},
		{"returns to it when asked to repeat", said("One?", stuckReply, "Two?", stuckReply, "Tell me about owls.", owlReply), "Could you say that one again please?", []string{stuckReply, owlReply}, owlReply, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, requests := shortRepetitionBrain(t, tc.history, tc.replies...)
			stream, err := o.ThinkStream(t.Context(), tc.input, StreamOptions{Identity: &TurnIdentity{PersonaID: "nora", ResponseID: "new"}})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := drainStream(t, stream)
			result := <-stream.Done
			if got != tc.want || (result.Err != nil) != tc.degraded {
				t.Fatalf("spoken=%q result=%+v", got, result)
			}
			if len(*requests) != len(tc.replies) {
				t.Fatalf("%d requests, want %d", len(*requests), len(tc.replies))
			}
			if len(tc.replies) < 2 {
				return
			}
			// The retry is told why, cannot call tools, and does not see the
			// sentence it is being asked not to copy.
			retry := (*requests)[1]
			if len(retry.Tools) != 0 || retry.Messages[len(retry.Messages)-1].Content != repetitionRetryInstruction {
				t.Fatal("the retry is not a tools-free request ending in the instruction")
			}
			if retry.Options["temperature"] != shortRetryTemperature || (*requests)[0].Options["temperature"] != nil {
				t.Fatalf("temperatures: first %v, retry %v", (*requests)[0].Options["temperature"], retry.Options["temperature"])
			}
			if n := copiesIn(retry, stuckReply); n != 0 {
				t.Fatalf("the retry still shows the repeated answer %d times", n)
			}
			if first := (*requests)[0]; copiesIn(first, stuckReply) == 0 {
				t.Fatal("the first attempt did not see the conversation as it happened")
			}
			// Only the request changed: history keeps what was said.
			kept := 0
			for _, turn := range o.History() {
				if turn.Role == "assistant" && turn.Content == stuckReply {
					kept++
				}
			}
			before := 0
			for _, turn := range tc.history {
				if turn.Role == "assistant" && turn.Content == stuckReply {
					before++
				}
			}
			if kept != before {
				t.Fatalf("history holds %d copies, had %d", kept, before)
			}
		})
	}
}

// A long answer given once is still the classifier's to judge, and stays in
// the retry: see TestRepeatedReplyRecovery. Group conversations keep their own
// rule and are not given the lower floor.
func TestShortRepetitionCandidates(t *testing.T) {
	o, _ := shortRepetitionBrain(t, said("You can't hear me?", stuckReply))
	if got := o.previousReplyToDifferentMessage(StreamOptions{}); got != "" {
		t.Errorf("a candidate with no new message to compare: %q", got)
	}
	if err := o.appendUserInput("It is working now.", StreamOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := o.previousReplyToDifferentMessage(StreamOptions{}); got != stuckReply {
		t.Errorf("candidate = %q", got)
	}
	for _, opts := range []StreamOptions{{Background: true}, {TransientHistory: true}, {Discussion: &discussion.Directive{}}} {
		if o.previousReplyToDifferentMessage(opts) != "" || o.repliesGivenMoreThanOnce(opts) != nil {
			t.Errorf("%+v was given the short rule", opts)
		}
	}
	if o.previousReplyForRepetition(StreamOptions{}) != "" {
		t.Error("the long-answer rule took a short answer")
	}
}

// A line already given more than once is a loop, also when it closes a turn
// that used a tool. The tool has run, so asking again loses nothing: it does not
// run twice, and a retry that repeats the line too still reports the work.
func TestStuckReplyAfterAToolIsRetriedWithoutLosingTheWork(t *testing.T) {
	fresh := "Done, the note is in the garden folder."
	for _, tc := range []struct{ name, first, retry, want string }{
		{"fresh retry", stuckReply, fresh, fresh},
		{"greeting in front", "Hey Lance, " + stuckReply, fresh, fresh},
		{"retry repeats too", stuckReply, stuckReply, stuckReply},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []api.ChatRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req api.ChatRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				requests = append(requests, req)
				msg := api.Message{Role: "assistant"}
				switch len(requests) {
				case 1:
					msg.ToolCalls = []api.ToolCall{{Function: api.ToolCallFunction{Name: "run_command", Arguments: mustArgs(map[string]any{"command": "true"})}}}
				case 2:
					msg.Content = tc.first
				case 3:
					msg.Content = tc.retry
				default:
					t.Error("unexpected request")
				}
				_ = json.NewEncoder(w).Encode(api.ChatResponse{Message: msg, Done: true, DoneReason: "stop"})
			}))
			t.Cleanup(server.Close)
			host, _ := url.Parse(server.URL)
			o := &OllamaBrain{client: api.NewClient(host, server.Client()), model: "fixture", cfg: &config.Config{ActivePersona: "nora", AgentName: "Nora", MaxHistory: 40, OllamaNumCtx: 8192}}
			if err := o.ImportHistory(byNora(said("One?", stuckReply, "Two?", stuckReply, "Three?", stuckReply+"\n\n![A pond](</tmp/pond.png>)"))); err != nil {
				t.Fatal(err)
			}
			started := 0
			stream, err := o.ThinkStream(t.Context(), "Save a note about the garden.", StreamOptions{ToolsEnabled: true, OnToolStart: func(ToolCall) { started++ }})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := drainStream(t, stream)
			result := <-stream.Done
			if result.Err != nil || got != tc.want || started != 1 || len(requests) != 3 {
				t.Fatalf("tools=%d requests=%d spoken=%q result=%+v", started, len(requests), got, result)
			}
			retry := requests[2]
			if len(retry.Tools) != 0 || copiesIn(retry, stuckReply) != 0 {
				t.Fatalf("retry offers %d tools and shows the line %d times", len(retry.Tools), copiesIn(retry, stuckReply))
			}
			ran := false
			for _, m := range retry.Messages {
				ran = ran || m.Role == "tool"
			}
			if !ran {
				t.Fatal("the retry does not see what the tool did")
			}
		})
	}
}

// A retry cannot call tools, so a familiar line that comes with a tool call is
// not retried: the work would be lost. One given only once may also fairly
// close a turn that used a tool.
func TestShortRepeatedReplyBesideAToolCallIsLeftAlone(t *testing.T) {
	closing := "I'll keep digging for the Habitat path, and tell you what I find."
	for _, shape := range []string{"with the call", "after the call"} {
		t.Run(shape, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				msg := api.Message{Role: "assistant"}
				switch calls {
				case 1:
					if shape == "with the call" {
						msg.Content = closing
					}
					msg.ToolCalls = []api.ToolCall{{Function: api.ToolCallFunction{Name: "run_command", Arguments: mustArgs(map[string]any{"command": "true"})}}}
				case 2:
					msg.Content = closing
				default:
					t.Error("unexpected request")
				}
				_ = json.NewEncoder(w).Encode(api.ChatResponse{Message: msg, Done: true, DoneReason: "stop"})
			}))
			t.Cleanup(server.Close)
			host, _ := url.Parse(server.URL)
			o := &OllamaBrain{client: api.NewClient(host, server.Client()), model: "fixture", cfg: &config.Config{ActivePersona: "nora", AgentName: "Nora", MaxHistory: 40, OllamaNumCtx: 8192}}
			if err := o.ImportHistory(byNora(said("Where is Habitat?", closing))); err != nil {
				t.Fatal(err)
			}
			started := 0
			stream, err := o.ThinkStream(t.Context(), "Try the projects folder instead.", StreamOptions{ToolsEnabled: true, OnToolStart: func(ToolCall) { started++ }})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := drainStream(t, stream)
			result := <-stream.Done
			if result.Err != nil || started != 1 || calls != 2 || !strings.Contains(got, closing) {
				t.Fatalf("tools=%d requests=%d spoken=%q result=%+v", started, calls, got, result)
			}
		})
	}
}

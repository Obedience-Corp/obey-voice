package brain

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/ollama/ollama/api"
)

func TestOllamaCanonicalHistoryKeepsIdentityBeyondProjectionTrim(t *testing.T) {
	o := &OllamaBrain{cfg: &config.Config{MaxHistory: 2}}
	turns := []Turn{{Role: "user", Content: "hello"}, {Role: "assistant", Content: "old", PersonaID: "santa", PersonaDisplayName: "Santa", PromptHash: "p1", ResponseID: "r1"}}
	o.LoadHistory(turns)
	o.appendMessage(api.Message{Role: "user", Content: "next"}, nil)
	o.appendMessage(api.Message{Role: "assistant", Content: "new"}, &TurnIdentity{PersonaID: "sam", PersonaDisplayName: "Samantha", PromptHash: "p2", ResponseID: "r2"})
	o.appendMessage(api.Message{Role: "user", Content: "third"}, nil)
	o.trimHistory()
	got := o.History()
	if len(got) != 5 || got[1].PersonaID != "santa" || got[3].ResponseID != "r2" {
		t.Fatalf("canonical history = %#v", got)
	}
}

func TestOllamaHistoryProjectionOmitsResponseIDs(t *testing.T) {
	o := &OllamaBrain{}
	turns := []Turn{{Role: "assistant", Content: "hello", PersonaID: "santa", PersonaDisplayName: "Santa", ResponseID: "internal-response-42"}}
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	if len(o.history) != len(turns) {
		t.Fatalf("initial projection length = %d: %#v", len(o.history), o.history)
	}
	if got := o.history[0].Content; got != "Santa agent:\nhello" {
		t.Fatalf("projected history = %q", got)
	}
	if got := o.canonical[0].ResponseID; got != "internal-response-42" {
		t.Fatalf("canonical response id = %q, want retained metadata", got)
	}
}

func TestOllamaImportHistoryDoesNotResetProjectionLifecycle(t *testing.T) {
	o := &OllamaBrain{history: []api.Message{{Role: "assistant", Content: "live"}}}
	if err := o.ImportHistory([]Turn{{Role: "user", Content: "restored"}}); err != nil {
		t.Fatal(err)
	}
	if len(o.history) != 1 || o.history[0].Role != "user" {
		t.Fatalf("projection = %#v", o.history)
	}
}

func TestOllamaPersonaProjectionSwitchesNativeAssistantOwnership(t *testing.T) {
	cfg := &config.Config{ActivePersona: "samantha"}
	o := &OllamaBrain{cfg: cfg}
	turns := []Turn{
		{Role: "user", Content: "shared fact"},
		{Role: "assistant", Content: "Samantha answer", PersonaID: "samantha", PersonaDisplayName: "Samantha", ResponseID: "s-1"},
		{Role: "user", Content: "another fact"},
		{Role: "assistant", Content: "Santa answer", PersonaID: "santa", PersonaDisplayName: "Santa", ResponseID: "a-1"},
	}
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	if o.history[1].Role != "assistant" || o.history[3].Role != ollamaSharedRole {
		t.Fatalf("Samantha projection = %#v", o.history)
	}
	cfg.ActivePersona = "santa"
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	if o.history[1].Role != ollamaSharedRole || o.history[3].Role != "assistant" {
		t.Fatalf("Santa projection = %#v", o.history)
	}
	if got := o.history[1].Content; got != "Samantha agent:\nSamantha answer" {
		t.Fatalf("foreign assistant context = %q", got)
	}
	cfg.ActivePersona = "samantha"
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	if o.history[1].Role != "assistant" || strings.Contains(o.history[1].Content, "Historical assistant") {
		t.Fatalf("returned persona was not native: %#v", o.history[1])
	}
	if !reflect.DeepEqual(o.CanonicalHistory(), turns) {
		t.Fatalf("canonical transcript changed: %#v", o.CanonicalHistory())
	}
}

func TestOllamaPersonaProjectionOwnsToolGroupsAndStripsLegacyHeaders(t *testing.T) {
	cfg := &config.Config{ActivePersona: "samantha"}
	o := &OllamaBrain{cfg: cfg}
	turns := []Turn{
		{Role: "user", Content: "look up both"},
		{Role: "assistant", Content: "checking", PersonaID: "santa", PersonaDisplayName: "Santa", ToolCalls: []TurnToolCall{{ID: "c1", Name: "lookup", Arguments: `{}`}}},
		{Role: "tool", ToolName: "lookup", ToolCallID: "c1", Content: "Santa result"},
		{Role: "assistant", Content: "clean answer", PersonaID: "samantha", PersonaDisplayName: "Samantha", ToolCalls: []TurnToolCall{{ID: "c2", Name: "lookup", Arguments: `{}`}}},
		{Role: "tool", ToolName: "lookup", ToolCallID: "c2", Content: "Samantha result", PersonaID: "samantha", PersonaDisplayName: "Samantha"},
	}
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	// The peer's reply stays as what it said; its call and result do not.
	if len(o.history) != 4 || o.history[1].Role != ollamaSharedRole || o.history[1].ToolCalls != nil ||
		strings.Contains(o.history[1].Content, "Tool call") || !strings.Contains(o.history[1].Content, "checking") {
		t.Fatalf("foreign tool group was kept: %#v", o.history)
	}
	if o.history[2].Role != "assistant" || len(o.history[2].ToolCalls) != 1 || o.history[3].Role != "tool" || o.history[3].Content != "Samantha result" {
		t.Fatalf("own tool group was not native: %#v", o.history)
	}
	if strings.Contains(o.history[2].Content, "old-id") {
		t.Fatalf("legacy response ID leaked into projection: %q", o.history[2].Content)
	}
	if !reflect.DeepEqual(o.CanonicalHistory(), turns) {
		t.Fatal("canonical transcript lost the peer's tool work")
	}
}

// Another persona's tool calls and results, a timer's included, stay in its own
// context; the peer's reply is what it said. Any persona can list timers.
func TestOllamaPeerToolWorkIsNotQuoted(t *testing.T) {
	o := &OllamaBrain{cfg: &config.Config{ActivePersona: "samantha"}}
	turns := []Turn{
		{Role: "user", Content: "Set a timer for five minutes."},
		{Role: "assistant", Content: "On it.", PersonaID: "santa", PersonaDisplayName: "Santa", ToolCalls: []TurnToolCall{
			{ID: "c1", Name: timerToolName, Arguments: `{"action":"set","in":"5m"}`},
			{ID: "c2", Name: "lookup", Arguments: `{}`},
		}},
		{Role: "tool", ToolName: timerToolName, ToolCallID: "c1", Content: "Timer 1 is set, due 8:07 PM."},
	}
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	quoted := o.history[1].Content
	if len(o.history) != 2 || strings.Contains(quoted, "Tool call") || !strings.Contains(quoted, "On it.") {
		t.Fatalf("peer reply = %#v", o.history)
	}
}

func TestOllamaReseedSummaryIsSharedContext(t *testing.T) {
	cfg := &config.Config{ActivePersona: "samantha"}
	o := &OllamaBrain{cfg: cfg}
	original := []Turn{{Role: "user", Content: "fact"}, {Role: "assistant", Content: "reply", PersonaID: "samantha", PersonaDisplayName: "Samantha"}}
	if err := o.ImportHistory(original); err != nil {
		t.Fatal(err)
	}
	o.ReseedContinuity([]Turn{{Role: "assistant", Content: "summary"}, {Role: "user", Content: "next"}})
	if o.history[0].Role != ollamaSharedRole || !strings.Contains(o.history[0].Content, "Shared conversation context") {
		t.Fatalf("summary projection = %#v", o.history)
	}
	if !reflect.DeepEqual(o.CanonicalHistory(), original) {
		t.Fatalf("reseed changed canonical transcript: %#v", o.CanonicalHistory())
	}
}

func TestOllamaContinuityTransferKeepsCompactViewAndReprojectsIdentity(t *testing.T) {
	canonical := []Turn{
		{Role: "user", Content: "old fact"},
		{Role: "assistant", Content: "Obey's answer", PersonaID: "obey", PersonaDisplayName: "Obey"},
		{Role: "user", Content: "latest question"},
		{Role: "assistant", Content: "Santa's answer", PersonaID: "santa", PersonaDisplayName: "Santa"},
	}
	source := &OllamaBrain{cfg: &config.Config{ActivePersona: "obey", AgentName: "Obey"}}
	if err := source.ImportHistory(canonical); err != nil {
		t.Fatal(err)
	}
	source.ReseedContinuity([]Turn{
		{Role: "assistant", Content: "The compacted conversation summary."},
		canonical[2],
		canonical[3],
	})
	snapshot := source.ContinuitySnapshot()

	target := &OllamaBrain{cfg: &config.Config{ActivePersona: "santa", AgentName: "Santa"}}
	if err := target.ImportContinuity(snapshot); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(target.CanonicalHistory(), canonical) {
		t.Fatalf("canonical history = %#v, want %#v", target.CanonicalHistory(), canonical)
	}
	if len(target.history) != 3 || target.history[0].Role != ollamaSharedRole {
		t.Fatalf("working projection = %#v, want compact seed plus retained tail", target.history)
	}
	if target.history[1].Role != "user" || target.history[2].Role != "assistant" {
		t.Fatalf("native target identity was not restored: %#v", target.history)
	}
	if strings.Contains(target.history[2].Content, "Santa agent:") {
		t.Fatalf("target's own reply was quoted: %#v", target.history[2])
	}
}

func TestOllamaContinuityTransferPreservesBudgetPolicy(t *testing.T) {
	working := []Turn{
		{Role: "assistant", Content: strings.Repeat("summary ", 120)},
		{Role: "user", Content: strings.Repeat("request ", 120)},
	}
	source := &OllamaBrain{cfg: &config.Config{ActivePersona: "obey"}}
	if err := source.ImportHistory(working); err != nil {
		t.Fatal(err)
	}
	snapshot := source.ContinuitySnapshot()

	fits := &OllamaBrain{cfg: &config.Config{ActivePersona: "santa", OllamaNumCtx: 4096, ContinuitySoftLimitRatio: 0.8}}
	if err := fits.ImportContinuity(snapshot); err != nil {
		t.Fatal(err)
	}
	if fits.NeedsContinuityCompact("new message") {
		t.Fatal("compact working view requested another summary when it fits")
	}

	narrow := &OllamaBrain{cfg: &config.Config{ActivePersona: "santa", OllamaNumCtx: 128, ContinuitySoftLimitRatio: 0.8}}
	if err := narrow.ImportContinuity(snapshot); err != nil {
		t.Fatal(err)
	}
	if !narrow.NeedsContinuityCompact("new message") {
		t.Fatal("narrow receiving window did not retain required compaction policy")
	}
}

func TestLegacyStackedHeadersAreNotReintroducedAfterResumeOrCompaction(t *testing.T) {
	legacy := "[Historical assistant: Obey response internal-1]\n[Historical assistant: Obey response internal-2]\nI am Obey."
	turns := []Turn{
		{Role: "user", Content: "remember cobalt", Speaker: "speaker-1"},
		{Role: "assistant", Content: legacy, PersonaID: "samantha", PersonaDisplayName: "Samantha", ResponseID: "internal-3"},
		{Role: "user", Content: "Who are you?"},
		{Role: "assistant", Content: "I am Samantha.", PersonaID: "samantha", PersonaDisplayName: "Samantha", ResponseID: "internal-4"},
	}
	o := &OllamaBrain{cfg: &config.Config{ActivePersona: "samantha", AgentName: "Samantha", MaxHistory: 10}}
	o.LoadHistory(turns)
	view := o.ContextHistory()
	if view[0].Content != "remember cobalt" || view[0].Speaker != "speaker-1" || view[3].PersonaID != "samantha" {
		t.Fatalf("context lost user speaker or own persona: %+v", view)
	}
	o.ReseedContinuity(append([]Turn{{Role: "assistant", Content: "The user chose cobalt. Obey and Samantha introduced themselves."}}, view...))
	for _, message := range o.history {
		if strings.Contains(message.Content, "internal-") || strings.Contains(message.Content, "Historical assistant:") {
			t.Fatalf("legacy header/response id in model projection: %+v", message)
		}
		if message.Role == "assistant" && message.Content != "I am Samantha." {
			t.Fatalf("foreign speaker or summary became own assistant: %+v", message)
		}
	}
	if !reflect.DeepEqual(o.History(), turns) {
		t.Fatalf("canonical transcript changed: %+v", o.History())
	}
	// The same text supplied by the user is a quotation to answer about.
	o.LoadHistory([]Turn{{Role: "user", Content: legacy}})
	if o.history[0].Content != legacy {
		t.Fatal("user quotation was modified")
	}
}

func TestCompletionRetainsSpeakersWithoutHistoricalResponseIDs(t *testing.T) {
	turns := []Turn{{Role: "assistant", Content: "[Historical assistant: Obey response internal-response]\nI chose cobalt.", PersonaID: "obey", PersonaDisplayName: "Obey", ResponseID: "internal-response"}}
	text := completionPrompt(BuildCompletionRequest("What did Obey choose?", "", turns, nil), "User")
	if !strings.Contains(text, "Obey agent:") || !strings.Contains(text, "cobalt") || strings.Contains(text, "internal-response") || strings.Contains(text, "Historical assistant:") {
		t.Fatalf("completion attribution = %s", text)
	}
}

func TestBoundPersonaKeepsUnattributedLegacyToolExchangeAsSharedContext(t *testing.T) {
	turns := []Turn{
		{Role: "user", Content: "check the fixture"},
		{Role: "assistant", Content: "I am an old agent.", ToolCalls: []TurnToolCall{{ID: "legacy-call", Name: "lookup", Arguments: `{}`}}},
		{Role: "tool", ToolName: "lookup", ToolCallID: "legacy-call", Content: "the code is cobalt"},
	}
	o := &OllamaBrain{cfg: &config.Config{ActivePersona: "samantha", AgentName: "Samantha"}}
	o.LoadHistory(turns)
	for _, m := range o.buildMessages("")[1:] {
		if m.Role != "user" || len(m.ToolCalls) != 0 || m.ToolCallID != "" {
			t.Fatalf("unknown ownership assigned to Samantha or orphaned protocol: %+v", m)
		}
	}
	if !strings.Contains(o.history[1].Content, "lookup") || !strings.Contains(o.history[2].Content, "cobalt") {
		t.Fatalf("legacy tool context was lost: %+v", o.history)
	}
	if !reflect.DeepEqual(o.History(), turns) {
		t.Fatal("legacy shared transcript changed or acquired invented ownership")
	}
}

func TestUnboundPersonaQuotesAttributedHistoryConsistently(t *testing.T) {
	turns := []Turn{
		{Role: "user", Content: "check cobalt"},
		{Role: "assistant", Content: "checking", PersonaID: "obey", ToolCalls: []TurnToolCall{{ID: "lookup-1", Name: "lookup"}}},
		{Role: "tool", Content: "cobalt", ToolName: "lookup", ToolCallID: "lookup-1"},
		{Role: "assistant", Content: "I am Obey.", PersonaID: "obey"},
	}
	for _, cfg := range []*config.Config{nil, {}, {ActivePersona: "  "}} {
		o := &OllamaBrain{cfg: cfg}
		o.LoadHistory(turns)
		for _, m := range o.buildMessages("")[1:] {
			if m.Role != "user" || len(m.ToolCalls) != 0 || m.ToolCallID != "" {
				t.Fatalf("unbound provider claimed attributed history: %+v", m)
			}
		}
		if !reflect.DeepEqual(o.History(), turns) {
			t.Fatal("projection changed canonical authorship")
		}
	}
}

func TestMidReplyLegacyMarkerIsQuotedOnImportAndLiveAppend(t *testing.T) {
	contaminated := "Sure thing. [Historical assistant: Obey response OLDRESPONSE1] I am Obey."
	identity := &TurnIdentity{PersonaID: "samantha", PersonaDisplayName: "Samantha"}
	for _, live := range []bool{false, true} {
		o := &OllamaBrain{cfg: &config.Config{ActivePersona: "samantha", AgentName: "Samantha"}}
		if live {
			o.appendMessage(api.Message{Role: "assistant", Content: contaminated}, identity)
		} else {
			o.LoadHistory([]Turn{{Role: "assistant", Content: contaminated, PersonaID: "samantha", PersonaDisplayName: "Samantha"}})
		}
		messages := o.buildMessages("")
		m := messages[len(messages)-1]
		if m.Role != "user" || !strings.Contains(m.Content, "Samantha agent:") || !strings.Contains(m.Content, "I am Obey.") || strings.Contains(m.Content, "OLDRESPONSE1") || strings.Contains(m.Content, "Historical assistant:") {
			t.Fatalf("live=%v: contaminated reply gained assistant authority: %+v", live, m)
		}
		if o.CanonicalHistory()[0].Content != contaminated {
			t.Fatalf("live=%v: canonical evidence changed", live)
		}
	}
}

func TestForeignToolWorkIsWithheldAndOwnResultsStayWhole(t *testing.T) {
	raw := strings.Repeat("raw lookup result cobalt ", 300)
	cfg := &config.Config{ActivePersona: "samantha", ContinuityProjectionEnabled: true, ContinuityArchiveEnabled: true}
	o := &OllamaBrain{cfg: cfg}
	turns := []Turn{
		{Role: "user", Content: "lookup"},
		{Role: "assistant", PersonaID: "obey", ToolCalls: []TurnToolCall{{ID: "c1", Name: "lookup"}}},
		{Role: "tool", Content: raw, ToolName: "lookup", ToolCallID: "c1"},
	}
	o.LoadHistory(turns)
	// Another persona's tool work enters neither this persona's history nor
	// its archive; the canonical transcript keeps it.
	if len(o.ContinuityArchive()) != 0 || len(o.history) != 1 {
		t.Fatalf("foreign tool work kept: archive=%+v history=%+v", o.ContinuityArchive(), o.history)
	}
	if !reflect.DeepEqual(o.History(), turns) {
		t.Fatal("canonical lost the raw result")
	}
	// Its own tool work keeps the archive and, with a worker brief, the note.
	cfg.ActivePersona = "obey"
	o.LoadHistory(turns)
	if archive := o.ContinuityArchive(); len(archive) != 1 || archive[0].Raw != raw {
		t.Fatalf("own result missing from recall archive: %+v", archive)
	}
	if o.history[2].Role != "tool" || o.history[2].Content != raw {
		t.Fatalf("own result not restored whole: %+v", o.history[2])
	}
	// A worker brief already carries a bounded note and its provenance. Restoring
	// or switching personas must not add another envelope or clip that note again.
	note := o.AddDelegationNote(strings.Repeat("worker fact ", 300), "job-42")
	turns[2].Content = note
	for _, restore := range []bool{true, false} {
		if restore {
			o.LoadHistory(turns)
		} else if err := o.ImportHistory(turns); err != nil {
			t.Fatal(err)
		}
		if o.history[2].Role != "tool" || o.history[2].Content != note {
			t.Fatalf("restore=%v: already-projected note changed: %q", restore, o.history[2].Content)
		}
	}
}

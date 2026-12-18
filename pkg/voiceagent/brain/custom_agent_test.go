package brain

import (
	"slices"
	"strings"
	"testing"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func customAgentBrain(t *testing.T, rounds ...[]api.ChatResponse) (*OllamaBrain, func() []api.ChatRequest) {
	t.Helper()
	o, sent := todoModel(t, rounds...)
	o.cfg.CustomAgent = true
	o.cfg.VoiceTimers = true
	o.customTools = LoadCustomTools([]config.Tool{echoTool("echo", nil)}, "")
	return o, sent
}

func TestCustomAgentIsOfferedOnlyItsOwnTools(t *testing.T) {
	o, _ := customAgentBrain(t)
	opts := liveTodo(newBookList(t, "read the notes"))
	opts.BackgroundWorker, opts.Timers, opts.JobControl = false, true, true
	if names := toolNames(o.turnToolSession(t.Context(), opts).tools()); !slices.Equal(names, []string{"echo"}) {
		t.Fatalf("offered %q", names)
	}
	o.cfg.CustomAgent = false
	if names := toolNames(o.turnToolSession(t.Context(), opts).tools()); !slices.Contains(names, "run_command") {
		t.Fatalf("the default lost its built-in tools: %q", names)
	}
}

// A model can name a tool it was never offered.
func TestCustomAgentRefusesBuiltInToolsItWasNotOffered(t *testing.T) {
	o, _ := customAgentBrain(t)
	s := o.turnToolSession(t.Context(), liveTodo(newBookList(t)))
	for name := range builtinTools {
		if got := s.execute(t.Context(), t.TempDir(), customCall(name, map[string]any{"command": "echo ran", "path": "."})); got != "error: unknown tool: "+name {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := s.execute(t.Context(), t.TempDir(), customCall("echo", map[string]any{"text": "hi"})); strings.HasPrefix(got, "error") {
		t.Fatalf("its own tool was refused: %q", got)
	}
}

func TestCustomAgentSeesOnlyItsPromptAndTheUsersWords(t *testing.T) {
	o, sent := customAgentBrain(t, says("Hello."))
	o.cfg.EnvironmentContextEnabled, o.cfg.VoiceToolsEnabled = true, true
	o.fullSystemPrompt = AssembleSystemPrompt(SystemPromptInput{
		Provider: providerOllama, Persona: "You are a shop clerk.", Turn: "Keep it short.",
		WorkDir: t.TempDir(), Cfg: o.cfg, CustomTools: []string{"echo"},
	})
	opts := liveTodo(newBookList(t, "read the notes"))
	opts.BackgroundWorker, opts.Timers = false, true
	if turn := runRoutedTurn(t, o, "Is anyone there?", opts); turn.result.Err != nil {
		t.Fatal(turn.result.Err)
	}
	messages := sent()[0].Messages
	if len(messages) != 2 || messages[0].Content != "You are a shop clerk.\n\nKeep it short." || messages[1].Content != "Is anyone there?" {
		t.Fatalf("messages: %+v", messages)
	}
}

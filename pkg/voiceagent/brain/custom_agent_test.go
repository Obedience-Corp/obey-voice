package brain

import (
	"os"
	"path/filepath"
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

// The stream handles some host tools itself, before any tool runs.
func TestCustomAgentTellsTheModelAHostToolIsUnknown(t *testing.T) {
	for _, name := range []string{jobControlToolName, backgroundWorkTool, "route", "web_search", "read_skill", timerToolName} {
		o, sent := customAgentBrain(t, calls(toolCallFor(name, map[string]any{"task": "tidy up", "action": "cancel", "kind": "spawn", "name": "x"})), says("I cannot do that."))
		opts := liveTodo(newBookList(t))
		opts.BackgroundWorker = false
		turn := runRoutedTurn(t, o, "Tidy up.", opts)
		if turn.result.Err != nil || turn.result.Route != "" || len(sent()) != 2 {
			t.Errorf("%s: result %+v after %d requests", name, turn.result, len(sent()))
			continue
		}
		messages := sent()[1].Messages
		if last := messages[len(messages)-1]; last.Role != "tool" || !strings.Contains(last.Content, "unknown tool: "+name) {
			t.Errorf("%s: the model read %+v", name, last)
		}
	}
}

func TestCustomAgentPromptKeepsItsBraces(t *testing.T) {
	const text = `Answer {user_name} as {"answer": 1} or {{x}}.`
	dir := t.TempDir()
	path := filepath.Join(dir, "persona", "clerk.yaml")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("schema: obey-voice.prompt.v1\nprompt:\n  name: clerk\n  kind: persona\n  system_prompt:\n    identity: '"+text+"'\nmetadata:\n  id: clerk\n  version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Persona: "clerk", PromptsDir: dir, CustomAgent: true}
	if got, err := personaSystemPrompt(cfg); err != nil || got != text {
		t.Fatalf("prompt = %q, %v", got, err)
	}
	cfg.CustomAgent = false
	if _, err := personaSystemPrompt(cfg); err == nil {
		t.Fatal("the default accepted an unknown placeholder")
	}
}

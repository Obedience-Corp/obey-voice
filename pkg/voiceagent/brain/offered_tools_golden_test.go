package brain

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/delegation"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/skills"
)

// offeredToolCases are the tool lists each kind of turn is offered, as the
// bytes Ollama is sent. everything turns on each optional built-in at once,
// so their order is pinned too.
func offeredToolCases(t *testing.T) []struct {
	name  string
	tools api.Tools
} {
	t.Helper()
	runtime, err := delegation.New(context.Background(), &delegationClientStub{started: make(chan struct{})}, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	catalog := []skills.Skill{{Name: "planner", Description: "Plan a week."}}
	everything := func(s *toolSession) *toolSession {
		s.viewImage = func(context.Context, string) (string, bool, toolEnd) { return "", false, toolSucceeded() }
		s.imageGen = &fakeGenerator{}
		s.jobControl, s.timer = true, true
		s.todos = newBookList(t)
		s.delegation = runtime
		return s
	}
	strict := func() *WorkerBudget { return NewWorkerBudget(BudgetLimits{StrictTools: true, MaxToolCalls: 5}) }
	tiers := &WorkerTierAvailability{Simple: true, Medium: true}
	return []struct {
		name  string
		tools api.Tools
	}{
		{"direct", (&toolSession{routerPolicy: RouterToolsDirect}).tools()},
		{"direct with skills", (&toolSession{routerPolicy: RouterToolsDirect, catalog: catalog}).tools()},
		{"direct with everything", everything(&toolSession{routerPolicy: RouterToolsDirect, catalog: catalog}).tools()},
		{"direct with everything, inline", everything(&toolSession{routerPolicy: RouterToolsDirect, catalog: catalog, inline: true}).tools()},
		{"direct with everything and a hand-off", withBackgroundWork(everything(&toolSession{routerPolicy: RouterToolsDirect, catalog: catalog}).tools(), nil)},
		{"worker", (&toolSession{routerPolicy: RouterToolsLegacy}).tools()},
		{"worker with skills", (&toolSession{routerPolicy: RouterToolsLegacy, catalog: catalog}).tools()},
		{"route_only", (&toolSession{routerPolicy: RouterToolsRouteOnly}).tools()},
		{"route_only with skills", (&toolSession{routerPolicy: RouterToolsRouteOnly, catalog: catalog}).tools()},
		{"route_only with everything", everything(&toolSession{routerPolicy: RouterToolsRouteOnly, catalog: catalog}).tools()},
		{"route_only tiered with everything", everything(&toolSession{routerPolicy: RouterToolsRouteOnly, catalog: catalog, workerTiers: tiers}).tools()},
		{"route_only single call", (&toolSession{routerPolicy: RouterToolsRouteOnly, singleCall: true}).tools()},
		{"route_only single call, tiered", (&toolSession{routerPolicy: RouterToolsRouteOnly, singleCall: true, workerTiers: tiers}).tools()},
		{"strict worker", (&toolSession{routerPolicy: RouterToolsLegacy, budget: strict()}).tools()},
		{"strict worker with skills", (&toolSession{routerPolicy: RouterToolsLegacy, catalog: catalog, budget: strict()}).tools()},
		{"strict worker with everything", everything(&toolSession{routerPolicy: RouterToolsLegacy, catalog: catalog, budget: strict()}).tools()},
	}
}

// toolSurfaceCases are the tool paragraphs of the system prompt.
func toolSurfaceCases() []struct {
	name string
	cfg  *config.Config
} {
	return []struct {
		name string
		cfg  *config.Config
	}{
		{"no config", nil},
		{"tools off", &config.Config{}},
		{"direct", &config.Config{VoiceToolsEnabled: true, VoiceRouterTools: "direct"}},
		{"worker", config.WorkerBrainConfig(&config.Config{VoiceToolsEnabled: true, VoiceRouterTools: "route_only"})},
		{"route_only", &config.Config{VoiceToolsEnabled: true, VoiceRouterTools: "route_only"}},
		{"single_call", &config.Config{VoiceToolsEnabled: true, VoiceRouterTools: "single_call"}},
	}
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with UPDATE_GOLDEN=1 to create): %v", err)
	}
	if got != string(want) {
		t.Fatalf("%s changed\n got: %s\nwant: %s", name, got, want)
	}
}

// The tool list sits at the front of the prompt Ollama caches, so what each
// kind of turn is offered is pinned byte for byte.
func TestOfferedToolsMatchTheirGolden(t *testing.T) {
	var b strings.Builder
	for _, c := range offeredToolCases(t) {
		raw, err := json.Marshal(c.tools)
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString("== " + c.name + "\n" + string(raw) + "\n")
	}
	checkGolden(t, "offered_tools.golden", b.String())
}

func TestToolSurfaceMatchesItsGolden(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	var b strings.Builder
	for _, c := range toolSurfaceCases() {
		b.WriteString("== " + c.name + "\n" + ToolSurfaceContext(c.cfg) + "\n")
	}
	checkGolden(t, "tool_surface.golden", b.String())
}

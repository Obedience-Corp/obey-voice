package pipeline

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
)

// historyBrain is a fakeBrain that remembers a conversation, so a spawn can be
// tested against the history the talking brain actually holds.
type historyBrain struct {
	fakeBrain
	turns []brain.Turn
}

func (h *historyBrain) History() []brain.Turn { return h.turns }

// promptWorker records the prompt the worker was handed. That string is the
// whole point of this change: it used to be one utterance.
type promptWorker struct {
	fakeBrain
	mu     sync.Mutex
	prompt string
}

func (w *promptWorker) ThinkFull(_ context.Context, input string, _ brain.StreamOptions) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.prompt = input
	return "done", nil
}

func (w *promptWorker) seen() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.prompt
}

func torpedoHistory() []brain.Turn {
	return []brain.Turn{
		{Role: "user", Content: "I need a design for a lightweight homing torpedo."},
		{Role: "assistant", Content: "A shaped charge and an acoustic seeker. Shall I draft the brief?"},
		{Role: "tool", Content: "[tool:route]\nroute=chat"},
		{Role: "assistant", Content: "This is a multi-phase build, so I will run it as a festival."},
	}
}

func TestSpawnBriefCarriesTheConversationAndMarksTheTrigger(t *testing.T) {
	brief := spawnBrief(torpedoHistory(), "Yes, please begin.", "", nil, "")

	for _, want := range []string{
		"lightweight homing torpedo",
		"run it as a festival",
		"The user then said: Yes, please begin.",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief missing %q:\n%s", want, brief)
		}
	}
	// The trigger is labeled as the trigger, not presented as the whole task.
	if strings.HasPrefix(strings.TrimSpace(brief), "Yes") {
		t.Errorf("brief opens with the bare utterance:\n%s", brief)
	}
}

// The instruction that answers the incident: a worker that cannot tell what it
// was asked must not go find something else to do.
func TestSpawnBriefForbidsGoingHunting(t *testing.T) {
	brief := spawnBrief(torpedoHistory(), "Yes.", "", nil, "")
	for _, want := range []string{"Do not search for other work", "not your task"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief missing the no-hunting instruction %q:\n%s", want, brief)
		}
	}
}

// Tool traffic is the talking brain's own bookkeeping; a different provider's
// worker cannot use it and it only spends the budget.
func TestSpawnBriefDropsToolTurns(t *testing.T) {
	brief := spawnBrief(torpedoHistory(), "Do it", "", nil, "")
	if strings.Contains(brief, "[tool:route]") {
		t.Errorf("brief carried tool traffic:\n%s", brief)
	}
}

func TestSpawnBriefIsBounded(t *testing.T) {
	var long []brain.Turn
	for i := 0; i < 200; i++ {
		long = append(long, brain.Turn{Role: "user", Content: strings.Repeat("x", 500)})
	}
	brief := spawnBrief(long, "go ahead", "", nil, "")
	// The conversation block is clipped; the framing and trigger ride on top.
	if len(brief) > spawnBriefBytes+1024 {
		t.Fatalf("brief is %d bytes, want it bounded near %d", len(brief), spawnBriefBytes)
	}
}

type briefNames map[string]string

func (n briefNames) Display(id string) string {
	if name, ok := n[id]; ok {
		return name
	}
	return id
}

func TestSpawnBriefNamesTheHuman(t *testing.T) {
	renames := briefNames{"speaker-1": "Ana"}
	for _, tc := range []struct {
		label      string
		names      brain.SpeakerNames
		configured string
		want       string
	}{
		{"", nil, "Lance", "Lance: Pull the quarterly numbers."},
		{"", nil, "", "User: Pull the quarterly numbers."},
		{"unknown", renames, "Lance", "Lance: Pull the quarterly numbers."},
		{"Unknown", nil, "", "User: Pull the quarterly numbers."},
		{"Maria", renames, "Lance", "Maria: Pull the quarterly numbers."},
		{"Maria", nil, "", "Maria: Pull the quarterly numbers."},
		{"speaker-1", renames, "Lance", "Ana: Pull the quarterly numbers."},
		{"speaker-2", renames, "Lance", "Unknown: Pull the quarterly numbers."},
	} {
		brief := spawnBrief([]brain.Turn{{Role: "user", Speaker: tc.label, Content: "Pull the quarterly numbers."}}, "yes", "", tc.names, tc.configured)
		if !strings.Contains(brief, tc.want) {
			t.Errorf("speaker %q, configured %q: brief lacks %q:\n%s", tc.label, tc.configured, tc.want, brief)
		}
		if strings.Contains(brief, "unknown") {
			t.Errorf("speaker %q: brief names the unidentified label:\n%s", tc.label, brief)
		}
	}
}

func TestIsBareContinuation(t *testing.T) {
	bare := []string{
		"Yes", "yes.", "Yeah!", "sure", "OK", "okay", "please",
		"Do it.", "do that", "go ahead", "Continue, please.", "keep going",
		"yes please", "ok sure", "yes and continue", "  ", "Proceed.",
	}
	for _, s := range bare {
		if !isBareContinuation(s) {
			t.Errorf("%q should read as a bare continuation", s)
		}
	}
	real := []string{
		"search the web for torpedo seekers",
		"yes, search the web for that",
		"do it in the ironman campaign",
		"continue the festival scaffold",
		"build this",
	}
	for _, s := range real {
		if isBareContinuation(s) {
			t.Errorf("%q carries a task and must not read as bare", s)
		}
	}
}

func TestSpawnLacksTask(t *testing.T) {
	if !spawnLacksTask(nil, "Yes.") {
		t.Error("an assent with no conversation behind it has no task")
	}
	if spawnLacksTask(torpedoHistory(), "Yes.") {
		t.Error("an assent with a conversation behind it is a task")
	}
	if spawnLacksTask(nil, "search the web for torpedo seekers") {
		t.Error("a stated request is a task even with no history")
	}
	// Tool-only history is no history.
	if !spawnLacksTask([]brain.Turn{{Role: "tool", Content: "[tool:route]"}}, "do it") {
		t.Error("tool traffic is not a conversation")
	}
}

// newSpawnAgency wires a pipeline whose brain holds turns and whose worker
// records its prompt.
func newSpawnAgency(t *testing.T, turns []brain.Turn) (*Agency, *promptWorker, *progressiveFakeTTS, func()) {
	t.Helper()
	provider := &progressiveFakeTTS{}
	player := newFakePlayer(time.Millisecond)
	worker := &promptWorker{}
	jobs := job.NewTable(context.Background())
	p := &Pipeline{
		TTS:    provider,
		Player: player,
		Events: events.NewBus(),
		Brain:  &historyBrain{turns: turns},
	}
	agency := NewAgency(p, jobs, worker, &config.Config{}, nil)
	agency.Wire()
	return agency, worker, provider, func() { player.Close() }
}

func routeSpawn(agency *Agency, transcript string) {
	p := agency.pipeline
	metrics := newTurnMetrics()
	turn := p.newTurnConductor(metrics)
	agency.HandleRoute(context.Background(), turn, metrics, RouteDecision{
		Kind:       RouteSpawn,
		Transcript: transcript,
		Source:     "test",
	})
}

// The regression this whole change exists for: the worker must receive the
// conversation, not the single word that triggered the spawn.
func TestSpawnHandsTheWorkerTheConversation(t *testing.T) {
	agency, worker, _, cleanup := newSpawnAgency(t, torpedoHistory())
	defer cleanup()

	routeSpawn(agency, "Yes, please begin.")

	deadline := time.After(2 * time.Second)
	for worker.seen() == "" {
		select {
		case <-deadline:
			t.Fatal("worker never ran")
		case <-time.After(5 * time.Millisecond):
		}
	}
	prompt := worker.seen()
	if prompt == "Yes, please begin." {
		t.Fatal("worker still receives the bare utterance")
	}
	if !strings.Contains(prompt, "lightweight homing torpedo") {
		t.Fatalf("worker prompt lost the conversation:\n%s", prompt)
	}
}

// An assent with nothing behind it must not start a job at all.
func TestSpawnOnABareAssentAsksInsteadOfGuessing(t *testing.T) {
	agency, worker, provider, cleanup := newSpawnAgency(t, nil)
	defer cleanup()

	routeSpawn(agency, "Yes.")

	if got := len(agency.jobs.Status()); got != 0 {
		t.Fatalf("started %d jobs on a bare assent, want 0", got)
	}
	if worker.seen() != "" {
		t.Fatalf("worker ran on a bare assent with prompt %q", worker.seen())
	}
	spoken := strings.Join(provider.Calls(), " ")
	if !strings.Contains(strings.ToLower(spoken), "what should i do") {
		t.Fatalf("assistant did not ask what to do; it said %q", spoken)
	}
	if strings.Contains(strings.ToLower(spoken), "working on it") {
		t.Fatalf("assistant acked work it never started: %q", spoken)
	}
}

// The label the user sees stays the utterance; only the worker's prompt grew.
func TestSpawnJobLabelStaysTheUtterance(t *testing.T) {
	agency, _, _, cleanup := newSpawnAgency(t, torpedoHistory())
	defer cleanup()

	routeSpawn(agency, "build this")

	status := agency.jobs.Status()
	if len(status) == 0 {
		t.Fatal("no job started")
	}
	if status[0].Task != "build this" {
		t.Fatalf("job label = %q, want the utterance", status[0].Task)
	}
}

// The worker learns which persona it works for, so "change your model" names
// a profile; the admitted response decides, and the bound config backs it up.
func TestSpawnBriefNamesTheSpeakingPersonaID(t *testing.T) {
	if brief := spawnBrief(torpedoHistory(), "Do it", "", nil, ""); strings.Contains(brief, "persona with id") {
		t.Fatalf("an unnamed persona got an id line:\n%s", brief)
	}
	for _, tc := range []struct{ name, response, bound, want string }{
		{"admitted response", "mira", "ember", "mira"},
		{"bound config", "", "ember", "ember"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agency, worker, _, cleanup := newSpawnAgency(t, torpedoHistory())
			defer cleanup()
			agency.ReplaceWorker(worker, &config.Config{ActivePersona: tc.bound}, nil)
			metrics := newTurnMetrics()
			metrics.response.PersonaID = tc.response
			agency.HandleRoute(context.Background(), agency.pipeline.newTurnConductor(metrics), metrics, RouteDecision{Kind: RouteSpawn, Transcript: "Yes, please begin.", Source: "test"})
			deadline := time.After(2 * time.Second)
			for worker.seen() == "" {
				select {
				case <-deadline:
					t.Fatal("worker never ran")
				case <-time.After(5 * time.Millisecond):
				}
			}
			prompt := worker.seen()
			if want := `persona with id "` + tc.want + `"`; strings.Count(prompt, "persona with id") != 1 || !strings.Contains(prompt, want) {
				t.Fatalf("worker prompt lacks %s:\n%s", want, prompt)
			}
		})
	}
}

func TestSpawnBriefLeavesOutTheHandoffLine(t *testing.T) {
	history := []brain.Turn{
		{Role: "user", Content: "What should we plan?"},
		{Role: "assistant", Content: spawnAcknowledgement, PersonaDisplayName: "Veronica"},
		{Role: "assistant", Content: "Let's start by creating a festival.", PersonaDisplayName: "Veronica"},
		{Role: "user", Content: "about temporary festivals."},
		{Role: "assistant", Content: spawnQueuedAcknowledgement, PersonaDisplayName: "Veronica"},
	}
	brief := spawnBrief(history, "about temporary festivals.", "veronica", nil, "")
	if strings.Contains(brief, spawnAcknowledgement) || strings.Contains(brief, spawnQueuedAcknowledgement) {
		t.Fatalf("the brief repeats the handoff line a worker then returns as its answer:\n%s", brief)
	}
	if !strings.Contains(brief, "Let's start by creating a festival.") {
		t.Fatalf("a real reply was dropped:\n%s", brief)
	}
}

func TestAssignedSpawnBriefGivesTheWorkerThePersonasTask(t *testing.T) {
	const task = "List every subcommand in the CLI's help."
	brief := assignedSpawnBrief(nil, "Spin up a worker and see what it can do.", task, "", nil, "")
	for _, want := range []string{"The user then said: Spin up a worker", "The assistant gave you this task: " + task, "Do only the task the assistant gave you"} {
		if !strings.Contains(brief, want) {
			t.Fatalf("brief lacks %q:\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "requested by the latest user utterance") {
		t.Fatalf("brief still points the worker at the user's words:\n%s", brief)
	}
	if spawnBrief(nil, "Do it", "", nil, "") != assignedSpawnBrief(nil, "Do it", "", "", nil, "") {
		t.Fatal("a brief with no assigned task changed")
	}
}

func TestRanSpawnBriefListsWhatTheTurnAlreadyRan(t *testing.T) {
	if got := ranSpawnBrief(nil); got != "" {
		t.Fatalf("no calls: %q", got)
	}
	got := ranSpawnBrief([]string{"run_command ssh host true", "read_file notes.txt"})
	for _, want := range []string{"Do not run them again", "- run_command ssh host true\n", "- read_file notes.txt\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("brief %q lacks %q", got, want)
		}
	}
	many := make([]string, ranSpawnBriefLines+5)
	for i := range many {
		many[i] = fmt.Sprintf("run_command step %d", i)
	}
	got = ranSpawnBrief(many)
	if !strings.Contains(got, "(5 earlier calls not listed)") || strings.Contains(got, "step 4\n") || !strings.Contains(got, fmt.Sprintf("step %d\n", len(many)-1)) {
		t.Fatalf("long list: %q", got)
	}
}

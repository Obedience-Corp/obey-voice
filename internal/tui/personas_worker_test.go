package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Editing a persona must hand back the worker it was saved with. A form that
// silently drops brain.worker would quietly retire the choice on every save.
func TestPersonaFormRoundTripsTheWorker(t *testing.T) {
	p := &persona.Profile{
		ID:          "jarvis",
		DisplayName: "Jarvis",
		Brain: persona.Brain{
			Provider: "ollama",
			Model:    "qwen3:30b",
			Worker:   persona.Worker{Provider: "grok", Model: "grok-4.6"},
		},
	}
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama"}, p)
	m.prefillStack(p)

	got := m.formBrain().Worker
	if got.Provider != "grok" || got.Model != "grok-4.6" {
		t.Fatalf("worker round-trip = %+v, want grok/grok-4.6", got)
	}
}

// "(default)" is index 0 on every stack row, and it means inherit — the form
// must not invent a worker for a persona that never named one.
func TestPersonaFormWorkerDefaultsToInherit(t *testing.T) {
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama"}, nil)
	m.prefillStack(nil)

	if got := m.formBrain().Worker; got.Provider != "" || got.Model != "" {
		t.Fatalf("a fresh form claimed a worker: %+v", got)
	}
	if m.workerModelLabel() != stackDefaultLabel {
		t.Fatalf("worker model row = %q, want %q", m.workerModelLabel(), stackDefaultLabel)
	}
}

// ←/→ cycles the Worker row like every other stack row.
func TestPersonaFormCyclesTheWorkerRow(t *testing.T) {
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama"}, nil)
	m.prefillStack(nil)
	m.formRow = formRowWorkerProvider

	m.cycleStackRow(1)
	if got := m.formBrain().Worker.Provider; got != config.WorkerProviders[0] {
		t.Fatalf("→ on the Worker row = %q, want %q", got, config.WorkerProviders[0])
	}
	m.cycleStackRow(-1)
	if got := m.formBrain().Worker.Provider; got != "" {
		t.Fatalf("← back to (default) = %q, want inherit", got)
	}
}

// Switching the worker backend drops a pin the new one cannot load — the same
// rule the brain model row follows.
func TestPersonaFormWorkerBackendSwitchDropsAStaleModel(t *testing.T) {
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama"}, nil)
	m.prefillStack(nil)
	m.applyBrainModels(personaModelsMsg{seq: m.brainModels.seq, providers: fakeScan(map[string][]string{
		"ollama": {"qwen3:8b"},
		"grok":   {"grok-4.6"},
	})})
	m.workerProviderIdx = providerIndex(stackWorkerProviders(), "ollama")
	m.workerModel = "qwen3:8b"
	m.formRow = formRowWorkerProvider

	// ollama → grok: qwen3:8b is not a grok model.
	m.cycleStackRow(1)
	if m.workerModel != "" {
		t.Fatalf("stale worker model survived the backend switch: %q", m.workerModel)
	}
}

// A pending scan reports "unknown", not "empty". Clamping on unknown would
// wipe a saved model the scan simply had not returned yet.
func TestPersonaFormWorkerKeepsModelWhileTheScanIsPending(t *testing.T) {
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama"}, nil)
	m.prefillStack(nil)
	m.workerProviderIdx = providerIndex(stackWorkerProviders(), "ollama")
	m.workerModel = "qwen3:8b"

	m.clampSelectedWorkerModel()

	if m.workerModel != "qwen3:8b" {
		t.Fatalf("pending scan wiped the worker model: %q", m.workerModel)
	}
}

// The rows have to be on screen and reachable, or the choice may as well not
// exist — the same discoverability bar the brain rows are held to.
func TestPersonaFormShowsTheWorkerRows(t *testing.T) {
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama"}, nil)
	m.formMode = "create"
	m.prefillStack(nil)

	view := stripANSI(m.View())
	if !strings.Contains(view, "Worker") || !strings.Contains(view, "Worker model") {
		t.Fatalf("form is missing the worker rows:\n%s", view)
	}
	// An app with no worker chosen says so here rather than implying one.
	if !strings.Contains(view, "Settings has no worker yet") {
		t.Fatalf("form did not disclose the unset app worker:\n%s", view)
	}
}

// Arrow-only navigation must pass through the Memory, Compaction, Work and
// worker rows on the way down.
func TestPersonaFormArrowsReachTheWorkerRows(t *testing.T) {
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama"}, nil)
	m.formMode = "create"
	m.prefillStack(nil)
	m.setFormRow(formRowBrainModel)

	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyDown})
	if m.formRow != formRowContextWindow {
		t.Fatalf("↓ from Brain model = %d, want Memory %d", m.formRow, formRowContextWindow)
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyDown})
	if m.formRow != formRowCompactModel {
		t.Fatalf("↓ from Memory = %d, want Compaction %d", m.formRow, formRowCompactModel)
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyDown})
	if m.formRow != formRowWork {
		t.Fatalf("↓ from Compaction = %d, want Work %d", m.formRow, formRowWork)
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyDown})
	if m.formRow != formRowWorkerProvider {
		t.Fatalf("↓ from Work = %d, want Worker %d", m.formRow, formRowWorkerProvider)
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyDown})
	if m.formRow != formRowWorkerModel {
		t.Fatalf("↓ from Worker = %d, want Worker model %d", m.formRow, formRowWorkerModel)
	}
}

// Exercise the form's real create/edit writers, then read the YAML back and
// resolve the runtime config. Stubbed save callbacks missed a dropped Worker.
func TestPersonaWorkerFormPersistsCreationAndEdit(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	cfg := &config.Config{BrainProvider: "ollama", VoiceWorkerProvider: "ollama", VoiceWorkerModel: "global-worker"}
	m := newPersonas(cfg)
	m.width, m.height = 100, 35
	m.beginCreate()
	m.nameInput.SetValue("Worker fixture")
	m.promptTA.SetValue("You are a helpful guide.")
	m.workerProviderIdx = providerIndex(stackWorkerProviders(), "codex")
	m.workerModel = "fixture-codex"
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if m.formMode != "" {
		t.Fatalf("create failed: %s", m.message)
	}
	check := func(provider, model, host string) {
		t.Helper()
		p, err := persona.Load("worker-fixture")
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Brain.Worker; got.Provider != provider || got.Model != model || got.OllamaHost != host {
			t.Fatalf("saved worker = %+v", got)
		}
		effective := &config.Config{BrainProvider: "ollama", VoiceWorkerProvider: "ollama", VoiceWorkerModel: "global-worker"}
		persona.Apply(effective, p)
		if config.VoiceWorkerProviderOf(effective) != provider || effective.VoiceWorkerModel != model {
			t.Fatalf("runtime worker = %s/%s", config.VoiceWorkerProviderOf(effective), effective.VoiceWorkerModel)
		}
	}
	check("codex", "fixture-codex", "")
	m.beginEditAt(formRowWorkerProvider)
	m.workerProviderIdx = providerIndex(stackWorkerProviders(), "ollama")
	m.workerModel, m.workerOllamaHost = "fixture-local", "http://worker:11434"
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if m.formMode != "" {
		t.Fatalf("edit failed: %s", m.message)
	}
	check("ollama", "fixture-local", "http://worker:11434")
	m.beginEditAt(formRowName)
	m.nameInput.SetValue("Renamed worker fixture")
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlJ})
	check("ollama", "fixture-local", "http://worker:11434")
}

func TestPersonaFormPreservesTierOverridesAndReportsOwnership(t *testing.T) {
	enabled := true
	p := &persona.Profile{ID: "jarvis", DisplayName: "Jarvis", Brain: persona.Brain{WorkerTiers: &config.WorkerTierOverrides{Simple: &config.WorkerTierOverride{Enabled: &enabled}}}}
	w := config.DefaultVoiceWorkers()
	w.Mode = config.WorkerModeTiered
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama", VoiceWorkers: w}, p)
	m.prefillStack(p)
	got := m.formBrain().WorkerTiers
	if got == nil || got.Simple.Enabled == nil || !*got.Simple.Enabled {
		t.Fatal("editor discarded override")
	}
	*got.Simple.Enabled = false
	if !*p.Brain.WorkerTiers.Simple.Enabled || !*m.workerTiers.Simple.Enabled {
		t.Fatal("editor shares profile or returned patch")
	}
	m.formMode = "edit"
	view := stripANSI(m.View())
	if !strings.Contains(view, "persona overrides + Settings") || !strings.Contains(view, "legacy selection") {
		t.Fatalf("ownership missing from rendered form: %s", view)
	}
	m.formRow = formRowWorkerProvider
	if !strings.Contains(m.formRowHelp(), "brain.worker_tiers") {
		t.Fatal("UI claims legacy worker applies in tiered mode")
	}
}

// The Work row lists every choice on screen with a check on the current one,
// ←/→ moves the check, and the choice is saved by the form's real writers.
func TestPersonaFormWorkRowListsChoicesInlineAndPersists(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	cfg := &config.Config{BrainProvider: "ollama", VoiceWorkerProvider: "ollama", VoiceWorkerModel: "global-worker"}
	m := newPersonas(cfg)
	m.width, m.height = 120, 40
	m.beginCreate()
	m.nameInput.SetValue("Rex")
	m.promptTA.SetValue("You are Rex.")
	m.brainProviderIdx = providerIndex(stackBrainProviders(), "claude")
	m.setFormRow(formRowWork)

	row := func() string {
		t.Helper()
		for _, line := range strings.Split(stripANSI(m.View()), "\n") {
			if strings.Contains(line, "Work ") && !strings.Contains(line, "Worker") {
				return line
			}
		}
		t.Fatalf("no Work row:\n%s", stripANSI(m.View()))
		return ""
	}
	if line := row(); !strings.Contains(line, "✓ (default) own") || !strings.Contains(line, "own") || !strings.Contains(line, "worker") {
		t.Fatalf("Work row = %q, want every choice with the default checked", line)
	}
	if !strings.Contains(m.formRowHelp(), "own model") {
		t.Fatalf("Work help = %q", m.formRowHelp())
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyRight})
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyRight})
	if line := row(); !strings.Contains(line, "✓ worker") || strings.Contains(line, "✓ own") || strings.Contains(line, "✓ (default)") {
		t.Fatalf("Work row after →→ = %q, want worker checked", line)
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if m.formMode != "" {
		t.Fatalf("create failed: %s", m.message)
	}
	p, err := persona.Load("rex")
	if err != nil {
		t.Fatal(err)
	}
	if p.Brain.Work != config.WorkWorker {
		t.Fatalf("saved work = %q", p.Brain.Work)
	}

	for i, item := range m.items {
		if item != nil && item.ID == "rex" {
			m.cursor = i
		}
	}
	m.beginEditAt(formRowWork)
	if line := row(); !strings.Contains(line, "✓ worker") {
		t.Fatalf("edit form opened with Work row %q", line)
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyLeft})
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if m.formMode != "" {
		t.Fatalf("edit failed: %s", m.message)
	}
	if p, err = persona.Load("rex"); err != nil || p.Brain.Work != config.WorkOwn {
		t.Fatalf("edited work = %q (%v)", p.Brain.Work, err)
	}
	effective := &config.Config{BrainProvider: "ollama"}
	persona.Apply(effective, p)
	if config.WorkOf(effective) != config.WorkOwn {
		t.Fatalf("bound work = %q", config.WorkOf(effective))
	}
}

// The Work row's default follows the Worker rows: a persona that names its
// own worker hands its work to it unless set to own.
func TestPersonaFormWorkDefaultFollowsTheWorkerRows(t *testing.T) {
	cfg := &config.Config{BrainProvider: "ollama", VoiceWorkerProvider: "ollama", VoiceWorkerModel: "global-worker"}
	m := newPersonas(cfg)
	m.width, m.height = 120, 40
	m.beginCreate()
	m.brainProviderIdx = providerIndex(stackBrainProviders(), "claude")
	lines := func() (work, worker string) {
		t.Helper()
		for _, line := range strings.Split(stripANSI(m.View()), "\n") {
			switch {
			case strings.Contains(line, "Work ") && !strings.Contains(line, "Worker"):
				work = line
			case strings.Contains(line, "Worker ") && !strings.Contains(line, "Worker model"):
				worker = line
			}
		}
		return work, worker
	}
	work, worker := lines()
	if !strings.Contains(work, "✓ (default) own") || !strings.Contains(worker, "unused") {
		t.Fatalf("with no worker of its own: Work %q, Worker %q", work, worker)
	}
	m.workerProviderIdx = providerIndex(stackWorkerProviders(), "codex")
	work, worker = lines()
	if !strings.Contains(work, "✓ (default) worker") || strings.Contains(worker, "unused") {
		t.Fatalf("with a worker of its own: Work %q, Worker %q", work, worker)
	}
	m.work = config.WorkOwn
	if work, worker = lines(); !strings.Contains(work, "✓ own") || !strings.Contains(worker, "unused") {
		t.Fatalf("set to own: Work %q, Worker %q", work, worker)
	}
}

// The Work row offers inline beside own and worker, and inline is saved by
// the form's real writer. The form has no Job control row: job control is
// offered whenever background workers are on.
func TestPersonaFormSavesInlineWork(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	cfg := &config.Config{BrainProvider: "ollama", VoiceWorkerProvider: "ollama", VoiceWorkerModel: "worker-model"}
	m := newPersonas(cfg)
	m.width, m.height = 160, 40
	m.beginCreate()
	m.nameInput.SetValue("Lumen")
	m.promptTA.SetValue("You are Lumen.")
	line := func(label string) string {
		t.Helper()
		for _, l := range strings.Split(stripANSI(m.View()), "\n") {
			if strings.Contains(l, label) && !strings.Contains(l, label+"er") {
				return l
			}
		}
		t.Fatalf("no %s row:\n%s", label, stripANSI(m.View()))
		return ""
	}
	if got := line("Work "); !strings.Contains(got, "inline") {
		t.Fatalf("Work row = %q", got)
	}
	if strings.Contains(stripANSI(m.View()), "Job control") {
		t.Fatalf("the form still shows a Job control row:\n%s", stripANSI(m.View()))
	}

	m.setFormRow(formRowWork)
	if help := m.formRowHelp(); !strings.Contains(help, "inline: does the work itself in the conversation; never hands work to a job") {
		t.Fatalf("Work help = %q", help)
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyLeft})
	if got := line("Work "); !strings.Contains(got, "✓ inline") {
		t.Fatalf("Work row after ← = %q", got)
	}
	if got := line("Worker "); !strings.Contains(got, "unused: it works in the conversation") {
		t.Fatalf("Worker row for inline = %q", got)
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if m.formMode != "" {
		t.Fatalf("create failed: %s", m.message)
	}
	p, err := persona.Load("lumen")
	if err != nil {
		t.Fatal(err)
	}
	if p.Brain.Work != config.WorkInline || p.Brain.JobControl != nil {
		t.Fatalf("created brain = %+v", p.Brain)
	}
}

// Edit saves Work in the stack's one write: a failed save leaves the profile
// as it was on disk, and the next save writes it, keeping a retired
// job_control value as written.
func TestPersonaFormEditSavesWorkInOneWrite(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	if err := persona.Write(&persona.Profile{Schema: persona.Schema, ID: "lumen", DisplayName: "Lumen",
		Brain: persona.Brain{Provider: "ollama", Work: config.WorkOwn, JobControl: new(true)},
		TTS:   persona.TTS{Provider: "kokoro", Voice: "af_heart"}, Prompts: persona.PromptRefs{Persona: "lumen"}}, false); err != nil {
		t.Fatal(err)
	}
	m := newPersonas(&config.Config{BrainProvider: "ollama", VoiceWorkerProvider: "ollama", VoiceWorkerModel: "worker-model"})
	m.width, m.height = 160, 40
	m.reload()
	for i, item := range m.items {
		if item != nil && item.ID == "lumen" {
			m.cursor = i
		}
	}
	m.beginEditAt(formRowWork)
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyRight})
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyRight})
	if m.work != config.WorkInline {
		t.Fatalf("form: work %q", m.work)
	}
	saved := func() persona.Brain {
		t.Helper()
		p, err := persona.Load("lumen")
		if err != nil {
			t.Fatal(err)
		}
		return p.Brain
	}

	m.saveStack = func(string, persona.Brain, persona.TTS) (*persona.Profile, error) {
		return nil, errors.New("disk full")
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if m.formMode != "edit" || !strings.Contains(m.message, "Failed to save model/voice: disk full") {
		t.Fatalf("failed save: mode %q, message %q", m.formMode, m.message)
	}
	if b := saved(); b.Work != config.WorkOwn || b.JobControl == nil || !*b.JobControl {
		t.Fatalf("a failed save changed the profile: %+v", b)
	}

	m.saveStack = persona.UpdateStack
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if m.formMode != "" {
		t.Fatalf("save failed: %s", m.message)
	}
	if b := saved(); b.Work != config.WorkInline || b.JobControl == nil || !*b.JobControl {
		t.Fatalf("saved brain = %+v, want inline with job control kept", b)
	}
}

// The Memory and Compaction rows open on the persona's saved values, cycle
// through Settings' default, the model's maximum and each size, and save
// what they show.
func TestPersonaFormMemoryRowsRoundTrip(t *testing.T) {
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama", OllamaNumCtx: 131072, CompactModel: "small:1b"}, nil)
	m.formMode = "edit"
	window := 65536
	m.prefillStack(&persona.Profile{Brain: persona.Brain{ContextWindow: &window, CompactModel: "tiny:1b"}})
	if got := m.contextWindowLabel(); got != "64k" {
		t.Fatalf("Memory opened on %q", got)
	}
	if got := m.compactModelLabel(); got != "tiny:1b" {
		t.Fatalf("Compaction opened on %q", got)
	}
	m.setFormRow(formRowContextWindow)
	for m.contextWindow != nil {
		m.cycleStackRow(1)
	}
	if got := m.contextWindowLabel(); got != stackDefaultLabel+" 128k" {
		t.Fatalf("inherited Memory = %q", got)
	}
	m.cycleStackRow(1)
	if m.contextWindow == nil || *m.contextWindow != config.ConversationMemoryModelMax || m.contextWindowLabel() != "Model maximum" {
		t.Fatalf("after (default) Memory = %v %q", m.contextWindow, m.contextWindowLabel())
	}
	m.setFormRow(formRowCompactModel)
	for m.compactModel != "" {
		m.cycleStackRow(1)
	}
	if got := m.compactModelLabel(); got != stackDefaultLabel+" small:1b" {
		t.Fatalf("inherited Compaction = %q", got)
	}
	b := m.formBrain()
	if b.ContextWindow == nil || *b.ContextWindow != 0 || b.CompactModel != "" {
		t.Fatalf("saved brain = %+v", b)
	}
}

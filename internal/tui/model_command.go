package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// brainModelField is where the current provider's reply model is kept: the
// field in cfg and its settings key. ok is false for a provider with no model
// setting.
func brainModelField(cfg *config.Config) (field *string, key string, ok bool) {
	switch brainProviderOf(cfg) {
	case "ollama":
		return &cfg.OllamaModel, "ollama_model", true
	case "grok":
		return &cfg.GrokModel, "grok_model", true
	case "claude":
		return &cfg.ClaudeModel, "claude_model", true
	case "cursor":
		return &cfg.CursorModel, "cursor_model", true
	case "muse-spark":
		return &cfg.MuseSparkModel, "muse_spark_model", true
	case "obey":
		return &cfg.ObeyModel, "obey_model", true
	case "codex":
		return &cfg.CodexModel, "codex_model", true
	case "pi":
		return &cfg.PiModel, "pi_model", true
	}
	return nil, "", false
}

// brainProviderOf is the provider that answers; unset means Ollama.
func brainProviderOf(cfg *config.Config) string {
	if cfg == nil || strings.TrimSpace(cfg.BrainProvider) == "" {
		return "ollama"
	}
	return strings.TrimSpace(cfg.BrainProvider)
}

// saveBrainModel saves model as the current provider's reply model, in the
// settings file and in cfg, and returns the name as saved. Settings → Brain
// and /model both save through it.
func saveBrainModel(cfg *config.Config, model string) (string, error) {
	field, key, ok := brainModelField(cfg)
	if !ok {
		return model, nil
	}
	if p := brainProviderOf(cfg); model == "default" && (p == "claude" || p == "muse-spark") {
		model = ""
	}
	if err := config.SetAndSave(key, model); err != nil {
		return "", err
	}
	*field = model
	return model, nil
}

// activeBrainModel is the reply model in use: the current provider's saved
// model, or "default" when the setting is empty, meaning the provider answers
// with its own default. Settings marks the model in use the same way.
func activeBrainModel(cfg *config.Config) string {
	if cfg == nil {
		return "default"
	}
	if field, _, ok := brainModelField(cfg); ok {
		if model := strings.TrimSpace(*field); model != "" {
			return model
		}
	}
	return "default"
}

// matchModel finds name among models: the same name in any case, or the name
// with its default tag ("mimo" is "mimo:latest"). Never by prefix: "qwen3"
// must not pick "qwen3:14b".
func matchModel(models []string, name string) (string, bool) {
	for _, model := range models {
		if sameModel(model, name) {
			return model, true
		}
	}
	return "", false
}

// sameModel reports two names for one model: equal in any case, with the
// default tag optional on either.
func sameModel(a, b string) bool {
	bare := func(s string) string {
		return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ":latest")
	}
	return bare(a) != "" && bare(a) == bare(b)
}

// modelListMsg is the provider's models, read for /model. want is the name
// the person asked to switch to; empty means they asked only for the list.
type modelListMsg struct {
	info       discovery.ProviderInfo
	want       string
	owner      *conversationModelToken
	compaction bool
}

// conversationModelToken ties a model list to the conversation that asked for
// it, so a list that arrives after the conversation was rebuilt is dropped.
type conversationModelToken struct{ _ byte }

// modelCommand runs /model. The models are read off the update loop: asking
// a provider what it has can take a moment.
func (m *conversationModel) modelCommand(want string) tea.Cmd {
	want = strings.TrimSpace(want)
	if m.cfg == nil {
		m.commandError("/model: no settings loaded")
		return nil
	}
	if _, _, ok := brainModelField(m.cfg); !ok {
		m.commandError(fmt.Sprintf("/model: %s has no model to choose", brainProviderOf(m.cfg)))
		return nil
	}
	// A persona with its own model is not answering on the setting, so the
	// setting's list would describe a model that is not the one in use.
	if reason := m.personaPinsModel(); reason != "" {
		m.commandError("/model: " + reason)
		return nil
	}
	if want != "" {
		if reason := m.rebuildWouldLose(); reason != "" {
			m.commandError("/model: " + reason)
			return nil
		}
	}
	if m.modelToken == nil {
		m.modelToken = &conversationModelToken{}
	}
	// Clone the settings: discovery runs off the update loop and reads the
	// provider's model, which saveBrainModel writes on the update thread.
	cfg, provider, owner := m.cfg.Clone(), brainProviderOf(m.cfg), m.modelToken
	return func() tea.Msg {
		return modelListMsg{info: discoverProviderModels(context.Background(), cfg, provider), want: want, owner: owner}
	}
}

// personaPinsModel says why the model setting does not choose this persona's
// model, or "" when it does. A persona that names its own provider or model
// answers with that whatever the setting says.
func (m *conversationModel) personaPinsModel() string {
	id := strings.TrimSpace(m.selection.PersonaID)
	if id == "" {
		id = persona.ActiveID(m.cfg)
	}
	profile, err := (persona.Catalog{}).Load(id)
	if err != nil || profile == nil {
		return ""
	}
	if strings.TrimSpace(profile.Brain.Provider) == "" && strings.TrimSpace(profile.Brain.Model) == "" {
		return ""
	}
	name := strings.TrimSpace(profile.DisplayName)
	if name == "" {
		name = id
	}
	return fmt.Sprintf("%s names its own model in its persona; change it there", name)
}

// rebuildWouldLose says what switching now would throw away, or "" when
// nothing. The switch rebuilds the conversation: the transcript is saved and
// continued, but timers, stopwatches and background work live only in the
// running conversation.
func (m *conversationModel) rebuildWouldLose() string {
	switch running, queued := m.activeWorkerCounts(); {
	case m.reviewingRecording || m.selectionPending():
		return "finish what is in progress, then switch"
	case len(m.timerStrip.pending)+len(m.timerStrip.watches) > 0:
		return "a timer or stopwatch is running and would be lost; switch when it is done, or cancel it with /timers"
	case running+queued > 0:
		return "background work is running and would be stopped; switch when it is done"
	}
	return ""
}

// onModelList finishes /model once the provider's models are known: it shows
// them, or saves the one asked for and rebuilds the conversation on it.
func (m *conversationModel) onModelList(msg modelListMsg) tea.Cmd {
	if msg.owner != m.modelToken {
		return nil
	}
	if msg.compaction {
		m.onCompactModelList(msg)
		return nil
	}
	provider := brainProviderOf(m.cfg)
	if !msg.info.Available || len(msg.info.Models) == 0 {
		m.commandError(fmt.Sprintf("/model: %s has no models to list right now", provider))
		return nil
	}
	current := activeBrainModel(m.cfg)
	if msg.want == "" {
		m.commandNotice(modelListText(msg.info.Models, current) + "\nSwitch with /model <name>")
		return nil
	}
	model, ok := matchModel(msg.info.Models, msg.want)
	if !ok {
		m.commandError(fmt.Sprintf("/model: %s does not have %q\n%s", provider, msg.want, modelListText(msg.info.Models, current)))
		return nil
	}
	if sameModel(model, current) {
		m.commandNotice("Already using " + model)
		return nil
	}
	// Asked again: the list took a moment, and things may have started.
	if reason := m.rebuildWouldLose(); reason != "" {
		m.commandError("/model: " + reason)
		return nil
	}
	if _, err := saveBrainModel(m.cfg, model); err != nil {
		m.commandError("/model: could not save the model: " + err.Error())
		return nil
	}
	m.commandNotice("Switching to " + model + "…")
	return func() tea.Msg { return returnToMenuMsg{restart: true} }
}

// compactModelCommand runs /compact model. The choice lasts as long as this
// conversation and is not saved.
func (m *conversationModel) compactModelCommand(want string) tea.Cmd {
	var ok bool
	if m.deps.compactModel != nil {
		_, _, ok = m.deps.compactModel()
	}
	if !ok || m.cfg == nil {
		m.commandError("/compact model: this provider compacts with its own model")
		return nil
	}
	if want == "default" {
		m.deps.setCompactModel("")
		model, _, _ := m.deps.compactModel()
		m.commandNotice("Compaction model for this conversation: " + model + " (from settings)")
		return nil
	}
	if m.modelToken == nil {
		m.modelToken = &conversationModelToken{}
	}
	cfg, owner := m.cfg.Clone(), m.modelToken
	return func() tea.Msg {
		return modelListMsg{info: discoverProviderModels(context.Background(), cfg, "ollama"), want: want, owner: owner, compaction: true}
	}
}

func (m *conversationModel) onCompactModelList(msg modelListMsg) {
	if !msg.info.Available || len(msg.info.Models) == 0 {
		m.commandError("/compact model: Ollama has no models to list right now")
		return
	}
	current, chosen, _ := m.deps.compactModel()
	if msg.want == "" {
		source := "from settings"
		if chosen {
			source = "chosen for this conversation"
		}
		m.commandNotice(fmt.Sprintf("Compaction model: %s (%s)\n%s\nChange it for this conversation with /compact model <name>, or /compact model default",
			current, source, modelListText(msg.info.Models, current)))
		return
	}
	model, ok := matchModel(msg.info.Models, msg.want)
	if !ok {
		m.commandError(fmt.Sprintf("/compact model: Ollama does not have %q\n%s", msg.want, modelListText(msg.info.Models, current)))
		return
	}
	m.deps.setCompactModel(model)
	m.commandNotice("Compaction model for this conversation: " + model)
}

// modelListText is the models one to a line, the one in use marked.
func modelListText(models []string, current string) string {
	var b strings.Builder
	b.WriteString("Models:")
	for _, model := range models {
		mark := "  "
		if sameModel(model, current) {
			mark = "● "
		}
		b.WriteString("\n  " + mark + model)
	}
	return b.String()
}

package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/ollamamem"
)

const (
	ollamaDownloadPage = "https://ollama.com/download"
	ollamaModelsPage   = "https://ollama.com/search?c=tools"
)

// cantStartModel is what is shown in place of a conversation that could not
// be built: what is missing, and the ways on from there.
type cantStartModel struct {
	width, height int
	failed        *BuildError
	start         startPipelineMsg
	at            string
	note          string
	noteErr       bool
	busy          bool

	// Replaced by tests.
	saveModel func(model string) error
	useKokoro func(personaID string) error
	openPage  func(ctx context.Context, url string) error
}

type (
	// openCantStartSettingsMsg opens Settings → Brain on a fresh scan: a
	// provider installed or started since launch must be in it.
	openCantStartSettingsMsg struct{ providers []discovery.ProviderInfo }
	editStartPersonaMsg      struct{ id string }
	pageOpenedMsg            struct {
		url string
		err error
	}
)

const (
	cantStartModelRow = "model "
	cantStartKokoro   = "kokoro"
	cantStartPage     = "page"
	cantStartPersona  = "persona"
	cantStartRetry    = "retry"
	cantStartSettings = "settings"
	cantStartQuit     = "quit"
)

// showCantStart puts the failed start on screen, ready to be tried again on
// the same conversation.
func (a App) showCantStart(failed *BuildError) App {
	a.conversation.finishStartup()
	start := a.starting
	if start.sessionID == "" {
		start.sessionID = failed.SessionID
	}
	a.screen = screenCantStart
	a.cantStart = newCantStart(failed, start, a.cfg)
	a.cantStart.width, a.cantStart.height = a.width, a.height
	return a
}

func newCantStart(failed *BuildError, start startPipelineMsg, cfg *config.Config) cantStartModel {
	m := cantStartModel{
		failed: failed, start: start,
		saveModel: func(model string) error {
			if err := config.SetAndSave("ollama_model", model); err != nil {
				return err
			}
			if cfg != nil {
				cfg.OllamaModel = model
			}
			return nil
		},
		useKokoro: func(id string) error {
			_, err := persona.UseKokoroVoice(id)
			return err
		},
		openPage: openOnDesktop,
	}
	m.at = moveSetup(m.rows(), m.firstChoice(), 0)
	return m
}

func (m cantStartModel) problem() *brain.NotReadyError {
	if m.failed == nil {
		return nil
	}
	problem, _ := errors.AsType[*brain.NotReadyError](m.failed.Err)
	return problem
}

func (m cantStartModel) speechFailed() bool {
	if m.failed == nil {
		return false
	}
	_, ok := errors.AsType[*config.SpeechNotReadyError](m.failed.Err)
	return ok
}

// personaDecides is a persona whose own provider or model is the one at
// fault, which no setting changes.
func (m cantStartModel) personaDecides() bool {
	return m.failed.PinsBrain && m.failed.PersonaID != ""
}

// firstChoice is the largest model that fits, or the smallest there is when
// none does. The models come largest first, hosted ones last.
func (m cantStartModel) firstChoice() string {
	smallest := ""
	for _, model := range m.models() {
		if model.Hosted {
			continue
		}
		if model.Fit != discovery.FitNo {
			return cantStartModelRow + model.Name
		}
		smallest = cantStartModelRow + model.Name
	}
	if smallest != "" {
		return smallest
	}
	if m.speechFailed() {
		return cantStartKokoro
	}
	return cantStartRetry
}

// models are the ones to offer: none where the persona names its own, because
// choosing here changes the setting.
func (m cantStartModel) models() []discovery.ChatModel {
	if m.failed == nil || m.personaDecides() {
		return nil
	}
	return m.failed.Models
}

func (m cantStartModel) says() []string {
	switch problem := m.problem(); {
	case problem != nil && problem.Reason == brain.NoModel && len(m.failed.Models) > 0:
		return []string{"Choose the model that answers you. You can change it later in Settings → Brain."}
	case problem != nil && problem.Reason == brain.NoModel:
		return []string{
			"Ollama is running, but none of its models can hold a conversation.",
			"Find one marked \"tools\" on Ollama's site and download it with: ollama pull <model>",
		}
	case problem != nil && problem.Reason == brain.ModelMissing:
		return []string{
			fmt.Sprintf("The model %s is not in Ollama.", problem.Model),
			"Download it with: ollama pull " + problem.Model,
		}
	case problem != nil && problem.Reason == brain.Unreachable:
		if _, local := ollamamem.NormalizeHost(problem.Host); !local {
			return []string{"Ollama does not answer at " + problem.Host + ". Check that it is running there and that this computer can reach it."}
		}
		return []string{"Ollama is not running, or not installed. It runs the model that answers you, on this computer.",
			"Install or start it, then try again."}
	case problem != nil && problem.Reason == brain.ProgramMissing:
		return []string{providerTitle(problem.Provider) + " is not installed, or is not on PATH.", "Install it and try again, or choose something else to answer you."}
	case m.speechFailed():
		return []string{"This persona's voice could not be set up: " + m.failed.Error() + "."}
	}
	return []string{sentenceCase(m.failed.Error())}
}

func (m cantStartModel) rows() []setupRow {
	if m.failed == nil {
		return nil
	}
	var rows []setupRow
	for _, line := range m.says() {
		rows = append(rows, setupRow{label: line, mark: normalStyle})
	}
	rows = append(rows, setupRow{})
	for _, model := range m.models() {
		row := setupRow{key: cantStartModelRow + model.Name, label: model.Name, mark: dimStyle, hint: "Use this model, and start."}
		switch {
		case model.Hosted:
			row.value, row.mark = "runs on a service, not on this computer", warningStyle
		case model.Fit == discovery.FitNo:
			row.value, row.mark = modelSize(model.Size)+" · may be too big for the memory free now", warningStyle
		case model.Fit == discovery.FitYes:
			row.value = modelSize(model.Size) + " · fits in memory"
		default:
			row.value = modelSize(model.Size)
		}
		rows = append(rows, row)
	}
	if len(m.models()) > 0 {
		rows = append(rows, setupRow{})
	}
	if m.speechFailed() && m.failed.PersonaID != "" {
		rows = append(rows, setupRow{key: cantStartKokoro, label: "Use a Kokoro voice for this persona",
			hint: "Kokoro runs by itself on this computer. It is downloaded once, and you can change the voice in Personas."})
	}
	rows = append(rows, setupRow{key: cantStartRetry, label: "Try again"})
	if label, page := m.page(); page != "" {
		rows = append(rows, setupRow{key: cantStartPage, label: label, hint: page})
	}
	if m.personaDecides() {
		rows = append(rows, setupRow{key: cantStartPersona, label: "Edit this persona", hint: "It names its own provider or model."})
	} else {
		rows = append(rows, setupRow{key: cantStartSettings, label: "Change what answers you", hint: "Settings → Brain."})
	}
	if config.CurrentProduct().ChatOnly {
		return append(rows, setupRow{key: cantStartQuit, label: "Quit"})
	}
	return append(rows, setupRow{key: setupRowBack, label: "Back to the menu"})
}

// page is a web page that helps, and what to call it.
func (m cantStartModel) page() (label, url string) {
	problem := m.problem()
	if problem == nil || problem.Provider != "ollama" {
		return "", ""
	}
	if problem.Reason == brain.Unreachable {
		if _, local := ollamamem.NormalizeHost(problem.Host); local {
			return "Open Ollama's download page", ollamaDownloadPage
		}
		return "", ""
	}
	if len(m.models()) == 0 {
		return "Open Ollama's list of models", ollamaModelsPage
	}
	return "", ""
}

func providerTitle(name string) string {
	for _, spec := range brain.Providers() {
		if spec.Name == name {
			return spec.Description
		}
	}
	return name
}

func modelSize(bytes int64) string { return fmt.Sprintf("%.1f GB", float64(bytes)/1e9) }

func (m cantStartModel) Update(msg tea.Msg) (cantStartModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case pageOpenedMsg:
		m.note, m.noteErr = "", false
		if msg.err != nil {
			m.note, m.noteErr = "No browser opened. The page is "+msg.url, true
		}
	case tea.KeyMsg:
		if m.busy {
			return m, nil
		}
		if step := setupStep(msg, false); step != 0 {
			m.at = moveSetup(m.rows(), m.at, step)
			return m, nil
		}
		switch msg.String() {
		case "enter":
			return m.choose()
		case "r":
			return m, m.retry()
		case "esc", "q":
			return m, m.leave()
		}
	}
	return m, nil
}

func (m cantStartModel) retry() tea.Cmd {
	start := m.start
	return func() tea.Msg { return start }
}

func (m cantStartModel) leave() tea.Cmd {
	if config.CurrentProduct().ChatOnly {
		return quitCmd()
	}
	return func() tea.Msg { return switchScreenMsg(screenLauncher) }
}

func (m cantStartModel) choose() (cantStartModel, tea.Cmd) {
	switch m.at {
	case cantStartRetry:
		return m, m.retry()
	case setupRowBack, cantStartQuit:
		return m, m.leave()
	case cantStartPage:
		_, url := m.page()
		open := m.openPage
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return pageOpenedMsg{url: url, err: open(ctx, url)}
		}
	case cantStartKokoro:
		if err := m.useKokoro(m.failed.PersonaID); err != nil {
			m.note, m.noteErr = "The voice was not changed: "+err.Error(), true
			return m, nil
		}
		return m, m.retry()
	case cantStartPersona:
		id := m.failed.PersonaID
		return m, func() tea.Msg { return editStartPersonaMsg{id} }
	case cantStartSettings:
		m.busy, m.note, m.noteErr = true, "Looking for what can answer you…", false
		return m, func() tea.Msg {
			cfg, err := config.Load()
			if err != nil {
				return openCantStartSettingsMsg{}
			}
			return openCantStartSettingsMsg{providers: discoverProviders(cfg)}
		}
	}
	if model, ok := strings.CutPrefix(m.at, cantStartModelRow); ok {
		if err := m.saveModel(model); err != nil {
			m.note, m.noteErr = "The model was not saved: "+err.Error(), true
			return m, nil
		}
		return m, m.retry()
	}
	return m, nil
}

func (m cantStartModel) View() string {
	title := "Can't start the conversation yet"
	if m.start.personaName != "" {
		title = "Can't start " + m.start.personaName + " yet"
	}
	return viewSetup(title, m.rows(), m.at, m.note, m.noteErr, m.width, m.height)
}

func (a App) onOpenCantStartSettings(msg openCantStartSettingsMsg) (tea.Model, tea.Cmd) {
	a.cantStart.busy, a.cantStart.note = false, ""
	if a.screen != screenCantStart {
		return a, nil
	}
	a.cantStart.at = cantStartRetry
	if len(msg.providers) > 0 {
		a.providers = msg.providers
		a.launcher.providers = msg.providers
	}
	return a.onOpenSettingsSection(openSettingsSectionMsg{sectionBrain})
}

func (a App) onEditStartPersona(msg editStartPersonaMsg) (tea.Model, tea.Cmd) {
	a.cantStart.at = cantStartRetry
	model, cmd := a.onSwitchScreen(switchScreenMsg(screenPersonas))
	app := model.(App)
	for i, p := range app.personas.items {
		if p != nil && p.ID == msg.id {
			app.personas.cursor = i
			app.personas.ensureVisible()
			edit := app.personas.beginEditAt(formRowBrainProvider)
			return app, tea.Batch(cmd, edit)
		}
	}
	return app, cmd
}

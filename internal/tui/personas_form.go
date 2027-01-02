package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
	managedqwen "github.com/Obedience-Corp/obey-voice/pkg/voiceagent/qwen"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// Rows of the create/edit form. It is one screen, not a wizard: name, the
// model & voice rows, then the system prompt. Model & voice is what changes
// most often, so it is visible the moment the form opens rather than parked
// behind an editor step.
const (
	formRowName = iota
	formRowBrainProvider
	formRowBrainModel
	formRowContextWindow
	formRowCompactModel
	formRowWork
	formRowWorkerProvider
	formRowWorkerModel
	formRowTTSProvider
	formRowVoice
	formRowVoiceLanguage
	formRowTier
	formRowAudioMode
	formRowAudioModel
	formRowAudioEndpoint
	formRowAudioVoice
	formRowAudioControls
	formRowAudioTranscript
	formRowAudioRetain
	formRowDirectory
	formRowWorkerBoundary
	formRowPrompt
	formRowCount
)

// isStackRow reports the model & voice rows: everything between Name and the
// starting directory.
func isStackRow(row int) bool {
	return row >= formRowBrainProvider && row <= formRowTier
}

// isCycleRow reports the rows ←/→ cycles: the stack rows and the directory.
func isCycleRow(row int) bool {
	return isStackRow(row) || isDirectoryRow(row) || isAudioCycleRow(row)
}

// isDirectoryRow reports the rows of the Starting directory box.
func isDirectoryRow(row int) bool {
	return row == formRowDirectory || row == formRowWorkerBoundary
}

// stackDefaultLabel is provider index 0: inherit the app-level default.
const stackDefaultLabel = "(default)"

// stackLabelWidth is the column budget every stack row spends on its label.
// The renderer pads to it and the Model row subtracts it when sizing its chip,
// so widening a label cannot silently eat the closing chevron.
const stackLabelWidth = 12

// stackBrainProviders lists selectable brain providers for the form.
func stackBrainProviders() []string {
	out := []string{stackDefaultLabel}
	for _, spec := range brain.Providers() {
		out = append(out, spec.Name)
	}
	return out
}

// stackWorkerProviders lists the backends that can run this persona's async
// jobs. It shares the worker choices used by Settings and the desktop schema.
func stackWorkerProviders() []string {
	out := []string{stackDefaultLabel}
	out = append(out, config.WorkerProviders...)
	return out
}

// stackTTSProviders lists selectable TTS providers for the form.
func stackTTSProviders() []string {
	out := []string{stackDefaultLabel}
	for _, spec := range tts.Providers() {
		out = append(out, spec.Name)
	}
	return out
}

// providerIndex maps a stored provider name onto its list index (0 = default).
func providerIndex(list []string, name string) int {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0
	}
	for i, item := range list {
		if strings.EqualFold(item, name) {
			return i
		}
	}
	return 0
}

// providerAt returns the provider name for a list index; "" for the default.
func providerAt(list []string, idx int) string {
	if idx <= 0 || idx >= len(list) {
		return ""
	}
	return list[idx]
}

// stackVoiceCatalog returns known voice ids for a TTS provider. Empty provider
// falls through to kokoro (the product default when Settings is also unset).
//
// cfg is needed for audio8 alone, whose catalog is the packaged reference plus
// whatever is registered under that config's models_dir. It is passed in rather
// than loaded here so a form never reads a different config from the one it is
// editing against.
func stackVoiceCatalog(cfg *config.Config, provider string) []string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "qwen3-tts":
		voices := managedqwen.SelectableVoices()
		out := make([]string, 0, len(voices))
		for _, v := range voices {
			out = append(out, v.Name)
		}
		return out
	case "", "kokoro", config.Audio8ProviderName, config.Drama3ProviderName:
		// Both read the catalog StaticVoicesFor owns. For audio8 that is the
		// packaged reference plus every voice registered under models_dir, so
		// the config has to come along - a persona form that could not offer a
		// registered voice is the reason audio8 personas could not be saved.
		name := strings.ToLower(strings.TrimSpace(provider))
		if name == "" {
			name = "kokoro"
		}
		voices, err := tts.StaticVoicesFor(cfg, name, "", "")
		if err != nil {
			return nil
		}
		out := make([]string, 0, len(voices))
		for _, v := range voices {
			out = append(out, v.Name)
		}
		return out
	case config.OpenAISpeechProviderName:
		voices, err := tts.StaticVoicesFor(cfg, config.OpenAISpeechProviderName, "", "")
		if err != nil {
			return nil
		}
		out := make([]string, 0, len(voices))
		for _, v := range voices {
			out = append(out, v.Name)
		}
		return out
	default:
		return nil
	}
}

// stackVoiceList builds the selectable voice row: (default) + provider catalog,
// plus any non-catalog voice already on the persona so edit never drops it.
func (m personasModel) stackVoiceList() []string {
	provider := providerAt(stackTTSProviders(), m.ttsProviderIdx)
	if provider == "" && m.cfg != nil {
		// When TTS is "(default)", list the voices for the app Settings provider
		// so the user still has a real catalog to pick from.
		provider = strings.TrimSpace(m.cfg.TTSProvider)
	}
	_ = provider
	out := []string{stackDefaultLabel}
	for _, v := range m.filteredVoiceEntries() {
		out = append(out, v.Name)
	}
	if v := strings.TrimSpace(m.selectedVoice); v != "" {
		found := false
		for _, item := range out[1:] {
			if strings.EqualFold(item, v) {
				found = true
				break
			}
		}
		if !found {
			out = append(out, v)
		}
	}
	return out
}

// stackVoiceIndex maps selectedVoice onto stackVoiceList (0 = inherit default).
func (m personasModel) stackVoiceIndex() int {
	list := m.stackVoiceList()
	v := strings.TrimSpace(m.selectedVoice)
	if v == "" {
		return 0
	}
	for i, item := range list {
		if i == 0 {
			continue
		}
		if strings.EqualFold(item, v) {
			return i
		}
	}
	return 0
}

// cycleStackVoice moves ←/→ through the voice catalog for the current TTS provider.
func (m *personasModel) cycleStackVoice(delta int) {
	list := m.stackVoiceList()
	if len(list) == 0 {
		m.selectedVoice = ""
		return
	}
	idx := (m.stackVoiceIndex() + delta + len(list)) % len(list)
	if idx == 0 {
		m.selectedVoice = ""
		return
	}
	m.selectedVoice = list[idx]
}

// effectiveStackTTSProvider is the provider the voice/tier rows describe: the
// form selection, or the app Settings provider when the row is "(default)".
func (m personasModel) effectiveStackTTSProvider() string {
	provider := providerAt(stackTTSProviders(), m.ttsProviderIdx)
	if provider == "" && m.cfg != nil {
		provider = strings.TrimSpace(m.cfg.TTSProvider)
	}
	return provider
}

// stackTierUsable reports whether the tier row means anything: only the native
// Qwen3-TTS package is tiered.
func (m personasModel) stackTierUsable() bool {
	return strings.EqualFold(m.effectiveStackTTSProvider(), managedqwen.ProviderName)
}

// stackTierList builds the tier row: (default) + tiers present in the
// installed native package, plus any hand-edited value already on the persona
// so edit never drops it.
func (m personasModel) stackTierList() []string {
	out := []string{stackDefaultLabel}
	st := managedqwen.InspectNative(config.ModelsDirFrom(m.cfg), "")
	out = append(out, st.TiersReady...)
	if v := strings.TrimSpace(m.selectedTier); v != "" {
		found := false
		for _, item := range out[1:] {
			if strings.EqualFold(item, v) {
				found = true
				break
			}
		}
		if !found {
			out = append(out, v)
		}
	}
	return out
}

// stackTierIndex maps selectedTier onto stackTierList (0 = inherit default).
func (m personasModel) stackTierIndex() int {
	v := strings.TrimSpace(m.selectedTier)
	if v == "" {
		return 0
	}
	for i, item := range m.stackTierList() {
		if i == 0 {
			continue
		}
		if strings.EqualFold(item, v) {
			return i
		}
	}
	return 0
}

// cycleStackTier moves ←/→ through the installed tiers; no-op off qwen.
func (m *personasModel) cycleStackTier(delta int) {
	if !m.stackTierUsable() {
		return
	}
	list := m.stackTierList()
	idx := (m.stackTierIndex() + delta + len(list)) % len(list)
	if idx == 0 {
		m.selectedTier = ""
		return
	}
	m.selectedTier = list[idx]
}

// clampSelectedTier drops the tier when the provider row moves off qwen, so a
// Kokoro persona never carries a stale qwen tier.
func (m *personasModel) clampSelectedTier() {
	if strings.TrimSpace(m.selectedTier) == "" {
		return
	}
	if !m.stackTierUsable() {
		m.selectedTier = ""
	}
}

func newPersonaStackInput(placeholder string) textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = placeholder
	ti.CharLimit = 64
	ti.Width = 40
	return ti
}

func (m *personasModel) resizeForm() {
	inner := m.formBoxWidth() - 4
	m.nameInput.Width = max(inner-2, 10)
	// The editor draws a 4-column line-number gutter inside the box.
	m.promptTA.SetWidth(max(inner-5, 20))
	// The model field shares its row with the "‹ (custom) ›" chip, so it gets
	// the row minus the label and chip — otherwise typing runs under the box
	// border and the tail is truncated away.
	m.brainModelInput.Width = max(inner-24, 10)
	m.directoryInput.Width = max(inner-24, 10)
	// With the editor open the other fields are not drawn, so it gets the body
	// budget; on the form screen it is a two-line summary and only the boxes
	// around it need the room.
	h := min(max(m.height-12, 3), 24)
	if !m.promptOpen {
		h = min(max(m.height-18, 3), 12)
	}
	m.promptTA.SetHeight(h)
}

// isPersonaFormSaveKey reports keys that commit the create/edit form.
// ctrl+s alone is unreliable: many terminals still implement software flow
// control (XOFF) and swallow it before Bubble Tea sees it. Prefer ctrl+j /
// ctrl+enter / alt+s / f2 — those actually reach the program.
func isPersonaFormSaveKey(key string) bool {
	switch key {
	case "ctrl+s", "ctrl+j", "ctrl+enter", "alt+enter", "alt+s", "f2":
		return true
	default:
		return false
	}
}

func (m personasModel) updateForm(msg tea.KeyMsg) (personasModel, tea.Cmd) {
	if key := msg.String(); key == "ctrl+l" || key == "ctrl+g" {
		return m, m.startAudioSetup()
	}
	m.cancelAudioSetup()
	if m.promptOpen {
		return m.updatePromptEditor(msg)
	}
	key := msg.String()
	switch {
	case isPersonaFormSaveKey(key):
		return m.submitForm()
	case key == "a" && m.formRow == formRowVoice && m.canAddVoice():
		m.preview.cancel()
		m.message = ""
		return m, m.addVoice.open(m.cfg)
	case key == "p" && m.formRow == formRowVoice:
		if m.audioDraft.value.Mode == persona.AudioNative {
			m.message = "Native voice uses quiet setup; Standard preview is inactive"
			return m, nil
		}
		if m.preview.previewing != "" {
			m.preview.cancel()
			m.message = "Preview stopped"
			return m, nil
		}
		return m, m.startPersonaPreview()
	case key == "esc":
		// Only an untouched prompt may be abandoned by reflex; a real edit is
		// discarded explicitly, with :q inside the editor.
		if m.promptTA.Value() != m.formInitialPrompt {
			m.message = "Still editing — ctrl+j saves · open the prompt and :q to discard"
			return m, nil
		}
		m.cancelForm()
		m.message = "Edit cancelled"
		return m, nil
	case key == "up", key == "shift+tab":
		m.setFormRow((m.formRow + formRowCount - 1) % formRowCount)
		return m, nil
	case key == "down", key == "tab":
		m.setFormRow((m.formRow + 1) % formRowCount)
		return m, nil
	case key == "enter":
		if m.formRow == formRowPrompt {
			return m.openPrompt()
		}
		m.setFormRow((m.formRow + 1) % formRowCount)
		return m, nil
	case key == "left", key == "right":
		// Off the cycling rows the arrows belong to the text field under them.
		if isCycleRow(m.formRow) {
			delta := 1
			if key == "left" {
				delta = -1
			}
			m.cycleStackRow(delta)
			if m.formRow == formRowVoice || m.formRow == formRowTTSProvider || m.formRow == formRowTier {
				m.preview.cancel()
			}
			if m.formRow == formRowTTSProvider {
				// The voice catalog belongs to the provider; refetch when the
				// new one has to be asked, drop live state when it does not.
				return m, m.loadVoiceCatalog()
			}
			if m.formRow == formRowBrainProvider {
				return m, tea.Batch(m.loadObeyPairs(), m.loadMuseModels())
			}
			if m.formRow == formRowWorkerProvider {
				return m, m.loadMuseModels()
			}
			return m, nil
		}
	}

	var cmd tea.Cmd
	switch {
	case m.formRow == formRowAudioModel:
		m.audioDraft.model, cmd = m.audioDraft.model.Update(msg)
	case m.formRow == formRowAudioEndpoint:
		m.audioDraft.endpoint, cmd = m.audioDraft.endpoint.Update(msg)
	case m.formRow == formRowAudioVoice:
		m.audioDraft.voice, cmd = m.audioDraft.voice.Update(msg)
	case m.formRow == formRowName:
		m.nameInput, cmd = m.nameInput.Update(msg)
	case m.formRow == formRowBrainModel && m.brainModels.custom:
		// Typing edits the model only under "(custom)"; the listed entries are
		// select-only, like Voice and Tier.
		m.brainModelInput, cmd = m.brainModelInput.Update(msg)
	case m.formRow == formRowDirectory && m.directory.custom:
		m.directoryInput, cmd = m.directoryInput.Update(msg)
	}
	return m, cmd
}

// updatePromptEditor routes keys while the system prompt owns the screen.
func (m personasModel) updatePromptEditor(msg tea.KeyMsg) (personasModel, tea.Cmd) {
	key := msg.String()
	if isPersonaFormSaveKey(key) {
		return m.submitForm()
	}
	var cmd tea.Cmd
	var ev promptEvent
	m.promptTA, cmd, ev = m.promptTA.Update(msg)
	switch ev {
	case promptEventSave:
		// :wq, or normal-mode enter — save the whole persona.
		return m.submitForm()
	case promptEventAccept:
		// :w — keep the prompt, go back to the form.
		return m.closePrompt(promptAcceptedNote)
	case promptEventCancel:
		m.cancelForm()
		m.message = "Edit cancelled"
	case promptEventIdleEsc:
		m.message = "Still editing — :w back to the form · :wq saves · :q discards"
	}
	return m, cmd
}

const promptAcceptedNote = "Prompt accepted · ctrl+j saves the persona"

// openPrompt hands the screen to the vim editor. The prompt is the one field
// that needs a whole screen, so it is the one field that takes it.
func (m personasModel) openPrompt() (personasModel, tea.Cmd) {
	m.preview.cancel()
	m.refreshPlaceholderValues()
	m.promptOpen = true
	m.nameInput.Blur()
	m.brainModelInput.Blur()
	m.directoryInput.Blur()
	m.audioDraft.model.Blur()
	m.audioDraft.endpoint.Blur()
	m.audioDraft.voice.Blur()
	// Ensure a usable draft: an empty prompt body gets the seed identity.
	if strings.TrimSpace(m.promptTA.Value()) == "" {
		if text := m.resolveSeedPrompt(); text != "" {
			m.promptTA.SetValue(text)
		}
	}
	m.resizeForm()
	m.promptTA.StartInsert()
	m.promptTA.Focus()
	m.message = "This body is the persona identity the brain loads"
	return m, nil
}

// closePrompt returns from the editor to the form, landing on the prompt row.
func (m personasModel) closePrompt(note string) (personasModel, tea.Cmd) {
	m.promptOpen = false
	m.promptTA.Blur()
	m.resizeForm()
	m.setFormRow(formRowPrompt)
	m.message = note
	return m, nil
}

// cycleStackRow applies ←/→ to the model & voice row under the cursor.
func (m *personasModel) cycleStackRow(delta int) {
	if isAudioCycleRow(m.formRow) {
		m.cycleAudioRow(delta)
		return
	}
	switch m.formRow {
	case formRowBrainProvider:
		list := stackBrainProviders()
		m.brainProviderIdx = (m.brainProviderIdx + delta + len(list)) % len(list)
		// The model catalog is provider-specific: re-scope it and drop a
		// selection the new provider does not offer.
		m.clampSelectedModel()
	case formRowBrainModel:
		m.cycleStackModel(delta)
	case formRowContextWindow:
		m.cycleContextWindow(delta)
	case formRowCompactModel:
		m.cycleCompactModel(delta)
	case formRowWork:
		m.cycleWork(delta)
	case formRowWorkerProvider:
		list := stackWorkerProviders()
		m.workerProviderIdx = (m.workerProviderIdx + delta + len(list)) % len(list)
		m.workerOllamaHost = ""
		// The worker's model catalog is its provider's: drop a pin the new
		// backend does not offer.
		m.clampSelectedWorkerModel()
	case formRowWorkerModel:
		m.cycleStackWorkerModel(delta)
	case formRowTTSProvider:
		list := stackTTSProviders()
		m.ttsProviderIdx = (m.ttsProviderIdx + delta + len(list)) % len(list)
		// Voice catalog and tier are provider-specific: drop selections that no
		// longer apply so we don't keep a Kokoro id under Qwen.
		m.clampSelectedVoice()
		m.clampSelectedTier()
	case formRowVoice:
		m.cycleStackVoice(delta)
	case formRowVoiceLanguage:
		m.cycleVoiceLocale(delta)
	case formRowTier:
		m.cycleStackTier(delta)
	case formRowDirectory:
		m.cycleDirectory(delta)
	case formRowWorkerBoundary:
		m.cycleWorkerBoundary(delta)
	}
}

// clampSelectedVoice clears selectedVoice when it is not in the current
// provider's catalog (and is not a sticky non-catalog value we want to keep
// only when the provider still matches). After a TTS provider change, unknown
// or other-provider voices fall back to "(default)".
func (m *personasModel) clampSelectedVoice() {
	v := strings.TrimSpace(m.selectedVoice)
	if v == "" {
		return
	}
	provider := providerAt(stackTTSProviders(), m.ttsProviderIdx)
	if provider == "" && m.cfg != nil {
		provider = strings.TrimSpace(m.cfg.TTSProvider)
	}
	_ = provider
	for _, e := range m.voiceEntries() {
		if strings.EqualFold(e.Name, v) {
			// Canonicalize to the catalog spelling (e.g. Uncle_Fu vs uncle_fu).
			m.selectedVoice = e.Name
			return
		}
	}
	if live := m.effectiveStackTTSProvider(); liveVoiceCatalogProvider(live) && m.voices.provider == live && m.voices.voices != nil {
		// A live catalog is the server's word, but a server may speak a voice
		// it did not list (ptts loads any file in its folder). Keep a typed
		// voice on this provider rather than silently reverting to default.
		return
	}
	m.selectedVoice = ""
}

// setFormRow moves the screen cursor, focusing the text field that row owns.
// Everything else is cycled with ←/→, so no other row takes typing.
func (m *personasModel) setFormRow(row int) {
	m.formRow = row
	m.nameInput.Blur()
	m.brainModelInput.Blur()
	m.directoryInput.Blur()
	switch {
	case row == formRowAudioModel:
		m.audioDraft.model.Focus()
	case row == formRowAudioEndpoint:
		m.audioDraft.endpoint.Focus()
	case row == formRowAudioVoice:
		m.audioDraft.voice.Focus()
	case row == formRowName:
		m.nameInput.Focus()
	case row == formRowBrainModel && m.brainModels.custom:
		m.brainModelInput.Focus()
	case row == formRowDirectory && m.directory.custom:
		m.directoryInput.Focus()
	}
	// Row help is scoped to the active row: leaving the row that owns the
	// typing keys puts the general help back.
	m.message = m.formRowHelp()
}

// formBrain returns the stack step's brain selection ("" fields = inherit).
func (m *personasModel) formBrain() persona.Brain {
	b := persona.Brain{
		WorkerTiers:    m.workerTiers.Clone(),
		Provider:       providerAt(stackBrainProviders(), m.brainProviderIdx),
		Model:          strings.TrimSpace(m.brainModelInput.Value()),
		Work:           m.work,
		Worker:         m.formWorker(),
		WorkerBoundary: m.workerBoundary,
		ContextWindow:  cloneIntPtr(m.contextWindow),
		CompactModel:   m.compactModel,
	}
	if m.effectiveStackBrainProvider() == "obey" {
		b.ObeyProvider, b.Model = m.obeyFormModel()
	}
	return b
}

// formTTS returns the stack step's TTS selection ("" fields = inherit).
func (m *personasModel) formTTS() persona.TTS {
	return persona.TTS{
		Provider: providerAt(stackTTSProviders(), m.ttsProviderIdx),
		Voice:    strings.TrimSpace(m.selectedVoice),
		Tier:     strings.TrimSpace(m.selectedTier),
	}
}

// prefillStack seeds the stack step from a profile (nil = defaults).
func (m *personasModel) prefillStack(p *persona.Profile) {
	m.prefillAudio(p)
	// The Model row always opens on the picker; "(custom)" and anything typed
	// under it are chosen per form, never inherited from the last one.
	m.brainModels.clearCustom()
	m.prefillWorker(p)
	m.prefillDirectory(p)
	if p == nil {
		m.prefillMemory(nil, "")
	} else {
		m.prefillMemory(p.Brain.ContextWindow, p.Brain.CompactModel)
	}
	if p == nil {
		m.brainProviderIdx = 0
		m.ttsProviderIdx = 0
		m.brainModelInput.SetValue("")
		m.selectedVoice = ""
		m.selectedTier = ""
		return
	}
	m.brainProviderIdx = providerIndex(stackBrainProviders(), p.Brain.Provider)
	m.ttsProviderIdx = providerIndex(stackTTSProviders(), p.TTS.Provider)
	// A saved model the scan does not list stays selectable (stackModelList
	// appends it) rather than being dropped on open.
	model := strings.TrimSpace(p.Brain.Model)
	// An obey persona shows its daemon provider and model as one pair.
	if daemon := strings.TrimSpace(p.Brain.ObeyProvider); daemon != "" && model != "" {
		model = daemon + "/" + model
		m.brainModels.obey.providers = mergeProviders(m.brainModels.obey.providers, []string{daemon})
	}
	m.brainModelInput.SetValue(model)
	m.selectedTier = strings.TrimSpace(p.TTS.Tier)
	m.selectedVoice = strings.TrimSpace(p.TTS.Voice)
	// Canonicalize known voices to catalog spelling; keep unknown as sticky
	// options so a hand-edited yaml value is not silently wiped.
	if m.selectedVoice != "" {
		provider := providerAt(stackTTSProviders(), m.ttsProviderIdx)
		if provider == "" && m.cfg != nil {
			provider = strings.TrimSpace(m.cfg.TTSProvider)
		}
		for _, name := range stackVoiceCatalog(m.cfg, provider) {
			if strings.EqualFold(name, m.selectedVoice) {
				m.selectedVoice = name
				break
			}
		}
	}
}

func (m *personasModel) cancelForm() {
	m.cancelAudioSetup()
	m.preview.close()
	m.formMode = ""
	m.formRow = formRowName
	m.promptOpen = false
	m.editID = ""
	m.nameInput.Blur()
	m.nameInput.SetValue("")
	m.promptTA.Blur()
	m.promptTA.SetValue("")
	m.formInitialPrompt = ""
	m.prefillStack(nil)
	m.brainModelInput.Blur()
	m.directoryInput.Blur()
	// Abandon any in-flight scans with the form they were opened for.
	m.resetBrainModels()
	m.resetDirectories()
	m.resetVoiceCatalog()
}

func (m *personasModel) resolveDefaultPrompt() string {
	if m.defaultPrompt == nil {
		return ""
	}
	text, err := m.defaultPrompt()
	if err != nil {
		return ""
	}
	return text
}

// resolveSeedPrompt returns the draft for an empty prompt field: the minimal
// starter for new personas, the full built-in identity when editing (so a
// failed load never silently downgrades an existing persona to the starter).
func (m *personasModel) resolveSeedPrompt() string {
	if m.formMode == "create" && m.starterPrompt != nil {
		if text, err := m.starterPrompt(); err == nil && strings.TrimSpace(text) != "" {
			return text
		}
	}
	return m.resolveDefaultPrompt()
}

func (m *personasModel) beginCreate() tea.Cmd {
	m.formMode = "create"
	m.promptOpen = false
	m.setFormRow(formRowName)
	m.editID = ""
	m.message = "Name the agent · ↑/↓ moves · ←/→ picks model & voice · ctrl+j saves"
	m.resizeForm()
	m.nameInput.SetValue("")
	m.nameInput.Focus()
	m.promptTA.SetValue(m.resolveSeedPrompt())
	m.formInitialPrompt = m.promptTA.Value()
	m.promptTA.Blur()
	m.prefillStack(nil) // "(default)" = clone current globals at create time
	// Scan providers and camps in the background; the form is usable immediately.
	return tea.Batch(textinput.Blink, m.loadDirectories(), m.loadVoiceCatalog(), m.loadObeyPairs(), m.loadBrainModels(), m.loadMuseModels())
}

// beginEditAt opens the edit form for the persona under the cursor, landing on
// row — the list's `m` key uses it to arrive straight on Model & voice.
func (m *personasModel) beginEditAt(row int) tea.Cmd {
	if m.loadErr != "" || m.cursor < 0 || m.cursor >= len(m.items) {
		return nil
	}
	p := m.items[m.cursor]
	if p == nil {
		return nil
	}
	m.formMode = "edit"
	m.promptOpen = false
	m.editID = p.ID
	m.resizeForm()
	m.nameInput.SetValue(p.DisplayName)
	text, loadNote := m.loadEditPrompt(p)
	m.promptTA.SetValue(text)
	m.formInitialPrompt = text
	m.promptTA.Blur()
	m.prefillStack(p)
	// setFormRow last: prefillStack decides whether the model row is a text
	// field ("(custom)") or a picker, and the row owns that focus.
	m.setFormRow(row)
	if loadNote != "" {
		m.message = loadNote
	}
	return tea.Batch(textinput.Blink, m.loadDirectories(), m.loadVoiceCatalog(), m.loadObeyPairs(), m.loadBrainModels(), m.loadMuseModels())
}

// loadEditPrompt loads the system prompt body for the editor without ever
// substituting the embedded default identity for a different persona.
func (m *personasModel) loadEditPrompt(p *persona.Profile) (text, note string) {
	if p == nil {
		return "", "No persona selected"
	}
	if m.loadPromptForProfile != nil {
		got, err := m.loadPromptForProfile(p)
		if err == nil {
			return got, ""
		}
		note = fmt.Sprintf("Could not load system prompt: %v · edit and save to create prompts/persona/%s.yaml", err, p.ID)
	} else if m.loadPrompt != nil {
		name := strings.TrimSpace(p.Prompts.Persona)
		if name == "" {
			name = p.ID
		}
		if got, err := m.loadPrompt(name); err == nil {
			return got, ""
		}
		if p.ID != "" && name != p.ID {
			if got, err := m.loadPrompt(p.ID); err == nil {
				return got, ""
			}
		}
		note = fmt.Sprintf("System prompt %q not found · edit and save to create prompts/persona/%s.yaml", name, p.ID)
	}
	// Empty body — never inject the embedded default identity into another
	// persona's editor. Create form still seeds the default via beginCreate.
	return "", note
}

func (m *personasModel) refreshPlaceholderValues() {
	name := strings.TrimSpace(m.nameInput.Value())
	if name == "" && m.cfg != nil {
		name = strings.TrimSpace(m.cfg.AgentName)
	}
	user := ""
	if m.cfg != nil {
		user = m.cfg.UserDisplayName
	}
	m.promptTA.SetPlaceholderValues(prompts.PlaceholderValues(name, prompts.PlaceholderEnv{UserName: user}))
}

func (m personasModel) submitForm() (personasModel, tea.Cmd) {
	name := strings.TrimSpace(m.nameInput.Value())
	if name == "" {
		m.setFormRow(formRowName)
		m.message = "Enter a display name"
		return m, textinput.Blink
	}
	prompt := strings.TrimSpace(m.promptTA.Value())
	if prompt == "" {
		// Name-only create/edit still needs a real identity document for the brain.
		prompt = strings.TrimSpace(m.resolveSeedPrompt())
	}
	if prompt == "" {
		m.setFormRow(formRowPrompt)
		m.message = "Enter a system prompt (this is the persona identity the brain loads) · enter opens the editor"
		return m, nil
	}
	// The folder is checked before anything is written: a bad path must not
	// leave a half-saved persona behind. An unchanged value is not re-checked so
	// a persona whose folder vanished can still have its other fields edited.
	directory := m.directoryValue()
	if models, known := m.workerModelCatalog(); known && m.effectiveStackWorkerProvider() == "ollama" && m.workerModel != "" && indexOf(models, m.workerModel) < 0 {
		m.setFormRow(formRowWorkerModel)
		m.message = "Choose an Ollama worker model with verified tool support"
		return m, nil
	}
	if m.formMode == "create" || m.directoryChanged() {
		normalized, err := config.ValidateStartingDirectory(directory)
		if err != nil {
			m.setFormRow(formRowDirectory)
			m.message = fmt.Sprintf("%s: %v · ←/→ picks (default) or a camp", name, err)
			return m, nil
		}
		directory = normalized
	}

	audio := m.formAudio()
	if err := audio.Validate(); err != nil {
		m.setFormRow(formRowAudioMode)
		m.message = err.Error()
		return m, nil
	}
	switch m.formMode {
	case "create":
		create := m.createPersona
		if create == nil {
			create = persona.CreateAndUseWithOpts
		}
		if audio != nil && audio.Mode == persona.AudioNative {
			create = persona.CreateWithOpts
		}
		p, err := create(m.cfg, persona.CreateOpts{
			Audio:             audio,
			StartingDirectory: directory,
			DisplayName:       name,
			SystemPrompt:      prompt,
			Brain:             m.formBrain(),
			TTS:               m.formTTS(),
		})
		if err != nil {
			m.message = fmt.Sprintf("Failed to create: %v", err)
			return m, nil
		}
		m.cancelForm()
		m.reload()
		for i, item := range m.items {
			if item != nil && item.ID == p.ID {
				m.cursor = i
				break
			}
		}
		m.ensureVisible()
		m.message = fmt.Sprintf("Created %s (%s) · system prompt → prompts/persona/%s.yaml · restart chat to apply", p.DisplayName, p.ID, p.ID)
	case "edit":
		if m.directoryChanged() && m.saveDirectory != nil {
			if _, err := m.saveDirectory(m.editID, directory); err != nil {
				m.setFormRow(formRowDirectory)
				m.message = fmt.Sprintf("Failed to save starting directory: %v", err)
				return m, nil
			}
		}
		if m.saveName != nil {
			if _, err := m.saveName(m.editID, name); err != nil {
				m.message = fmt.Sprintf("Failed to save name: %v", err)
				return m, nil
			}
		}
		if m.savePrompt != nil {
			if _, err := m.savePrompt(m.editID, prompt); err != nil {
				m.message = fmt.Sprintf("Failed to save prompt: %v", err)
				return m, nil
			}
		}
		if m.saveStack != nil {
			if _, err := m.saveStack(m.editID, m.formBrain(), m.formTTS()); err != nil {
				m.message = fmt.Sprintf("Failed to save model/voice: %v", err)
				return m, nil
			}
		}
		if audio != nil {
			if _, err := persona.UpdateAudio(m.editID, audio); err != nil {
				m.message = "Failed to save audio: " + err.Error()
				return m, nil
			}
		}
		// If this is the active persona, refresh display name / prompt ref on cfg.
		if m.cfg != nil && persona.ActiveID(m.cfg) == m.editID {
			if m.usePersona != nil {
				_ = m.usePersona(m.cfg, m.editID)
			}
		}
		id := m.editID
		m.cancelForm()
		m.reload()
		m.message = fmt.Sprintf("Updated %s · prompts/persona/%s.yaml · start a new chat for the brain to load it", id, id)
	}
	return m, nil
}

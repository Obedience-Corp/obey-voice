package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// cancelPreview stops any in-flight voice preview. Safe to call when idle.
func (m *settingsModel) cancelPreview() {
	m.preview.cancel()
}

func (m *settingsModel) closePreview() {
	m.preview.close()
	m.sttSetup.stop()
	m.speechSetup.stop()
	m.drama3Setup.stop()
	m.decisionSetup.stop()
	if m.qwenInstallCancel != nil {
		m.qwenInstallCancel()
		m.qwenInstallCancel = nil
		m.qwenInstalling = false
		m.qwenInstallEvents = nil
	}
}

func (m *settingsModel) usePreviewPlayer() {
	if m.preview.newPreviewPlayer == nil {
		cfg := m.cfg
		m.preview.newPreviewPlayer = func() audio.Engine { return newPreviewPlayer(cfg) }
	}
}

func (m *settingsModel) startSettingsPreview(voice tts.Voice) tea.Cmd {
	if m.cfg == nil {
		return nil
	}
	m.preview.ensure = m.ensureTTSAssets
	m.preview.newTTS = m.newTTSProvider
	m.usePreviewPlayer()
	cmd := m.preview.start(*m.cfg, voice)
	m.message = m.preview.startingText()
	return cmd
}

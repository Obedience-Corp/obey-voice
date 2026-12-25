package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/talkhotkey"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func (m settingsModel) toolRows() []settingRow {
	cfg := m.cfg
	toggle := func(row int) func(*settingsModel) tea.Cmd {
		return func(m *settingsModel) tea.Cmd { return m.selectToolRow(row) }
	}
	skills := settingRow{
		key: "skills_enabled", name: "Agent Skills", kind: rowToggle,
		value: onOff(cfg.SkillsEnabled), applies: appliesNextConversation,
		help: "Let the brain load SKILL.md skills from the skills directory.",
		run:  toggle(toolRowSkills),
	}
	if !strings.EqualFold(cfg.BrainProvider, "ollama") {
		skills.disabled = true
		skills.reason = "Ollama only"
	}
	modes := talkhotkey.Modes()
	mode := string(config.TalkHotkeyModeOf(cfg))
	rows := []settingRow{
		{
			key: "voice_tools_enabled", name: "Local tools", kind: rowToggle,
			value: onOff(cfg.VoiceToolsEnabled), applies: appliesNextConversation,
			help: "Let the brain run local tools during a conversation.",
			run:  toggle(toolRowLocalTools),
		},
		skills,
		{
			key: "barge_in_enabled", name: "Voice barge-in", kind: rowToggle,
			value: onOff(cfg.BargeInEnabled), applies: appliesNextConversation,
			help: "Interrupt it by talking over it. Turn on the voice front end too, or it hears itself.",
			run:  toggle(toolRowBargeIn),
		},
		{
			key: "name_summon_enabled", name: "Name summon", kind: rowToggle,
			value: onOff(cfg.NameSummonEnabled), applies: appliesNextConversation,
			help: "Wake it by saying its name. Needs the voice front end so playback cannot summon it.",
			run:  toggle(toolRowNameSummon),
		},
		{
			key: "voice_frontend_enabled", name: "Voice front end (AEC)", kind: rowToggle,
			value: onOff(cfg.VoiceFrontendEnabled), applies: appliesNextConversation,
			help: "Echo cancellation and noise suppression on the microphone.",
			run:  toggle(toolRowVoiceFrontend),
		},
		{
			key: "tui_mouse_enabled", name: "Mouse scroll", kind: rowToggle,
			value: onOff(cfg.TUIMouseEnabled), applies: "applies when you return to chat",
			help: "The wheel scrolls the chat; hold option, fn or shift to select text.",
			run:  toggle(toolRowMouse),
		},
		{
			key: "tui_vim_enabled", name: "Vim input", kind: rowToggle,
			value: onOff(cfg.TUIVimEnabled), applies: appliesNextConversation,
			help: "Start each conversation with modal Vim editing. /vim still toggles it for one conversation.",
			run:  func(m *settingsModel) tea.Cmd { return m.toggleVimInput() },
		},
		{
			key: "talk_hotkey_enabled", name: "Talk key", kind: rowToggle,
			value: onOff(cfg.TalkHotkeyEnabled), applies: appliesNextConversation,
			help: "A system-wide key that opens the microphone.",
			run:  toggle(toolRowTalkKey),
		},
		{
			key: "talk_hotkey_mode", name: "Talk key mode", kind: rowChoice,
			value: mode, options: modes, current: indexOf(modes, mode),
			applies: appliesNextConversation,
			help:    "hold: press to talk, release to send · toggle: tap to start, tap to send · automatic: both.",
			set:     func(m *settingsModel, i int) tea.Cmd { return m.setTalkMode(modes[i]) },
		},
		{
			key: "talk_hotkey", name: "Talk key combo", kind: rowText,
			value: m.talkComboLabel(), applies: appliesNextConversation,
			help: "Type the combination — ctrl+alt+t, f13. Empty means the platform default.",
			run:  func(m *settingsModel) tea.Cmd { return m.beginTalkComboEdit() },
		},
	}
	rows = append(rows, settingRow{
		key: "voice_timers", name: "Timers and reminders", kind: rowToggle,
		value: onOff(cfg.VoiceTimers), applies: appliesNextConversation,
		help: "Let an Ollama persona set, list and cancel timers and reminders.",
		run:  func(m *settingsModel) tea.Cmd { return m.toggleTimers() },
	})
	rows = append(rows, settingRow{
		key: "voice_timer_sound", name: "Timer sound", kind: rowToggle,
		value: onOff(cfg.VoiceTimerSound), applies: appliesNextConversation,
		help: "Chime just before a due timer is said; the terminal bell where nothing is said.",
		run:  func(m *settingsModel) tea.Cmd { return m.toggleTimerSound() },
	})
	rows = append(rows, settingRow{
		key: "voice_todos", name: "Persona todo list", kind: rowToggle,
		value: onOff(cfg.VoiceTodos), applies: appliesNextConversation,
		help: "Let an Ollama persona keep a working checklist for the conversation.",
		run:  func(m *settingsModel) tea.Cmd { return m.toggleTodos() },
	})
	rows = append(rows, settingRow{
		key: "voice_meetings", name: "Record meetings when asked", kind: rowToggle,
		value: onOff(cfg.VoiceMeetings), applies: appliesNextConversation,
		help: "Say \"record this meeting\" in a conversation to start a recording. The conversation waits until you stop it.",
		run:  func(m *settingsModel) tea.Cmd { return m.toggleMeetings() },
	})
	return append(rows, m.imageRows()...)
}

func (m *settingsModel) toggleMeetings() tea.Cmd {
	value := !m.cfg.VoiceMeetings
	if err := m.save("voice_meetings", value); err != nil {
		m.message = fmt.Sprintf("Failed to save meeting recording: %v", err)
		return nil
	}
	m.cfg.VoiceMeetings = value
	m.message = fmt.Sprintf("Recording meetings when asked %s; applies to the next conversation", enabledLabel(value))
	return nil
}

func (m *settingsModel) toggleTodos() tea.Cmd {
	value := !m.cfg.VoiceTodos
	if err := m.save("voice_todos", value); err != nil {
		m.message = fmt.Sprintf("Failed to save the todo list setting: %v", err)
		return nil
	}
	m.cfg.VoiceTodos = value
	m.message = fmt.Sprintf("Persona todo list %s; applies to the next conversation", enabledLabel(value))
	return nil
}

func (m *settingsModel) toggleTimers() tea.Cmd {
	value := !m.cfg.VoiceTimers
	if err := m.save("voice_timers", value); err != nil {
		m.message = fmt.Sprintf("Failed to save timers: %v", err)
		return nil
	}
	m.cfg.VoiceTimers = value
	m.message = fmt.Sprintf("Timers and reminders %s; applies to the next conversation", enabledLabel(value))
	return nil
}

func (m *settingsModel) toggleVimInput() tea.Cmd {
	value := !m.cfg.TUIVimEnabled
	if err := m.save("tui_vim_enabled", value); err != nil {
		m.message = fmt.Sprintf("Failed to save Vim input: %v", err)
		return nil
	}
	m.cfg.TUIVimEnabled = value
	m.message = fmt.Sprintf("Vim input %s; applies to the next conversation", enabledLabel(value))
	return nil
}

func (m *settingsModel) toggleTimerSound() tea.Cmd {
	value := !m.cfg.VoiceTimerSound
	if err := m.save("voice_timer_sound", value); err != nil {
		m.message = fmt.Sprintf("Failed to save the timer sound: %v", err)
		return nil
	}
	m.cfg.VoiceTimerSound = value
	m.message = fmt.Sprintf("Timer sound %s; applies to the next conversation", enabledLabel(value))
	return nil
}

package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	ansi "github.com/charmbracelet/x/ansi"
)

// lines draws the current step in a box of the given outer width.
func (m addVoiceModel) lines(width int) []string {
	inner := width - 4
	wrap := func(style lipgloss.Style, s string) []string {
		var out []string
		for line := range strings.SplitSeq(ansi.Wordwrap(s, inner, ""), "\n") {
			out = append(out, style.Render(line))
		}
		return out
	}
	var body []string
	add := func(lines ...string) { body = append(body, lines...) }
	title := "Add a voice"
	switch m.step {
	case addVoiceSource:
		add(wrap(normalStyle, "Drama 3 can speak in a voice copied from a short recording of it.")...)
		add("", m.pick(addVoiceFromMicrophone, "Record it now")+dimStyle.Render("           read a short script aloud"),
			m.pick(addVoiceFromComputer, "Record computer sound")+dimStyle.Render("   play a recording here"),
			m.pick(addVoiceFromFile, "Use a recording")+dimStyle.Render("         choose an audio file"), "")
		add(wrap(dimStyle, "The recording stays on this computer.")...)
	case addVoiceReady:
		if m.fromComputer {
			title = "Record computer sound"
			add(wrap(normalStyle, "Play a recording of your voice, or of someone who said you may copy theirs. One person talking for 10 to 30 seconds, with no music, works best.")...)
			add("")
			add(wrap(dimStyle, "Everything this computer plays is recorded, so turn off notifications and other sound. The microphone stays off.")...)
			break
		}
		script := m.reading()
		add(m.pick(0, "Microphone  ")+normalStyle.Render("‹ "+m.microphones()[m.mic]+" ›"),
			m.pick(1, "Mood        ")+normalStyle.Render("‹ "+script.Name+" ›"), "")
		add(wrap(dimStyle, "You will read this aloud. The copy picks up your mood too, so read it the way you want the voice to sound:")...)
		add("")
		add(wrap(normalStyle, script.Text)...)
		add("")
		add(wrap(dimStyle, "Sit a hand's length from the microphone, somewhere quiet.")...)
	case addVoiceRecording:
		title = "Recording"
		if m.fromComputer {
			add(wrap(normalStyle.Bold(true), "Play the recording now.")...)
			add("", m.meter(), "")
			add(wrap(dimStyle, "Press enter when it has played. Silence before and after is cut.")...)
			break
		}
		add(wrap(normalStyle.Bold(true), m.reading().Text)...)
		add("", m.meter(), "")
		add(wrap(dimStyle, "Read at your own pace. Small stumbles are fine.")...)
	case addVoiceFile:
		m.path.Width = max(inner-4, 10)
		add(wrap(normalStyle, "Which recording? One person talking for 10 to 30 seconds, with no music, works best.")...)
		add("", m.path.View(), "")
		add(wrap(dimStyle, "A longer recording is cut to its first 20 to 30 seconds.")...)
	case addVoiceChecking:
		add(normalStyle.Render("Checking the recording and writing down the words…"))
	case addVoiceNoise:
		title = "Background noise removed"
		add(wrap(normalStyle, "There was steady noise behind the voice, and the copy would have it too. Listen to both, then choose one.")...)
		add("", m.pick(0, "Cleaned")+dimStyle.Render("    the noise turned down"),
			m.pick(1, "Original")+dimStyle.Render("   as it was recorded"))
		for _, warning := range m.sample.Warnings {
			add("")
			add(wrap(warningStyle, "! "+warning)...)
		}
	case addVoiceWords:
		title = "Check the words"
		m.words.SetWidth(inner)
		add(wrap(dimStyle, m.wordsNote)...)
		add("")
		add(strings.Split(m.words.View(), "\n")...)
		add("", statusStyle.Render(fmt.Sprintf("✓ %.0f seconds of speech", m.sample.Seconds())))
		for _, warning := range m.sample.Warnings {
			add(wrap(warningStyle, "! "+warning)...)
		}
	case addVoiceName:
		title = "Name the voice"
		m.name.Width = max(inner-14, 10)
		box := "[ ]"
		if m.consent {
			box = "[x]"
		}
		add(m.pick(0, "Name  ")+m.name.View(), "",
			m.pick(1, box+" This is my voice, or I have permission to use it"))
	case addVoiceSaved:
		title = "Saved " + m.saved
		add(normalStyle.Render("p") + dimStyle.Render("      hear it (the first time, Drama 3 takes a while to load)"))
		add(normalStyle.Render("enter")+dimStyle.Render("  use this voice"),
			normalStyle.Render("x")+dimStyle.Render("      delete it and try again"),
			normalStyle.Render("esc")+dimStyle.Render("    keep it for later"))
	}
	if m.problem != "" {
		add("")
		add(wrap(errorStyle, m.problem)...)
	}
	return append([]string{""}, formBox(headerStyle.Render(title), body, width, true)...)
}

func (m addVoiceModel) pick(row int, label string) string {
	if m.cursor == row {
		return selectedStyle.Render("▸ " + label)
	}
	return normalStyle.Render("  " + label)
}

func (m addVoiceModel) meter() string {
	const width = 24
	level := m.take.level()
	filled := int(level * width)
	style, note := statusStyle, ""
	switch {
	case level > 0.98:
		style, note = errorStyle, "  too loud"
	case level < 0.2 && time.Since(m.take.started) > 2*time.Second:
		note = "  speak up"
		if m.fromComputer {
			note = "  nothing playing"
		}
	}
	elapsed := time.Since(m.take.started).Round(time.Second)
	return errorStyle.Render("● ") + style.Render(strings.Repeat("█", filled)) + dimStyle.Render(strings.Repeat("·", width-filled)) +
		normalStyle.Render(fmt.Sprintf("  %d:%02d", int(elapsed.Minutes()), int(elapsed.Seconds())%60)) + dimStyle.Render(note)
}

// help names the keys that work on this step.
func (m addVoiceModel) help() string {
	switch m.step {
	case addVoiceSource:
		return "  ↑/↓ move • enter choose • esc cancel"
	case addVoiceReady:
		if m.fromComputer {
			return "  enter start recording • esc back"
		}
		return "  ↑/↓ move • ←/→ change • enter start recording • esc back"
	case addVoiceRecording:
		return "  enter finish • esc start over"
	case addVoiceFile:
		return "  enter check it • esc back"
	case addVoiceNoise:
		return "  ↑/↓ move • p hear it • enter use it • esc start over"
	case addVoiceWords:
		return "  type to correct • enter next • esc start over"
	case addVoiceName:
		return "  ↑/↓ move • space tick • enter save • esc back"
	case addVoiceSaved:
		return "  p hear it • enter use it • x delete • esc keep"
	}
	return "  esc cancel"
}

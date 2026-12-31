package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	ansi "github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/internal/tui/anim"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
)

func (m conversationModel) animStyles() anim.Styles {
	return voiceAnimStyles()
}

// Measure the same panel we draw: listening, speaking and reduced-motion
// meters have different heights. A fixed allowance makes the terminal scroll
// when speech starts and leaves stale rows behind when it stops.
func (m conversationModel) voicePanel() string {
	if m.voiceMode == anim.ModeIdle || m.height < 14 {
		return ""
	}
	panel := anim.Stage(m.voiceMode, m.voiceFrame, m.voiceLevel(), m.width, m.status, m.animStyles(), m.reducedMotion)
	available := m.height - conversationInputHeight - 6 - m.workStripReservedRows - m.commandPaletteRows() - m.draftMediaHeight() - 1
	if lipgloss.Height(panel) > available {
		return "" // Keep the composer and at least one transcript row visible.
	}
	return panel
}

func (m conversationModel) voicePanelHeight() int {
	if panel := m.voicePanel(); panel != "" {
		return lipgloss.Height(panel)
	}
	return 0
}

// workCue stays visible after the spoken handoff finishes. The glyph advances
// on the conversation tick even when the voice meter is idle.
func (m conversationModel) workCue() string {
	running, queued := m.activeWorkerCounts()
	if running > 0 {
		glyph := "●"
		if !m.reducedMotion {
			spin := []string{"◐", "◓", "◑", "◒"}
			glyph = spin[m.voiceFrame%len(spin)]
		}
		if running == 1 {
			return glyph + " Working"
		}
		return fmt.Sprintf("%s %d working", glyph, running)
	}
	if queued > 0 {
		return fmt.Sprintf("◌ %d queued", queued)
	}
	return ""
}

// headerRight keeps work and live voice activity visible together. The cue is
// the selectable part of the header; its key hint also works without a mouse.
func (m conversationModel) headerRight() (right string, cueWidth int) {
	cue := m.workCue()
	if warning := m.providerWarning(); warning != "" {
		return errorStyle.Render(ansi.Truncate(warning, max(20, m.width-2), "…")), 0
	}
	if m.voiceMode != anim.ModeIdle {
		if cue != "" {
			work := thinkStyle.Render(cue+" · ^W") + "  "
			right, cueWidth = work, lipgloss.Width(work)
		}
		right += anim.CompactMeter(m.voiceMode, m.voiceFrame, m.voiceLevel(), m.status, m.animStyles(), m.reducedMotion)
		return right, cueWidth
	}
	if cue != "" && !m.statusErr {
		right = thinkStyle.Render(cue + " · ^W")
		return right, lipgloss.Width(right)
	}
	if m.status != "" {
		style := statusStyle
		if m.statusErr {
			style = errorStyle
		}
		return style.Render(m.status), 0
	}
	return "", 0
}

func (m conversationModel) workCueHit(x, y int) bool {
	if y != 0 || !m.ready || m.workCue() == "" {
		return false
	}
	right, cueWidth := m.headerRight()
	start := m.width - lipgloss.Width(right) - 1
	return cueWidth > 0 && start >= 0 && x >= start && x < start+cueWidth
}

func (m conversationModel) voiceLevel() float64 {
	switch m.voiceMode {
	case anim.ModeHearing, anim.ModeListening, anim.ModeTranscribing:
		return m.inputLevel
	case anim.ModeSpeaking, anim.ModeSynthesizing:
		if m.outputLevel > 0 {
			return m.outputLevel
		}
		return 0
	default:
		return 0
	}
}

func (m conversationModel) inputBorderColor() lipgloss.Color {
	switch m.voiceMode {
	case anim.ModeHearing:
		return colorHearing
	case anim.ModeListening:
		return colorAccent
	case anim.ModeSpeaking, anim.ModeSynthesizing:
		return colorSpeak
	case anim.ModeError:
		return colorError
	case anim.ModeThinking, anim.ModeTranscribing:
		return colorStatus
	default:
		return colorAccent
	}
}

// formatTurnMetrics compacts a turn's latency milestones into one dim
// trailing line under the turn (the status bar is overwritten by the next
// listening state almost immediately, so timings live in the transcript).
func formatTurnMetrics(e events.TurnMetrics) string {
	var parts []string
	origin := "since turn start"
	model, ready, complete := e.ModelCompleteElapsed, e.FirstAudioReadyElapsed, e.PlaybackCompleteElapsed
	if e.STTFinalElapsed > 0 {
		origin = "since input"
		model = max(0, model-e.STTFinalElapsed)
		ready = max(0, ready-e.STTFinalElapsed)
	}
	if e.Timing != nil {
		origin = "since turn start"
		if e.Timing.Origin == "finalized_input" {
			origin = "since input"
		}
		duration := func(ms *float64) time.Duration {
			if ms == nil {
				return 0
			}
			return time.Duration(*ms * float64(time.Millisecond))
		}
		model = duration(e.Timing.Normalized.ModelCompleteMS)
		ready = duration(e.Timing.Normalized.FirstAudioReadyMS)
		complete = duration(e.Timing.Normalized.PlaybackCompleteMS)
	}
	if model > 0 {
		parts = append(parts, "model "+formatSeconds(model))
	}
	if ready > 0 {
		parts = append(parts, "first audio "+formatSeconds(ready))
	}
	if complete > 0 && e.AudibleSink != "none" && e.AudibleSink != "stream_client" {
		label := "playback done "
		if e.Interrupted || e.Outcome == "interrupted" || e.Outcome == "failed" || e.Outcome == "timed_out" {
			label = "playback stopped "
		}
		parts = append(parts, label+formatSeconds(complete))
	}
	if len(parts) > 0 {
		parts = append([]string{origin}, parts...)
	}
	if len(parts) > 0 || e.Interrupted {
		switch {
		case e.Interrupted || e.Outcome == "interrupted":
			parts = append(parts, interruptionLabel(e.SpeechStop))
		case e.Outcome == "failed":
			parts = append(parts, "failed")
		case e.Outcome == "timed_out":
			parts = append(parts, "timed out")
		}
	}
	if e.Degraded {
		parts = append(parts, "degraded")
	}
	return strings.Join(parts, " · ")
}

// interruptionLabel names what stopped a reply's speech. It never shows what
// was typed.
func interruptionLabel(stop *events.SpeechStop) string {
	if stop == nil {
		return "interrupted"
	}
	switch stop.Source {
	case pipeline.StopSourceKeystroke:
		return "speech stopped by typing"
	case "text_submit":
		return "interrupted by your message"
	case "talk_key":
		return "interrupted by the talk key"
	case "escape":
		return "stopped with Esc"
	case "desktop":
		return "interrupted from the desktop app"
	case "narration":
		return "speech stopped by narration controls"
	case "replay":
		return "speech stopped for a replay"
	}
	return "speech stopped"
}

func formatSeconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "s"
}

// formatActivityAt renders a session-relative timestamp for the Activity feed
// (ctrl+t). Prefer m:ss.s / h:mm:ss.s over raw "1250.5s" so long sessions stay
// scannable. Fixed-ish width keeps the stage column aligned.
func formatActivityAt(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	// Round to 0.1s so float formatting does not jitter at .999 boundaries.
	totalMs := d.Round(100 * time.Millisecond).Milliseconds()
	if totalMs < 0 {
		totalMs = 0
	}
	tenths := (totalMs / 100) % 10
	totalSec := totalMs / 1000
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d.%d", h, m, s, tenths)
	}
	return fmt.Sprintf("%2d:%02d.%d", m, s, tenths)
}

// activeBrain prefers the admitted selection over startup configuration:
// group routing and in-chat persona switches can replace the active brain.
func (m conversationModel) activeBrain() (provider, model string) {
	provider, model = strings.TrimSpace(m.selection.BrainProvider), strings.TrimSpace(m.selection.BrainModel)
	if provider == "" && m.cfg != nil {
		provider = strings.TrimSpace(m.cfg.BrainProvider)
		model = persona.ModelForProvider(m.cfg, provider)
	}
	return provider, model
}

// brainHosted reports whether the answering brain sends conversation text off
// this machine. The agent's selection decides it, since only the agent knows
// whether an Obey profile is local; without a selection, the provider does.
func (m conversationModel) brainHosted(provider string) bool {
	if strings.TrimSpace(m.selection.BrainProvider) != "" {
		return m.selection.Hosted
	}
	return brain.IsHosted(provider)
}

func (m conversationModel) brainBadgeLabel() string {
	provider, model := m.activeBrain()
	if provider == "" {
		return ""
	}
	if model == "" {
		model = "default"
	}
	label := "brain " + provider + " · " + model
	if m.brainHosted(provider) {
		label += " · hosted"
	}
	return label
}

func (m conversationModel) View() string {
	if m.startup.active {
		return m.startupView()
	}
	if !m.ready {
		return "\n  " + headerStyle.Render("Preparing conversation…") + "\n"
	}

	if m.width < 20 || m.height < 6 {
		return "Resize to 20×6 or larger"
	}
	now := m.workStripRenderAt
	if now.IsZero() {
		now = time.Now()
	}
	w := max(m.width, 1)

	// Put the active brain before speech details and navigation so it remains
	// visible when the header has to truncate on a smaller terminal.
	left := headerStyle.Render(m.agentName)
	if m.selection.AudioMode == persona.AudioNative {
		left += "  " + chipMutedStyle.Render("Native audio · experimental")
	}
	if badge := m.brainBadgeLabel(); badge != "" {
		left += "  " + chipMutedStyle.Render(badge)
	}
	if since, ok := m.voiceLoading(); ok {
		left += "  " + statusStyle.Render("loading the voice "+formatElapsed(time.Since(since))+" · it speaks when ready")
	} else if badge := ttsBadgeLabel(m.cfg); badge != "" && !m.typingOnly {
		left += "  " + chipMutedStyle.Render(badge)
	}
	left += "  " + m.renderTabs()
	if m.sessionID != "" {
		left += "  " + dimStyle.Render(shortSessionID(m.sessionID))
	}
	right, _ := m.headerRight()
	headerInner := ansi.Truncate(left, w, "…")
	if right != "" {
		rightWidth := lipgloss.Width(right)
		if rightWidth >= w {
			headerInner = ansi.Truncate(right, w, "…")
		} else {
			left = ansi.Truncate(left, max(0, w-rightWidth-2), "…")
			pad := w - lipgloss.Width(left) - rightWidth - 1
			headerInner = left + strings.Repeat(" ", pad) + right
		}
	}
	header := ansi.Truncate(headerInner, w, "…")

	rule := lipgloss.NewStyle().Foreground(m.inputBorderColor()).Render(strings.Repeat("─", w))

	voiceStrip := m.voicePanel()
	if voiceStrip != "" {
		voiceStrip += "\n"
	}

	// Capture stays armed while voice input is paused; wording must not claim
	// the OS microphone was released.
	micChip := chipMutedStyle.Render("mic off")
	if m.voiceOn() {
		micChip = chipStyle.Render("mic on")
		if m.asleep {
			// The microphone is open, and only the name is listened for.
			micChip = chipMutedStyle.Render("asleep")
		}
		if m.voiceMode == anim.ModeHearing {
			micChip = lipgloss.NewStyle().Foreground(colorBg).Background(colorHearing).Bold(true).Padding(0, 1).Render("recording")
		}
	}
	outChip := chipMutedStyle.Render("audio n/a")
	if m.outputAvailable {
		if m.outputMuted {
			outChip = chipMutedStyle.Render("audio off")
		} else if m.voiceMode == anim.ModeSpeaking {
			outChip = lipgloss.NewStyle().Foreground(colorBg).Background(colorSpeak).Bold(true).Padding(0, 1).Render("speaking")
		} else {
			outChip = lipgloss.NewStyle().Foreground(colorBg).Background(colorAgent).Bold(true).Padding(0, 1).Render("audio on")
		}
	}
	footerLeft := "  "
	if cue := m.workCue(); cue != "" {
		footerLeft += thinkStyle.Render(cue) + " "
	}
	if m.typingOnly {
		footerLeft += chipMutedStyle.Render("typing only")
	} else if m.soundAway != nil && m.soundAway() {
		footerLeft += chipMutedStyle.Render("no microphone or speaker connected")
	} else {
		footerLeft += micChip + " " + outChip
	}
	if m.journalIncomplete {
		footerLeft += " " + chipMutedStyle.Render("Diagnostic history incomplete")
	}
	if hint := m.talkHint(); hint != "" {
		footerLeft += " " + dimStyle.Render(hint)
	}
	workers := m.jobStatus
	if m.deps.workersSummary != nil {
		workers = m.deps.workersSummary()
	}
	if workers == "" {
		workers = workersCountLabel(0, 0, m.cfg == nil || !m.cfg.VoiceWorkersDisabled)
	}
	if label := workerFooterLabel(workers, max(0, w-lipgloss.Width(footerLeft)-1)); label != "" {
		footerLeft += " " + dimStyle.Render(label)
	}
	if m.showThink {
		footerLeft += " " + chipStyle.Render("think")
	}
	switch m.recordMode() {
	case "talk":
		h := m.capture.Health()
		label := "rec"
		if h.Dropped > 0 || h.Skipped > 0 || h.WriteErrors > 0 || h.Limited {
			label = fmt.Sprintf("rec ! lost:%d omitted:%d errors:%d", h.Dropped, h.Skipped, h.WriteErrors)
		}
		footerLeft += " " + chipStyle.Render(label)
	case "lab":
		footerLeft += " " + chipStyle.Render("lab")
	}
	if m.liveSpeakerStatsKnown && !m.typingOnly {
		footerLeft += " " + renderLiveSpeakerFooterNamed(m.liveSpeakerStats, m.displaySpeakerLabel(m.liveSpeakerStats.LastLabel))
	}
	activeViewport := m.activeViewport()
	if activeViewport.TotalLineCount() > activeViewport.VisibleLineCount() {
		footerLeft += " " + chipMutedStyle.Render(fmt.Sprintf("%d%%", int(activeViewport.ScrollPercent()*100)))
	}
	// Help goes after the chips so truncation drops help first.
	footerHelp, compactHelp, minimalHelp := m.footerHelpTiers()
	if m.typingOnly {
		silent := strings.NewReplacer("^L listen  ^O audio  ", "", "^L  ^O  ", "")
		footerHelp, compactHelp, minimalHelp = silent.Replace(footerHelp), silent.Replace(compactHelp), silent.Replace(minimalHelp)
	}
	footerText := footerLeft
	switch {
	case m.width >= lipgloss.Width(footerLeft)+lipgloss.Width(footerHelp)+4:
		footerText += strings.Repeat(" ", m.width-lipgloss.Width(footerLeft)-lipgloss.Width(footerHelp)) + dimStyle.Render(footerHelp)
	case m.width >= 60:
		footerText += dimStyle.Render("  " + compactHelp)
	default:
		footerText += dimStyle.Render("  " + minimalHelp)
	}
	footer := ansi.Truncate(footerText, w, "…")
	if m.pictures.open {
		return header + "\n" + rule + "\n" + voiceStrip + m.picturePanelView() + "\n" + footer
	}

	content := m.viewport.View()
	if m.activityFocused {
		content = m.activityViewport.View()
	}

	inputLabel := "Your message"
	escHint := m.escStopHint()
	switch {
	case m.voiceMode == anim.ModeHearing:
		inputLabel = hearingStyle.Render("● Hearing you — type to interrupt")
	case m.voiceMode == anim.ModeListening:
		inputLabel = headerStyle.Render("◎ Listening — type anytime")
	case m.voiceMode == anim.ModeSpeaking || m.voiceMode == anim.ModeSynthesizing:
		inputLabel = speakStyle.Render("◉ Speaking — type to barge in" + escHint)
	case m.turnState == turnVoiceListening:
		inputLabel = headerStyle.Render("🎙 Listening — type to interrupt")
	case m.turnState == turnVoiceResponding || m.turnState == turnTextRunning:
		inputLabel = thinkStyle.Render("✦ Responding — send a message to interrupt" + escHint)
	case m.turnState == turnVoiceCanceling:
		inputLabel = thinkStyle.Render("✦ Interrupting…")
	default:
		inputLabel = dimStyle.Render(inputLabel)
	}
	inputLabel = m.vimInputLabel(inputLabel)
	inputBox := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.inputBorderColor()).
		Padding(0, 1).
		Render(m.input.View())

	if media := m.draftMediaView(); media != "" {
		inputBox = media + "\n" + inputBox
	}
	palette := m.renderCommandPalette()
	if palette != "" {
		content += "\n" + palette
	}

	return header + "\n" + rule + "\n" + voiceStrip +
		content + "\n" +
		m.renderWorkStrip(now) +
		m.composerLabel(inputLabel, w) + "\n" +
		inputBox + "\n" +
		footer
}

func (m conversationModel) renderTabs() string {
	inactive := lipgloss.NewStyle().Foreground(colorDim).Padding(0, 1)
	active := lipgloss.NewStyle().Foreground(colorBg).Background(colorSelect).Bold(true).Padding(0, 1)
	chat := inactive.Render("Chat")
	activity := inactive.Render("Activity")
	if m.activityFocused {
		activity = active.Render("Activity")
	} else {
		chat = active.Render("Chat")
	}
	return chat + " " + activity
}

func shortSessionID(id string) string {
	if len(id) <= 18 {
		return id
	}
	return id[:18]
}

func truncateJobLine(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 48 {
		return s
	}
	return s[:45] + "..."
}

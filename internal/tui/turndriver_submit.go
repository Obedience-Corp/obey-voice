package tui

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/app"
	"github.com/Obedience-Corp/obey-voice/internal/tui/anim"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
)

// handleSubmit routes an Enter press by turn state: idle submits; any in-flight
// voice or text turn is canceled first so typed text can barge in repeatedly
// (not only the first voice reply).
//
// Slash commands are local (never need the brain). They run immediately in
// any turn state so a long STT cancel or in-flight response cannot freeze
// /help, /settings, or unknown-command feedback.
func (m *conversationModel) handleSubmit() tea.Cmd {
	if m.deps.runner == nil {
		return nil
	}
	if m.media.importing || m.media.validating {
		return nil
	}
	if cmd, handled := m.mediaInputCommand(); handled {
		return cmd
	}
	text := strings.TrimSpace(m.input.Value())
	if text == "" {
		if len(m.media.draft) == 0 {
			return nil
		}
		text = imageOnlyText
	}
	text = expandPaletteSelection(text, m.commandSelection)

	// Local slash commands never require canceling the voice pipeline.
	if cmd, handled := m.submitLocalSlash(text); handled {
		return cmd
	}
	if m.selectionPending() {
		m.commandError("persona selection in progress")
		return nil
	}

	if cmd, handled := m.prepareMediaSubmit(text); handled {
		return cmd
	}
	switch m.turnState {
	case turnIdle:
		previous := m.input.Value()
		m.input.Reset()
		m.editor.sync("", 0)
		m.editor.resetUndo()
		m.syncComposer(previous)
		return m.submitText(text)
	case turnVoiceListening:
		// Prefer the synchronous cancel gate over turnState: UserInput can
		// already have been emitted (brain thinking) while the bridge has
		// not yet delivered it into handleEvent. After the gate closes,
		// turnState becomes turnVoiceResponding on the next UserInput event
		// and text barge-in is handled there instead.
		if m.canCancelVoice != nil && !m.canCancelVoice.Load() {
			// Transcript already final; treat as responding barge-in if we
			// still hold a turn cancel (brain/TTS may be in flight).
			if m.turnCancel != nil {
				return m.beginTextBargeIn(text, true)
			}
			return nil
		}
		return m.beginTextBargeIn(text, false)
	case turnVoiceResponding, turnTextRunning:
		// "Speaking — type to barge in" applies to both voice and text turns:
		// the first barge-in runs as text, so the reply is turnTextRunning —
		// Enter must cancel that turn too or barge-in only works once.
		return m.beginTextBargeIn(text, true)
	default:
		// The microphone was just turned off and its turn is still ending:
		// the message runs once it has.
		if m.pendingText == "" && !m.pendingCompact && !m.pendingInputRetry && (m.talk == nil || !m.talk.pendingTurn) {
			m.parkText(text)
			return nil
		}
		// Already canceling a prior barge-in; leave the draft until drain.
		return nil
	}
}

// parkText takes a message out of the composer and shows it, to run when the
// turn in flight has ended.
func (m *conversationModel) parkText(text string) {
	m.pendingText = text
	previous := m.input.Value()
	m.input.Reset()
	m.editor.sync("", 0)
	m.editor.resetUndo()
	m.syncComposer(previous)
	// Show the bubble immediately — cancel + text dispatch can take a
	// full STT/TTS shutdown, and clearing the composer otherwise looks like
	// the message was dropped.
	if !isNonChatSubmit(text) {
		m.echoUserTurn(text)
	}
}

// beginTextBargeIn parks the draft, echoes it, and ends the in-flight voice or
// text turn. A message typed while a reply is running moves that reply to the
// background, where it keeps going; only a turn that cannot move is
// cancelled, with the reason shown. The move is asked for off the update
// loop, and moveAnsweredMsg settles it. handleVoiceTurnDone /
// handleTextTurnDone dispatch the text when the turn returns.
func (m *conversationModel) beginTextBargeIn(text string, running bool) tea.Cmd {
	chat := running && !isNonChatSubmit(text)
	var offer tea.Cmd
	var answered *moveAnsweredMsg
	if chat {
		m.typedDuringTurn = text
		offer, answered = m.offerMove(text)
	}
	m.pendingInputRetry = false
	m.parkText(text)
	m.turnState = turnVoiceCanceling
	if m.canCancelVoice != nil {
		m.canCancelVoice.Store(false)
	}
	m.pendingMoved = false
	if offer != nil {
		return offer
	}
	if answered != nil {
		return m.handleMoveAnswered(*answered)
	}
	m.stopForBargeIn()
	return nil
}

func (m *conversationModel) stopForBargeIn() {
	if m.turnCancel != nil {
		m.turnCancel()
	}
	m.stopRunnerPlayback(pipeline.StopSource{Name: "text_submit"})
}

// moveAnsweredMsg is a running turn's answer to the move offered for typed
// text: nil when it moved.
type moveAnsweredMsg struct {
	lifetime context.Context
	offer    uint64
	err      error
}

// offerMove asks the runner to move the running turn to the background for
// text. When the turn would have to answer, it is asked off the update loop
// and the returned command carries the answer; when the runner answers at
// once, the answer is returned. A runner that cannot move turns returns
// neither.
func (m *conversationModel) offerMove(text string) (tea.Cmd, *moveAnsweredMsg) {
	mover, ok := m.deps.runner.(interface{ OfferTurnMove(string) error })
	if !ok {
		return nil, nil
	}
	m.moveOffer++
	m.moveAwaiting = true
	offer, lifetime := m.moveOffer, m.deps.ctx
	if waits, ok := m.deps.runner.(interface{ MoveOfferWaits() bool }); ok && !waits.MoveOfferWaits() {
		return nil, &moveAnsweredMsg{lifetime: lifetime, offer: offer, err: mover.OfferTurnMove(text)}
	}
	return func() tea.Msg {
		return moveAnsweredMsg{lifetime: lifetime, offer: offer, err: mover.OfferTurnMove(text)}
	}, nil
}

// handleMoveAnswered settles a move offer still waiting: a moved turn keeps
// running and returns by itself; any other is stopped, with the reason shown
// when the move was refused.
func (m *conversationModel) handleMoveAnswered(msg moveAnsweredMsg) tea.Cmd {
	if msg.offer != m.moveOffer || !m.moveAwaiting || m.turnState != turnVoiceCanceling || m.pendingText == "" {
		return nil
	}
	m.moveAwaiting = false
	if msg.err == nil {
		m.pendingMoved = true
		return nil
	}
	if !errors.Is(msg.err, pipeline.ErrNoTurnToMove) {
		m.emit(events.Info{Message: "The reply was stopped: " + msg.err.Error() + "."})
	}
	m.stopForBargeIn()
	return nil
}

// cancelTurn cancels the running turn now; its done message decides what runs next.
func (m *conversationModel) cancelTurn(source pipeline.StopSource) {
	m.turnState = turnVoiceCanceling
	if m.canCancelVoice != nil {
		m.canCancelVoice.Store(false)
	}
	if m.turnCancel != nil {
		m.turnCancel()
	}
	m.stopRunnerPlayback(source)
}

// escStopsTurn leaves vim's own Esc meanings (leave INSERT, clear a pending key) first.
func (m conversationModel) escStopsTurn() bool {
	if m.turnState != turnVoiceResponding && m.turnState != turnTextRunning {
		return false
	}
	// An open command or persona list is what Esc is aimed at.
	if m.mentionsShowing() || len(matchingSlashCommands(m.input.Value())) > 0 {
		return false
	}
	return !m.vim.enabled || m.vim.mode == vimNormal && m.vim.pending.kind == vimPendingNone
}

func (m *conversationModel) stopTurnFromEsc() {
	m.cancelTurn(pipeline.StopSource{Name: "escape"})
	m.appendActivity("turn", "stopped with Esc", 0)
	m.escStatus = "Stopped with Esc"
	if m.backgroundTurn && !m.scheduledTurn {
		// The result stays pending; without the hold it would start again at once.
		m.backgroundHeld = true
		m.escStatus = "Stopped with Esc. The result waits for your next message."
	}
	m.settleEscStop()
}

// settleEscStop shows the stop and ends the thinking indicator: nothing follows
// an Esc stop to clear them, and the stopped turn's last events can undo both.
func (m *conversationModel) settleEscStop() {
	if m.escStatus == "" {
		return
	}
	m.setVoiceMode(anim.ModeIdle)
	m.setStatus(m.escStatus, false)
}

// finishEscStop runs when the stopped work has drained, on every way it can end.
func (m *conversationModel) finishEscStop() {
	m.settleEscStop()
	m.escStatus = ""
}

// stopRunnerPlayback names the caller when the runner records it. A runner
// with only StopPlayback still stops.
func (m *conversationModel) stopRunnerPlayback(source pipeline.StopSource) {
	switch runner := m.deps.runner.(type) {
	case interface{ StopPlaybackFrom(pipeline.StopSource) }:
		runner.StopPlaybackFrom(source)
	case interface{ StopPlayback() }:
		runner.StopPlayback()
	}
}

// keystrokeBargeIn asks the pipeline to silence a reply when the user types a
// printable rune while a response is in flight. The pipeline stops only speech
// in flight ("Speaking — type to barge in"); a keystroke while the persona
// works silently is ignored. Unlike the Enter path, only playback stops: the turn keeps
// streaming so the reply text still lands, and the keystroke proceeds into the
// composer as the start of the user's next message. vim-normal and vim-visual
// keys never reach here, so transcript navigation stays silent.
func (m *conversationModel) keystrokeBargeIn(msg tea.KeyMsg) {
	if msg.Type != tea.KeyRunes || msg.Alt {
		return
	}
	if m.turnState != turnVoiceResponding && m.turnState != turnTextRunning {
		return
	}
	m.stopRunnerPlayback(pipeline.StopSource{Name: pipeline.StopSourceKeystroke, KeyRunes: len(msg.Runes), KeyPaste: msg.Paste})
}

// discardDraft drops a barged-in draft that /compact beat to the cancel drain.
// The echo bubble stays as scrollback, but the pending-echo marker has to clear:
// it suppresses the next matching UserInput bubble, so leaving it set would
// swallow the user's re-send of the same text. The drop is announced because the
// draft was echoed and is never going to be answered.
func (m *conversationModel) discardDraft(text string) {
	m.restorePendingMedia()
	m.typedDuringTurn = ""
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if m.pendingUserEcho == text {
		m.pendingUserEcho = ""
	}
	m.emit(events.Info{Message: "Compacting — the message you typed was not sent. Send it again once the summary lands."})
}

// expandPaletteSelection replaces an incomplete slash prefix with the
// highlighted palette match (e.g. "/sett" → "/settings") so Enter runs the
// selected command instead of reporting "Unknown command".
func expandPaletteSelection(text string, selection int) string {
	matches := matchingSlashCommands(text)
	if len(matches) == 0 {
		return text
	}
	token := commandToken(text)
	if token == "" {
		return text
	}
	if _, exact := commandForToken(token); exact {
		return text
	}
	selected := matches[min(selection, len(matches)-1)]
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) <= 1 {
		return selected.name
	}
	return selected.name + " " + strings.Join(fields[1:], " ")
}

// submitLocalSlash handles slash-command lines without touching turn state.
// handled is true for any line that starts with "/" (including unknown names).
func (m *conversationModel) submitLocalSlash(text string) (cmd tea.Cmd, handled bool) {
	command, args, found, slash := parseSlashCommand(text)
	if !slash {
		return nil, false
	}
	previous := m.input.Value()
	m.input.Reset()
	m.editor.sync("", 0)
	m.editor.resetUndo()
	m.syncComposer(previous)

	if !found {
		token := commandToken(text)
		msg := "Unknown command " + token + ". Type /help to list commands."
		if suggestion := suggestSlashCommand(token); suggestion != "" {
			msg = "Unknown command " + token + ". Did you mean " + suggestion + "? Type /help to list commands."
		}
		m.commandError(msg)
		// Leave voice/response turns alone — do not cancel or redispatch.
		return nil, true
	}
	// A correction is the rest of the line as typed, spaces and quotes kept.
	if command.id == commandWork && len(args) >= 2 && args[0] == "tell" {
		return m.runWorkTell(args[1], slashRemainder(text, 3)), true
	}
	return m.executeSlashCommand(command, args), true
}

// isNonChatSubmit reports slash commands and built-in control phrases that
// must not leave a user bubble in the transcript.
func isNonChatSubmit(text string) bool {
	if _, _, _, slash := parseSlashCommand(text); slash {
		return true
	}
	cmd := app.NormalizeCommand(text)
	return app.IsExitCommand(cmd) || app.IsClearCommand(cmd)
}

// submitText applies the command policy to typed input — commands never reach
// the brain, matching app.Run's text loop — then dispatches a text turn.
// Slash commands are normally handled earlier by submitLocalSlash; this path
// remains for the cancel-drain pendingText route.
func (m *conversationModel) submitText(text string) tea.Cmd {
	if cmd, handled := m.submitLocalSlash(text); handled {
		// If a slash was queued behind a voice cancel, restore listening when
		// the command itself does not navigate away or redispatch.
		if cmd != nil {
			return cmd
		}
		return m.reconcileBackground()
	}

	cmd := app.NormalizeCommand(text)
	switch {
	case app.IsExitCommand(cmd):
		return m.goodbye()

	case app.IsClearCommand(cmd):
		if m.selectionPending() {
			m.commandError("persona selection in progress")
			return m.resumeListening()
		}
		if m.deps.clearHistory != nil {
			m.deps.clearHistory()
		}
		m.emit(events.ConversationCleared{})
		return m.resumeListening()

	}

	// Idle submit path: echo now. Cancel path already echoed in handleSubmit;
	// echoUserTurn is idempotent via pendingUserEcho on the later UserInput.
	if m.pendingUserEcho != text {
		m.echoUserTurn(text)
	}
	return m.dispatchTextTurn(text)
}

// goodbye is the person saying or typing that they are done. A terminal chat
// ends. An agent closes its window and goes on listening: "goodbye" must not
// leave an assistant that is there all day deaf.
func (m *conversationModel) goodbye() tea.Cmd {
	logExit("exit phrase or /quit")
	if m.staysUp {
		return tea.Batch(quitCmd(), m.resumeListening())
	}
	m.quitting = true
	return quitCmd()
}

func (m *conversationModel) handleVoiceTurnDone(msg voiceTurnDoneMsg) tea.Cmd {
	m.turnCancel = nil
	m.finishEscStop()
	m.pendingPause = false
	m.backgroundPauseGeneration++
	m.backgroundPauseAcknowledged = false
	if m.canCancelVoice != nil {
		m.canCancelVoice.Store(false)
	}
	m.keyOwnsTurn(false)
	wasCanceling := m.turnState == turnVoiceCanceling
	m.turnState = turnIdle
	// A message that moved the turn runs before captured speech, which would
	// otherwise run on the moved reply's provider and stop it.
	// A move still unanswered may have been taken; the message runs first.
	moved := m.pendingMoved || m.moveAwaiting
	m.pendingMoved, m.moveAwaiting = false, false

	if wasCanceling && m.pendingInputRetry {
		m.pendingInputRetry = false
		if m.selectionPending() {
			m.commandError("persona changed; send a new request")
			return m.resumeListening()
		}
		return m.dispatchInputRetry()
	}
	if wasCanceling {
		text := m.pendingText
		m.pendingText = ""
		talk := m.takeTalkTurn()
		if m.pendingCompact {
			if m.selectionPending() {
				m.pendingText = text
				m.talkTurnEnded()
				return m.startNextPersonaSelection()
			}
			m.pendingCompact = false
			m.discardDraft(text)
			m.talkTurnEnded()
			return m.dispatchCompact()
		}
		if text != "" {
			if m.selectionPending() {
				m.pendingText = text
				m.talkTurnEnded()
				return m.startNextPersonaSelection()
			}
			if !moved && m.voiceOn() && m.hasCapturedInput() {
				m.pendingText = text
				m.talkTurnEnded()
				return m.resumeListening()
			}
			m.talkTurnEnded()
			return m.submitText(text)
		}
		if talk {
			if m.selectionPending() {
				m.talkTurnEnded()
				return m.startNextPersonaSelection()
			}
			// The key interrupted a reply and is still held: its turn opens
			// now, and the driver keeps owning it until the release.
			m.keyOwnsTurn(true)
			return m.dispatchVoiceTurn()
		}
		m.talkTurnEnded()
		return m.resumeListening()
	}
	m.talkTurnEnded()

	if msg.err != nil {
		if strings.TrimSpace(msg.text) != "" {
			// STT captured speech successfully; response-stage errors must
			// not inherit earlier input-failure strikes.
			m.voiceFailures = 0
		}
		switch app.ClassifyVoiceTurnFailure(msg.err, m.deps.ctx.Err(), msg.text, m.voiceFailures+1) {
		case app.VoiceShutdown:
			if m.deps.ctx.Err() == nil {
				// Only the turn was cancelled. Quitting here would take the
				// background jobs with it. The pause stops a turn that keeps
				// ending from spinning.
				log.Printf("obey-voice: voice turn cancelled, listening again: %v", msg.err)
				return tea.Tick(app.RetryBackoff, func(time.Time) tea.Msg { return voiceRetryMsg{} })
			}
			m.quitting = true
			logExit("voice turn cancelled: " + msg.err.Error())
			return quitCmd()
		case app.VoiceFallback:
			m.voiceFailures = 0
			m.voiceEnabled = false
			m.emit(events.Error{Message: msg.err.Error()})
			m.emitAdmissionRetryNotice(msg.err, msg.text, msg.noticeEpoch)
			m.emit(events.Info{Message: "Voice input keeps failing — switching to text. Type /voice to switch back."})
			return m.resumeListening()
		default: // app.VoiceRetry
			if strings.TrimSpace(msg.text) == "" {
				m.voiceFailures++
			}
			m.emit(events.Error{Message: msg.err.Error()})
			m.emitAdmissionRetryNotice(msg.err, msg.text, msg.noticeEpoch)
			return tea.Tick(app.RetryBackoff, func(time.Time) tea.Msg { return voiceRetryMsg{} })
		}
	}

	m.voiceFailures = 0
	if msg.text == "" {
		return m.reconcileBackground() // silence — keep listening
	}

	// Voice commands match post-turn, identical to today: a spoken "goodbye"
	// has already received its spoken reply before the exit check runs.
	cmd := app.NormalizeCommand(msg.text)
	// Someone summoned by name says the name first: "Nora, start over".
	// Clearing only: "Nora, stop" is a request to her, not a goodbye.
	clear := cmd
	if m.nameSummon != nil {
		clear = app.NormalizeCommand(m.nameSummon.gate.Request(msg.text))
	}
	switch {
	case app.IsExitCommand(cmd):
		return m.goodbye()
	case app.IsClearCommand(clear):
		if m.selectionPending() {
			m.commandError("persona selection in progress")
			return m.resumeListening()
		}
		if m.deps.clearHistory != nil {
			m.deps.clearHistory()
		}
		m.emit(events.ConversationCleared{})
	}
	return m.reconcileBackground()
}

func (m *conversationModel) handleTextTurnDone(msg textTurnDoneMsg) tea.Cmd {
	m.turnCancel = nil
	m.backgroundTurn, m.scheduledTurn = false, false
	m.finishEscStop()
	m.keyOwnsTurn(false)
	held := m.holdRefusedDraft(msg)
	// Barge-in during a text turn (agent speaking after a prior typed message)
	// sets turnVoiceCanceling + pendingText, then cancel drains here — same
	// path as voice barge-in via handleVoiceTurnDone.
	wasCanceling := m.turnState == turnVoiceCanceling
	pending := m.pendingText
	m.pendingText = ""
	m.turnState = turnIdle
	// A move still unanswered may have been taken; the message runs first.
	moved := m.pendingMoved || m.moveAwaiting
	m.pendingMoved, m.moveAwaiting = false, false

	if wasCanceling && m.pendingInputRetry {
		m.pendingInputRetry = false
		if m.selectionPending() {
			m.commandError("persona changed; send a new request")
			return m.resumeListening()
		}
		return m.dispatchInputRetry()
	}
	if wasCanceling {
		talk := m.takeTalkTurn()
		if m.pendingCompact {
			if m.selectionPending() {
				m.pendingText = pending
				m.talkTurnEnded()
				return m.startNextPersonaSelection()
			}
			m.pendingCompact = false
			m.discardDraft(pending)
			m.talkTurnEnded()
			return m.dispatchCompact()
		}
		if pending != "" {
			if m.selectionPending() {
				m.pendingText = pending
				m.talkTurnEnded()
				return m.startNextPersonaSelection()
			}
			if !moved && m.voiceOn() && m.hasCapturedInput() {
				m.pendingText = pending
				m.talkTurnEnded()
				return m.resumeListening()
			}
			m.talkTurnEnded()
			return m.submitText(pending)
		}
		if talk {
			if m.selectionPending() {
				m.talkTurnEnded()
				return m.startNextPersonaSelection()
			}
			m.keyOwnsTurn(true)
			return m.dispatchVoiceTurn()
		}
		m.talkTurnEnded()
		return m.reconcileBackground()
	}
	m.talkTurnEnded()

	if msg.err != nil && !errors.Is(msg.err, context.Canceled) && !held {
		m.emit(events.Error{Message: msg.err.Error()})
		m.emitAdmissionRetryNotice(msg.err, msg.input, msg.noticeEpoch)
	}
	return m.reconcileBackground()
}

// requestCompact runs /compact when the pipeline is free, or cancels a
// cancelable in-flight voice turn and queues the compact for when the cancel
// drains. Compaction rebuilds the provider's context, so it never runs
// mid-turn; while a reply is in flight the user is asked to retry.
func (m *conversationModel) requestCompact() tea.Cmd {
	if m.selectionPending() {
		m.commandError("persona selection in progress")
		return nil
	}
	if m.deps.compact == nil {
		m.commandError("/compact is unavailable")
		return m.resumeListening()
	}
	switch m.turnState {
	case turnIdle:
		return m.dispatchCompact()
	case turnVoiceListening:
		if m.canCancelVoice != nil && m.canCancelVoice.Load() {
			m.pendingCompact = true
			m.turnState = turnVoiceCanceling
			m.canCancelVoice.Store(false)
			if m.turnCancel != nil {
				m.turnCancel()
			}
			return nil
		}
		m.commandError("busy — try /compact again after this turn")
		return nil
	case turnVoiceCanceling:
		m.pendingCompact = true
		return nil
	default: // turnVoiceResponding, turnTextRunning
		m.commandError("busy — try /compact again after this turn")
		return nil
	}
}

// dispatchCompact owns the pipeline for the compact operation the same way a
// text turn does, so a voice turn cannot start mid-compaction.
func (m *conversationModel) dispatchCompact() tea.Cmd {
	ctx, cancel := context.WithCancel(m.deps.ctx)
	m.turnCancel = cancel
	m.turnState = turnTextRunning
	m.setStatus("Compacting conversation", false)

	compact, wg := m.deps.compact, m.deps.wg
	return trackedCommand(m.deps.ctx, wg, func() tea.Msg {
		defer cancel()
		if ctx.Err() != nil {
			return compactDoneMsg{err: ctx.Err()}
		}
		return compactDoneMsg{err: compact(ctx)}
	})
}

func (m *conversationModel) handleCompactDone(msg compactDoneMsg) tea.Cmd {
	m.turnCancel = nil
	m.turnState = turnIdle
	m.setStatus("", false)
	m.finishEscStop()
	if msg.err != nil && !errors.Is(msg.err, context.Canceled) {
		m.emit(events.Error{Stage: "compact", Message: msg.err.Error()})
	}
	return m.resumeListening()
}

func (m *conversationModel) handleVoiceRetry() tea.Cmd {
	if m.turnState == turnIdle && m.voiceOn() {
		return m.dispatchVoiceTurn()
	}
	return nil
}

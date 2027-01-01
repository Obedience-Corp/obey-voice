package tui

import (
	"errors"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

func (a App) onKey(msg tea.KeyMsg) (App, tea.Cmd, bool) {
	if msg.String() == "ctrl+c" && a.screen == screenConversation {
		// With the picture panel open Ctrl+C closes it. Copying the last
		// reply here would replace the picture or path just copied.
		if a.conversation.pictures.open {
			return a, a.conversation.closePicturePanel(), true
		}
		// Selection in the composer still copies the draft first.
		if a.conversation.editor.selectionActive() {
			a.conversation.copySelection()
			return a, nil, true
		}
		// Idle chat (empty draft): first Ctrl+C yanks the last reply so the
		// mouse claim does not block copy; a second Ctrl+C within the
		// arming window falls through to quit (review: keep a non-slash exit).
		if a.conversation.composerIdle() &&
			(strings.TrimSpace(a.conversation.lastAssistantText) != "" ||
				strings.TrimSpace(a.conversation.streamingAgent) != "") {
			armed := !a.conversation.lastIdleCopyAt.IsZero() &&
				time.Since(a.conversation.lastIdleCopyAt) <= idleCopyQuitWindow
			if !armed {
				a.conversation.copyLastAssistant(true)
				return a, nil, true
			}
			// Second press within the window: continue to quit path below.
		}
	}
	// Meeting owns Ctrl+C as "stop recording" (returns to launcher).
	// Results and the route picker own it too: quitting the app from
	// those screens silently discarded the planned route (WI-162bbb).
	//
	// Not while the recorder is still being built: there is nothing to
	// stop, and the waiting screen tells the user ctrl+c quits — which it
	// must, or the only key it offers them does nothing.
	meetingOwnsCancel := (a.screen == screenMeeting && !a.meeting.startup.active) ||
		a.screen == screenMeetingSetup || a.screen == screenMeetingResults ||
		a.screen == screenMeetingRoute
	if msg.String() == "ctrl+c" && meetingOwnsCancel {
		return a, nil, false // fall through to screen Update
	}
	if msg.String() == "ctrl+c" && a.inMeeting.active {
		next, cmd := a.abandonMeeting()
		return next, cmd, true
	}
	if msg.String() == "ctrl+c" {
		logExit("ctrl+c")
		next, cmd := a.onLeave()
		return next.(App), cmd, true
	}
	return a, nil, false
}

func (a App) onWindowSize(msg tea.WindowSizeMsg) (App, tea.Cmd) {
	a.width, a.height = msg.Width, msg.Height
	// Keep every screen's geometry current so switching into Sessions /
	// Settings / etc. does not render with height=0 (which capped the
	// sessions list at 3 rows).
	a.launcher, _ = a.launcher.Update(msg)
	a.settings, _ = a.settings.Update(msg)
	a.sessions, _ = a.sessions.Update(msg)
	a.meetingSetup, _ = a.meetingSetup.Update(msg)
	a.pickBook, _ = a.pickBook.Update(msg)
	a.library, _ = a.library.Update(msg)
	a.remote, _ = a.remote.Update(msg)
	if a.screen != screenHost {
		a.host, _ = a.host.Update(msg)
	}
	a.connect, _ = a.connect.Update(msg)
	a.personas, _ = a.personas.Update(msg)
	a.cantStart, _ = a.cantStart.Update(msg)
	// The active screen gets the resize from delegate. A second update here
	// would record the new size and drop its picture sync. So with the host's.
	if a.screen != screenWorkers {
		a.workers, _ = a.workers.Update(msg)
	}
	var cmd tea.Cmd
	if a.screen != screenConversation {
		a.conversation, cmd = a.conversation.Update(msg)
	}
	// Meeting is updated via the fall-through delegate (typed tea.Model).
	return a, cmd
}

// Leaving the Workers screen stops its refresh, so its pictures are freed
// here on every path out.
func (a App) onSwitchScreen(msg switchScreenMsg) (tea.Model, tea.Cmd) {
	var release tea.Cmd
	if a.screen == screenWorkers && screen(msg) != screenWorkers {
		release = a.workers.releaseGraphics()
	}
	if a.screen == screenHost && screen(msg) != screenHost {
		release = a.host.releaseGraphics()
	}
	model, cmd := a.switchScreen(msg)
	return model, tea.Batch(release, cmd)
}

func (a App) switchScreen(msg switchScreenMsg) (tea.Model, tea.Cmd) {
	target := screen(msg)
	if target == screenSettings && a.conversation.selectionPending() && (a.screen == screenConversation || a.screen == screenPersonas) {
		a.conversation.setStatus("Persona selection in progress", true)
		return a, nil
	}
	if a.screen == screenPickBook && target != screenPickBook {
		a.pickBook.cancelResolve()
	}
	if a.screen == screenLibrary && target != screenLibrary {
		a.library.cancelPrepare()
	}
	var pauseVoice tea.Cmd
	if target == screenWorkers && a.screen != screenWorkers {
		a.workersResumeVoice = a.screen == screenConversation && a.conversation.voiceEnabled
		if a.workersResumeVoice {
			pauseVoice = a.conversation.setInputMuted(true)
		}
	}
	if a.screen == screenWorkers && target != screenWorkers {
		if target == screenConversation && a.workersResumeVoice {
			pauseVoice = a.conversation.setInputMuted(false)
		}
		a.workersResumeVoice = false
	}
	if target == screenPersonas && a.screen != screenPersonas {
		a.personasResumeVoice = a.screen == screenConversation && a.conversation.voiceEnabled
		if a.personasResumeVoice {
			pauseVoice = a.conversation.setInputMuted(true)
		}
	}
	if target == screenSettings {
		a.settingsReturnScreen = a.screen
		a.settingsResumeVoice = a.screen == screenConversation && a.conversation.voiceEnabled
		a.settingsVoiceState = voiceSettingsState(a.cfg)
		if a.settingsReturnScreen == screenConversation {
			pauseVoice = a.conversation.setInputMuted(true)
		}
	}
	if a.screen == screenSettings {
		a.settings.closePreview()
		a.settings.cancelObeyCatalog()
		a.settings.cancelEnroll()
		a.settings.addVoice.close()
		a.settings.voices.reset()
		if target != screenSettings {
			a.settings.storage.stop()
		}
	}
	if a.screen == screenPersonas && target != screenPersonas {
		a.personas.preview.close()
		a.personas.addVoice.close()
		a.personas.cancelAudioSetup()
		a.personas.cancelBrainModels()
		if target == screenConversation && a.personasResumeVoice {
			pauseVoice = a.conversation.setInputMuted(false)
		}
		a.personasResumeVoice = false
	}
	if a.screen == screenRemote && target != screenRemote {
		a.remote.stop()
	}
	if a.screen == screenHost {
		a.host.close()
	}
	if a.screen == screenConnect {
		a.connect.close()
	}
	var leaveMeetingErr error
	if a.screen == screenMeeting && target != screenMeeting {
		leaveMeetingErr = a.stopMeetingRuntime()
	}
	prev := a.screen
	a.screen = target
	if leaveMeetingErr != nil && target == screenLauncher {
		a.launcher = a.launcher.withBanner(leaveMeetingErr.Error(), true)
	}
	switch a.screen {
	case screenSettings:
		// Replacing the model must not orphan an in-flight preview or player.
		a.settings.closePreview()
		a.settings.cancelEnroll()
		a.settings.addVoice.close()
		freshWorkers, workerLoadErr := config.LoadWithoutHooks()
		if workerLoadErr == nil && a.cfg != nil {
			a.cfg.VoiceWorkers = freshWorkers.VoiceWorkers.Clone()
		}
		// A move outlives the screen that started it: its worker reports to
		// this state, and Move stays off until it has.
		storage := a.settings.storage
		a.settings = newSettings(a.cfg, a.providers)
		if storage != nil {
			a.settings.storage = storage
		}
		if workerLoadErr != nil {
			a.settings.message = "Could not refresh worker settings: " + workerLoadErr.Error()
		}
		if a.runtime != nil && a.runtime.Pipeline != nil && a.runtime.Pipeline.Agency != nil {
			agency := a.runtime.Pipeline.Agency
			a.settings.workerMigrationConfig = agency.WorkerMigrationConfig
		}
		// Only the App knows whether a conversation is running, so it owns
		// the choice between the live capture graph and a fresh one.
		a.settings.captureFor = a.settingsCaptureFor()
		a.settings.liveSeeder = a.settingsLiveSeeder()
		a.settings.onPlaybackVolume = a.applyPlaybackVolume
		a.settings.onWorkersEnabled = a.applyWorkersEnabled
		a.settings.modelsInUse = (a.runtime != nil && a.runtime.Pipeline != nil) || a.meetingRT != nil
		if a.runtime != nil && a.runtime.Pipeline != nil {
			a.settings.onDecisionSettings = a.runtime.Pipeline.ConfigureDecisions
			a.settings.decisionStatus = a.runtime.Pipeline.DecisionStatus
			a.settings.testDecisions = a.runtime.Pipeline.TestDecisions
		}
		// Apply stored geometry immediately — Bubble Tea only re-emits
		// WindowSize on actual resize, not on screen switches. Without
		// this, the list falls back to a default height and 80-col width
		// even in a large terminal split. Live resizes still flow through
		// WindowSizeMsg while settings is open.
		a.settings.resize(a.width, a.height)
		// Built before the return: the loaders mark a.settings as loading, and
		// that must be in the a that is returned.
		var modelsCmd tea.Cmd
		a, modelsCmd = a.loadPendingModels()
		cmds := tea.Batch(modelsCmd, a.recheckOllama(), a.settings.loadDevices(), a.settings.loadVoiceCatalog(), a.settings.loadObeyCatalogIfSelected(), pauseVoice, a.settings.pollDecisionStatus())
		return a, cmds
	case screenWorkers:
		var controller workerController
		if a.runtime != nil && a.runtime.Pipeline != nil {
			controller = a.runtime.Pipeline
		}
		if demoStoppingEnabled() {
			controller = demoStoppingWorkers()
		} else if demoSameOutputEnabled() {
			controller = demoSameOutput()
		} else if demoWorkersEnabled() || demoWorkCueEnabled() {
			controller = demoWorkers(controller)
		}
		a.workers = newWorkers(a.cfg, controller)
		a.workers.adoptGraphics(a.conversation.graphics)
		a.workers.returnScreen = prev
		a.workers.width, a.workers.height = a.width, a.height
		a.workers.refresh()
		return a, tea.Batch(a.workers.tick(), pauseVoice)
	case screenSessions:
		// Apply stored geometry immediately — Bubble Tea only re-emits
		// WindowSize on actual resize, not on screen switches.
		a.sessions = a.sessions.enter(a.width, a.height)
		// Read here, not at startup: Settings can rename either one.
		a.sessions.agentName, a.sessions.userName = a.cfg.AgentName, a.cfg.UserDisplayName
		runCtx, wg := a.runCtx, a.wg
		a.sessions.track = func(cmd tea.Cmd) tea.Cmd { return trackedCommand(runCtx, wg, cmd) }
	case screenMeetingSetup:
		a.meetingSetup = newMeetingSetup(a.cfg)
		a.meetingSetup.width, a.meetingSetup.height = a.width, a.height
	case screenAudiobook:
		// Preserve form state when returning from the library picker.
		if prev != screenPickBook {
			a.audiobook = newAudiobook(a.cfg)
		}
	case screenPickBook:
		a.pickBook = newPickBook(a.cfg)
		a.pickBook.width, a.pickBook.height = a.width, a.height
		return a, a.pickBook.runBrowse()
	case screenLibrary:
		a.library = newLibrary(a.cfg)
		a.library.width, a.library.height = a.width, a.height
		return a, a.library.InitCmd()
	case screenHost:
		a.host = newHostScreen(a.runCtx, a.devices.Host)
		a.host.clipboard = a.clipboard
		a.host.adoptGraphics(a.conversation.graphics)
		a.host.width, a.host.height = a.width, a.height
		if prev == screenRemote {
			a.host.at = hostRowPhone
		}
		return a, a.host.next()
	case screenConnect:
		a.connect = newConnectScreen(a.runCtx, a.devices.Computers, a.cfg, config.SetAndSave)
		a.connect, _ = a.connect.Update(tea.WindowSizeMsg{Width: a.width, Height: a.height})
		return a, tea.Batch(a.connect.list(0), a.connect.nextNearby())
	case screenRemote:
		a.remote = newRemote(a.runCtx, nil)
		a.remote.clipboard = a.clipboard
		a.remote.width, a.remote.height = a.width, a.height
		if prev == screenHost {
			a.remote.back = prev
		}
		return a, a.remote.start()
	case screenPersonas:
		// Entering the screen replaces the model wholesale, so hand the
		// outgoing one's in-flight model scan its cancel instead of
		// dropping the func on the floor.
		a.personas.preview.close()
		a.personas.addVoice.close()
		a.personas.cancelAudioSetup()
		a.personas.cancelBrainModels()
		a.personas.cancelVoiceCatalog()
		a.personas = newPersonas(a.cfg)
		a.personas.returnScreen = prev
		if prev == screenConversation && a.runtime != nil {
			if snapshot := a.runtime.SelectionSnapshot; snapshot != nil {
				a.personas.selectedPersona = func() string { return snapshot().PersonaID }
			} else {
				id := a.runtime.PersonaID
				a.personas.selectedPersona = func() string { return id }
			}
			a.personas.memberIDs, a.personas.chooseMembers = nil, nil
			if members := a.conversation.members; members != nil {
				a.personas.memberIDs, a.personas.chooseMembers = members.ids, a.conversation.chooseMembers
			}
			a.personas.requestSelection = func(id string) tea.Cmd {
				return func() tea.Msg { return personaSelectionRequestMsg{id: id} }
			}
			if a.runtime.SelectionSnapshot != nil {
				a.conversation.applySelectionSnapshot(a.runtime.SelectionSnapshot())
			}
		}
		a.personas.width, a.personas.height = a.width, a.height
		a.personas.ensureVisible()
	case screenLauncher:
		// Refresh menu hints (active persona name) after Personas/Settings.
		if prev == screenPersonas || prev == screenSettings || prev == screenCantStart {
			saved := resumableSessions(session.List())
			a.launcher = newLauncher(a.cfg, a.providers, saved)
			a.launcher.clipboard = a.clipboard
			a = a.withDevices(a.devices)
			a.launcher.width, a.launcher.height = a.width, a.height
		}
	}
	return a, pauseVoice
}

func (a App) onOpenSettingsSection(msg openSettingsSectionMsg) (tea.Model, tea.Cmd) {
	// Reuse the full settings-entry path (model rebuild, geometry, voice
	// pause), then land on the requested section.
	model, cmd := a.Update(switchScreenMsg(screenSettings))
	app := model.(App)
	// The same path a keypress takes, so Meeting's lazy destination load
	// runs when it is entered programmatically too.
	return app, tea.Batch(cmd, app.settings.gotoSection(msg.section))
}

func (a App) onBookPicked(msg bookPickedMsg) (tea.Model, tea.Cmd) {
	// Results only belong to the active picker screen. This prevents a late
	// conversion from changing the audiobook form after the user left, and
	// the request ID prevents an older result from winning after a reload.
	if a.screen != screenPickBook || msg.requestID != a.pickBook.requestID {
		return a, nil
	}
	a.pickBook.cancelResolve()
	if msg.err != nil {
		a.pickBook.errText = msg.err.Error()
		a.pickBook.message = ""
		return a, nil
	}
	a.pickBook.loadPhase = pickIdle
	a.audiobook.input = msg.path
	a.audiobook.errText = ""
	a.audiobook.message = "Filled input from Calibre library"
	a.audiobook.command = ""
	a.screen = screenAudiobook
	return a, nil
}

func (a App) onLibraryAudiobook(msg libraryAudiobookMsg) (tea.Model, tea.Cmd) {
	// Ignore stale prepare results (user left or started another book).
	if a.screen != screenLibrary || msg.requestID != a.library.requestID {
		return a, nil
	}
	a.library.cancelPrepare()
	if msg.err != nil {
		if a.library.pane == libPaneDetail {
			a.library.detailErr = msg.err.Error()
		} else {
			a.library.errText = msg.err.Error()
		}
		a.library.message = ""
		return a, nil
	}
	// Preserve a clean audiobook form, then fill the path from the library.
	a.audiobook = newAudiobook(a.cfg)
	a.audiobook.input = msg.path
	a.audiobook.errText = ""
	a.audiobook.message = "Filled input from Calibre library"
	a.audiobook.command = ""
	a.screen = screenAudiobook
	return a, nil
}

// onSessionDeleted lands wherever the user is now, so the launcher never
// keeps offering a deleted session as Continue.
func (a App) onSessionDeleted(msg sessionDeletedMsg) (tea.Model, tea.Cmd) {
	before := len(a.sessions.sessions)
	a.sessions, _ = a.sessions.Update(msg)
	if len(a.sessions.sessions) != before {
		a.launcher = a.launcher.withSessions(a.sessions.sessions)
	}
	return a, nil
}

func (a App) onReturnToMenu(msg returnToMenuMsg) (tea.Model, tea.Cmd) {
	if msg.sessions && !a.returnToMenu {
		a.sessionsAfterDrain = true
		a.leftSessionID = a.conversation.sessionID
	}
	if msg.restart && !a.returnToMenu {
		a.restartAfterDrain = true
		a.leftSessionID = a.conversation.sessionID
	}
	return a.beginMenuTransition()
}

// onLeave is the person at the screen asking to go: the end of a terminal
// app, and only the window closing for an agent that runs without one.
func (a App) onLeave() (tea.Model, tea.Cmd) {
	if a.leave != nil {
		return a, a.leave
	}
	return a.onQuit(quitMsg{})
}

// onQuit ends the app. Callers that mean the person asking to go use onLeave.
func (a App) onQuit(msg quitMsg) (tea.Model, tea.Cmd) {
	a.returnToMenu = false
	if a.screen == screenPickBook {
		a.pickBook.cancelResolve()
	}
	if a.screen == screenLibrary {
		a.library.cancelPrepare()
	}
	a.settings.closePreview()
	a.personas.preview.close()
	a.personas.cancelAudioSetup()
	a.settings.cancelEnroll()
	a.settings.addVoice.close()
	a.personas.addVoice.close()
	a.remote.stop()
	a.host.close()
	a.connect.close()
	if err := a.stopMeetingRuntime(); err != nil {
		a.fatalErr = errors.Join(a.fatalErr, err)
	}
	a.conversation.cancelSelection()
	a.conversation.stopCapture()
	a.conversation.retireAdmissionRetryNotices()
	if a.conversation.turnCancel != nil {
		a.conversation.turnCancel()
	}
	// Ask, do not wait: this is the update loop.
	a.signalTalkHotkey()
	if a.runCancel != nil {
		a.runCancel()
	}
	a.quitting = true
	return a, tea.Quit
}

func (a App) delegate(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Conversation owns background voice/text turns. Deliver their async
	// completions even when the user is on Settings (or another screen) so
	// turnState cannot wedge on turnVoiceCanceling forever after /settings.
	if a.screen != screenConversation {
		switch msg.(type) {
		// Conversation ticks belong to the conversation even while hidden.
		// Dropping one leaves voiceTicking set but no timer scheduled.
		// Meeting animation uses the separate meetingTickMsg lifecycle.
		case mediaImported, mediaLoaded, mediaPlaced, mediaTick, mediaValidated, mediaOpenError, pictureActionDone, capturePollMsg, voiceTickMsg, timerTickMsg, voiceTurnDoneMsg, textTurnDoneMsg, voiceRetryMsg, busEventMsg,
			compactDoneMsg, backgroundReadyMsg, backgroundRecoveryMsg, backgroundPauseDoneMsg:
			var convCmd tea.Cmd
			a.conversation, convCmd = a.conversation.Update(msg)
			if eventMsg, ok := msg.(busEventMsg); ok {
				if event, ok := eventMsg.event.(events.PersonaSelection); ok {
					a.syncRuntimeSelection(event)
				}
				if event, ok := eventMsg.event.(events.TimerFired); ok && a.inMeeting.active {
					a.meeting.appendSystemLine(warningStyle.Render("  ⏰ " + event.Message))
				}
			}
			// Still deliver the message to the active screen below; batch cmds.
			var cmd tea.Cmd
			switch a.screen {
			case screenLauncher:
				a.launcher, cmd = a.launcher.Update(msg)
			case screenSettings:
				a.settings, cmd = a.settings.Update(msg)
			case screenSessions:
				a.sessions, cmd = a.sessions.Update(msg)
			case screenMeetingSetup:
				a.meetingSetup, cmd = a.meetingSetup.Update(msg)
			case screenMeeting:
				var m tea.Model
				m, cmd = a.meeting.Update(msg)
				a.meeting = m.(meetingModel)
			case screenMeetingResults:
				a.meetingResults, cmd = a.meetingResults.Update(msg)
			case screenMeetingRoute:
				a.meetingRoute, cmd = a.meetingRoute.Update(msg)
			case screenAudiobook:
				a.audiobook, cmd = a.audiobook.Update(msg)
			case screenPickBook:
				a.pickBook, cmd = a.pickBook.Update(msg)
			case screenLibrary:
				a.library, cmd = a.library.Update(msg)
			case screenRemote:
				a.remote, cmd = a.remote.Update(msg)
			case screenHost:
				a.host, cmd = a.host.Update(msg)
			case screenConnect:
				a.connect, cmd = a.connect.Update(msg)
			case screenPersonas:
				a.personas, cmd = a.personas.Update(msg)
			case screenWorkers:
				a.workers, cmd = a.workers.Update(msg)
			case screenCantStart:
				a.cantStart, cmd = a.cantStart.Update(msg)
			}
			return a, tea.Batch(convCmd, cmd)
		}
	}

	// Delegate to active screen.
	var cmd tea.Cmd
	switch a.screen {
	case screenLauncher:
		a.launcher, cmd = a.launcher.Update(msg)
	case screenSettings:
		a.settings, cmd = a.settings.Update(msg)
		var modelsCmd tea.Cmd
		a, modelsCmd = a.loadPendingModels() // for a provider just picked
		cmd = tea.Batch(cmd, modelsCmd)
	case screenConversation:
		a.conversation, cmd = a.conversation.Update(msg)
		if eventMsg, ok := msg.(busEventMsg); ok {
			if event, ok := eventMsg.event.(events.PersonaSelection); ok {
				a.syncRuntimeSelection(event)
			}
		}
	case screenSessions:
		a.sessions, cmd = a.sessions.Update(msg)
	case screenMeetingSetup:
		a.meetingSetup, cmd = a.meetingSetup.Update(msg)
	case screenMeeting:
		var m tea.Model
		m, cmd = a.meeting.Update(msg)
		a.meeting = m.(meetingModel)
	case screenMeetingResults:
		a.meetingResults, cmd = a.meetingResults.Update(msg)
	case screenMeetingRoute:
		a.meetingRoute, cmd = a.meetingRoute.Update(msg)
	case screenAudiobook:
		a.audiobook, cmd = a.audiobook.Update(msg)
	case screenPickBook:
		a.pickBook, cmd = a.pickBook.Update(msg)
	case screenLibrary:
		a.library, cmd = a.library.Update(msg)
	case screenRemote:
		a.remote, cmd = a.remote.Update(msg)
	case screenHost:
		a.host, cmd = a.host.Update(msg)
	case screenConnect:
		a.connect, cmd = a.connect.Update(msg)
	case screenPersonas:
		a.personas, cmd = a.personas.Update(msg)
	case screenWorkers:
		a.workers, cmd = a.workers.Update(msg)
	case screenCantStart:
		a.cantStart, cmd = a.cantStart.Update(msg)
	}

	return a, cmd
}

package tui

import (
	"errors"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/work"
)

func (a App) onWorkerSettingsSaved(msg workerSettingsSavedMsg) (tea.Model, tea.Cmd) {
	if a.runtime != nil && a.runtime.Pipeline != nil && a.runtime.Pipeline.Agency != nil {
		if err := a.runtime.Pipeline.Agency.ApplyWorkerSettings(msg.workers); err != nil {
			a.settings.message = "Worker settings saved; runtime update failed: " + err.Error()
		}
	}
	return a, nil
}

func (a App) onSettingsDone(msg settingsDoneMsg) (tea.Model, tea.Cmd) {
	a.settings.closePreview()
	a.settings.storage.stop()
	a.settings.cancelEnroll()
	a.settings.voices.reset()
	target := a.settingsReturnScreen
	if target == screenSettings {
		target = screenLauncher
	}
	a.screen = target
	resumeVoice := target == screenConversation && a.settingsResumeVoice
	a.settingsResumeVoice = false
	// App.delegate delivers turn completions while Settings is open. Keep
	// the pending cancellation until its completion arrives; clearing it on
	// a quick return can misclassify a paused voice turn as session shutdown.
	voiceChanged := a.settingsVoiceState != voiceSettingsState(a.cfg)
	a.settingsVoiceState = ""
	if target == screenConversation && a.runtime != nil && a.runtime.Voice && a.cfg != nil && !soundElsewhere() &&
		a.cfg.InputDevice != a.runtime.InputDevice {
		a.conversation.setStatus("Switching microphone…", false)
		return a, switchMicrophone(a.runCtx, a.runtime, a.cfg.InputDevice, resumeVoice, voiceChanged)
	}
	if target == screenConversation && voiceChanged && a.runtime != nil && a.runtime.ReloadVoice != nil {
		a.conversation.setStatus("Applying voice settings…", false)
		return a, reloadVoice(a.runCtx, a.runtime.ReloadVoice, resumeVoice)
	}
	if resumeVoice {
		return a, a.conversation.setInputMuted(false)
	}
	return a, nil
}

func (a App) onMicrophoneSwitched(msg microphoneSwitchedMsg) (tea.Model, tea.Cmd) {
	if a.runtime != msg.runtime {
		return a, nil
	}
	if msg.err != nil {
		a.conversation.setStatus("Microphone change failed: "+msg.err.Error()+". Voice input remains paused.", true)
		return a, nil
	}
	a.runtime.InputDevice = msg.name
	if a.runtime.SessionCfg != nil {
		updated := *a.runtime.SessionCfg
		updated.InputDevice = msg.name
		a.runtime.SessionCfg = &updated
		a.conversation.cfg = &updated
	}
	a.conversation.inputDevice = msg.name
	a.conversation.deps.inputDevice = msg.name
	a.conversation.appendActivity("input", deviceLabel(msg.name), 0)
	if msg.reloadVoice && a.runtime.ReloadVoice != nil {
		return a, reloadVoice(a.runCtx, a.runtime.ReloadVoice, msg.resumeVoice)
	}
	a.conversation.setStatus("Microphone switched to "+deviceLabel(msg.name), false)
	if msg.resumeVoice {
		return a, a.conversation.setInputMuted(false)
	}
	return a, nil
}

func (a App) onVoiceReloaded(msg voiceReloadedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		a.conversation.setStatus("Voice settings: "+msg.err.Error(), true)
	} else {
		// ReloadVoice re-resolves the session persona binding. Prefer that
		// snapshot for the badge so a global active_persona cannot relabel
		// an in-flight uncle-fu conversation as kokoro/af_heart.
		if a.runtime != nil && a.runtime.SessionCfg != nil {
			a.conversation.cfg = a.runtime.SessionCfg
		} else {
			a.conversation.cfg = a.cfg
		}
		// Settings edits the active persona profile. When the open session
		// is a different persona, ReloadVoice intentionally keeps the
		// session voice — do not claim the conversation took Settings.
		status := "Voice settings applied"
		if a.runtime != nil && a.runtime.PersonaID != "" && a.cfg != nil &&
			a.cfg.ActivePersona != "" && a.runtime.PersonaID != a.cfg.ActivePersona {
			status = "Session voice preserved (settings apply to active persona / next sessions)"
		}
		a.conversation.setStatus(status, false)
	}
	if msg.resumeVoice {
		return a, a.conversation.setInputMuted(false)
	}
	return a, nil
}

func (a App) onStartPipeline(msg startPipelineMsg) (tea.Model, tea.Cmd) {
	if a.settings.storage.moving() {
		a.launcher = a.launcher.withBanner(modelsMoveBusy, true)
		return a, nil
	}
	a.settings.closePreview()
	a.settings.cancelEnroll()
	if a.builder == nil {
		// No runtime wiring (tests): nothing to build.
		return a, nil
	}
	a.screen = screenConversation
	a.starting, a.startingSessionID = msg, msg.sessionID
	// The build takes seconds to minutes; the screen says so until it lands.
	tick := a.conversation.beginStartup(msg.personaName)
	return a, tea.Batch(tick, a.progress.wait(),
		trackedCommand(a.runCtx, a.wg, buildRuntime(a.builder, a.runCtx, a.progress, a.slot, msg.sessionID, msg.personaID)))
}

func (a App) onBuildStage(msg buildStageMsg) (tea.Model, tea.Cmd) {
	if msg.owner != nil && msg.owner != a.progress {
		return a, nil
	}
	// Whichever screen is waiting owns the stage; only one build runs at a
	// time, and the meeting screen is entered before its build starts.
	if a.screen == screenMeeting {
		a.meeting.setBuildStage(msg.stage)
	} else {
		a.conversation.setBuildStage(msg.stage)
	}
	return a, a.progress.wait()
}

func (a App) onProgressClosed(msg progressClosedMsg) (tea.Model, tea.Cmd) {
	return a, nil
}

func (a App) onRuntimeReady(msg runtimeReadyMsg) (tea.Model, tea.Cmd) {
	if msg.owner != nil && msg.owner != a.slot {
		return a, nil
	}
	if msg.err != nil {
		if open, ok := errors.AsType[*SessionOpenError](msg.err); ok && a.leave == nil {
			a.conversation.finishStartup()
			a.screen = screenLauncher
			a.launcher = a.launcher.withBanner(open.Error(), true)
			return a, nil
		}
		var bindingErr *PersonaBindingError
		if !errors.As(msg.err, &bindingErr) {
			var bindingValue PersonaBindingError
			if errors.As(msg.err, &bindingValue) {
				bindingErr = &bindingValue
			}
		}
		// An agent has nobody at a chooser to pick another: it ends as any
		// conversation that cannot be built does, and is tried again.
		if bindingErr != nil && a.leave == nil {
			// A bad/deleted persona is recoverable before the runtime has
			// opened capture. Return to the chooser and let the next valid
			// selection start the normal conversation build.
			a.fatalErr = nil
			a.screen = screenPersonas
			a.personas = newPersonas(a.cfg)
			a.personas.returnScreen = screenLauncher
			a.personas.memberIDs, a.personas.chooseMembers = nil, nil
			a.personas.message = bindingErr.Error()
			sessionID := a.startingSessionID
			if bindingErr.SessionID != "" {
				sessionID = bindingErr.SessionID
			}
			a.personas.startPersona = func(id, name string) tea.Cmd {
				return func() tea.Msg {
					return startPipelineMsg{sessionID: sessionID, personaID: id, personaName: name}
				}
			}
			a.personas.width, a.personas.height = a.width, a.height
			a.personas.ensureVisible()
			return a, nil
		}
		failed, ok := errors.AsType[*BuildError](msg.err)
		if !ok {
			failed = &BuildError{Err: msg.err}
		}
		// An agent has nobody at it, and a window on another computer is told
		// by the computer the conversation was to run on.
		if a.leave == nil && a.elsewhere == nil && !a.quitting && a.runCtx.Err() == nil {
			return a.showCantStart(failed), nil
		}
		a.fatalErr = failed
		logExit("runtime build failed: " + msg.err.Error())
		return a.onQuit(quitMsg{})
	}
	// Build finished after quit: slot already cleaned (or will be in run).
	if a.quitting || a.runCtx.Err() != nil {
		return a, nil
	}
	a.runtime = msg.rt
	if msg.rt.ChoseModel != "" && a.cfg != nil {
		a.cfg.OllamaModel = msg.rt.ChoseModel
	}
	// The session's identity comes from its binding, resolved at build:
	// a later persona switch must not relabel this conversation.
	if msg.rt.AgentName != "" {
		a.conversation.agentName = msg.rt.AgentName
	}
	// TTS badge / chrome must mirror the pipeline voice for this session,
	// not the still-active global persona (e.g. uncle-fu vs samantha).
	if msg.rt.SessionCfg != nil {
		a.conversation.cfg = msg.rt.SessionCfg
	}
	a.conversation.finishStartup()
	a.conversation.setStatus("", false)
	a.conversation.seedTranscript(msg.rt.Seed)
	workers := msg.rt.Pipeline.Workers
	var runner turnRunner = msg.rt.Pipeline
	if demoWorkCueEnabled() {
		workers = demoWorkers(msg.rt.Pipeline).Workers
		switch demoWorkCueVariant() {
		case demoWorkCueTell:
			runner = demoTellRunner{Pipeline: msg.rt.Pipeline, bus: msg.rt.Bus}
		case demoWorkCueReport:
			runner = demoReportRunner{Pipeline: msg.rt.Pipeline, bus: msg.rt.Bus}
		}
	}
	resumedSession := a.conversation.sessionID != "" && a.conversation.sessionID == msg.rt.SessionID
	cmd := a.conversation.startConversation(conversationDeps{
		runner:    runner,
		bus:       msg.rt.Bus,
		clipboard: a.clipboard,
		clearHistory: func() {
			if err := msg.rt.Pipeline.ClearConversation(); err != nil {
				msg.rt.Bus.Emit(events.Error{Stage: "work", Message: err.Error()})
				return
			}
			if msg.rt.Pipeline.OnTurn != nil {
				msg.rt.Pipeline.OnTurn()
			}
		},
		workSnapshot:   func() work.Snapshot { return msg.rt.Pipeline.WorkSnapshot() },
		journalHealth:  msg.rt.Pipeline.JournalHealth,
		workScope:      msg.rt.Pipeline.ConversationScope,
		workers:        workers,
		cancelTimer:    msg.rt.Pipeline.CancelTimer,
		startStopwatch: msg.rt.Pipeline.StartStopwatch,
		stopStopwatch:  msg.rt.Pipeline.StopStopwatch,
		workersSummary: func() string {
			running, queued := 0, 0
			for _, item := range workers() {
				if item.State == "queued" {
					queued++
				} else if item.Active() {
					running++
				}
			}
			return workersCountLabel(running, queued, msg.rt.Pipeline.WorkersEnabled())
		},
		brainSession:        brainSessionReporter(msg.rt.Pipeline.Brain),
		compact:             msg.rt.Pipeline.CompactConversation,
		compactModel:        msg.rt.Pipeline.CompactModel,
		setCompactModel:     msg.rt.Pipeline.SetCompactModel,
		replayRecording:     msg.rt.ReplayRecording,
		transcribeRecording: msg.rt.Pipeline.TranscribeRecording,
		recordingAvailable:  msg.rt.Pipeline.RecordingAvailable,
		voice:               msg.rt.Voice,
		output:              msg.rt.Output,
		setOutputMuted:      msg.rt.Pipeline.SetOutputMuted,
		voiceLoading:        msg.rt.Pipeline.VoiceLoading,
		sessionID:           msg.rt.SessionID,
		inputDevice:         msg.rt.InputDevice,
		outputDevice:        msg.rt.OutputDevice,
		liveSpeaker:         msg.rt.LiveSpeaker,
		speakerNames:        msg.rt.SpeakerNames,
		endUtterance:        msg.rt.Pipeline.EndUtterance,
		mentionPaths:        mentionPathsFor(a.conversation.cfg),
		ctx:                 a.runCtx,
		wg:                  a.wg,
	})
	if !resumedSession {
		a.conversation.startVim(a.cfg != nil && a.cfg.TUIVimEnabled)
	}
	msg.rt.Pipeline.StartTimers()
	a.conversation.handleEvent(events.TimersChanged{Timers: msg.rt.Pipeline.TimerViews(), Stopwatches: msg.rt.Pipeline.StopwatchViews()})
	// Seed the visible projection from durable/live coordinator state. This
	// is display-only; restored results remain held and are never spoken or
	// acknowledged merely because the TUI started.
	a.conversation.handleEvent(events.WorkStateChanged{Snapshot: msg.rt.Pipeline.WorkSnapshot()})
	a.conversation.configureSelection(msg.rt)
	if msg.rt.SelectionSnapshot != nil {
		a.conversation.applySelectionSnapshot(msg.rt.SelectionSnapshot())
	}
	if failed, ok := msg.rt.Pipeline.VoiceLoadFailure(); ok {
		a.conversation.handleEvent(failed)
	}
	if msg.rt.debugError != nil {
		a.conversation.commandError("Live debugger unavailable: " + msg.rt.debugError.Error())
	}
	a.installNameSummon(msg.rt)
	return a, tea.Batch(cmd, a.startTalkHotkey(), a.conversation.voiceLoadTick())
}

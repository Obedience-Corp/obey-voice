package tui

import (
	"context"
	"errors"
	"sync"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
	tea "github.com/charmbracelet/bubbletea"
)

type menuReadyMsg struct {
	done       chan struct{}
	captureErr error
}

// Keep the terminal program mounted while the old conversation drains. No
// new runtime can start until its microphone, hotkey and workers are released.
func (a App) beginMenuTransition() (tea.Model, tea.Cmd) {
	if a.returnToMenu {
		return a, nil
	}
	model, _ := a.onQuit(quitMsg{})
	a = model.(App)
	a.quitting = false
	a.returnToMenu = true
	a.screen = screenLauncher
	a.launcher = a.launcher.withBanner("Saving conversation…", false)
	if a.sessionsAfterDrain {
		// Not the launcher, even for the moment the save takes: a product
		// that opens straight into the conversation has no menu to show.
		a.screen = screenSessions
		a.sessions = a.sessions.enter(a.width, a.height)
		a.sessions.sessions = nil
		a.sessions.message, a.sessions.messageErr = "Saving conversation…", false
	}
	if a.restartAfterDrain {
		// The conversation is coming straight back: show its starting screen
		// through the save, not a menu the person did not ask for.
		a.screen = screenConversation
		a.conversation.beginStartup(a.conversation.selection.DisplayName)
		a.conversation.setBuildStage(BuildStage{Label: "Saving conversation"})
	}
	a.menuDone = make(chan struct{})
	old := a
	var captureErr error
	go func() {
		defer close(old.menuDone)
		captureErr = waitQuitHelpers(old, old, old.runCancel)
		if old.wg != nil {
			old.wg.Wait()
		}
		old.slot.persist()
		old.slot.cleanup()
		old.meetingSlot.cleanup()
	}()
	return a, func() tea.Msg {
		<-old.menuDone
		return menuReadyMsg{done: old.menuDone, captureErr: captureErr}
	}
}

func (a App) onMenuReady(msg menuReadyMsg) (tea.Model, tea.Cmd) {
	if !a.returnToMenu || a.quitting || a.menuDone != msg.done {
		return a, nil
	}
	next := newApp(a.cfg, a.providers, session.List())
	next.conversation.capturePending = a.conversation.capturePending
	next.conversation.captureSealStarted = a.conversation.captureSealStarted
	next.conversation.captureSealWarned = a.conversation.captureSealWarned
	next.fatalErr = errors.Join(a.fatalErr, msg.captureErr)
	if msg.captureErr != nil {
		next.launcher = next.launcher.withBanner(msg.captureErr.Error(), true)
	}
	next.builder, next.meetingBuilder = a.builder, a.meetingBuilder
	next.leave = a.leave
	next = next.withDevices(a.devices)
	if a.elsewhere != nil {
		next.elsewhere = a.elsewhere
		next = a.elsewhere.apply(next)
	}
	next.conversation.adoptGraphics(a.conversation.graphics)
	next.runCtx, next.runCancel = context.WithCancel(context.Background())
	next.wg = &sync.WaitGroup{}
	next.progress = newEventBridge(16)
	next.slot, next.meetingSlot = newConversationSlot(), newMeetingSlot()
	next, resize := next.onWindowSize(tea.WindowSizeMsg{Width: a.width, Height: a.height})
	if a.restartAfterDrain {
		model, start := next.Update(startPipelineMsg{sessionID: a.leftSessionID, personaName: a.conversation.selection.DisplayName})
		next = model.(App)
		return next, tea.Batch(resize, start, next.conversation.capturePollCmd())
	}
	if a.sessionsAfterDrain {
		model, enter := next.Update(switchScreenMsg(screenSessions))
		next = model.(App)
		next.sessions.fromConversation = true
		next.sessions.leftSessionID = a.leftSessionID
		if msg.captureErr != nil {
			next.sessions.message, next.sessions.messageErr = msg.captureErr.Error(), true
		}
		return next, tea.Batch(resize, enter, next.conversation.capturePollCmd())
	}
	return next, tea.Batch(resize, next.conversation.capturePollCmd())
}

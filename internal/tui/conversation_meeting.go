package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/meeting"
	meetinglog "github.com/Obedience-Corp/obey-voice/internal/meeting/log"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
)

// conversationMeeting is a recording asked for in a conversation. The
// conversation stays open behind it, with its microphone and voice off, so
// its timers, its background jobs and its place in the model's memory are
// kept, and the recording ends back in it.
type conversationMeeting struct {
	active bool
	// resumeVoice says the conversation was listening when it was asked.
	resumeVoice bool
	// build is the lifetime of the recorder being built for this one.
	build context.Context
	// cancelBuild gives up a recorder that is still being built.
	cancelBuild context.CancelFunc
}

// onMeetingRequested starts the recording the user asked for by voice or by
// typing. The turn that asked is over and saved.
func (a App) onMeetingRequested(e events.MeetingRequested) (App, tea.Cmd) {
	if a.runtime == nil || a.inMeeting.active || a.quitting || a.returnToMenu {
		return a, nil
	}
	if a.elsewhere != nil {
		return a, a.recordElsewhere(e.Title)
	}
	var cmds []tea.Cmd
	if a.screen != screenConversation {
		next, cmd := a.onSwitchScreen(switchScreenMsg(screenConversation))
		a = next.(App)
		cmds = append(cmds, cmd)
	}
	if a.settings.storage.moving() {
		a.conversation.commandError("The meeting was not recorded: " + modelsMoveBusy)
		return a, tea.Batch(cmds...)
	}
	a.inMeeting = conversationMeeting{active: true, resumeVoice: a.conversation.voiceEnabled}
	if a.inMeeting.resumeVoice {
		cmds = append(cmds, a.conversation.setInputMuted(true))
	}
	a.runtime.Pipeline.SetOutputAway(true)
	title := e.Title
	if title == "" {
		title = "meeting"
	}
	next, cmd := a.onStartMeeting(startMeetingMsg{Description: title})
	return next.(App), tea.Batch(append(cmds, cmd)...)
}

// meetingNotTakenMsg is a meeting asked for that no device took.
type meetingNotTakenMsg struct{}

// recordElsewhere has the device the person is at record the meeting, after
// the chime: the device leaves the conversation to record.
func (a App) recordElsewhere(title string) tea.Cmd {
	chime, record := a.recordingChime(true), a.elsewhere.Record
	return func() tea.Msg {
		chime()
		if record == nil || !record(title) {
			return meetingNotTakenMsg{}
		}
		return nil
	}
}

// onRecorded takes in what the person's device says of a meeting they asked
// for here. Like all it does, it takes effect once the conversation is open.
func (a App) onRecorded(r Recorded) (App, tea.Cmd) {
	if a.runtime == nil {
		return a, nil
	}
	m := pipeline.RecordedMeeting{Title: strings.Join(strings.Fields(r.Title), " "), Length: time.Duration(r.Seconds) * time.Second}
	line := ""
	if r.Seconds <= 0 {
		line = a.runtime.Pipeline.MeetingNotRecorded()
	} else if r.Meeting == "" {
		line = a.runtime.Pipeline.MeetingRecorded(m)
	} else {
		if !meeting.ValidBundleID(r.Meeting) {
			return a, nil
		}
		dir := config.MeetingsDirFrom(a.cfg)
		entry, ok := meeting.ResolveBundle(a.runCtx, dir, r.Meeting)
		if !ok {
			return a, nil
		}
		m.Transcript = entry.Document
		line = a.runtime.Pipeline.MeetingTranscribed(m)
	}
	a.conversation.rememberAssistant(line)
	a.conversation.appendAgentTurn(chatItem{name: a.conversation.agentName, spoken: line})
	cmd := a.conversation.reconcileBackground()
	return a, cmd
}

// recordingChime sounds the start of a recording asked for in a
// conversation, or its end.
func (a App) recordingChime(starts bool) tea.Cmd {
	p, ctx := a.runtime.Pipeline, a.runCtx
	return trackedCommand(ctx, a.wg, func() tea.Msg {
		p.PlayRecordingChime(ctx, starts)
		return nil
	})
}

// backFromMeeting returns to the conversation that asked for the recording
// and has it listen and speak again.
func (a App) backFromMeeting() (App, tea.Cmd) {
	was := a.inMeeting
	a.inMeeting = conversationMeeting{}
	a.screen = screenConversation
	a.launcher = a.launcher.forgetResumeCandidate()
	chime := a.recordingChime(false)
	speak := func() tea.Msg {
		if chime != nil {
			chime()
		}
		return meetingLeftMsg{resumeVoice: was.resumeVoice}
	}
	return a, speak
}

// meetingLeftMsg follows the closing chime, so the conversation does not
// hear it.
type meetingLeftMsg struct{ resumeVoice bool }

func (a App) onMeetingLeft(msg meetingLeftMsg) (tea.Model, tea.Cmd) {
	if a.runtime == nil || a.inMeeting.active {
		return a, nil
	}
	a.runtime.Pipeline.SetOutputAway(false)
	if msg.resumeVoice && a.screen == screenConversation {
		cmd := a.conversation.setInputMuted(false)
		return a, cmd
	}
	cmd := a.conversation.reconcileBackground()
	return a, cmd
}

// abandonMeeting goes back to the conversation while the recorder is still
// being built.
func (a App) abandonMeeting() (App, tea.Cmd) {
	if a.inMeeting.cancelBuild != nil {
		a.inMeeting.cancelBuild()
	}
	a.meeting.finishStartup()
	a.conversation.setStatus("The meeting was not recorded", false)
	return a.backFromMeeting()
}

// conversationMeetingFailed goes back after a recording that could not
// start.
func (a App) conversationMeetingFailed(err error) (App, tea.Cmd) {
	a.meeting.finishStartup()
	a, cmd := a.backFromMeeting()
	a.conversation.commandError("The meeting was not recorded: " + err.Error())
	return a, cmd
}

// conversationMeetingDone goes back after a recording. Its speaker labels
// and its delivery go on behind the conversation.
func (a App) conversationMeetingDone(rt *MeetingRuntime, summary meetinglog.Summary, err error) (App, tea.Cmd) {
	a, back := a.backFromMeeting()
	cmds := []tea.Cmd{back}
	if err != nil {
		if rt != nil && rt.Cleanup != nil {
			rt.Cleanup()
		}
		detail := fmt.Sprintf("The meeting recording stopped with an error: %v", err)
		if summary.Bundle != "" {
			detail += ". What was recorded is in " + summary.Bundle
		}
		a.conversation.commandError(detail)
		return a, tea.Batch(cmds...)
	}
	title := summary.Description
	if title == "meeting" {
		title = ""
	}
	a.conversation.appendNotice(dimStyle, a.runtime.Pipeline.MeetingRecorded(pipeline.RecordedMeeting{
		Title: title, Length: summary.Duration(), Transcript: summary.File,
	})+" It is in "+summary.Bundle)
	if rt != nil && rt.FinalizeSpeakers != nil {
		a.meetingAnalysisBusy = true
		cmds = append(cmds, runBackgroundDiarize(a.runCtx, rt))
	} else if rt != nil && rt.Cleanup != nil {
		rt.Cleanup()
	}
	// Only a destination set to receive every meeting gets this one: nobody
	// was asked, and a picker is not what the conversation was left for.
	if a.cfg != nil {
		if rc := meeting.FromConfig(a.cfg); rc.Mode == meeting.ModeAuto && strings.TrimSpace(rc.Default) != "" {
			cmds = append(cmds, a.beginMeetingRoute(summary))
			a.screen = screenConversation
		}
	}
	a.meetingRoutePlan = meetingRoutePlan{}
	return a, tea.Batch(cmds...)
}

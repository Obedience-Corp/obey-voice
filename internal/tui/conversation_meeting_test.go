package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/meeting"
	meetinglog "github.com/Obedience-Corp/obey-voice/internal/meeting/log"
	"github.com/Obedience-Corp/obey-voice/internal/talkhotkey"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

type fakeRecorder struct {
	specs   []MeetingSpec
	err     error
	cleaned int
	// speakers has the recorder label who spoke, as a runtime with an
	// analyzer does.
	speakers bool
}

func (r *fakeRecorder) build(t *testing.T) MeetingBuilder {
	return func(_ context.Context, spec MeetingSpec, _ BuildProgress) (*MeetingRuntime, error) {
		r.specs = append(r.specs, spec)
		if r.err != nil {
			return nil, r.err
		}
		w, err := meetinglog.CreateBundle(filepath.Join(t.TempDir(), "m.meeting"), spec.Description, "fake", "")
		if err != nil {
			return nil, err
		}
		rt := &MeetingRuntime{Capture: demoCapture{}, Provider: demoProvider{}, Writer: w, Description: spec.Description, Path: w.BundlePath(), Cleanup: func() { r.cleaned++ }}
		if r.speakers {
			rt.FinalizeSpeakers = func(context.Context) (meeting.AnalysisResult, error) {
				return meeting.AnalysisResult{Status: meeting.AnalysisComplete, SpeakerCount: 2}, nil
			}
		}
		return rt, nil
	}
}

// chatThatRecords is a listening conversation with a recorder behind it.
func chatThatRecords(t *testing.T, r *fakeRecorder) App {
	t.Helper()
	config.SetConfigDirForTest(t, t.TempDir())
	rt := fakeRuntime()
	rt.Voice = true
	app := startSession(t, rt)
	app.conversation.deps.runner = &fakeTurnRunner{voiceQueue: []voiceScript{{block: true}, {block: true}, {block: true}}}
	app.width, app.height = 90, 30
	app.meetingBuilder = r.build(t)
	if !app.conversation.voiceEnabled {
		t.Fatal("the conversation is not listening")
	}
	return app
}

func ask(t *testing.T, app App, title string) App {
	t.Helper()
	model, _ := app.Update(busEventMsg{event: events.MeetingRequested{Title: title}, source: app.conversation.bridge})
	return model.(App)
}

// built finishes the recorder build the app is waiting for.
func built(t *testing.T, app App) App {
	t.Helper()
	msg := buildMeeting(app.meetingBuilder, app.inMeeting.build, app.progress, app.meetingSlot, MeetingSpec{Description: app.meeting.startup.label})()
	model, _ := app.Update(msg)
	return model.(App)
}

func transcriptOf(app App) string {
	var b strings.Builder
	for _, item := range app.conversation.items {
		b.WriteString(stripANSI(item.sys) + "\n")
	}
	return b.String()
}

func TestAMeetingAskedForInAConversationEndsBackInIt(t *testing.T) {
	r := &fakeRecorder{speakers: true}
	app := chatThatRecords(t, r)
	rt := app.runtime

	app = ask(t, app, "planning")
	if app.screen != screenMeeting || app.conversation.voiceEnabled || !rt.Pipeline.OutputMuted() {
		t.Fatalf("screen %v, listening %t, silent %t", app.screen, app.conversation.voiceEnabled, rt.Pipeline.OutputMuted())
	}
	if view := stripANSI(app.meeting.View()); !strings.Contains(view, "goes back to the conversation") || strings.Contains(view, "ctrl+c quits") {
		t.Fatalf("the waiting screen misstates ctrl+c:\n%s", view)
	}
	app = built(t, app)
	if app.meetingRT == nil || r.specs[0].Description != "planning" {
		t.Fatalf("recorder %v, specs %+v", app.meetingRT, r.specs)
	}
	file := app.meetingRT.Writer.Path()

	model, cmd := app.Update(meetingDoneMsg{})
	app = model.(App)
	if app.screen != screenConversation || app.runtime != rt || app.inMeeting.active {
		t.Fatalf("screen %v, same conversation %t", app.screen, app.runtime == rt)
	}
	if !strings.Contains(transcriptOf(app), "Recorded “planning”") {
		t.Fatalf("the conversation does not say it was recorded:\n%s", transcriptOf(app))
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	for _, msg := range collectMsgs(t, cmd) {
		model, _ = app.Update(msg)
		app = model.(App)
	}
	if !app.conversation.voiceEnabled || rt.Pipeline.OutputMuted() || app.screen != screenConversation {
		t.Fatalf("listening %t, silent %t, screen %v", app.conversation.voiceEnabled, rt.Pipeline.OutputMuted(), app.screen)
	}
	if !strings.Contains(transcriptOf(app), "Speaker labels added") || r.cleaned != 1 {
		t.Fatalf("cleaned %d times:\n%s", r.cleaned, transcriptOf(app))
	}
}

// The microphone stays off after a meeting asked for with it off.
func TestAMeetingTypedForLeavesTheMicrophoneOff(t *testing.T) {
	app := chatThatRecords(t, &fakeRecorder{})
	app.conversation.setInputMuted(true)
	app = built(t, ask(t, app, ""))
	model, cmd := app.Update(meetingDoneMsg{})
	app = model.(App)
	for _, msg := range collectMsgs(t, cmd) {
		model, _ = app.Update(msg)
		app = model.(App)
	}
	if app.conversation.voiceEnabled {
		t.Fatal("the microphone came on by itself")
	}
	if app.runtime.Pipeline.OutputMuted() {
		t.Fatal("the conversation stayed silent")
	}
}

func TestARecorderThatCannotStartGoesBackAndSaysWhy(t *testing.T) {
	app := chatThatRecords(t, &fakeRecorder{err: errFakeBuild})
	app = built(t, ask(t, app, ""))
	if app.screen != screenConversation || !strings.Contains(transcriptOf(app), "not recorded: no microphone") {
		t.Fatalf("screen %v:\n%s", app.screen, transcriptOf(app))
	}
}

func TestGivingUpAMeetingWhileItStartsReleasesTheRecorder(t *testing.T) {
	r := &fakeRecorder{}
	app := chatThatRecords(t, r)
	app = ask(t, app, "")
	late := buildMeeting(app.meetingBuilder, app.inMeeting.build, app.progress, app.meetingSlot, MeetingSpec{Description: "meeting"})()

	model, _ := app.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	app = model.(App)
	if app.screen != screenConversation || app.quitting {
		t.Fatalf("screen %v, quitting %t", app.screen, app.quitting)
	}
	// It finished just as the person gave up, and they have asked again.
	app = ask(t, app, "second")
	model, cmd := app.Update(late)
	app = model.(App)
	collectMsgs(t, cmd)
	if app.meetingRT != nil || r.cleaned != 1 || !app.meeting.startup.active {
		t.Fatalf("recording %t, cleaned %d, waiting %t", app.meetingRT != nil, r.cleaned, app.meeting.startup.active)
	}
	if app = built(t, app); app.meetingRT == nil || app.meetingRT.Description != "second" {
		t.Fatal("the second recording did not start")
	}
}

func TestATimerGoingOffShowsOnTheRecorder(t *testing.T) {
	app := built(t, ask(t, chatThatRecords(t, &fakeRecorder{}), ""))
	model, _ := app.Update(busEventMsg{event: events.TimerFired{Message: "Timer: tea."}, source: app.conversation.bridge})
	app = model.(App)
	if app.screen != screenMeeting || !strings.Contains(stripANSI(app.meeting.View()), "Timer: tea.") {
		t.Fatalf("screen %v:\n%s", app.screen, stripANSI(app.meeting.View()))
	}
	if !strings.Contains(transcriptOf(app), "Timer: tea.") {
		t.Fatal("the conversation lost the timer")
	}
}

func TestTheTalkKeyDoesNothingWhileAMeetingIsRecorded(t *testing.T) {
	app := built(t, ask(t, chatThatRecords(t, &fakeRecorder{}), ""))
	model, _ := app.Update(talkHotkeyEventMsg{ev: talkhotkey.Event{Kind: talkhotkey.KindDown}})
	app = model.(App)
	if app.conversation.voiceEnabled || app.conversation.turnState == turnVoiceListening {
		t.Fatal("the talk key opened the microphone behind the recorder")
	}
}

func TestAMeetingSetToFileItselfIsFiledFromTheConversation(t *testing.T) {
	out := t.TempDir()
	app := chatThatRecords(t, &fakeRecorder{})
	app.cfg.Meeting.Route.Mode, app.cfg.Meeting.Route.Default = "auto", "docs"
	app.cfg.Meeting.Route.Destinations = []config.MeetingDestinationConfig{{ID: "docs", Type: "file", Path: out}}
	app = built(t, ask(t, app, "standup"))
	model, cmd := app.Update(meetingDoneMsg{})
	app = model.(App)
	for _, msg := range collectMsgs(t, cmd) {
		model, _ = app.Update(msg)
		app = model.(App)
	}
	if files, _ := os.ReadDir(out); len(files) != 1 {
		t.Fatalf("filed %d notes, want 1", len(files))
	}
	if app.screen != screenConversation {
		t.Fatalf("screen = %v", app.screen)
	}
}

// device is a conversation whose window is a device, and what that is told.
func device(t *testing.T, takes bool) (App, *[]string) {
	t.Helper()
	var asked []string
	app := chatThatRecords(t, &fakeRecorder{})
	app.elsewhere = &Elsewhere{Copy: func(Copied) {}, Bell: func() {}, Record: func(title string) bool {
		asked = append(asked, title)
		return takes
	}}
	return app, &asked
}

func TestAMeetingAskedForOnADeviceIsRecordedThere(t *testing.T) {
	app, asked := device(t, true)
	model, cmd := app.Update(busEventMsg{event: events.MeetingRequested{Title: "standup"}})
	app = model.(App)
	if app.screen != screenConversation || !app.conversation.voiceEnabled {
		t.Fatalf("screen %v, listening %t", app.screen, app.conversation.voiceEnabled)
	}
	collectMsgs(t, app.recordElsewhere("standup"))
	if len(*asked) != 1 || (*asked)[0] != "standup" || cmd == nil {
		t.Fatalf("asked = %q", *asked)
	}

	model, _ = app.Update(Recorded{Title: "standup", Seconds: 1920})
	app = model.(App)
	if turns := app.conversation.plainTurns; len(turns) == 0 || turns[len(turns)-1].text != "Recorded “standup”, 32 minutes." {
		t.Fatalf("turns = %+v", turns)
	}
	dir := filepath.Join(config.MeetingsDirFrom(app.cfg), "standup-20261225-090000.meeting")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := meetinglog.CreateBundle(dir, "standup", "fake", "ios")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../../etc", "gone.meeting", filepath.Base(dir)} {
		model, _ = app.Update(Recorded{Title: "standup", Seconds: 1920, Meeting: id})
		app = model.(App)
	}
	if turns := app.conversation.plainTurns; len(turns) != 2 || turns[1].text != "The transcript of “standup” is ready." {
		t.Fatalf("turns = %+v", turns)
	}
	model, _ = app.Update(Recorded{})
	app = model.(App)
	if turns := app.conversation.plainTurns; len(turns) != 3 || turns[2].text != "The meeting was not recorded." {
		t.Fatalf("turns = %+v", turns)
	}
}

func TestADeviceThatIsGoneIsSaidToBe(t *testing.T) {
	app, _ := device(t, false)
	for _, msg := range collectMsgs(t, app.recordElsewhere("")) {
		model, _ := app.Update(msg)
		app = model.(App)
	}
	if !strings.Contains(transcriptOf(app), "out of reach") {
		t.Fatalf("nothing said:\n%s", transcriptOf(app))
	}
}

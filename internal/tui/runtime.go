package tui

import (
	"context"
	"fmt"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/internal/listen"
	"github.com/Obedience-Corp/obey-voice/internal/meeting"
	meetinglog "github.com/Obedience-Corp/obey-voice/internal/meeting/log"
	"github.com/Obedience-Corp/obey-voice/internal/speaker"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
)

// ConversationRuntime is a live pipeline prepared for the conversation
// screen. The TUI owns its lifecycle from the moment the builder returns it:
// Cleanup runs exactly once after in-flight turns drain on /menu or exit.
type ConversationRuntime struct {
	debugError error
	Pipeline   *pipeline.Pipeline
	Bus        *events.Bus
	Voice      bool // STT is configured; voice turns may run
	Output     bool // TTS and playback are configured
	// PersonaID and AgentName identify the session binding this runtime was
	// built from. AgentName is updated on the Bubble Tea thread after a
	// successful in-chat selection; finalized replies retain their envelope
	// identity independently.
	PersonaID string
	AgentName string
	// ChoseModel is the Ollama model saved as the setting by this start,
	// because none was set and only one was suitable.
	ChoseModel string
	// SessionCfg is the binding-derived config snapshot (provider, voice, model
	// routing). Conversation chrome such as the TTS badge must read this, not
	// the live global app config — starting uncle-fu while the active persona
	// is still samantha must not show kokoro/af_heart.
	// Published after successful voice reloads or microphone changes; consumed
	// on the Bubble Tea update thread (no concurrent readers).
	SessionCfg     *config.Config
	SessionID      string
	SetInputDevice func(context.Context, string) error // rebinds the existing local capture
	InputDevice    string
	OutputDevice   string
	LiveSpeaker    LiveSpeakerController
	// SpeakerNames maps speaker-N → display name for bubbles and model prompts.
	// Session-local; shared with the brain via brain.AttachSpeakerNames.
	SpeakerNames *speaker.NameMap
	Seed         []brain.Turn                // resumed history to pre-populate the viewport
	ReloadVoice  func(context.Context) error // applies Settings to subsequent utterances
	// SelectPersona is the host-owned, serialized selection boundary. The TUI
	// invokes it for an in-chat /personas choice; it never writes the global
	// active-persona preference for that choice.
	SelectPersona    func(context.Context, string) (events.PersonaSelection, *config.Config, error)
	Participation    func() discussion.Settings
	SetParticipation func(context.Context, discussion.Settings) error
	// SetMembers chooses which personas are in this conversation; nil is every
	// enabled one. Nil where the host has no such choice.
	SetMembers func(context.Context, []string) error
	// SelectionSnapshot supplies the current session binding to the TUI when a
	// manager is opened or a runtime is restored.
	SelectionSnapshot func() events.PersonaSelection
	// SelectionConfig lets a published selection event update the runtime's
	// session config on the Bubble Tea thread without exposing mutable selector
	// state to the event bridge.
	SelectionConfig func() *config.Config
	// Persist flushes the session while the pipeline is still alive. run()
	// calls it before the process-quit timer so a wedged TTS/STT close cannot
	// discard the chat.
	ReplayRecording func(context.Context, string, uint64) error
	Persist         func()
	Cleanup         func() // tears down pipeline resources and saves the session
}

// BuildError is a conversation that could not be built: a missing model, a
// reply provider that is not running. It is what ends the app with nothing
// else wrong, so something that keeps an assistant up can tell it from a
// failure to shut down cleanly, and try again.
type BuildError struct {
	Err error
	// SessionID is the saved conversation that was being opened, when the
	// caller of the builder did not name it (resume from the command line).
	SessionID string
	// PersonaID is the persona that was to answer, once known. PinsBrain is
	// set when it names the provider or model at fault itself, so that no
	// setting fixes it.
	PersonaID string
	PinsBrain bool
	// Models are what could answer instead, when the fault is the model.
	Models []discovery.ChatModel
}

func (e *BuildError) Error() string { return e.Err.Error() }
func (e *BuildError) Unwrap() error { return e.Err }

// SessionOpenError is a saved conversation that another conversation process
// has open. Nothing is wrong with it: the app goes back to its menu.
type SessionOpenError struct{ Where string }

func (e *SessionOpenError) Error() string {
	return fmt.Sprintf("That conversation is open on %s. End it there first, or start a new one here", e.Where)
}

// PersonaBindingError identifies a startup failure caused by an unavailable
// or invalid persona binding. App can return to the chooser while preserving
// the fatal handling for unrelated runtime construction failures.
type PersonaBindingError struct {
	Err       error
	SessionID string // includes CLI resumes consumed inside the runtime builder
}

func (e PersonaBindingError) Error() string {
	if e.Err == nil {
		return "persona binding failed"
	}
	return "persona binding failed: " + e.Err.Error()
}

func (e PersonaBindingError) Unwrap() error {
	return e.Err
}

// BuildStage is one step of the conversation build, reported so the starting
// screen can name what it is waiting on. Model loads take seconds each; a
// screen that says nothing through them reads as a hang.
//
// Label is what to show. Pct is meaningful only for a download, where it is
// 0-100; every other stage has no measurable progress.
type BuildStage struct {
	Label    string
	Download bool
	Pct      float64
}

// BuildProgress receives stages from the builder. It is called on the
// builder's goroutine, never the update loop.
type BuildProgress func(BuildStage)

// Downloading reports an asset transfer at pct (0-100).
func (p BuildProgress) Downloading(name string, pct float64) {
	if p != nil {
		p(BuildStage{Label: "Downloading " + name, Download: true, Pct: pct})
	}
}

// Stage reports a step with no measurable progress.
func (p BuildProgress) Stage(label string) {
	if p != nil {
		p(BuildStage{Label: label})
	}
}

// Text renders the stage for the starting screen.
func (s BuildStage) Text() string {
	if s.Download && s.Pct > 0 {
		return fmt.Sprintf("%s: %d%%", s.Label, int(s.Pct))
	}
	if s.Download {
		return s.Label + "…"
	}
	return s.Label + "…"
}

// RuntimeBuilder constructs the runtime when the user enters the
// conversation screen (D2: the mic goes hot here, not in the launcher).
// Build progress is reported through progress and rendered in-screen.
// personaID selects the session's persona binding; empty resolves the
// configured active persona.
type RuntimeBuilder func(ctx context.Context, progress BuildProgress, sessionID, personaID string) (*ConversationRuntime, error)

// MeetingRuntime holds STT, the bundle writer, and optional speaker finalizer
// for the embedded meeting screen.
type MeetingRuntime struct {
	Capture          listen.Resetter
	Provider         stt.Provider
	Writer           *meetinglog.Writer
	FinalizeSpeakers func(context.Context) (meeting.AnalysisResult, error)
	SpeakerStatus    meeting.AnalysisStatus
	SpeakerError     string
	// LiveSpeaker drives provisional speaker-N glyphs on live transcript lines.
	LiveSpeaker LiveSpeakerController
	Description string
	Path        string
	StopPhrases map[string]bool
	// ReleaseCapture tears down mic/STT/live-label resources at capture stop,
	// while background diarization still owns the analyzer. Cleanup releases
	// the rest (the analyzer) once diarization is done. Both idempotent.
	ReleaseCapture func()
	Cleanup        func()
}

// MeetingSpec is how the launcher (or CLI) starts or resumes a recording.
type MeetingSpec struct {
	Description string
	// ResumePath is a .meeting bundle to append to. Empty starts a new bundle.
	ResumePath string
}

// MeetingBuilder constructs meeting resources when the user starts recording
// from the main launcher (assets + mic hot only after title confirm). Build
// progress is reported through progress and rendered in-screen, the same way
// the conversation reports its own.
type MeetingBuilder func(ctx context.Context, spec MeetingSpec, progress BuildProgress) (*MeetingRuntime, error)

// meetingReadyMsg delivers a built meeting runtime (or error) into Update.
type meetingReadyMsg struct {
	rt  *MeetingRuntime
	err error
	// lifetime is the context the build was given.
	lifetime context.Context
}

func buildMeeting(build MeetingBuilder, ctx context.Context, feed *eventBridge, slot *runtimeSlot[*MeetingRuntime], spec MeetingSpec) tea.Cmd {
	if build == nil {
		return func() tea.Msg {
			return meetingReadyMsg{err: fmt.Errorf("meeting builder not configured"), lifetime: ctx}
		}
	}
	return func() tea.Msg {
		rt, err := build(ctx, spec, func(stage BuildStage) {
			feed.send(buildStageMsg{stage: stage})
		})
		feed.send(progressClosedMsg{})
		if err != nil {
			return meetingReadyMsg{err: err, lifetime: ctx}
		}
		if rt != nil && slot != nil {
			// Claim ownership before returning so run() can always clean up,
			// even if the ready message is never applied (quit mid-build).
			slot.store(rt)
			if ctx.Err() != nil {
				slot.cleanup()
				return meetingReadyMsg{err: ctx.Err(), lifetime: ctx}
			}
		}
		return meetingReadyMsg{rt: rt, err: err, lifetime: ctx}
	}
}

// runtimeSlot owns a built runtime across the race between the builder Cmd
// finishing and the Bubble Tea program quitting. Without it, a ready message
// that never reaches Update would leak whatever the build opened: a hot mic,
// a loaded model, an open meeting bundle.
//
// Both builds need one. Ctrl+C has always been able to quit during a
// conversation build, and quits during a meeting build too now that the
// recorder has a waiting screen instead of owning the key as "stop".
type runtimeSlot[T comparable] struct {
	mu sync.Mutex
	rt T
	// persistFn flushes durable state without releasing devices or models.
	persistFn func(T)
	// release tears the runtime down. Held as a function so one slot serves
	// both runtimes, which share the shape but not a type.
	release func(T)
}

// newConversationSlot owns a ConversationRuntime's teardown.
func newConversationSlot() *runtimeSlot[*ConversationRuntime] {
	return &runtimeSlot[*ConversationRuntime]{
		persistFn: func(rt *ConversationRuntime) {
			if rt.Persist != nil {
				rt.Persist()
			}
		},
		release: func(rt *ConversationRuntime) {
			if rt.Cleanup != nil {
				rt.Cleanup()
			}
		},
	}
}

// newMeetingSlot owns a MeetingRuntime's teardown.
//
// The bundle is closed as well as the devices: a recorder released through the
// slot never reached meetingRT, so nothing else will write its trailer —
// Cleanup tears down the mic and the analyzer, but only Close finishes the
// document. Without this a quit during the build leaves an opened, never
// finished meeting on disk, which is the one piece of it that outlives the
// process.
//
// Both are idempotent (Writer.Close returns its summary once closed, Cleanup
// is sync.Once-guarded), so a recorder that did record — already finalized by
// stopMeetingRuntime — is unaffected by this backstop.
func newMeetingSlot() *runtimeSlot[*MeetingRuntime] {
	return &runtimeSlot[*MeetingRuntime]{release: func(rt *MeetingRuntime) {
		if rt.Writer != nil {
			_, _ = rt.Writer.Close()
		}
		if rt.Cleanup != nil {
			rt.Cleanup()
		}
	}}
}

func (s *runtimeSlot[T]) persist() {
	if s == nil {
		return
	}
	var zero T
	s.mu.Lock()
	rt := s.rt
	s.mu.Unlock()
	if rt != zero && s.persistFn != nil {
		s.persistFn(rt)
	}
}

func (s *runtimeSlot[T]) store(rt T) {
	var zero T
	s.mu.Lock()
	old := s.rt
	s.rt = rt
	s.mu.Unlock()
	if old != zero && old != rt {
		s.free(old)
	}
}

func (s *runtimeSlot[T]) cleanup() {
	if s == nil {
		return
	}
	var zero T
	s.mu.Lock()
	rt := s.rt
	s.rt = zero
	s.mu.Unlock()
	if rt != zero {
		s.free(rt)
	}
}

func (s *runtimeSlot[T]) free(rt T) {
	if s.release != nil {
		s.release(rt)
	}
}

// buildStageMsg carries a build stage into the update loop.
type buildStageMsg struct {
	stage BuildStage
	owner *eventBridge
}

// progressClosedMsg tells the update loop to stop draining the progress feed.
type progressClosedMsg struct{}

// runtimeReadyMsg delivers the built runtime (or the fatal build error).
type runtimeReadyMsg struct {
	rt    *ConversationRuntime
	err   error
	owner *runtimeSlot[*ConversationRuntime]
}

type voiceReloadedMsg struct {
	err         error
	resumeVoice bool
}

func reloadVoice(ctx context.Context, reload func(context.Context) error, resumeVoice bool) tea.Cmd {
	return func() tea.Msg {
		return voiceReloadedMsg{err: reload(ctx), resumeVoice: resumeVoice}
	}
}

// buildRuntime runs the builder off the update loop, streaming progress
// through the feed so the conversation screen can render it.
func buildRuntime(build RuntimeBuilder, ctx context.Context, feed *eventBridge, slot *runtimeSlot[*ConversationRuntime], sessionID, personaID string) tea.Cmd {
	return func() tea.Msg {
		rt, err := build(ctx, func(stage BuildStage) {
			feed.send(buildStageMsg{stage: stage, owner: feed})
		}, sessionID, personaID)
		feed.send(progressClosedMsg{})
		if err != nil {
			return runtimeReadyMsg{err: err, owner: slot}
		}
		if rt != nil && slot != nil {
			// Claim ownership before returning so run() can always clean up,
			// even if the ready message is never applied (quit mid-build).
			slot.store(rt)
			if ctx.Err() != nil {
				slot.cleanup()
				return runtimeReadyMsg{err: ctx.Err(), owner: slot}
			}
		}
		return runtimeReadyMsg{rt: rt, err: err, owner: slot}
	}
}

// drainTimeout caps how long shutdown waits for an in-flight turn after its
// context is canceled, mirroring cmd/obey-voice's forceQuitTimeout.
const drainTimeout = 3 * time.Second

func waitTimeout(wg *sync.WaitGroup, d time.Duration) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
	}
}

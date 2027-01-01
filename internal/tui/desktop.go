package tui

// This adapter runs the existing conversation state machine without terminal
// input or rendering. Native clients receive plain state and submit actions;
// voice admission, cancellation, hotkeys and background delivery stay here.
import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type DesktopAction struct {
	Paths      []string
	Image      []byte
	Kind, Text string
	Enabled    bool
}
type DesktopRecording struct {
	ID        string `json:"id"`
	Epoch     uint64 `json:"epoch"`
	Available bool   `json:"available"`
}
type DesktopTurn struct {
	Recording   *DesktopRecording `json:"recording,omitempty"`
	Attachments []desktopMedia    `json:"attachments,omitempty"`
	Role        string            `json:"role"`
	Content     string            `json:"content"`
	Name        string            `json:"name"`
	Thinking    string            `json:"thinking,omitempty"`
	Hosted      bool              `json:"hosted,omitempty"`
	Times       *DesktopTimes     `json:"times,omitempty"`
}

// DesktopActivity is one entry of the activity log. Asked is the question that
// begins with it, cut short.
type DesktopActivity struct {
	Stage        string    `json:"stage"`
	Detail       string    `json:"detail"`
	Milliseconds int64     `json:"milliseconds"`
	At           time.Time `json:"at"`
	Asked        string    `json:"asked,omitempty"`
}

// DesktopTimer is one pending timer as the terminal strip draws it.
// LengthSeconds is a timer's length, zero for a reminder set for a clock
// time. Name and Clock are the strip's text; Fraction is how much of a timer
// is left, 1 down to 0, and -1 for a reminder; Urgency is calm, soon (its last
// minute) or final (its last ten seconds). A repeating one has EverySeconds,
// and Left is how many times it still goes off, the one at DueAt included.
type DesktopTimer struct {
	ID            string    `json:"id"`
	Label         string    `json:"label"`
	DueAt         time.Time `json:"due_at"`
	LengthSeconds int64     `json:"length_seconds"`
	EverySeconds  int64     `json:"every_seconds,omitempty"`
	Left          int       `json:"left,omitempty"`
	Name          string    `json:"name"`
	Clock         string    `json:"clock"`
	Fraction      float64   `json:"fraction"`
	Urgency       string    `json:"urgency"`
}
type DesktopEnrollment struct {
	Active     bool    `json:"active"`
	Name       string  `json:"name"`
	Clip       int     `json:"clip"`
	Seconds    float64 `json:"seconds"`
	Processing bool    `json:"processing"`
}

// DesktopStarting is a conversation being opened: Step is what is being waited
// on now, Done the steps before it, and Percent is above zero for a download.
type DesktopStarting struct {
	Since   time.Time `json:"since"`
	Done    []string  `json:"done,omitempty"`
	Step    string    `json:"step"`
	Percent float64   `json:"percent,omitempty"`
}
type DesktopState struct {
	Starting *DesktopStarting `json:"starting,omitempty"`
	// VoiceLoadingSince is set while the voice loads behind the conversation:
	// replies are text until it is gone, and the last is spoken then.
	VoiceLoadingSince *time.Time `json:"voice_loading_since,omitempty"`

	OutputStatus         *audio.OutputStatus            `json:"output_status,omitempty"`
	OutputCapture        *audio.DiagnosticCaptureStatus `json:"output_capture,omitempty"`
	OutputActionBusy     bool                           `json:"output_action_busy"`
	OutputMessage        string                         `json:"output_message,omitempty"`
	OutputError          bool                           `json:"output_error"`
	OutputResetAvailable bool                           `json:"output_reset_available"`
	PersonaMessage       string                         `json:"persona_message,omitempty"`
	AudioMode            string                         `json:"audio_mode,omitempty"`
	AudioControls        string                         `json:"audio_controls,omitempty"`
	AudioTranscript      string                         `json:"audio_transcript,omitempty"`
	AttachmentError      string                         `json:"attachment_error"`
	Attachments          []desktopMedia                 `json:"attachments,omitempty"`
	AttachmentBusy       bool                           `json:"attachment_busy"`
	Participation        *discussion.Settings           `json:"participation,omitempty"`
	Members              *DesktopMembers                `json:"members,omitempty"`
	WorkDir              string                         `json:"work_dir"`
	WorkDirSource        string                         `json:"work_dir_source"`
	Notices              []string                       `json:"notices"`
	WorkerThreads        map[string][]DesktopTurn       `json:"worker_threads,omitempty"`
	WorkResultImages     [][]desktopMedia               `json:"work_result_images,omitempty"`
	WorkResults          []string                       `json:"work_results"`
	SettingsMessage      string                         `json:"settings_message"`
	Enrollment           DesktopEnrollment              `json:"enrollment"`
	SpeakerNames         []string                       `json:"speaker_names"`
	SessionID            string                         `json:"session_id"`
	Name                 string                         `json:"name"`
	BrainProvider        string                         `json:"brain_provider,omitempty"`
	BrainModel           string                         `json:"brain_model,omitempty"`
	BrainHosted          bool                           `json:"brain_hosted,omitempty"`
	Status               string                         `json:"status"`
	Error                bool                           `json:"error"`
	Mic                  bool                           `json:"mic"`
	// Asleep is an assistant that sleeps until named being asleep: the
	// microphone is open and only the name is listened for.
	Asleep          bool `json:"asleep"`
	OutputAvailable bool `json:"output_available"`
	VoiceAvailable  bool `json:"voice_available"`
	// TalkButton is talk_down and talk_up working without a talk key here.
	// Up to 0.8.1 they ended the program, so a device looks for this first.
	TalkButton     bool                  `json:"talk_button"`
	Muted          bool                  `json:"muted"`
	Busy           bool                  `json:"busy"`
	Recording      string                `json:"recording"`
	Partial        string                `json:"partial"`
	Thinking       string                `json:"thinking"`
	Response       string                `json:"response"`
	InputLevel     float64               `json:"input_level"`
	OutputLevel    float64               `json:"output_level"`
	Turns          []DesktopTurn         `json:"turns"`
	Activity       []DesktopActivity     `json:"activity"`
	Workers        []pipeline.WorkerInfo `json:"workers"`
	WorkersEnabled bool                  `json:"workers_enabled"`
	Timers         []DesktopTimer        `json:"timers"`
	TimerDone      string                `json:"timer_done,omitempty"`
	Stopwatches    []DesktopStopwatch    `json:"stopwatches,omitempty"`
	Context        *DesktopContext       `json:"context,omitempty"`
	Todo           *DesktopTodo          `json:"todo,omitempty"`
}

type DesktopController struct {
	program *tea.Program
	done    chan error
}

func (d *DesktopController) Send(action DesktopAction) { d.program.Send(action) }
func (d *DesktopController) Wait() error               { return <-d.done }

type desktopTick struct{}
type desktopModel struct {
	outputActionBusy bool
	outputMessage    string
	outputError      bool
	app              App
	// rt is the one conversation a desktop controller is started with. An
	// agent has none of its own: it follows the app's, which changes when
	// the session or the model does.
	rt      *ConversationRuntime
	initial tea.Cmd
	publish func(DesktopState)
	last    time.Time
	// agent is set where the app outlives its windows; see agent.go.
	agent *agentWindow
}

// runtime is the conversation the app has now. nil is an agent between
// conversations.
func (m desktopModel) runtime() *ConversationRuntime {
	if m.app.runtime != nil {
		return m.app.runtime
	}
	return m.rt
}

func (m desktopModel) Init() tea.Cmd {
	if m.agent != nil {
		// Nothing is watching yet, and nothing runs on a timer until
		// something is.
		return m.initial
	}
	return tea.Batch(m.initial, desktopTimer())
}
func (m desktopModel) View() string { return "" }
func desktopTimer() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return desktopTick{} })
}

// StartDesktopController takes ownership of rt. Wait returns only after turns
// have received a bounded drain and Cleanup has run. publish must return
// promptly and never call Send synchronously. No terminal escape sequences or terminal reads are used.
func StartDesktopController(ctx context.Context, rt *ConversationRuntime, publish func(DesktopState)) *DesktopController {
	ctx, cancel := context.WithCancel(ctx)
	cfg := *rt.SessionCfg
	a := newApp(&cfg, nil, nil)
	a.screen = screenConversation
	a.runCtx, a.runCancel, a.wg = ctx, cancel, &sync.WaitGroup{}
	a.width, a.height = 100, 40
	a, _ = a.onWindowSize(tea.WindowSizeMsg{Width: 100, Height: 40})
	ready, initial := a.onRuntimeReady(runtimeReadyMsg{rt: rt})
	model := desktopModel{app: ready.(App), rt: rt, initial: initial, publish: publish}
	p := tea.NewProgram(model, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithoutSignalHandler())
	d := &DesktopController{program: p, done: make(chan error, 1)}
	go func() {
		final, err := p.Run()
		m, ok := final.(desktopModel)
		if !ok {
			m = model
		}
		_, _ = m.app.onQuit(quitMsg{})
		cancel()
		// Save before waiting on hardware or helper teardown, as the TUI does.
		rt.Persist()
		err = errors.Join(err, waitQuitHelpers(m.app, model.app, cancel))
		rt.Cleanup()
		d.done <- err
		close(d.done)
	}()
	go func() { <-ctx.Done(); p.Send(quitMsg{}) }()
	return d
}

func (m desktopModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// The desktop app has its own text field. A terminal window on an agent
	// types into the chat's.
	m.app.conversation.media.inputElsewhere = m.agent == nil || !m.agent.attached
	var cmd tea.Cmd
	rt := m.runtime()
	if handled, agentCmd := m.agentUpdate(msg); handled {
		cmd = agentCmd
	} else if action, ok := msg.(DesktopAction); ok && rt == nil && action.Kind != "quit" {
		// An agent between conversations: there is nothing to act on, and
		// the status already says what it is doing.
	} else if ok {
		c := &m.app.conversation
		switch action.Kind {
		case "audio_reset", "audio_capture_start", "audio_capture_stop":
			cmd = m.outputAction(action.Kind)
		case "attachment_add":
			cmd = c.importMedia(action.Paths, action.Image)
		case "attachment_paste":
			if paths, ok := chatmedia.Paths(action.Text); ok {
				cmd = c.importMedia(paths, nil)
			} else {
				c.commandError("Paste a local PNG, JPEG or GIF file path")
			}
		case "attachment_remove":
			c.removeMedia(action.Text)
		case "recording_replay", "recording_transcribe":
			parts := strings.Fields(action.Text)
			if len(parts) != 2 {
				c.commandError("Invalid recording identity")
				break
			}
			epoch, err := strconv.ParseUint(parts[1], 10, 64)
			if err != nil {
				c.commandError("Invalid recording epoch")
				break
			}
			kind := "replay"
			if action.Kind == "recording_transcribe" {
				kind = "transcribe"
			}
			cmd = c.requestRecording(kind, parts[0], epoch)
		case "text":
			c.input.SetValue(action.Text)
			cmd = c.handleSubmit()
		case "clear":
			// Asked from outside any window: what is being typed in one
			// is not part of it.
			draft := c.input.Value()
			c.input.SetValue("/clear")
			cmd = c.handleSubmit()
			c.input.SetValue(draft)
		case "mic":
			cmd = c.setInputMuted(!action.Enabled)
		case "audio":
			if c.outputMuted == action.Enabled {
				c.toggleOutputMuted()
			}
		case "talk_down":
			if m.app.screen == screenConversation {
				cmd = c.beginTalkTurn()
			}
		case "talk_up":
			cmd = c.endTalkTurn()
		case "interrupt":
			if c.turnCancel != nil {
				c.turnCancel()
			}
			rt.Pipeline.StopPlaybackFrom(pipeline.StopSource{Name: "desktop"})
		case "members":
			cmd = c.chooseMembers(desktopMemberIDs(action.Text))
		case "participation":
			cmd = c.runParticipationCommand(strings.Fields(action.Text))
		case "persona":
			if rt.SelectPersona == nil {
				c.setStatus("This provider does not support live persona selection", true)
			} else {
				cmd = c.enqueuePersonaSelection(action.Text)
				m.app.personas.message = "Preparing persona…"
			}
		case "manager":
			if c.reviewingRecording {
				c.commandError("Stop recording review before opening a manager")
				break
			}
			target := screenPersonas
			if action.Text == "settings" {
				// The native settings form edits app defaults (config get/set),
				// while the conversation retains its session binding. Capture
				// the settings baseline from that same editing scope.
				cfg, err := config.LoadRaw()
				if err != nil {
					c.setStatus(err.Error(), true)
					break
				}
				m.app.cfg = cfg
				target = screenSettings
			}
			if action.Text == "workers" {
				target = screenWorkers
			}
			next, nextCmd := m.app.onSwitchScreen(switchScreenMsg(target))
			m.app, cmd = next.(App), nextCmd
		case "return":
			cmd = m.backToConversation()
		case "settings_refresh":
			if m.app.screen == screenSettings {
				cfg, err := config.LoadRaw()
				if err != nil {
					m.app.settings.message = err.Error()
				} else {
					// A successful native config save updates the editing
					// snapshot without replacing the entry fingerprint.
					m.app.settings.closePreview()
					// The default player factory closes over the prior settings
					// model; recreate it for changed device/volume settings.
					m.app.settings.preview.newPreviewPlayer = nil
					m.app.cfg, m.app.settings.cfg = cfg, cfg
				}
			}
		case "enroll", "enroll_cancel", "enroll_remove", "preview", "preview_stop":
			if m.app.screen != screenSettings {
				c.setStatus("Open Settings first", true)
				break
			}
			s := &m.app.settings
			switch action.Kind {
			case "enroll":
				if strings.TrimSpace(action.Text) == "" {
					s.message = "Enter a name before recording"
					break
				}
				if !s.enroll.active {
					cmd = s.startEnroll(strings.TrimSpace(action.Text), action.Enabled)
				}
			case "enroll_cancel":
				s.cancelEnroll()
			case "enroll_remove":
				s.removeVoice(action.Text)
			case "preview":
				cmd = s.startSettingsPreview(tts.Voice{Name: action.Text})
			case "preview_stop":
				s.cancelPreview()
			}
		case "worker_reload":
			cfg, err := config.LoadRaw()
			if err != nil {
				c.setStatus(err.Error(), true)
				break
			}
			next, nextCmd := m.app.Update(workerSettingsSavedMsg{workers: cfg.VoiceWorkers})
			m.app, cmd = next.(App), nextCmd
		case "workers_enabled":
			if err := saveWorkersEnabled(m.app.cfg, action.Enabled, nil, rt.Pipeline.SetWorkersEnabled); err != nil {
				c.setStatus(err.Error(), true)
			}
		case "timer_cancel":
			cmd = c.runTimersCommand([]string{"cancel", action.Text})
		case "worker_stop":
			if err := rt.Pipeline.CancelWork(action.Text); err != nil {
				c.setStatus(err.Error(), true)
			}
		case "workers_stop":
			if err := rt.Pipeline.StopWorkers(); err != nil {
				c.setStatus(err.Error(), true)
			}
		case "quit":
			next, nextCmd := m.app.onLeave()
			m.app, cmd = next.(App), nextCmd
		default:
			c.setStatus(fmt.Sprintf("Unknown desktop action: %s", action.Kind), true)
		}
	} else if result, ok := msg.(desktopOutputResult); ok {
		m.outputActionBusy = false
		m.outputMessage, m.outputError = result.message, result.err != nil
		if result.err != nil {
			m.outputMessage = result.err.Error()
		}
	} else if _, ok := msg.(desktopTick); ok {
		if m.agent == nil || m.agent.watched() {
			cmd = desktopTimer()
		} else {
			m.agent.ticking = false
		}
	} else {
		next, nextCmd := m.app.Update(msg)
		m.app, cmd = next.(App), nextCmd
	}
	if m.agent != nil {
		cmd = tea.Batch(cmd, m.agentAfter())
		if !m.agent.watched() {
			return m, cmd
		}
	}
	if time.Since(m.last) >= 50*time.Millisecond {
		m.last = time.Now()
		if m.publish != nil && (m.agent == nil || m.agent.watchers > 0) {
			m.publish(m.state())
		}
	}
	return m, cmd
}

// backToConversation leaves whatever manager is showing for the chat.
func (m *desktopModel) backToConversation() tea.Cmd {
	if m.app.screen == screenSettings {
		if cfg, err := config.LoadRaw(); err == nil {
			m.app.cfg = cfg
		} else {
			m.app.conversation.setStatus(err.Error(), true)
		}
		next, cmd := m.app.onSettingsDone(settingsDoneMsg{})
		m.app = next.(App)
		return cmd
	}
	next, cmd := m.app.onSwitchScreen(switchScreenMsg(screenConversation))
	m.app = next.(App)
	return cmd
}

func (m desktopModel) state() DesktopState {
	c := m.app.conversation
	rt := m.runtime()
	if rt == nil {
		// Between conversations: one is being built, or saved ones are
		// being looked through.
		status := c.status
		if stage := c.startup.stage.Text(); c.startup.active && stage != "" {
			status = stage
		}
		return DesktopState{Name: c.agentName, Status: ansi.Strip(status), Error: c.statusErr, Busy: true, Starting: c.startup.desktop()}
	}
	status, statusErr := c.status, c.statusErr
	if warning := c.providerWarning(); warning != "" {
		status, statusErr = warning, true
	}
	state := DesktopState{SessionID: rt.SessionID, Name: c.agentName, Status: ansi.Strip(status), Error: statusErr, Mic: c.voiceEnabled, Asleep: c.asleep,
		VoiceAvailable: rt.Voice, TalkButton: rt.Voice, OutputAvailable: rt.Output, Muted: c.outputMuted || !rt.Output, Busy: c.turnState != turnIdle, Recording: c.recordMode(), Thinking: c.streamingThink,
		Response: c.streamingAgent, InputLevel: c.inputLevel, OutputLevel: c.outputLevel, Workers: rt.Pipeline.Workers(), WorkersEnabled: rt.Pipeline.WorkersEnabled()}
	m.outputState(&state)
	if since, ok := rt.Pipeline.VoiceLoading(); ok {
		state.VoiceLoadingSince = &since
	}
	if rt.SessionCfg != nil && rt.SessionCfg.GroupParticipationEnabled && rt.Participation != nil {
		settings := rt.Participation()
		state.Participation = &settings
	}
	if c.members != nil {
		ids := c.members.ids()
		state.Members = &DesktopMembers{Everyone: ids == nil, IDs: ids}
	}
	state.Timers, state.TimerDone = c.timerStrip.desktop(time.Now())
	state.Stopwatches, state.Context, state.Todo = c.timerStrip.desktopStopwatches(), c.desktopContext(), c.desktopTodo()
	state.BrainProvider, state.BrainModel = c.activeBrain()
	state.BrainHosted = state.BrainProvider != "" && c.brainHosted(state.BrainProvider)
	state.AudioMode, state.AudioControls, state.AudioTranscript = c.selection.AudioMode, c.selection.AudioControls, c.selection.AudioTranscript
	if rt.SessionCfg != nil {
		state.WorkDir, state.WorkDirSource = rt.SessionCfg.WorkDir, rt.SessionCfg.WorkDirSource
	}
	agentIndex := 0
	state.Attachments = desktopMediaRefs(c.media.draft)
	state.AttachmentBusy = c.media.importing || c.media.validating
	state.AttachmentError = c.media.err
	for _, turn := range c.plainTurns {
		out := DesktopTurn{Role: turn.role, Content: turn.text, Name: turn.speaker, Attachments: desktopMediaRefs(turn.attachments), Times: turn.times}
		if turn.input != nil && turn.input.Audio != nil {
			out.Recording = &DesktopRecording{ID: turn.input.ID, Epoch: turn.input.CaptureEpoch, Available: rt.Pipeline.RecordingAvailable(turn.input.ID, turn.input.CaptureEpoch)}
		}
		if turn.role == "assistant" {
			for agentIndex < len(c.items) {
				item := c.items[agentIndex]
				agentIndex++
				if item.kind == chatItemAgent && item.spoken == turn.text {
					out.Name = item.name
					out.Hosted = item.hosted
					out.Thinking = item.think
					break
				}
			}
		}
		state.Turns = append(state.Turns, out)
	}
	for _, item := range c.items {
		if item.notice != "" {
			state.Notices = append(state.Notices, item.notice)
		}
	}
	if len(state.Notices) > 20 {
		state.Notices = state.Notices[len(state.Notices)-20:]
	}
	state.WorkerThreads = desktopWorkerThreads(state.Workers)
	state.WorkResults = c.readableWorkResults()
	state.WorkResultImages = c.workResultImages()
	s := m.app.settings
	state.PersonaMessage = ansi.Strip(m.app.personas.message)
	state.SettingsMessage = ansi.Strip(s.message)
	state.Enrollment = DesktopEnrollment{Active: s.enroll.active, Name: s.enroll.name, Clip: s.enroll.clip, Seconds: s.enroll.elapsed.Seconds(), Processing: s.enroll.enrolling}
	for _, p := range s.enrolledProfiles {
		state.SpeakerNames = append(state.SpeakerNames, p.Name)
	}
	state.Activity = c.desktopActivity()
	return state
}

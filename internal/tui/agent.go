package tui

import (
	"context"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
)

// An assistant that is one long-lived agent runs the chat with no terminal
// of its own. Windows come and go: a terminal attaches, is sent the chat's
// drawn screen, and sends back key presses; anything else reads the state the
// desktop app reads and sends the actions it sends. The chat is the same one
// the terminal runs, built the same way, so leaving for another session or
// another model rebuilds the conversation inside the agent.

// Agent is the chat with no terminal. Set what it reports to before Run.
type Agent struct {
	// State receives snapshots while something is watching (WatchMsg). It
	// must return promptly and never call Send.
	State func(DesktopState)
	// Frame receives the chat's drawn screen each time it changes while a
	// window is attached. The same rules as State.
	Frame func(view string)
	// Raw receives bytes for the window's terminal that are not part of the
	// drawn screen: pictures, sent in the terminal's graphics protocol.
	// Only called for a window that said it takes them (AttachMsg.Graphics).
	// In order, and the same rules as State.
	Raw func([]byte)
	// Left is told when the person at the window asked to leave. The agent
	// has already let go of the window. It may call Send.
	Left func()
	// Elsewhere is set when the window is on another computer. Nil is an
	// agent that outlives its windows on this one.
	Elsewhere *Elsewhere

	mu      sync.Mutex
	program *tea.Program
	// Who is looking, kept here as well as in the running chat: Run ends
	// when a conversation cannot be built and is called again, and the
	// window that was open through that is still open.
	watchers WatchMsg
	window   *AttachMsg
	// session is the conversation last held, which a Run after a failed
	// build goes back to.
	session string
}

// AttachMsg puts a terminal window of this size on the chat. Profile is the
// window's colour support as a termenv profile number. There is one window:
// a second attach takes over the size and the colours.
type AttachMsg struct {
	Width, Height int
	Profile       int
	// Graphics says the window's terminal draws pictures (the Kitty
	// graphics protocol), with cells of this many pixels. Without it
	// pictures are drawn with half-block characters.
	Graphics              bool
	CellWidth, CellHeight int
}

// CellSizeMsg is the window's cells changing size in pixels: a font change.
// Send it before the tea.WindowSizeMsg it comes with.
type CellSizeMsg struct{ Width, Height int }

// DetachMsg takes the window away.
func DetachMsg() tea.Msg { return detachMsg{} }

// WatchMsg is how many clients are reading State. With none, and no window,
// the agent does no work on a timer.
type WatchMsg int

// ShutdownMsg ends the agent, as cancelling Run's context does.
func ShutdownMsg() tea.Msg { return shutdownMsg{} }

type detachMsg struct{ asked bool }

// agentStartedMsg has a chat that has just started ask who is looking.
type agentStartedMsg struct{}

// frameEvery is the least time between two drawings of the screen for a
// window.
const frameEvery = 30 * time.Millisecond

const (
	// The size the chat is laid out at before any window has attached.
	agentWidth, agentHeight = 100, 40
)

// Send hands the chat a message: a key press, a mouse event or a resize from
// the attached window, AttachMsg, DetachMsg, WatchMsg, or a DesktopAction.
// It is dropped when the agent is not running.
func (g *Agent) Send(msg tea.Msg) {
	g.mu.Lock()
	switch msg := msg.(type) {
	case WatchMsg:
		g.watchers = msg
	case AttachMsg:
		g.window = &msg
	case detachMsg:
		g.window = nil
	case tea.WindowSizeMsg:
		if g.window != nil {
			g.window.Width, g.window.Height = msg.Width, msg.Height
		}
	}
	p := g.program
	g.mu.Unlock()
	if p != nil {
		// In order: these are key presses.
		p.Send(msg)
	}
}

func (g *Agent) set(p *tea.Program) {
	g.mu.Lock()
	g.program = p
	g.mu.Unlock()
}

// looking is who is looking now, for a chat that has just started.
func (g *Agent) looking() (WatchMsg, *AttachMsg) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.window == nil {
		return g.watchers, nil
	}
	window := *g.window
	return g.watchers, &window
}

// Run is the chat until ctx ends or ShutdownMsg arrives, and the saving and
// teardown after it. A conversation that could not be built ends it with a
// *BuildError, for the caller to try again.
func (g *Agent) Run(ctx context.Context, cfg *config.Config, build RuntimeBuilder) error {
	_, err := runApp(cfg, build, nil, true, false, func(app App) (tea.Model, error) {
		if g.Elsewhere != nil {
			app.elsewhere = g.Elsewhere
			app = g.Elsewhere.apply(app)
		} else {
			app.leave = func() tea.Msg {
				g.mu.Lock()
				g.window = nil
				g.mu.Unlock()
				return detachMsg{asked: true}
			}
		}
		model := desktopModel{
			app: app, publish: g.State,
			agent: &agentWindow{frame: g.Frame, raw: g.Raw, left: g.Left, looking: g.looking, held: g.hold},
			initial: tea.Sequence(
				func() tea.Msg { return tea.WindowSizeMsg{Width: agentWidth, Height: agentHeight} },
				tea.Batch(
					func() tea.Msg { return startPipelineMsg{sessionID: g.held()} },
					app.meetingSweep,
					func() tea.Msg { return agentStartedMsg{} },
				),
			),
		}
		p := tea.NewProgram(model, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithoutSignalHandler(),
			tea.WithFilter(keepRunning))
		g.set(p)
		defer g.set(nil)
		// By message and not by context: the app makes itself a new run
		// context every time it rebuilds the conversation.
		stop := context.AfterFunc(ctx, func() { p.Send(shutdownMsg{}) })
		defer stop()
		final, err := p.Run()
		if g.Elsewhere != nil && g.Frame != nil {
			// Saving can take seconds, and the window shows the last screen
			// until it is told of the end.
			g.Frame("\n  Saving the conversation…\n")
		}
		// The app as it ended, which after a change of session is not the
		// one this started with: its conversation is the one to save.
		if m, ok := final.(desktopModel); ok {
			return m.app, err
		}
		return app, err
	})
	return err
}

// keepRunning is the last word on what ends an agent. Screens that end a
// terminal app by quitting it outright mean the person is done with the
// window; only the app's own shutdown stops the program. An agent that is one
// person's conversation ends when they are done with it.
func keepRunning(model tea.Model, msg tea.Msg) tea.Msg {
	if _, quit := msg.(tea.QuitMsg); !quit {
		return msg
	}
	if m, ok := model.(desktopModel); ok && !m.app.quitting && m.app.leave != nil {
		return detachMsg{asked: true}
	}
	return msg
}

// Working says whether there is something running that ending the agent would
// cut short: a reply, a job, or a conversation being built. One that does not
// answer is working.
func (g *Agent) Working(ctx context.Context) bool {
	g.mu.Lock()
	running := g.program != nil
	g.mu.Unlock()
	if !running {
		return false
	}
	answer := make(chan bool, 1)
	// Aside: Send waits for a chat that is busy.
	go g.Send(workingMsg{answer})
	select {
	case working := <-answer:
		return working
	case <-ctx.Done():
		return true
	}
}

type workingMsg struct{ answer chan<- bool }

func (m desktopModel) working() bool {
	c := m.app.conversation
	if m.app.returnToMenu || c.startup.active || c.compactStage != "" || c.turnState != turnIdle && !c.onlyListening() {
		return true
	}
	rt := m.runtime()
	return rt != nil && rt.Pipeline != nil && slices.ContainsFunc(rt.Pipeline.Workers(), func(w pipeline.WorkerInfo) bool {
		return w.State == "queued" || w.Active()
	})
}

// onlyListening is a voice turn in which nobody has said anything, with
// nothing waiting for it to end.
func (m conversationModel) onlyListening() bool {
	return m.turnState == turnVoiceListening && (m.canCancelVoice == nil || m.canCancelVoice.Load()) &&
		m.pendingText == "" && !m.pendingCompact && !m.pendingBackground && !m.hasCapturedInput()
}

func (g *Agent) hold(session string) {
	g.mu.Lock()
	g.session = session
	g.mu.Unlock()
}

// Session is the ID of the conversation the agent has, or had last.
func (g *Agent) Session() string { return g.held() }

func (g *Agent) held() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.session
}

// agentWindow is what an agent's headless model knows about who is looking.
// It is shared by every copy of the model, which Bubble Tea passes by value.
type agentWindow struct {
	frame func(string)
	raw   func([]byte)
	left  func()
	// cellW and cellH are the attached window's cell size in pixels, read
	// by the pictures drawn for it.
	cellW, cellH atomic.Int64
	// looking is who the Agent knows to be looking, which a chat started
	// again after a failed build has not been told.
	looking func() (WatchMsg, *AttachMsg)
	// held is told the conversation the agent has, each time it changes.
	held func(session string)

	attached bool
	watchers int
	ticking  bool
	lastView string
	// drawn is when the screen was last drawn for the window. It is drawn
	// at most once a frame, however many messages arrive; the timer draws
	// what the last of them left.
	drawn time.Time
	// session is the conversation last held, and restore says a window was
	// closed and the agent has yet to make sure there is a conversation to
	// come back to.
	session string
	restore bool
}

func (w *agentWindow) watched() bool { return w.attached || w.watchers > 0 }

// tick starts the timer that keeps state and the screen fresh, if something
// is watching and it is not already running.
func (w *agentWindow) tick() tea.Cmd {
	if w.ticking || !w.watched() {
		return nil
	}
	w.ticking = true
	return desktopTimer()
}

// agentUpdate takes the messages that are about the agent's windows and not
// about the chat.
func (m *desktopModel) agentUpdate(msg tea.Msg) (handled bool, cmd tea.Cmd) {
	w := m.agent
	if w == nil {
		return false, nil
	}
	switch msg := msg.(type) {
	case workingMsg:
		msg.answer <- m.working()
		return true, nil
	case agentStartedMsg:
		watchers, window := w.looking()
		w.watchers = max(int(watchers), 0)
		if window != nil {
			return m.agentUpdate(*window)
		}
		return true, w.tick()
	case CellSizeMsg:
		w.cellW.Store(int64(msg.Width))
		w.cellH.Store(int64(msg.Height))
		return true, nil
	case AttachMsg:
		w.attached, w.lastView, w.restore = true, "", false
		m.windowPictures(msg)
		// Colour is one setting for the process: the last window wins.
		lipgloss.SetHasDarkBackground(true)
		lipgloss.SetColorProfile(termenv.Profile(msg.Profile))
		next, resize := m.app.Update(tea.WindowSizeMsg{Width: msg.Width, Height: msg.Height})
		m.app = next.(App)
		return true, tea.Batch(resize, w.tick())
	case detachMsg:
		var told tea.Cmd
		if w.attached && msg.asked && w.left != nil {
			// From a command: Left may send, and nothing is read while
			// this update runs.
			left := w.left
			told = func() tea.Msg { left(); return nil }
		}
		w.attached, w.restore = false, true
		m.windowPictures(AttachMsg{})
		return true, told
	case WatchMsg:
		w.watchers = max(int(msg), 0)
		if !w.watched() {
			// The last client may have left the chat on Settings or the
			// saved sessions, as a window can.
			w.restore = true
		}
		return true, w.tick()
	}
	return false, nil
}

// windowPictures has pictures drawn for the window that has just attached:
// in its terminal's graphics protocol if it takes one, and with half-blocks
// if not, or with no window. Each window starts with nothing sent to it: it
// is another terminal, or the same one after its pictures were freed.
func (m *desktopModel) windowPictures(window AttachMsg) {
	w := m.agent
	var graphics *mediaGraphics
	if window.Graphics && w.raw != nil {
		w.cellW.Store(int64(window.CellWidth))
		w.cellH.Store(int64(window.CellHeight))
		graphics = newMediaGraphics(writerFunc(w.raw), func() (int, int) {
			return int(w.cellW.Load()), int(w.cellH.Load())
		})
		graphics.measure()
	}
	m.app.conversation.media.placed = nil
	m.app.conversation.adoptGraphics(graphics)
	m.app.workers.media.placed = nil
	m.app.workers.adoptGraphics(graphics)
	m.app.host.adoptGraphics(graphics)
}

// writerFunc sends what is written to a window. A copy: the caller's buffer
// is its own again when Write returns, and the bytes are sent later.
type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) {
	f(append([]byte(nil), p...))
	return len(p), nil
}

// agentAfter runs after every update. With no window, an agent must not be
// left without a conversation: a window closed on the saved sessions, or on
// Settings with the microphone held, would leave an assistant that is not
// listening. It also sends the window its screen.
func (m *desktopModel) agentAfter() tea.Cmd {
	w, a := m.agent, m.app
	if a.runtime != nil && a.runtime.SessionID != w.session {
		w.session = a.runtime.SessionID
		if w.held != nil {
			w.held(w.session)
		}
	}
	var cmd tea.Cmd
	if a.leave == nil {
		// The window comes back to the screen it was on.
		w.restore = false
	}
	if w.restore && !w.attached && !a.quitting && !a.returnToMenu {
		// Tried once for each window that closes: a conversation that
		// cannot be built must not be built again and again.
		w.restore = false
		switch {
		case a.screen == screenConversation:
			// There already, or being built.
		case a.runtime != nil:
			cmd = m.backToConversation()
		default:
			next, start := a.Update(startPipelineMsg{sessionID: w.session})
			m.app, cmd = next.(App), start
		}
	}
	if w.attached && w.frame != nil && time.Since(w.drawn) >= frameEvery {
		w.drawn = time.Now()
		if view := m.app.View(); view != w.lastView {
			w.lastView = view
			w.frame(view)
		}
	}
	return cmd
}

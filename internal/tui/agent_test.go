package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// agentRun is an agent running on conversations that are only counted.
type agentRun struct {
	t     *testing.T
	agent *Agent
	stop  context.CancelFunc
	done  chan error

	mu       sync.Mutex
	built    []string // the session each build was asked for
	cleaned  []string // the session of each conversation torn down
	saved    []string
	state    DesktopState
	frames   int
	lastView string
	left     int
	fail     error
}

func startAgent(t *testing.T, fail error) *agentRun {
	t.Helper()
	config.SetConfigDirForTest(t, t.TempDir())
	r := &agentRun{t: t, done: make(chan error, 1), fail: fail}
	r.agent = &Agent{
		State: func(s DesktopState) { r.mu.Lock(); r.state = s; r.mu.Unlock() },
		Frame: func(view string) { r.mu.Lock(); r.frames++; r.lastView = view; r.mu.Unlock() },
		Left:  func() { r.mu.Lock(); r.left++; r.mu.Unlock() },
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	go func() { r.done <- r.agent.Run(ctx, &config.Config{}, r.build) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.done:
		case <-time.After(5 * time.Second):
		}
	})
	return r
}

func (r *agentRun) build(_ context.Context, _ BuildProgress, sessionID, _ string) (*ConversationRuntime, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return nil, r.fail
	}
	r.built = append(r.built, sessionID)
	if sessionID == "" {
		sessionID = fmt.Sprintf("new-%d", len(r.built))
	}
	rt := fakeRuntime()
	rt.SessionID, rt.SessionCfg = sessionID, &config.Config{}
	rt.Persist = func() { r.mu.Lock(); r.saved = append(r.saved, sessionID); r.mu.Unlock() }
	rt.Cleanup = func() { r.mu.Lock(); r.cleaned = append(r.cleaned, sessionID); r.mu.Unlock() }
	return rt, nil
}

// until waits for what is true of the run, sending the agent something to
// publish state on while it waits.
func (r *agentRun) until(what string, ok func() bool) {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		got := ok()
		r.mu.Unlock()
		if got {
			return
		}
		select {
		case err := <-r.done:
			r.done <- err
			r.t.Fatalf("the agent stopped (%v) waiting for: %s", err, what)
		case <-time.After(10 * time.Millisecond):
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t.Fatalf("never: %s (built %q, cleaned %q, state session %q)", what, r.built, r.cleaned, r.state.SessionID)
}

func (r *agentRun) end() error {
	r.t.Helper()
	r.stop()
	select {
	case err := <-r.done:
		r.done <- err
		return err
	case <-time.After(5 * time.Second):
		r.t.Fatal("the agent did not stop")
		return nil
	}
}

// Leaving for another model rebuilds the conversation inside the agent. It
// is the same session, the agent is still there, and what is saved at the
// end is the conversation it has then.
func TestAgentOutlivesARebuildOfItsConversation(t *testing.T) {
	r := startAgent(t, nil)
	r.agent.Send(WatchMsg(1))
	r.until("the first conversation", func() bool { return r.state.SessionID == "new-1" })

	r.agent.Send(returnToMenuMsg{restart: true})
	r.until("the conversation built again on its session", func() bool {
		return len(r.built) == 2 && r.built[1] == "new-1" && len(r.cleaned) == 1 && r.state.SessionID == "new-1" && !r.state.Busy
	})

	// The person asking to go still only closes the window, after a rebuild
	// that made the app anew.
	r.agent.Send(AttachMsg{Width: 80, Height: 24})
	r.until("a drawn screen", func() bool { return r.frames > 0 && r.lastView != "" })
	r.agent.Send(quitMsg{})
	r.until("the window let go", func() bool { return r.left == 1 })
	r.agent.Send(AttachMsg{Width: 90, Height: 30})
	r.until("a window again", func() bool { return r.frames > 1 })
	r.agent.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
	r.until("the window let go by ctrl+c", func() bool { return r.left == 2 })

	// A screen that quits the program outright closes the window too.
	r.agent.Send(AttachMsg{Width: 90, Height: 30})
	r.agent.Send(tea.QuitMsg{})
	r.until("the window let go by a screen quitting", func() bool { return r.left == 3 })
	r.agent.Send(AttachMsg{Width: 90, Height: 30})
	r.agent.Send(tea.WindowSizeMsg{Width: 70, Height: 20})
	r.until("the chat still drawing", func() bool { return r.frames > 2 })

	if err := r.end(); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.Join(r.cleaned, ",") != "new-1,new-1" || len(r.saved) < 2 {
		t.Fatalf("at the end: cleaned %q, saved %q", r.cleaned, r.saved)
	}
}

// A window closed on the list of saved conversations must not leave an
// assistant with no conversation: it is not listening then.
func TestAgentTakesItsConversationBackWhenTheWindowClosesOnTheSessions(t *testing.T) {
	r := startAgent(t, nil)
	r.agent.Send(WatchMsg(1))
	r.until("the first conversation", func() bool { return r.state.SessionID == "new-1" })
	r.agent.Send(AttachMsg{Width: 80, Height: 24})

	r.agent.Send(returnToMenuMsg{sessions: true})
	r.until("the conversation saved and put away", func() bool { return len(r.cleaned) == 1 && r.state.SessionID == "" })
	r.mu.Lock()
	if len(r.built) != 1 {
		t.Fatalf("built %q with the window still on the sessions", r.built)
	}
	r.mu.Unlock()

	r.agent.Send(DetachMsg())
	r.until("the conversation that was left, back", func() bool {
		return len(r.built) == 2 && r.built[1] == "new-1" && r.state.SessionID == "new-1"
	})
	if err := r.end(); err != nil {
		t.Fatal(err)
	}
}

// With nothing watching there is no state to make and no screen to draw.
func TestAgentDoesNoWatchingWorkUnwatched(t *testing.T) {
	r := startAgent(t, nil)
	r.until("the first conversation", func() bool { return len(r.built) == 1 })
	time.Sleep(300 * time.Millisecond)
	r.mu.Lock()
	if r.frames != 0 || r.state.SessionID != "" {
		t.Fatalf("unwatched: %d frames, state %+v", r.frames, r.state)
	}
	r.mu.Unlock()
	r.agent.Send(WatchMsg(1))
	r.until("state once watched", func() bool { return r.state.SessionID == "new-1" })
}

// A conversation that cannot be built ends the run in a way the caller can
// tell from any other ending, to try again.
func TestAgentSaysItsConversationCouldNotBeBuilt(t *testing.T) {
	want := errors.New("model is not there")
	r := startAgent(t, want)
	select {
	case err := <-r.done:
		r.done <- err
		var failed *BuildError
		if !errors.As(err, &failed) || !errors.Is(err, want) {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the agent kept running with no conversation")
	}
}

// A rebuild that fails ends the run, and the run after it goes back to the
// conversation that was being held, at the size the window has now.
func TestAgentGoesBackToItsConversationAfterAFailedRebuild(t *testing.T) {
	r := startAgent(t, nil)
	r.agent.Send(WatchMsg(1))
	r.agent.Send(AttachMsg{Width: 80, Height: 24})
	r.agent.Send(tea.WindowSizeMsg{Width: 61, Height: 19})
	r.until("the first conversation", func() bool { return r.state.SessionID == "new-1" })

	r.mu.Lock()
	r.fail = errors.New("model is not there")
	r.mu.Unlock()
	r.agent.Send(returnToMenuMsg{restart: true})
	var failed *BuildError
	select {
	case err := <-r.done:
		if !errors.As(err, &failed) {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a failed rebuild did not end the run")
	}

	r.mu.Lock()
	r.fail, r.frames = nil, 0
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	go func() { r.done <- r.agent.Run(ctx, &config.Config{}, r.build) }()
	r.until("the same conversation, with the window still on it", func() bool {
		return len(r.built) == 2 && r.built[1] == "new-1" && r.frames > 0 && r.state.SessionID == "new-1"
	})
	if window := r.agent.window; window == nil || window.Width != 61 || window.Height != 19 {
		t.Fatalf("window kept as %+v", window)
	}
	if err := r.end(); err != nil {
		t.Fatal(err)
	}
}

// A client that reads state and is not a terminal can leave the chat on the
// saved sessions as a window can.
func TestAgentTakesItsConversationBackWhenTheLastClientGoes(t *testing.T) {
	r := startAgent(t, nil)
	r.agent.Send(WatchMsg(1))
	r.until("the first conversation", func() bool { return r.state.SessionID == "new-1" })
	r.agent.Send(returnToMenuMsg{sessions: true})
	r.until("the conversation put away", func() bool { return len(r.cleaned) == 1 })
	r.agent.Send(WatchMsg(0))
	r.until("the conversation back", func() bool { return len(r.built) == 2 && r.built[1] == "new-1" })
}

// With nobody at a chooser, a persona that cannot be bound ends the run like
// any conversation that cannot be built.
func TestAgentCannotBePutOnAChooserNobodySees(t *testing.T) {
	r := startAgent(t, PersonaBindingError{Err: errors.New("persona nora is gone")})
	select {
	case err := <-r.done:
		r.done <- err
		var failed *BuildError
		if !errors.As(err, &failed) {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the agent sat on a chooser")
	}
}

// A window whose terminal draws pictures gets them in its graphics protocol,
// sized to its cells. One that does not, and an agent with no window, get
// half-blocks. Each window starts with nothing sent to it.
func TestAWindowGetsPicturesTheWayItsTerminalDrawsThem(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	var sent [][]byte
	m := desktopModel{app: NewApp(&config.Config{}), agent: &agentWindow{raw: func(b []byte) { sent = append(sent, b) }}}

	m.agentUpdate(AttachMsg{Width: 80, Height: 24})
	if m.app.conversation.graphics != nil {
		t.Fatal("pictures in a graphics protocol for a terminal that has none")
	}

	m.agentUpdate(AttachMsg{Width: 80, Height: 24, Graphics: true, CellWidth: 10, CellHeight: 20})
	first := m.app.conversation.graphics
	if first == nil || m.app.workers.graphics != first {
		t.Fatal("a terminal that draws pictures was not given them")
	}
	ref := chatmedia.Ref{ID: "a", Width: 1000, Height: 1000, Frames: 1}
	if box := first.box(ref, 40, 20); box.cols != 40 || box.rows != 20 {
		t.Fatalf("at 10x20 cells: %+v", box)
	}
	m.agentUpdate(CellSizeMsg{Width: 20, Height: 40})
	first.measure()
	if box := first.box(ref, 80, 40); box.cols != 50 || box.rows != 25 {
		t.Fatalf("at 20x40 cells: %+v", box)
	}
	if _, err := first.out.Write([]byte("picture")); err != nil || len(sent) != 1 || string(sent[0]) != "picture" {
		t.Fatalf("sent %q, %v", sent, err)
	}

	// Another window is another terminal: nothing has been sent to it.
	m.app.conversation.media.placed = map[mediaBox]int{{id: "a"}: 7}
	m.agentUpdate(AttachMsg{Width: 80, Height: 24, Graphics: true, CellWidth: 10, CellHeight: 20})
	if second := m.app.conversation.graphics; second == nil || second == first || m.app.conversation.media.placed != nil {
		t.Fatal("a new window kept what was sent to the last one")
	}

	m.agentUpdate(detachMsg{})
	if m.app.conversation.graphics != nil || m.app.workers.graphics != nil {
		t.Fatal("pictures still drawn for a window that has gone")
	}
}

// Listening goes on for as long as a hands-free conversation is open, so by
// itself it must not keep one that everybody has left.
func TestListeningIsNotWorking(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*conversationModel)
		want   bool
	}{
		"listening":               {func(*conversationModel) {}, false},
		"what was said is known":  {func(c *conversationModel) { c.canCancelVoice.Store(false) }, true},
		"a typed message waits":   {func(c *conversationModel) { c.pendingText = "next" }, true},
		"compacting waits":        {func(c *conversationModel) { c.pendingCompact = true }, true},
		"a job's result waits":    {func(c *conversationModel) { c.pendingBackground = true }, true},
		"replying":                {func(c *conversationModel) { c.turnState = turnVoiceResponding }, true},
		"stopping for a message":  {func(c *conversationModel) { c.turnState = turnVoiceCanceling }, true},
		"answering typed message": {func(c *conversationModel) { c.turnState = turnTextRunning }, true},
	} {
		t.Run(name, func(t *testing.T) {
			c := newConversation("Obey")
			c.turnState = turnVoiceListening
			c.canCancelVoice = new(atomic.Bool)
			c.canCancelVoice.Store(true)
			tc.change(&c)
			if got := (desktopModel{app: App{conversation: c}, rt: fakeRuntime()}).working(); got != tc.want {
				t.Errorf("working = %v, want %v", got, tc.want)
			}
		})
	}
}

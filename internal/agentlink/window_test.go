package agentlink

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/tui"
)

// screen is what a window drew, all of it.
type screen struct {
	mu   sync.Mutex
	text strings.Builder
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.Write(p)
}

func (s *screen) shows(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Contains(s.text.String(), text)
}

func (s *screen) clear() {
	s.mu.Lock()
	s.text.Reset()
	s.mu.Unlock()
}

// network joins windows to the served agent over connections that are not
// sockets, and can be cut.
type network struct {
	mu    sync.Mutex
	down  error
	open  []io.Closer
	dials int
}

func (n *network) dial(ctx context.Context) (*Conn, error) {
	n.mu.Lock()
	n.dials++
	down := n.down
	n.mu.Unlock()
	if down != nil {
		return nil, down
	}
	agent, err := DialSocket(ctx, SocketPath("nora"))
	if err != nil {
		return nil, err
	}
	near, far := net.Pipe()
	go func() { _, _ = io.Copy(far, agent); _ = far.Close() }()
	go func() { _, _ = io.Copy(agent, far); _ = agent.Close() }()
	n.mu.Lock()
	n.open = append(n.open, near)
	n.mu.Unlock()
	return Open(ctx, near)
}

func (n *network) cut(why error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.down = why
	for _, conn := range n.open {
		_ = conn.Close()
	}
	n.open = nil
}

func (n *network) mend() {
	n.mu.Lock()
	n.down = nil
	n.mu.Unlock()
}

type ran struct {
	closed Closed
	err    error
}

// windowed runs a window on another computer's agent, with keys typed
// through what it returns.
func windowed(t *testing.T, chat *heard, net *network) (*screen, io.Writer, <-chan ran) {
	t.Helper()
	keys, typing := io.Pipe()
	t.Cleanup(func() { _ = typing.Close() })
	drawn := &screen{}
	done := make(chan ran, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		closed, err := Window{Elsewhere: "desk", Dial: net.dial}.Run(ctx, tea.WithInput(keys), tea.WithOutput(drawn), sized(90, 24))
		done <- ran{closed, err}
	}()
	_, _ = io.WriteString(typing, "\x1b[I")
	until(t, "the window attached", func() bool { _, ok := last[tui.AttachMsg](chat); return ok })
	return drawn, typing, done
}

// sized gives a program with no terminal a size, when its input says the
// terminal has the focus.
func sized(w, h int) tea.ProgramOption {
	return tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
		if _, ok := msg.(tea.FocusMsg); ok {
			return tea.WindowSizeMsg{Width: w, Height: h}
		}
		return msg
	})
}

func ended(t *testing.T, done <-chan ran) ran {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(patience(t)):
		t.Fatal("the window did not close")
		return ran{}
	}
}

func TestAWindowComesBackAfterALostConnection(t *testing.T) {
	server, chat := serving(t)
	net := &network{}
	drawn, typing, done := windowed(t, chat, net)
	server.Frame("first screen")
	until(t, "the first screen", func() bool { return drawn.shows("first screen") })

	net.cut(errors.New("no route"))
	until(t, "the window says so", func() bool { return drawn.shows("Reconnecting to desk") })
	// A key typed at nothing is not kept for later: the person cannot see
	// what it would do.
	_, _ = io.WriteString(typing, "z")
	time.Sleep(50 * time.Millisecond)
	drawn.clear()
	net.mend()
	until(t, "attached again", func() bool {
		chat.mu.Lock()
		defer chat.mu.Unlock()
		n := 0
		for _, msg := range chat.msgs {
			if _, ok := msg.(tui.AttachMsg); ok {
				n++
			}
		}
		return n == 2
	})
	server.Frame("second screen")
	until(t, "the second screen", func() bool { return drawn.shows("second screen") })
	_, _ = io.WriteString(typing, "a")
	until(t, "a key", func() bool { _, ok := last[tea.KeyMsg](chat); return ok })
	if chat.has(func(msg tea.Msg) bool { key, ok := msg.(tea.KeyMsg); return ok && key.String() == "z" }) {
		t.Error("a key typed while there was no connection arrived")
	}

	server.End(Ended{Why: "why", Saved: "id"})
	if r := ended(t, done); r.err != nil || r.closed != (Closed{How: Over, Ended: Ended{Why: "why", Saved: "id"}}) {
		t.Errorf("closed %+v, %v", r.closed, r.err)
	}
}

func TestAWindowStopsWhenItIsNoUse(t *testing.T) {
	_, chat := serving(t)
	net := &network{}
	_, _, done := windowed(t, chat, net)
	refused := errors.New("not let in")
	net.cut(&Final{Err: refused})
	if r := ended(t, done); !errors.Is(r.err, refused) {
		t.Errorf("closed %+v, %v", r.closed, r.err)
	}
}

func TestAWindowClosesWithoutTheAgent(t *testing.T) {
	_, chat := serving(t)
	net := &network{}
	drawn, typing, done := windowed(t, chat, net)
	net.cut(errors.New("no route"))
	until(t, "the window says so", func() bool { return drawn.shows("Reconnecting to desk") })
	_, _ = io.WriteString(typing, "\x1c")
	if r := ended(t, done); r.err != nil || r.closed.How != Left {
		t.Errorf("closed %+v, %v", r.closed, r.err)
	}
}

// Everything the chat does to a desktop reaches the window's, and a line of a
// large picture arrives whole.
func TestCopiesAndBellsReachTheWindow(t *testing.T) {
	server, chat := serving(t)
	conn := dial(t)
	_ = conn.Send(Request{Method: MethodAttach, Protocol: Protocol, W: 80, H: 24})
	until(t, "attached", func() bool { _, ok := last[tui.AttachMsg](chat); return ok })
	picture := make([]byte, 5<<20)
	picture[len(picture)-1] = 7
	server.Copy(tui.Copied{Image: picture, Format: "png"})
	server.Bell()
	var got tui.Copied
	if err := json.Unmarshal(next(t, conn, EventCopy).Data, &got); err != nil || len(got.Image) != len(picture) || got.Image[len(picture)-1] != 7 || got.Format != "png" {
		t.Fatalf("copied %d bytes of %s, %v", len(got.Image), got.Format, err)
	}
	next(t, conn, EventBell)
}

func TestAWindowThatComesLateIsToldOfTheEnd(t *testing.T) {
	server, _ := serving(t)
	server.End(Ended{Why: "that model is not installed"})
	if server.Told() {
		t.Error("told with nobody there")
	}
	conn := dial(t)
	_ = conn.Send(Request{Method: MethodAttach, Protocol: Protocol, W: 80, H: 24})
	var how Ended
	if err := json.Unmarshal(next(t, conn, EventLeft).Data, &how); err != nil || how.Why != "that model is not installed" {
		t.Errorf("ended %+v, %v", how, err)
	}
	until(t, "told", server.Told)
}

func TestConversationSocketsFit(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/tmp/"+strings.Repeat("long", 40))
	path := ConversationSocket("0123456789ab")
	if len(path) > 100 || path == ConversationSocket("ba9876543210") {
		t.Errorf("socket %q", path)
	}
}

// An attempt that a dying network has swallowed neither fails nor succeeds.
// The ones after it do not wait for it, and it is dropped when one succeeds.
func TestAStuckAttemptHoldsNothingUp(t *testing.T) {
	serving(t)
	var mu sync.Mutex
	dials, dropped := 0, make(chan struct{})
	window := Window{Elsewhere: "desk", Dial: func(ctx context.Context) (*Conn, error) {
		mu.Lock()
		dials++
		n := dials
		mu.Unlock()
		if n == 1 {
			<-ctx.Done()
			close(dropped)
			return nil, ctx.Err()
		}
		return Dial(ctx, "nora")
	}}
	began := time.Now()
	conn, err := Redial(t.Context(), window.Dial)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if took := time.Since(began); took > dialPatience/2 {
		t.Errorf("took %s", took)
	}
	select {
	case <-dropped:
	case <-time.After(patience(t)):
		t.Error("the stuck attempt is still going")
	}
}

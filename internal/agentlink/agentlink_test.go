package agentlink

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/tui"
)

// heard is a chat that only keeps what it was sent.
type heard struct {
	mu   sync.Mutex
	msgs []tea.Msg
}

func (h *heard) Send(msg tea.Msg) {
	h.mu.Lock()
	h.msgs = append(h.msgs, msg)
	h.mu.Unlock()
}

func (h *heard) has(match func(tea.Msg) bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, msg := range h.msgs {
		if match(msg) {
			return true
		}
	}
	return false
}

// last is the newest message of msg's type.
func last[T tea.Msg](h *heard) (found T, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, msg := range h.msgs {
		if typed, is := msg.(T); is {
			found, ok = typed, true
		}
	}
	return found, ok
}

// patience is how long a test waits for something that should happen: as
// long as the test run allows. A shorter wait of its own makes a test fail
// on a busy machine with nothing wrong, and that is a bad test.
func patience(t *testing.T) time.Duration {
	t.Helper()
	if end, ok := t.Deadline(); ok {
		return time.Until(end) - 10*time.Second
	}
	return time.Hour
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(patience(t)); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

// serving is an agent's socket in a directory short enough for one.
func serving(t *testing.T) (*Server, *heard) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "al")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	chat := &heard{}
	server, err := Listen(context.Background(), "nora", "Nora", chat)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	return server, chat
}

func dial(t *testing.T) *Conn {
	t.Helper()
	conn, err := Dial(context.Background(), "nora")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func next(t *testing.T, conn *Conn, kind string) Event {
	t.Helper()
	got := make(chan Event, 1)
	go func() {
		for {
			e, ok := conn.Next()
			if !ok || e.Event == kind {
				got <- e
				return
			}
		}
	}()
	select {
	case e := <-got:
		if e.Event != kind {
			t.Fatalf("the connection ended before a %q", kind)
		}
		return e
	case <-time.After(patience(t)):
		t.Fatalf("no %q", kind)
		return Event{}
	}
}

func TestOneAgentForAProduct(t *testing.T) {
	server, _ := serving(t)
	if !Running("nora") {
		t.Fatal("a listening agent is not running")
	}
	if _, err := Listen(context.Background(), "nora", "Nora", &heard{}); !errors.Is(err, ErrTaken) {
		t.Fatalf("a second agent: %v", err)
	}
	if conn := dial(t); conn.Hello.Name != "Nora" || conn.Hello.Protocol != Protocol || conn.Hello.PID != os.Getpid() {
		t.Fatalf("hello = %+v", conn.Hello)
	}
	server.Close()
	if Running("nora") {
		t.Fatal("a closed agent still answers")
	}
	if _, err := Dial(context.Background(), "nora"); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("dialling nobody: %v", err)
	}
}

// A socket file left by an agent that died is not an agent.
func TestAStaleSocketIsReplaced(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "al")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if err := os.MkdirAll(dir+"/nora", 0o700); err != nil {
		t.Fatal(err)
	}
	dead, err := net.ListenUnix("unix", &net.UnixAddr{Name: SocketPath("nora"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	dead.SetUnlinkOnClose(false)
	_ = dead.Close()
	server, err := Listen(context.Background(), "nora", "Nora", &heard{})
	if err != nil {
		t.Fatal(err)
	}
	server.Close()
}

// A terminal is sent the screen and nothing else; a watcher the state and
// nothing else. The chat is told who is there, and who has gone.
func TestWindowsAndWatchers(t *testing.T) {
	server, chat := serving(t)
	server.State(tui.DesktopState{SessionID: "before"})

	terminal, watcher := dial(t), dial(t)
	if err := terminal.Send(Request{Method: MethodAttach, Protocol: Protocol, W: 80, H: 24, Profile: 1}); err != nil {
		t.Fatal(err)
	}
	if err := watcher.Send(Request{Method: MethodWatch, Protocol: Protocol}); err != nil {
		t.Fatal(err)
	}
	until(t, "the chat told of the window and the watcher", func() bool {
		window, attached := last[tui.AttachMsg](chat)
		watching, counted := last[tui.WatchMsg](chat)
		return attached && window == tui.AttachMsg{Width: 80, Height: 24, Profile: 1} && counted && watching == 1
	})

	// Someone who starts watching is told how things stand at once.
	var state tui.DesktopState
	if err := json.Unmarshal(next(t, watcher, EventState).Data, &state); err != nil || state.SessionID != "before" {
		t.Fatalf("first state = %+v, %v", state, err)
	}

	server.Frame("screen")
	var view string
	if err := json.Unmarshal(next(t, terminal, EventFrame).Data, &view); err != nil || view != "screen" {
		t.Fatalf("frame = %q, %v", view, err)
	}

	key := tea.Key{Type: tea.KeyRunes, Runes: []rune("h")}
	_ = terminal.Send(Request{Method: MethodKey, Key: &key})
	_ = terminal.Send(Request{Method: MethodSize, W: 60, H: 20})
	_ = watcher.Send(Request{Method: "text", Text: "hello"})
	until(t, "the key, the size and the action", func() bool {
		typed, isKey := last[tea.KeyMsg](chat)
		size, isSize := last[tea.WindowSizeMsg](chat)
		action, isAction := last[tui.DesktopAction](chat)
		return isKey && typed.String() == "h" && isSize && size.Width == 60 && isAction && action.Kind == "text" && action.Text == "hello"
	})

	_ = watcher.Close()
	until(t, "nobody watching", func() bool { n, ok := last[tui.WatchMsg](chat); return ok && n == 0 })
	if chat.has(func(msg tea.Msg) bool { return msg == tui.DetachMsg() }) {
		t.Fatal("a watcher going took the window away")
	}
	_ = terminal.Close()
	until(t, "the window taken away", func() bool {
		return chat.has(func(msg tea.Msg) bool { return msg == tui.DetachMsg() })
	})
}

// The person asking to leave closes every window, and the windows are told.
func TestLeftReachesTheWindow(t *testing.T) {
	server, chat := serving(t)
	terminal := dial(t)
	_ = terminal.Send(Request{Method: MethodAttach, Protocol: Protocol, W: 80, H: 24})
	until(t, "attached", func() bool { _, ok := last[tui.AttachMsg](chat); return ok })
	server.Left()
	next(t, terminal, EventLeft)
	server.Frame("after")
	_ = terminal.Send(Request{Method: MethodFocus})
	until(t, "the connection still read", func() bool { _, ok := last[tea.FocusMsg](chat); return ok })
}

// A window that does not read is given the newest screen when it does, not
// every screen drawn meanwhile, and the agent never waits for it.
func TestASlowWindowGetsTheNewestScreen(t *testing.T) {
	server, chat := serving(t)
	terminal := dial(t)
	_ = terminal.Send(Request{Method: MethodAttach, Protocol: Protocol, W: 80, H: 24})
	until(t, "attached", func() bool { _, ok := last[tui.AttachMsg](chat); return ok })

	// Far more than a socket holds: drawing that waited on the window
	// would stop here, with nothing reading, for as long as the test runs.
	const screens = 60
	big := strings.Repeat("x", 64<<10)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < screens; i++ {
			server.Frame(big)
		}
		server.Frame("newest")
	}()
	select {
	case <-done:
	case <-time.After(patience(t)):
		t.Fatal("drawing waited on a window that was not reading")
	}
	frames := 0
	for {
		var view string
		if err := json.Unmarshal(next(t, terminal, EventFrame).Data, &view); err != nil {
			t.Fatal(err)
		}
		frames++
		if view == "newest" {
			break
		}
	}
	// How many it was sent depends on what the socket held. All of them
	// would mean none was dropped.
	if frames > screens {
		t.Fatalf("%d screens sent to a window that was not reading", frames)
	}
}

// An agent started by another version says so and stops.
func TestAnotherProtocolIsRefused(t *testing.T) {
	_, chat := serving(t)
	conn := dial(t)
	_ = conn.Send(Request{Method: MethodAttach, Protocol: Protocol + 1, W: 80, H: 24})
	next(t, conn, EventError)
	if _, ok := conn.Next(); ok {
		t.Fatal("the connection stayed open")
	}
	if _, attached := last[tui.AttachMsg](chat); attached {
		t.Fatal("a window on another protocol was attached")
	}
}

// The socket's directory must be this user's alone: it carries key presses
// and the conversation.
func TestADirectoryOpenToOthersIsRefused(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "al")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if err := os.Mkdir(dir+"/nora", 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(context.Background(), "nora", "Nora", &heard{}); err == nil || !strings.Contains(err.Error(), "0700") {
		t.Fatalf("listening in a directory others can enter: %v", err)
	}
	if Running("nora") {
		t.Fatal("an agent is said to run in a directory others can enter")
	}
	if _, err := Dial(context.Background(), "nora"); err == nil || errors.Is(err, ErrNoAgent) {
		t.Fatalf("dialling into a directory others can enter: %v", err)
	}
}

// With no conversation there is no chat to draw or to take keys. A window,
// open already or opened then, is told why, and ctrl+c still leaves.
func TestAWindowIsToldWhyThereIsNoChat(t *testing.T) {
	server, chat := serving(t)
	before := dial(t)
	_ = before.Send(Request{Method: MethodAttach, Protocol: Protocol, W: 80, H: 24})
	until(t, "attached", func() bool { _, ok := last[tui.AttachMsg](chat); return ok })
	server.Unavailable("the model is not there")

	after := dial(t)
	_ = after.Send(Request{Method: MethodAttach, Protocol: Protocol, W: 80, H: 24})
	for _, window := range []*Conn{before, after} {
		var view string
		if err := json.Unmarshal(next(t, window, EventFrame).Data, &view); err != nil || !strings.Contains(view, "the model is not there") || !strings.Contains(view, "ctrl+c") {
			t.Fatalf("shown %q, %v", view, err)
		}
	}
	quit := tea.Key{Type: tea.KeyCtrlC}
	_ = after.Send(Request{Method: MethodKey, Key: &quit})
	next(t, after, EventLeft)
	if _, relayed := last[tea.KeyMsg](chat); relayed {
		t.Fatal("a key was sent to a chat that is not there")
	}

	// The chat drawing again is the end of it.
	server.Frame("chat")
	typed := tea.Key{Type: tea.KeyRunes, Runes: []rune("h")}
	_ = before.Send(Request{Method: MethodKey, Key: &typed})
	until(t, "keys reaching the chat again", func() bool { _, ok := last[tea.KeyMsg](chat); return ok })
}

// Asked to stop, the agent's chat is told to shut down, and the one asking
// waits for the agent to be gone.
func TestStopEndsTheAgent(t *testing.T) {
	server, chat := serving(t)
	stopped := make(chan error, 1)
	go func() { stopped <- Stop(context.Background(), "nora") }()
	until(t, "the chat told to shut down", func() bool {
		return chat.has(func(msg tea.Msg) bool { return msg == tui.ShutdownMsg() })
	})
	select {
	case err := <-stopped:
		t.Fatalf("stop returned (%v) with the agent still up", err)
	case <-time.After(50 * time.Millisecond):
	}
	server.Close()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(patience(t)):
		t.Fatal("stop did not return when the agent went")
	}
	if err := Stop(context.Background(), "nora"); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("stopping nobody: %v", err)
	}
}

// Asked from a command, with no window open, the chat is told to clear.
func TestClearReachesTheChatWithNoWindow(t *testing.T) {
	_, chat := serving(t)
	if err := Clear(context.Background(), "nora"); err != nil {
		t.Fatal(err)
	}
	until(t, "the chat told to clear", func() bool {
		action, ok := last[tui.DesktopAction](chat)
		return ok && action.Kind == MethodClear
	})
}

// A picture's data goes to the terminals that draw pictures and to no other:
// one that does not would print it.
func TestPictureDataGoesOnlyToTerminalsThatDrawPictures(t *testing.T) {
	server, chat := serving(t)
	plain, drawing := dial(t), dial(t)
	_ = plain.Send(Request{Method: MethodAttach, Protocol: Protocol, W: 80, H: 24})
	// Two connections are read in no set order: the second attaches once
	// the first has, so that it is the one the chat heard last.
	until(t, "the first window attached", func() bool { _, ok := last[tui.AttachMsg](chat); return ok })
	_ = drawing.Send(Request{Method: MethodAttach, Protocol: Protocol, W: 90, H: 30, Graphics: true, CellW: 9, CellH: 18})
	until(t, "the chat told what the window draws", func() bool {
		window, ok := last[tui.AttachMsg](chat)
		return ok && window == tui.AttachMsg{Width: 90, Height: 30, Graphics: true, CellWidth: 9, CellHeight: 18}
	})
	_ = drawing.Send(Request{Method: MethodSize, W: 100, H: 40, CellW: 10, CellH: 20})
	until(t, "the new cell size, before the new window size", func() bool {
		chat.mu.Lock()
		defer chat.mu.Unlock()
		for i, msg := range chat.msgs {
			if msg == (tui.CellSizeMsg{Width: 10, Height: 20}) && i+1 < len(chat.msgs) {
				size, ok := chat.msgs[i+1].(tea.WindowSizeMsg)
				return ok && size.Width == 100
			}
		}
		return false
	})

	picture := []byte("\x1b_Gf=100;AAAA\x1b\\")
	server.Raw(picture)
	server.Frame("after the picture")
	var got []byte
	if err := json.Unmarshal(next(t, drawing, EventRaw).Data, &got); err != nil || string(got) != string(picture) {
		t.Fatalf("picture data = %q, %v", got, err)
	}
	// The plain terminal's next line is the screen: no picture came first.
	e, ok := plain.Next()
	for ok && e.Event == EventHello {
		e, ok = plain.Next()
	}
	if !ok || e.Event != EventFrame {
		t.Fatalf("a terminal that draws no pictures was sent %q", e.Event)
	}
}

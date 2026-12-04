package agentlink

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Obedience-Corp/obey-voice/internal/tui"
)

// Supported says whether this system has an agent socket at all.
func Supported() bool { return supported }

// Running says whether an agent for the product answers.
func Running(slug string) bool {
	if !supported {
		return false
	}
	path := SocketPath(slug)
	if private(filepath.Dir(path)) != nil {
		return false
	}
	conn, err := net.DialTimeout("unix", path, dialTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Conn is a client's connection, past the agent's hello.
type Conn struct {
	Hello Hello

	conn net.Conn
	scan *bufio.Scanner
	mu   sync.Mutex
	enc  *json.Encoder
}

// Dial connects to the product's agent and reads who answered. ErrNoAgent
// when nothing does; an agent speaking another protocol is an error that
// says to restart it.
func Dial(ctx context.Context, slug string) (*Conn, error) {
	if !supported {
		return nil, ErrUnsupported
	}
	path := SocketPath(slug)
	if err := private(filepath.Dir(path)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoAgent
		}
		return nil, err
	}
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, ErrNoAgent
	}
	c := &Conn{conn: conn, scan: bufio.NewScanner(conn), enc: json.NewEncoder(conn)}
	c.scan.Buffer(make([]byte, 1<<16), lineLimit)
	first, ok := c.Next()
	if !ok || first.Event != EventHello || json.Unmarshal(first.Data, &c.Hello) != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("agentlink: the agent did not say hello")
	}
	if c.Hello.Protocol != Protocol {
		_ = conn.Close()
		return nil, &MismatchError{Agent: c.Hello.Protocol, Name: c.Hello.Name}
	}
	return c, nil
}

// MismatchError is an agent started by another version of the program.
type MismatchError struct {
	Agent int
	Name  string
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("%s is running from another version of this program (it speaks protocol %d, this speaks %d). Restart it", e.Name, e.Agent, Protocol)
}

// Send writes one request. An error is the connection gone, which Next
// reports too.
func (c *Conn) Send(r Request) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enc.Encode(r)
}

// Next is the agent's next line; ok is false when the connection ends.
func (c *Conn) Next() (Event, bool) {
	for c.scan.Scan() {
		var e Event
		if json.Unmarshal(c.scan.Bytes(), &e) == nil && e.Event != "" {
			return e, true
		}
	}
	return Event{}, false
}

// Close ends the connection.
func (c *Conn) Close() error { return c.conn.Close() }

// Stop asks the product's agent to end and waits until it has, or ctx ends.
// ErrNoAgent when none is running.
func Stop(ctx context.Context, slug string) error {
	conn, err := Dial(ctx, slug)
	if err != nil {
		return err
	}
	defer conn.Close()
	done := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer done()
	if err := conn.Send(Request{Method: MethodStop}); err != nil {
		return nil // gone already
	}
	for {
		if _, ok := conn.Next(); !ok {
			return ctx.Err()
		}
	}
}

// Clear asks the product's agent to forget its conversation so far.
// ErrNoAgent when none is running.
func Clear(ctx context.Context, slug string) error {
	conn, err := Dial(ctx, slug)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Send(Request{Method: MethodClear})
}

// How an attached window ended.
const (
	// Left: the person asked to leave, or closed the window, and the agent
	// is still running.
	Left = "left"
	// Gone: the agent went away.
	Gone = "gone"
)

// Attach puts this terminal on the product's agent until the person leaves
// or the agent goes. It returns how it ended: Left or Gone, or a refusal as
// an error.
func Attach(ctx context.Context, slug string, options ...tea.ProgramOption) (ended string, err error) {
	conn, err := Dial(ctx, slug)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	options = append([]tea.ProgramOption{tea.WithAltScreen(), tea.WithReportFocus(), tea.WithContext(ctx)}, options...)
	p := tea.NewProgram(window{conn: conn}, options...)
	go func() {
		for {
			e, ok := conn.Next()
			if !ok {
				p.Send(endedMsg{how: Gone})
				return
			}
			switch e.Event {
			case EventFrame:
				var view string
				if json.Unmarshal(e.Data, &view) == nil {
					p.Send(frameMsg(view))
				}
			case EventRaw:
				// Straight to the terminal, in one write, as the chat in
				// a terminal of its own sends a picture: a frame drawn at
				// the same moment cannot land in the middle of it.
				var data []byte
				if json.Unmarshal(e.Data, &data) == nil {
					_, _ = os.Stdout.Write(data)
				}
			case EventLeft:
				p.Send(endedMsg{how: Left})
			case EventError:
				var why string
				_ = json.Unmarshal(e.Data, &why)
				p.Send(endedMsg{err: fmt.Errorf("the agent refused the window: %s", why)})
			}
		}
	}()
	final, runErr := p.Run()
	if graphics, _, _ := tui.TerminalGraphics(os.Getenv, os.Stdout); graphics {
		_, _ = os.Stdout.WriteString(tui.FreeTerminalPictures)
	}
	w, _ := final.(window)
	if w.err != nil {
		return "", w.err
	}
	if runErr != nil && ctx.Err() == nil {
		return "", runErr
	}
	if w.ended == "" {
		w.ended = Left
	}
	return w.ended, nil
}

// window is the whole terminal client: its size and key presses go to the
// agent, and what the agent draws is shown.
type window struct {
	conn     *Conn
	view     string
	attached bool
	ended    string
	err      error
}

type frameMsg string
type endedMsg struct {
	how string
	err error
}

func (w window) Init() tea.Cmd { return nil }

func (w window) View() string {
	if w.view == "" {
		// Nothing drawn yet. Keys go to the agent, so name the way out
		// that does not depend on it.
		return "\n  Connecting…\n\n  ctrl+\\ closes this window.\n"
	}
	return w.view
}

func (w window) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Asked again at every size: a font change resizes the window and
		// its cells together.
		graphics, cellW, cellH := tui.TerminalGraphics(os.Getenv, os.Stdout)
		if !w.attached {
			w.attached = true
			_ = w.conn.Send(Request{Method: MethodAttach, Protocol: Protocol, W: msg.Width, H: msg.Height, Profile: int(lipgloss.ColorProfile()),
				Graphics: graphics, CellW: cellW, CellH: cellH})
		} else {
			_ = w.conn.Send(Request{Method: MethodSize, W: msg.Width, H: msg.Height, CellW: cellW, CellH: cellH})
		}
	case tea.KeyMsg:
		// Always this window's own way out, whatever the chat does with
		// keys: the agent may be busy, or wedged.
		if msg.String() == "ctrl+\\" {
			w.ended = Left
			return w, tea.Quit
		}
		key := tea.Key(msg)
		_ = w.conn.Send(Request{Method: MethodKey, Key: &key})
	case tea.MouseMsg:
		event := tea.MouseEvent(msg)
		_ = w.conn.Send(Request{Method: MethodMouse, Mouse: &event})
	case tea.FocusMsg:
		_ = w.conn.Send(Request{Method: MethodFocus})
	case tea.BlurMsg:
		_ = w.conn.Send(Request{Method: MethodBlur})
	case frameMsg:
		w.view = string(msg)
	case endedMsg:
		w.ended, w.err = msg.how, msg.err
		return w, tea.Quit
	}
	return w, nil
}

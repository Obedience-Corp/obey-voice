package agentlink

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/localsocket"
	"github.com/Obedience-Corp/obey-voice/internal/tui"
)

// Chat is the agent's chat: tui.Agent.
type Chat interface {
	Send(tea.Msg)
}

// Server is the agent's side. Its State, Frame and Left are what the chat
// reports to (tui.Agent's fields of the same names); none of them waits on a
// client.
type Server struct {
	chat     Chat
	name     string
	listener net.Listener
	path     string
	wg       sync.WaitGroup

	mu      sync.Mutex
	clients map[*client]struct{}
	state   []byte // the last state line, for a client that starts watching
	// notice is what a terminal is shown while there is no chat to draw:
	// why the assistant cannot start. The next drawn screen ends it.
	notice string
	// ended is the last line every client looking is sent, latched for one that
	// attaches after it.
	ended []byte
	told  bool
	sound Sound
}

// Listen starts serving the product named by slug. There is one agent for a
// product: ErrTaken when another answers.
func Listen(ctx context.Context, slug, name string, chat Chat) (*Server, error) {
	return ListenAt(ctx, SocketPath(slug), name, chat, nil)
}

// ListenAt is Listen on a socket of the caller's choosing. Its directory is
// made if it is not there, and has to be this user's alone. sound is the
// conversation's microphone and speaker for a device that asks to be them, or
// nil to refuse: devices ask as soon as the socket is there.
func ListenAt(ctx context.Context, path, name string, chat Chat, sound Sound) (*Server, error) {
	listener, err := localsocket.Listen(ctx, path)
	if errors.Is(err, localsocket.ErrTaken) {
		return nil, ErrTaken
	}
	if err != nil {
		return nil, err
	}
	s := &Server{chat: chat, sound: sound, name: name, listener: listener, path: path, clients: make(map[*client]struct{})}
	s.wg.Add(1)
	go s.accept()
	return s, nil
}

// Close drops every client and removes the socket.
func (s *Server) Close() {
	_ = s.listener.Close()
	s.mu.Lock()
	for c := range s.clients {
		c.close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	_ = os.Remove(s.path)
}

// State sends a snapshot to every client watching.
func (s *Server) State(state tui.DesktopState) {
	line := event(EventState, state)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = line
	for c := range s.clients {
		if c.watching {
			c.latest(&c.nextState, line)
		}
	}
}

// Frame sends the chat's drawn screen to every terminal attached.
func (s *Server) Frame(view string) {
	line := event(EventFrame, view)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notice = ""
	for c := range s.clients {
		if c.terminal {
			c.latest(&c.nextFrame, line)
		}
	}
}

// Raw sends bytes for the terminal itself to every terminal attached. They
// are a picture's data: all of it has to arrive, in order.
func (s *Server) Raw(data []byte) {
	line := event(EventRaw, data)
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		// Not to a terminal that did not ask: it would print them.
		if c.terminal && c.graphics {
			c.queue(line)
		}
	}
}

// Unavailable is shown to every terminal, attached now or later, until the
// chat next draws: the assistant is up but has no conversation, and why.
// Keys go nowhere then, so the window's own way out is named, and ctrl+c
// and q leave as they would in the chat.
func (s *Server) Unavailable(reason string) {
	notice := fmt.Sprintf("\n  %s cannot start, and is trying again:\n\n    %s\n\n  ctrl+c closes this window.\n", s.name, reason)
	line := event(EventFrame, notice)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notice = notice
	for c := range s.clients {
		if c.terminal {
			c.latest(&c.nextFrame, line)
		}
	}
}

// Left tells every terminal that the person asked to leave. The chat has
// already let go of its window.
func (s *Server) Left() {
	line := event(EventLeft, nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		if c.terminal {
			c.terminal = false
			c.queue(line)
		}
	}
}

// End tells everyone looking, now or later, that the conversation is over.
func (s *Server) End(how Ended) {
	line := event(EventLeft, how)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = line
	for c := range s.clients {
		if c.terminal || c.watching {
			c.terminal, c.watching, s.told = false, false, true
			c.queue(line)
		}
	}
}

// Told says whether a client has been sent what End said.
func (s *Server) Told() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.told
}

// Copy puts something on the clipboard of the computer each window is on.
func (s *Server) Copy(what tui.Copied) {
	s.toWindows(event(EventCopy, what), func(c *client) bool { return c.terminal || c.watching })
}

// CanRecord says whether a device looking at the conversation records
// meetings when it is told to.
func (s *Server) CanRecord() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recorder() != nil
}

// Record has the device looking at the conversation record a meeting. False
// when there is none that does.
func (s *Server) Record(title string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.recorder()
	if c == nil {
		return false
	}
	c.queue(event(EventRecord, Record{Title: title}))
	return true
}

func (s *Server) recorder() *client {
	for c := range s.clients {
		if c.watching && c.records {
			return c
		}
	}
	return nil
}

// Bell rings every window's terminal.
func (s *Server) Bell() {
	s.toWindows(event(EventBell, nil), func(c *client) bool { return c.terminal })
}

func (s *Server) toWindows(line []byte, of func(*client) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		if of(c) {
			c.queue(line)
		}
	}
}

// Clients is how many connections there are.
func (s *Server) Clients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		c := newClient(conn)
		s.mu.Lock()
		s.clients[c] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(2)
		go func() { defer s.wg.Done(); c.write() }()
		go func() {
			defer s.wg.Done()
			s.serve(c)
			c.close()
			s.mu.Lock()
			delete(s.clients, c)
			terminal := c.terminal
			s.mu.Unlock()
			// Whatever this client was, the chat hears who is left.
			s.recount(terminal)
		}()
	}
}

// recount tells the chat how many are watching and, when a terminal has
// gone, whether any window is left.
func (s *Server) recount(terminalGone bool) {
	s.mu.Lock()
	watchers, terminals := 0, 0
	for c := range s.clients {
		if c.watching {
			watchers++
		}
		if c.terminal {
			terminals++
		}
	}
	s.mu.Unlock()
	if terminalGone && terminals == 0 {
		s.chat.Send(tui.DetachMsg())
	}
	s.chat.Send(tui.WatchMsg(watchers))
}

func (s *Server) serve(c *client) {
	c.queue(event(EventHello, Hello{Protocol: Protocol, Name: s.name, PID: os.Getpid()}))
	var seat Seated
	defer func() {
		if seat != nil {
			seat.Leave()
		}
	}()
	scan := bufio.NewScanner(c.conn)
	scan.Buffer(make([]byte, 1<<16), LineLimit)
	for scan.Scan() {
		var r Request
		if json.Unmarshal(scan.Bytes(), &r) != nil {
			continue
		}
		switch r.Method {
		case MethodAttach, MethodWatch:
			if r.Protocol != Protocol {
				c.queue(event(EventError, fmt.Sprintf("this speaks protocol %d and the agent speaks %d", r.Protocol, Protocol)))
				return
			}
			s.mu.Lock()
			if s.ended != nil {
				c.queue(s.ended)
				s.told = true
				s.mu.Unlock()
				break
			}
			if r.Method == MethodAttach {
				c.terminal, c.graphics = true, r.Graphics
				if s.notice != "" {
					c.latest(&c.nextFrame, event(EventFrame, s.notice))
				}
			} else if !c.watching {
				c.watching, c.records = true, r.Records
				if s.state != nil {
					c.latest(&c.nextState, s.state)
				}
			}
			s.mu.Unlock()
			if r.Method == MethodAttach {
				s.chat.Send(tui.AttachMsg{Width: r.W, Height: r.H, Profile: r.Profile, Graphics: r.Graphics, CellWidth: r.CellW, CellHeight: r.CellH})
			} else {
				s.recount(false)
			}
		case MethodSound:
			if r.Protocol != Protocol {
				c.queue(event(EventError, fmt.Sprintf("this speaks protocol %d and the agent speaks %d", r.Protocol, Protocol)))
				return
			}
			if seat != nil {
				seat.Leave()
			}
			seat = s.takeSeat(c, r)
		case MethodSoundMic:
			if seat != nil {
				seat.Mic(r)
			}
		case MethodSoundPlayed:
			if seat != nil {
				seat.Played(r)
			}
		case MethodSoundNotice:
			if seat != nil {
				seat.Notice(r.Text)
			}
		case MethodPicture:
			c.queue(event(EventPicture, picture(r.Text)))
		case MethodPersonas:
			all, err := personas()
			if err != nil {
				c.queue(event(EventError, "the personas could not be read: "+err.Error()))
				break
			}
			c.queue(event(EventPersonas, all))
		case MethodRecorded:
			if r.Recorded != nil {
				s.chat.Send(*r.Recorded)
			}
		case MethodStop:
			s.chat.Send(tui.ShutdownMsg())
		case MethodDetach:
			s.mu.Lock()
			was := c.terminal
			c.terminal = false
			s.mu.Unlock()
			s.recount(was)
		case MethodSize:
			if r.CellW > 0 && r.CellH > 0 {
				s.chat.Send(tui.CellSizeMsg{Width: r.CellW, Height: r.CellH})
			}
			s.chat.Send(tea.WindowSizeMsg{Width: r.W, Height: r.H})
		case MethodKey:
			if r.Key == nil {
				break
			}
			s.mu.Lock()
			noChat := s.notice != ""
			if key := tea.KeyMsg(*r.Key).String(); noChat && (key == "ctrl+c" || key == "q") {
				c.terminal = false
				c.queue(event(EventLeft, nil))
			}
			s.mu.Unlock()
			if !noChat {
				s.chat.Send(tea.KeyMsg(*r.Key))
			}
		case MethodMouse:
			if r.Mouse != nil {
				s.chat.Send(tea.MouseMsg(*r.Mouse))
			}
		case MethodFocus:
			s.chat.Send(tea.FocusMsg{})
		case MethodBlur:
			s.chat.Send(tea.BlurMsg{})
		case "":
		default:
			s.chat.Send(tui.DesktopAction{Kind: r.Method, Text: r.Text, Enabled: r.Enabled, Paths: r.Paths, Image: r.Image})
		}
	}
}

// client is one connection and the one goroutine that writes to it. A slow
// client gets the newest screen and state, not every one.
type client struct {
	conn net.Conn

	// Guarded by Server.mu.
	terminal, watching bool
	// graphics is a terminal that draws pictures and is sent their data.
	graphics bool
	// records is a watcher that answers EventRecord.
	records bool

	mu        sync.Mutex
	wake      chan struct{}
	lines     [][]byte
	sound     []soundLine
	nextFrame []byte
	nextState []byte
	closed    bool
}

func newClient(conn net.Conn) *client {
	return &client{conn: conn, wake: make(chan struct{}, 1)}
}

func (c *client) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// queue sends a line that must arrive, in order.
func (c *client) queue(line []byte) {
	c.mu.Lock()
	c.lines = append(c.lines, line)
	c.mu.Unlock()
	c.signal()
}

// latest replaces a line that only the newest of matters.
func (c *client) latest(slot *[]byte, line []byte) {
	c.mu.Lock()
	*slot = line
	c.mu.Unlock()
	c.signal()
}

// close ends the client after what is queued for it has been written: the
// reader is stopped here, and the writer closes the connection.
func (c *client) close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	_ = c.conn.SetReadDeadline(time.Now())
	c.signal()
}

func (c *client) write() {
	for range c.wake {
		for {
			c.mu.Lock()
			closed := c.closed
			lines := c.lines
			c.lines = nil
			// One at a time: a sound may be stopped while it is written.
			if len(c.sound) > 0 {
				lines = append(lines, c.sound[0].line)
				c.sound = c.sound[1:]
			}
			if closed {
				// Only what must arrive: a refusal, or that the person left.
				c.nextState, c.nextFrame = nil, nil
			}
			if c.nextState != nil {
				lines = append(lines, c.nextState)
				c.nextState = nil
			}
			if c.nextFrame != nil {
				lines = append(lines, c.nextFrame)
				c.nextFrame = nil
			}
			c.mu.Unlock()
			for _, line := range lines {
				if err := c.writeLine(line); err != nil {
					// Reading ends with the connection, and that is
					// where the client is forgotten.
					_ = c.conn.Close()
					return
				}
			}
			if closed {
				_ = c.conn.Close()
				return
			}
			if len(lines) == 0 {
				break
			}
		}
	}
}

// writeLine gives the client writeTimeout for each part of a line rather than
// for all of it: a picture takes longer than that to cross a slow network,
// and a client that keeps reading is not stuck.
func (c *client) writeLine(line []byte) error {
	for part := range slices.Chunk(line, 64<<10) {
		_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if _, err := c.conn.Write(part); err != nil {
			return err
		}
	}
	return nil
}

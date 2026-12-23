package agentlink

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/internal/tui"
)

// How an attached window ended.
const (
	// Left: the person asked to leave, or closed the window, and the agent
	// is still running.
	Left = "left"
	// Gone: the agent went away.
	Gone = "gone"
	// Over: the conversation ended, and Closed says how.
	Over = "over"
)

// Closed is how a window ended.
type Closed struct {
	How string
	Ended
}

// Window is a terminal's view of an agent.
type Window struct {
	// Dial reaches the agent.
	Dial func(ctx context.Context) (*Conn, error)
	// Elsewhere is the name of the computer the agent runs on, when that is
	// not this one. The network between them comes and goes, so a lost
	// connection is dialled again until Dial says it is no use (Final), and
	// what is on this computer's clipboard is what gets pasted.
	Elsewhere string
}

// Final marks an error from Window.Dial that trying again will not change:
// the conversation has ended, or this device is no longer let in.
type Final struct{ Err error }

func (e *Final) Error() string { return e.Err.Error() }
func (e *Final) Unwrap() error { return e.Err }

// Attach puts this terminal on the product's agent until the person leaves
// or the agent goes. It returns how it ended: Left or Gone, or a refusal as
// an error.
func Attach(ctx context.Context, slug string, options ...tea.ProgramOption) (ended string, err error) {
	closed, err := Window{Dial: func(ctx context.Context) (*Conn, error) { return Dial(ctx, slug) }}.Run(ctx, options...)
	return closed.How, err
}

// Run is the window until it is closed or the agent goes. The first
// connection is made before anything is drawn, and failing to make it is an
// error.
func (w Window) Run(ctx context.Context, options ...tea.ProgramOption) (Closed, error) {
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	conn, err := w.Dial(ctx)
	if err != nil {
		return Closed{}, err
	}
	options = append([]tea.ProgramOption{tea.WithAltScreen(), tea.WithReportFocus(), tea.WithContext(ctx),
		// Bubble Tea's own never returns when ctx ends at the same moment.
		tea.WithoutSignalHandler()}, options...)
	p := tea.NewProgram(window{elsewhere: w.Elsewhere, link: newLink(ctx, conn)}, options...)
	go w.follow(ctx, conn, p)
	final, runErr := p.Run()
	if graphics, _, _ := tui.TerminalGraphics(os.Getenv, os.Stdout); graphics {
		_, _ = os.Stdout.WriteString(tui.FreeTerminalPictures)
	}
	view, _ := final.(window)
	switch {
	case view.err != nil:
		return Closed{}, view.err
	case runErr != nil && ctx.Err() == nil:
		return Closed{}, runErr
	}
	view.closed.How = cmp.Or(view.closed.How, Left)
	return view.closed, nil
}

// How soon a lost connection is dialled again. The network is most likely to
// be back soon, and someone is watching.
const (
	redialFirst = 250 * time.Millisecond
	redialSoon  = 2 * time.Second
	redialLater = 5 * time.Second
	// redialSoonFor is how long redialSoon is the longest wait.
	redialSoonFor = time.Minute
	// dialPatience is how long one attempt may take, and dialsAtOnce how
	// many may be under way: one that a dying network has swallowed does not
	// hold up the next, and one on a slow network has time to succeed.
	dialPatience = 15 * time.Second
	dialsAtOnce  = 4
)

// follow shows what the agent sends, on this connection and the ones after it.
func (w Window) follow(ctx context.Context, conn *Conn, p *tea.Program) {
	for {
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		over := show(conn, p)
		stop()
		_ = conn.Close()
		if over || ctx.Err() != nil {
			return
		}
		if w.Elsewhere == "" {
			p.Send(closedMsg{closed: Closed{How: Gone}})
			return
		}
		p.Send(lostMsg{})
		next, err := Redial(ctx, w.Dial)
		if err != nil {
			if ctx.Err() == nil {
				p.Send(closedMsg{err: err})
			}
			return
		}
		conn = next
		p.Send(linkedMsg{newLink(ctx, conn)})
	}
}

// Redial dials at once and then until there is a connection, or until dial
// says it is no use with a *Final or ctx ends, which are the only errors.
func Redial(ctx context.Context, dial func(context.Context) (*Conn, error)) (*Conn, error) {
	// Ends the attempts still under way when one has succeeded.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type dialled struct {
		conn *Conn
		err  error
	}
	results := make(chan dialled)
	attempt := func() {
		one, done := context.WithTimeout(ctx, dialPatience)
		defer done()
		conn, err := dial(one)
		select {
		case results <- dialled{conn, err}:
		case <-ctx.Done():
			if err == nil {
				_ = conn.Close()
			}
		}
	}
	started, wait, dialling := time.Now(), redialFirst, 0
	next := time.NewTimer(0)
	defer next.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-next.C:
			if dialling < dialsAtOnce {
				dialling++
				go attempt()
			}
			next.Reset(wait)
			longest := redialSoon
			if time.Since(started) > redialSoonFor {
				longest = redialLater
			}
			wait = min(wait*2, longest)
		case result := <-results:
			dialling--
			if result.err == nil {
				return result.conn, nil
			}
			if final, ok := errors.AsType[*Final](result.err); ok {
				return nil, final.Err
			}
		}
	}
}

// show passes on the agent's lines until the connection ends. over is true
// when it ended because the window has nothing more to show.
func show(conn *Conn, p *tea.Program) (over bool) {
	for {
		e, ok := conn.Next()
		if !ok {
			return false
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
		case EventCopy:
			var copied tui.Copied
			if json.Unmarshal(e.Data, &copied) == nil {
				if err := tui.PutOnClipboard(copied); err != nil {
					p.Send(noteMsg("Not copied to this computer: " + err.Error()))
				}
			}
		case EventBell:
			_, _ = os.Stdout.WriteString("\a")
		case EventLeft:
			var ended *Ended
			closed := Closed{How: Left}
			if json.Unmarshal(e.Data, &ended) == nil && ended != nil {
				closed = Closed{How: Over, Ended: *ended}
			}
			p.Send(closedMsg{closed: closed})
			return true
		case EventError:
			var why string
			_ = json.Unmarshal(e.Data, &why)
			p.Send(closedMsg{err: fmt.Errorf("the agent refused the window: %s", why)})
			return true
		}
	}
}

// link sends a window's requests in order without the window waiting: a
// network that has stopped must not stop the keys that close the window.
type link struct{ requests chan Request }

// linkBacklog is how many requests wait for a network that has stalled.
// Beyond it they are dropped, as keys are while there is no connection.
const linkBacklog = 256

func newLink(ctx context.Context, conn *Conn) *link {
	l := &link{requests: make(chan Request, linkBacklog)}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case r := <-l.requests:
				if conn.Send(r) != nil {
					return
				}
			}
		}
	}()
	return l
}

func (l *link) send(r Request) {
	select {
	case l.requests <- r:
	default:
	}
}

// window is the whole terminal client: its size and key presses go to the
// agent, and what the agent draws is shown.
type window struct {
	elsewhere     string
	link          *link
	view          string
	width, height int
	attached      bool
	// lost is when the connection went, zero while there is one.
	lost   time.Time
	note   string
	noteID int
	closed Closed
	err    error
}

type (
	frameMsg  string
	noteMsg   string
	noteDone  int
	lostMsg   struct{}
	lostTick  struct{}
	linkedMsg struct{ link *link }
	pastedMsg struct {
		text     string
		pictures [][]byte
		err      error
	}
	closedMsg struct {
		closed Closed
		err    error
	}
)

func (w window) Init() tea.Cmd { return nil }

func (w window) View() string {
	view := w.view
	if view == "" {
		// Nothing drawn yet. Keys go to the agent, so name the way out
		// that does not depend on it.
		view = "\n  Connecting…\n\n  ctrl+\\ closes this window.\n"
	}
	switch {
	case !w.lost.IsZero():
		away := ""
		if gone := time.Since(w.lost).Round(time.Second); gone >= time.Second {
			away = " " + gone.String()
		}
		return w.overLastLine(view, fmt.Sprintf(" Connection lost. Reconnecting to %s…%s   ctrl+\\ closes this window", w.elsewhere, away))
	case w.note != "":
		return w.overLastLine(view, " "+w.note)
	}
	return view
}

var barStyle = lipgloss.NewStyle().Reverse(true).Bold(true)

func (w window) overLastLine(view, text string) string {
	lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
	for len(lines) < w.height {
		lines = append(lines, "")
	}
	text = ansi.Truncate(text, max(w.width, 1), "…")
	lines[len(lines)-1] = barStyle.Width(w.width).Render(text)
	return strings.Join(lines, "\n")
}

func (w window) attach() {
	graphics, cellW, cellH := tui.TerminalGraphics(os.Getenv, os.Stdout)
	w.link.send(Request{Method: MethodAttach, Protocol: Protocol, W: w.width, H: w.height, Profile: int(lipgloss.ColorProfile()),
		Graphics: graphics, CellW: cellW, CellH: cellH})
}

func lostTimer() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return lostTick{} })
}

func (w window) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		w.width, w.height = msg.Width, msg.Height
		switch {
		case !w.lost.IsZero():
			// The next connection attaches at the size there is then.
		case !w.attached:
			w.attached = true
			w.attach()
		default:
			// Asked again at every size: a font change resizes the window
			// and its cells together.
			_, cellW, cellH := tui.TerminalGraphics(os.Getenv, os.Stdout)
			w.link.send(Request{Method: MethodSize, W: msg.Width, H: msg.Height, CellW: cellW, CellH: cellH})
		}
	case tea.KeyMsg:
		// Always this window's own way out, whatever the chat does with
		// keys: the agent may be busy, or wedged.
		if msg.String() == "ctrl+\\" {
			w.closed.How = Left
			return w, tea.Quit
		}
		if !w.lost.IsZero() {
			return w, nil
		}
		if w.elsewhere != "" {
			switch s := msg.String(); {
			case s == "ctrl+v" || s == "ctrl+shift+v" || s == "shift+insert":
				return w, readDevice
			case msg.Paste:
				text := string(msg.Runes)
				if pictures, err := tui.LocalPictures(text); len(pictures) > 0 || err != nil {
					return w, func() tea.Msg { return pastedMsg{pictures: pictures, err: err} }
				}
			}
		}
		key := tea.Key(msg)
		w.link.send(Request{Method: MethodKey, Key: &key})
	case pastedMsg:
		if msg.err != nil {
			return w.withNote("Not pasted: " + msg.err.Error())
		}
		for _, picture := range msg.pictures {
			w.link.send(Request{Method: "attachment_add", Image: picture})
		}
		if msg.text != "" {
			w.link.send(Request{Method: MethodKey, Key: &tea.Key{Type: tea.KeyRunes, Runes: []rune(msg.text), Paste: true}})
		}
	case tea.MouseMsg:
		event := tea.MouseEvent(msg)
		w.link.send(Request{Method: MethodMouse, Mouse: &event})
	case tea.FocusMsg:
		w.link.send(Request{Method: MethodFocus})
	case tea.BlurMsg:
		w.link.send(Request{Method: MethodBlur})
	case frameMsg:
		w.view = string(msg)
	case noteMsg:
		return w.withNote(string(msg))
	case noteDone:
		if int(msg) == w.noteID {
			w.note = ""
		}
	case lostMsg:
		w.lost = time.Now()
		return w, lostTimer()
	case lostTick:
		if !w.lost.IsZero() {
			return w, lostTimer()
		}
	case linkedMsg:
		w.link, w.lost = msg.link, time.Time{}
		if w.width > 0 {
			w.attached = true
			w.attach()
		}
	case closedMsg:
		w.closed, w.err = msg.closed, msg.err
		return w, tea.Quit
	}
	return w, nil
}

// withNote shows a line of the window's own for a few seconds.
func (w window) withNote(text string) (tea.Model, tea.Cmd) {
	w.noteID++
	w.note = text
	id := w.noteID
	return w, tea.Tick(4*time.Second, func(time.Time) tea.Msg { return noteDone(id) })
}

// readDevice is a paste from this computer's clipboard. The chat's own paste
// would read the clipboard of the computer it runs on.
func readDevice() tea.Msg {
	text, picture, err := tui.DeviceClipboard()
	if err != nil || len(picture) > 0 {
		return pastedMsg{pictures: [][]byte{picture}, err: err}
	}
	if pictures, err := tui.LocalPictures(text); len(pictures) > 0 || err != nil {
		return pastedMsg{pictures: pictures, err: err}
	}
	return pastedMsg{text: text}
}

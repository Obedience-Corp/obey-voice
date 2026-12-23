package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
)

// Devices is what the start menu needs to have this computer used from the
// user's other devices, and to use another computer.
type Devices struct {
	Host      HostControl    // *hostctl.Host
	Computers OtherComputers // *connect.Computers
	// Open shows a conversation in this terminal, which is free for as long
	// as Open runs. With sound it uses this computer's microphone and speaker.
	Open func(ctx context.Context, to *connect.Conversation, sound bool) (WindowEnd, error)
}

// HostControl is hostctl.Host.
type HostControl interface {
	Watch(context.Context) <-chan hostctl.Update
	TurnOn(context.Context) error
	TurnOff(context.Context) (ended int, err error)
	SetAtLogin(context.Context, bool) error
	OnPort(int) error
	Code(ctx context.Context, fresh bool) (hostctl.Code, error)
	Attend(context.Context)
	Answer(ctx context.Context, request string, allow bool) error
	Disconnect(ctx context.Context, id string) (closed int, err error)
	Allow(id string) error
	Disallow(id string) error
	Remove(id string) error
}

// OtherComputers is connect.Computers.
type OtherComputers interface {
	List() ([]connect.Computer, error)
	Nearby(context.Context) <-chan connect.Search
	Ask(ctx context.Context, id, device string) (*connect.Asked, error)
	Pair(ctx context.Context, address, code, device string) (connect.Computer, error)
	Look(ctx context.Context, id string) (connect.There, error)
	Start(ctx context.Context, id string, want host.StartRequest) (*connect.Conversation, error)
	Return(ctx context.Context, id, conversation string) (*connect.Conversation, error)
	Forget(id string) error
	DeviceName() string
}

// WindowEnd is how a window on another computer closed.
type WindowEnd struct {
	// Left says the conversation is still open there.
	Left bool
	// Why is what ended the conversation, when that was not the person.
	Why string
	// Saved says there is something saved to go on with.
	Saved bool
}

// withDevices puts the way to another computer on the menu, for an app that
// has one.
func (a App) withDevices(d *Devices) App {
	if a.devices = d; d != nil {
		a.launcher = a.launcher.withComputers()
	}
	return a
}

// windowProcess is a window on another computer, as Bubble Tea runs another
// program in its terminal.
type windowProcess struct {
	ctx     context.Context
	open    func(context.Context) (WindowEnd, error)
	end     WindowEnd
	stopped bool // the terminal closed, or something asked the app to end
}

func (*windowProcess) SetStdin(io.Reader)  {}
func (*windowProcess) SetStdout(io.Writer) {}
func (*windowProcess) SetStderr(io.Writer) {}

func (w *windowProcess) Run() error {
	ctx, cancel := context.WithCancel(w.ctx)
	defer cancel()
	// The app hears no signals while another program has the terminal.
	ended := make(chan os.Signal, 1)
	signal.Notify(ended, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(ended)
	stopped := make(chan bool, 1)
	go func() {
		select {
		case <-ended:
			stopped <- true
			cancel()
		case <-ctx.Done():
			stopped <- len(ended) > 0
		}
	}()
	var err error
	w.end, err = w.open(ctx)
	cancel()
	w.stopped = <-stopped
	return err
}

type windowClosedMsg struct {
	computer connect.Computer
	end      WindowEnd
	err      error
	stopped  bool
}

// openWindow gives the terminal to a conversation on another computer, and
// takes it back when that window closes.
func (a App) openWindow(to *connect.Conversation, sound bool) tea.Cmd {
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	open := a.devices.Open
	w := &windowProcess{ctx: ctx, open: func(ctx context.Context) (WindowEnd, error) { return open(ctx, to, sound) }}
	return tea.Exec(w, func(err error) tea.Msg {
		return windowClosedMsg{computer: to.Computer, end: w.end, err: err, stopped: w.stopped}
	})
}

func (a App) onWindowClosed(msg windowClosedMsg) (tea.Model, tea.Cmd) {
	if msg.stopped {
		return a.onQuit(quitMsg{})
	}
	name := plainName(msg.computer.Name)
	why := msg.end.Why
	if msg.err != nil {
		why = problemText(msg.err)
	}
	if why != "" {
		if msg.end.Saved {
			why += ". What was said is saved on " + name
		}
		model, cmd := a.switchScreen(switchScreenMsg(screenConnect))
		app := model.(App)
		app.connect.open = msg.computer.ID
		app.connect.at = msg.computer.ID
		app.connect.say(why, true)
		return app, cmd
	}
	text := "Closed. Nothing was said, so nothing is saved on " + name
	switch {
	case msg.end.Left:
		text = "Still open on " + name + " for ten minutes: Connect to another computer"
	case msg.end.Saved:
		text = "Conversation saved on " + name
	}
	model, cmd := a.switchScreen(switchScreenMsg(screenLauncher))
	app := model.(App)
	app.launcher = app.launcher.withBanner(text, false)
	return app, cmd
}

// plainName is a name that another device chose, as one line of plain text:
// it must not be able to draw on the screen where that device is allowed.
func plainName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, ansi.Strip(name))
	if name = strings.Join(strings.Fields(name), " "); name == "" {
		return "a device with no name"
	}
	return ansi.Truncate(name, 48, "…")
}

// problemText is an error for the person. One about another computer is a
// sentence already, and can begin with its name.
func problemText(err error) string {
	if why, ok := errors.AsType[*connect.Error](err); ok {
		return why.Message
	}
	return sentenceCase(err.Error())
}

func sentenceCase(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

func countOf(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

func since(at time.Time) string {
	d := time.Since(at)
	switch {
	case at.IsZero():
		return "never"
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	case d < 14*24*time.Hour:
		return countOf(int(d.Hours()/24), "day") + " ago"
	}
	return at.Local().Format("2 Jan 2006")
}

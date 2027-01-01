package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/internal/connect/window"
	"github.com/Obedience-Corp/obey-voice/internal/tui"
)

// away is a conversation on another computer in the app's own chat screen. It
// sends the "state" events a conversation here sends and takes the same
// actions, over a link that comes and goes. A second link lends it this
// computer's microphone and speaker, and pictures have one of their own.
type away struct {
	computer connect.Computer
	dial     func(context.Context) (*agentlink.Conn, error)
	sound    window.Sound // nil for typing only
	pictures *pictures
	o        *output

	// showing is held while a state is sent, so that they go in order.
	showing sync.Mutex
	shown   []byte // the newest, as it came

	mu sync.Mutex
	// requests goes to the link there is now, nil while there is none.
	requests chan agentlink.Request
	talking  bool
	ending   bool
	last     map[string]any // the newest state
	unsent   *said
	again    chan struct{} // the person asks for the sound back
	lent     sync.WaitGroup
}

// awayActions are the desktop actions a conversation elsewhere takes. The
// rest are about this computer's settings, files and devices.
var awayActions = []string{
	"text", "mic", "audio", "talk_down", "talk_up", "interrupt", "persona", "participation", "members",
	"attachment_add", "attachment_paste", "attachment_remove", "recording_replay", "recording_transcribe",
	"timer_cancel", "worker_stop", "workers_stop", "workers_enabled",
}

// awayCommands are the slash commands that would open a screen of the
// terminal app on the other computer, where nobody is, and what to do instead.
var awayCommands = map[string]string{
	"/settings": "The settings of this conversation are changed on COMPUTER itself",
	"/sessions": "To open another conversation saved on COMPUTER, leave this one and choose it under Other computers",
	"/personas": "Choose one of COMPUTER's personas under Personas",
	"/workers":  "The tasks of this conversation are under Workers",
	"/image":    "This would open on COMPUTER. Use Open original under the picture",
	"/menu":     "Use Leave, or End and save: this conversation is on COMPUTER",
	"/quit":     "Use Leave, or End and save: this conversation is on COMPUTER",
}

// awayClosed is how one ended, for the screen it goes back to.
type awayClosed struct {
	Computer connect.Computer `json:"computer"`
	// How is "left" when it waits there to be gone back to, "over" when it
	// has ended, "disconnected" when a person there closed this window, and
	// "refused" when that computer no longer lets it be used.
	How     string `json:"how"`
	Message string `json:"message,omitempty"`
	Saved   string `json:"saved,omitempty"`
}

// run shows the conversation until ctx ends, which leaves it waiting there,
// or it is over. first is its first link. sound is closed when it returns.
func (a *away) run(ctx context.Context, first *agentlink.Conn) awayClosed {
	ctx, cancel := context.WithCancel(ctx)
	closed := awayClosed{Computer: a.computer, How: "left"}
	defer func() {
		cancel()
		a.lent.Wait()
		if a.sound != nil {
			_ = a.sound.Close()
		}
		a.pictures.close()
	}()
	a.pictures.start(ctx)
	if a.sound != nil {
		a.lent.Go(func() { a.lend(ctx) })
	}
	for conn := first; ; {
		ended, over := a.follow(ctx, conn)
		if ctx.Err() != nil {
			return closed
		}
		if over {
			closed.How, closed.Saved = "over", ended.Saved
			closed.Message = cmp.Or(ended.Why, "The conversation has ended. It is saved on "+a.computer.Name)
			if ended.Why == "" && ended.Saved == "" {
				closed.Message = "The conversation has ended. Nothing was said, so nothing was saved"
			}
			return closed
		}
		a.link(true)
		next, err := agentlink.Redial(ctx, a.dial)
		if ctx.Err() != nil {
			return closed
		}
		if err != nil {
			closed.How, closed.Message = "refused", err.Error()
			if why, ok := errors.AsType[*connect.Error](err); ok {
				switch why.Kind {
				case connect.Ended:
					closed.How = "over"
				case connect.Disconnected:
					closed.How = "disconnected"
				case connect.NotAllowed, connect.Unpaired:
					closed.Message = a.computer.Name + " no longer allows this device. The conversation has ended, and is saved there"
				}
			}
			return closed
		}
		conn = next
	}
}

// link tells the screen how the way to the conversation is.
func (a *away) link(reconnecting bool) {
	a.o.event("away", map[string]any{"computer": a.computer, "reconnecting": reconnecting, "sound": a.sound != nil})
}

// follow is the conversation over one connection, until that ends. over says
// the conversation itself did.
func (a *away) follow(ctx context.Context, conn *agentlink.Conn) (how agentlink.Ended, over bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer conn.Close()
	// The network never holds up the request loop.
	requests := make(chan agentlink.Request, 256)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case r := <-requests:
				if conn.Send(r) != nil {
					return
				}
			}
		}
	}()
	requests <- agentlink.Request{Method: agentlink.MethodWatch, Protocol: agentlink.Protocol}
	a.mu.Lock()
	if a.talking {
		// The button was let go, or will be, with nobody there to hear it.
		requests <- agentlink.Request{Method: "talk_up"}
		a.talking = false
	}
	if a.ending {
		requests <- agentlink.Request{Method: "quit"}
	}
	a.requests = requests
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.requests = nil
		a.mu.Unlock()
	}()
	a.link(false)
	fresh := true
	for {
		e, ok := conn.Next()
		if !ok {
			return how, false
		}
		switch e.Event {
		case agentlink.EventState:
			a.show(e.Data, fresh)
			fresh = false
		case agentlink.EventLeft:
			_ = json.Unmarshal(e.Data, &how)
			return how, true
		case agentlink.EventCopy:
			var copied tui.Copied
			if json.Unmarshal(e.Data, &copied) == nil && copied.Text != "" {
				a.o.event("away_copy", copied.Text)
			}
		case agentlink.EventError:
			var why string
			_ = json.Unmarshal(e.Data, &why)
			a.o.event("error", why)
		}
	}
}

// said is a message that the conversation has not shown yet.
type said struct {
	text   string
	before int // how often it had been said before
}

// showAgain sends the newest state with the pictures that have come since.
func (a *away) showAgain() {
	a.showing.Lock()
	defer a.showing.Unlock()
	var state map[string]any
	if json.Unmarshal(a.shown, &state) == nil {
		a.pictures.place(state)
		a.o.event("state", state)
	}
}

// show passes a state on. fresh is the first over a new connection.
func (a *away) show(data []byte, fresh bool) {
	a.showing.Lock()
	defer a.showing.Unlock()
	var state map[string]any
	if json.Unmarshal(data, &state) != nil {
		return
	}
	a.shown = data
	a.pictures.place(state)
	a.mu.Lock()
	a.last = state
	lost := ""
	if a.unsent != nil {
		if count(state, a.unsent.text) > a.unsent.before {
			a.unsent = nil
		} else if fresh {
			// Sent into a network that was already gone.
			lost, a.unsent = a.unsent.text, nil
		}
	}
	a.mu.Unlock()
	a.o.event("state", state)
	if lost != "" {
		a.o.event("away_unsent", lost)
	}
}

// count is how often a person has said text in the conversation.
func count(state map[string]any, text string) (n int) {
	turns, _ := state["turns"].([]any)
	for _, one := range turns {
		if turn, _ := one.(map[string]any); turn["role"] == "user" && turn["content"] == strings.TrimSpace(text) {
			n++
		}
	}
	return n
}

// act does what a request of the chat screen asks, there.
func (a *away) act(r request) error {
	if !slices.Contains(awayActions, r.Method) {
		return fmt.Errorf("That is for a conversation on this computer. This one is on %s", a.computer.Name)
	}
	ask := agentlink.Request{Method: r.Method, Text: r.Text, Enabled: r.Enabled}
	var pictures [][]byte
	var err error
	command := ""
	switch r.Method {
	case "text":
		command = tui.ChatCommand(r.Text)
		if instead := awayCommands[command]; instead != "" {
			return errors.New(strings.ReplaceAll(instead, "COMPUTER", a.computer.Name))
		}
		if command == "/attach" {
			if pictures, err = tui.LocalPictures(strings.TrimSpace(strings.TrimSpace(r.Text)[len(command):])); err != nil {
				return err
			}
			if len(pictures) == 0 {
				return errors.New("Give the path of a PNG, JPEG or GIF file on this computer")
			}
		}
	case "attachment_add":
		// The paths are this computer's, so what they name is sent.
		if pictures, err = tui.PictureFiles(r.Paths); err != nil {
			return err
		}
		if len(r.Image) > 0 {
			pictures = append(pictures, r.Image)
		}
	case "attachment_paste":
		if pictures, err = tui.LocalPictures(r.Text); err != nil {
			return err
		}
		if len(pictures) == 0 {
			return errors.New("There is no such PNG, JPEG or GIF file on this computer")
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.requests == nil {
		return fmt.Errorf("Not sent: reconnecting to %s", a.computer.Name)
	}
	if len(pictures) > 0 {
		for _, picture := range pictures {
			if err := a.send(agentlink.Request{Method: "attachment_add", Image: picture}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := a.send(ask); err != nil {
		return err
	}
	switch r.Method {
	case "text":
		if command == "" {
			a.unsent = &said{r.Text, count(a.last, r.Text)}
		}
	case "talk_down":
		a.talking = true
	case "talk_up":
		a.talking = false
	}
	return nil
}

// send queues for the link there is. a.mu is held.
func (a *away) send(r agentlink.Request) error {
	select {
	case a.requests <- r:
		return nil
	default:
		return fmt.Errorf("Not sent: %s is not answering", a.computer.Name)
	}
}

// end has the conversation save and end, now or when the link is back.
func (a *away) end() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ending = true
	if a.requests == nil {
		return nil
	}
	return a.send(agentlink.Request{Method: "quit"})
}

// lend gives the conversation this computer's microphone and speaker until
// ctx ends. Another window that takes them keeps them until the person here
// asks for them back.
func (a *away) lend(ctx context.Context) {
	for {
		a.o.event("away_sound", "")
		err := window.LendSound(ctx, a.sound, a.dial)
		if err == nil || ctx.Err() != nil {
			return
		}
		why := err.Error()
		if errors.Is(err, agentlink.ErrSeatTaken) {
			why = "Another window has the microphone and speaker of this conversation"
		}
		a.o.event("away_sound", why)
		select {
		case <-ctx.Done():
			return
		case <-a.again:
			if sound, ok := a.sound.(interface{ Retake() }); ok {
				sound.Retake()
			}
		}
	}
}

// retake asks for the microphone and speaker back.
func (a *away) retake() {
	select {
	case a.again <- struct{}{}:
	default:
	}
}

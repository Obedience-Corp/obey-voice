// Package connect is using Obey Voice on another of the user's computers: the
// computers this one is paired with, pairing with one, waiting for it to let
// this one in, what it has open and saved, and opening a conversation there.
// The command, the terminal app and the desktop app are all thin over it.
//
// Package window beside it shows a conversation in a terminal and lends it
// this computer's microphone and speaker.
package connect

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// Computer is one this computer is paired with.
type Computer struct {
	// ID stays the same when the computer changes its name or address.
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

func computer(known host.Known) Computer {
	return Computer{ID: known.Fingerprint()[:16], Name: known.Name, Address: known.Address}
}

// Computers are the ones a config directory knows.
type Computers struct {
	dir   string
	known host.KnownHosts
	find  func(ctx context.Context, fingerprint string) string

	// browse tells of the computers on the local network, and own is the
	// certificate of this one as a host.
	browse func(ctx context.Context, each func(netapi.NearbyHost)) error
	own    func() string

	mu     sync.Mutex
	looked map[string]time.Time // when each was last searched for
	near   map[string]*sighting // by ID
}

// New is the computers known in a config directory.
func New(configDir string) *Computers {
	dir := filepath.Join(configDir, "connect")
	return &Computers{
		dir: dir, known: host.KnownHosts{Dir: dir}, looked: make(map[string]time.Time),
		find: func(ctx context.Context, fingerprint string) string {
			address, _ := netapi.FindHost(ctx, fingerprint, 3*time.Second)
			return address
		},
		browse: func(ctx context.Context, each func(netapi.NearbyHost)) error {
			return netapi.BrowseHosts(ctx, browseFor, each)
		},
		own: func() string { return netapi.StoredFingerprint(hostctl.Dir(configDir)) },
	}
}

// List is every computer known, by name.
func (c *Computers) List() ([]Computer, error) {
	hosts, err := c.known.List()
	if err != nil {
		return nil, err
	}
	out := make([]Computer, len(hosts))
	for i, known := range hosts {
		out[i] = computer(known)
	}
	return out, nil
}

// Find is the computer with this ID, name or address.
func (c *Computers) Find(who string) (Computer, error) {
	known, err := c.get(who)
	if err != nil {
		return Computer{}, err
	}
	return computer(known), nil
}

func (c *Computers) get(who string) (host.Known, error) {
	hosts, err := c.known.List()
	if err != nil {
		return host.Known{}, err
	}
	for _, known := range hosts {
		if computer(known).ID == who {
			return known, nil
		}
	}
	known, err := c.known.Find(who)
	if errors.Is(err, host.ErrUnknownHost) {
		return known, &Error{Kind: Unknown, Computer: who, Message: fmt.Sprintf("This computer is not paired with %s", who)}
	}
	return known, err
}

// Forget drops a computer. That one still lists this one until it is removed
// there.
func (c *Computers) Forget(id string) error {
	known, err := c.get(id)
	if err != nil {
		return err
	}
	return c.known.Forget(known.Address)
}

// DeviceName is what this computer was last called when pairing, and otherwise
// its own name.
func (c *Computers) DeviceName() string {
	if data, err := os.ReadFile(filepath.Join(c.dir, "device-name")); err == nil {
		if name := strings.TrimSpace(string(data)); name != "" {
			return name
		}
	}
	return hostctl.ComputerName()
}

// ParsePairing is the address and code in what a person pasted: the whole
// `obey-voice connect … --code …` command, or the two alone in either order.
// Either is "" when it is not there.
func ParsePairing(text string) (address, code string) {
	words := strings.Fields(text)
	for i, word := range words {
		word = strings.Trim(word, "`'\"")
		switch value, isCode := strings.CutPrefix(word, "--code="); {
		case isCode:
			code = value
		case word == "connect" || strings.HasPrefix(word, "-"):
		case host.IsCode(word):
			code = word
		case i+1 < len(words) && words[i+1] == "connect":
			// The program.
		case address == "":
			address = word
		}
	}
	return address, code
}

// Pair adds the computer at an address, using the code it shows. device is
// what this one is called there. It is not let in yet: see WaitAllowed.
func (c *Computers) Pair(ctx context.Context, address, code, device string) (Computer, error) {
	known, err := host.Pair(ctx, address, code, device)
	if err != nil {
		return Computer{}, explain(err, strings.TrimSpace(address))
	}
	return c.keep(known, device)
}

func (c *Computers) keep(known host.Known, device string) (Computer, error) {
	// Pairing again, at another address, replaces it.
	if before, err := c.get(computer(known).ID); err == nil && before.Address != known.Address {
		if err := c.known.Forget(before.Address); err != nil {
			return Computer{}, err
		}
	}
	if err := c.known.Save(known); err != nil {
		return Computer{}, err
	}
	// Only a suggestion for the next time.
	_ = os.WriteFile(filepath.Join(c.dir, "device-name"), []byte(device+"\n"), 0o600)
	return computer(known), nil
}

// allowedEvery is how often a computer is asked whether it lets this one in.
const allowedEvery = 2 * time.Second

// WaitAllowed returns once someone at the computer has allowed this one, and
// goes on through a network that comes and goes. An error is ctx ending, or a
// reason that waiting will not change.
func (c *Computers) WaitAllowed(ctx context.Context, id string) error {
	for {
		_, err := c.Look(ctx, id)
		if err == nil {
			return nil
		}
		why, ok := errors.AsType[*Error](err)
		if !ok || why.Kind != NotAllowed && !why.Temporary() {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(allowedEvery):
		}
	}
}

// There is what a computer has for this one.
type There struct {
	Computer Computer `json:"computer"`
	// Open are this computer's own conversations that are running, the
	// newest first. One with no Links was left, and waits to be gone back to.
	Open []host.Conversation `json:"open"`
	// Saved are the ones that can be opened again, whichever device had
	// them, the newest first.
	Saved []host.Saved `json:"saved"`
}

// Left is the conversation that this computer left open, if there is one. One
// that is typed only has no sound to give, so it is not the answer for sound.
func (t There) Left(sound bool) (host.Conversation, bool) {
	for _, open := range t.Open {
		if open.Links == 0 && !(sound && open.Text) {
			return open, true
		}
	}
	return host.Conversation{}, false
}

// Look asks a computer what it has. The error is an *Error when it is the
// computer, or the way to it, that says no.
func (c *Computers) Look(ctx context.Context, id string) (There, error) {
	var there There
	err := c.reach(ctx, id, func(client *host.Client, known host.Known) error {
		running, err := client.Conversations(ctx)
		if err != nil {
			return err
		}
		saved, err := client.Saved(ctx)
		if err != nil {
			return err
		}
		there = There{Computer: computer(known), Open: []host.Conversation{}, Saved: saved}
		for i := len(running) - 1; i >= 0; i-- {
			if running[i].Yours {
				there.Open = append(there.Open, running[i])
			}
		}
		return nil
	})
	return there, err
}

// findAgain is how long after looking for a computer on the local network it
// is worth looking again.
const findAgain = 15 * time.Second

// reach asks a computer something. Computers change address: one that does not
// answer is looked for on the local network, and one that answers with the
// same certificate is the same computer.
func (c *Computers) reach(ctx context.Context, id string, ask func(*host.Client, host.Known) error) error {
	known, err := c.get(id)
	if err != nil {
		return err
	}
	try := func(known host.Known) error {
		client, err := host.NewClient(known)
		if err != nil {
			return err
		}
		return ask(client, known)
	}
	err = try(known)
	if _, refused := errors.AsType[*host.Refusal](err); err == nil || refused || ctx.Err() != nil {
		return explain(err, known.Name)
	}
	if !c.searchNow(id) {
		return explain(err, known.Name)
	}
	address := c.find(ctx, known.Fingerprint())
	if address == "" || address == known.Address {
		return explain(err, known.Name)
	}
	moved := known
	moved.Address = address
	if again := try(moved); again != nil {
		if _, refused := errors.AsType[*host.Refusal](again); !refused {
			return explain(err, known.Name)
		}
		err = again
	} else {
		err = nil
	}
	// It answered as itself, whatever it said.
	if _, moveErr := c.known.Move(known, address); moveErr != nil && err == nil {
		return fmt.Errorf("remember the new address of %s: %w", known.Name, moveErr)
	}
	return explain(err, known.Name)
}

func (c *Computers) searchNow(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.looked[id]) < findAgain {
		return false
	}
	c.looked[id] = time.Now()
	return true
}

// Conversation is one open on another computer.
type Conversation struct {
	ID       string   `json:"id"`
	Computer Computer `json:"computer"`

	client *host.Client
}

// Start opens a conversation there: a new one, or a saved one.
func (c *Computers) Start(ctx context.Context, id string, want host.StartRequest) (*Conversation, error) {
	var opened *Conversation
	err := c.reach(ctx, id, func(client *host.Client, known host.Known) error {
		conversation, err := client.Start(ctx, want)
		opened = &Conversation{ID: conversation, Computer: computer(known), client: client}
		return err
	})
	if err != nil {
		return nil, err
	}
	return opened, nil
}

// Return goes back to a conversation that is running: There.Open.
func (c *Computers) Return(ctx context.Context, id, conversation string) (*Conversation, error) {
	var opened *Conversation
	err := c.reach(ctx, id, func(client *host.Client, known host.Known) error {
		running, err := client.Conversations(ctx)
		if err != nil {
			return err
		}
		for _, one := range running {
			if one.ID == conversation && one.Yours {
				if err := client.Return(ctx, conversation); err != nil {
					return err
				}
				opened = &Conversation{ID: conversation, Computer: computer(known), client: client}
				return nil
			}
		}
		return &host.Refusal{Status: http.StatusNotFound, Code: host.CodeNoConversation, Message: "that conversation has ended"}
	})
	return opened, err
}

// Link connects to the conversation. There can be several links to one, and
// each fails by itself when the network goes.
func (c *Conversation) Link(ctx context.Context) (net.Conn, error) {
	link, err := c.client.Link(ctx, c.ID)
	return link, explain(err, c.Computer.Name)
}

// Kind is what stands in the way, for a program to act on.
type Kind string

const (
	Unknown       Kind = "unknown"        // not paired with a computer of that name
	BadCode       Kind = "bad_code"       // the code is wrong, used or expired
	BadForm       Kind = "bad_form"       // not an address, or not a code
	NotAllowed    Kind = "not_allowed"    // paired, and nobody there has allowed it yet
	Unpaired      Kind = "unpaired"       // that computer has removed this one
	Ended         Kind = "ended"          // the conversation is over
	OpenElsewhere Kind = "open_elsewhere" // another device has that saved conversation
	OtherComputer Kind = "other_computer" // something else is at that address
	Unreachable   Kind = "unreachable"    // off, or no network to it
	Busy          Kind = "busy"           // it answered that it cannot now
	Refused       Kind = "refused"        // it said no, and Message is why
	Version       Kind = "version"        // the two programs do not go together
	Disconnected  Kind = "disconnected"   // a person there closed this one's windows

	// Of a request to be added.
	NotOpen  Kind = "not_open" // nobody there has the screen open that shows it
	Waiting  Kind = "waiting"  // another device is asking there
	Declined Kind = "declined" // the person there did not allow it
	Expired  Kind = "expired"  // nobody there answered in time
	Older    Kind = "older"    // it can only take an address and a code
	Tampered Kind = "tampered" // the way to it is not to be trusted
)

// Error is why another computer cannot be used. Message is a sentence for the
// person, with no command in it.
type Error struct {
	Kind     Kind   `json:"kind"`
	Computer string `json:"computer"`
	Message  string `json:"message"`
	// Command is what to run on the other computer, where one would help.
	Command string `json:"command,omitempty"`
	err     error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.err }

// Temporary says whether the same thing asked again may work.
func (e *Error) Temporary() bool { return e.Kind == Unreachable || e.Kind == Busy }

// Final says whether a window that is reconnecting should give up. A computer
// that is starting again, or an address that another has for now, are no reason.
func (e *Error) Final() bool { return !e.Temporary() && e.Kind != OtherComputer }

func explain(err error, name string) error {
	if err == nil {
		return nil
	}
	if _, done := errors.AsType[*Error](err); done || errors.Is(err, context.Canceled) {
		return err
	}
	e := &Error{Computer: name, err: err}
	say := func(kind Kind, format string, args ...any) error {
		e.Kind, e.Message = kind, fmt.Sprintf(format, args...)
		return e
	}
	if refusal, ok := errors.AsType[*host.Refusal](err); ok {
		e.Command = refusal.Command
		switch {
		case refusal.Code == host.CodeNotGranted:
			return say(NotAllowed, "%s has not allowed this device yet", name)
		case refusal.Code == host.CodeUnpaired:
			return say(Unpaired, "%s has removed this device. Pair with it again", name)
		case refusal.Code == host.CodeNoConversation:
			return say(Ended, "The conversation on %s has ended. If anything was said, it is saved there", name)
		case refusal.Code == host.CodeBadCode:
			return say(BadCode, "That code is wrong, or has been used or expired. Get a new one from the other computer")
		case refusal.Code == host.CodeDisconnected:
			return say(Disconnected, "%s disconnected this device. The conversation is still open there for ten minutes, and you can go back to it", name)
		case refusal.Code == host.CodeNotOpen:
			return say(NotOpen, "On %s, open Obey Voice and choose Use on another device. Then try again", name)
		case refusal.Code == host.CodeAskedAlready:
			return say(Waiting, "Another device is asking %s now. Try again in a moment", name)
		case refusal.Code == host.CodeDeclined:
			return say(Declined, "%s did not allow this device", name)
		case refusal.Code == host.CodeExpired:
			return say(Expired, "Nobody at %s answered in time. Try again", name)
		case refusal.Code == host.CodeStopping:
			return say(Busy, "%s is being turned off", name)
		case refusal.Code == host.CodeOpenElsewhere:
			return say(OpenElsewhere, "%s", sentence(refusal.Message))
		case refusal.Status == http.StatusTooManyRequests || refusal.Status >= http.StatusInternalServerError:
			return say(Busy, "%s cannot do that now: %s", name, refusal.Message)
		}
		return say(Refused, "%s", sentence(refusal.Message))
	}
	switch {
	case errors.Is(err, host.ErrCodeForm):
		return say(BadForm, "That is not a whole code. It looks like 482913-XXXX-XXXX-XXXX-XXXX")
	case errors.Is(err, host.ErrAddressForm):
		return say(BadForm, "%s", sentence(err.Error()))
	case errors.Is(err, host.ErrClock):
		return say(Unreachable, "%s", sentence(host.ErrClock.Error()))
	case errors.Is(err, host.ErrOlderHost):
		return say(Older, "%s has an older version of Obey Voice. Update it, or use an address and code", name)
	case errors.Is(err, host.ErrTampered):
		return say(Tampered, "%s did not answer as it should, so nothing was shared. Something may be in between. Use an address and code", name)
	case errors.Is(err, host.ErrOtherComputer):
		return say(OtherComputer, "A different computer answered at that address, so nothing was sent to it. Check the address and the code")
	}
	return say(Unreachable, "%s did not answer. It may be asleep or off. Check that it is awake, that other devices may connect to it, and that both are on the same network", name)
}

func sentence(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

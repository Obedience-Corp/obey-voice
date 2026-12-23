package host

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// A device asks to be added with GET /v1/ask, a WebSocket that is open for as
// long as it waits. Both ends show six digits, and a person sees that they are
// the same before allowing it.
//
// The digits come from the certificate that each end sees and a random number
// from each. The host commits to its number before it learns the device's, so
// someone in between, who has to use a certificate of their own, cannot choose
// numbers that make the two ends show the same digits.

const (
	// askTime is how long a person has to answer.
	askTime = 2 * time.Minute
	// askStep is how long the other end has for each message of its own.
	askStep = 5 * time.Second
	// asksAMinute limits how often someone in between can try for the same
	// digits. Each try is one in a million, and a person sees it.
	asksAMinute = 6

	numberSize = 32
)

// askMessage is every message of a request. In order: the host's Commitment,
// the device's Number and DeviceName, the host's Number, the host's Paired or
// Refusal, and the device's Received.
type askMessage struct {
	Commitment []byte   `json:"commitment,omitempty"`
	Number     []byte   `json:"number,omitempty"`
	DeviceName string   `json:"device_name,omitempty"`
	Paired     *paired  `json:"paired,omitempty"`
	Refusal    *Refusal `json:"refusal,omitempty"`
	Received   bool     `json:"received,omitempty"`
}

func newNumber() []byte {
	number := make([]byte, numberSize)
	_, _ = rand.Read(number)
	return number
}

func commitment(number []byte) []byte {
	sum := sha256.Sum256(append([]byte("obey-voice add device: commitment\n"), number...))
	return sum[:]
}

func opens(commit, number []byte) bool {
	return len(number) == numberSize && subtle.ConstantTimeCompare(commit, commitment(number)) == 1
}

// digitsFor is what an end shows. certificate is the one that end sees, in DER.
func digitsFor(certificate, hostNumber, deviceNumber []byte, deviceName string) string {
	h := sha256.New()
	h.Write([]byte("obey-voice add device: digits\n"))
	seen := sha256.Sum256(certificate)
	for _, part := range [][]byte{seen[:], hostNumber, deviceNumber, []byte(deviceName)} {
		_ = binary.Write(h, binary.BigEndian, uint32(len(part)))
		h.Write(part)
	}
	return fmt.Sprintf("%06d", binary.BigEndian.Uint64(h.Sum(nil))%1_000_000)
}

// Request is a device that asks to be added, as the person at the host sees it.
type Request struct {
	ID string `json:"id"`
	// Name is what it calls itself, and no proof of what it is.
	Name    string    `json:"name"`
	Digits  string    `json:"digits"`
	Expires time.Time `json:"expires"`
}

// Requests are taken one at a time, and only while a screen that shows them is
// open at the host.
type Requests struct {
	budget *netapi.RateLimiter
	wait   time.Duration

	mu      sync.Mutex
	screens int
	stopped bool
	now     *asking
}

type asking struct {
	shown    *Request // nil until there are digits
	answered bool
	answer   chan answerTo
	end      context.CancelCauseFunc
}

type answerTo struct {
	allow bool
	done  chan error
}

// NewRequests takes none until Attend.
func NewRequests() *Requests {
	return &Requests{budget: netapi.NewRateLimiter(asksAMinute, time.Minute), wait: askTime}
}

// Attend has requests taken until leave is called: a screen that shows them is
// open. The last to leave ends the one there is.
func (r *Requests) Attend() (leave func()) {
	r.mu.Lock()
	r.screens++
	r.mu.Unlock()
	return sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.screens--; r.screens == 0 && r.now != nil && !r.now.answered {
			r.now.end(refusalNotOpen)
		}
	})
}

// Now is the request that waits for an answer, or nil.
func (r *Requests) Now() *Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now == nil || r.now.shown == nil || r.now.answered {
		return nil
	}
	shown := *r.now.shown
	return &shown
}

// ErrNotAsking is a request that is over: answered, given up or expired.
var ErrNotAsking = errors.New("that device is no longer asking. Nothing was allowed")

// Answer allows or refuses a request, for a person at this computer who
// compared its digits. The error is why an allowed device was not added.
func (r *Requests) Answer(ctx context.Context, id string, allow bool) error {
	r.mu.Lock()
	now := r.now
	if now == nil || now.shown == nil || now.shown.ID != id || now.answered {
		r.mu.Unlock()
		return ErrNotAsking
	}
	now.answered = true
	answer := answerTo{allow, make(chan error, 1)}
	now.answer <- answer
	r.mu.Unlock()
	select {
	case err := <-answer.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

var (
	refusalNotOpen = &Refusal{Status: http.StatusConflict, Code: CodeNotOpen, Message: "nobody has the screen for adding a device open"}
	refusalBusy    = &Refusal{Status: http.StatusConflict, Code: CodeAskedAlready, Message: "another device is asking now"}
	refusalOften   = &Refusal{Status: http.StatusTooManyRequests, Message: "devices have asked too often. Try again in a minute"}
	refusalStopped = &Refusal{Status: http.StatusServiceUnavailable, Code: CodeStopping, Message: "it is stopping"}
	refusalNo      = &Refusal{Status: http.StatusForbidden, Code: CodeDeclined, Message: "the person there did not allow this device"}
	refusalExpired = &Refusal{Status: http.StatusGone, Code: CodeExpired, Message: "nobody answered in time"}
)

func (r *Requests) begin(end context.CancelCauseFunc) (*asking, *Refusal) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.stopped:
		return nil, refusalStopped
	case r.screens == 0:
		return nil, refusalNotOpen
	case r.now != nil:
		return nil, refusalBusy
	case !r.budget.Allow("everyone"):
		return nil, refusalOften
	}
	r.now = &asking{answer: make(chan answerTo, 1), end: end}
	return r.now, nil
}

// finish makes room for the next. A person who answered as it ended is told.
func (r *Requests) finish(a *asking) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now != a {
		return
	}
	r.now = nil
	if a.answered {
		select {
		case late := <-a.answer:
			late.done <- ErrNotAsking
		default:
		}
	}
}

// stop takes no more. With onlyIdle it does nothing while there is one, and
// says so.
func (r *Requests) stop(onlyIdle bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now != nil {
		if onlyIdle {
			return false
		}
		r.now.end(refusalStopped)
	}
	r.stopped = true
	return true
}

func (r *Requests) idle() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now == nil
}

func (s *Server) ask(w http.ResponseWriter, r *http.Request) {
	over, end := context.WithCancelCause(r.Context())
	defer end(nil)
	asking, why := s.opts.Requests.begin(end)
	if why != nil {
		refuse(w, why)
		return
	}
	defer s.opts.Requests.finish(asking)
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(4 << 10)
	name, err := s.compare(r.Context(), ws, asking)
	if err == nil {
		s.decide(r.Context(), over, ws, asking, name)
	} else if refusal, ok := errors.AsType[*Refusal](err); ok {
		_ = tell(r.Context(), ws, askMessage{Refusal: refusal})
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}
}

// compare exchanges the numbers and shows the digits to the person here.
func (s *Server) compare(ctx context.Context, ws *websocket.Conn, asking *asking) (name string, err error) {
	number := newNumber()
	if err := tell(ctx, ws, askMessage{Commitment: commitment(number)}); err != nil {
		return "", err
	}
	theirs, err := hear(ctx, ws, askStep)
	if err != nil {
		return "", err
	}
	if name = PlainName(theirs.DeviceName); name == "" || len(theirs.Number) != numberSize {
		return "", &Refusal{Status: http.StatusBadRequest, Message: "a device needs a name and a number"}
	}
	if err := tell(ctx, ws, askMessage{Number: number}); err != nil {
		return "", err
	}
	digits := digitsFor(s.opts.Credentials.Certificate.Certificate[0], number, theirs.Number, theirs.DeviceName)
	s.opts.Requests.mu.Lock()
	asking.shown = &Request{ID: newID(), Name: name, Digits: digits, Expires: time.Now().Add(s.opts.Requests.wait)}
	s.opts.Requests.mu.Unlock()
	return name, nil
}

// decide waits for the person here. Nothing is stored or handed out before
// they allow it, and nothing is left of a device that did not receive its key.
func (s *Server) decide(ctx, over context.Context, ws *websocket.Conn, asking *asking, name string) {
	over, cancel := context.WithTimeoutCause(over, s.opts.Requests.wait, refusalExpired)
	defer cancel()
	alive, gone := context.WithCancel(ctx)
	defer gone()
	received := make(chan bool, 1)
	go func() {
		// A device says nothing more until it has its key. What ends this
		// before then is a device that gave up or disappeared.
		message, err := hear(alive, ws, askTime+4*askStep)
		received <- err == nil && message.Received
		gone()
	}()
	go func() {
		if keepAlive(alive, ws) != nil {
			gone()
		}
	}()
	no := func(why error) {
		// The next need not wait until this one has hung up.
		s.opts.Requests.finish(asking)
		refusal, _ := errors.AsType[*Refusal](why)
		if refusal != nil && tell(alive, ws, askMessage{Refusal: refusal}) == nil {
			_ = ws.Close(websocket.StatusNormalClosure, "")
		}
	}
	var answer answerTo
	select {
	case <-alive.Done():
		return
	case <-over.Done():
		no(context.Cause(over))
		return
	case answer = <-asking.answer:
	}
	if !answer.allow {
		answer.done <- nil
		no(refusalNo)
		return
	}
	if alive.Err() != nil {
		answer.done <- ErrNotAsking
		return
	}
	device, err := s.opts.Credentials.AddAllowedDevice(name)
	if err != nil {
		answer.done <- err
		no(&Refusal{Status: http.StatusInternalServerError, Message: "it could not add this device"})
		return
	}
	added := Device{ID: device.ID, Name: name}
	err = tell(alive, ws, askMessage{Paired: &paired{Token: device.Token, Host: s.opts.Name, Device: added}})
	if err == nil {
		select {
		case ok := <-received:
			if !ok {
				err = ErrNotAsking
			}
		case <-time.After(askStep):
			err = ErrNotAsking
		}
	}
	if err != nil {
		answer.done <- errors.Join(ErrNotAsking, netapi.RemoveDevice(s.opts.Credentials.Dir, device.ID))
		return
	}
	s.opts.On(Event{Added, added})
	answer.done <- nil
}

func tell(ctx context.Context, ws *websocket.Conn, message askMessage) error {
	ctx, cancel := context.WithTimeout(ctx, askStep)
	defer cancel()
	return wsjson.Write(ctx, ws, message)
}

func hear(ctx context.Context, ws *websocket.Conn, wait time.Duration) (message askMessage, err error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	err = wsjson.Read(ctx, ws, &message)
	return message, err
}

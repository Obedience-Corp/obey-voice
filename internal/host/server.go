package host

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coder/websocket"

	"github.com/Obedience-Corp/obey-voice/internal/localsocket"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// Options configures a Server. All of it is required, except List, On,
// Requests, Meetings, Personas, Settings and Blocked.
type Options struct {
	Credentials *netapi.Credentials
	// Requests are the devices that ask to be added.
	Requests *Requests
	// Name is what this host calls itself to a device.
	Name string
	// Program is the command that a person types on this computer, for the
	// commands a refusal tells them to run.
	Program string
	// Command is the process for a conversation. The host sets its standard
	// streams: when standard input closes it must save and end.
	Command func(Spec) *exec.Cmd
	// Claims is where conversation processes say what they have open.
	Claims Claims
	// Latest is the ID of the newest saved conversation, or "", and Saved
	// whether one can be opened.
	Latest func() string
	Saved  func(id string) error
	// List is the saved conversations, the newest first.
	List func() []Saved
	// Meetings is nil where recordings are not taken from devices.
	Meetings *Meetings
	// Personas is nil where devices do not change them.
	Personas *Personas
	// Settings is nil where devices do not change them.
	Settings *Settings
	// WorkDir checks a folder a device asked to work in.
	WorkDir func(dir string) error
	// Blocked is why nothing that reads the models can work now, or "". It is
	// nil where that is not known.
	Blocked func() string
	// On is told what happens, for the person at the host. It must return
	// promptly.
	On func(Event)
}

// Event is something that happened at the host.
type Event struct {
	What   string
	Device Device
}

// What an Event says happened.
const (
	Paired  = "paired"  // a device used the code, which now needs replacing
	Opened  = "opened"  // a device started a conversation
	Closed  = "closed"  // one of its conversations ended
	Removed = "removed" // a device lost its access with a conversation open
	Added   = "added"   // a device asked, and a person here allowed it

	Disconnected = "disconnected" // a person here closed a device's windows
)

// Server is the host.
type Server struct {
	opts    Options
	limiter *netapi.RateLimiter
	// pairing is one budget for every address together: the code is short,
	// and addresses are free.
	pairing  *netapi.RateLimiter
	recorder *recorder
	samples  *samples

	mu            sync.Mutex
	conversations map[string]*conversation
	stopping      bool
	starting      sync.WaitGroup
	beginning     int                   // conversations being started
	listeners     map[net.Listener]bool // those Serve answers on
	serve         func(net.Listener)    // nil until Serve
}

// New is a host that is not listening yet.
func New(opts Options) *Server {
	if opts.On == nil {
		opts.On = func(Event) {}
	}
	if opts.Requests == nil {
		opts.Requests = NewRequests()
	}
	var takes *recorder
	if opts.Meetings != nil {
		takes = newRecorder(*opts.Meetings, filepath.Join(opts.Credentials.Dir, "logs"))
	}
	return &Server{
		recorder:      takes,
		samples:       newSamples(opts.Personas),
		opts:          opts,
		limiter:       netapi.NewRateLimiter(30, 10*time.Second),
		pairing:       netapi.NewRateLimiter(10, 10*time.Second),
		conversations: make(map[string]*conversation),
		listeners:     make(map[net.Listener]bool),
	}
}

// Conversations are the ones running now, oldest first.
func (s *Server) Conversations() []Conversation {
	out := []Conversation{}
	for _, c := range s.running() {
		if !c.over() {
			out = append(out, Conversation{ID: c.id, Device: c.device, Started: c.started, Links: c.linked(), Text: c.text})
		}
	}
	slices.SortFunc(out, func(a, b Conversation) int { return a.Started.Compare(b.Started) })
	return out
}

// Disconnect closes the windows a device has open, and says how many
// conversations had one. The device stays allowed. Its conversations wait as
// they do when a window is closed, and none is connected again until the
// person at the device goes back to it.
func (s *Server) Disconnect(device string) int {
	cut := 0
	for _, c := range s.running() {
		if c.device.ID == device && c.disconnect() {
			if cut++; cut == 1 {
				s.opts.On(Event{Disconnected, c.device})
			}
		}
	}
	return cut
}

// RefuseIfIdle has the server start no more conversations, when none is open or
// being started, no recording is worked on and no device asks to be added. It is for a host about to end that must interrupt nobody.
func (s *Server) RefuseIfIdle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.conversations) > 0 || s.beginning > 0 || s.recorder.busy() || !s.opts.Requests.stop(true) {
		return false
	}
	s.stopping = true
	return true
}

// Add has a running Serve answer on one more listener.
func (s *Server) Add(listener net.Listener) { s.Swap(nil, listener) }

// Swap has a running Serve answer on another listener in place of one of its
// own, for a computer whose address has changed. Links on the old address are
// left to end by themselves.
func (s *Server) Swap(old, now net.Listener) {
	s.mu.Lock()
	serve := s.serve
	if s.stopping || serve == nil {
		s.mu.Unlock()
		_ = now.Close()
		return
	}
	delete(s.listeners, old)
	s.listeners[now] = true
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	serve(now)
}

// accessEvery is how soon taking a device's access away cuts it off.
const accessEvery = 200 * time.Millisecond

// Serve answers on every listener until ctx ends, and then has every
// conversation save and end.
func (s *Server) Serve(ctx context.Context, listeners ...net.Listener) error {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/pair", s.pair)
	mux.HandleFunc("GET /v1/ask", s.ask)
	mux.HandleFunc("POST /v1/conversations", s.allowed(s.start))
	mux.HandleFunc("GET /v1/conversations", s.allowed(s.list))
	mux.HandleFunc("GET /v1/conversations/{id}/link", s.allowed(s.link))
	mux.HandleFunc("POST /v1/conversations/{id}/return", s.allowed(s.goBack))
	mux.HandleFunc("GET /v1/saved", s.allowed(s.saved))
	s.meetings(mux)
	s.personas(mux)
	s.settings(mux)
	server := &http.Server{
		Handler:           s.limited(mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		TLSConfig:         s.opts.Credentials.TLSConfig(),
		// A device that finds another certificate than its own hangs up, and
		// so does every scanner. None of it is the host's news.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	watching, stopWatching := context.WithCancel(context.WithoutCancel(ctx))
	defer stopWatching()
	go s.watchAccess(watching)
	making := make(chan struct{})
	go func() {
		defer close(making)
		if s.recorder != nil {
			s.recorder.run(ctx)
		}
	}()

	failed := make(chan error, 1)
	serve := func(listener net.Listener) {
		go func() {
			err := server.ServeTLS(listener, "", "")
			s.mu.Lock()
			wanted := s.listeners[listener]
			s.mu.Unlock()
			if wanted {
				select {
				case failed <- err:
				default:
				}
			}
		}()
	}
	s.mu.Lock()
	s.serve = serve
	for _, listener := range listeners {
		s.listeners[listener] = true
	}
	s.mu.Unlock()
	for _, listener := range listeners {
		serve(listener)
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	// The conversations say goodbye over links the server is still carrying,
	// so they end first.
	s.samples.end()
	s.endAll()
	_ = server.Close()
	if ctx.Err() != nil {
		<-making
	}
	return err
}

func (s *Server) endAll() {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	s.opts.Requests.stop(false)
	s.starting.Wait()
	var wg sync.WaitGroup
	for _, c := range s.running() {
		wg.Go(func() { c.end() })
	}
	wg.Wait()
	// The last line each sent still has to cross.
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if !slices.ContainsFunc(s.running(), func(c *conversation) bool { return c.linked() > 0 }) && s.opts.Requests.idle() {
			return
		}
	}
}

func (s *Server) running() []*conversation {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := make([]*conversation, 0, len(s.conversations))
	for _, c := range s.conversations {
		all = append(all, c)
	}
	return all
}

// watchAccess ends the conversations of a device that is no longer paired or
// granted. The commands a conversation has running end with it.
func (s *Server) watchAccess(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(accessEvery):
		}
		allowed := make(map[string]bool)
		for _, c := range s.running() {
			ok, known := allowed[c.device.ID]
			if !known {
				ok = s.hasAccess(c.device.ID)
				allowed[c.device.ID] = ok
			}
			if !ok && c.sever(errNoAccess) {
				s.opts.On(Event{Removed, c.device})
				go c.end()
			}
		}
	}
}

var errNoAccess = errors.New("this device's access was removed")

func (s *Server) hasAccess(device string) bool {
	if !s.opts.Credentials.Paired(device) {
		return false
	}
	ok, err := netapi.PermitFull.Allowed(s.opts.Credentials.Dir, device)
	return err == nil && ok
}

func (s *Server) limited(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.limiter.Allow(r.RemoteAddr) {
			refuse(w, &Refusal{Status: http.StatusTooManyRequests, Message: "too many requests. Try again in a few seconds"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// allowed lets a request through from a device that is paired and has been
// granted full access.
func (s *Server) allowed(next func(http.ResponseWriter, *http.Request, Device)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		info, ok := s.opts.Credentials.RequestDevice(r)
		if !ok {
			refuse(w, &Refusal{Status: http.StatusUnauthorized, Code: CodeUnpaired, Message: "this device is not paired with " + s.opts.Name})
			return
		}
		if !s.hasAccess(info.ID) {
			refuse(w, &Refusal{Status: http.StatusForbidden, Code: CodeNotGranted,
				Message: "this device is paired with " + s.opts.Name + ", but has not been allowed to use it",
				Command: s.opts.Program + " host devices grant " + info.ID})
			return
		}
		next(w, r, Device{ID: info.ID, Name: info.DeviceName})
	}
}

func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	if !s.pairing.Allow("everyone") {
		refuse(w, &Refusal{Status: http.StatusTooManyRequests, Message: "too many pairing attempts. Try again in a few seconds"})
		return
	}
	var body pairRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		refuse(w, &Refusal{Status: http.StatusBadRequest, Message: "malformed request"})
		return
	}
	name := PlainName(body.DeviceName)
	if name == "" {
		// Without one, pairing would hand out the token that names nobody.
		refuse(w, &Refusal{Status: http.StatusBadRequest, Message: "a device needs a name"})
		return
	}
	token, id, err := s.opts.Credentials.ExchangePairingCodeForDevice(body.Code, name)
	if err != nil {
		refuse(w, &Refusal{Status: http.StatusUnauthorized, Code: CodeBadCode, Message: "that pairing code is wrong, or has been used or expired. Get a new one from the host"})
		return
	}
	device := Device{ID: id, Name: name}
	s.opts.On(Event{Paired, device})
	reply(w, http.StatusOK, paired{Token: token, Host: s.opts.Name, Device: device})
}

// PlainName is a name fit to print, short and on one line: it is shown on the
// screens of both computers, and anyone on the network can choose it.
func PlainName(name string) string {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, name)), " ")
	if runes := []rune(name); len(runes) > 40 {
		name = string(runes[:40])
	}
	return name
}

func (s *Server) list(w http.ResponseWriter, _ *http.Request, by Device) {
	running := s.Conversations()
	for i := range running {
		running[i].Yours = running[i].Device.ID == by.ID
	}
	reply(w, http.StatusOK, conversationList{running})
}

func (s *Server) saved(w http.ResponseWriter, _ *http.Request, by Device) {
	out := savedList{Saved: []Saved{}}
	if s.opts.List != nil {
		out.Saved = append(out.Saved, s.opts.List()...)
	}
	out.Saved = out.Saved[:min(len(out.Saved), savedLimit)]
	for i := range out.Saved {
		if holder, held := s.opts.Claims.Holder(out.Saved[i].ID); held {
			out.Saved[i].OpenOn, out.Saved[i].Yours = holder.Device.Name, holder.Device.ID == by.ID
		}
	}
	reply(w, http.StatusOK, out)
}

func (s *Server) start(w http.ResponseWriter, r *http.Request, by Device) {
	var body StartRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		refuse(w, &Refusal{Status: http.StatusBadRequest, Message: "malformed request"})
		return
	}
	id, err := s.open(r.Context(), by, body)
	if err != nil {
		var refusal *Refusal
		if !errors.As(err, &refusal) {
			refusal = &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
		}
		refuse(w, refusal)
		return
	}
	reply(w, http.StatusOK, started{ID: id})
}

// blocked refuses what would wait for the models without an end.
func (s *Server) blocked() error {
	if s.opts.Blocked == nil {
		return nil
	}
	if why := s.opts.Blocked(); why != "" {
		return &Refusal{Status: http.StatusServiceUnavailable, Code: CodeWaitsForAccess, Message: why}
	}
	return nil
}

func (s *Server) open(ctx context.Context, by Device, want StartRequest) (string, error) {
	bad := func(message string) error { return &Refusal{Status: http.StatusBadRequest, Message: message} }
	saved := want.Resume
	switch {
	case want.Resume != "" && want.Continue:
		return "", bad("resume one conversation or continue the latest, not both")
	case (want.Resume != "" || want.Continue) && (want.WorkDir != "" || want.Persona != ""):
		return "", bad("a saved conversation keeps its own folder and persona")
	case want.Continue:
		if saved = s.opts.Latest(); saved == "" {
			return "", bad("there is no saved conversation to continue")
		}
	}
	if saved != "" {
		if err := s.opts.Saved(saved); err != nil {
			return "", bad(fmt.Sprintf("cannot open conversation %q: %v", saved, err))
		}
		if holder, held := s.opts.Claims.Holder(saved); held {
			if holder.Device.ID == by.ID {
				if c := s.find(holder.Conversation, by); c != nil {
					c.reopen()
					return holder.Conversation, nil
				}
			}
			return "", &Refusal{Status: http.StatusConflict, Code: CodeOpenElsewhere, Message: "that conversation is open on " + holder.Device.Name + ". End it there first"}
		}
	}
	if want.WorkDir != "" {
		if err := s.opts.WorkDir(want.WorkDir); err != nil {
			return "", bad(err.Error())
		}
	}

	if err := s.blocked(); err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return "", &Refusal{Status: http.StatusServiceUnavailable, Message: s.opts.Name + " is stopping"}
	}
	s.starting.Add(1)
	s.beginning++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.beginning--
		s.mu.Unlock()
		s.starting.Done()
	}()

	id := newID()
	spec := Spec{ID: id, Socket: conversationSocket(id), Device: by, Session: saved, WorkDir: want.WorkDir, Persona: want.Persona, Text: want.Text}
	logs := filepath.Join(s.opts.Credentials.Dir, "logs", time.Now().Format("20060102-150405")+"-"+id+".log")
	c, err := begin(ctx, s.opts.Command(spec), spec, logs)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.conversations[id] = c
	s.mu.Unlock()
	s.opts.On(Event{Opened, by})
	go func() {
		<-c.done
		s.mu.Lock()
		delete(s.conversations, id)
		s.mu.Unlock()
		s.opts.On(Event{Closed, by})
	}()
	return id, nil
}

func newID() string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// find is a running conversation of the device's own.
func (s *Server) find(id string, by Device) *conversation {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.conversations[id]; c != nil && c.device.ID == by.ID {
		return c
	}
	return nil
}

func (s *Server) goBack(w http.ResponseWriter, r *http.Request, by Device) {
	c := s.find(r.PathValue("id"), by)
	if c == nil {
		refuse(w, &Refusal{Status: http.StatusNotFound, Code: CodeNoConversation, Message: "that conversation has ended"})
		return
	}
	c.reopen()
	reply(w, http.StatusOK, struct{}{})
}

func (s *Server) link(w http.ResponseWriter, r *http.Request, by Device) {
	c := s.find(r.PathValue("id"), by)
	if c == nil {
		// The same answer for another device's conversation and for none.
		refuse(w, &Refusal{Status: http.StatusNotFound, Code: CodeNoConversation, Message: "that conversation has ended"})
		return
	}
	if c.closedHere() {
		refuse(w, &Refusal{Status: http.StatusForbidden, Code: CodeDisconnected,
			Message: s.opts.Name + " disconnected this device. The conversation is still open there"})
		return
	}
	socket, err := localsocket.Dial(r.Context(), c.socket)
	if err != nil {
		refuse(w, &Refusal{Status: http.StatusNotFound, Code: CodeNoConversation, Message: "that conversation has ended"})
		return
	}
	defer socket.Close()
	// Accept refuses a page from another site: its Origin is not this host.
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ctx, unlink := c.link(r.Context())
	defer unlink()
	_ = pump(ctx, ws, socket)
	// It was here until now, and not only when it connected.
	s.opts.Credentials.RequestDevice(r)
}

func refuse(w http.ResponseWriter, why *Refusal) {
	reply(w, cmp.Or(why.Status, http.StatusInternalServerError), why)
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

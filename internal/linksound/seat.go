// Package linksound is a conversation's microphone and speaker when they are
// on another device, over agentlink's sound lines. Seat is the conversation's
// end and Device the other one.
//
// The two ends run the same code a conversation on one computer runs: the
// device has the engine's own capture, echo removal and playback, and the
// conversation has its ring, recognition, name listening and interruption.
// What lies between them is a microphone's sound, bounded and never waited
// for, and the device's reports of what it has played.
package linksound

import (
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
)

const (
	// staleAfter is how late microphone sound may be, against the promptest
	// of it, before it is dropped. A network that stops for a while delivers
	// all of it at once when it comes back, and nobody is still saying it.
	staleAfter = time.Second
	// lostAfter is how much sound may be missing between two pieces before
	// they are not one sound: the device drops what it could not send.
	lostAfter = 200 * time.Millisecond
	// lagDrift lets the promptest arrival be forgotten slowly, by this much
	// for each unit of time: two computers' clocks do not run at one speed.
	lagDrift = 0.0005
	// relearnAfter is how long sound may keep arriving late before that is
	// taken to be how this network is: slow to answer is better than deaf.
	relearnAfter = 10 * time.Second
	// maxPiece is the most microphone sound one line may carry.
	maxPiece  = 2 * audio.SampleRate
	maxNotice = 400 // characters
	// echoTail is how long a device that does not remove echo is not
	// listened to after it has finished speaking: its loudspeaker is behind
	// its report, and the room rings.
	echoTail = 250 * time.Millisecond
	// hangUp is the silence heard when a device goes away, so that what
	// someone was saying ends there and does not run on into whatever is
	// said when it comes back.
	hangUp = 2 * time.Second
)

// Seat is the conversation's sound. It outlives the conversations built on
// it, as a computer's own microphone and speaker do.
type Seat struct {
	capture *audio.Capture
	front   *frontend
	player  *Player

	mu     sync.Mutex
	holder *hold

	followMu  sync.Mutex // held while followers are told, so in order
	followers map[int]Follower
	nextID    int
}

func NewSeat() *Seat { return newSeat(reportGrace) }

func newSeat(grace time.Duration) *Seat {
	s := &Seat{capture: audio.NewFedCapture(), front: &frontend{}, player: newPlayer(grace), followers: make(map[int]Follower)}
	s.capture.SetFrontend(s.front)
	return s
}

// Capture is the device's microphone. With no device in the seat it hears
// nothing.
func (s *Seat) Capture() *audio.Capture { return s.capture }

// Player is the device's loudspeaker.
func (s *Seat) Player() audio.Engine { return s.player }

// State is what has the seat.
type State struct {
	// Held is false with no device: nothing is heard or said.
	Held bool
	// EchoRemoved is whether the person can be heard over the device's own
	// speech, and so interrupt it.
	EchoRemoved bool
}

// Follower is a conversation built on the seat.
type Follower struct {
	// Changed is told what has the seat, at first and each time that changes.
	Changed func(State)
	// Notice is told, in words for the person, what is wrong with the sound.
	Notice func(string)
}

func (s *Seat) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder == nil {
		return State{}
	}
	return State{Held: true, EchoRemoved: s.holder.echoRemoved}
}

// Follow tells f until the returned function is called. No device waits for
// it, so it may take its time.
func (s *Seat) Follow(f Follower) (stop func()) {
	s.followMu.Lock()
	id := s.nextID
	s.nextID++
	s.followers[id] = f
	f.Changed(s.State())
	s.followMu.Unlock()
	return func() {
		s.followMu.Lock()
		delete(s.followers, id)
		s.followMu.Unlock()
	}
}

func (s *Seat) changed() {
	go func() {
		s.followMu.Lock()
		defer s.followMu.Unlock()
		// As it is by now: a device that came and went at once is told of
		// as whatever is so in the end.
		state := s.State()
		for _, f := range s.followers {
			f.Changed(state)
		}
	}()
}

func (s *Seat) notice(text string) {
	go func() {
		s.followMu.Lock()
		defer s.followMu.Unlock()
		for _, f := range s.followers {
			f.Notice(text)
		}
	}()
}

// Close ends the conversation's sound for good.
func (s *Seat) Close() {
	s.mu.Lock()
	holder := s.holder
	s.mu.Unlock()
	if holder != nil {
		holder.link.Cut()
	}
	_ = s.player.Close()
}

var _ agentlink.Sound = (*Seat)(nil)

// Take gives the device the seat. The newest to ask has it, but one that was
// cut off and only asks for it back does not take it from another.
func (s *Seat) Take(ask agentlink.Request, link *agentlink.SoundLink) (agentlink.Seated, error) {
	h, err := s.take(ask, link)
	if err != nil {
		return nil, err
	}
	return h, nil
}

func (s *Seat) take(ask agentlink.Request, link link) (*hold, error) {
	if ask.Client == "" {
		return nil, errors.New("a device that asks for the sound must say which it is")
	}
	s.mu.Lock()
	if ask.Resume && s.holder != nil && s.holder.client != ask.Client {
		s.mu.Unlock()
		return nil, agentlink.ErrSeatTaken
	}
	before := s.holder
	h := &hold{seat: s, link: link, client: ask.Client, echoRemoved: ask.EchoRemoved, began: time.Now()}
	s.holder = h
	if before != nil {
		s.hangUpLocked()
	}
	s.capture.NewSource()
	s.player.attach(link)
	s.mu.Unlock()
	if before != nil {
		before.link.Lost()
		if before.client != ask.Client {
			s.notice("The microphone and speaker are now those of the window that was opened last. To have them back in another, connect again there.")
		}
	}
	s.changed()
	return h, nil
}

func (s *Seat) leave(h *hold) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder != h {
		return
	}
	s.holder = nil
	s.player.attach(nil)
	s.hangUpLocked()
	s.changed()
}

// hangUpLocked has what was being said end here.
func (s *Seat) hangUpLocked() {
	s.front.set(heard{})
	quiet := make([]float32, audio.ChunkSize)
	for range int(hangUp * audio.SampleRate / time.Second / audio.ChunkSize) {
		s.capture.Feed(quiet, time.Now())
	}
}

// hold is one device's time in the seat. Its methods are called from the one
// goroutine that reads the device's connection.
type hold struct {
	seat        *Seat
	link        link
	client      string
	echoRemoved bool
	began       time.Time

	// lag is the least delay seen between the device hearing a sound and it
	// arriving here, on two clocks that began at different times: only how
	// much worse another is means anything.
	lag       time.Duration
	lagAt     time.Time
	lateSince time.Time
	heardTo   int64
	broken    bool // sound was dropped, and what comes next does not follow on
}

var _ agentlink.Seated = (*hold)(nil)

// Mic is a piece of microphone sound.
func (h *hold) Mic(r agentlink.Request) {
	now := time.Now()
	if len(r.PCM) < 2 || len(r.PCM) > 2*maxPiece || len(r.PCM)%2 != 0 {
		return
	}
	missed := time.Duration(r.At-h.heardTo)*time.Millisecond - pcmLength(len(r.PCM), audio.SampleRate)
	if h.heardTo != 0 && missed > lostAfter {
		h.broken = true
	}
	h.heardTo = r.At
	if h.late(r.At, now) {
		h.broken = true
		return
	}
	in := heard{pcm: fromPCM(r.PCM), gain: r.Gain, nearEnd: r.NearEnd}
	raw := in.pcm
	if len(r.Raw) == len(r.PCM) {
		raw = fromPCM(r.Raw)
	}
	if len(r.Residual) == len(r.PCM) {
		in.residual = fromPCM(r.Residual)
	}
	if !h.echoRemoved && h.seat.player.speaking(echoTail) {
		// It hears its own loudspeaker. Silence, and not nothing: time goes
		// on for whoever is listening.
		raw = make([]float32, len(raw))
		in = heard{pcm: raw}
	}

	s := h.seat
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder != h {
		return
	}
	if h.broken {
		h.broken = false
		s.capture.NewSource()
	}
	s.front.set(in)
	s.capture.Feed(raw, now)
}

func (h *hold) late(at int64, now time.Time) bool {
	lag := now.Sub(h.began) - time.Duration(at)*time.Millisecond
	if h.lagAt.IsZero() {
		h.lag = lag
	} else {
		h.lag += time.Duration(float64(now.Sub(h.lagAt)) * lagDrift)
	}
	h.lag, h.lagAt = min(h.lag, lag), now
	if lag-h.lag <= staleAfter {
		h.lateSince = time.Time{}
		return false
	}
	if h.lateSince.IsZero() {
		h.lateSince = now
	}
	if now.Sub(h.lateSince) > relearnAfter {
		h.lag, h.lateSince = lag, time.Time{}
		return false
	}
	return true
}

// Played is a report on a sound.
func (h *hold) Played(r agentlink.Request) { h.seat.player.played(h.link, r) }

// Notice is the device's word on its own microphone or speaker.
func (h *hold) Notice(text string) {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	if runes := []rune(text); len(runes) > maxNotice {
		text = string(runes[:maxNotice])
	}
	if text != "" {
		h.seat.notice(text)
	}
}

// Leave gives the seat up, if it is still this device's.
func (h *hold) Leave() { h.seat.leave(h) }

// heard is a piece of microphone sound as the device's front-end left it.
type heard struct {
	pcm      []float32
	residual []float32
	gain     float64
	nearEnd  bool
}

// frontend stands in the fed Capture for the front-end that ran on the
// device: it hands out what that one made of the sound.
type frontend struct {
	mu  sync.Mutex
	now heard
}

var (
	_ audio.Frontend         = (*frontend)(nil)
	_ audio.GainReporter     = (*frontend)(nil)
	_ audio.NearEndReporter  = (*frontend)(nil)
	_ audio.ResidualReporter = (*frontend)(nil)
)

func (f *frontend) set(h heard) {
	f.mu.Lock()
	f.now = h
	f.mu.Unlock()
}

func (f *frontend) get() heard {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *frontend) ProcessCapture(raw []float32) []float32 {
	if pcm := f.get().pcm; len(pcm) == len(raw) {
		return pcm
	}
	return raw
}

func (f *frontend) LastResidual() []float32 { return f.get().residual }
func (f *frontend) NearEnd() bool           { return f.get().nearEnd }

func (f *frontend) InputGain() float64 {
	if gain := f.get().gain; gain > 0 {
		return gain
	}
	return 1
}

func (f *frontend) PushPlaybackReference([]float32) {}
func (f *frontend) Close() error                    { return nil }

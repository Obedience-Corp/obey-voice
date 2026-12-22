package agentlink

import "errors"

// A conversation whose microphone and speaker are on another device keeps
// them on a connection of their own, so that a large picture never delays
// the voice. One connection at a time holds them, the audio seat.
//
//	device -> conversation: sound, sound_mic, sound_played, sound_notice
//	conversation -> device: seat, play, stop, volume, seat_lost
//
// The bare names "audio" and "mic" are already the desktop app's switches for
// the speaker and the microphone, on the same socket.

const (
	// MethodSound asks for the audio seat: Protocol, EchoRemoved, Client and
	// Resume. The answer is EventSeat, EventSeatLost or EventError.
	MethodSound = "sound"
	// MethodSoundMic is microphone sound: PCM and At, and Raw, Residual, Gain and
	// NearEnd from a device that removes echo.
	MethodSoundMic = "sound_mic"
	// MethodSoundPlayed reports on a sound: ID, What, Underruns, and Text saying
	// why one failed.
	MethodSoundPlayed = "sound_played"
	// MethodSoundNotice is something wrong with the device's sound, in Text,
	// for the person to read in the chat.
	MethodSoundNotice = "sound_notice"
)

const (
	EventSeat     = "seat"      // Seat: the seat is yours, open the microphone
	EventSeatLost = "seat_lost" // another device has the seat: close it
	EventPlay     = "play"      // Play
	EventStop     = "stop"      // Silence: drop sound that has not been heard, now
	EventVolume   = "volume"    // Seat, with a new Volume
)

// What a device reports of a sound.
const (
	PlayedStarted  = "started"
	PlayedFinished = "finished"
	PlayedFailed   = "failed"
)

// Seat is what the device that has just taken the seat is told.
type Seat struct {
	// Volume is the conversation's playback level, 1 for as it is.
	Volume float64 `json:"volume"`
}

// Play is a piece of one sound. Pieces arrive in order, and sounds play in
// the order they first arrive.
type Play struct {
	ID   uint64 `json:"id"`
	Rate int    `json:"rate,omitempty"`
	// PCM is S16LE mono at Rate.
	PCM []byte `json:"pcm,omitempty"`
	End bool   `json:"end,omitempty"`
}

// Silence names one sound to drop, or all of them when ID is zero. The
// device reports nothing about a sound it was told to drop.
type Silence struct {
	ID uint64 `json:"id,omitempty"`
}

// Sound is a conversation's sound: linksound.Seat.
type Sound interface {
	// Take gives the seat to the device at the other end of link.
	// ErrSeatTaken when it only asked to have back a seat another now holds.
	Take(ask Request, link *SoundLink) (Seated, error)
}

// Seated is one device's hold on the seat. None of it waits. Once another
// device has taken the seat, or after Leave, the rest does nothing.
type Seated interface {
	Mic(Request)
	Played(Request)
	Notice(text string)
	Leave()
}

// ErrSeatTaken is why a device that was cut off does not get the seat back.
var ErrSeatTaken = errors.New("another device has this conversation's sound now")

// errNoSound refuses a device that asks a typed-only conversation for sound.
var errNoSound = errors.New("this conversation is typed only")

// SetSound gives the agent's conversation a microphone and speaker on
// whichever device asks for them. Without it, asking is refused.
func (s *Server) SetSound(sound Sound) {
	s.mu.Lock()
	s.sound = sound
	s.mu.Unlock()
}

func (s *Server) takeSeat(c *client, ask Request) Seated {
	s.mu.Lock()
	sound := s.sound
	s.mu.Unlock()
	err := errNoSound
	if sound != nil {
		var seat Seated
		if seat, err = sound.Take(ask, &SoundLink{c}); err == nil {
			return seat
		}
	}
	if errors.Is(err, ErrSeatTaken) {
		c.queue(event(EventSeatLost, nil))
	} else {
		c.queue(event(EventError, err.Error()))
	}
	return nil
}

// SoundLink is the way to the device in the seat. Nothing here waits for it:
// lines are written as fast as it takes them, and a device that takes none
// for writeTimeout is cut off.
type SoundLink struct{ c *client }

// Seat tells the device it has the seat.
func (l *SoundLink) Seat(s Seat) { l.c.queueSound(0, event(EventSeat, s)) }

// Volume changes the conversation's playback level.
func (l *SoundLink) Volume(gain float64) { l.c.queueSound(0, event(EventVolume, Seat{Volume: gain})) }

// Play sends a piece of a sound.
func (l *SoundLink) Play(p Play) { l.c.queueSound(p.ID, event(EventPlay, p)) }

// Stop silences one sound, or everything when id is zero. What is still
// waiting to be sent of it is dropped, so that the word to stop is next.
func (l *SoundLink) Stop(id uint64) {
	l.c.dropSound(id)
	l.c.queueSound(0, event(EventStop, Silence{ID: id}))
}

// Lost tells the device another has the seat.
func (l *SoundLink) Lost() {
	l.c.dropSound(0)
	l.c.queueSound(0, event(EventSeatLost, nil))
}

// Cut ends the connection: the device no longer answers.
func (l *SoundLink) Cut() { l.c.close() }

// soundLine is a line of sound still to be written; id is the sound it is a
// piece of, zero for the rest.
type soundLine struct {
	id   uint64
	line []byte
}

func (c *client) queueSound(id uint64, line []byte) {
	c.mu.Lock()
	c.sound = append(c.sound, soundLine{id, line})
	c.mu.Unlock()
	c.signal()
}

func (c *client) dropSound(id uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := c.sound[:0]
	for _, l := range c.sound {
		if l.id == 0 || (id != 0 && l.id != id) {
			kept = append(kept, l)
		}
	}
	c.sound = kept
}

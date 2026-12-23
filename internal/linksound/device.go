package linksound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio/playback"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

const (
	// micPiece is the least microphone sound sent at a time. It is under 20
	// ms so that a 20 ms callback a sample short does not wait for the next:
	// an interruption is counted in pieces.
	micPiece = audio.SampleRate * 15 / 1000
	// micWaiting is how many callbacks may wait for the network before the
	// oldest is dropped.
	micWaiting = 50
	// aroundSpeech is how long after the device has spoken the sound that
	// recovers the start of an interruption is still sent.
	aroundSpeech = time.Second
	// micCheck is how often the microphone is seen to, so that one that has
	// stopped is opened again.
	micCheck = 200 * time.Millisecond
)

// ErrGone is the connection to the conversation ending.
var ErrGone = errors.New("the connection to the conversation ended")

// Device is this computer's microphone and speaker, lent to a conversation
// elsewhere. The microphone is open only while the conversation has said this
// device has its sound.
type Device struct {
	// Trace is told what happens, for tests and demos. May be nil.
	Trace func(what string, id uint64)

	capture  *audio.Capture
	player   *playback.Player
	frontend audio.Frontend
	openMic  func(context.Context) error
	closeMic func()
	volume   float64 // this device's own setting

	client string
	resume bool
	began  time.Time
	pieces chan agentlink.Request

	mu     sync.Mutex
	voices []*voice
	last   uint64    // the newest sound begun
	spoke  time.Time // when the last one ended
}

// NewDevice is this computer's microphone and speaker as cfg, this computer's
// own settings, has them. client is this device's name for itself. Nothing is
// opened yet.
func NewDevice(cfg *config.Config, client string) (*Device, error) {
	frontend, err := voiceagent.NewVoiceFrontend(cfg)
	if err != nil {
		return nil, fmt.Errorf("init voice front-end: %w", err)
	}
	capture := audio.NewCaptureWithDevice(cfg.InputDevice)
	player := playback.NewPlayerWithDevice(cfg.OutputDevice)
	player.SetKeepAwake(cfg.OutputKeepAwake)
	d := newDevice(capture, player, frontend, client)
	d.volume = config.PlaybackVolumeOf(cfg)
	d.openMic, d.closeMic = capture.Start, capture.Stop
	return d, nil
}

func newDevice(capture *audio.Capture, player *playback.Player, frontend audio.Frontend, client string) *Device {
	d := &Device{
		capture: capture, player: player, frontend: frontend, client: client, volume: 1,
		began: time.Now(), pieces: make(chan agentlink.Request, micWaiting),
	}
	if frontend != nil {
		player.SetFrontend(frontend)
	}
	capture.SetFrontend(&tap{device: d})
	return d
}

// EchoRemoved says whether the person can interrupt by speaking: whether this
// device's settings take its own voice out of what the microphone hears.
func (d *Device) EchoRemoved() bool { return d.frontend != nil }

// Close releases the microphone and the speaker.
func (d *Device) Close() error {
	d.closeMic()
	err := d.player.Close()
	if d.frontend != nil {
		err = errors.Join(err, d.frontend.Close())
	}
	return err
}

// Run lends the microphone and speaker to the conversation on conn until ctx
// or the connection ends, which is ErrGone. Run it again on a new connection
// to go on. agentlink.ErrSeatTaken is another device having the sound now:
// running it again would only take it back, so that is for the person to ask
// for (Retake). Run closes conn.
func (d *Device) Run(ctx context.Context, conn *agentlink.Conn) error {
	ctx, cancel := context.WithCancel(ctx)
	var working sync.WaitGroup
	defer working.Wait()
	defer cancel()
	defer d.silence(0)
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	d.mu.Lock()
	d.last = 0 // this may be another conversation, which numbers its own
	d.mu.Unlock()

	ask := agentlink.Request{Method: agentlink.MethodSound, Protocol: agentlink.Protocol, EchoRemoved: d.EchoRemoved(), Client: d.client, Resume: d.resume}
	if err := conn.Send(ask); err != nil {
		return ErrGone
	}
	open := false
	defer func() {
		if open {
			d.closeMic()
			d.trace("mic closed", 0)
		}
	}()
	for {
		e, ok := conn.Next()
		if !ok {
			if err := context.Cause(ctx); err != nil {
				return err
			}
			return ErrGone
		}
		switch e.Event {
		case agentlink.EventSeat:
			d.setVolume(e.Data)
			d.resume = true
			if open {
				continue
			}
			d.discardWaiting()
			if err := d.openMic(ctx); err != nil {
				d.trace("mic failed", 0)
				_ = conn.Send(agentlink.Request{Method: agentlink.MethodSoundNotice, Text: fmt.Sprintf("The microphone of the computer you are at could not be opened (%v). You can still type and listen.", err)})
				continue
			}
			open = true
			d.trace("mic open", 0)
			working.Go(func() { d.sendMic(ctx, conn) })
		case agentlink.EventPlay:
			var p agentlink.Play
			if json.Unmarshal(e.Data, &p) == nil {
				d.play(ctx, conn, &working, p)
			}
		case agentlink.EventStop:
			var s agentlink.Silence
			_ = json.Unmarshal(e.Data, &s)
			d.silence(s.ID)
			d.trace("stop", s.ID)
		case agentlink.EventVolume:
			d.setVolume(e.Data)
		case agentlink.EventSeatLost:
			d.trace("seat lost", 0)
			return agentlink.ErrSeatTaken
		case agentlink.EventError:
			var why string
			_ = json.Unmarshal(e.Data, &why)
			return fmt.Errorf("no sound: %s", why)
		}
	}
}

// Retake has the next Run take the sound even from another device: the person
// here has asked for it.
func (d *Device) Retake() { d.resume = false }

func (d *Device) setVolume(data []byte) {
	var s agentlink.Seat
	if json.Unmarshal(data, &s) == nil {
		d.player.SetVolume(d.volume * s.Volume)
	}
}

func (d *Device) trace(what string, id uint64) {
	if d.Trace != nil {
		d.Trace(what, id)
	}
}

// voice is a sound being played.
type voice struct {
	id     uint64
	stream *audio.PCMStream
	cancel context.CancelFunc
	queued chan struct{} // the player has it, so the next may follow

	mu      sync.Mutex
	pending [][]float32
	ended   bool
	wake    chan struct{}
}

func (v *voice) add(samples []float32, end bool) {
	v.mu.Lock()
	if len(samples) > 0 {
		v.pending = append(v.pending, samples)
	}
	v.ended = v.ended || end
	v.mu.Unlock()
	select {
	case v.wake <- struct{}{}:
	default:
	}
}

// feed passes on what arrives. It waits for the player, so that what reads
// the connection never does and hears a stop at once.
func (v *voice) feed(ctx context.Context) {
	for {
		v.mu.Lock()
		pending, ended := v.pending, v.ended
		v.pending = nil
		v.mu.Unlock()
		for _, samples := range pending {
			if v.stream.Write(samples) != nil {
				return
			}
		}
		if ended {
			v.stream.Close()
			return
		}
		select {
		case <-ctx.Done():
			v.stream.CloseWithError(ctx.Err())
			return
		case <-v.wake:
		}
	}
}

func (d *Device) play(ctx context.Context, conn *agentlink.Conn, working *sync.WaitGroup, p agentlink.Play) {
	d.mu.Lock()
	i := slices.IndexFunc(d.voices, func(v *voice) bool { return v.id == p.ID })
	if i >= 0 {
		v := d.voices[i]
		d.mu.Unlock()
		v.add(fromPCM(p.PCM), p.End)
		return
	}
	if p.ID <= d.last || p.Rate <= 0 {
		d.mu.Unlock()
		return
	}
	d.last = p.ID
	before := make(chan struct{})
	if n := len(d.voices); n > 0 {
		before = d.voices[n-1].queued
	} else {
		close(before)
	}
	ctx, cancel := context.WithCancel(ctx)
	v := &voice{id: p.ID, stream: audio.NewPCMStream(ctx), cancel: cancel, queued: make(chan struct{}), wake: make(chan struct{}, 1)}
	// Whatever made it, it arrives a piece at a time, and the first of it
	// need not wait for the rest.
	v.stream.SetIncremental(true)
	_ = v.stream.SetSampleRate(p.Rate)
	v.add(fromPCM(p.PCM), p.End)
	d.voices = append(d.voices, v)
	d.mu.Unlock()

	working.Go(func() { v.feed(ctx) })
	working.Go(func() {
		defer cancel()
		defer d.forget(v)
		d.speak(ctx, conn, v, before)
	})
}

// speak plays v after what came before it, and reports on it.
func (d *Device) speak(ctx context.Context, conn *agentlink.Conn, v *voice, before <-chan struct{}) {
	report := func(what, why string, underruns int) {
		// Nothing is said of a sound the conversation has taken back.
		if ctx.Err() != nil {
			return
		}
		d.trace(what, v.id)
		_ = conn.Send(agentlink.Request{Method: agentlink.MethodSoundPlayed, ID: v.id, What: what, Text: why, Underruns: underruns})
	}
	select {
	case <-before:
	case <-ctx.Done():
		close(v.queued)
		return
	}
	playing, err := d.player.PlayStream(ctx, v.stream)
	close(v.queued)
	if err != nil {
		report(agentlink.PlayedFailed, err.Error(), 0)
		return
	}
	started, ended := playing.WaitStart(nil)
	if started {
		report(agentlink.PlayedStarted, "", 0)
	}
	if ended == nil {
		result := <-playing.Done()
		ended = &result
	}
	switch {
	case ended.Err != nil:
		report(agentlink.PlayedFailed, ended.Err.Error(), 0)
	case ended.Interrupted:
		// Here, and not by the conversation: the speaker was lost.
		report(agentlink.PlayedFailed, "the speaker was interrupted", 0)
	default:
		report(agentlink.PlayedFinished, "", ended.Underruns)
	}
}

func (d *Device) forget(v *voice) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.voices = slices.DeleteFunc(d.voices, func(other *voice) bool { return other == v })
	d.spoke = time.Now()
}

// silence drops one sound, or all of them when id is zero.
func (d *Device) silence(id uint64) {
	d.mu.Lock()
	for _, v := range d.voices {
		if id == 0 || v.id == id {
			v.cancel()
		}
	}
	if id == 0 {
		// Forgotten here and now: what comes next does not wait for them.
		d.voices = nil
	}
	d.mu.Unlock()
	if id == 0 {
		d.player.Stop()
	}
}

// aroundOwnSpeech says whether this device is speaking or has just been.
func (d *Device) aroundOwnSpeech() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.voices) > 0 || time.Since(d.spoke) < aroundSpeech
}

// sendMic sends the microphone's sound as it is heard, and keeps the
// microphone going.
func (d *Device) sendMic(ctx context.Context, conn *agentlink.Conn) {
	check := time.NewTicker(micCheck)
	defer check.Stop()
	var next agentlink.Request
	for {
		select {
		case <-ctx.Done():
			return
		case <-check.C:
			// Reading is what notices that the sound has stopped coming.
			for {
				if _, err := d.capture.ReadFrame(ctx); err != nil {
					break
				}
			}
			continue
		case piece := <-d.pieces:
			next = join(next, piece)
		}
		if len(next.PCM) < 2*micPiece {
			continue
		}
		if conn.Send(next) != nil {
			return
		}
		next = agentlink.Request{}
	}
}

// join is a and then b as one piece.
func join(a, b agentlink.Request) agentlink.Request {
	if len(a.PCM) == 0 {
		return b
	}
	if len(a.Raw) > 0 != (len(b.Raw) > 0) || len(a.Residual) > 0 != (len(b.Residual) > 0) {
		// Only one of them has it. What is missing is the sound as it is.
		a.Raw, b.Raw = or(a.Raw, a.PCM), or(b.Raw, b.PCM)
		a.Residual, b.Residual = or(a.Residual, a.PCM), or(b.Residual, b.PCM)
	}
	b.PCM = append(a.PCM, b.PCM...)
	b.Raw = append(a.Raw, b.Raw...)
	b.Residual = append(a.Residual, b.Residual...)
	b.NearEnd = a.NearEnd || b.NearEnd
	return b
}

func or(a, b []byte) []byte {
	if len(a) > 0 {
		return a
	}
	return b
}

func (d *Device) discardWaiting() {
	for {
		select {
		case <-d.pieces:
		default:
			return
		}
	}
}

// offer hands a piece to sendMic without waiting: this is the microphone's
// own callback. When the network does not keep up, the oldest goes.
func (d *Device) offer(piece agentlink.Request) {
	for {
		select {
		case d.pieces <- piece:
			return
		default:
		}
		select {
		case <-d.pieces:
		default:
		}
	}
}

// tap is the device's front-end as its capture sees it: it runs the real one
// and sends on what that made of the sound.
type tap struct{ device *Device }

func (t *tap) ProcessCapture(samples []float32) []float32 {
	d := t.device
	piece := agentlink.Request{Method: agentlink.MethodSoundMic, At: time.Since(d.began).Milliseconds()}
	out := samples
	if d.frontend != nil {
		around := d.aroundOwnSpeech()
		if around {
			piece.Raw = toPCM(samples)
		}
		out = d.frontend.ProcessCapture(samples)
		if around {
			if r, ok := d.frontend.(audio.ResidualReporter); ok {
				if residual := r.LastResidual(); len(residual) == len(out) {
					piece.Residual = toPCM(residual)
				}
			}
		}
		if n, ok := d.frontend.(audio.NearEndReporter); ok {
			piece.NearEnd = n.NearEnd()
		}
		if g, ok := d.frontend.(audio.GainReporter); ok {
			piece.Gain = g.InputGain()
		}
	}
	piece.PCM = toPCM(out)
	if len(piece.Raw) != len(piece.PCM) {
		piece.Raw = nil
	}
	d.offer(piece)
	return out
}

func (t *tap) PushPlaybackReference([]float32) {}
func (t *tap) Close() error                    { return nil }

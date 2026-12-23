package linksound

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
)

const (
	// pieceLength is how much sound one line carries.
	pieceLength = 60 * time.Millisecond
	// sendAhead is how much sound the device is given before it needs it. It
	// covers a pause in the network, and bounds what is on the way there when
	// a reply is interrupted: the word to stop waits behind it.
	sendAhead = 2 * time.Second
	// reportGrace is how long past the end of a sound its report may take. A
	// loudspeaker that has to wake up can need a second or two. After it the
	// device is taken to be gone, though its connection still stands.
	reportGrace = 6 * time.Second
	// recordEvery is how often a recording of the conversation is given what
	// has been played.
	recordEvery = 200 * time.Millisecond
)

// link is the way to the device: *agentlink.SoundLink.
type link interface {
	Seat(agentlink.Seat)
	Volume(float64)
	Play(agentlink.Play)
	Stop(id uint64)
	Lost()
	Cut()
}

// Player is the conversation's loudspeaker when that is on another device. A
// reply has started, and has finished, when the device says so. With no
// device there is nothing to play to: a sound ends at once, interrupted.
type Player struct {
	recording audio.RecordingFeed
	grace     time.Duration

	mu     sync.Mutex
	link   link
	volume float64
	// epoch changes when everything is stopped, as in playback.Player: what
	// was admitted before does not play after.
	epoch uint64
	// changed is epoch as it was when a device last came or went.
	changed uint64
	closed  bool
	lastID  uint64
	working map[*sound]struct{} // every sound not yet finished
	queue   []*sound            // those the device has been or will be sent, in order
	ahead   time.Time           // when the device runs out of what it was sent
	quietAt time.Time           // when the device was last heard to finish
	wake    chan struct{}
	done    chan struct{}
}

var (
	_ audio.Engine                  = (*Player)(nil)
	_ audio.SinkReporter            = (*Player)(nil)
	_ audio.PlaybackContextBinder   = (*Player)(nil)
	_ audio.PlaybackContextRebinder = (*Player)(nil)
	_ audio.RecordingSource         = (*Player)(nil)
)

// sound is one sentence, or whatever else was handed to PlayStream. Guarded
// by Player.mu but for its channels.
type sound struct {
	id      uint64
	attempt audio.PlaybackAttempt
	cancel  context.CancelFunc

	rate      int
	pcm       []byte
	sent      int // bytes of pcm sent
	recorded  int // bytes of pcm given to a recording
	inputDone bool
	endSent   bool
	err       error
	endedAt   time.Time // when the synthesizer was done

	started   bool
	startedAt time.Time
	// overdue is when the device should have reported by, once it has all of
	// a sound that is next to finish.
	overdue time.Time

	over      bool
	ready     chan struct{} // the synthesizer has produced something, or failed
	readyOnce sync.Once
	finished  chan struct{}
	startedCh chan struct{}
	doneCh    chan audio.PlaybackResult
}

func newPlayer(grace time.Duration) *Player {
	p := &Player{volume: 1, grace: grace, working: make(map[*sound]struct{}), wake: make(chan struct{}, 1), done: make(chan struct{})}
	go p.send()
	return p
}

// PlayStream follows playback.Player: it returns once there is sound to play,
// or the error that kept the synthesizer from making any.
func (p *Player) PlayStream(ctx context.Context, stream *audio.PCMStream) (*audio.Playback, error) {
	if stream == nil {
		return nil, errors.New("nil pcm stream")
	}
	producer := ctx
	ctx, cancel := context.WithCancel(ctx)
	s := &sound{
		attempt: audio.PlaybackAttemptFromContext(ctx), cancel: cancel,
		ready: make(chan struct{}), finished: make(chan struct{}),
		startedCh: make(chan struct{}), doneCh: make(chan audio.PlaybackResult, 1),
	}
	p.mu.Lock()
	generation, bound := audio.PlaybackGeneration(ctx, p)
	if p.closed {
		p.mu.Unlock()
		cancel()
		go stream.Drain(producer)
		return nil, context.Canceled
	}
	if p.link == nil || (bound && generation < p.changed) {
		// Not an error: the reply is there to read, and nobody was cut off.
		// One begun with another device, or none, stays text to its end.
		p.finishLocked(s, audio.PlaybackResult{Interrupted: true})
		p.mu.Unlock()
		go stream.Drain(producer)
		return audio.NewPlayback(s.startedCh, s.doneCh), nil
	}
	if bound && generation != p.epoch {
		p.mu.Unlock()
		cancel()
		go stream.Drain(producer)
		return nil, context.Canceled
	}
	epoch := p.epoch
	p.working[s] = struct{}{}
	p.mu.Unlock()

	go func() {
		p.read(ctx, s, stream)
		// Until it has been heard, the caller's context and the attempt it
		// belongs to own the sound.
		var revoked <-chan struct{}
		if s.attempt.Fence != nil {
			revoked = s.attempt.Fence.Done()
		}
		select {
		case <-s.finished:
		case <-ctx.Done():
		case <-revoked:
		}
		p.drop(s)
		cancel()
		// A synthesizer cut off part way must not be left blocked on a
		// stream nobody reads.
		stream.Drain(producer)
	}()

	select {
	case <-s.ready:
	case <-ctx.Done():
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case producer.Err() == nil && epoch < p.changed:
		return audio.NewPlayback(s.startedCh, s.doneCh), nil
	case ctx.Err() != nil || s.over || epoch != p.epoch:
		p.finishLocked(s, audio.PlaybackResult{Interrupted: true})
		return nil, context.Canceled
	case len(s.pcm) == 0:
		err := s.err
		if err == nil {
			err = errors.New("pcm stream produced no samples")
		}
		p.finishLocked(s, audio.PlaybackResult{Err: err})
		return nil, err
	}
	p.lastID++
	s.id = p.lastID
	p.queue = append(p.queue, s)
	p.signal()
	return audio.NewPlayback(s.startedCh, s.doneCh), nil
}

// read takes the sound from the synthesizer. One that hands over a whole
// sentence when it is done with it is waited for, so that one that fails
// part way can be replaced by the fallback voice before any of it is heard.
func (p *Player) read(ctx context.Context, s *sound, stream *audio.PCMStream) {
	silence := stream.NewStallTimer()
	defer silence.Stop()
	rate, err := stream.WaitReadyWithStallTimer(ctx, silence)
	incremental := err == nil && stream.Incremental()
	var whole []byte
	for err == nil {
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-silence.C():
			whole, err = nil, silence.Err()
		case frames, ok := <-stream.Frames():
			if !ok {
				p.produced(s, rate, whole, true, stream.Err())
				return
			}
			silence.ReceivedFrames()
			if len(frames) == 0 {
				continue
			}
			if incremental {
				p.produced(s, rate, toPCM(frames), false, nil)
			} else {
				whole = append(whole, toPCM(frames)...)
			}
		}
	}
	p.produced(s, rate, nil, true, err)
}

func (p *Player) produced(s *sound, rate int, pcm []byte, done bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s.over {
		return
	}
	s.rate = rate
	s.pcm = append(s.pcm, pcm...)
	if done {
		s.inputDone, s.err, s.endedAt = true, err, time.Now()
	}
	if len(s.pcm) > 0 || done {
		s.readyOnce.Do(func() { close(s.ready) })
	}
	p.signal()
}

// finishLocked ends a sound with what became of it. Only the first counts.
func (p *Player) finishLocked(s *sound, result audio.PlaybackResult) {
	if s.over {
		return
	}
	s.over = true
	delete(p.working, s)
	if i := slices.Index(p.queue, s); i >= 0 {
		p.queue = slices.Delete(p.queue, i, i+1)
	}
	if s.rate > 0 {
		result.AudioSeconds = float64(len(s.pcm)/2) / float64(s.rate)
	}
	result.SynthesisEndedAt = s.endedAt
	s.doneCh <- s.attempt.Result(result)
	close(s.doneCh)
	close(s.finished)
	s.cancel()
	p.signal()
}

// drop takes back one sound, leaving what else was admitted to play.
func (p *Player) drop(s *sound) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s.over {
		return
	}
	p.recordLocked(s, time.Now())
	if s.sent > 0 && p.link != nil {
		p.link.Stop(s.id)
		p.ahead = time.Time{}
	}
	p.finishLocked(s, audio.PlaybackResult{Interrupted: true})
}

// Stop silences the device and forgets everything it was to play.
func (p *Player) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopLocked()
}

func (p *Player) stopLocked() {
	p.epoch++
	now := time.Now()
	sent := false
	for _, s := range p.queue {
		sent = sent || s.sent > 0
		p.recordLocked(s, now)
	}
	if sent && p.link != nil {
		p.link.Stop(0)
	}
	if p.playingLocked() {
		p.quietAt = now
	}
	p.ahead = time.Time{}
	for s := range p.working {
		p.finishLocked(s, audio.PlaybackResult{Interrupted: true})
	}
}

// attach gives the player the device in the seat, or none. What the last one
// was playing is over either way.
func (p *Player) attach(l link) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopLocked()
	p.link, p.changed = l, p.epoch
	if l != nil {
		l.Seat(agentlink.Seat{Volume: p.volume})
	}
	p.signal()
}

// played is the device's report on a sound.
func (p *Player) played(from link, r agentlink.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if from != p.link {
		return
	}
	i := slices.IndexFunc(p.queue, func(s *sound) bool { return s.id == r.ID })
	if i < 0 || p.queue[i].sent == 0 {
		return
	}
	s, now := p.queue[i], time.Now()
	start := func() {
		if s.started {
			return
		}
		s.started, s.startedAt = true, now
		s.attempt.Render.Observe(now)
		close(s.startedCh)
	}
	switch r.What {
	case agentlink.PlayedStarted:
		start()
	case agentlink.PlayedFinished:
		start()
		p.recordLocked(s, now.Add(time.Hour))
		p.quietAt = now
		result := audio.PlaybackResult{Err: s.err, Underruns: r.Underruns}
		if !s.endSent {
			result.Err = errors.New("the device stopped playing before the end")
		}
		p.finishLocked(s, result)
	case agentlink.PlayedFailed:
		why := r.Text
		if why == "" {
			why = "no reason given"
		}
		p.finishLocked(s, audio.PlaybackResult{Err: fmt.Errorf("the connected device could not play it: %s", why)})
	}
	p.signal()
}

// IsPlaying says whether the device is speaking, by its own reports.
func (p *Player) IsPlaying() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.playingLocked()
}

func (p *Player) playingLocked() bool {
	return slices.ContainsFunc(p.queue, func(s *sound) bool { return s.started })
}

// speaking is IsPlaying, or within tail of when it ended.
func (p *Player) speaking(tail time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.playingLocked() || (!p.quietAt.IsZero() && time.Since(p.quietAt) < tail)
}

// SinkKind is the device's loudspeaker, which counts as a local one: a sound
// has been heard when it says so, and not when it was sent.
func (p *Player) SinkKind() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.link == nil {
		return audio.SinkNone
	}
	return audio.SinkLocalSpeaker
}

// SetVolume sets the conversation's playback level on the device, where it
// applies to what is being said now.
func (p *Player) SetVolume(gain float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.volume == gain {
		return
	}
	p.volume = gain
	if p.link != nil {
		p.link.Volume(gain)
	}
}

func (p *Player) BindPlaybackContext(ctx context.Context) context.Context {
	if _, ok := audio.PlaybackGeneration(ctx, p); ok {
		return ctx
	}
	return p.RebindPlaybackContext(ctx)
}

func (p *Player) RebindPlaybackContext(ctx context.Context) context.Context {
	p.mu.Lock()
	defer p.mu.Unlock()
	return audio.WithPlaybackGeneration(ctx, p, p.epoch)
}

func (p *Player) SubscribeRecording(buffer int, enabled func() bool) (<-chan audio.Frame, func() audio.RecordingStats) {
	return p.recording.SubscribeRecording(buffer, enabled)
}

// Close ends the player. The seat's owner calls it, and not each
// conversation built on it.
func (p *Player) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.stopLocked()
	p.closed = true
	close(p.done)
	return nil
}

func (p *Player) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// send gives the device its sound, a little ahead of when it needs it.
func (p *Player) send() {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		wait := p.sendDue()
		timer.Reset(wait)
		select {
		case <-p.done:
			return
		case <-p.wake:
		case <-timer.C:
		}
	}
}

// sendDue sends what may go now, and returns how long until more may.
func (p *Player) sendDue() time.Duration {
	for {
		s, wait := p.next()
		if s == nil {
			return wait
		}
		// The fence is held while the piece is queued, so that a revoked
		// attempt cannot be heard afterwards, and is taken before the
		// player's lock, as nothing holding that lock takes a fence.
		if !s.attempt.Write(func() { p.sendPiece(s) }) {
			p.drop(s)
		}
	}
}

// next is a sound with a piece to send now, or how long to wait.
func (p *Player) next() (*sound, time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	const idle = time.Hour
	if p.link == nil || len(p.queue) == 0 {
		return nil, idle
	}
	now := time.Now()
	wait := idle
	head := p.queue[0]
	if head.started {
		p.recordLocked(head, now)
		wait = recordEvery
	}
	if head.endSent {
		if head.overdue.IsZero() {
			// Everything before it has finished, so it plays from now, or
			// already is.
			head.overdue = now.Add(pcmLength(len(head.pcm), head.rate) + p.grace)
		}
		left := head.overdue.Sub(now)
		if left <= 0 {
			// Its connection ends, and with it the seat. Not here: that
			// takes locks this holds.
			p.link.Cut()
			p.stopLocked()
			return nil, idle
		}
		wait = min(wait, left)
	}
	for _, s := range p.queue {
		if s.endSent {
			continue
		}
		if s.sent == len(s.pcm) && !s.inputDone {
			// Still being spoken by the synthesizer. The next one waits
			// its turn.
			break
		}
		if enough := now.Add(sendAhead); p.ahead.After(enough) {
			wait = min(wait, p.ahead.Sub(enough))
			break
		}
		return s, 0
	}
	return nil, wait
}

func (p *Player) sendPiece(s *sound) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s.over || p.link == nil {
		return
	}
	size := 2 * int(pieceLength*time.Duration(s.rate)/time.Second)
	end := min(s.sent+size, len(s.pcm))
	piece := s.pcm[s.sent:end]
	s.sent = end
	s.endSent = s.inputDone && end == len(s.pcm)
	p.link.Play(agentlink.Play{ID: s.id, Rate: s.rate, PCM: piece, End: s.endSent})
	if now := time.Now(); p.ahead.Before(now) {
		p.ahead = now
	}
	p.ahead = p.ahead.Add(pcmLength(len(piece), s.rate))
}

// recordLocked gives a recording of the conversation what has been heard of
// a sound by now.
func (p *Player) recordLocked(s *sound, now time.Time) {
	if !s.started || s.rate <= 0 {
		return
	}
	heard := min(2*int(now.Sub(s.startedAt).Seconds()*float64(s.rate)), s.sent)
	if heard <= s.recorded {
		return
	}
	p.recording.PublishS16(s.pcm[s.recorded:heard], s.rate, s.startedAt.Add(pcmLength(s.recorded, s.rate)))
	s.recorded = heard
}

//go:build !windows

package linksound

import (
	"context"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio/playback"
)

type noChat struct{}

func (noChat) Send(tea.Msg) {}

// serving is a conversation's sound on a real agent socket.
func serving(t *testing.T, grace time.Duration) *Seat {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ls")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	seat := newSeat(grace)
	server, err := agentlink.ListenAt(t.Context(), agentlink.SocketPath("nora"), "Nora", noChat{}, seat)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close(); seat.Close() })
	return seat
}

func dial(t *testing.T) *agentlink.Conn {
	t.Helper()
	conn, err := agentlink.Dial(t.Context(), "nora")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// deviceUnderTest is a Device whose microphone is fed by the test and whose
// speaker is watched by it.
type deviceUnderTest struct {
	*Device
	conn  *agentlink.Conn
	ended chan error

	mu       sync.Mutex
	open     bool
	lastLoud time.Time
	loudest  float32
	traced   []string
}

func newDeviceUnderTest(t *testing.T, client string, frontend audio.Frontend) *deviceUnderTest {
	t.Helper()
	d := &deviceUnderTest{}
	player := playback.NewVirtualPlayer(func(pcm []byte, _ int, at time.Time) {
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, v := range fromPCM(pcm) {
			if v != 0 {
				d.lastLoud = time.Now()
				d.loudest = max(d.loudest, v)
			}
		}
	})
	d.Device = newDevice(audio.NewFedCapture(), player, frontend, client)
	set := func(open bool) { d.mu.Lock(); d.open = open; d.mu.Unlock() }
	d.openMic = func(context.Context) error { set(true); return nil }
	d.closeMic = func() { set(false) }
	d.Trace = func(what string, _ uint64) { d.mu.Lock(); d.traced = append(d.traced, what); d.mu.Unlock() }
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func (d *deviceUnderTest) connect(t *testing.T) {
	t.Helper()
	d.conn, d.ended = dial(t), make(chan error, 1)
	conn, ended := d.conn, d.ended
	go func() { ended <- d.Run(t.Context(), conn) }()
}

func (d *deviceUnderTest) micOpen() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.open }

func (d *deviceUnderTest) heardLast() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastLoud
}

func (d *deviceUnderTest) did(what string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Contains(d.traced, what)
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

const testRate = 24000

func tone(length time.Duration) []float32 {
	samples := make([]float32, int(length.Seconds()*testRate))
	for i := range samples {
		samples[i] = 0.4 * float32(math.Sin(2*math.Pi*440*float64(i)/testRate)+0.1)
	}
	return samples
}

// spoken is a whole sentence, as Kokoro hands one over.
func spoken(ctx context.Context, length time.Duration) *audio.PCMStream {
	stream := audio.NewPCMStream(ctx)
	_ = stream.SetSampleRate(testRate)
	go func() {
		_ = stream.Write(tone(length))
		stream.Close()
	}()
	return stream
}

func say(t *testing.T, p *Player, ctx context.Context, length time.Duration) *audio.Playback {
	t.Helper()
	playing, err := p.PlayStream(ctx, spoken(ctx, length))
	if err != nil {
		t.Fatal(err)
	}
	return playing
}

func result(t *testing.T, playing *audio.Playback) audio.PlaybackResult {
	t.Helper()
	select {
	case r := <-playing.Done():
		return r
	case <-time.After(20 * time.Second):
		t.Fatal("the sound never ended")
		return audio.PlaybackResult{}
	}
}

func isStarted(playing *audio.Playback) bool {
	select {
	case <-playing.Started():
		return true
	default:
		return false
	}
}

func TestReportsComeFromTheDevice(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	until(t, "the seat is held", func() bool { return seat.State().Held })

	first := say(t, seat.player, t.Context(), 400*time.Millisecond)
	second := say(t, seat.player, t.Context(), 300*time.Millisecond)
	began := time.Now()
	<-first.Started()
	if !seat.player.IsPlaying() {
		t.Fatal("a sound the device has started is not playing")
	}
	if isStarted(second) {
		t.Fatal("the second sound started with the first")
	}
	r := result(t, first)
	if r.Err != nil || r.Interrupted || math.Abs(r.AudioSeconds-0.4) > 0.001 || r.SynthesisEndedAt.IsZero() {
		t.Fatalf("first = %+v", r)
	}
	if r = result(t, second); r.Err != nil || r.Interrupted {
		t.Fatalf("second = %+v", r)
	}
	// By the clock alone the sentences were sent at once. They were over when
	// they had been heard.
	if took := time.Since(began); took < 650*time.Millisecond {
		t.Fatalf("0.7 s of sound was over after %v", took)
	}
	if seat.player.IsPlaying() {
		t.Fatal("still playing after the last report")
	}
}

func TestStopSilencesTheDeviceAndForgetsTheRest(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	until(t, "the seat is held", func() bool { return seat.State().Held })
	p := seat.player

	bound := audio.BindPlaybackContext(t.Context(), p)
	first, second := say(t, p, bound, 10*time.Second), say(t, p, bound, time.Second)
	<-first.Started()
	time.Sleep(300 * time.Millisecond)
	p.Stop()
	stopped := time.Now()
	for _, playing := range []*audio.Playback{first, second} {
		if r := result(t, playing); !r.Interrupted {
			t.Fatalf("stopped sound = %+v", r)
		}
	}
	if isStarted(second) || p.IsPlaying() {
		t.Fatal("a stopped sound is taken to have been heard")
	}
	time.Sleep(500 * time.Millisecond)
	if late := d.heardLast().Sub(stopped); late > 100*time.Millisecond {
		t.Fatalf("the device went on for %v", late)
	}
	// What was admitted before the stop stays silent, as with a local player.
	if _, err := p.PlayStream(bound, spoken(bound, time.Second)); !errors.Is(err, context.Canceled) {
		t.Fatalf("speech from before the stop: %v", err)
	}
	// And the next reply is heard at once.
	again := say(t, p, audio.RebindPlaybackContext(bound, p), 200*time.Millisecond)
	if r := result(t, again); r.Err != nil || r.Interrupted {
		t.Fatalf("after a stop = %+v", r)
	}
}

func TestOneSoundIsTakenBackAndTheNextPlays(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	until(t, "the seat is held", func() bool { return seat.State().Held })

	ctx, cancel := context.WithCancel(t.Context())
	first := say(t, seat.player, ctx, 10*time.Second)
	second := say(t, seat.player, t.Context(), 200*time.Millisecond)
	<-first.Started()
	cancel()
	if r := result(t, first); !r.Interrupted {
		t.Fatalf("cancelled = %+v", r)
	}
	if r := result(t, second); r.Err != nil || r.Interrupted {
		t.Fatalf("the sound after it = %+v", r)
	}
}

func TestADeviceThatVanishesEndsTheReply(t *testing.T) {
	seat := serving(t, reportGrace)
	held := make(chan bool, 8)
	defer seat.Follow(Follower{Changed: func(s State) { held <- s.Held }, Notice: func(string) {}})()
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	until(t, "the seat is held", func() bool { return seat.State().Held })

	reply := seat.player.BindPlaybackContext(t.Context())
	playing := say(t, seat.player, reply, 30*time.Second)
	<-playing.Started()
	// The next sentence is still being made when the device goes.
	unmade := audio.NewPCMStream(reply)
	made := make(chan error, 1)
	go func() {
		p, err := seat.player.PlayStream(reply, unmade)
		if err == nil {
			<-p.Done()
		}
		made <- err
	}()
	until(t, "the next sentence is being made", func() bool {
		seat.player.mu.Lock()
		defer seat.player.mu.Unlock()
		return len(seat.player.working) == 2
	})
	_ = d.conn.Close()
	if r := result(t, playing); !r.Interrupted {
		t.Fatalf("result = %+v", r)
	}
	if err := <-made; err != nil {
		t.Fatalf("the sentence being made = %v", err)
	}
	if err := <-d.ended; !errors.Is(err, ErrGone) {
		t.Fatalf("Run = %v", err)
	}
	if d.micOpen() {
		t.Fatal("the microphone is open with no conversation to hear it")
	}
	until(t, "the conversation is told", func() bool { return len(held) >= 3 })
	if a, b, c := <-held, <-held, <-held; a || !b || c {
		t.Fatalf("told %v %v %v", a, b, c)
	}

	// Nobody to play to: at once, and not an error.
	if r := result(t, say(t, seat.player, t.Context(), 30*time.Second)); !r.Interrupted || r.Err != nil {
		t.Fatalf("with no device = %+v", r)
	}
	if kind := seat.player.SinkKind(); kind != audio.SinkNone {
		t.Fatalf("sink = %q", kind)
	}

	// It comes back, and has its microphone and the next reply.
	d.connect(t)
	until(t, "the microphone is open again", d.micOpen)
	if r := result(t, say(t, seat.player, reply, 200*time.Millisecond)); r.Err != nil || !r.Interrupted {
		t.Fatalf("the rest of the reply that was cut off = %+v", r)
	}
	if r := result(t, say(t, seat.player, t.Context(), 200*time.Millisecond)); r.Err != nil || r.Interrupted {
		t.Fatalf("after coming back = %+v", r)
	}
}

// A device whose connection stands but which never answers, as a computer
// that has gone to sleep is.
func TestADeviceThatStopsAnsweringIsCutOff(t *testing.T) {
	seat := serving(t, 300*time.Millisecond)
	conn := dial(t)
	if err := conn.Send(agentlink.Request{Method: agentlink.MethodSound, Protocol: agentlink.Protocol, Client: "asleep"}); err != nil {
		t.Fatal(err)
	}
	until(t, "the seat is held", func() bool { return seat.State().Held })
	playing := say(t, seat.player, t.Context(), 200*time.Millisecond)
	if r := result(t, playing); !r.Interrupted {
		t.Fatalf("result = %+v", r)
	}
	until(t, "the seat is empty", func() bool { return !seat.State().Held })
}

func TestAFailureOnTheDeviceIsTheSoundsError(t *testing.T) {
	seat := serving(t, reportGrace)
	conn := dial(t)
	_ = conn.Send(agentlink.Request{Method: agentlink.MethodSound, Protocol: agentlink.Protocol, Client: "x"})
	until(t, "the seat is held", func() bool { return seat.State().Held })
	playing := say(t, seat.player, t.Context(), 200*time.Millisecond)
	for {
		if e, ok := conn.Next(); !ok || e.Event == agentlink.EventPlay {
			break
		}
	}
	_ = conn.Send(agentlink.Request{Method: agentlink.MethodSoundPlayed, ID: 1, What: agentlink.PlayedFailed, Text: "no speaker"})
	if r := result(t, playing); r.Err == nil || r.Interrupted {
		t.Fatalf("result = %+v", r)
	}
}

func TestTheNewestDeviceHasTheSound(t *testing.T) {
	seat := serving(t, reportGrace)
	laptop, phone := newDeviceUnderTest(t, "laptop", nil), newDeviceUnderTest(t, "phone", nil)
	laptop.connect(t)
	until(t, "the laptop listens", laptop.micOpen)
	playing := say(t, seat.player, t.Context(), 10*time.Second)
	<-playing.Started()

	phone.connect(t)
	until(t, "the phone listens", phone.micOpen)
	if err := <-laptop.ended; !errors.Is(err, agentlink.ErrSeatTaken) {
		t.Fatalf("the laptop was told %v", err)
	}
	if laptop.micOpen() {
		t.Fatal("two microphones are open")
	}
	if r := result(t, playing); !r.Interrupted {
		t.Fatalf("what the laptop was playing = %+v", r)
	}

	// Coming back after being cut off does not take it from the phone.
	laptop.connect(t)
	if err := <-laptop.ended; !errors.Is(err, agentlink.ErrSeatTaken) {
		t.Fatalf("the laptop came back and was told %v", err)
	}
	if laptop.micOpen() || !phone.micOpen() || !seat.State().Held {
		t.Fatal("the seat moved to a device that only came back")
	}
	// Asking for it does.
	laptop.Retake()
	laptop.connect(t)
	until(t, "the laptop listens again", laptop.micOpen)
	if err := <-phone.ended; !errors.Is(err, agentlink.ErrSeatTaken) {
		t.Fatalf("the phone was told %v", err)
	}
}

// A connection that died without the conversation noticing holds the seat.
// The same device has it back.
func TestADeviceTakesTheSeatBackFromItsOwnDeadConnection(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	_ = dial(t).Send(agentlink.Request{Method: agentlink.MethodSound, Protocol: agentlink.Protocol, Client: "laptop"})
	until(t, "the seat is held", func() bool { return seat.State().Held })
	d.resume = true
	d.connect(t)
	until(t, "the microphone is open", d.micOpen)
}

func TestATypedConversationRefusesSound(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ls")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	server, err := agentlink.Listen(t.Context(), "nora", "Nora", noChat{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	if err := <-d.ended; err == nil || errors.Is(err, ErrGone) {
		t.Fatalf("Run = %v", err)
	}
	if d.micOpen() || d.did("mic open") {
		t.Fatal("the microphone was opened for a conversation that takes no sound")
	}
}

func TestTheVolumeIsTheDevicesTimesTheConversations(t *testing.T) {
	seat := serving(t, reportGrace)
	seat.player.SetVolume(0.5)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.volume = 0.5
	d.connect(t)
	until(t, "the first volume", func() bool { return d.player.Volume() == 0.25 })
	seat.player.SetVolume(2)
	until(t, "a change", func() bool { return d.player.Volume() == 1 })
}

// frontendFake removes echo as far as the conversation can tell.
type frontendFake struct{ *audio.PassthroughFrontend }

func (frontendFake) InputGain() float64 { return 3 }
func (frontendFake) NearEnd() bool      { return true }

func level(t *testing.T, seat *Seat, frames <-chan audio.Frame) float64 {
	t.Helper()
	select {
	case f := <-frames:
		return audio.FrameRMS(f.Samples)
	case <-time.After(20 * time.Second):
		t.Fatal("no microphone sound")
		return 0
	}
}

func voiceAt16k(length time.Duration) []float32 {
	samples := make([]float32, int(length.Seconds()*audio.SampleRate))
	for i := range samples {
		samples[i] = 0.3
	}
	return samples
}

func TestTheMicrophoneIsHeardAsALocalOneIs(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", frontendFake{audio.NewPassthroughFrontend()})
	id, frames := seat.Capture().SubscribeFrames(64)
	defer seat.Capture().Unsubscribe(id)
	d.connect(t)
	until(t, "the microphone is open", d.micOpen)

	d.capture.Feed(voiceAt16k(40*time.Millisecond), time.Now())
	if got := level(t, seat, frames); math.Abs(got-0.3) > 0.01 {
		t.Fatalf("level = %v", got)
	}
	if gain := seat.Capture().InputGain(); gain != 3 {
		t.Fatalf("gain = %v", gain)
	}
	if !seat.Capture().NearEnd() {
		t.Fatal("the person speaking over the device is not reported")
	}
	// It is there for a turn that starts late, as name listening needs.
	if got := seat.Capture().Newest(320); len(got) != 320 {
		t.Fatalf("the ring kept %d samples", len(got))
	}

	// Heard through its own speech too: it removes the echo.
	playing := say(t, seat.player, t.Context(), 5*time.Second)
	<-playing.Started()
	d.capture.Feed(voiceAt16k(40*time.Millisecond), time.Now())
	if got := level(t, seat, frames); got < 0.2 {
		t.Fatalf("level while speaking = %v", got)
	}
}

// An interruption is counted in callbacks, so two that arrive here as one
// make it slower to hear.
func TestACallbackIsNotKeptForTheNext(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	until(t, "the microphone is open", d.micOpen)
	id, frames := seat.Capture().SubscribeFrames(64)
	defer seat.Capture().Unsubscribe(id)

	callback := voiceAt16k(20 * time.Millisecond)
	callback = callback[:len(callback)-4]
	for range 10 {
		d.capture.Feed(slices.Clone(callback), time.Now())
		select {
		case frame := <-frames:
			if len(frame.Samples) != len(callback) {
				t.Fatalf("%d samples arrived from a callback of %d", len(frame.Samples), len(callback))
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a callback did not arrive by itself")
		}
	}
}

func TestADeviceThatHearsItselfIsNotListenedToWhileItSpeaks(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	id, frames := seat.Capture().SubscribeFrames(64)
	defer seat.Capture().Unsubscribe(id)
	d.connect(t)
	until(t, "the microphone is open", d.micOpen)

	playing := say(t, seat.player, t.Context(), 300*time.Millisecond)
	<-playing.Started()
	d.capture.Feed(voiceAt16k(40*time.Millisecond), time.Now())
	if got := level(t, seat, frames); got != 0 {
		t.Fatalf("its own voice was heard, at %v", got)
	}
	result(t, playing)
	time.Sleep(echoTail + 100*time.Millisecond)
	d.capture.Feed(voiceAt16k(40*time.Millisecond), time.Now())
	if got := level(t, seat, frames); got < 0.2 {
		t.Fatalf("level after it finished = %v", got)
	}
}

// What a network held up is not what the person is saying now.
func TestStaleSoundIsDropped(t *testing.T) {
	seat := newSeat(reportGrace)
	defer seat.Close()
	h, err := seat.take(agentlink.Request{Client: "a", EchoRemoved: true}, &wire{})
	if err != nil {
		t.Fatal(err)
	}
	id, frames := seat.Capture().SubscribeFrames(64)
	defer seat.Capture().Unsubscribe(id)
	piece := toPCM(voiceAt16k(20 * time.Millisecond))
	// The device's clock: sound arrives as it is heard.
	h.Mic(agentlink.Request{PCM: piece, At: 1000})
	<-frames
	// Heard two seconds before the promptest piece says it should have been.
	h.began = h.began.Add(-2 * time.Second)
	h.Mic(agentlink.Request{PCM: piece, At: 1020})
	h.Mic(agentlink.Request{PCM: piece, At: 1040})
	if len(frames) != 0 {
		t.Fatal("stale sound was heard")
	}
	h.Mic(agentlink.Request{PCM: piece, At: 3060})
	f := <-frames
	if !f.CaptureSpans[0].DeviceDiscontinuity {
		t.Fatal("the hole is not marked")
	}
	// Late for good is how this network is.
	h.began = h.began.Add(-5 * time.Second)
	h.Mic(agentlink.Request{PCM: piece, At: 3080})
	h.lateSince = h.lateSince.Add(-2 * relearnAfter)
	h.Mic(agentlink.Request{PCM: piece, At: 3100})
	if len(frames) != 1 {
		t.Fatal("deaf after the network became slower")
	}
}

func TestMicrophoneSoundIsBounded(t *testing.T) {
	d := newDevice(audio.NewFedCapture(), playback.NewVirtualPlayer(func([]byte, int, time.Time) {}), nil, "x")
	// Nobody is sending: the callback must not wait.
	for range 10 * micWaiting {
		d.capture.Feed(voiceAt16k(20*time.Millisecond), time.Now())
	}
	if n := len(d.pieces); n > micWaiting {
		t.Fatalf("%d callbacks wait", n)
	}
	seat := newSeat(reportGrace)
	defer seat.Close()
	h, _ := seat.take(agentlink.Request{Client: "a"}, &wire{})
	before := seat.Capture().Ingested()
	h.Mic(agentlink.Request{PCM: make([]byte, 2*maxPiece+2)})
	h.Mic(agentlink.Request{PCM: []byte{1}})
	if got := seat.Capture().Ingested(); got != before {
		t.Fatalf("a malformed piece was heard: %d samples", got-before)
	}
}

// wire is a link that keeps what it is told, for a device that never answers.
type wire struct {
	mu    sync.Mutex
	plays []agentlink.Play
	stops []uint64
}

func (w *wire) Seat(agentlink.Seat) {}
func (w *wire) Volume(float64)      {}
func (w *wire) Lost()               {}
func (w *wire) Cut()                {}
func (w *wire) Play(p agentlink.Play) {
	w.mu.Lock()
	w.plays = append(w.plays, p)
	w.mu.Unlock()
}
func (w *wire) Stop(id uint64) { w.mu.Lock(); w.stops = append(w.stops, id); w.mu.Unlock() }

func (w *wire) sent() (length time.Duration, ended bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, p := range w.plays {
		length += pcmLength(len(p.PCM), p.Rate)
		ended = p.End
	}
	return length, ended
}

func TestADeviceIsSentLittleMoreThanItNeeds(t *testing.T) {
	seat := newSeat(reportGrace)
	defer seat.Close()
	to := &wire{}
	if _, err := seat.take(agentlink.Request{Client: "a"}, to); err != nil {
		t.Fatal(err)
	}
	say(t, seat.player, t.Context(), 30*time.Second)
	time.Sleep(500 * time.Millisecond)
	if got, _ := to.sent(); got < sendAhead || got > sendAhead+time.Second {
		t.Fatalf("%v of sound was sent in half a second", got)
	}
}

// revocable is a fence a test revokes.
type revocable struct {
	mu   sync.Mutex
	gone chan struct{}
}

func (f *revocable) Write(fn func()) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.Valid() {
		return false
	}
	fn()
	return true
}
func (f *revocable) Valid() bool {
	select {
	case <-f.gone:
		return false
	default:
		return true
	}
}
func (f *revocable) Done() <-chan struct{} { return f.gone }

func TestARevokedReplyIsSilenced(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	until(t, "the seat is held", func() bool { return seat.State().Held })
	fence, boundary := &revocable{gone: make(chan struct{})}, &audio.FirstRenderBoundary{}
	ctx := audio.WithPlaybackAttempt(t.Context(), audio.PlaybackAttempt{ID: "reply", CaptureEpoch: 7, Fence: fence, Render: boundary})
	playing := say(t, seat.player, ctx, 10*time.Second)
	<-playing.Started()
	if _, rendered := boundary.FirstRender(); !rendered {
		t.Fatal("nothing marks when the reply was first heard")
	}
	close(fence.gone)
	revoked := time.Now()
	if r := result(t, playing); !r.Interrupted || r.AttemptID != "reply" || r.CaptureEpoch != 7 {
		t.Fatalf("result = %+v", r)
	}
	time.Sleep(300 * time.Millisecond)
	if late := d.heardLast().Sub(revoked); late > 100*time.Millisecond {
		t.Fatalf("heard for %v after it was revoked", late)
	}
}

// A synthesizer that gives nothing fails before anything is heard, so that
// the fallback voice can say it.
func TestAStalledVoiceFailsBeforeItIsHeard(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	until(t, "the seat is held", func() bool { return seat.State().Held })
	stream := audio.NewPCMStream(t.Context())
	stream.SetStallBudgets(100*time.Millisecond, 100*time.Millisecond)
	_ = stream.SetSampleRate(testRate)
	_ = stream.Write(tone(time.Second))
	if _, err := seat.player.PlayStream(t.Context(), stream); !errors.Is(err, audio.ErrStreamStalled) {
		t.Fatalf("err = %v", err)
	}
	if !d.heardLast().IsZero() {
		t.Fatal("half a sentence was heard")
	}
	// The next one plays.
	if r := result(t, say(t, seat.player, t.Context(), 200*time.Millisecond)); r.Err != nil || r.Interrupted {
		t.Fatalf("after a failure = %+v", r)
	}
}

// A voice that is still being made is heard as it comes.
// The pipeline gives up a sentence with no sound in it too long after the one
// before. One that waits for the device to finish that one is not such.
func TestASentenceWaitingForTheDeviceHasNotGoneQuiet(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	until(t, "the seat is held", func() bool { return seat.State().Held })
	first := say(t, seat.player, t.Context(), 600*time.Millisecond)
	waiting := spoken(t.Context(), 200*time.Millisecond)
	second, err := seat.player.PlayStream(t.Context(), waiting)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-first.Done():
		t.Fatal("the second sentence was not taken until the first had been heard")
	default:
	}
	if waiting.Abandon(audio.ErrStreamStalled) {
		t.Fatal("a sentence that was made was given up")
	}
	if r := result(t, second); r.Err != nil || r.Interrupted {
		t.Fatalf("result = %+v", r)
	}

	silent := audio.NewPCMStream(t.Context())
	time.AfterFunc(50*time.Millisecond, func() { silent.Abandon(audio.ErrStreamStalled) })
	if _, err := seat.player.PlayStream(t.Context(), silent); !errors.Is(err, audio.ErrStreamStalled) {
		t.Fatalf("a sentence given up = %v", err)
	}
}

func TestAStreamedVoiceIsHeardBeforeItIsFinished(t *testing.T) {
	seat := serving(t, reportGrace)
	d := newDeviceUnderTest(t, "laptop", nil)
	d.connect(t)
	until(t, "the seat is held", func() bool { return seat.State().Held })
	stream := audio.NewPCMStream(t.Context())
	stream.SetIncremental(true)
	_ = stream.SetSampleRate(testRate)
	_ = stream.Write(tone(400 * time.Millisecond))
	playing, err := seat.player.PlayStream(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	<-playing.Started()
	_ = stream.Write(tone(100 * time.Millisecond))
	stream.Close()
	if r := result(t, playing); r.Err != nil || r.Interrupted || math.Abs(r.AudioSeconds-0.5) > 0.01 {
		t.Fatalf("result = %+v", r)
	}
}

func TestADeviceSaysWhatDoesNotWork(t *testing.T) {
	seat := serving(t, reportGrace)
	said := make(chan string, 1)
	defer seat.Follow(Follower{Changed: func(State) {}, Notice: func(text string) { said <- text }})()
	d := newDeviceUnderTest(t, "laptop", nil)
	d.openMic = func(context.Context) error { return errors.New("no permission\x1b[2J") }
	d.connect(t)
	select {
	case text := <-said:
		if !strings.Contains(text, "no permission") || strings.Contains(text, "\x1b") {
			t.Fatalf("notice = %q", text)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("nobody was told")
	}
	// It can still be spoken to.
	if r := result(t, say(t, seat.player, t.Context(), 100*time.Millisecond)); r.Err != nil || r.Interrupted {
		t.Fatalf("result = %+v", r)
	}
}

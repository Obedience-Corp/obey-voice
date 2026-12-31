package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiofile"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// fileAhead is how much of a file is read before it is needed, so a long one
// is not held in memory and stopping it wastes little.
const fileAhead = 10 * time.Second

// audioQueue is the files one turn asked to play, in order. A model tool call
// adds to it while the response loop takes from it.
type audioQueue struct {
	mu    sync.Mutex
	files []*audiofile.File
}

func (q *audioQueue) add(f *audiofile.File) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.files = append(q.files, f)
}

func (q *audioQueue) next() *audiofile.File {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.files) == 0 {
		return nil
	}
	f := q.files[0]
	q.files = q.files[1:]
	return f
}

// turnAudio plays files for the person a turn answers, nil where the turn
// answers nobody or the conversation has no player. metrics is nil for the
// warm-up, which is only offered the tool.
func (p *Pipeline) turnAudio(metrics *turnMetrics, answers bool) brain.AudioPlayer {
	if !answers || p.Player == nil {
		return nil
	}
	return turnAudioPlayer{p: p, metrics: metrics}
}

type turnAudioPlayer struct {
	p       *Pipeline
	metrics *turnMetrics
}

func (t turnAudioPlayer) Queue(ctx context.Context, path string) (string, error) {
	if t.metrics == nil {
		return "", errors.New("nothing can be played now")
	}
	if t.p.OutputMuted() || t.p.sinkKind() == audio.SinkNone {
		return "", errors.New("the user has no sound on now, so nothing can be played: tell them where the file is")
	}
	file, err := audiofile.Open(ctx, path)
	if err != nil {
		return "", err
	}
	t.metrics.audioFiles.add(file)
	length := ""
	if file.Length > 0 {
		length = ", " + spokenDuration(file.Length) + " long"
	}
	return fmt.Sprintf("Queued: %s%s. It starts as soon as your reply has been spoken. Say in one short line what is about to play, then end your reply. Do not call play_audio for it again. It stops as soon as the user speaks or presses stop.", file.Name, length), nil
}

// fileEvent is one file starting or ending. err is why it could not be
// played, nil when it was heard to its end or stopped.
type fileEvent struct {
	name        string
	started     bool
	at          time.Time
	elapsed     time.Duration
	interrupted bool
	err         error
}

// playFile plays one file and reports it on out: started when it is heard,
// then ended, or only ended when it never was.
func (p *Pipeline) playFile(ctx context.Context, loopDone <-chan struct{}, file *audiofile.File, out chan<- fileEvent) {
	send := func(e fileEvent) {
		e.name, e.at = file.Name, time.Now()
		select {
		case out <- e:
		case <-loopDone:
		}
	}
	ctx, cancel := context.WithCancel(audio.BindPlaybackContext(ctx, p.Player))
	defer cancel()
	stream := audio.NewPCMStream(ctx)
	stream.SetIncremental(true)
	if err := stream.SetSampleRate(file.Rate); err != nil {
		stream.Close()
		send(fileEvent{err: err})
		return
	}
	read := make(chan struct{})
	go func() {
		defer close(read)
		stream.CloseWithError(file.Read(ctx, pacedWriter(ctx, stream, file.Rate)))
	}()
	defer func() { cancel(); <-read }()
	playback, err := p.Player.PlayStream(ctx, stream)
	if err != nil || playback == nil {
		stopped := err == nil || errors.Is(err, context.Canceled)
		if stopped {
			err = nil
		}
		send(fileEvent{interrupted: stopped, err: err})
		return
	}
	if p.OutputMuted() {
		p.Player.Stop()
	}
	started, result := playback.WaitStart(loopDone)
	begun := time.Now()
	if started {
		send(fileEvent{started: true})
	}
	if result == nil {
		select {
		case done := <-playback.Done():
			result = &done
		case <-loopDone:
			return
		}
	}
	end := fileEvent{interrupted: result.Interrupted, err: result.Err}
	if errors.Is(end.err, context.Canceled) {
		end.interrupted, end.err = true, nil
	}
	end.elapsed = time.Since(begun)
	send(end)
}

// pacedWriter hands samples to stream no more than fileAhead before they are
// due to be heard.
func pacedWriter(ctx context.Context, stream *audio.PCMStream, rate int) func([]float32) error {
	begun := time.Now()
	written := 0
	return func(samples []float32) error {
		due := begun.Add(time.Duration(float64(written)/float64(rate)*float64(time.Second)) - fileAhead)
		if wait := time.Until(due); wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
		written += len(samples)
		return stream.Write(samples)
	}
}

// applyFileEvent shows a file starting or ending as speech is shown, and
// reports whether it ended. Its playback also arms voice interruption when
// the turn said nothing.
func (p *Pipeline) applyFileEvent(event fileEvent, metrics *turnMetrics, armAt *atomic.Int64) (ended bool) {
	if event.started {
		armAt.CompareAndSwap(0, event.at.Add(bargeInArmDelay).UnixNano())
		metrics.audibleSink = p.sinkKind()
		if metrics.playbackStart.IsZero() {
			metrics.playbackStart = event.at
		}
		p.emitResponse(metrics, events.SpeakingStarted{Text: "Playing " + event.name, AudibleSink: metrics.audibleSink})
		return false
	}
	if event.err != nil {
		p.emit(events.Error{Stage: "playback", Message: fmt.Sprintf("could not play %s: %v", event.name, event.err)})
		return true
	}
	metrics.playbackComplete = event.at
	p.emitResponse(metrics, events.SpeakingComplete{Elapsed: event.elapsed, Interrupted: event.interrupted, AudibleSink: metrics.audibleSink})
	return true
}

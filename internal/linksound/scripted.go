package linksound

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio/playback"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Scripted is a Device with no hardware, for tests and recorded demos: its
// microphone hears what a script says and its speaker is a file. Everything
// between, echo removal and playback included, is the real thing in real
// time.
//
// A script is a file of these lines, begun when the microphone first opens:
//
//	say question.wav      speak a file, and go on when it has been said
//	wait 2s               go on after that long
//	wait speaking         go on when the speaker is next speaking
//	wait quiet 3s         go on when it has not spoken for that long
//	mark name             write name in the log
//	echo 0.3              have the microphone hear the speaker, this loud
//
// Into its folder go mic.wav and speaker.wav, which begin at one moment and
// keep time with each other, and log.jsonl, timed from that moment.
type Scripted struct {
	*Device

	dir   string
	lines []string
	files map[string][]float32

	began time.Time
	log   *os.File
	mic   *audio.WAVWriter

	mu       sync.Mutex
	saying   []float32
	said     chan struct{} // closed when saying has been said
	echo     float32
	echoes   []float32 // what the speaker will be heard to say, at 16 kHz
	speaker  *audio.WAVWriter
	rate     int
	played   int64 // where speaker.wav has got to
	speaking bool
	lastLoud time.Time
	open     bool
	once     sync.Once
	stop     chan struct{}
	done     chan struct{}
	ended    sync.WaitGroup
}

const (
	scriptedTick = 20 * time.Millisecond
	// scriptedEcho is how long the speaker takes to reach the microphone.
	scriptedEcho = 60 * time.Millisecond
	// scriptedQuiet is how long a pause in the speaker's sound is before it
	// counts as one: words have shorter ones between them.
	scriptedQuiet = 300 * time.Millisecond
)

// NewScripted reads the script and starts the recordings in dir.
func NewScripted(cfg *config.Config, client, script, dir string) (*Scripted, error) {
	s := &Scripted{dir: dir, files: make(map[string][]float32), began: time.Now(), stop: make(chan struct{}), done: make(chan struct{})}
	if err := s.read(script); err != nil {
		return nil, err
	}
	frontend, err := voiceagent.NewVoiceFrontend(cfg)
	if err != nil {
		return nil, fmt.Errorf("init voice front-end: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if s.log, err = os.Create(filepath.Join(dir, "log.jsonl")); err != nil {
		return nil, err
	}
	if s.mic, err = audio.NewWAVWriter(filepath.Join(dir, "mic.wav"), audio.SampleRate); err != nil {
		return nil, err
	}
	s.Device = newDevice(audio.NewFedCapture(), playback.NewVirtualPlayer(s.heard), frontend, client)
	s.Device.volume = config.PlaybackVolumeOf(cfg)
	s.Trace = s.note
	s.openMic = func(context.Context) error { s.setOpen(true); return nil }
	s.closeMic = func() { s.setOpen(false) }
	s.ended.Go(s.hear)
	return s, nil
}

func (s *Scripted) read(script string) error {
	f, err := os.Open(script)
	if err != nil {
		return err
	}
	defer f.Close()
	for scan := bufio.NewScanner(f); scan.Scan(); {
		line := strings.TrimSpace(scan.Text())
		verb, rest, _ := strings.Cut(line, " ")
		switch verb {
		case "", "#":
			continue
		case "say":
			path := rest
			if !filepath.IsAbs(path) {
				path = filepath.Join(filepath.Dir(script), path)
			}
			samples, rate, err := audio.ReadWAVFloat32(path)
			if err != nil {
				return fmt.Errorf("%s: %w", script, err)
			}
			s.files[rest] = audio.ResampleLinear(samples, rate, audio.SampleRate)
		case "wait", "mark", "echo":
		default:
			return fmt.Errorf("%s: no such line %q", script, line)
		}
		s.lines = append(s.lines, line)
	}
	return nil
}

// ScriptDone is closed at the script's end.
func (s *Scripted) ScriptDone() <-chan struct{} { return s.done }

// Local opens the microphone and hands both ends over as this computer's own,
// with no link between: what a conversation through one is compared with.
func (s *Scripted) Local() (*audio.Capture, audio.Engine) {
	s.setOpen(true)
	return s.capture, s.player
}

// Close ends the recordings.
func (s *Scripted) Close() error {
	var err error
	s.once.Do(func() {
		close(s.stop)
		err = s.Device.Close()
		s.ended.Wait()
		s.note("end", 0)
		s.mu.Lock()
		defer s.mu.Unlock()
		err = errors.Join(err, s.mic.Close())
		if s.speaker != nil {
			err = errors.Join(err, s.speaker.Close())
		}
		err = errors.Join(err, s.log.Close())
	})
	return err
}

func (s *Scripted) note(what string, id uint64) { s.noteAt(what, id, time.Now()) }

func (s *Scripted) noteAt(what string, id uint64, at time.Time) {
	line, _ := json.Marshal(struct {
		MS   int64     `json:"ms"`
		At   time.Time `json:"at"`
		What string    `json:"what"`
		ID   uint64    `json:"id,omitempty"`
	}{at.Sub(s.began).Milliseconds(), at, what, id})
	_, _ = s.log.Write(append(line, '\n'))
}

func (s *Scripted) setOpen(open bool) {
	s.mu.Lock()
	first := open && !s.open && s.lines != nil
	s.open = open
	lines := s.lines
	if first {
		s.lines = nil
	}
	s.mu.Unlock()
	if first {
		s.ended.Go(func() { s.follow(lines) })
	}
}

func (s *Scripted) follow(lines []string) {
	for _, line := range lines {
		verb, rest, _ := strings.Cut(line, " ")
		switch {
		case verb == "say":
			said := make(chan struct{})
			s.mu.Lock()
			s.saying, s.said = s.files[rest], said
			s.mu.Unlock()
			s.note("say "+rest, 0)
			select {
			case <-said:
				s.note("said "+rest, 0)
			case <-s.stop:
				return
			}
		case verb == "mark":
			s.note(rest, 0)
		case verb == "echo":
			s.mu.Lock()
			_, _ = fmt.Sscan(rest, &s.echo)
			s.mu.Unlock()
		case rest == "speaking":
			if !s.until(func() bool { return s.speaking }) {
				return
			}
		case strings.HasPrefix(rest, "quiet "):
			quiet, _ := time.ParseDuration(strings.TrimPrefix(rest, "quiet "))
			since := time.Now()
			if !s.until(func() bool { return time.Since(since) > quiet && time.Since(s.lastLoud) > quiet }) {
				return
			}
		default:
			pause, _ := time.ParseDuration(rest)
			select {
			case <-time.After(pause):
			case <-s.stop:
				return
			}
		}
	}
	s.note("script done", 0)
	close(s.done)
}

func (s *Scripted) until(so func() bool) bool {
	for {
		s.mu.Lock()
		now := so()
		s.mu.Unlock()
		if now {
			return true
		}
		select {
		case <-time.After(scriptedTick):
		case <-s.stop:
			return false
		}
	}
}

// hear is the microphone: it hears the script, and the speaker if asked to,
// and nothing while it is closed.
func (s *Scripted) hear() {
	tick := time.NewTicker(scriptedTick)
	defer tick.Stop()
	heard := 0
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
		}
		due := int(time.Since(s.began) * audio.SampleRate / time.Second)
		samples := make([]float32, due-heard)
		heard = due
		s.mu.Lock()
		if s.open {
			n := copy(samples, s.saying)
			s.saying = s.saying[n:]
		}
		if s.said != nil && len(s.saying) == 0 {
			close(s.said)
			s.said = nil
		}
		n := min(len(s.echoes), len(samples))
		for i, echo := range s.echoes[:n] {
			samples[i] += echo * s.echo
		}
		s.echoes = slices.Clone(s.echoes[n:])
		_ = s.mic.Write(samples)
		open := s.open
		s.mu.Unlock()
		if open {
			s.capture.Feed(samples, time.Now())
		}
	}
}

// heard is the loudspeaker.
func (s *Scripted) heard(pcm []byte, rate int, at time.Time) {
	samples := fromPCM(pcm)
	loud := slices.ContainsFunc(samples, func(v float32) bool { return v > 0.001 || v < -0.001 })
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.speaker == nil {
		s.rate = rate
		s.speaker, _ = audio.NewWAVWriter(filepath.Join(s.dir, "speaker.wav"), rate)
	}
	if s.speaker != nil && rate == s.rate {
		// Without a break unless there was one: rounding is not.
		if at := int64(at.Sub(s.began).Seconds() * float64(rate)); max(at-s.played, s.played-at) > int64(rate/100) {
			s.played = at
		}
		_ = s.speaker.MixAt(samples, s.played)
		s.played += int64(len(samples))
	}
	if s.echo > 0 {
		if len(s.echoes) == 0 {
			s.echoes = make([]float32, int(scriptedEcho*audio.SampleRate/time.Second))
		}
		s.echoes = append(s.echoes, audio.ResampleLinear(samples, rate, audio.SampleRate)...)
	}
	switch {
	case loud:
		if !s.speaking {
			s.noteAt("speaker sounds", 0, at)
		}
		s.speaking, s.lastLoud = true, at
	case s.speaking && at.Sub(s.lastLoud) > scriptedQuiet:
		s.speaking = false
		s.noteAt("speaker silent", 0, s.lastLoud)
	}
}

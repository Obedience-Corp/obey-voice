//go:build !integration

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/listen"
	"github.com/Obedience-Corp/obey-voice/internal/meeting"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// newHostListenCmd listens to a recording that a device is still sending, for
// somebody saying that it is to stop. The host starts it, and nobody types it.
func newHostListenCmd() *cobra.Command {
	return newRecordingCmd("listen", func(ctx context.Context, cfg *config.Config, dir string, say func(string)) error {
		sound := &growingSound{path: filepath.Join(dir, host.SoundName)}
		defer sound.close()
		// Models are not downloaded for this: that is for making the meeting.
		provider, cleanup, err := meetingSTT(cfg, sound)
		if err != nil {
			return err
		}
		defer cleanup()
		return listen.Loop(ctx, sound, provider, &stopPhraseSink{
			inner:   multiSink{},
			phrases: meeting.StopPhraseSet(nil),
			stop:    func() { say(fmt.Sprint(host.HeardStop, sound.at().Milliseconds())) },
		})
	})
}

// growingSound reads a device's sound as it comes in.
type growingSound struct {
	path string
	file *os.File
	read int64
}

// farBehind is how much sound can wait to be listened to. What came late, as
// after the network was away, is left out: nobody waits for an answer to it.
const farBehind = 30 * bytesInSecond

const bytesInSecond = 2 * audio.SampleRate

// Read gives the next sound, or nothing when no more is there yet.
func (g *growingSound) Read() []float32 {
	if g.file == nil {
		file, err := os.Open(g.path)
		if err != nil {
			return nil // nothing came yet
		}
		g.file = file
	}
	if info, err := g.file.Stat(); err == nil && info.Size()-g.read > farBehind {
		g.read = (info.Size() - bytesInSecond) / 2 * 2
	}
	pcm := make([]byte, 2*audio.ChunkSize)
	if _, err := g.file.ReadAt(pcm, g.read); err != nil {
		return nil // less than a whole piece
	}
	g.read += int64(len(pcm))
	return samplesOf(pcm)
}

// Reset does nothing: what is said while the last words are written out waits
// in the file.
func (g *growingSound) Reset() {}

// at is how far into the recording this is.
func (g *growingSound) at() time.Duration {
	return time.Duration(g.read) * time.Second / bytesInSecond
}

func (g *growingSound) close() {
	if g.file != nil {
		_ = g.file.Close()
	}
}

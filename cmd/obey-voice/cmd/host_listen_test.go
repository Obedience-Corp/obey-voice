//go:build !integration

package cmd

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/meeting/remote"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
)

func TestSoundIsReadAsItComesIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), host.SoundName)
	sound := &growingSound{path: path}
	defer sound.close()
	if got := sound.Read(); got != nil {
		t.Fatalf("read %d before anything came", len(got))
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	add := func(n int) {
		if _, err := file.Write(make([]byte, n)); err != nil {
			t.Fatal(err)
		}
	}
	add(2*audio.ChunkSize + 7)
	if got := sound.Read(); len(got) != audio.ChunkSize {
		t.Fatalf("read %d", len(got))
	}
	if got := sound.Read(); got != nil {
		t.Fatalf("read %d of a part of a piece", len(got))
	}
	// The network was away for a minute.
	add(60*bytesInSecond + 1)
	if got := sound.Read(); len(got) != audio.ChunkSize || sound.at() < 59*time.Second {
		t.Fatalf("read %d, at %v", len(got), sound.at())
	}
}

func TestWhatEndedARecordingIsNotInTheMeeting(t *testing.T) {
	for name, want := range map[string]int{"said": 1, "pressed": 2} {
		t.Run(name, func(t *testing.T) {
			d := newDeviceMeeting(t)
			if name == "said" {
				if err := os.WriteFile(filepath.Join(d.dir, "stopped"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			d.do.transcribe = func(ctx context.Context, _ *config.Config, job remote.Job) error {
				source := &fakeReplaySource{total: 2 * time.Second}
				return replayTranscribe(ctx, source, &scriptedSTT{source: source, perTurn: time.Second, turns: [][]stt.Event{
					finalTranscript("Hello"), finalTranscript("Alright, stop recording."),
				}}, meetingWriter(job))
			}
			if err := d.write(t); err != nil {
				t.Fatal(err)
			}
			if got := d.meetings(t)[0].Utterances; got != want {
				t.Errorf("%d utterances", got)
			}
		})
	}
}

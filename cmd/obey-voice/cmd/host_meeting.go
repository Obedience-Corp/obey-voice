//go:build !integration

package cmd

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/meeting"
	meetinglog "github.com/Obedience-Corp/obey-voice/internal/meeting/log"
	"github.com/Obedience-Corp/obey-voice/internal/meeting/remote"
	"github.com/Obedience-Corp/obey-voice/internal/service"
	"github.com/Obedience-Corp/obey-voice/internal/speaker"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// hostMeetings is this computer's meetings, for its devices.
func hostMeetings(program string) *host.Meetings {
	known := meeting.NewCache()
	// The settings can have changed since the host was started.
	root := func() (string, error) {
		cfg, err := config.Load()
		return config.MeetingsDirFrom(cfg), err
	}
	about := func(what string) func(dir string) *exec.Cmd {
		return func(dir string) *exec.Cmd {
			cmd := exec.Command(program, "host", what, "--dir", dir)
			// Ctrl+C here is for the host, which has it end in order.
			service.Detach(cmd)
			return cmd
		}
	}
	return &host.Meetings{
		Dir:    filepath.Join(hostDir(), "recordings"),
		Write:  about("meeting"),
		Listen: about("listen"),
		List: func(ctx context.Context) ([]host.Meeting, error) {
			dir, err := root()
			if err != nil {
				return nil, err
			}
			entries, _, err := known.Index(ctx, dir, meeting.IndexOptions{})
			out := make([]host.Meeting, len(entries))
			for i, e := range entries {
				out[i] = meetingOnHost(e)
			}
			return out, err
		},
		Show: func(ctx context.Context, id string) (host.Meeting, []meeting.Line, error) {
			dir, err := root()
			if err != nil {
				return host.Meeting{}, nil, err
			}
			entry, ok := known.Entry(ctx, filepath.Join(dir, id))
			if !ok {
				return host.Meeting{}, nil, os.ErrNotExist
			}
			events, err := meeting.ReadEvents(entry.EventsFile)
			return meetingOnHost(entry), meeting.Lines(events), err
		},
	}
}

func meetingOnHost(e meeting.BundleEntry) host.Meeting {
	return host.Meeting{
		ID: e.ID, Title: e.Description, Started: e.StartedAt, Seconds: e.DurationSeconds,
		Speakers: e.SpeakerCount, Said: e.Utterances, Open: e.State != meeting.BundleStateReady,
	}
}

// newHostMeetingCmd makes a meeting of a recording that a device sent. The host
// starts it, and nobody types it.
func newHostMeetingCmd() *cobra.Command {
	return newRecordingCmd("meeting", func(ctx context.Context, cfg *config.Config, dir string, say func(string)) error {
		return writeDeviceMeeting(ctx, cfg, dir, devicePipeline(), say)
	})
}

// newRecordingCmd does something with the recording in a folder until its
// standard input closes. The host gets each line it says.
func newRecordingCmd(use string, do func(ctx context.Context, cfg *config.Config, dir string, say func(string)) error) *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use: use, Hidden: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signalContext()
			defer stop()
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			go func() {
				_, _ = io.Copy(io.Discard, os.Stdin)
				cancel()
			}()
			cfg, err := config.Load()
			if err == nil {
				err = do(ctx, cfg, dir, func(line string) { fmt.Fprintln(cmd.OutOrStdout(), line) })
			}
			if err != nil {
				// The host shows the last line of this to the device, so it is
				// not dressed up for a terminal.
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "")
	return cmd
}

// meetingSteps is what is done with a recording, so that a test needs no
// models.
type meetingSteps struct {
	transcribe func(context.Context, *config.Config, remote.Job) error
	// speakers is nil when nobody is to be told apart.
	speakers func(context.Context, *config.Config, remote.Job) error
	deliver  func(ctx context.Context, cfg *config.Config, summary meetinglog.Summary, destination string) error
}

func devicePipeline() meetingSteps {
	return meetingSteps{
		transcribe: transcribeMeetingAudio,
		speakers: func(ctx context.Context, cfg *config.Config, job remote.Job) error {
			result, err := diarizeMeetingAudio(ctx, cfg, job)
			if err == nil && result.Status == meeting.AnalysisError {
				err = errors.New(result.Error)
			}
			return err
		},
		deliver: func(ctx context.Context, cfg *config.Config, summary meetinglog.Summary, destination string) error {
			_, err := newServeMeetingRoutePlanner(cfg)(ctx, summary, destination, "")
			return err
		},
	}
}

// bundleName is the file that says which meeting a recording is being made.
// It is written first, so that a meeting left half made is found and removed.
const bundleName = "meeting"

// writeDeviceMeeting makes a meeting of the recording in dir, as if it had been
// recorded here when it was.
func writeDeviceMeeting(ctx context.Context, cfg *config.Config, dir string, do meetingSteps, step func(string)) (err error) {
	about, err := host.ReadAbout(dir)
	if err != nil {
		return err
	}
	root := config.MeetingsDirFrom(cfg)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	if finished, err := removeHalfMade(root, dir); err != nil || finished != "" {
		if err != nil {
			return err
		}
		return host.WriteWritten(dir, host.Written{Meeting: finished})
	}

	started := about.Started.Local()
	title := cmp.Or(strings.Join(strings.Fields(about.Title), " "), "Meeting")
	id := freeBundle(root, title, started)
	if err := os.WriteFile(filepath.Join(dir, bundleName), []byte(id), 0o600); err != nil {
		return err
	}
	bundle := filepath.Join(root, id)
	writer, err := meetinglog.CreateBundleAt(bundle, title, serveMeetingSTTLabel(cfg), about.Source, started)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_, _ = writer.Close()
			// The sound is still in dir, and the next try starts over.
			err = errors.Join(err, os.RemoveAll(bundle))
		}
	}()

	step(host.StepSound)
	sound := filepath.Join(bundle, meetinglog.BundleAudioName)
	length, err := wavOf(filepath.Join(dir, host.SoundName), sound)
	if err != nil {
		return err
	}
	for _, m := range about.Marks {
		label := ""
		if m.Kind == meetinglog.TypeBookmark {
			label = "important"
		}
		if err := writer.AppendControl(m.Kind, m.AtMS, label, m.Text); err != nil {
			return err
		}
	}
	job := remote.Job{MeetingID: id, BundlePath: bundle, AudioPath: sound, Writer: writer, Title: title, SaidToStop: host.SaidToStop(dir)}
	step(host.StepTranscript)
	if err := do.transcribe(ctx, cfg, job); err != nil {
		return err
	}
	out := host.Written{Meeting: id}
	if do.speakers != nil && speaker.FromAppConfig(cfg).MeetingActive() {
		step(host.StepSpeakers)
		if err := do.speakers(ctx, cfg, job); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintln(os.Stderr, "speakers:", err)
			out.Note = "The speakers could not be told apart"
		}
	}
	destination := cliAutoRouteDest(meeting.FromConfig(cfg), meetingOptions{})
	if destination != "" {
		if err := writer.WriteRoutePlan(destination, "auto"); err != nil {
			return err
		}
	}
	summary, err := writer.CloseAt(started.Add(length))
	closed = true
	if err != nil {
		return err
	}
	if destination != "" {
		if err := do.deliver(ctx, cfg, summary, destination); err != nil {
			// The plan is in the meeting, and `meeting sweep` tries again.
			fmt.Fprintln(os.Stderr, "deliver:", err)
			out.Note = strings.TrimSpace(out.Note + " It could not be sent to " + destination + " yet")
		}
	}
	return host.WriteWritten(dir, out)
}

// removeHalfMade removes the meeting that an earlier try left without an end,
// or gives the ID of the one it finished.
func removeHalfMade(root, dir string) (finished string, err error) {
	name, err := os.ReadFile(filepath.Join(dir, bundleName))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	id := string(name)
	if err != nil || !meeting.ValidBundleID(id) {
		return "", err
	}
	entry, ok := meeting.NewCache().Entry(context.Background(), filepath.Join(root, id))
	if ok && entry.State == meeting.BundleStateReady {
		return id, nil
	}
	return "", os.RemoveAll(filepath.Join(root, id))
}

func freeBundle(root, title string, started time.Time) string {
	id := meeting.BundleName(title, started)
	for n := 2; ; n++ {
		if _, err := os.Lstat(filepath.Join(root, id)); errors.Is(err, os.ErrNotExist) {
			return id
		}
		id = strings.TrimSuffix(meeting.BundleName(title, started), meeting.BundleSuffix) + fmt.Sprintf("-%d", n) + meeting.BundleSuffix
	}
}

// wavOf writes a device's sound as a WAV file, and says how long it is.
func wavOf(sound, path string) (time.Duration, error) {
	in, err := os.Open(sound)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := audio.NewWAVWriter(path, audio.SampleRate)
	if err != nil {
		return 0, err
	}
	raw, count := make([]byte, 64<<10), 0
	for {
		n, readErr := io.ReadFull(in, raw)
		if err := out.Write(samplesOf(raw[:n])); err != nil {
			_ = out.Close()
			return 0, err
		}
		count += n / 2
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			return time.Duration(count) * time.Second / time.Duration(audio.SampleRate), out.Close()
		}
		if readErr != nil {
			_ = out.Close()
			return 0, readErr
		}
	}
}

func samplesOf(pcm []byte) []float32 {
	samples := make([]float32, len(pcm)/2)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
	}
	return samples
}

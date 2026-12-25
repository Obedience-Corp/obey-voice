//go:build !integration

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/listen"
	"github.com/Obedience-Corp/obey-voice/internal/meeting"
	meetinglog "github.com/Obedience-Corp/obey-voice/internal/meeting/log"
	"github.com/Obedience-Corp/obey-voice/internal/meeting/remote"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

type deviceMeeting struct {
	cfg     *config.Config
	dir     string
	started time.Time
	do      meetingSteps
	steps   []string
}

func newDeviceMeeting(t *testing.T) *deviceMeeting {
	t.Helper()
	config.SetConfigDirForTest(t, t.TempDir())
	d := &deviceMeeting{cfg: &config.Config{}, dir: t.TempDir(), started: time.Now().Add(-48 * time.Hour).Truncate(time.Second)}
	d.cfg.Meeting.Dir = t.TempDir()
	d.cfg.Speaker.Enabled, d.cfg.Speaker.Meeting.Enabled = true, true
	data, err := json.Marshal(host.About{
		Title: " Launch \n plan ", Started: d.started, Source: "ios", Bytes: 96_000,
		Marks: []host.Mark{{Kind: "bookmark", AtMS: 1000}, {Kind: "note", AtMS: 2000, Text: "Ask about the price"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Three seconds.
	for name, data := range map[string][]byte{"about.json": data, host.SoundName: make([]byte, 96_000)} {
		if err := os.WriteFile(filepath.Join(d.dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.do = meetingSteps{
		transcribe: func(_ context.Context, _ *config.Config, job remote.Job) error {
			if info, err := os.Stat(job.AudioPath); err != nil || info.Size() != 96_044 {
				t.Errorf("the sound is %v, %v", info, err)
			}
			return job.Writer.OnUtterance(listen.Utterance{Text: "Hello", At: job.Writer.StartedAt().Add(1500 * time.Millisecond)})
		},
		speakers: func(context.Context, *config.Config, remote.Job) error { return nil },
		deliver:  func(context.Context, *config.Config, meetinglog.Summary, string) error { return nil },
	}
	return d
}

func (d *deviceMeeting) write(t *testing.T) error {
	t.Helper()
	d.steps = nil
	return writeDeviceMeeting(t.Context(), d.cfg, d.dir, d.do, func(s string) { d.steps = append(d.steps, s) })
}

func (d *deviceMeeting) written(t *testing.T) (w host.Written) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(d.dir, "written.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

func (d *deviceMeeting) meetings(t *testing.T) []meeting.BundleEntry {
	t.Helper()
	all, _, err := meeting.Index(t.Context(), d.cfg.Meeting.Dir, meeting.IndexOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestADevicesRecordingBecomesAMeetingOfItsOwnTime(t *testing.T) {
	d := newDeviceMeeting(t)
	if err := d.write(t); err != nil {
		t.Fatal(err)
	}
	all := d.meetings(t)
	if len(all) != 1 {
		t.Fatalf("%d meetings", len(all))
	}
	m := all[0]
	if m.ID != d.written(t).Meeting || m.Description != "Launch plan" || !m.StartedAt.Equal(d.started) || m.DurationSeconds != 3 ||
		m.Utterances != 1 || m.Notes != 1 || m.Bookmarks != 1 || m.Source != "ios" || m.State != meeting.BundleStateReady {
		t.Errorf("%+v", m)
	}
	// The answer was lost, and it is asked for again.
	if err := d.write(t); err != nil || len(d.steps) != 0 || len(d.meetings(t)) != 1 {
		t.Errorf("made again: %v, %v", err, d.steps)
	}
}

func TestAMeetingThatCouldNotBeMadeLeavesNothingBehind(t *testing.T) {
	d := newDeviceMeeting(t)
	works, no := d.do.transcribe, errors.New("no model")
	d.do.transcribe = func(context.Context, *config.Config, remote.Job) error { return no }
	if err := d.write(t); !errors.Is(err, no) {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(d.cfg.Meeting.Dir); len(left) != 0 {
		t.Errorf("left %v", left)
	}
	d.do.transcribe = works
	if err := d.write(t); err != nil || len(d.meetings(t)) != 1 {
		t.Errorf("the second try: %v", err)
	}
}

// The computer lost power in the middle of it.
func TestAHalfMadeMeetingIsReplaced(t *testing.T) {
	d := newDeviceMeeting(t)
	other := filepath.Join(d.cfg.Meeting.Dir, meeting.BundleName("Launch plan", d.started))
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	half := "half" + meeting.BundleSuffix
	if _, err := meetinglog.CreateBundle(filepath.Join(d.cfg.Meeting.Dir, half), "Launch plan", "fake", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.dir, bundleName), []byte(half), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.write(t); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d.cfg.Meeting.Dir, half)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the half of it is still there: %v", err)
	}
	if _, err := os.Stat(other); err != nil || d.written(t).Meeting == filepath.Base(other) {
		t.Errorf("another meeting with the same name was used or removed: %v", err)
	}
}

func TestSpeakersThatCannotBeToldApartCostNoTranscript(t *testing.T) {
	d := newDeviceMeeting(t)
	d.do.speakers = func(context.Context, *config.Config, remote.Job) error { return errors.New("no model") }
	if err := d.write(t); err != nil {
		t.Fatal(err)
	}
	if got := d.written(t); got.Meeting == "" || got.Note == "" || got.Error != "" {
		t.Errorf("%+v", got)
	}
}

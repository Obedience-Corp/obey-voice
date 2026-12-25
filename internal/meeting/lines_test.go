package meeting

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/listen"
	meetinglog "github.com/Obedience-Corp/obey-voice/internal/meeting/log"
)

// A meeting that was recorded elsewhere yesterday is yesterday's.
func TestAMeetingFromEarlier(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "talk.meeting")
	started := time.Now().Add(-24 * time.Hour).Truncate(time.Millisecond)
	w, err := meetinglog.CreateBundleAt(bundle, "Talk", "fake", "ios", started)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.AppendControl(meetinglog.TypeNote, 9_000, "", "Ask about the price"); err != nil {
		t.Fatal(err)
	}
	for _, u := range []listen.Utterance{{Text: "Hello there everyone", At: started.Add(4 * time.Second)}, {Text: "Hello", At: started.Add(12 * time.Second)}} {
		if err := w.OnUtterance(u); err != nil {
			t.Fatal(err)
		}
	}
	said := w.Transcripts()
	if err := w.WriteSpeakerAnalysis(meetinglog.SpeakerAnalysis{Status: "complete", Utterances: []meetinglog.SpeakerUtterance{
		{TranscriptRecord: said[0], Speaker: "speaker-1"}, {TranscriptRecord: said[1], Speaker: "unknown"},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.CloseAt(started.Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}

	all, _, err := Index(t.Context(), dir, IndexOptions{})
	if err != nil || len(all) != 1 {
		t.Fatalf("%+v, %v", all, err)
	}
	if got := all[0]; !got.StartedAt.Equal(started) || got.DurationSeconds != 20 || got.State != BundleStateReady || got.Source != "ios" {
		t.Errorf("%+v", got)
	}
	events, err := ReadEvents(all[0].EventsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := []Line{
		{AtMS: said[0].StartMS, Kind: LineSaid, Who: "speaker-1", Text: "Hello there everyone"},
		{AtMS: 9_000, Kind: "note", Text: "Ask about the price"},
		{AtMS: said[1].StartMS, Kind: LineSaid, Text: "Hello"},
	}
	if got := Lines(events); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

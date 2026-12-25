package meeting

import (
	"cmp"
	"slices"

	meetinglog "github.com/Obedience-Corp/obey-voice/internal/meeting/log"
)

// Line is one thing that was said, or that somebody marked, in a meeting.
type Line struct {
	AtMS int64 `json:"at_ms"`
	// Kind is "said", or the mark's type: note, bookmark, pause, resume or
	// segment_gap.
	Kind string `json:"kind"`
	// Who is the speaker's name, or a label such as speaker-1, when it is
	// known who spoke.
	Who  string `json:"who,omitempty"`
	Text string `json:"text,omitempty"`
}

// LineSaid is the Kind of what was said.
const LineSaid = "said"

// Lines is a meeting's transcript and marks, in the order they happened.
func Lines(events []meetinglog.Event) []Line {
	var said, attributed []meetinglog.Event
	lines := []Line{}
	for _, e := range events {
		switch e.Type {
		case meetinglog.TypeUtterance:
			said = append(said, e)
		case meetinglog.TypeSpeakerUtterance:
			attributed = append(attributed, e)
		case meetinglog.TypeNote, meetinglog.TypeBookmark, meetinglog.TypePause, meetinglog.TypeResume, meetinglog.TypeSegmentGap:
			lines = append(lines, Line{AtMS: e.OffsetMs, Kind: e.Type, Text: e.Text})
		}
	}
	for _, e := range meetinglog.MergeAttributedTranscript(said, attributed) {
		at := e.OffsetMs
		if e.EndMS > 0 {
			// The offset of what was said is where it ended.
			at = e.StartMS
		}
		who := e.Label
		if who == "unknown" {
			who = ""
		}
		lines = append(lines, Line{AtMS: at, Kind: LineSaid, Who: who, Text: e.Text})
	}
	slices.SortStableFunc(lines, func(a, b Line) int { return cmp.Compare(a.AtMS, b.AtMS) })
	return lines
}

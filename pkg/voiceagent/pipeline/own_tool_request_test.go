package pipeline

import "testing"

func TestOwnToolRequestsSkipTheWorkDecision(t *testing.T) {
	for input, want := range map[string]bool{
		"Can you set a reminder to tell me a very compelling story in five minutes?": true,
		"Remind me to stretch at three.":           true,
		"Set a timer for ten minutes.":             true,
		"Start the stopwatch.":                     true,
		"Add milk to my todo list.":                true,
		"Read notes.txt and fix the failing test.": false,
		"Check the installed Git version.":         false,
	} {
		if got := ownToolRequest(input); got != want {
			t.Errorf("ownToolRequest(%q) = %v, want %v", input, got, want)
		}
	}
}

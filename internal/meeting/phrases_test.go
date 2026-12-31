package meeting

import "testing"

func TestSaidToStopTakesTheWholeUtterance(t *testing.T) {
	set := StopPhraseSet([]string{"That's a wrap"})
	cases := map[string]bool{
		"Stop recording.":              true,
		"stop recording":               true,
		"end meeting":                  true,
		"that's a wrap":                true,
		"Alright, stop recording.":     true,
		"All right. Stop recording!":   true,
		"Okay, that's a wrap, thanks":  true,
		"please stop recording":        true,
		"stop recording now, please":   true,
		"alright":                      false,
		"I told you to stop recording": false,
		"we should stop recording now": false,
		"":                             false,
	}
	for phrase, want := range cases {
		if got := SaidToStop(set, phrase); got != want {
			t.Errorf("SaidToStop(%q) = %v, want %v", phrase, got, want)
		}
	}
}

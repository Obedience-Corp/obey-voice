package voicesample

// Script is a passage to read aloud. The copy picks up the reader's mood as
// well as their voice, so each one invites a different delivery.
type Script struct {
	Name string
	Text string
}

// Scripts are about 15 to 20 seconds each at a natural pace.
func Scripts() []Script {
	return []Script{
		{"Relaxed", "So here's the thing I keep coming back to. Some days nothing goes right, " +
			"and you wonder why you started. Then one small piece clicks into place, and suddenly " +
			"the whole thing makes sense. I think that's the part I like best."},
		{"Excited", "Okay, you have to hear this! I opened the door, and there it was, just sitting " +
			"on the step like it owned the place. A goose! An actual goose! I said hello, it looked me " +
			"right in the eye, and then it walked straight into my kitchen!"},
		{"Storytelling", "Long after the last boat had gone, a single light still burned at the end " +
			"of the pier. Nobody in the village would say who kept it. But every winter, when the fog " +
			"rolled in thick and cold, somebody climbed those stairs."},
	}
}

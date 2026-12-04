package events

// Resting reports an assistant that sleeps until it is named falling asleep
// (Asleep true: nothing said nearby is recognised, only a keyword listener
// hears the microphone) and starting to recognise speech again (false). It is
// the cue for whatever shows the assistant's state.
type Resting struct {
	Asleep bool
}

func (Resting) eventType() string { return "resting" }

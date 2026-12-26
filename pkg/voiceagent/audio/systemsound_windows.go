package audio

import (
	"context"

	"github.com/gen2brain/malgo"
)

// RecordSystemSound records what this computer plays until ctx ends, and
// returns the rate it recorded at. onBlock runs on the audio thread and owns
// the slice it is given. Windows sends nothing while nothing plays.
func RecordSystemSound(ctx context.Context, onBlock func([]float32)) (int, error) {
	return deviceRecording{
		what:     "this computer's sound",
		backends: []malgo.Backend{malgo.BackendWasapi},
		kind:     malgo.Loopback,
		pauses:   true,
	}.run(ctx, onBlock)
}

package audio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/gen2brain/malgo"
)

// RecordSystemSound records what this computer plays until ctx ends, and
// returns the rate it recorded at. onBlock runs on the audio thread and owns
// the slice it is given.
func RecordSystemSound(ctx context.Context, onBlock func([]float32)) (int, error) {
	return deviceRecording{
		what:     "this computer's sound (it needs PulseAudio or PipeWire)",
		backends: []malgo.Backend{malgo.BackendPulseaudio},
		kind:     malgo.Capture,
		choose:   chooseDefaultMonitor,
	}.run(ctx, onBlock)
}

// chooseDefaultMonitor picks the input that carries what the default output
// plays. PulseAudio also calls it @DEFAULT_MONITOR@, which PipeWire refuses.
func chooseDefaultMonitor(mctx malgo.Context, sub *malgo.SubConfig) (func(), error) {
	outputs, err := mctx.Devices(malgo.Playback)
	if err != nil {
		return nil, fmt.Errorf("find the default output: %w", err)
	}
	i := slices.IndexFunc(outputs, func(d malgo.DeviceInfo) bool { return d.IsDefault != 0 })
	if i < 0 {
		return nil, errors.New("no default output to record from")
	}
	id := outputs[i].ID
	end := max(bytes.IndexByte(id[:], 0), 0)
	copy(id[end:], ".monitor")
	ptr, release := copyDeviceIDToC(id)
	sub.DeviceID = ptr
	return release, nil
}

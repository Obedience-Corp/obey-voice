package audio

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"sync/atomic"
	"time"

	"github.com/gen2brain/malgo"
)

// recorderStallTimeout ends a recording whose device has stopped delivering.
const recorderStallTimeout = 5 * time.Second

// RecordMono records the named microphone ("" is the system default) until ctx
// ends, and returns the rate it recorded at. Capture runs at 16 kHz for speech
// recognition; this keeps the device's own rate, so a voice keeps its detail.
// onBlock runs on the audio thread and owns the slice it is given.
func RecordMono(ctx context.Context, deviceName string, onBlock func([]float32)) (int, error) {
	return deviceRecording{
		what: "the microphone",
		kind: malgo.Capture,
		choose: func(mctx malgo.Context, sub *malgo.SubConfig) (func(), error) {
			return selectDevice(mctx, malgo.Capture, deviceName, sub)
		},
	}.run(ctx, onBlock)
}

// deviceRecording is a mono recording at the device's own rate.
type deviceRecording struct {
	what     string
	backends []malgo.Backend
	kind     malgo.DeviceType
	// choose picks the device and returns what frees its ID. Nil is the default.
	choose func(malgo.Context, *malgo.SubConfig) (func(), error)
	// pauses is set for a device that sends nothing while there is no sound.
	pauses bool
}

func (r deviceRecording) run(ctx context.Context, onBlock func([]float32)) (int, error) {
	if err := DevicesOff(); err != nil {
		return 0, err
	}
	mctx, err := malgo.InitContext(r.backends, malgo.ContextConfig{}, nil)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", r.what, err)
	}
	defer func() {
		_ = mctx.Uninit()
		mctx.Free()
	}()

	cfg := malgo.DefaultDeviceConfig(r.kind)
	cfg.Capture.Format = malgo.FormatF32
	cfg.Capture.Channels = 1
	cfg.SampleRate = 0
	if r.choose != nil {
		release, err := r.choose(mctx.Context, &cfg.Capture)
		if err != nil {
			return 0, err
		}
		defer release()
	}

	var lastData atomic.Int64
	device, err := malgo.InitDevice(mctx.Context, cfg, malgo.DeviceCallbacks{
		Data: func(_, input []byte, _ uint32) {
			lastData.Store(time.Now().UnixNano())
			samples := make([]float32, len(input)/4)
			for i := range samples {
				samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(input[i*4:]))
			}
			onBlock(samples)
		},
	})
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", r.what, err)
	}
	defer device.Uninit()
	rate := int(device.SampleRate())
	lastData.Store(time.Now().UnixNano())
	if err := device.Start(); err != nil {
		return 0, fmt.Errorf("start %s: %w", r.what, err)
	}

	check := time.NewTicker(time.Second)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return rate, nil
		case <-check.C:
			if !r.pauses && time.Since(time.Unix(0, lastData.Load())) > recorderStallTimeout {
				return rate, fmt.Errorf("%s stopped sending sound", r.what)
			}
		}
	}
}

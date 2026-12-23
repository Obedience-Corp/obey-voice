package audio

import (
	"context"
	"encoding/binary"
	"errors"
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
	if err := DevicesOff(); err != nil {
		return 0, err
	}
	mctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return 0, fmt.Errorf("init audio context: %w", err)
	}
	defer func() {
		_ = mctx.Uninit()
		mctx.Free()
	}()

	cfg := malgo.DefaultDeviceConfig(malgo.Capture)
	cfg.Capture.Format = malgo.FormatF32
	cfg.Capture.Channels = 1
	cfg.SampleRate = 0
	release, err := selectDevice(mctx.Context, malgo.Capture, deviceName, &cfg.Capture)
	if err != nil {
		return 0, err
	}
	defer release()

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
		return 0, fmt.Errorf("open microphone: %w", err)
	}
	defer device.Uninit()
	rate := int(device.SampleRate())
	lastData.Store(time.Now().UnixNano())
	if err := device.Start(); err != nil {
		return 0, fmt.Errorf("start microphone: %w", err)
	}

	check := time.NewTicker(time.Second)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return rate, nil
		case <-check.C:
			if time.Since(time.Unix(0, lastData.Load())) > recorderStallTimeout {
				return rate, errors.New("the microphone stopped sending sound")
			}
		}
	}
}

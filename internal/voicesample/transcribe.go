package voicesample

import (
	"context"
	"errors"
	"fmt"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
)

// ErrNoRecogniser means the words have to be typed: the configured speech
// recognition is not installed, and this never downloads it.
var ErrNoRecogniser = errors.New("speech recognition is not installed")

// Transcribe writes down what is said in a sample, on this computer.
func Transcribe(ctx context.Context, cfg *config.Config, s Sample) (string, error) {
	manifest, err := config.ManifestFor(cfg, config.AssetRequest{NeedSTT: true})
	if err != nil {
		return "", err
	}
	for _, asset := range manifest.Status(config.ModelsDirFrom(cfg)) {
		if !asset.Installed {
			return "", fmt.Errorf("%w: %s", ErrNoRecogniser, asset.Name)
		}
	}
	copied := *cfg
	copied.VADEnabled = true
	decoder, _, closeDecoder, err := stt.NewSegmentDecoder(&copied)
	if err != nil {
		return "", err
	}
	if closeDecoder != nil {
		defer closeDecoder()
	}
	return decoder.DecodeSegment(ctx, audio.ResampleLinear(s.Samples, s.Rate, audio.SampleRate))
}

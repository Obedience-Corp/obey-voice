//go:build !darwin && !linux && !windows

package audio

import (
	"context"
	"errors"
)

// RecordSystemSound is not available on this system.
func RecordSystemSound(context.Context, func([]float32)) (int, error) {
	return 0, errors.New("recording the computer's sound does not work on this system")
}

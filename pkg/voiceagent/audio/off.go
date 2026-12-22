package audio

import (
	"errors"
	"sync/atomic"
)

var devicesOff atomic.Pointer[error]

// TurnDevicesOff has every microphone and speaker this process tries to open
// from here on fail with why. A conversation whose window is on another
// computer must not listen to, or play in, the room this one is in.
func TurnDevicesOff(why string) {
	err := errors.New(why)
	devicesOff.Store(&err)
}

// DevicesOff is why devices are off, or nil when they are not.
func DevicesOff() error {
	if err := devicesOff.Load(); err != nil {
		return *err
	}
	return nil
}

package audio

import (
	"strings"
	"testing"
)

func TestDevicesOff(t *testing.T) {
	if err := DevicesOff(); err != nil {
		t.Fatalf("off to begin with: %v", err)
	}
	TurnDevicesOff("not in this room")
	t.Cleanup(func() { devicesOff.Store(nil) })
	if err := new(Capture).openMalgoDevice(); err == nil || !strings.Contains(err.Error(), "not in this room") {
		t.Errorf("a microphone opened: %v", err)
	}
}

//go:build desktopfixture

package main

import (
	"errors"
	"os"

	engine "github.com/Obedience-Corp/obey-voice/cmd/obey-voice/cmd"
	"github.com/Obedience-Corp/obey-voice/internal/connect/window"
)

// connectSound hears and plays files. The fixture never opens a device.
func connectSound() (window.Sound, error) {
	script, out := os.Getenv("OBEY_VOICE_SOUND_SCRIPT"), os.Getenv("OBEY_VOICE_SOUND_OUT")
	if script == "" || out == "" {
		return nil, errors.New("the fixture needs OBEY_VOICE_SOUND_SCRIPT and OBEY_VOICE_SOUND_OUT for sound")
	}
	return engine.ConnectSound(script, out)
}

//go:build !integration

package cmd

import "github.com/Obedience-Corp/obey-voice/internal/connect/window"

// ConnectSound is this computer's microphone and speaker, chosen in its own
// settings, for a conversation on another computer. Nothing is opened yet.
// script and out put files in their place: see window.NewSound.
func ConnectSound(script, out string) (window.Sound, error) {
	cfg, err := loadConversationSettings()
	if err != nil {
		return nil, err
	}
	return window.NewSound(cfg, script, out)
}

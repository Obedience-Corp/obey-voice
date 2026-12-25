package audio

import "errors"

// ErrSystemSoundNotAllowed is returned while macOS keeps the sound it plays
// from this app.
var ErrSystemSoundNotAllowed = errors.New("macOS does not let this terminal record the computer's sound yet. " +
	"Allow it in System Settings, Privacy & Security, Screen & System Audio Recording, then reopen the terminal")

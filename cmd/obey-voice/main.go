package main

import (
	"os"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceapp"
)

// The application is assembled in pkg/voiceapp so that a program outside this
// repository can start exactly what this one starts.
func main() {
	os.Exit(voiceapp.Main())
}

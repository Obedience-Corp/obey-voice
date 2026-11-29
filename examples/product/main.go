// Command product is the Obey Voice application running as another product:
// its own name, its own command, and its own directories for settings,
// sessions, personas and models.
//
// Like examples/app it is a separate module, so it is held to what a program
// in another repository may import. pkg/voiceapp's tests build it and check
// that nothing it shows or writes on a first run is Obey Voice's.
package main

import (
	"os"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceapp"
)

func main() {
	os.Exit(voiceapp.Run(voiceapp.Product{
		Name:    "Example Voice",
		Slug:    "example-voice",
		Command: "example",
		Tagline: "an example product",
	}))
}

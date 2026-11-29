// Command app is the whole Obey Voice application started from outside its
// repository.
//
// It is a separate module with a replace directive, like examples/embed, and
// for the same reason: compiling in-tree would succeed even if the entry point
// leaned on something only this repository may import. pkg/voiceapp's tests
// build it and compare it with obey-voice itself.
package main

import (
	"os"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceapp"
)

func main() {
	os.Exit(voiceapp.Main())
}

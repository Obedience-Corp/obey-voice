package host

import (
	"os"

	"github.com/Obedience-Corp/obey-voice/internal/localsocket"
)

func lockFile(*os.File) error { return localsocket.ErrUnsupported }

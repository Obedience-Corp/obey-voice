package host

import (
	"os"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
)

func lockFile(*os.File) error { return agentlink.ErrUnsupported }

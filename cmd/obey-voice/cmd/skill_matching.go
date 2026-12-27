package cmd

import (
	"context"
	"fmt"
	"os"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// fetchSkillMatching downloads the small model that matches skills while the
// conversation goes on. Skills work without it, only less readily, so nothing
// waits for it, and the next start tries again after a failure.
func fetchSkillMatching(ctx context.Context, cfg *config.Config) {
	if !config.BuiltinSkillMatching(cfg) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		if err := config.EnsureSkillMatching(ctx, cfg); err != nil {
			fmt.Fprintf(os.Stderr, "obey-voice: the model that matches skills is not here yet: %v\n", err)
		}
	}()
}

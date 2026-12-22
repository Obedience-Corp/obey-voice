package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

var (
	modelsEnsureDrama3       bool
	modelsEnsureDrama3Engine string

	installDrama3Fn = config.InstallDrama3
)

// runEnsureDrama3 installs Drama 3, which is never part of a plain ensure:
// nobody should start a 24.6 GB download without asking for it.
func runEnsureDrama3(cmd *cobra.Command, cfg *config.Config, backend string, asJSON bool) error {
	if asJSON {
		return ensureDrama3JSON(cmd, cfg, backend)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "%s\n\nThe model is a %s download. You can stop with Ctrl-C and run this again to continue.\n\n", config.Drama3License, config.Drama3DownloadSize)
	shown := map[string]int{}
	device, err := installDrama3Fn(cmd.Context(), cfg, backend, func(p config.AssetProgress) {
		switch step := int(p.Pct) / 5; p.Phase {
		case "skipped":
			fmt.Fprintf(out, "  %s: already installed\n", p.Asset)
		case "verify":
			fmt.Fprintf(out, "  %s: checking the file…\n", p.Asset)
		case "done":
			fmt.Fprintf(out, "  %s: installed\n", p.Asset)
		case "download":
			if last, seen := shown[p.Asset]; !seen || step > last {
				shown[p.Asset] = step
				fmt.Fprintf(out, "  %s: %3.0f%%  %.1f of %.1f GB\n", p.Asset, p.Pct, float64(p.Bytes)/1e9, float64(p.Total)/1e9)
			}
		}
	})
	if errors.Is(err, context.Canceled) {
		return errors.New("stopped; run `obey-voice models ensure --drama-3` again to continue")
	}
	if err != nil {
		return fmt.Errorf("models ensure: %w", err)
	}
	recordModelClaims(cmd.Context())
	fmt.Fprintf(out, "\nDrama 3 is ready on %s.\n", drama3DeviceLabel(device))
	if len(config.Drama3RegisteredVoiceNames(config.ModelsDirFrom(cfg))) == 0 {
		fmt.Fprint(out, "Next, add a voice: in the app, Settings → Voice → Add a voice…, or see `obey-voice voices register --help`.\n")
	}
	return nil
}

func drama3DeviceLabel(d audiocpp.Device) string {
	if d.Backend == "cpu" {
		return "the CPU. Speech will be made slower than it plays; a GPU is much faster"
	}
	return fmt.Sprintf("%s (%s)", d.Description, d.Backend)
}

func ensureDrama3JSON(cmd *cobra.Command, cfg *config.Config, backend string) error {
	start := time.Now()
	enc := json.NewEncoder(cmd.OutOrStdout())
	done := modelsEnsureDone{Done: true, Installed: []string{}, Skipped: []string{}, ModelsDir: config.ModelsDirFrom(cfg)}
	current := ""
	_, err := installDrama3Fn(cmd.Context(), cfg, backend, func(p config.AssetProgress) {
		_ = enc.Encode(p)
		current = p.Asset
		switch p.Phase {
		case "done":
			done.Installed = append(done.Installed, p.Asset)
		case "skipped":
			done.Skipped = append(done.Skipped, p.Asset)
		}
	})
	if err != nil {
		text := err.Error()
		if errors.Is(err, context.Canceled) {
			text = context.Canceled.Error()
		}
		_ = enc.Encode(modelsEnsureFailed{Error: text, Asset: current})
		return fmt.Errorf("models ensure: %w", err)
	}
	recordModelClaims(cmd.Context())
	done.ElapsedMs = time.Since(start).Milliseconds()
	return enc.Encode(done)
}

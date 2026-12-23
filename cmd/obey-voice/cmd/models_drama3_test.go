package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func ensureDrama3(t *testing.T, asJSON bool, result error) (string, error) {
	t.Helper()
	old := installDrama3Fn
	t.Cleanup(func() { installDrama3Fn = old })
	installDrama3Fn = func(_ context.Context, _ *config.Config, backend string, progress func(config.AssetProgress)) (audiocpp.Device, error) {
		if backend != "vulkan" {
			t.Errorf("engine = %q", backend)
		}
		progress(config.AssetProgress{Asset: "engine", Phase: "skipped"})
		for pct := range 101 {
			progress(config.AssetProgress{Asset: "model", Phase: "download", Pct: float64(pct), Bytes: int64(pct) * 246_000_000, Total: 24_600_000_000})
		}
		if result == nil {
			progress(config.AssetProgress{Asset: "model", Phase: "done"})
		}
		return audiocpp.Device{Backend: "vulkan", Description: "Test GPU"}, result
	}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetContext(t.Context())
	err := runEnsureDrama3(cmd, &config.Config{ModelsDir: t.TempDir()}, "vulkan", asJSON)
	return out.String(), err
}

func TestEnsureDrama3(t *testing.T) {
	out, err := ensureDrama3(t, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Built with Fish Audio", "24.6 GB", " 50%  12.3 of 24.6 GB", "ready on Test GPU (vulkan)", "add a voice"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "Fish Audio") > strings.Index(out, "engine:") || strings.Count(out, "\n") > 40 {
		t.Errorf("the license is late or progress floods:\n%s", out)
	}
	if _, err := ensureDrama3(t, false, context.Canceled); err == nil || !strings.Contains(err.Error(), "again to continue") {
		t.Errorf("stopped: %v", err)
	}
}

func TestEnsureDrama3JSONEndsWithOneResult(t *testing.T) {
	last := func(out string) map[string]any {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		var got map[string]any
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	out, err := ensureDrama3(t, true, nil)
	if got := last(out); err != nil || got["done"] != true || len(got["installed"].([]any)) != 1 {
		t.Errorf("result = %v, %v", got, err)
	}
	out, err = ensureDrama3(t, true, errors.New("disk full"))
	if got := last(out); err == nil || got["done"] != false || got["error"] != "disk full" || got["asset"] != "model" {
		t.Errorf("result = %v, %v", got, err)
	}
}

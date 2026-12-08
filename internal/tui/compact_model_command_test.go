package tui

import (
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
)

func TestCompactModelListChoosesOnlyAnInstalledModel(t *testing.T) {
	chosen := ""
	m := &conversationModel{}
	m.deps.compactModel = func() (string, bool, bool) { return "small", chosen != "", true }
	m.deps.setCompactModel = func(model string) { chosen = model }
	info := discovery.ProviderInfo{Available: true, Models: []string{"small:latest", "big:latest"}}

	m.onModelList(modelListMsg{info: info, want: "missing", compaction: true})
	if chosen != "" {
		t.Fatalf("chose %q for a model that is not installed", chosen)
	}
	m.onModelList(modelListMsg{info: info, want: "big", compaction: true})
	if chosen != "big:latest" {
		t.Fatalf("chosen = %q", chosen)
	}
}

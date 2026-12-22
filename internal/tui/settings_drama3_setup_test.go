package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func drama3Settings(t *testing.T) settingsModel {
	t.Helper()
	m, _, _ := openaiSpeechSettings(t, "default")
	recordSaves(&m)
	m.cfg.TTSProvider, m.cfg.ModelsDir = config.Drama3ProviderName, t.TempDir()
	return m
}

func TestDrama3InstallsOnlyWhenAsked(t *testing.T) {
	m := drama3Settings(t)
	var installCtx context.Context
	m.drama3Setup.install = func(ctx context.Context, _ *config.Config, _ string, progress func(config.AssetProgress)) (audiocpp.Device, error) {
		installCtx = ctx
		progress(config.AssetProgress{Asset: "Drama 3 model", Phase: "download", Bytes: 12_300_000_000, Total: 24_600_000_000, Pct: 50})
		return audiocpp.Device{Backend: "metal", Description: "Test GPU"}, nil
	}
	m.selectTTSProvider(config.Drama3ProviderName)
	if installCtx != nil || m.drama3Setup.running {
		t.Fatal("choosing the engine started a 24.6 GB download")
	}
	rows := m.drama3SetupRows()
	if len(rows) != 1 || !strings.Contains(rows[0].name, "24.6 GB") || !strings.Contains(rows[0].help, "Built with Fish Audio") {
		t.Fatalf("install row = %+v", rows)
	}
	batch := rows[0].run(&m)().(tea.BatchMsg)
	if rows := m.drama3SetupRows(); len(rows) != 1 || rows[0].verb != "stop" {
		t.Fatalf("no way to stop: %+v", rows)
	}
	done := batch[1]()
	m, _ = m.Update(batch[0]())
	if !strings.Contains(m.message, "50% · 12.3 of 24.6 GB") {
		t.Errorf("progress = %q", m.message)
	}
	m, _ = m.Update(done)
	if m.drama3Setup.running || !strings.Contains(m.message, "ready on Test GPU") {
		t.Errorf("after install: running %v, %q", m.drama3Setup.running, m.message)
	}
}

func TestDrama3InstallCanStopAndFail(t *testing.T) {
	m := drama3Settings(t)
	var installCtx context.Context
	result := error(nil)
	m.drama3Setup.install = func(ctx context.Context, _ *config.Config, _ string, _ func(config.AssetProgress)) (audiocpp.Device, error) {
		installCtx = ctx
		return audiocpp.Device{}, errors.Join(result, ctx.Err())
	}
	batch := m.startDrama3Setup()().(tea.BatchMsg)
	m.drama3SetupRows()[0].run(&m)
	late := batch[1]()
	if installCtx.Err() == nil {
		t.Error("stop did not cancel the download")
	}
	if m, _ = m.Update(late); m.message != drama3Stopped {
		t.Errorf("a late result replaced the message: %q", m.message)
	}
	result = errors.New("disk full")
	batch = m.startDrama3Setup()().(tea.BatchMsg)
	if m, _ = m.Update(batch[1]()); !strings.Contains(m.message, "disk full") || m.drama3SetupRows()[0].verb != "install" {
		t.Errorf("after a failure: %q, %+v", m.message, m.drama3SetupRows())
	}
}

func TestInstalledDrama3HasNoInstallRow(t *testing.T) {
	m := drama3Settings(t)
	for _, name := range []string{"audio-cpp/bin/audiocpp_server", "drama-3/" + audiocpp.Drama3File} {
		path := filepath.Join(m.cfg.ModelsDir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, nil, 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	if rows := m.drama3SetupRows(); rows != nil {
		t.Errorf("rows = %+v", rows)
	}
}

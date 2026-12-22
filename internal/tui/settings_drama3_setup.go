package tui

import (
	"context"
	"errors"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// drama3Setup is the Drama 3 install started from Settings → Voice. It is its
// own row, not part of choosing the engine: the download is 24.6 GB.
type drama3Setup struct {
	seq     int64
	running bool
	ctx     context.Context
	cancel  context.CancelFunc
	events  *eventBridge
	install func(context.Context, *config.Config, string, func(config.AssetProgress)) (audiocpp.Device, error)
}

type drama3ProgressMsg struct {
	seq      int64
	progress config.AssetProgress
}

type drama3DoneMsg struct {
	seq    int64
	device audiocpp.Device
	err    error
}

func (s *drama3Setup) stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.seq = speechSetupSeq.Add(1)
	s.cancel, s.events, s.running = nil, nil, false
}

const drama3Stopped = "Drama 3 install stopped; install again to continue"

func (m settingsModel) drama3SetupRows() []settingRow {
	if m.drama3Setup.running {
		return []settingRow{{
			name: "Stop installing Drama 3", kind: rowAction, verb: "stop",
			help: "What has been downloaded is kept; installing again continues from there.",
			run: func(m *settingsModel) tea.Cmd {
				m.drama3Setup.stop()
				m.message = drama3Stopped
				return nil
			},
		}}
	}
	if activeTTSProvider(m.cfg) != config.Drama3ProviderName || config.Drama3Missing(config.ModelsDirFrom(m.cfg)) == "" {
		return nil
	}
	return []settingRow{{
		name: "Install Drama 3 (" + config.Drama3DownloadSize + ")", kind: rowAction, verb: "install",
		help: "Made by Fish Audio: free for commercial use under $500,000 yearly revenue, with a \"Built with Fish Audio\" credit. Leaving Settings pauses the download.",
		run:  func(m *settingsModel) tea.Cmd { return m.startDrama3Setup() },
	}}
}

func (m *settingsModel) startDrama3Setup() tea.Cmd {
	s := &m.drama3Setup
	if s.running {
		return nil
	}
	s.stop()
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.running, s.events = true, newEventBridge(16)
	ctx, events, seq, install, cfg := s.ctx, s.events, s.seq, s.install, *m.cfg
	if install == nil {
		install = config.InstallDrama3
	}
	m.message = "Installing Drama 3…"
	return tea.Batch(events.waitContext(ctx), func() tea.Msg {
		device, err := install(ctx, &cfg, "", func(p config.AssetProgress) {
			events.send(drama3ProgressMsg{seq: seq, progress: p})
		})
		return drama3DoneMsg{seq: seq, device: device, err: err}
	})
}

func (m *settingsModel) applyDrama3Setup(msg tea.Msg) tea.Cmd {
	s := &m.drama3Setup
	switch msg := msg.(type) {
	case drama3ProgressMsg:
		if msg.seq != s.seq || !s.running {
			return nil
		}
		m.message = drama3ProgressText(msg.progress)
		return s.events.waitContext(s.ctx)
	case drama3DoneMsg:
		if msg.seq != s.seq || !s.running {
			return nil
		}
		s.stop()
		m.buildTTSItems()
		m.clampCursor()
		switch {
		case errors.Is(msg.err, context.Canceled):
			m.message = drama3Stopped
		case msg.err != nil:
			m.message = fmt.Sprintf("Drama 3 install failed: %v", msg.err)
		case msg.device.Backend == "cpu":
			m.message = "Drama 3 is ready on the CPU, which is slow · now add a voice"
		default:
			m.message = fmt.Sprintf("Drama 3 is ready on %s · now add a voice", msg.device.Description)
		}
	}
	return nil
}

func drama3ProgressText(p config.AssetProgress) string {
	switch p.Phase {
	case "download":
		return fmt.Sprintf("%s: %d%% · %.1f of %.1f GB", p.Asset, int(p.Pct), float64(p.Bytes)/1e9, float64(p.Total)/1e9)
	case "verify":
		return p.Asset + ": checking the file…"
	case "extract":
		return p.Asset + ": unpacking…"
	default:
		return p.Asset + "…"
	}
}

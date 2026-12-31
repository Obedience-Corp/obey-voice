package tui

import (
	"context"
	"os"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
)

// scanDemoHost is a computer that a phone is added to with the code it shows.
type scanDemoHost struct {
	fakeHost
	status hostctl.Status
}

func (h *scanDemoHost) tell(after time.Duration) {
	status := h.status
	go func() {
		time.Sleep(after)
		h.updates <- hostctl.Update{Status: status}
	}()
}

func (h *scanDemoHost) Code(context.Context, bool) (hostctl.Code, error) {
	code := hostctl.Code{Code: "482913-ABCD-EFGH-JKMN-PQRS", Address: h.status.Address, Expires: time.Now().Add(10 * time.Minute)}
	h.status.Code = &code
	h.tell(0)
	// The phone scans it, which uses the code up.
	h.status.Code = nil
	h.status.Devices = []hostctl.Device{{ID: "1", Name: "Phone", Paired: time.Now(), LastSeen: time.Now()}}
	h.tell(7 * time.Second)
	return code, nil
}

func (h *scanDemoHost) Allow(string) error {
	h.status.Devices[0].Allowed, h.status.Devices[0].Connected = true, true
	h.tell(0)
	return nil
}

type scanDemo struct{ hostModel }

func (d scanDemo) Init() tea.Cmd { return d.next() }

func (d scanDemo) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return d, tea.Quit
		}
	case switchScreenMsg:
		return d, tea.Quit
	}
	var cmd tea.Cmd
	d.hostModel, cmd = d.hostModel.Update(msg)
	return d, cmd
}

// TestHostScanDemo is the real screen on an invented computer, for
// demos/host-scan.tape.
func TestHostScanDemo(t *testing.T) {
	if os.Getenv("OBEY_VOICE_HOST_SCAN_DEMO") == "" {
		t.Skip("run by demos/host-scan.tape")
	}
	h := &scanDemoHost{fakeHost: fakeHost{updates: make(chan hostctl.Update)}, status: nearby()}
	h.status.Name, h.status.Address = "Desk", "192.0.2.20:7263"
	h.tell(0)
	m := newHostScreen(t.Context(), h)
	defer m.close()
	graphics := detectMediaGraphics(os.Getenv, os.Stdout)
	defer graphics.close()
	m.adoptGraphics(graphics)
	if _, err := tea.NewProgram(scanDemo{m}, tea.WithAltScreen()).Run(); err != nil {
		t.Fatal(err)
	}
}

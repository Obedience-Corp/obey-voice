//go:build !integration

package cmd

// SPIKE (WI-b8d676): one agent process, two kinds of interface on a local
// socket. `background agent` runs the chat with no terminal and serves
// JSON lines; `background attach` puts this terminal on it; `background
// watch` prints its state. Throwaway.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/presence"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// agentWire is one JSON line in either direction.
type agentWire struct {
	T       string               `json:"t"`
	W       int                  `json:"w,omitempty"`
	H       int                  `json:"h,omitempty"`
	Profile int                  `json:"profile,omitempty"`
	Key     *tea.Key             `json:"key,omitempty"`
	Mouse   *tea.MouseEvent      `json:"mouse,omitempty"`
	Kind    string               `json:"kind,omitempty"`
	Text    string               `json:"text,omitempty"`
	Enabled bool                 `json:"enabled,omitempty"`
	View    string               `json:"view,omitempty"`
	State   *appTUI.DesktopState `json:"state,omitempty"`
}

func agentSocket() string {
	return filepath.Join(presence.Dir(config.CurrentProduct().Slug), "agent.sock")
}

type agentClient struct {
	mu       sync.Mutex
	enc      *json.Encoder
	terminal bool
	watching bool
}

func (c *agentClient) send(w agentWire) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.enc.Encode(w)
}

type agentHub struct {
	mu      sync.Mutex
	clients map[*agentClient]bool
	last    *appTUI.DesktopState
}

func (h *agentHub) each(fn func(*agentClient)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		fn(c)
	}
}

func newAgentSpikeCmds() []*cobra.Command {
	var textOnly, silent bool
	agent := &cobra.Command{
		Use: "agent", Hidden: true, Short: "SPIKE: run the chat with no terminal and serve it on a local socket",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			path := agentSocket()
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			_ = os.Remove(path)
			ln, err := net.Listen("unix", path)
			if err != nil {
				return err
			}
			defer ln.Close()
			defer os.Remove(path)

			rt, err := BuildDesktopConversation(ctx, DesktopOptions{TextOnly: textOnly, Silent: silent}, func(s string) { fmt.Fprintln(cmd.OutOrStdout(), "  "+s) })
			if err != nil {
				return err
			}
			hub := &agentHub{clients: map[*agentClient]bool{}}
			ctl := appTUI.StartAgent(ctx, rt,
				func(s appTUI.DesktopState) {
					hub.mu.Lock()
					hub.last = &s
					hub.mu.Unlock()
					hub.each(func(c *agentClient) {
						if c.watching {
							go c.send(agentWire{T: "state", State: &s})
						}
					})
				},
				func(view string, detached bool) {
					hub.each(func(c *agentClient) {
						if !c.terminal {
							return
						}
						if detached {
							c.terminal = false
							go c.send(agentWire{T: "detached"})
							return
						}
						go c.send(agentWire{T: "frame", View: view})
					})
				})
			fmt.Fprintf(cmd.OutOrStdout(), "  Agent up: session %s on %s\n", rt.SessionID, path)
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					go serveAgentClient(conn, hub, ctl)
				}
			}()
			return ctl.Wait()
		},
	}
	agent.Flags().BoolVar(&textOnly, "text", false, "no microphone")
	agent.Flags().BoolVar(&silent, "silent", false, "no voice")

	attach := &cobra.Command{
		Use: "attach", Hidden: true, Short: "SPIKE: put this terminal on the running agent",
		RunE: func(cmd *cobra.Command, _ []string) error { return attachTerminal() },
	}
	watch := &cobra.Command{
		Use: "watch", Hidden: true, Short: "SPIKE: print the running agent's state as JSON lines",
		RunE: func(cmd *cobra.Command, args []string) error {
			conn, err := net.Dial("unix", agentSocket())
			if err != nil {
				return err
			}
			defer conn.Close()
			enc := json.NewEncoder(conn)
			_ = enc.Encode(agentWire{T: "watch"})
			for _, text := range args {
				_ = enc.Encode(agentWire{T: "action", Kind: "text", Text: text})
			}
			scan := bufio.NewScanner(conn)
			scan.Buffer(make([]byte, 1<<16), 32<<20)
			for scan.Scan() {
				fmt.Fprintln(cmd.OutOrStdout(), scan.Text())
			}
			return scan.Err()
		},
	}
	return []*cobra.Command{agent, attach, watch}
}

func serveAgentClient(conn net.Conn, hub *agentHub, ctl *appTUI.DesktopController) {
	c := &agentClient{enc: json.NewEncoder(conn)}
	hub.mu.Lock()
	hub.clients[c] = true
	hub.mu.Unlock()
	defer func() {
		hub.mu.Lock()
		wasTerminal := c.terminal
		delete(hub.clients, c)
		others := false
		for o := range hub.clients {
			others = others || o.terminal
		}
		hub.mu.Unlock()
		if wasTerminal && !others {
			ctl.Relay(appTUI.DetachMsg())
		}
		conn.Close()
	}()
	scan := bufio.NewScanner(conn)
	scan.Buffer(make([]byte, 1<<16), 32<<20)
	for scan.Scan() {
		var w agentWire
		if json.Unmarshal(scan.Bytes(), &w) != nil {
			continue
		}
		switch w.T {
		case "attach":
			hub.mu.Lock()
			c.terminal = true
			hub.mu.Unlock()
			ctl.Relay(appTUI.AttachMsg{Width: w.W, Height: w.H, Profile: w.Profile})
		case "size":
			ctl.Relay(tea.WindowSizeMsg{Width: w.W, Height: w.H})
		case "key":
			if w.Key != nil {
				ctl.Relay(tea.KeyMsg(*w.Key))
			}
		case "mouse":
			if w.Mouse != nil {
				ctl.Relay(tea.MouseMsg(*w.Mouse))
			}
		case "focus":
			ctl.Relay(tea.FocusMsg{})
		case "blur":
			ctl.Relay(tea.BlurMsg{})
		case "watch":
			hub.mu.Lock()
			c.watching = true
			last := hub.last
			hub.mu.Unlock()
			if last != nil {
				c.send(agentWire{T: "state", State: last})
			}
		case "action":
			ctl.Send(appTUI.DesktopAction{Kind: w.Kind, Text: w.Text, Enabled: w.Enabled})
		}
	}
}

// attachModel is the whole terminal client: keys and size go to the agent,
// and what the agent draws is shown.
type attachModel struct {
	enc      *json.Encoder
	view     string
	attached bool
	gone     string
}
type frameMsg string
type goneMsg string

func (m attachModel) Init() tea.Cmd { return nil }
func (m attachModel) View() string {
	if m.view == "" {
		return "  Connecting…"
	}
	return m.view
}
func (m attachModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if !m.attached {
			m.attached = true
			_ = m.enc.Encode(agentWire{T: "attach", W: msg.Width, H: msg.Height, Profile: int(lipgloss.ColorProfile())})
		} else {
			_ = m.enc.Encode(agentWire{T: "size", W: msg.Width, H: msg.Height})
		}
	case tea.KeyMsg:
		// ctrl+\ always closes this window, whatever the agent does with keys.
		if msg.String() == "ctrl+\\" {
			return m, tea.Quit
		}
		k := tea.Key(msg)
		_ = m.enc.Encode(agentWire{T: "key", Key: &k})
	case tea.MouseMsg:
		e := tea.MouseEvent(msg)
		_ = m.enc.Encode(agentWire{T: "mouse", Mouse: &e})
	case tea.FocusMsg:
		_ = m.enc.Encode(agentWire{T: "focus"})
	case tea.BlurMsg:
		_ = m.enc.Encode(agentWire{T: "blur"})
	case frameMsg:
		m.view = string(msg)
	case goneMsg:
		m.gone = string(msg)
		return m, tea.Quit
	}
	return m, nil
}

func attachTerminal() error {
	conn, err := net.Dial("unix", agentSocket())
	if err != nil {
		return fmt.Errorf("no agent is running: %w", err)
	}
	defer conn.Close()
	p := tea.NewProgram(attachModel{enc: json.NewEncoder(conn)}, tea.WithAltScreen(), tea.WithReportFocus())
	go func() {
		scan := bufio.NewScanner(conn)
		scan.Buffer(make([]byte, 1<<16), 32<<20)
		for scan.Scan() {
			var w agentWire
			if json.Unmarshal(scan.Bytes(), &w) != nil {
				continue
			}
			switch w.T {
			case "frame":
				p.Send(frameMsg(w.View))
			case "detached":
				p.Send(goneMsg("Window closed. The agent is still running."))
			}
		}
		p.Send(goneMsg("The agent went away."))
	}()
	final, err := p.Run()
	if m, ok := final.(attachModel); ok && m.gone != "" {
		fmt.Println(m.gone)
	}
	return err
}

var _ = context.Background

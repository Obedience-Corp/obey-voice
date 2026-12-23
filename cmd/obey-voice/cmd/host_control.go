//go:build !integration

package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
	"github.com/Obedience-Corp/obey-voice/internal/service"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// HostControl is this computer's host, for the desktop app. The engine it
// runs is this program: one built with Execute as its command line.
func HostControl() (*hostctl.Host, error) { return hostControl() }

func hostControl() (*hostctl.Host, error) {
	if !config.IsObeyVoice() {
		return nil, errors.New("host is for Obey Voice itself")
	}
	command := config.CurrentProduct().Command
	program, err := hostctl.Program(command)
	if err != nil {
		return nil, err
	}
	return hostctl.New(config.ConfigDir(), command, program), nil
}

// newHostControlCmds turn the host on and off and say how it is, whatever
// program turned it on.
func newHostControlCmds() []*cobra.Command {
	command := func(use, short string, args cobra.PositionalArgs, run func(cmd *cobra.Command, args []string, h *hostctl.Host, asJSON bool) error) *cobra.Command {
		var asJSON bool
		cmd := &cobra.Command{Use: use, Short: short, Args: args, RunE: func(cmd *cobra.Command, args []string) error {
			h, err := hostControl()
			if err != nil {
				return err
			}
			return run(cmd, args, h, asJSON)
		}}
		cmd.Flags().BoolVar(&asJSON, "json", false, "Print it as JSON, for a program")
		return cmd
	}
	describe := func(cmd *cobra.Command, h *hostctl.Host, asJSON bool) error {
		status, err := h.Status(cmd.Context())
		if err != nil {
			return err
		}
		if asJSON {
			return writeJSON(cmd, status)
		}
		describeHost(cmd, status)
		return nil
	}

	var change hostctl.Settings
	on := command("on", "Let your other devices connect. It goes on with no window open", cobra.NoArgs,
		func(cmd *cobra.Command, _ []string, h *hostctl.Host, asJSON bool) error {
			kept, err := h.Settings()
			if err != nil {
				return err
			}
			next := kept
			given := cmd.Flags().Changed
			if given("name") {
				next.Name = change.Name
			}
			if given("bind") {
				next.Bind = change.Bind
			}
			if given("port") {
				next.Port = change.Port
			}
			if given("no-mdns") {
				next.NoMDNS = change.NoMDNS
			}
			if next != kept {
				status, err := h.Status(cmd.Context())
				if err != nil {
					return err
				}
				if status.On {
					return errors.New("it is on already, and changes only take effect when it is turned on. Turn it off first")
				}
				if err := h.SaveSettings(next); err != nil {
					return err
				}
			}
			if err := h.TurnOn(cmd.Context()); err != nil {
				if busy, ok := errors.AsType[*hostctl.PortError](err); ok && busy.Free != 0 {
					return fmt.Errorf("%w. `%s host on --port %d` uses another", err, config.CurrentProduct().Command, busy.Free)
				}
				return err
			}
			return describe(cmd, h, asJSON)
		})
	on.Flags().StringVar(&change.Name, "name", "", "What devices call this computer, from now on")
	on.Flags().StringVar(&change.Bind, "bind", "", "IP(s) to listen on, from now on (\"\" is this computer's private address)")
	on.Flags().IntVar(&change.Port, "port", 0, "Port to listen on, from now on")
	on.Flags().BoolVar(&change.NoMDNS, "no-mdns", false, "Do not advertise on the local network, from now on")

	off := command("off", "Stop letting devices connect. Every conversation is saved", cobra.NoArgs,
		func(cmd *cobra.Command, _ []string, h *hostctl.Host, asJSON bool) error {
			ended, err := h.TurnOff(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd, map[string]int{"ended": ended})
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Other devices can no longer connect."+endedAndSaved(ended))
			return nil
		})
	login := command("login on|off", "Whether devices can connect from when you log in", cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		func(cmd *cobra.Command, args []string, h *hostctl.Host, asJSON bool) error {
			if err := h.SetAtLogin(cmd.Context(), args[0] == "on"); err != nil {
				if errors.Is(err, service.ErrUnsupported) {
					return errors.New("nothing on this system can start it at login")
				}
				return err
			}
			return describe(cmd, h, asJSON)
		})
	login.ValidArgs = []string{"on", "off"}
	status := command("status", "Is it on, where, and which devices are connected", cobra.NoArgs,
		func(cmd *cobra.Command, _ []string, h *hostctl.Host, asJSON bool) error {
			return describe(cmd, h, asJSON)
		})
	var fresh bool
	code := command("code", "The address and code for adding a device", cobra.NoArgs,
		func(cmd *cobra.Command, _ []string, h *hostctl.Host, asJSON bool) error {
			code, err := h.Code(cmd.Context(), fresh)
			if err != nil {
				if errors.Is(err, hostctl.ErrOff) {
					return fmt.Errorf("%w: `%s host on`", err, config.CurrentProduct().Command)
				}
				return err
			}
			if asJSON {
				return writeJSON(cmd, code)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Run this on the other device, before %s:\n\n  %s\n\nIt works once. Then allow the device here: %s host devices\n",
				code.Expires.Local().Format("15:04"), code.Command, config.CurrentProduct().Command)
			return nil
		})
	code.Flags().BoolVar(&fresh, "new", false, "Make a new one, and have the one before it stop working")
	disconnect := command("disconnect DEVICE", "Close a device's windows now. It stays allowed, and can connect again", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string, h *hostctl.Host, asJSON bool) error {
			device, err := hostDevice(cmd.Context(), h, args[0])
			if err != nil {
				return err
			}
			closed, err := h.Disconnect(cmd.Context(), device.ID)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd, map[string]any{"device": device.ID, "conversations": closed})
			}
			if closed == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%s is not connected.\n", device.Name)
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s is disconnected. What it had open waits ten minutes, and it is still allowed.\n", device.Name)
			return nil
		})
	return []*cobra.Command{on, off, login, status, code, disconnect}
}

// hostDevice is the paired device with this ID or name.
func hostDevice(ctx context.Context, h *hostctl.Host, who string) (hostctl.Device, error) {
	status, err := h.Status(ctx)
	if err != nil {
		return hostctl.Device{}, err
	}
	var named []hostctl.Device
	for _, d := range status.Devices {
		if d.ID == who {
			return d, nil
		}
		if strings.EqualFold(d.Name, who) {
			named = append(named, d)
		}
	}
	program := config.CurrentProduct().Command
	switch len(named) {
	case 0:
		return hostctl.Device{}, fmt.Errorf("no device has the ID or name %q. `%s host devices` lists them", who, program)
	case 1:
		return named[0], nil
	}
	return hostctl.Device{}, fmt.Errorf("%d devices are called %q. Use the ID, which `%s host devices` lists", len(named), who, program)
}

func endedAndSaved(conversations int) string {
	switch conversations {
	case 0:
		return ""
	case 1:
		return " One conversation was ended and saved."
	}
	return fmt.Sprintf(" %d conversations were ended and saved.", conversations)
}

func describeHost(cmd *cobra.Command, s hostctl.Status) {
	out, program := cmd.OutOrStdout(), config.CurrentProduct().Command
	switch {
	case !s.Supported:
		fmt.Fprintln(out, hostctl.ErrUnsupported)
		return
	case s.On:
		fmt.Fprintf(out, "On. Your devices can connect to %s, at %s.\n", s.Name, s.Address)
		if s.LocalOnly {
			fmt.Fprintln(out, "Only this computer can reach that address. Other devices need it to be on a network.")
		}
		if s.Problem != "" {
			fmt.Fprintln(out, s.Problem)
		}
		if s.NearbyProblem != "" {
			fmt.Fprintln(out, s.NearbyProblem)
		}
		if len(s.ShellKeys) > 0 {
			fmt.Fprintln(out, hostctl.KeysNote(s.ShellKeys))
		}
		if !s.Background {
			fmt.Fprintf(out, "It runs in a terminal, and ends with it.\n")
		}
		if s.Updated {
			fmt.Fprintln(out, "Obey Voice was updated since. The new version takes over once no conversation is open and no code is waiting.")
		}
	default:
		fmt.Fprintf(out, "Off. `%s host on` lets your devices connect.\n", program)
		if s.Problem != "" {
			fmt.Fprintf(out, "It could not start: %s.\n", s.Problem)
		}
	}
	fmt.Fprintln(out, atLogin(s.AtLogin))
	for _, d := range s.Devices {
		how := "seen " + ago(time.Since(d.LastSeen))
		switch {
		case d.Connected:
			how = "connected now"
		case !d.Allowed:
			how = fmt.Sprintf("not allowed. To allow it: %s host devices grant %s", program, d.ID)
		}
		fmt.Fprintf(out, "  %s, %s\n", cmp.Or(d.Name, d.ID), how)
	}
}

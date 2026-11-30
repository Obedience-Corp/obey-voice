//go:build !integration

package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/service"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// A product's assistant in the background: listening for its name with no
// window open, the way a home assistant does. `background run` is that
// conversation. The other commands make it a service of the login session,
// so it is there from login and comes back if it stops. Obey Voice itself has
// none of this; the commands are added to a product's tree only.

// runningAsBackground is set by `background run`. Spoken goodbyes do not end
// an assistant that is meant to be there all day.
var runningAsBackground bool

func addProductCommands() {
	for _, command := range rootCmd.Commands() {
		if command.Name() == "background" {
			return
		}
	}
	rootCmd.AddCommand(newBackgroundCmd())
}

func backgroundService() (*service.Service, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find this program: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	running := config.CurrentProduct()
	return &service.Service{
		Slug: running.Slug, Name: running.Name,
		Executable: exe, Args: []string{"background", "run"},
		Path: os.Getenv("PATH"),
	}, nil
}

// backgroundError says what to do where there is no service support.
func backgroundError(err error) error {
	command := config.CurrentProduct().Command
	switch {
	case errors.Is(err, service.ErrUnsupported):
		return fmt.Errorf("%w. Run `%s background run` in a terminal to have it listening", err, command)
	case errors.Is(err, service.ErrNotInstalled):
		return fmt.Errorf("the background service is not installed. `%s background install` sets it up", command)
	}
	return err
}

func newBackgroundCmd() *cobra.Command {
	running := config.CurrentProduct()
	name, command := running.Name, running.Command
	background := &cobra.Command{
		Use:   "background",
		Short: fmt.Sprintf("Have %s listening for its name with no window open", name),
		Long: fmt.Sprintf(`%[1]s in the background: no window, listening for its name.

  %[2]s background install    start at login, and start now
  %[2]s background status     is it running
  %[2]s background stop       stop until the next login, or start
  %[2]s background uninstall  stop, and do not start at login

Opening the chat (%[2]s) pauses it until the chat closes. Starting at login
is built for Linux so far; elsewhere, '%[2]s background run' in a terminal
is the same assistant for as long as the terminal stays open.`, name, command),
	}
	background.AddCommand(
		&cobra.Command{
			Use:   "run",
			Short: "Be the background assistant (what the service runs)",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				// The voice conversation with no interface, whatever the
				// terminal and flags say, and one that does not quit when
				// someone says goodbye.
				skipTUI, textMode, noVoice, runningAsBackground = true, false, false, true
				cfg, err := loadConversationSettings()
				if err != nil {
					return fmt.Errorf("load config: %w", err)
				}
				stampWorkDir(cfg)
				absPathFlag(&transcriptLogPath)
				if err := enterWorkDir(cfg.WorkDir); err != nil {
					return err
				}
				return startPipeline(cfg, nil)
			},
		},
		&cobra.Command{
			Use:   "install",
			Short: "Start at login, and start now",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				svc, err := backgroundService()
				if err != nil {
					return err
				}
				if err := svc.Install(cmd.Context()); err != nil {
					return backgroundError(err)
				}
				path, _ := svc.UnitPath()
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "%s is running in the background and will start at login.\n", name)
				fmt.Fprintf(out, "  It runs %s\n", svc.Executable)
				fmt.Fprintf(out, "  Run this again after moving or rebuilding that program.\n")
				fmt.Fprintf(out, "  Service: %s\n", path)
				fmt.Fprintf(out, "  What it prints: journalctl --user -u %s -f\n", running.Slug)
				return nil
			},
		},
		&cobra.Command{
			Use:   "uninstall",
			Short: "Stop, and do not start at login",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				svc, err := backgroundService()
				if err != nil {
					return err
				}
				if err := svc.Uninstall(cmd.Context()); err != nil {
					return backgroundError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s no longer runs in the background.\n", name)
				return nil
			},
		},
		&cobra.Command{
			Use:   "start",
			Short: "Start the installed service now",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				svc, err := backgroundService()
				if err != nil {
					return err
				}
				if err := svc.Start(cmd.Context()); err != nil {
					return backgroundError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s is running in the background.\n", name)
				return nil
			},
		},
		&cobra.Command{
			Use:   "stop",
			Short: "Stop until the next login, or start",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				svc, err := backgroundService()
				if err != nil {
					return err
				}
				if err := svc.Stop(cmd.Context()); err != nil {
					return backgroundError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s is stopped. It starts again at the next login, or with `%s background start`.\n", name, command)
				return nil
			},
		},
		&cobra.Command{
			Use:   "status",
			Short: "Is it running, and does it start at login",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				svc, err := backgroundService()
				if err != nil {
					return err
				}
				state, err := svc.Status(cmd.Context())
				if err != nil {
					return backgroundError(err)
				}
				out := cmd.OutOrStdout()
				switch {
				case !state.Installed:
					fmt.Fprintf(out, "Not installed. `%s background install` starts %s at login and now.\n", command, name)
				case state.Running:
					fmt.Fprintf(out, "Running. %s\n", atLogin(state.Enabled))
				default:
					fmt.Fprintf(out, "Not running. %s\n", atLogin(state.Enabled))
				}
				return nil
			},
		},
	)
	return background
}

func atLogin(enabled bool) string {
	if enabled {
		return "Starts at login."
	}
	return "Does not start at login."
}

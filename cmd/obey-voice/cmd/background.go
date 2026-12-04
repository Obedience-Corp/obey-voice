//go:build !integration

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/presence"
	"github.com/Obedience-Corp/obey-voice/internal/service"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// A product's assistant in the background: listening for its name with no
// window open. `background run` is the assistant itself, one agent that the
// chat command opens a window on (agent.go). The other commands make it a
// service of the login session, so it is there from login and comes back if
// it stops. Obey Voice itself has none of this; the commands are added to a
// product's tree only.

// runningAsBackground is set by `background run`. Spoken goodbyes do not end
// an assistant that is meant to be there all day.
var runningAsBackground bool

// backgroundPresence is what `background run` keeps `background status` and
// the desktop informed with. It is nil in every other run, and its methods
// do nothing then.
var backgroundPresence *presence.Tracker

// startError is a conversation that could not be built: a missing model, a
// reply provider that is not up yet. An assistant left running tries again;
// anything else that ends the conversation ends the process.
type startError struct{ err error }

func (e *startError) Error() string { return e.err.Error() }
func (e *startError) Unwrap() error { return e.err }

// How long the background assistant waits before trying to start again. A
// var so tests can shrink it.
var (
	retryStartAfter = 5 * time.Second
	retryStartMax   = time.Minute
)

// runBackground is the assistant kept up. At login the reply provider may
// not be running yet, and a model can be missing; neither should leave the
// user with an assistant that is silently not there. It says why in
// `background status` and on the desktop, and tries again until ctx ends.
func runBackground(ctx context.Context, start func() error, notify presence.Notifier, out io.Writer) error {
	running := config.CurrentProduct()
	tracker, err := presence.Open(running.Slug, running.Name, notify)
	if err != nil {
		fmt.Fprintf(out, "  `%s background status` will not have details: %v\n", running.Command, err)
	}
	backgroundPresence = tracker
	defer func() {
		tracker.Close()
		backgroundPresence = nil
	}()
	for wait := retryStartAfter; ; wait = min(wait*2, retryStartMax) {
		err := start()
		var failed *startError
		if !errors.As(err, &failed) {
			return err
		}
		tracker.Unavailable(failed.Error())
		fmt.Fprintf(out, "  %s cannot start: %v\n  Trying again in %s.\n", running.Name, failed, wait)
		select {
		case <-ctx.Done():
			// Told to stop while waiting: not a failure to report.
			return nil
		case <-time.After(wait):
		}
	}
}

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
  %[2]s background status     is it running, and what is it doing
  %[2]s background stop       stop until the next login, or start
  %[2]s background uninstall  stop, and do not start at login

The chat (%[2]s) is a window on the same assistant: it starts it if it is
not running, and closing the window leaves it listening. Starting at login
is built for Linux so far.`, name, command),
	}
	background.AddCommand(
		newBackgroundRunCmd(),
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
				// A service that is installed is stopped as one, so it is
				// not started again behind this. One the chat command
				// started belongs to no service, and is asked to end.
				err = svc.Stop(cmd.Context())
				stopped, stopErr := stopAgent(cmd.Context())
				switch {
				case stopErr != nil:
					return stopErr
				case err != nil && !stopped:
					return backgroundError(err)
				case err != nil:
					fmt.Fprintf(cmd.OutOrStdout(), "%s is stopped. `%s` starts it again.\n", name, command)
					return nil
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s is stopped. It starts again at the next login, with `%s background start`, or when `%s` is run.\n", name, command, command)
				return nil
			},
		},
		&cobra.Command{
			Use:   "clear",
			Short: "Forget the conversation so far and start again",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				asked, err := clearAgent(cmd.Context())
				if err == nil && !asked {
					return fmt.Errorf("%s is not running, and it is the running %s that clears its conversation. Start it with `%s background start`", name, name, command)
				}
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s has been asked to start over.\n", name)
				return nil
			},
		},
		&cobra.Command{
			Use:   "status",
			Short: "Is it running, what is it doing, and does it start at login",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				svc, err := backgroundService()
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				doing, live := backgroundDoing(running.Slug)
				state, err := svc.Status(cmd.Context())
				switch {
				case err != nil && live:
					// No service here: the chat command started it.
					fmt.Fprintln(out, "Running.")
				case err != nil:
					return backgroundError(err)
				case state.Running:
					fmt.Fprintf(out, "Running. %s\n", atLogin(state.Enabled))
				case live:
					fmt.Fprintf(out, "Running, started by `%s`. %s\n", command, installedLine(state, command))
				case !state.Installed:
					fmt.Fprintf(out, "Not installed. `%s background install` starts %s at login and now.\n", command, name)
					return nil
				default:
					fmt.Fprintf(out, "Not running. %s\n", atLogin(state.Enabled))
					return nil
				}
				if live {
					describeBackground(out, doing, time.Now())
				}
				return nil
			},
		},
	)
	return background
}

// newBackgroundRunCmd is `background run`: the assistant itself, which the
// service runs and the chat command starts.
func newBackgroundRunCmd() *cobra.Command {
	var typed, silent bool
	run := &cobra.Command{
		Use:   "run",
		Short: "Be the assistant (what the service runs)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// A spoken goodbye does not end an assistant that is meant to
			// be there all day.
			skipTUI, textMode, noVoice, runningAsBackground = true, typed, silent, true
			absPathFlag(&transcriptLogPath)
			ctx, cancel := signalContext()
			defer cancel()
			return runAgent(ctx, cmd.OutOrStdout())
		},
	}
	// For trying it without a microphone or a voice; not how it is used.
	run.Flags().BoolVar(&typed, "text", false, "typed input only: do not open the microphone")
	run.Flags().BoolVar(&silent, "no-voice", false, "do not speak replies")
	_ = run.Flags().MarkHidden("text")
	_ = run.Flags().MarkHidden("no-voice")
	return run
}

func atLogin(enabled bool) string {
	if enabled {
		return "Starts at login."
	}
	return "Does not start at login."
}

func installedLine(state service.State, command string) string {
	if !state.Installed {
		return fmt.Sprintf("`%s background install` starts it at login.", command)
	}
	return atLogin(state.Enabled)
}

// backgroundDoing is what the background assistant last said it was doing.
// live is false when none is running: no state, or state left by a process
// that is gone.
func backgroundDoing(slug string) (doing presence.State, live bool) {
	doing, err := presence.Read(slug)
	if err != nil || doing.PID <= 0 {
		return doing, false
	}
	process, err := os.FindProcess(doing.PID)
	if err != nil {
		return doing, false
	}
	return doing, process.Signal(syscall.Signal(0)) == nil
}

// describeBackground prints what the assistant is doing, what it is working
// on, and how its last piece of work ended.
func describeBackground(out io.Writer, doing presence.State, now time.Time) {
	since := lasting(now.Sub(doing.Since))
	switch doing.Phase {
	case presence.Starting:
		fmt.Fprintf(out, "  Starting, not listening yet (%s).\n", since)
	case presence.Asleep:
		fmt.Fprintf(out, "  Asleep, listening only for its name (%s).\n", since)
	case presence.Listening:
		fmt.Fprintf(out, "  Awake and listening (%s).\n", since)
	case presence.Unavailable:
		fmt.Fprintf(out, "  Cannot start, and is trying again (%s):\n    %s\n", since, doing.Detail)
	}
	for _, job := range doing.Jobs {
		fmt.Fprintf(out, "  Working on (%s): %s\n", lasting(now.Sub(job.Started)), job.Task)
	}
	if last := doing.Last; last != nil {
		how := map[string]string{"done": "Finished", "failed": "Could not finish", "stopped": "Stopped"}[last.Outcome]
		fmt.Fprintf(out, "  %s %s: %s\n", how, ago(now.Sub(last.At)), last.Task)
		if last.Text != "" {
			fmt.Fprintf(out, "    %s\n", last.Text)
		}
	}
}

// span says a length of time to the nearest sensible unit; "" is no time
// worth naming.
func span(d time.Duration) string {
	switch {
	case d < 5*time.Second:
		return ""
	case d < time.Minute:
		return fmt.Sprintf("%d seconds", int(d.Seconds()))
	case d < 2*time.Minute:
		return "a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case d < 2*time.Hour:
		return "an hour"
	default:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
}

// lasting is how long something has been so, and ago how long since it
// happened.
func lasting(d time.Duration) string {
	if s := span(d); s != "" {
		return "for " + s
	}
	return "just now"
}

func ago(d time.Duration) string {
	if s := span(d); s != "" {
		return s + " ago"
	}
	return "just now"
}

// Package service runs a product's background assistant as a service of the
// user's login session: started at login, restarted if it stops. Linux only
// so far, as a systemd user service.
package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrUnsupported means this system has no service support yet. The
// background assistant can still be started by hand.
var ErrUnsupported = errors.New("starting at login is not built for this system yet")

// Service is one product's background assistant as a login service.
type Service struct {
	// Slug names the unit; Name is how the product is said.
	Slug, Name string
	// Executable is the program to run and Args what to run it with.
	Executable string
	Args       []string
	// Path is the PATH the service runs with. A login service does not get
	// the shell's, and the assistant's tools are found on it.
	Path string

	// run executes systemctl; nil means the real one.
	run func(ctx context.Context, args ...string) (string, error)
	// goos replaces runtime.GOOS in tests.
	goos string
}

// State is what Status reports.
type State struct {
	Installed bool // the unit file exists
	Enabled   bool // starts at login
	Running   bool
	UnitPath  string
}

func (s *Service) supported() bool {
	goos := s.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	return goos == "linux"
}

func (s *Service) unitName() string { return s.Slug + ".service" }

// UnitPath is where the unit file lives.
func (s *Service) UnitPath() (string, error) {
	dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the home directory: %w", err)
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", s.unitName()), nil
}

// Unit is the systemd unit file.
func (s *Service) Unit() string {
	command := []string{quote(s.Executable)}
	for _, arg := range s.Args {
		command = append(command, quote(arg))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Unit]\nDescription=%s, listening for its name\n", s.Name)
	b.WriteString("After=pipewire.service pipewire-pulse.service sound.target\n\n")
	b.WriteString("[Service]\n")
	fmt.Fprintf(&b, "ExecStart=%s\n", strings.Join(command, " "))
	if s.Path != "" {
		fmt.Fprintf(&b, "Environment=%s\n", quote("PATH="+s.Path))
	}
	// Always: it is meant to be there all day, and the microphone, the sound
	// server or the model server may not be up yet at login.
	b.WriteString("Restart=always\nRestartSec=5\n\n")
	b.WriteString("[Install]\nWantedBy=default.target\n")
	return b.String()
}

// quote writes one word of a systemd command line or assignment.
func quote(word string) string {
	if !strings.ContainsAny(word, " \t\"'\\%$") {
		return word
	}
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + replacer.Replace(word) + `"`
}

func (s *Service) systemctl(ctx context.Context, args ...string) (string, error) {
	args = append([]string{"--user"}, args...)
	if s.run != nil {
		return s.run(ctx, args...)
	}
	out, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return text, fmt.Errorf("systemctl %s: %s", strings.Join(args, " "), firstLine(text, exit.Error()))
		}
		return text, fmt.Errorf("systemctl: %w", err)
	}
	return text, nil
}

func firstLine(text, fallback string) string {
	if line, _, _ := strings.Cut(text, "\n"); strings.TrimSpace(line) != "" {
		return strings.TrimSpace(line)
	}
	return fallback
}

// Install writes the unit, sets it to start at login, and starts it now. It
// replaces a unit already there, so installing again after moving or
// rebuilding the program points the service at the new one.
func (s *Service) Install(ctx context.Context) error {
	if !s.supported() {
		return ErrUnsupported
	}
	path, err := s.UnitPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(s.Unit()), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if _, err := s.systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if _, err := s.systemctl(ctx, "enable", s.unitName()); err != nil {
		return err
	}
	// restart, not start: a service already running is running the old unit.
	_, err = s.systemctl(ctx, "restart", s.unitName())
	return err
}

// Uninstall stops the service and removes it. Not installed is not an error.
func (s *Service) Uninstall(ctx context.Context) error {
	if !s.supported() {
		return ErrUnsupported
	}
	path, err := s.UnitPath()
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
		return nil
	}
	if _, err := s.systemctl(ctx, "disable", "--now", s.unitName()); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	_, err = s.systemctl(ctx, "daemon-reload")
	return err
}

// ErrNotInstalled is Start or Stop on a service that was never installed.
var ErrNotInstalled = errors.New("not installed")

// Start starts an installed service now.
func (s *Service) Start(ctx context.Context) error { return s.act(ctx, "start") }

// Stop stops it until the next login or Start.
func (s *Service) Stop(ctx context.Context) error { return s.act(ctx, "stop") }

func (s *Service) act(ctx context.Context, verb string) error {
	if !s.supported() {
		return ErrUnsupported
	}
	state, err := s.Status(ctx)
	if err != nil {
		return err
	}
	if !state.Installed {
		return ErrNotInstalled
	}
	_, err = s.systemctl(ctx, verb, s.unitName())
	return err
}

// Status reports whether the service is installed, starts at login, and is
// running now.
func (s *Service) Status(ctx context.Context) (State, error) {
	if !s.supported() {
		return State{}, ErrUnsupported
	}
	path, err := s.UnitPath()
	if err != nil {
		return State{}, err
	}
	state := State{UnitPath: path}
	if _, err := os.Stat(path); err != nil {
		return state, nil
	}
	state.Installed = true
	// Both commands exit non-zero for "no", which is an answer, not a failure.
	enabled, _ := s.systemctl(ctx, "is-enabled", s.unitName())
	state.Enabled = firstLine(enabled, "") == "enabled"
	active, _ := s.systemctl(ctx, "is-active", s.unitName())
	state.Running = firstLine(active, "") == "active"
	return state, nil
}

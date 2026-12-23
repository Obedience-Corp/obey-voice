package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Job is a program of the user's that goes on with no window open: under
// launchd on macOS, and systemd on Linux. That it runs now and that it starts
// at login are separate choices, and changing one leaves the other alone. It
// is started again when it fails, and stays ended when it ends by itself.
type Job struct {
	// Label names it to the system. It has to be the only one of that name.
	Label string
	// Description is what the system's own tools show.
	Description string
	// Executable is the program to run and Args what to run it with.
	Executable string
	Args       []string
	// Env is NAME=value. A login service does not get the shell's.
	Env []string
	// Dir is a folder of the job's own, for what launchd reads and for Log.
	Dir string
	// Log is the file in Dir that launchd sends its output to. systemd keeps
	// a journal.
	Log string

	// run executes launchctl or systemctl; nil means the real one.
	run func(ctx context.Context, name string, args ...string) (string, error)
	// goos replaces runtime.GOOS in tests.
	goos string
}

// stopWait is how long the system lets a job save what it has open.
const stopWait = 45 * time.Second

func (j *Job) system() string {
	if j.goos != "" {
		return j.goos
	}
	return runtime.GOOS
}

// Supported says whether this computer has something to run the job.
func (j *Job) Supported() bool {
	switch j.system() {
	case "darwin":
		return true
	case "linux":
		if j.run != nil {
			return true
		}
		_, err := os.Stat("/run/systemd/system")
		_, missing := exec.LookPath("systemctl")
		return err == nil && missing == nil
	}
	return false
}

func (j *Job) command(ctx context.Context, name string, args ...string) (string, error) {
	if j.run != nil {
		return j.run(ctx, name, args...)
	}
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err == nil {
		return text, nil
	}
	if _, exited := errors.AsType[*exec.ExitError](err); exited {
		return text, fmt.Errorf("%s %s: %s", name, args[0], firstLine(text, err.Error()))
	}
	return text, fmt.Errorf("%s: %w", name, err)
}

func (j *Job) systemctl(ctx context.Context, args ...string) error {
	_, err := j.command(ctx, "systemctl", append([]string{"--user"}, args...)...)
	return err
}

// Start runs it now, in place of one that is running, which may be of an
// older program.
func (j *Job) Start(ctx context.Context) error {
	if !j.Supported() {
		return ErrUnsupported
	}
	if j.system() == "linux" {
		if err := j.writeUnit(ctx); err != nil {
			return err
		}
		return j.systemctl(ctx, "restart", j.unit())
	}
	login, err := j.AtLogin()
	if err != nil {
		return err
	}
	if login {
		if err := j.writeLogin(); err != nil {
			return err
		}
	}
	path := filepath.Join(j.Dir, j.Label+".plist")
	if err := writeFile(path, j.plist(), 0o600); err != nil {
		return err
	}
	if err := j.unload(ctx); err != nil {
		return err
	}
	_, err = j.command(ctx, "launchctl", "bootstrap", launchDomain(), path)
	if err != nil && j.unload(ctx) == nil {
		// The user can have switched it off in System Settings, and launchd
		// can still be letting go of the one before.
		_, _ = j.command(ctx, "launchctl", "enable", j.target())
		_, err = j.command(ctx, "launchctl", "bootstrap", launchDomain(), path)
	}
	return err
}

// Stop ends it, and waits until it has. Starting at login is left as it is.
func (j *Job) Stop(ctx context.Context) error {
	if !j.Supported() {
		return ErrUnsupported
	}
	if j.system() != "linux" {
		return errors.Join(j.unload(ctx), remove(filepath.Join(j.Dir, j.Label+".plist")))
	}
	path, err := j.unitPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := j.systemctl(ctx, "stop", j.unit()); err != nil {
		return err
	}
	if login, err := j.AtLogin(); login || err != nil {
		return err
	}
	return errors.Join(remove(path), j.systemctl(ctx, "daemon-reload"))
}

// AtLogin says whether it starts at login. It reads only files, so that it
// can be asked often.
func (j *Job) AtLogin() (bool, error) {
	path, err := j.loginPath()
	if err != nil {
		return false, err
	}
	_, err = os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// SetAtLogin has it start at login, or not. One that is running goes on.
func (j *Job) SetAtLogin(ctx context.Context, on bool) error {
	if !j.Supported() {
		return ErrUnsupported
	}
	if j.system() != "linux" {
		if on {
			return j.writeLogin()
		}
		path, err := j.loginPath()
		if err != nil {
			return err
		}
		return remove(path)
	}
	if on {
		if err := j.writeUnit(ctx); err != nil {
			return err
		}
		return j.systemctl(ctx, "enable", j.unit())
	}
	path, err := j.unitPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := j.systemctl(ctx, "disable", j.unit()); err != nil {
		return err
	}
	if j.systemctl(ctx, "is-active", j.unit()) == nil {
		return nil
	}
	return errors.Join(remove(path), j.systemctl(ctx, "daemon-reload"))
}

func (j *Job) loginPath() (string, error) {
	if j.system() == "linux" {
		path, err := j.unitPath()
		return filepath.Join(filepath.Dir(path), "default.target.wants", j.unit()), err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home directory: %w", err)
	}
	return filepath.Join(home, "Library", "LaunchAgents", j.Label+".plist"), nil
}

func (j *Job) unit() string { return j.Label + ".service" }

func (j *Job) unitPath() (string, error) { return (&Service{Slug: j.Label}).UnitPath() }

func (j *Job) writeUnit(ctx context.Context) error {
	path, err := j.unitPath()
	if err != nil {
		return err
	}
	command := []string{quote(j.Executable)}
	for _, arg := range j.Args {
		command = append(command, quote(arg))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Unit]\nDescription=%s\n\n[Service]\nExecStart=%s\n", j.Description, strings.Join(command, " "))
	for _, env := range j.Env {
		fmt.Fprintf(&b, "Environment=%s\n", quote(env))
	}
	fmt.Fprintf(&b, "Restart=on-failure\nRestartSec=5\nTimeoutStopSec=%d\n\n[Install]\nWantedBy=default.target\n", int(stopWait.Seconds()))
	if err := writeFile(path, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return j.systemctl(ctx, "daemon-reload")
}

func (j *Job) writeLogin() error {
	path, err := j.loginPath()
	if err != nil {
		return err
	}
	return writeFile(path, j.plist(), 0o644)
}

func launchDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func (j *Job) target() string { return launchDomain() + "/" + j.Label }

// unload has launchd stop the job and forget it, and waits until it has.
func (j *Job) unload(ctx context.Context) error {
	loaded := func() bool {
		_, err := j.command(ctx, "launchctl", "print", j.target())
		return err == nil
	}
	if !loaded() {
		return ctx.Err()
	}
	// It can answer that this is still in progress, which is no failure.
	_, err := j.command(ctx, "launchctl", "bootout", j.target())
	for deadline := time.Now().Add(stopWait + 5*time.Second); loaded(); {
		if time.Now().After(deadline) {
			return errors.Join(errors.New("it did not stop in time"), err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return ctx.Err()
}

// plist is the launchd job. Interactive keeps launchd from slowing down the
// conversations it starts, which have someone waiting for them.
func (j *Job) plist() []byte {
	var b bytes.Buffer
	text := func(s string) string {
		var escaped strings.Builder
		_ = xml.EscapeText(&escaped, []byte(s))
		return "<string>" + escaped.String() + "</string>"
	}
	b.WriteString(xml.Header + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n<plist version=\"1.0\">\n<dict>\n")
	fmt.Fprintf(&b, "\t<key>Label</key>\n\t%s\n\t<key>ProgramArguments</key>\n\t<array>\n", text(j.Label))
	for _, arg := range append([]string{j.Executable}, j.Args...) {
		fmt.Fprintf(&b, "\t\t%s\n", text(arg))
	}
	b.WriteString("\t</array>\n\t<key>EnvironmentVariables</key>\n\t<dict>\n")
	for _, env := range j.Env {
		name, value, _ := strings.Cut(env, "=")
		fmt.Fprintf(&b, "\t\t<key>%s</key>\n\t\t%s\n", name, text(value))
	}
	b.WriteString("\t</dict>\n\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
	fmt.Fprintf(&b, "\t<key>ExitTimeOut</key>\n\t<integer>%d</integer>\n\t<key>ProcessType</key>\n\t<string>Interactive</string>\n", int(stopWait.Seconds()))
	log := text(filepath.Join(j.Dir, j.Log))
	fmt.Fprintf(&b, "\t<key>StandardOutPath</key>\n\t%s\n\t<key>StandardErrorPath</key>\n\t%s\n</dict>\n</plist>\n", log, log)
	return b.Bytes()
}

func writeFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

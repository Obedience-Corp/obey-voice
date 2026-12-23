package service

import (
	"context"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeLaunchd knows whether the job is loaded.
type fakeLaunchd struct {
	calls  []string
	loaded bool
	// refuse is how many times it will not load a job.
	refuse int
}

func (f *fakeLaunchd) run(_ context.Context, name string, args ...string) (string, error) {
	f.calls = append(f.calls, args[0])
	switch args[0] {
	case "print":
		if !f.loaded {
			return "", errors.New("could not find service")
		}
	case "bootstrap":
		if f.refuse > 0 {
			f.refuse--
			return "", errors.New("bootstrap failed: 5: Input/output error")
		}
		f.loaded = true
	case "bootout":
		f.loaded = false
	}
	return "", nil
}

func macJob(t *testing.T) (*Job, *fakeLaunchd) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	launchd := &fakeLaunchd{}
	return &Job{
		Label: "example-host", Description: "Example", Executable: "/opt/it & more/example", Args: []string{"host", "--background"},
		Env: []string{"PATH=/a:/b"}, Dir: filepath.Join(t.TempDir(), "host"), Log: "host.log",
		run: launchd.run, goos: "darwin",
	}, launchd
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func atLogin(t *testing.T, j *Job, want bool) {
	t.Helper()
	if got, err := j.AtLogin(); err != nil || got != want {
		t.Fatalf("starts at login: %v %v, want %v", got, err, want)
	}
}

func TestMacJobNowAndAtLoginAreSeparate(t *testing.T) {
	j, launchd := macJob(t)
	login := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", "example-host.plist")

	if err := j.Start(t.Context()); err != nil || !launchd.loaded {
		t.Fatalf("start: %v, loaded %v", err, launchd.loaded)
	}
	atLogin(t, j, false)
	if exists(login) {
		t.Fatal("starting it now has it start at login")
	}
	calls := len(launchd.calls)
	if err := j.SetAtLogin(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	atLogin(t, j, true)
	if err := j.SetAtLogin(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	atLogin(t, j, false)
	if len(launchd.calls) != calls || !launchd.loaded {
		t.Fatal("changing the login choice touched the running job")
	}
	if err := j.SetAtLogin(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if err := j.Stop(t.Context()); err != nil || launchd.loaded {
		t.Fatalf("stop: %v, loaded %v", err, launchd.loaded)
	}
	atLogin(t, j, true)
}

func TestMacJobFile(t *testing.T) {
	j, _ := macJob(t)
	if err := j.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(j.Dir, "example-host.plist"))
	if err != nil {
		t.Fatal(err)
	}
	var plist struct {
		Strings []string `xml:"dict>string"`
		Args    []string `xml:"dict>array>string"`
	}
	if err := xml.Unmarshal(data, &plist); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plist.Args, "|"); got != "/opt/it & more/example|host|--background" {
		t.Errorf("runs %q", got)
	}
	if got := plist.Strings[0]; got != "example-host" {
		t.Errorf("label %q", got)
	}
}

func TestMacJobStartsAfterLaunchdRefusesOnce(t *testing.T) {
	j, launchd := macJob(t)
	launchd.refuse = 1
	if err := j.Start(t.Context()); err != nil || !launchd.loaded {
		t.Fatalf("%v, loaded %v", err, launchd.loaded)
	}
	launchd.refuse = 2
	if err := j.Start(t.Context()); err == nil {
		t.Fatal("no error for a job that launchd refuses")
	}
}

func TestLinuxJobNowAndAtLoginAreSeparate(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	unit := filepath.Join(config, "systemd", "user", "example-host.service")
	wants := filepath.Join(config, "systemd", "user", "default.target.wants", "example-host.service")
	systemd := &fakeSystemd{}
	j := &Job{Label: "example-host", Description: "Example", Executable: "/opt/example", Args: []string{"host"}, Env: []string{"PATH=/a:/b c"}, goos: "linux",
		run: func(ctx context.Context, name string, args ...string) (string, error) {
			// systemctl enables by a link, and leaves a running unit alone.
			switch args[1] {
			case "enable":
				_ = os.MkdirAll(filepath.Dir(wants), 0o755)
				return "", os.Symlink(unit, wants)
			case "disable":
				return "", os.Remove(wants)
			}
			return systemd.run(ctx, args...)
		}}

	if err := j.Start(t.Context()); err != nil || !systemd.active {
		t.Fatalf("start: %v, active %v", err, systemd.active)
	}
	atLogin(t, j, false)
	text, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ExecStart=/opt/example host\n", "Restart=on-failure\n", "Environment=\"PATH=/a:/b c\"\n"} {
		if !strings.Contains(string(text), want) {
			t.Errorf("unit lacks %q:\n%s", want, text)
		}
	}
	if err := j.SetAtLogin(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if err := j.Stop(t.Context()); err != nil || systemd.active {
		t.Fatalf("stop: %v, active %v", err, systemd.active)
	}
	atLogin(t, j, true)
	if err := j.SetAtLogin(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	atLogin(t, j, false)
	if exists(unit) {
		t.Error("a unit that neither runs nor starts at login was left behind")
	}
	if err := j.Stop(t.Context()); err != nil {
		t.Errorf("stopping what was never started: %v", err)
	}
}

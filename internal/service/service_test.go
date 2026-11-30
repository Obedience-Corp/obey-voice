package service

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

type fakeSystemd struct {
	calls   []string
	enabled bool
	active  bool
}

func (f *fakeSystemd) run(_ context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[1] {
	case "enable":
		f.enabled = true
	case "restart", "start":
		f.active = true
	case "stop":
		f.active = false
	case "disable":
		f.enabled, f.active = false, false
	case "is-enabled":
		if f.enabled {
			return "enabled", nil
		}
		return "disabled", errors.New("exit status 1")
	case "is-active":
		if f.active {
			return "active", nil
		}
		return "inactive", errors.New("exit status 3")
	}
	return "", nil
}

func nora(t *testing.T) (*Service, *fakeSystemd) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	systemd := &fakeSystemd{}
	return &Service{
		Slug: "nora", Name: "Nora", Executable: "/opt/nora/nora",
		Args: []string{"background", "run"}, Path: "/usr/local/bin:/usr/bin",
		run: systemd.run, goos: "linux",
	}, systemd
}

func TestInstallStartsAtLoginAndNow(t *testing.T) {
	s, systemd := nora(t)
	if state, err := s.Status(t.Context()); err != nil || state.Installed || state.Running {
		t.Fatalf("before installing: %+v %v", state, err)
	}
	if err := s.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	state, err := s.Status(t.Context())
	if err != nil || !state.Installed || !state.Enabled || !state.Running {
		t.Fatalf("after installing: %+v %v", state, err)
	}
	unit, err := os.ReadFile(state.UnitPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ExecStart=/opt/nora/nora background run\n",
		"Environment=PATH=/usr/local/bin:/usr/bin\n",
		"Restart=always\n",
		"WantedBy=default.target\n",
		"Description=Nora, listening for its name\n",
	} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	if got := strings.Join(systemd.calls[:3], "; "); got != "--user daemon-reload; --user enable nora.service; --user restart nora.service" {
		t.Fatalf("install ran: %s", got)
	}
}

// Installing again is how the service is pointed at a rebuilt or moved
// program, so it must replace the unit and restart what is running.
func TestInstallingAgainReplacesTheUnitAndRestarts(t *testing.T) {
	s, systemd := nora(t)
	if err := s.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.Executable = "/home/me/bin/nora"
	systemd.calls = nil
	if err := s.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	path, _ := s.UnitPath()
	unit, _ := os.ReadFile(path)
	if !strings.Contains(string(unit), "ExecStart=/home/me/bin/nora background run\n") || strings.Contains(string(unit), "/opt/nora") {
		t.Fatalf("unit not replaced:\n%s", unit)
	}
	if !strings.Contains(strings.Join(systemd.calls, "; "), "restart nora.service") {
		t.Fatalf("the running service was not restarted: %v", systemd.calls)
	}
}

func TestStopStartAndUninstall(t *testing.T) {
	s, systemd := nora(t)
	if err := s.Start(t.Context()); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("start before install: %v", err)
	}
	if err := s.Uninstall(t.Context()); err != nil || len(systemd.calls) != 0 {
		t.Fatalf("uninstalling nothing: %v %v", err, systemd.calls)
	}
	if err := s.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if state, _ := s.Status(t.Context()); state.Running || !state.Enabled {
		t.Fatalf("after stop: %+v, want not running and still starting at login", state)
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if state, _ := s.Status(t.Context()); !state.Running {
		t.Fatal("start did not start it")
	}
	if err := s.Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	state, _ := s.Status(t.Context())
	if state.Installed || state.Running || state.Enabled {
		t.Fatalf("after uninstall: %+v", state)
	}
	if _, err := os.Stat(state.UnitPath); !os.IsNotExist(err) {
		t.Fatal("uninstall left the unit file")
	}
}

func TestAProgramPathWithSpacesIsOneWord(t *testing.T) {
	s, _ := nora(t)
	s.Executable = `/home/me/My Apps/nora`
	s.Path = "/home/me/My Apps:/usr/bin"
	unit := s.Unit()
	if !strings.Contains(unit, `ExecStart="/home/me/My Apps/nora" background run`) {
		t.Fatalf("program path not quoted:\n%s", unit)
	}
	if !strings.Contains(unit, `Environment="PATH=/home/me/My Apps:/usr/bin"`) {
		t.Fatalf("PATH not quoted:\n%s", unit)
	}
}

func TestOtherSystemsSayTheyAreNotSupported(t *testing.T) {
	s, systemd := nora(t)
	s.goos = "darwin"
	for name, err := range map[string]error{
		"install": s.Install(t.Context()), "uninstall": s.Uninstall(t.Context()),
		"start": s.Start(t.Context()), "stop": s.Stop(t.Context()),
	} {
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v, want ErrUnsupported", name, err)
		}
	}
	if _, err := s.Status(t.Context()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("status: %v", err)
	}
	if len(systemd.calls) != 0 {
		t.Fatalf("systemctl was run on a system without it: %v", systemd.calls)
	}
}

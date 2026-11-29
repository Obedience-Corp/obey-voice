package voiceapp

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A program outside this repository gets the same application obey-voice is.
// examples/app is a separate module, so it can import nothing internal: if
// starting the application ever needs something only this repository can
// supply, that build breaks here. Both binaries then answer the same questions
// from a fresh home directory and must agree.
//
// Agreement alone would also hold if both were broken the same way, so the
// first-run state is checked for what it should be too: the default persona
// applied and the shipped personas seeded.
func TestApplicationStartedFromOutsideTheRepositoryIsTheSameOne(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the application twice")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	build := func(dir, name string) string {
		t.Helper()
		out := filepath.Join(bin, name)
		cmd := exec.Command("go", "build", "-o", out, ".")
		cmd.Dir = filepath.Join(root, dir)
		if msg, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build in %s: %v\n%s", dir, err, msg)
		}
		return out
	}
	// Neither file is called obey-voice: the application takes its name from
	// its own command tree, not from the file it was started as.
	inside := build("cmd/obey-voice", "built-inside")
	outside := build("examples/app", "built-outside")

	run := func(binary string, args ...string) (string, int) {
		t.Helper()
		home := t.TempDir()
		cmd := exec.Command(binary, args...)
		// Nothing of the developer's: no config, no environment overrides.
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "NO_COLOR=1"}
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		status := 0
		if err := cmd.Run(); err != nil {
			exit, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("%s %v: %v", filepath.Base(binary), args, err)
			}
			status = exit.ExitCode()
		}
		// Each run has its own home.
		return strings.ReplaceAll(out.String(), home, "$HOME"), status
	}
	for _, args := range [][]string{
		{"--help"},
		{"config", "get", "--json"},      // every setting and where it came from, after the persona hook
		{"persona", "list"},              // personas seeded on first load
		{"paths", "--json"},              // install and cache directories
		{"config", "get", "no_such_key"}, // an error path and its exit status
		{"config", "set", "agent_name"},  // called wrong: a distinct exit status
	} {
		want, wantStatus := run(inside, args...)
		got, gotStatus := run(outside, args...)
		if got != want || gotStatus != wantStatus {
			t.Errorf("%v differs outside the repository (exit %d, want %d):\n--- obey-voice\n%s\n--- outside\n%s", args, gotStatus, wantStatus, want, got)
		}
		if strings.TrimSpace(want) == "" {
			t.Errorf("%v printed nothing, so the comparison proves nothing", args)
		}
	}

	settings, _ := run(outside, "config", "get", "--json")
	if !strings.Contains(settings, `"active_persona"`) || !strings.Contains(settings, `"Obey"`) {
		t.Errorf("a first run outside the repository did not apply the default persona:\n%.600s", settings)
	}
	if personas, _ := run(outside, "persona", "list"); !strings.Contains(personas, "obey") || !strings.Contains(personas, "samantha") {
		t.Errorf("a first run outside the repository did not seed the shipped personas:\n%s", personas)
	}
}

// A product is its own thing to the person using it: its name and command in
// what it prints, and directories that share nothing with Obey Voice's. Text
// can be checked by reading it, but a stray directory only shows on disk, so
// after a first run nothing under the home or temp directory may be named for
// Obey Voice.
func TestProductStartedFromOutsideTheRepositoryIsNotObeyVoice(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the application")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "built-product")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = filepath.Join(root, "examples/product")
	if msg, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build in examples/product: %v\n%s", err, msg)
	}

	home, tmp := t.TempDir(), t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(binary, args...)
		// Started from the home directory: the launch directory is reported
		// by `paths`, and this repository's own is named obey-voice.
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "TMPDIR=" + tmp, "PATH=" + os.Getenv("PATH"), "NO_COLOR=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	help := run("--help")
	if !strings.Contains(help, "Example Voice — an example product") || !strings.Contains(help, "example [command]") {
		t.Errorf("--help does not introduce the product:\n%.500s", help)
	}
	if strings.Contains(help, "obey-voice [command]") || strings.Contains(help, "Obey Voice —") {
		t.Errorf("--help introduces Obey Voice:\n%.500s", help)
	}

	paths := run("paths", "--json")
	if !strings.Contains(paths, `"app_slug": "example-voice"`) ||
		!strings.Contains(paths, filepath.Join(home, ".obey", "agents", "voice", "example-voice")) ||
		!strings.Contains(paths, filepath.Join(home, ".cache", "example-voice", "models")) {
		t.Errorf("paths are not the product's own:\n%s", paths)
	}
	if strings.Contains(paths, "obey-voice") {
		t.Errorf("a path is Obey Voice's:\n%s", paths)
	}

	// A first run that reads, seeds and writes.
	if personas := run("persona", "list"); strings.TrimSpace(personas) == "" {
		t.Error("persona list printed nothing")
	}
	run("config", "set", "vad_silence_duration", "0.9")
	if got := run("config", "get", "vad_silence_duration"); !strings.Contains(got, "0.9") {
		t.Errorf("the setting was not read back from the product's own file: %s", got)
	}
	written := 0
	for _, dir := range []string{home, tmp} {
		_ = filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			written++
			if strings.Contains(strings.TrimPrefix(path, dir), "obey-voice") {
				t.Errorf("the product wrote into something named for Obey Voice: %s", path)
			}
			return nil
		})
	}
	if _, err := os.Stat(filepath.Join(home, ".obey", "agents", "voice", "example-voice", "config.yaml")); err != nil || written < 5 {
		t.Errorf("the first run wrote %d paths and no config file (%v), so the check proves nothing", written, err)
	}
}

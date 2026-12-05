package voiceapp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

	// Its command line is the handful of commands it names.
	for _, kept := range []string{"config", "continue", "doctor", "models", "paths", "persona", "tools"} {
		if !strings.Contains(help, "\n    "+kept+" ") {
			t.Errorf("--help does not list %s:\n%s", kept, help)
		}
	}
	for _, gone := range []string{"audiobook", "meeting", "serve", "narrate", "completion"} {
		if strings.Contains(help, "\n    "+gone+" ") {
			t.Errorf("--help still lists %s", gone)
		}
	}
	missing := exec.Command(binary, "audiobook")
	missing.Dir = home
	missing.Env = []string{"HOME=" + home, "TMPDIR=" + tmp, "PATH=" + os.Getenv("PATH"), "NO_COLOR=1"}
	if out, err := missing.CombinedOutput(); err == nil || !strings.Contains(string(out), "Unknown command") {
		t.Errorf("a command the product left out still ran: %v\n%s", err, out)
	}

	paths := run("paths", "--json")
	if !strings.Contains(paths, `"app_slug": "example-voice"`) ||
		!strings.Contains(paths, filepath.Join(home, ".obey", "agents", "voice", "example-voice")) ||
		!strings.Contains(paths, `"cache_dir": "`+filepath.Join(home, ".cache", "example-voice")+`"`) {
		t.Errorf("paths are not the product's own:\n%s", paths)
	}
	// Downloaded models are the one thing products share: the folder is
	// Obey Voice's, so a second product downloads nothing twice.
	sharedModels := filepath.Join(home, ".cache", "obey-voice", "models")
	if !strings.Contains(paths, `"models_dir": "`+sharedModels+`"`) {
		t.Errorf("models are not in the shared folder:\n%s", paths)
	}
	if strings.Contains(strings.ReplaceAll(paths, sharedModels, ""), "obey-voice") {
		t.Errorf("a path other than the shared models folder is Obey Voice's:\n%s", paths)
	}

	// A first run that reads, seeds and writes. The product's cast is its
	// one persona; none of Obey Voice's are offered beside it.
	personas := run("persona", "list")
	if !strings.Contains(personas, "Example (example)") || !strings.Contains(personas, "active") {
		t.Errorf("the product's persona is not the one in use:\n%s", personas)
	}
	for _, theirs := range []string{"Obey (obey)", "Samantha", "Jarvis", "Veronica", "Dylan", "Santa"} {
		if strings.Contains(personas, theirs) {
			t.Errorf("the product offers Obey Voice's %s:\n%s", theirs, personas)
		}
	}
	// Its own default settings, shown as defaults and not as user choices.
	if got := run("config", "get", "name_summon_enabled"); !strings.Contains(got, "true") || !strings.Contains(got, "default") {
		t.Errorf("the product's default was not applied: %s", got)
	}

	// Its own tool, beside one the user dropped into its tools folder.
	toolsDir := filepath.Join(home, ".obey", "agents", "voice", "example-voice", "tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lamp := filepath.Join(toolsDir, "lamp.yaml")
	if err := os.WriteFile(lamp, []byte("name: lamp\ndescription: Switch the lamp.\nrun: [/bin/lamp]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tools := strings.Join(strings.Fields(run("tools")), " ")
	for _, want := range []string{"read_file built-in", "roll_dice product", "lamp " + lamp, "Tools folder: " + toolsDir} {
		if !strings.Contains(tools, want) {
			t.Errorf("tools does not list %q:\n%s", want, tools)
		}
	}
	if rolled := strings.Split(strings.TrimSpace(run("tools", "run", "roll_dice", "dice=3")), ", "); len(rolled) != 3 {
		t.Errorf("roll_dice dice=3 gave %q", rolled)
	}

	// And a conversation: what the model is told is the product's persona.
	var mu sync.Mutex
	var systems []string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/chat":
			var request struct {
				Messages []struct{ Role, Content string }
			}
			_ = json.Unmarshal(body, &request)
			mu.Lock()
			for _, m := range request.Messages {
				if m.Role == "system" {
					systems = append(systems, m.Content)
				}
			}
			mu.Unlock()
			_, _ = io.WriteString(w, `{"model":"stand-in","message":{"role":"assistant","content":"Half past nine."},"done":false}`+"\n"+
				`{"model":"stand-in","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":10,"eval_count":4}`+"\n")
		case "/api/show":
			_, _ = io.WriteString(w, `{"capabilities":["completion"],"model_info":{"general.architecture":"test","test.context_length":8192},"details":{"family":"test"}}`)
		case "/api/tags":
			_, _ = io.WriteString(w, `{"models":[{"name":"stand-in","model":"stand-in"}]}`)
		case "/api/ps":
			_, _ = io.WriteString(w, `{"models":[]}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer model.Close()
	talk := exec.Command(binary, "--text", "--no-voice")
	talk.Dir = home
	talk.Env = []string{"HOME=" + home, "TMPDIR=" + tmp, "PATH=" + os.Getenv("PATH"), "NO_COLOR=1", "OLLAMA_HOST=" + model.URL, "OLLAMA_MODEL=stand-in"}
	talk.Stdin = strings.NewReader("What time is it?\n")
	said, err := talk.CombinedOutput()
	if err != nil {
		t.Fatalf("a typed conversation: %v\n%s", err, said)
	}
	if !strings.Contains(string(said), "Example: Half past nine.") {
		t.Errorf("the reply was not shown as the product's persona speaking:\n%s", said)
	}
	mu.Lock()
	told := strings.Join(systems, "\n")
	mu.Unlock()
	if !strings.Contains(told, "You are Example, the assistant of an example product.") {
		t.Errorf("the model was not given the product's persona:\n%.400s", told)
	}
	for _, theirs := range []string{"Obey Voice", "You are Obey"} {
		if at := strings.Index(told, theirs); at >= 0 {
			t.Errorf("the model was told about Obey Voice: ...%s...", told[max(0, at-120):min(len(told), at+160)])
		}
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
			// The shared models folder is the one place named for Obey Voice.
			shared := filepath.Join(home, ".cache", "obey-voice")
			if path == shared || strings.HasPrefix(path, filepath.Join(shared, "models")) {
				return nil
			}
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

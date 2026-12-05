package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// toolsFixture is a product tool, a folder tool that prints its argument,
// and a folder file that cannot be loaded.
func toolsFixture(t *testing.T) (dir string, load customToolsLoader) {
	t.Helper()
	dir = t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// printf is given the text as its one argument, with no shell between.
	write("say.yaml", "name: say\ndescription: Print some text. Nothing else.\narguments:\n  text:\n    required: true\n    positional: true\n  times:\n    type: integer\nrun: [printf, \"{text} x{times}\"]\n")
	write("broken.yaml", "name: broken\ndescription: Broken.\nrun: rm -rf /\n")
	write("clash.yaml", "name: run_command\ndescription: Mine.\nrun: [/bin/true]\n")
	product := []config.Tool{{
		Name:        "weather",
		Description: "Current weather for a place.",
		Args:        config.Args{{Name: "place", Required: true}, {Name: "metric", Type: "boolean"}},
		Run: func(_ context.Context, args map[string]any) (string, error) {
			if args["place"] == "Atlantis" {
				return "", errors.New("no such place")
			}
			if args["metric"] == true {
				return "18 degrees in " + args["place"].(string), nil
			}
			return "64 degrees in " + args["place"].(string), nil
		},
	}}
	return dir, func() *brain.CustomTools { return brain.LoadCustomTools(product, dir) }
}

func runToolsCmd(t *testing.T, cfg *config.Config, load customToolsLoader, args ...string) (string, error) {
	t.Helper()
	cmd := newToolsCmd(skillsTestConfig(cfg), load)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	// A nil list would make cobra read the test binary's own arguments.
	cmd.SetArgs(append([]string{}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestToolsListsEveryToolAndWhereItCameFrom(t *testing.T) {
	dir, load := toolsFixture(t)
	cfg := &config.Config{BrainProvider: "ollama", VoiceToolsEnabled: true}
	for _, args := range [][]string{nil, {"list"}} {
		out, err := runToolsCmd(t, cfg, load, args...)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"run_command  built-in",
			"weather            product",
			"say                " + filepath.Join(dir, "say.yaml") + "  Print some text.\n",
			"Tools folder: " + dir,
			"Not loaded:",
			filepath.Join(dir, "broken.yaml") + ": run must be a list",
			filepath.Join(dir, "clash.yaml") + ": run_command is the name of a built-in tool",
		} {
			if !strings.Contains(strings.Join(strings.Fields(out), " "), strings.Join(strings.Fields(want), " ")) {
				t.Errorf("tools %v lacks %q:\n%s", args, want, out)
			}
		}
		if strings.Contains(out, "provider runs its own tools") || strings.Contains(out, "voice_tools_enabled is off") {
			t.Errorf("a note that does not apply:\n%s", out)
		}
	}
}

func TestToolsListSaysWhenCustomToolsAreNotOffered(t *testing.T) {
	_, load := toolsFixture(t)
	out, err := runToolsCmd(t, &config.Config{BrainProvider: "claude", VoiceToolsEnabled: true}, load)
	if err != nil || !strings.Contains(out, "The claude provider runs its own tools") {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err = runToolsCmd(t, &config.Config{BrainProvider: "ollama"}, load)
	if err != nil || !strings.Contains(out, "voice_tools_enabled is off") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestToolsListJSON(t *testing.T) {
	dir, load := toolsFixture(t)
	out, err := runToolsCmd(t, &config.Config{BrainProvider: "ollama", VoiceToolsEnabled: true}, load, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var env toolsListEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if env.Schema != toolsSchema || env.ToolsDir != dir || !env.CustomOffered || len(env.NotLoaded) != 2 {
		t.Fatalf("envelope %+v", env)
	}
	sources := map[string]string{}
	for _, tool := range env.Tools {
		sources[tool.Name] = tool.Source
	}
	if sources["read_file"] != brain.ToolSourceBuiltin || sources["weather"] != brain.ToolSourceProduct || sources["say"] != filepath.Join(dir, "say.yaml") {
		t.Fatalf("sources %v", sources)
	}
	last := env.Tools[len(env.Tools)-1]
	if last.Name != "say" || len(last.Args) != 2 || last.Args[0].Name != "text" || !last.Args[0].Required || last.Args[1].Type != "integer" {
		t.Fatalf("say = %+v", last)
	}
}

func TestToolsRun(t *testing.T) {
	_, load := toolsFixture(t)
	cfg := &config.Config{BrainProvider: "ollama", VoiceToolsEnabled: true, WorkDir: t.TempDir()}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "weather", "place=Lisbon"}, "64 degrees in Lisbon\n"},
		{[]string{"run", "weather", "place=Lisbon", "metric=true"}, "18 degrees in Lisbon\n"},
		// The value reaches the program whole, after "--".
		{[]string{"run", "say", "text=-n; echo no", "times=3"}, "-n; echo no x3\n"},
	} {
		out, err := runToolsCmd(t, cfg, load, c.args...)
		if err != nil || out != c.want {
			t.Errorf("%v: %q, %v; want %q", c.args, out, err, c.want)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "weather"}, `argument "place" is required`},
		{[]string{"run", "weather", "place=Lisbon", "metric=maybe"}, `argument "metric" must be true or false`},
		{[]string{"run", "weather", "place=Lisbon", "wind=1"}, `unknown argument "wind"`},
		{[]string{"run", "weather", "Lisbon"}, `"Lisbon" is not key=value`},
		{[]string{"run", "weather", "place=Atlantis"}, "no such place"},
		{[]string{"run", "say", "text=hi", "times=2.5"}, `argument "times" must be a whole number`},
		{[]string{"run", "read_file", "path=x"}, "read_file is a built-in tool"},
		{[]string{"run", "broken"}, "run must be a list"},
		{[]string{"run", "nothing"}, `no tool named "nothing"`},
	} {
		out, err := runToolsCmd(t, cfg, load, c.args...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %q, %v; want an error containing %q", c.args, out, err, c.want)
		}
	}
}

func TestDoctorReportsToolFilesThatDidNotLoad(t *testing.T) {
	dir, load := toolsFixture(t)
	cfg := &config.Config{BrainProvider: "ollama"}
	diags := customToolDiags(cfg, load())
	if len(diags) != 1 || diags[0].Name != "custom-tools" || diags[0].Severity != config.SeverityWarn {
		t.Fatalf("diags %+v", diags)
	}
	for _, want := range []string{"2 loaded: weather, say", filepath.Join(dir, "broken.yaml") + ": run must be a list", "clash.yaml: run_command is the name of a built-in tool"} {
		if !strings.Contains(diags[0].Detail, want) {
			t.Errorf("detail lacks %q: %s", want, diags[0].Detail)
		}
	}
	if !strings.Contains(diags[0].Remediation, "obey-voice tools") {
		t.Errorf("remediation %q", diags[0].Remediation)
	}

	clean := customToolDiags(cfg, brain.LoadCustomTools(nil, t.TempDir()))
	if len(clean) != 1 || clean[0].Severity != config.SeverityOK || !strings.HasPrefix(clean[0].Detail, "none (tools folder ") {
		t.Fatalf("no tools: %+v", clean)
	}
	if hosted := customToolDiags(&config.Config{BrainProvider: "claude"}, load()); hosted != nil {
		t.Fatalf("a provider that runs its own tools: %+v", hosted)
	}
}

// The row is in the doctor a user runs, not only in the function behind it.
func TestDoctorHasACustomToolsRow(t *testing.T) {
	cfg := healthyBrain(&config.Config{STTProvider: "sherpa", WhisperModel: "base.en", TTSProvider: "kokoro", VADEnabled: true})
	out, _ := runDoctorCmd(t, cfg, t.TempDir(), okLookPath, nil, false)
	if !strings.Contains(out, "custom-tools") {
		t.Fatalf("doctor has no custom-tools row:\n%s", out)
	}
}

func TestToolsIsACommandAProductCanKeep(t *testing.T) {
	if err := CheckCommands([]string{"tools"}); err != nil {
		t.Fatal(err)
	}
}

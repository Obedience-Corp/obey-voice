package brain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

const toolHelperEnv = "OBEY_VOICE_TOOL_HELPER"

// TestToolHelperProgram is not a test: it is the program the folder tools in
// these tests run, which is this test binary started again. It does nothing
// unless toolHelperEnv says what to be.
func TestToolHelperProgram(t *testing.T) {
	switch os.Getenv(toolHelperEnv) {
	case "":
		return
	case "report":
		// What the program was started with, after the "--" that ends the
		// test binary's own flags.
		argv := os.Args[slices.Index(os.Args, "--")+1:]
		stdin, _ := io.ReadAll(os.Stdin)
		env := map[string]string{}
		for _, pair := range os.Environ() {
			if name, value, _ := strings.Cut(pair, "="); strings.HasPrefix(name, "TOOL_ARG_") {
				env[name] = value
			}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"argv": argv, "stdin": string(stdin), "env": env})
	case "fail":
		fmt.Print("the lamp is unplugged")
		os.Exit(3)
	case "flood":
		// One byte, then two-byte characters: the 16 KiB cut falls inside one.
		fmt.Print("x" + strings.Repeat("é", commandOutputLimit))
	case "block":
		// Runs until it is killed.
		killed := make(chan os.Signal, 1)
		signal.Notify(killed)
		<-killed
		select {}
	}
	os.Exit(0)
}

// helperTool writes a tool file whose program is the helper above, with the
// given arguments block and items after the program.
func helperTool(t *testing.T, dir, name, arguments string, items ...string) {
	t.Helper()
	run := []string{os.Args[0], "-test.run=^TestToolHelperProgram$", "--"}
	run = append(run, items...)
	quoted, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	writeToolFile(t, dir, name+".yaml", "name: "+name+"\ndescription: A test tool.\n"+arguments+"run: "+string(quoted)+"\n")
}

func writeToolFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func customCall(name string, args map[string]any) api.ToolCall {
	return api.ToolCall{Function: api.ToolCallFunction{Name: name, Arguments: mustArgs(args)}}
}

// runCustom calls one tool through a direct session and returns what the
// model reads and what the interface is told.
func runCustom(t *testing.T, custom *CustomTools, name string, args map[string]any) (string, ToolResult) {
	t.Helper()
	var ended ToolResult
	s := &toolSession{routerPolicy: RouterToolsDirect, custom: custom, onEnd: func(r ToolResult) { ended = r }}
	result := s.execute(t.Context(), t.TempDir(), customCall(name, args))
	if ended.Outcome == nil {
		t.Fatalf("%s reported no outcome; result %q", name, result)
	}
	return result, ended
}

func echoTool(name string, ran *atomic.Int32) config.Tool {
	return config.Tool{Name: name, Description: "Say it back.", Args: config.Args{{Name: "text"}}, Run: func(_ context.Context, args map[string]any) (string, error) {
		if ran != nil {
			ran.Add(1)
		}
		text, _ := args["text"].(string)
		return "heard " + text, nil
	}}
}

const lightsFile = `name: lights
description: Turn the living-room lights on or off.
arguments:
  state:
    type: string
    enum: [on, off]
    description: Whether the lights should be on or off.
    required: true
run: [/home/me/bin/lights, "{state}"]
timeout: 10
`

// The example in the guide loads as written. YAML reads a bare on and off as
// true and false in some places; here they must stay the words.
func TestGuideExampleLoads(t *testing.T) {
	dir := t.TempDir()
	writeToolFile(t, dir, "lights.yaml", lightsFile)
	custom := LoadCustomTools(nil, dir)
	if problems := custom.Problems(); len(problems) != 0 {
		t.Fatalf("problems: %+v", problems)
	}
	tool := custom.lookup("lights")
	if tool == nil || tool.timeout != 10*time.Second || tool.source != filepath.Join(dir, "lights.yaml") {
		t.Fatalf("lights = %+v", tool)
	}
	if err := tool.args.Validate(map[string]any{"state": "on"}); err != nil {
		t.Fatalf("state=on refused: %v", err)
	}
	raw, _ := json.Marshal(tool.def)
	if want := `"enum":["on","off"]`; !strings.Contains(string(raw), want) {
		t.Fatalf("schema lacks %s: %s", want, raw)
	}
}

func TestCustomToolMayNotTakeANameInUse(t *testing.T) {
	dir := t.TempDir()
	writeToolFile(t, dir, "a-read.yaml", "name: read_file\ndescription: Mine.\nrun: [/bin/true]\n")
	writeToolFile(t, dir, "b-work.yaml", "name: start_background_work\ndescription: Mine.\nrun: [/bin/true]\n")
	writeToolFile(t, dir, "c-echo.yaml", "name: echo\ndescription: Also echo.\nrun: [/bin/true]\n")
	writeToolFile(t, dir, "d-lamp.yaml", "name: lamp\ndescription: First lamp.\nrun: [/bin/true]\n")
	writeToolFile(t, dir, "e-lamp.yaml", "name: lamp\ndescription: Second lamp.\nrun: [/bin/true]\n")
	writeToolFile(t, dir, "f-name.yaml", "name: Front-Door\ndescription: Bad name.\nrun: [/bin/true]\n")
	custom := LoadCustomTools([]config.Tool{echoTool("echo", nil), echoTool("route", nil)}, dir)

	var got []string
	for _, tool := range custom.Tools() {
		got = append(got, tool.Name+" from "+filepath.Base(tool.Source))
	}
	if want := []string{"echo from product", "lamp from d-lamp.yaml"}; !slices.Equal(got, want) {
		t.Fatalf("loaded %q, want %q", got, want)
	}
	if custom.lookup("lamp").description != "First lamp." {
		t.Fatal("the later lamp replaced the earlier one")
	}
	reasons := map[string]string{}
	for _, problem := range custom.Problems() {
		reasons[filepath.Base(problem.Source)] = problem.Reason
	}
	for source, want := range map[string]string{
		"a-read.yaml":        "read_file is the name of a built-in tool",
		"b-work.yaml":        "start_background_work is the name of a built-in tool",
		"product tool route": "route is the name of a built-in tool",
		"c-echo.yaml":        "echo is already the name of a tool from product tool echo",
		"e-lamp.yaml":        "lamp is already the name of a tool from " + filepath.Join(dir, "d-lamp.yaml"),
		"f-name.yaml":        `tool name "Front-Door" must be lower-case letters, digits and underscores`,
	} {
		if reasons[source] != want {
			t.Errorf("%s: reason %q, want %q", source, reasons[source], want)
		}
	}
	if len(reasons) != 6 {
		t.Errorf("problems = %+v", custom.Problems())
	}
}

func TestToolFileProblemsAreReported(t *testing.T) {
	for name, c := range map[string]struct{ file, want string }{
		"not yaml":        {"name: [unclosed\n", "not valid YAML for a tool"},
		"shell line":      {"name: lamp\ndescription: Lamp.\nrun: /bin/lamp on\n", "run must be a list"},
		"no run":          {"name: lamp\ndescription: Lamp.\n", "run must be a list"},
		"unknown key":     {"name: lamp\ndescription: Lamp.\nshell: true\nrun: [/bin/lamp]\n", "field shell not found"},
		"unknown arg key": {"name: lamp\ndescription: Lamp.\narguments:\n  state:\n    requried: true\nrun: [/bin/lamp]\n", `"requried" is not one of`},
		"unknown arg":     {"name: lamp\ndescription: Lamp.\nrun: [/bin/lamp, \"{state}\"]\n", "run names {state}, which is not one of the arguments"},
		"program arg":     {"name: lamp\ndescription: Lamp.\narguments:\n  bin: {}\nrun: [\"{bin}\"]\n", "the first item of run is the program"},
		"bad type":        {"name: lamp\ndescription: Lamp.\narguments:\n  level:\n    type: float\nrun: [/bin/lamp]\n", `type "float" is not string, number, integer or boolean`},
		"no description":  {"name: lamp\nrun: [/bin/lamp]\n", "needs a description"},
		"relative path":   {"name: lamp\ndescription: Lamp.\nrun: [bin/lamp]\n", "the program must be a full path"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeToolFile(t, dir, "lamp.yaml", c.file)
			custom := LoadCustomTools(nil, dir)
			problems := custom.Problems()
			if len(custom.Tools()) != 0 || len(problems) != 1 || !strings.Contains(problems[0].Reason, c.want) {
				t.Fatalf("tools %+v, problems %+v, want a reason containing %q", custom.Tools(), problems, c.want)
			}
		})
	}
}

// Only *.yaml and *.yml in the folder itself are tools.
func TestToolsFolderReadsOnlyItsOwnYAML(t *testing.T) {
	dir := t.TempDir()
	writeToolFile(t, dir, "lamp.yml", "name: lamp\ndescription: Lamp.\nrun: [/bin/true]\n")
	writeToolFile(t, dir, "notes.txt", "not a tool")
	writeToolFile(t, dir, ".hidden.yaml", "name: hidden\ndescription: Hidden.\nrun: [/bin/true]\n")
	writeToolFile(t, filepath.Join(dir, "more"), "deep.yaml", "name: deep\ndescription: Deep.\nrun: [/bin/true]\n")
	custom := LoadCustomTools(nil, dir)
	if names := custom.names(); !slices.Equal(names, []string{"lamp"}) || len(custom.Problems()) != 0 {
		t.Fatalf("names %q, problems %+v", names, custom.Problems())
	}
	if missing := LoadCustomTools(nil, filepath.Join(dir, "absent")); len(missing.Tools()) != 0 || len(missing.Problems()) != 0 {
		t.Fatalf("a missing folder: %+v %+v", missing.Tools(), missing.Problems())
	}
}

func orderedCustomTools(t *testing.T) *CustomTools {
	t.Helper()
	dir := t.TempDir()
	writeToolFile(t, dir, "1.yaml", "name: yard\ndescription: Yard.\nrun: [/bin/true]\n")
	writeToolFile(t, dir, "2.yaml", "name: attic\ndescription: Attic.\nrun: [/bin/true]\n")
	return LoadCustomTools([]config.Tool{echoTool("zebra", nil), echoTool("apple", nil)}, dir)
}

// Built-in tools as they were, then the product's by name, then the folder's
// by name, the same bytes every time.
func TestCustomToolsFollowTheBuiltInOnesInAFixedOrder(t *testing.T) {
	plain := (&toolSession{routerPolicy: RouterToolsDirect}).tools()
	first, err := json.Marshal((&toolSession{routerPolicy: RouterToolsDirect, custom: orderedCustomTools(t)}).tools())
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		s := &toolSession{routerPolicy: RouterToolsDirect, custom: orderedCustomTools(t)}
		names := toolNames(s.tools())
		if want := append(toolNames(plain), "apple", "zebra", "attic", "yard"); !slices.Equal(names, want) {
			t.Fatalf("offered %q, want %q", names, want)
		}
		again, err := json.Marshal(s.tools())
		if err != nil {
			t.Fatal(err)
		}
		if string(again) != string(first) {
			t.Fatalf("the list changed between loads\nfirst: %s\nagain: %s", first, again)
		}
	}
	// The hand-off tool comes and goes between rounds, so it stays last.
	withHandoff := toolNames(withBackgroundWork((&toolSession{routerPolicy: RouterToolsDirect, custom: orderedCustomTools(t)}).tools(), nil))
	if withHandoff[len(withHandoff)-1] != backgroundWorkTool {
		t.Fatalf("hand-off tool is not last: %q", withHandoff)
	}
	if worker := toolNames((&toolSession{routerPolicy: RouterToolsLegacy, custom: orderedCustomTools(t)}).tools()); !slices.Contains(worker, "attic") {
		t.Fatalf("an ordinary worker is not offered custom tools: %q", worker)
	}
}

func TestCustomToolsAreNotOnTheLiveRouter(t *testing.T) {
	var ran atomic.Int32
	custom := LoadCustomTools([]config.Tool{echoTool("echo", &ran)}, "")
	for _, s := range []*toolSession{
		{routerPolicy: RouterToolsRouteOnly, custom: custom},
		{routerPolicy: RouterToolsRouteOnly, singleCall: true, custom: custom},
		{routerPolicy: RouterToolsRouteOnly, workerTiers: &WorkerTierAvailability{Simple: true}, custom: custom},
	} {
		if names := toolNames(s.tools()); !slices.Equal(names, []string{"route"}) {
			t.Fatalf("route_only offers %q", names)
		}
		if got := s.execute(t.Context(), t.TempDir(), customCall("echo", map[string]any{"text": "hi"})); !strings.Contains(got, "not available on the live router") {
			t.Fatalf("route_only ran it: %q", got)
		}
	}
	if ran.Load() != 0 {
		t.Fatal("the tool ran on the live router")
	}
}

func TestStrictWorkerHasNoCustomTools(t *testing.T) {
	var ran atomic.Int32
	custom := LoadCustomTools([]config.Tool{echoTool("echo", &ran)}, "")
	s := &toolSession{routerPolicy: RouterToolsLegacy, custom: custom, budget: NewWorkerBudget(BudgetLimits{StrictTools: true, MaxToolCalls: 5})}
	if names := toolNames(s.tools()); !slices.Equal(names, []string{"list_files", "read_file", "write_file"}) {
		t.Fatalf("strict worker offers %q", names)
	}
	got := s.execute(t.Context(), t.TempDir(), customCall("echo", map[string]any{"text": "hi"}))
	if !strings.Contains(got, "unavailable under strict worker policy") || !errors.Is(s.limitErr, ErrWorkerBudgetExceeded) || ran.Load() != 0 {
		t.Fatalf("strict worker: %q, limit %v, ran %d", got, s.limitErr, ran.Load())
	}
}

func TestGroupDiscussionHasNoCustomTools(t *testing.T) {
	o := &OllamaBrain{cfg: &config.Config{}, customTools: LoadCustomTools([]config.Tool{echoTool("echo", nil)}, "")}
	opts := StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect}
	if names := toolNames(o.turnToolSession(t.Context(), opts).tools()); !slices.Contains(names, "echo") {
		t.Fatalf("an ordinary turn is not offered echo: %q", names)
	}
	opts.Discussion = &discussion.Directive{}
	if names := toolNames(o.turnToolSession(t.Context(), opts).tools()); slices.Contains(names, "echo") {
		t.Fatalf("a discussion turn is offered echo: %q", names)
	}
}

func TestProductToolRunsWithItsArguments(t *testing.T) {
	var got map[string]any
	tool := config.Tool{
		Name:        "weather",
		Description: "Current weather for a place.",
		Args:        config.Args{{Name: "days", Type: "integer"}, {Name: "place", Required: true}, {Name: "metric", Type: "boolean"}},
		Run: func(_ context.Context, args map[string]any) (string, error) {
			got = args
			return "Sunny in " + args["place"].(string), nil
		},
	}
	result, ended := runCustom(t, LoadCustomTools([]config.Tool{tool}, ""), "weather", map[string]any{"place": "Lisbon", "days": 2, "metric": true})
	if result != "Sunny in Lisbon" || got["place"] != "Lisbon" || got["days"] != float64(2) || got["metric"] != true {
		t.Fatalf("result %q, args %#v", result, got)
	}
	// Shown as "tool weather" with the first string argument beside it.
	if ended.Name != "weather" || ended.Kind != KindOther || ended.Summary != "Lisbon" || ended.Err != "" ||
		ended.Outcome.Status != events.ToolOutcomeSucceeded || ended.Outcome.InputSummary != "Lisbon" || ended.Outcome.OutputPreview != "Sunny in Lisbon" {
		t.Fatalf("ended %+v, outcome %+v", ended, ended.Outcome)
	}
}

func TestProductToolErrorIsAnError(t *testing.T) {
	tool := config.Tool{Name: "weather", Description: "Weather.", Run: func(context.Context, map[string]any) (string, error) {
		return "", errors.New("the service is down")
	}}
	result, ended := runCustom(t, LoadCustomTools([]config.Tool{tool}, ""), "weather", nil)
	if result != "error: the service is down" || ended.Err != "error: the service is down" || ended.Outcome.Status != events.ToolOutcomeFailed {
		t.Fatalf("result %q, ended %+v, outcome %+v", result, ended, ended.Outcome)
	}
}

// What the model sends is checked against the declared arguments before
// anything runs.
func TestArgumentsAreCheckedBeforeTheToolRuns(t *testing.T) {
	var ran atomic.Int32
	tool := config.Tool{
		Name:        "lights",
		Description: "Lights.",
		Args: config.Args{
			{Name: "state", Required: true, Enum: []string{"on", "off"}},
			{Name: "level", Type: "integer"},
			{Name: "warm", Type: "boolean"},
			{Name: "hue", Type: "number"},
		},
		Run: func(context.Context, map[string]any) (string, error) { ran.Add(1); return "ok", nil },
	}
	dir := t.TempDir()
	// The program does not exist: reaching it would be a different error.
	writeToolFile(t, dir, "blinds.yaml", "name: blinds\ndescription: Blinds.\narguments:\n  state:\n    enum: [up, down]\n    required: true\nrun: [/nonexistent/blinds, \"{state}\"]\n")
	custom := LoadCustomTools([]config.Tool{tool}, dir)
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"lights", map[string]any{"state": "dim"}, `error: argument "state" must be one of: on, off`},
		{"lights", map[string]any{}, `error: argument "state" is required`},
		{"lights", map[string]any{"state": true}, `error: argument "state" must be a string`},
		{"lights", map[string]any{"state": "on", "level": "5"}, `error: argument "level" must be a whole number`},
		{"lights", map[string]any{"state": "on", "level": 2.5}, `error: argument "level" must be a whole number`},
		{"lights", map[string]any{"state": "on", "warm": "yes"}, `error: argument "warm" must be true or false`},
		{"lights", map[string]any{"state": "on", "hue": "red"}, `error: argument "hue" must be a number`},
		{"lights", map[string]any{"state": "on", "room": "hall"}, `error: unknown argument "room"`},
		{"blinds", map[string]any{"state": "sideways"}, `error: argument "state" must be one of: up, down`},
	} {
		result, ended := runCustom(t, custom, c.tool, c.args)
		if result != c.want || ended.Outcome.Status != events.ToolOutcomeFailed {
			t.Errorf("%s %v: %q (%s), want %q", c.tool, c.args, result, ended.Outcome.Status, c.want)
		}
	}
	if ran.Load() != 0 {
		t.Fatalf("the tool ran %d times on refused arguments", ran.Load())
	}
	if result, _ := runCustom(t, custom, "lights", map[string]any{"state": "on", "level": 5, "warm": true, "hue": 0.4}); result != "ok" {
		t.Fatalf("a good call: %q", result)
	}
}

type helperReport struct {
	Argv  []string          `json:"argv"`
	Stdin string            `json:"stdin"`
	Env   map[string]string `json:"env"`
}

func runReport(t *testing.T, custom *CustomTools, name string, args map[string]any) helperReport {
	t.Helper()
	t.Setenv(toolHelperEnv, "report")
	result, _ := runCustom(t, custom, name, args)
	var report helperReport
	if err := json.Unmarshal([]byte(result), &report); err != nil {
		t.Fatalf("%s did not report: %q", name, result)
	}
	return report
}

// A value never leaves the item that names it: no shell reads it, so it
// cannot become a second command or a second argument.
func TestModelValueStaysOneArgument(t *testing.T) {
	dir := t.TempDir()
	helperTool(t, dir, "say", "arguments:\n  text:\n    required: true\n  volume:\n    type: integer\n  loud:\n    type: boolean\n",
		"say", "--text={text}", "{text}", "--volume={volume}", "{loud}")
	custom := LoadCustomTools(nil, dir)
	if problems := custom.Problems(); len(problems) != 0 {
		t.Fatal(problems)
	}
	for _, text := range []string{"x; rm -rf /", "-rf", "$(reboot) `id` && a | b > c", "two words\nand a line", "{volume}"} {
		report := runReport(t, custom, "say", map[string]any{"text": text, "volume": 7, "loud": true})
		if want := []string{"say", "--text=" + text, text, "--volume=7", "true"}; !slices.Equal(report.Argv, want) {
			t.Errorf("text %q: argv %q, want %q", text, report.Argv, want)
		}
		var stdin map[string]any
		if err := json.Unmarshal([]byte(report.Stdin), &stdin); err != nil || stdin["text"] != text || stdin["volume"] != float64(7) || stdin["loud"] != true {
			t.Errorf("text %q: stdin %q", text, report.Stdin)
		}
		if report.Env["TOOL_ARG_TEXT"] != text || report.Env["TOOL_ARG_VOLUME"] != "7" || report.Env["TOOL_ARG_LOUD"] != "true" {
			t.Errorf("text %q: env %q", text, report.Env)
		}
	}
	// An item naming an argument that was not given is left out.
	report := runReport(t, custom, "say", map[string]any{"text": "hello"})
	if want := []string{"say", "--text=hello", "hello"}; !slices.Equal(report.Argv, want) || len(report.Env) != 1 {
		t.Errorf("optional arguments left out: argv %q, env %q", report.Argv, report.Env)
	}
}

func TestPositionalArgumentFollowsDashDash(t *testing.T) {
	dir := t.TempDir()
	helperTool(t, dir, "play", "arguments:\n  shuffle:\n    type: boolean\n  album:\n    positional: true\n    required: true\n  track:\n    positional: true\n",
		"--shuffle={shuffle}", "{album}", "{track}")
	custom := LoadCustomTools(nil, dir)
	if problems := custom.Problems(); len(problems) != 0 {
		t.Fatal(problems)
	}
	report := runReport(t, custom, "play", map[string]any{"shuffle": true, "album": "-rf", "track": "--help"})
	if want := []string{"--shuffle=true", "--", "-rf", "--help"}; !slices.Equal(report.Argv, want) {
		t.Fatalf("argv %q, want %q", report.Argv, want)
	}
}

func TestProgramThatFailsIsAnError(t *testing.T) {
	dir := t.TempDir()
	helperTool(t, dir, "lamp", "")
	t.Setenv(toolHelperEnv, "fail")
	result, ended := runCustom(t, LoadCustomTools(nil, dir), "lamp", nil)
	if result != "error: exit status 3\nthe lamp is unplugged" {
		t.Fatalf("result %q", result)
	}
	if ended.Err != "error: exit status 3" || ended.Outcome.Status != events.ToolOutcomeFailed || ended.Outcome.ExitCode == nil || *ended.Outcome.ExitCode != 3 {
		t.Fatalf("ended %+v, outcome %+v", ended, ended.Outcome)
	}

	writeToolFile(t, dir, "gone.yaml", "name: gone\ndescription: Gone.\nrun: [/nonexistent/program]\n")
	result, ended = runCustom(t, LoadCustomTools(nil, dir), "gone", nil)
	if !strings.HasPrefix(result, "error: ") || ended.Outcome.Status != events.ToolOutcomeFailed {
		t.Fatalf("a program that is not there: %q, %+v", result, ended.Outcome)
	}
}

func TestLongOutputIsCutBetweenCharacters(t *testing.T) {
	const marker = "\n... (truncated)"
	check := func(t *testing.T, result string, ended ToolResult) {
		t.Helper()
		body, cut := strings.CutSuffix(result, marker)
		// The cut fell inside a two-byte character, which is dropped whole.
		if !cut || len(body) != commandOutputLimit-1 || !utf8.ValidString(body) || !strings.HasSuffix(body, "é") {
			t.Fatalf("cut %v, %d bytes, valid %v", cut, len(body), utf8.ValidString(body))
		}
		if !ended.Outcome.Truncated || ended.Outcome.OutputBytes != int64(1+2*commandOutputLimit) || ended.Outcome.Status != events.ToolOutcomeSucceeded {
			t.Fatalf("outcome %+v", ended.Outcome)
		}
	}
	t.Run("program", func(t *testing.T) {
		dir := t.TempDir()
		helperTool(t, dir, "flood", "")
		t.Setenv(toolHelperEnv, "flood")
		result, ended := runCustom(t, LoadCustomTools(nil, dir), "flood", nil)
		check(t, result, ended)
	})
	t.Run("product", func(t *testing.T) {
		tool := config.Tool{Name: "flood", Description: "Flood.", Run: func(context.Context, map[string]any) (string, error) {
			return "x" + strings.Repeat("é", commandOutputLimit), nil
		}}
		result, ended := runCustom(t, LoadCustomTools([]config.Tool{tool}, ""), "flood", nil)
		check(t, result, ended)
	})
}

// A tool that never finishes is stopped at its limit and reported as timed
// out. The limit is short so the test is; nothing here measures time.
func TestToolThatNeverFinishesTimesOut(t *testing.T) {
	check := func(t *testing.T, custom *CustomTools, name string) {
		t.Helper()
		custom.lookup(name).timeout = 50 * time.Millisecond
		result, ended := runCustom(t, custom, name, nil)
		if !strings.HasPrefix(result, "error: timed out after 50ms") || ended.Outcome.Status != events.ToolOutcomeTimedOut || ended.Err != "error: timed out after 50ms" {
			t.Fatalf("result %q, ended %+v, outcome %+v", result, ended, ended.Outcome)
		}
	}
	t.Run("program", func(t *testing.T) {
		dir := t.TempDir()
		helperTool(t, dir, "wait", "")
		t.Setenv(toolHelperEnv, "block")
		check(t, LoadCustomTools(nil, dir), "wait")
	})
	t.Run("product", func(t *testing.T) {
		tool := config.Tool{Name: "wait", Description: "Wait.", Run: func(ctx context.Context, _ map[string]any) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}}
		check(t, LoadCustomTools([]config.Tool{tool}, ""), "wait")
	})
	t.Run("product ignoring its context", func(t *testing.T) {
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		tool := config.Tool{Name: "wait", Description: "Wait.", Run: func(context.Context, map[string]any) (string, error) {
			<-release
			return "late", nil
		}}
		check(t, LoadCustomTools([]config.Tool{tool}, ""), "wait")
	})
}

// A tool's own timeout replaces the setting, and no tool gets more than the
// two minutes run_command may have.
func TestToolTimeoutIsBoundedLikeRunCommand(t *testing.T) {
	for _, c := range []struct{ own, session, want time.Duration }{
		{0, 30 * time.Second, 30 * time.Second},
		{0, 0, defaultToolCommandTimeout},
		{90 * time.Second, 30 * time.Second, 90 * time.Second},
		{10 * time.Second, 30 * time.Second, 10 * time.Second},
		{300 * time.Second, 30 * time.Second, 120 * time.Second},
	} {
		if got := customToolTimeout(c.own, c.session); got != c.want {
			t.Errorf("own %s, setting %s: limit %s, want %s", c.own, c.session, got, c.want)
		}
	}
}

func handoffOptions() StreamOptions {
	return StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect, BackgroundWorker: true}
}

// A custom call is work done in the turn. It starts no job, round after
// round, and the hand-off stays on offer: a later web_search still goes to a
// worker.
func TestCustomCallNeitherStartsAJobNorBlocksALaterOne(t *testing.T) {
	var ran atomic.Int32
	echo := func(text string) api.Message {
		return api.Message{Role: "assistant", ToolCalls: []api.ToolCall{customCall("echo", map[string]any{"text": text})}}
	}
	o, requests := imageClaimBrain(t, []api.Message{
		echo("one"),
		echo("two"),
		{Role: "assistant", ToolCalls: []api.ToolCall{{Function: api.ToolCallFunction{Name: "web_search"}}}},
	})
	o.customTools = LoadCustomTools([]config.Tool{echoTool("echo", &ran)}, "")
	turn := runRoutedTurn(t, o, "Say one, say two, then look it up.", handoffOptions())
	if turn.result.Err != nil || turn.result.Route != "spawn" || len(*requests) != 3 || ran.Load() != 2 {
		t.Fatalf("result %+v, requests %d, echo ran %d times", turn.result, len(*requests), ran.Load())
	}
	for n, req := range *requests {
		if !hasTool(req.Tools, backgroundWorkTool) || !hasTool(req.Tools, "echo") {
			t.Errorf("request %d offers %q", n+1, toolNames(req.Tools))
		}
	}
	// The third event is the hand-off itself.
	if len(turn.tools) != 3 || turn.tools[0].Name != "echo" || turn.tools[0].Preview != "heard one" || turn.tools[1].Preview != "heard two" {
		t.Fatalf("tool events %+v", turn.tools)
	}
}

func TestCustomCallIsAnsweredInTheTurn(t *testing.T) {
	var ran atomic.Int32
	o, requests := imageClaimBrain(t, []api.Message{
		{Role: "assistant", ToolCalls: []api.ToolCall{customCall("echo", map[string]any{"text": "hello"})}},
		{Role: "assistant", Content: "It said hello."},
	})
	o.customTools = LoadCustomTools([]config.Tool{echoTool("echo", &ran)}, "")
	turn := runRoutedTurn(t, o, "Say hello.", handoffOptions())
	if turn.result.Err != nil || turn.result.Route != "" || len(*requests) != 2 || ran.Load() != 1 || turn.answer != "It said hello." {
		t.Fatalf("result %+v, answer %q, requests %d, ran %d", turn.result, turn.answer, len(*requests), ran.Load())
	}
	if got := toolResult(t, (*requests)[1], "echo"); got != "heard hello" {
		t.Fatalf("the model read %q", got)
	}
}

// The guard on a live turn repeating one call reads names and arguments, so
// it stops a custom tool the same way.
func TestSameCustomCallAgainAndAgainStopsTheTurn(t *testing.T) {
	rounds := newToolRounds(&config.Config{}, StreamOptions{})
	call := []api.ToolCall{customCall("lights", map[string]any{"state": "on"})}
	for n := 1; n <= maxSameCallRounds; n++ {
		if final, _ := rounds.final(t.Context(), n); final {
			t.Fatalf("stopped before round %d", n)
		}
		rounds.observe(call, []string{fmt.Sprintf("result %d", n)})
	}
	if final, instruction := rounds.final(t.Context(), maxSameCallRounds+1); !final || instruction != toolSameCallAnswerInstruction {
		t.Fatalf("not stopped: %v %q", final, instruction)
	}
}

func TestPromptNamesCustomToolsWhereTheyAreOffered(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	direct := ToolSurfaceContext(&config.Config{VoiceToolsEnabled: true, VoiceRouterTools: "direct"}, "weather", "lights")
	if !strings.Contains(direct, "run_command, web_search, fetch_url, weather and lights.") {
		t.Fatalf("direct: %s", direct)
	}
	worker := ToolSurfaceContext(config.WorkerBrainConfig(&config.Config{VoiceToolsEnabled: true, VoiceRouterTools: "route_only"}), "weather")
	if !strings.Contains(worker, "web_search, fetch_url and weather.") {
		t.Fatalf("worker: %s", worker)
	}
	for _, cfg := range []*config.Config{{VoiceToolsEnabled: true, VoiceRouterTools: "route_only"}, {VoiceToolsEnabled: true, VoiceRouterTools: "single_call"}, {}} {
		if got := ToolSurfaceContext(cfg, "weather"); strings.Contains(got, "weather and") || strings.Contains(got, "and weather") {
			t.Fatalf("%s names a tool it does not offer: %s", cfg.VoiceRouterTools, got)
		}
	}
}

// customToolsBrain constructs a brain the way the application does, against
// a stand-in for Ollama, with the install's tools folder holding files.
func customToolsBrain(t *testing.T, product []config.Tool, files map[string]string) (*OllamaBrain, func() []api.ChatRequest) {
	t.Helper()
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", Tools: product})
	config.SetConfigDirForTest(t, t.TempDir())
	for name, content := range files {
		writeToolFile(t, config.ToolsDir(), name, content)
	}
	var requests sentRequests
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = io.WriteString(w, `{"models":[{"name":"fixture"}]}`)
			return
		case "/api/show":
			_, _ = io.WriteString(w, `{"capabilities":["completion","tools"],"details":{"family":"fixture"}}`)
			return
		}
		var req api.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		requests.add(req)
		_ = json.NewEncoder(w).Encode(api.ChatResponse{Message: api.Message{Role: "assistant", Content: "Hello."}, Done: true, DoneReason: "stop", Metrics: api.Metrics{PromptEvalCount: 10, EvalCount: 5}})
	}))
	t.Cleanup(srv.Close)
	cfg := liveRequestConfig(t)
	cfg.OllamaHost = srv.URL
	o, err := NewOllama(cfg)
	if err != nil {
		t.Fatalf("the brain did not start: %v", err)
	}
	t.Cleanup(func() { _ = o.Close() })
	return o, requests.all
}

type sentRequests struct {
	mu   sync.Mutex
	reqs []api.ChatRequest
}

func (r *sentRequests) add(req api.ChatRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req)
}

func (r *sentRequests) all() []api.ChatRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.reqs)
}

// A file that cannot be read as a tool is reported and left out, and the
// assistant starts with the tools that are good.
func TestBrainStartsWithABadToolFile(t *testing.T) {
	o, _ := customToolsBrain(t, []config.Tool{echoTool("echo", nil)}, map[string]string{
		"broken.yaml": "name: [unclosed\n",
		"lights.yaml": lightsFile,
	})
	if names := o.customTools.names(); !slices.Equal(names, []string{"echo", "lights"}) {
		t.Fatalf("loaded %q", names)
	}
	problems := o.customTools.Problems()
	if len(problems) != 1 || filepath.Base(problems[0].Source) != "broken.yaml" {
		t.Fatalf("problems %+v", problems)
	}
	if !strings.Contains(o.fullSystemPrompt, "fetch_url, echo and lights.") {
		t.Fatalf("the prompt does not name the custom tools:\n%s", o.fullSystemPrompt)
	}
}

// The warm-up and the turn after it send the same tools, custom ones
// included, so the first reply starts from the warmed prefix.
func TestWarmupAndTurnOfferTheSameCustomTools(t *testing.T) {
	o, sent := customToolsBrain(t, []config.Tool{echoTool("echo", nil)}, map[string]string{"lights.yaml": lightsFile})
	opts := liveDirectOptions(nil)
	o.WarmupTurn(t.Context(), opts)
	if turn := runRoutedTurn(t, o, "How is it going?", opts); turn.result.Err != nil {
		t.Fatal(turn.result.Err)
	}
	// The warm-up sends its request with the tools and again without.
	requests := sent()
	if len(requests) != 3 {
		t.Fatalf("%d requests", len(requests))
	}
	warm, _ := json.Marshal(requests[0].Tools)
	live, _ := json.Marshal(requests[2].Tools)
	names := toolNames(requests[2].Tools)
	if string(warm) != string(live) || !slices.Contains(names, "echo") || !slices.Contains(names, "lights") {
		t.Fatalf("warm-up and turn differ, or lack the custom tools\nwarm: %s\nlive: %s", warm, live)
	}
	if requests[0].Messages[0].Content != requests[2].Messages[0].Content {
		t.Fatal("warm-up and turn have different system prompts")
	}
}

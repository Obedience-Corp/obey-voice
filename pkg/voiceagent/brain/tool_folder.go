package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// toolFile is one tool in the tools folder, as written.
type toolFile struct {
	Name        string    `yaml:"name"`
	Description string    `yaml:"description"`
	Arguments   yaml.Node `yaml:"arguments"`
	Run         yaml.Node `yaml:"run"`
	// Timeout is in seconds.
	Timeout int `yaml:"timeout"`
}

type toolFileArg struct {
	Type        string   `yaml:"type"`
	Enum        []string `yaml:"enum"`
	Description string   `yaml:"description"`
	Required    bool     `yaml:"required"`
	Positional  bool     `yaml:"positional"`
}

var toolFileArgKeys = []string{"type", "enum", "description", "required", "positional"}

// toolPlaceholder is an argument named inside an item of run: {state}.
var toolPlaceholder = regexp.MustCompile(`\{([a-z0-9_]+)\}`)

// loadToolsFolder reads every *.yaml and *.yml file in dir, in file name
// order. Only dir itself is read. A missing folder is no tools.
func loadToolsFolder(dir string) ([]*customTool, []ToolProblem) {
	if strings.TrimSpace(dir) == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, []ToolProblem{{Source: dir, Reason: err.Error()}}
	}
	var tools []*customTool
	var problems []ToolProblem
	for _, entry := range entries {
		name := entry.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if entry.IsDir() || strings.HasPrefix(name, ".") || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		path := filepath.Join(dir, name)
		tool, err := loadToolFile(path)
		if err != nil {
			problems = append(problems, ToolProblem{Source: path, Reason: err.Error()})
			continue
		}
		tools = append(tools, tool)
	}
	return tools, problems
}

func loadToolFile(path string) (*customTool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file toolFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("not valid YAML for a tool: %w", err)
	}
	args, positional, err := toolFileArgs(file.Arguments)
	if err != nil {
		return nil, err
	}
	spec := config.Tool{Name: file.Name, Description: file.Description, Args: args}
	if err := spec.Check(); err != nil {
		return nil, err
	}
	if file.Timeout < 0 {
		return nil, errors.New("timeout cannot be negative")
	}
	var run []string
	if file.Run.Kind != yaml.SequenceNode || file.Run.Decode(&run) != nil || len(run) == 0 {
		return nil, errors.New("run must be a list: the program, then each of its arguments as an item of its own")
	}
	if toolPlaceholder.MatchString(run[0]) || strings.TrimSpace(run[0]) == "" {
		return nil, errors.New("the first item of run is the program and cannot be an argument")
	}
	for _, item := range run[1:] {
		for _, match := range toolPlaceholder.FindAllStringSubmatch(item, -1) {
			if !slices.ContainsFunc(args, func(arg config.Arg) bool { return arg.Name == match[1] }) {
				return nil, fmt.Errorf("run names {%s}, which is not one of the arguments", match[1])
			}
		}
	}
	if rest, ok := strings.CutPrefix(run[0], "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			run[0] = filepath.Join(home, rest)
		}
	}
	// A path with a folder in it would be looked up from wherever the
	// assistant happened to be started.
	if strings.ContainsRune(run[0], filepath.Separator) && !filepath.IsAbs(run[0]) {
		return nil, fmt.Errorf("the program must be a full path, or a name found on PATH: %s", run[0])
	}
	program := toolProgram{run: run, positional: positional}
	return &customTool{
		name:        file.Name,
		description: strings.TrimSpace(file.Description),
		args:        args,
		source:      path,
		timeout:     time.Duration(file.Timeout) * time.Second,
		run:         program.runWith,
	}, nil
}

// toolFileArgs reads the arguments mapping in the order it is written, and
// which of them are positional.
func toolFileArgs(node yaml.Node) (config.Args, map[string]bool, error) {
	if node.Kind == 0 {
		return nil, nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, nil, errors.New("arguments must be a mapping of argument name to its type and description")
	}
	var args config.Args
	positional := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name, value := node.Content[i].Value, node.Content[i+1]
		if value.Kind != yaml.MappingNode {
			return nil, nil, fmt.Errorf("argument %s must be a mapping with a type and a description", name)
		}
		for k := 0; k+1 < len(value.Content); k += 2 {
			if key := value.Content[k].Value; !slices.Contains(toolFileArgKeys, key) {
				return nil, nil, fmt.Errorf("argument %s: %q is not one of %s", name, key, strings.Join(toolFileArgKeys, ", "))
			}
		}
		var arg toolFileArg
		if err := value.Decode(&arg); err != nil {
			return nil, nil, fmt.Errorf("argument %s: %w", name, err)
		}
		args = append(args, config.Arg{Name: name, Type: arg.Type, Description: arg.Description, Required: arg.Required, Enum: arg.Enum})
		positional[name] = arg.Positional
	}
	return args, positional, nil
}

// toolProgram is the program a folder tool runs and how its arguments are
// laid out.
type toolProgram struct {
	run        []string
	positional map[string]bool
}

// argv lays the call's values into run. Each value stays inside the item
// that names it, so nothing the model sends can become another argument or
// another command. An item naming an argument that was not given is left
// out. "--" goes before the first item that names a positional argument, so
// a value starting with "-" is not read as an option.
func (p toolProgram) argv(args map[string]any) []string {
	out := []string{p.run[0]}
	dashed := false
	for _, item := range p.run[1:] {
		given, positional := true, false
		for _, match := range toolPlaceholder.FindAllStringSubmatch(item, -1) {
			if value, ok := args[match[1]]; !ok || value == nil {
				given = false
			}
			positional = positional || p.positional[match[1]]
		}
		if !given {
			continue
		}
		if positional && !dashed {
			out = append(out, "--")
			dashed = true
		}
		out = append(out, toolPlaceholder.ReplaceAllStringFunc(item, func(found string) string {
			return toolValueText(args[found[1:len(found)-1]])
		}))
	}
	return out
}

func toolValueText(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return fmt.Sprint(value)
}

// runWith starts the program directly, never through a shell, with the
// arguments also as JSON on standard input and as TOOL_ARG_<NAME> variables.
// Time, cancellation and the output limit are run_command's.
func (p toolProgram) runWith(ctx context.Context, workDir string, args map[string]any) customRun {
	argv := p.argv(args)
	if args == nil {
		args = map[string]any{}
	}
	stdin, err := json.Marshal(args)
	if err != nil {
		return customRun{err: err}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = workDir
	cmd.Env = os.Environ()
	for _, name := range slices.Sorted(maps.Keys(args)) {
		if args[name] != nil {
			cmd.Env = append(cmd.Env, "TOOL_ARG_"+strings.ToUpper(name)+"="+toolValueText(args[name]))
		}
	}
	cmd.Stdin = bytes.NewReader(stdin)
	configureCommandCancellation(cmd)
	cmd.WaitDelay = 100 * time.Millisecond
	var output commandOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	ran := customRun{err: cmd.Run(), total: output.total}
	if cmd.ProcessState != nil {
		if code := cmd.ProcessState.ExitCode(); code >= 0 {
			ran.exitCode = intPtr(code)
		}
		ran.signal = commandSignal(cmd.ProcessState)
	}
	ran.truncated = output.total > int64(len(output.prefix))
	ran.output = commandText(output.prefix, ran.truncated)
	return ran
}

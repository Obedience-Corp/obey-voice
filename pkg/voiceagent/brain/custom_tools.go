package brain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/skills"
)

// Where a tool in a listing came from. A tool from the tools folder gives the
// path of its file instead.
const (
	ToolSourceBuiltin = "built-in"
	ToolSourceProduct = "product"
)

// ToolInfo describes one tool for a listing.
type ToolInfo struct {
	Name        string
	Description string
	Source      string
	Args        config.Args
}

// ToolProblem is a custom tool that was not loaded, and why.
type ToolProblem struct {
	// Source is the file, or "product tool <name>".
	Source string
	Reason string
}

// customTool is a tool a product or a user added.
type customTool struct {
	name        string
	description string
	args        config.Args
	source      string
	// timeout is the tool's own limit; zero uses the session's.
	timeout time.Duration
	def     api.Tool
	// check replaces args.Validate for a tool whose schema Args cannot
	// hold, such as an MCP server's.
	check func(args map[string]any) error
	// run carries out a call whose arguments have been checked.
	run func(ctx context.Context, workDir string, args map[string]any) customRun
}

// customRun is what one run of a custom tool produced.
type customRun struct {
	output string
	// total counts every byte produced, kept or not.
	total     int64
	truncated bool
	err       error
	exitCode  *int
	signal    string
}

// CustomTools is the tools a product and its user added to the built-in
// ones, in the order they are offered: the product's sorted by name, then the
// folder's sorted by name, then each MCP server's, by server and tool name.
// It is loaded once, at start, because the tool list is part of the prompt
// Ollama caches.
type CustomTools struct {
	dir      string
	mcpFile  string
	tools    []*customTool
	problems []ToolProblem
	taken    map[string]string
}

// ManyCustomTools is the number of custom tools past which a small local
// model is likely to choose among them badly. Past it the assistant warns
// and still offers them all.
const ManyCustomTools = 20

// CustomToolsFor loads the running product's tools, its install's tools
// folder, and the tools of the servers in its mcp.json. The servers are
// started the first time and stay running for the process.
func CustomToolsFor() *CustomTools {
	c := LoadCustomTools(config.CurrentProduct().Tools, config.ToolsDir())
	c.addMCP(config.MCPFile())
	return c
}

// addMCP starts the servers in the file at path, once per process, and adds
// their tools.
func (c *CustomTools) addMCP(path string) {
	c.mcpFile = path
	pool := mcpPoolFor(path)
	pool.start()
	c.problems = append(c.problems, pool.problems...)
	for _, tool := range pool.tools() {
		c.add(tool, tool.source)
	}
}

// LoadCustomTools reads a product's tools and the YAML files in dir. A tool
// that cannot be used is left out and reported; loading never fails. A tool
// may not take the name of a built-in tool or of a tool loaded before it.
func LoadCustomTools(product []config.Tool, dir string) *CustomTools {
	c := &CustomTools{dir: dir, taken: map[string]string{}}
	add := func(tool *customTool, source string) {
		tool.def = toolDefinition(tool.name, tool.description, tool.args)
		c.add(tool, source)
	}

	sorted := slices.Clone(product)
	slices.SortStableFunc(sorted, func(a, b config.Tool) int { return strings.Compare(a.Name, b.Name) })
	for _, tool := range sorted {
		source := "product tool " + tool.Name
		if err := tool.Check(); err != nil {
			c.problems = append(c.problems, ToolProblem{Source: source, Reason: err.Error()})
			continue
		}
		if tool.Run == nil {
			c.problems = append(c.problems, ToolProblem{Source: source, Reason: "it has no Run function"})
			continue
		}
		add(productTool(tool), source)
	}

	fromFolder, problems := loadToolsFolder(dir)
	c.problems = append(c.problems, problems...)
	first := len(c.tools)
	for _, tool := range fromFolder {
		add(tool, tool.source)
	}
	slices.SortStableFunc(c.tools[first:], func(a, b *customTool) int { return strings.Compare(a.name, b.name) })
	return c
}

// add offers tool unless its name is taken by a built-in tool or one added
// before it.
func (c *CustomTools) add(tool *customTool, source string) {
	if _, builtin := builtinTools[tool.name]; builtin {
		c.problems = append(c.problems, ToolProblem{Source: source, Reason: fmt.Sprintf("%s is the name of a built-in tool", tool.name)})
		return
	}
	if earlier, ok := c.taken[tool.name]; ok {
		c.problems = append(c.problems, ToolProblem{Source: source, Reason: fmt.Sprintf("%s is already the name of a tool from %s", tool.name, earlier)})
		return
	}
	c.taken[tool.name] = source
	c.tools = append(c.tools, tool)
}

// MCPFile is the mcp.json that was read, or "" when none was.
func (c *CustomTools) MCPFile() string {
	if c == nil {
		return ""
	}
	return c.mcpFile
}

// TooMany says, past ManyCustomTools, that a local model may choose among
// the custom tools badly. It is "" otherwise.
func (c *CustomTools) TooMany() string {
	if c == nil || len(c.tools) <= ManyCustomTools {
		return ""
	}
	return fmt.Sprintf("%d custom tools are offered; past %d a small local model may choose among them badly. Leave some out with a server's \"tools\" list in mcp.json, or remove ones you do not use", len(c.tools), ManyCustomTools)
}

// Dir is the tools folder that was read.
func (c *CustomTools) Dir() string {
	if c == nil {
		return ""
	}
	return c.dir
}

// Tools lists the loaded tools in the order they are offered.
func (c *CustomTools) Tools() []ToolInfo {
	if c == nil {
		return nil
	}
	out := make([]ToolInfo, 0, len(c.tools))
	for _, tool := range c.tools {
		out = append(out, ToolInfo{Name: tool.name, Description: tool.description, Source: tool.source, Args: tool.args})
	}
	return out
}

// Problems lists what was not loaded, and why.
func (c *CustomTools) Problems() []ToolProblem {
	if c == nil {
		return nil
	}
	return slices.Clone(c.problems)
}

// Run calls one custom tool outside a conversation, the way a turn would.
// The text is what the model would read; err is set when the call failed.
func (c *CustomTools) Run(ctx context.Context, workDir, name string, args map[string]any, timeout time.Duration) (string, error) {
	tool := c.lookup(name)
	if tool == nil {
		return "", fmt.Errorf("no custom tool is named %q", name)
	}
	text, outcome := tool.call(ctx, workDir, args, timeout)
	if outcome.Status != events.ToolOutcomeSucceeded {
		return text, errors.New(strings.TrimPrefix(text, "error: "))
	}
	return text, nil
}

// BuiltinToolInfo lists the tools the engine has of its own, whether or not
// the current settings offer each.
func BuiltinToolInfo() []ToolInfo {
	// A catalog with one entry brings read_skill into the list.
	tools := voiceAssistantTools(make([]skills.Skill, 1))
	tools = append(tools, viewImageTool(), generateImageTool(), jobControlTool(), timerTool(), todoTool(), recordMeetingTool(), playAudioTool())
	tools = append(tools, delegationTools()...)
	out := make([]ToolInfo, 0, len(tools))
	for _, tool := range tools {
		out = append(out, ToolInfo{Name: tool.Function.Name, Description: tool.Function.Description, Source: ToolSourceBuiltin})
	}
	return out
}

func (c *CustomTools) lookup(name string) *customTool {
	if c == nil {
		return nil
	}
	for _, tool := range c.tools {
		if tool.name == name {
			return tool
		}
	}
	return nil
}

// definitions is the schemas offered to the model, in order.
func (c *CustomTools) definitions() api.Tools {
	if c == nil {
		return nil
	}
	out := make(api.Tools, 0, len(c.tools))
	for _, tool := range c.tools {
		out = append(out, tool.def)
	}
	return out
}

func (c *CustomTools) names() []string {
	if c == nil {
		return nil
	}
	out := make([]string, 0, len(c.tools))
	for _, tool := range c.tools {
		out = append(out, tool.name)
	}
	return out
}

// without is the calls of a round other than custom tools. A custom call is
// work done in the turn: it hands the turn to no worker, and it neither
// withdraws a later hand-off nor makes the next round one.
func (c *CustomTools) without(calls []api.ToolCall) []api.ToolCall {
	if c == nil || len(c.tools) == 0 {
		return calls
	}
	out := make([]api.ToolCall, 0, len(calls))
	for _, call := range calls {
		if c.lookup(strings.TrimSpace(call.Function.Name)) == nil {
			out = append(out, call)
		}
	}
	return out
}

func toolDefinition(name, description string, args config.Args) api.Tool {
	props := map[string]api.ToolProperty{}
	var required []string
	for _, arg := range args {
		prop := api.ToolProperty{Type: api.PropertyType{arg.Kind()}, Description: arg.Description}
		for _, value := range arg.Enum {
			prop.Enum = append(prop.Enum, value)
		}
		props[arg.Name] = prop
		if arg.Required {
			required = append(required, arg.Name)
		}
	}
	return api.Tool{Type: "function", Function: api.ToolFunction{
		Name:        name,
		Description: description,
		Parameters:  api.ToolFunctionParameters{Type: "object", Required: required, Properties: orderedProps(props)},
	}}
}

// summary is the text shown beside a call: its first string argument.
func (t *customTool) summary(args map[string]any) string {
	for _, arg := range t.args {
		if text, _ := args[arg.Name].(string); text != "" {
			return text
		}
	}
	return ""
}

// call checks the arguments and runs the tool within its time limit. A
// failure is text starting "error:", like every other tool's.
func (t *customTool) call(ctx context.Context, workDir string, args map[string]any, timeout time.Duration) (string, *events.ToolOutcome) {
	args = plainToolArgs(args)
	summary := t.summary(args)
	check := t.args.Validate
	if t.check != nil {
		check = t.check
	}
	if err := check(args); err != nil {
		return "error: " + err.Error(), failedToolOutcome(summary, err.Error())
	}
	timeout = customToolTimeout(t.timeout, timeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	begun := time.Now()
	ran := t.run(ctx, workDir, args)

	output, cut := capToolText(ran.output)
	outcome := &events.ToolOutcome{
		Status:       events.ToolOutcomeSucceeded,
		ExitCode:     ran.exitCode,
		Signal:       ran.signal,
		Elapsed:      time.Since(begun),
		InputSummary: redactToolText(summary, 80),
		OutputBytes:  ran.total,
	}
	shown := strings.TrimSpace(redactToolText(output, 0))
	outcome.OutputPreview = toolResultPreview(shown)
	outcome.Truncated = cut || ran.truncated || strings.Contains(shown, "\n") || utf8.RuneCountInString(shown) > 240
	if cut || ran.truncated {
		output += "\n... (truncated)"
	}
	if ran.err == nil {
		if strings.TrimSpace(output) == "" {
			output = "(no output)"
		}
		return output, outcome
	}
	outcome.Status = events.ToolOutcomeFailed
	outcome.Reason = redactToolText(ran.err.Error(), 240)
	switch ctx.Err() {
	case context.DeadlineExceeded:
		outcome.Status = events.ToolOutcomeTimedOut
		outcome.Reason = fmt.Sprintf("timed out after %s", timeout)
	case context.Canceled:
		outcome.Status = events.ToolOutcomeCanceled
		outcome.Reason = "canceled"
	}
	result := "error: " + outcome.Reason
	if strings.TrimSpace(output) != "" {
		result += "\n" + output
	}
	return result, outcome
}

// customToolTimeout is how long one call may take: the tool's own limit when
// it has one, else the session's, and never more than run_command may have.
func customToolTimeout(own, session time.Duration) time.Duration {
	if own > 0 {
		session = own
	}
	return clampCommandTimeout(session)
}

// plainToolArgs is args with every number a float64, which is how JSON
// decodes one and what a tool is promised.
func plainToolArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for name, value := range args {
		switch v := value.(type) {
		case int:
			value = float64(v)
		case int64:
			value = float64(v)
		case float32:
			value = float64(v)
		case json.Number:
			if number, err := v.Float64(); err == nil {
				value = number
			}
		}
		out[name] = value
	}
	return out
}

// capToolText keeps the first 16 KiB of a result, cut between characters.
func capToolText(text string) (string, bool) {
	if len(text) <= commandOutputLimit {
		return text, false
	}
	return commandText([]byte(text[:commandOutputLimit]), true), true
}

// productTool wraps a product's Go function. The function is given ctx to
// stop on; one that ignores it is left behind when the call runs out of time.
func productTool(tool config.Tool) *customTool {
	return &customTool{
		name:        tool.Name,
		description: strings.TrimSpace(tool.Description),
		args:        tool.Args,
		source:      ToolSourceProduct,
		timeout:     tool.Timeout,
		run: func(ctx context.Context, _ string, args map[string]any) customRun {
			done := make(chan customRun, 1)
			go func() {
				defer func() {
					if r := recover(); r != nil {
						done <- customRun{err: fmt.Errorf("the tool panicked: %v", r)}
					}
				}()
				text, err := tool.Run(ctx, maps.Clone(args))
				done <- customRun{output: text, total: int64(len(text)), err: err}
			}()
			select {
			case ran := <-done:
				return ran
			case <-ctx.Done():
				return customRun{err: ctx.Err()}
			}
		},
	}
}

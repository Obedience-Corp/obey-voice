package brain

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/imagegen"
	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/delegation"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/internal/toolstub"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/skills"
)

// toolLimitAnswerInstruction asks a job that has used its request budget to
// answer. It is a transient instruction, never a fabricated assistant response.
const toolLimitAnswerInstruction = "The request limit for this job has been reached. No more tools are available. Answer the user's request now using the results already collected. State what was completed, what failed or remains unverified, and any concrete blocker. Do not claim unfinished work succeeded, promise to answer later, or describe tool-loop reasoning."

// skillBodyMaxBytes caps read_skill output (same budget as read_file).
const skillBodyMaxBytes = 32 * 1024

// defaultToolCommandTimeout bounds one shell command when no provider config
// is available (for example, in a direct unit-test tool session).
const defaultToolCommandTimeout = 30 * time.Second

// toolSession holds the skill catalog and UI hooks for one Think* turn.
// Skills add instructions; they never remove tools. The global
// voice_tools_enabled / remote_tools_enabled gates remain the authority for
// whether tools are available at all.
type toolSession struct {
	imageDelivery bool
	budget        *WorkerBudget
	limitErr      error
	delegation    *delegation.Runtime
	// inline is set for a persona that works in the conversation: it may
	// list and cancel delegations but not start one.
	inline      bool
	catalog     []skills.Skill
	workerTiers *WorkerTierAvailability
	// routerPolicy selects live route_only vs legacy full tools. Workers use legacy.
	routerPolicy RouterToolsPolicy
	// singleCall answers chat in the route_only routing request itself.
	singleCall bool
	// commandTimeout bounds each run_command call in this session.
	commandTimeout time.Duration
	// boundary fences file and shell tools to the worker's campaign root.
	boundary Boundary
	// viewImage runs view_image for the persona answering and reports
	// whether the picture was recorded; nil where the tool is not offered.
	viewImage func(context.Context, string) (string, bool, toolEnd)
	// viewed is set once a view_image call of this turn recorded a picture.
	viewed bool
	// imageGen runs generate_image; nil where no picture maker is configured.
	imageGen imagegen.Generator
	// pictures are what generate_image made this turn, which the reply
	// must show.
	pictures []madePicture
	// jobControl offers job_control. The stream loop handles the call; it
	// never runs here.
	jobControl bool
	// timer offers timer, handled by the stream loop like jobControl.
	timer bool
	// todos runs todo; nil where the tool is not offered.
	todos TodoList
	// Optional UI hooks (from StreamOptions).
	onStart func(ToolCall)
	onEnd   func(ToolResult)
	// callSeq synthesizes ids per tool name for models that send none.
	callSeq map[string]int
	// hookIDs contains ids already exposed through the UI hooks. Provider call
	// ids are allowed to repeat across malformed/retried tool calls, while hook
	// ids must remain unique so folding cannot merge distinct invocations.
	hookIDs map[string]struct{}
}

// nextCallID returns the next synthesized id for name ("read_file#2").
func (s *toolSession) nextCallID(name string) string {
	if s.callSeq == nil {
		s.callSeq = make(map[string]int)
	}
	for {
		s.callSeq[name]++
		candidate := fmt.Sprintf("%s#%d", name, s.callSeq[name])
		if s.reserveHookID(candidate) {
			return candidate
		}
	}
}

func (s *toolSession) reserveHookID(candidate string) bool {
	if s.hookIDs == nil {
		s.hookIDs = make(map[string]struct{})
	}
	if _, exists := s.hookIDs[candidate]; exists {
		return false
	}
	s.hookIDs[candidate] = struct{}{}
	return true
}

func (s *toolSession) uniqueProviderHookID(name, raw string) string {
	base := strings.TrimSpace(raw)
	if base == "" {
		return s.nextCallID(name)
	}
	if s.reserveHookID(base) {
		return base
	}
	for suffix := 2; ; suffix++ {
		candidate := fmt.Sprintf("%s#%d", base, suffix)
		if s.reserveHookID(candidate) {
			return candidate
		}
	}
}

// describe builds the hook payload for one call, synthesizing an id when the
// model did not send one.
func (s *toolSession) describe(name, summary, id string) ToolCall {
	id = s.uniqueProviderHookID(name, id)
	return ToolCall{ID: id, Name: name, Kind: KindFor(name), Summary: redactToolText(summary, 80)}
}

// tools returns every enabled tool definition for the next model request.
// Agent Skills allowed-tools metadata is intentionally not a runtime filter:
// local Ollama should behave like a general harness and may load more than one
// relevant skill without losing capabilities on the legacy worker path.
func (s *toolSession) tools() api.Tools {
	tools := routerToolsForSession(s.routerPolicy, s.catalog, s.workerTiers, s.singleCall)
	if s.viewImage != nil && s.routerPolicy != RouterToolsRouteOnly {
		tools = append(tools, viewImageTool())
	}
	if s.imageGen != nil && s.routerPolicy != RouterToolsRouteOnly {
		tools = append(tools, generateImageTool())
	}
	if s.jobControl && s.routerPolicy != RouterToolsRouteOnly {
		tools = append(tools, jobControlTool())
	}
	if s.timer && s.routerPolicy != RouterToolsRouteOnly {
		tools = append(tools, timerTool())
	}
	if s.todos != nil && s.routerPolicy != RouterToolsRouteOnly {
		tools = append(tools, todoTool())
	}
	if s.delegation != nil && !(s.routerPolicy == RouterToolsRouteOnly && s.workerTiers != nil) {
		for _, tool := range delegationTools() {
			if !s.inline || tool.Function.Name != "agent_delegate" {
				tools = append(tools, tool)
			}
		}
	}
	if s.budget != nil {
		filtered := tools[:0]
		for _, tool := range tools {
			if s.budget.AllowTool(tool.Function.Name) == nil {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}
	return tools
}

// execute runs a tool call. read_skill returns instructions without changing
// the tools available on subsequent model requests.
// onEnd always runs (via defer) so a slow or failed tool cannot leave the TUI
// stuck on "🔧 tool..." without a finish event.
func (s *toolSession) execute(ctx context.Context, workDir string, call api.ToolCall) (result string) {
	name := call.Function.Name
	if (name == "agent_delegate" || name == "agent_cancel" || name == "agent_delegations") && s.routerPolicy == RouterToolsRouteOnly && s.workerTiers != nil {
		return "error: delegation is unavailable on the tiered live router"
	}
	if name == "agent_delegate" && s.inline {
		return "error: this persona works in the conversation and starts no delegations; do the work here"
	}
	if err := s.budget.AllowTool(name); err != nil {
		s.limitErr = err
		return "error: " + err.Error()
	}
	started := s.describe(name, toolArgSummary(call), call.ID)
	if err := s.budget.AcquireTool(ctx); err != nil {
		s.limitErr = err
		return "error: " + err.Error()
	}
	if s.onStart != nil {
		s.onStart(started)
	}
	begun := time.Now()
	var observed *events.ToolOutcome
	defer func() {
		elapsed := time.Since(begun)
		preview, errText := toolResultPreview(result), toolResultError(result)
		if observed != nil {
			observed.Elapsed = elapsed
			preview = observed.OutputPreview
			errText = ""
			if observed.Status == events.ToolOutcomeFailed || observed.Status == events.ToolOutcomeTimedOut || observed.Status == events.ToolOutcomeCanceled {
				errText = "error: " + observed.Reason
			}
		}
		if s.onEnd != nil {
			s.onEnd(ToolResult{
				ToolCall: started,
				Preview:  preview,
				Err:      errText,
				Elapsed:  elapsed,
				Outcome:  observed,
			})
		}
	}()
	if answer := toolstub.From(ctx); answer != nil {
		return answer(name, call.Function.Arguments.ToMap())
	}
	if name == "agent_delegate" || name == "agent_cancel" || name == "agent_delegations" {
		return s.executeDelegation(call)
	}
	if name == "read_skill" {
		text, end := toolReadSkill(s.catalog, call.Function.Arguments.ToMap())
		observed = end.outcome(call, text)
		return text
	}
	if s.routerPolicy == RouterToolsRouteOnly && name != "route" {
		observed = failedToolOutcome(started.Summary, fmt.Sprintf("tool %q is not available on the live router", name))
		return fmt.Sprintf("error: tool %q is not available on the live router", name)
	}
	if err := s.boundary.check(workDir, call); err != nil {
		observed = failedToolOutcome(started.Summary, err.Error())
		return "error: " + err.Error()
	}
	switch name {
	case viewImageToolName:
		if s.viewImage == nil {
			observed = failedToolOutcome(started.Summary, "view_image is not available in this turn")
			return "error: view_image is not available in this turn"
		}
		text, recorded, end := s.viewImage(ctx, toolCallArg(call, "path"))
		s.viewed = s.viewed || recorded
		observed = end.outcome(call, text)
		return text
	case generateImageToolName:
		if s.imageGen == nil {
			observed = failedToolOutcome(started.Summary, "generate_image is not available in this turn")
			return "error: generate_image is not available in this turn"
		}
		text, picture, end := generateImage(ctx, s.imageGen, workDir, call.Function.Arguments.ToMap())
		if picture.path != "" {
			s.pictures = append(s.pictures, picture)
		}
		observed = end.outcome(call, text)
		return text
	case todoToolName:
		if s.todos == nil {
			observed = failedToolOutcome(started.Summary, "todo is not available in this turn")
			return "error: todo is not available in this turn"
		}
		text, err := runTodo(s.todos, call.Function.Arguments.ToMap())
		if err != nil {
			observed = failedToolOutcome(started.Summary, err.Error())
			return "error: " + err.Error()
		}
		return text
	case "read_file":
		text, end := toolReadFileFor(workDir, call.Function.Arguments.ToMap(), s.viewImage != nil)
		observed = end.outcome(call, text)
		return text
	}
	if s.imageDelivery && name == "write_file" {
		if err := checkImageWrite(call); err != nil {
			observed = failedToolOutcome(started.Summary, err.Error())
			return "error: " + err.Error()
		}
	}
	result, observed = executeToolWithOutcome(ctx, workDir, call, s.catalog, s.commandTimeout)
	return result
}

// toolArgSummary is a short, non-sensitive description of tool arguments.
func toolArgSummary(call api.ToolCall) string {
	args := call.Function.Arguments.ToMap()
	switch call.Function.Name {
	case "list_files", "read_file", "write_file", viewImageToolName:
		if p, _ := args["path"].(string); p != "" {
			return p
		}
	case "run_command":
		if c, _ := args["command"].(string); c != "" {
			return redactToolText(c, 80)
		}
	case "web_search":
		if q, _ := args["query"].(string); q != "" {
			return q
		}
	case generateImageToolName:
		if p, _ := args["prompt"].(string); p != "" {
			return p
		}
	case todoToolName:
		action, _ := args["action"].(string)
		text, _ := args["text"].(string)
		item, _ := todoItemArg(args["item"])
		return strings.TrimSpace(action + " " + text + item)
	case "fetch_url":
		if u, _ := args["url"].(string); u != "" {
			return u
		}
	case "read_skill":
		if n, _ := args["name"].(string); n != "" {
			return n
		}
	case "route":
		if k, _ := args["kind"].(string); k != "" {
			return k
		}
	}
	return ""
}

// toolResultError returns the leading "error: …" line when a tool result is an
// error, and "" otherwise. Tool handlers report failure in the result string,
// so this is the only place the distinction exists.
func toolResultError(result string) string {
	result = strings.TrimSpace(result)
	if !strings.HasPrefix(result, "error:") {
		return ""
	}
	if i := strings.IndexByte(result, '\n'); i >= 0 {
		result = result[:i]
	}
	return strings.TrimSpace(result)
}

func toolResultPreview(result string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		return "(empty)"
	}
	// One line, short.
	if i := strings.IndexByte(result, '\n'); i >= 0 {
		result = result[:i] + "…"
	}
	return skills.TruncateRunes(redactToolText(result, 240), 240)
}

var sensitiveToolText = regexp.MustCompile(`(?i)\b(password|passwd|secret|token|api[_-]?key)(["']?\s*[:=]\s*|\s+)("[^"]*"|'[^']*'|[^\s,;&}]+)`)
var toolAuthorization = regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?(?:bearer|basic)\s+)[^\s"',;}]+`)

// redactToolText bounds user-visible diagnostics and removes common
// key/value credentials. Tool output is still arbitrary provider data; this
// is a bounded best-effort redaction, not a secret-free guarantee.
func redactToolText(text string, maxRunes int) string {
	text = sensitiveToolText.ReplaceAllString(text, `$1$2[redacted]`)
	text = toolAuthorization.ReplaceAllString(text, `$1[redacted]`)
	return skills.TruncateRunes(text, maxRunes)
}

func failedToolOutcome(input, reason string) *events.ToolOutcome {
	return &events.ToolOutcome{Status: events.ToolOutcomeFailed, InputSummary: redactToolText(input, 80), Reason: redactToolText(reason, 0)}
}

// toolEnd is what a tool the host runs itself observed, apart from the text
// the model reads.
type toolEnd struct {
	status     events.ToolOutcomeStatus
	reason     string
	httpStatus int
	// truncated means the tool cut the content it returned.
	truncated bool
}

func toolSucceeded() toolEnd { return toolEnd{status: events.ToolOutcomeSucceeded} }

func toolFailed(reason string) toolEnd {
	return toolEnd{status: events.ToolOutcomeFailed, reason: reason}
}

// failWith is the model-facing "error: reason" text and its failed end.
func failWith(reason string) (string, toolEnd) { return "error: " + reason, toolFailed(reason) }

// outcome is call's terminal outcome: result's preview, and a one-line,
// redacted reason so the hooks' "error: reason" is the leading error line of
// the text.
func (e toolEnd) outcome(call api.ToolCall, result string) *events.ToolOutcome {
	// Redact before cutting to one line: a quoted secret can span lines.
	reason := strings.TrimSpace(redactToolText(e.reason, 0))
	if i := strings.IndexByte(reason, '\n'); i >= 0 {
		reason = strings.TrimSpace(reason[:i])
	}
	shown := strings.TrimSpace(redactToolText(result, 0))
	out := &events.ToolOutcome{
		Status:        e.status,
		Reason:        skills.TruncateRunes(reason, 240),
		InputSummary:  redactToolText(toolArgSummary(call), 80),
		OutputPreview: toolResultPreview(result),
		OutputBytes:   int64(len(result)),
		Truncated:     e.truncated || strings.Contains(shown, "\n") || utf8.RuneCountInString(shown) > 240,
	}
	if e.httpStatus != 0 {
		out.HTTPStatus = intPtr(e.httpStatus)
	}
	return out
}

// orderedProps builds a tool schema whose properties always serialize in the
// same order. Ollama renders the tool JSON at the front of the prompt, and
// api.ToolPropertiesMap keeps insertion order, so feeding it from a Go map
// shuffled the schema on every request. On qwen3.8 that turned every turn
// into a cold prompt (~5 s to first token) because the prefix no longer
// matched the cached one.
func orderedProps(fields map[string]api.ToolProperty) *api.ToolPropertiesMap {
	m := api.NewToolPropertiesMap()
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		m.Set(k, fields[k])
	}
	return m
}

// voiceAssistantTools returns the tool definitions for the Ollama agent.
// When catalog is non-empty, read_skill is included so the model can load a
// skill body on demand (progressive disclosure).
func voiceAssistantTools(catalog []skills.Skill) api.Tools {
	props := orderedProps

	tools := api.Tools{
		{
			Type: "function",
			Function: api.ToolFunction{
				Name:        "list_files",
				Description: "List files and directories at a given path. Returns names with / suffix for directories.",
				Parameters: api.ToolFunctionParameters{
					Type:     "object",
					Required: []string{"path"},
					Properties: props(map[string]api.ToolProperty{
						"path": {
							Type:        api.PropertyType{"string"},
							Description: "Directory path to list. Use '.' for current directory.",
						},
					}),
				},
			},
		},
		{
			Type: "function",
			Function: api.ToolFunction{
				Name:        "read_file",
				Description: "Read the contents of a file. Returns the file text.",
				Parameters: api.ToolFunctionParameters{
					Type:     "object",
					Required: []string{"path"},
					Properties: props(map[string]api.ToolProperty{
						"path": {
							Type:        api.PropertyType{"string"},
							Description: "File path to read.",
						},
					}),
				},
			},
		},
		{
			Type: "function",
			Function: api.ToolFunction{
				Name:        "write_file",
				Description: "Write content to a file. Creates the file if it doesn't exist, overwrites if it does.",
				Parameters: api.ToolFunctionParameters{
					Type:     "object",
					Required: []string{"path", "content"},
					Properties: props(map[string]api.ToolProperty{
						"path": {
							Type:        api.PropertyType{"string"},
							Description: "File path to write.",
						},
						"content": {
							Type:        api.PropertyType{"string"},
							Description: "Content to write to the file.",
						},
					}),
				},
			},
		},
		{
			Type: "function",
			Function: api.ToolFunction{
				Name:        "run_command",
				Description: "Execute a shell command and return stdout and stderr. Runs in the user's working directory.",
				Parameters: api.ToolFunctionParameters{
					Type:     "object",
					Required: []string{"command"},
					Properties: props(map[string]api.ToolProperty{
						"command": {
							Type:        api.PropertyType{"string"},
							Description: "Shell command to execute.",
						},
					}),
				},
			},
		},
		{
			Type: "function",
			Function: api.ToolFunction{
				Name:        "web_search",
				Description: "Search the public web and return result titles, URLs, and snippets. Use this for current information instead of inventing a shell search command.",
				Parameters: api.ToolFunctionParameters{
					Type:     "object",
					Required: []string{"query"},
					Properties: props(map[string]api.ToolProperty{
						"query": {
							Type:        api.PropertyType{"string"},
							Description: "Search query.",
						},
					}),
				},
			},
		},
		{
			Type: "function",
			Function: api.ToolFunction{
				Name:        "fetch_url",
				Description: "Fetch an HTTP or HTTPS web page and return readable text. Use it to inspect a URL returned by web_search.",
				Parameters: api.ToolFunctionParameters{
					Type:     "object",
					Required: []string{"url"},
					Properties: props(map[string]api.ToolProperty{
						"url": {
							Type:        api.PropertyType{"string"},
							Description: "Absolute HTTP or HTTPS URL to read.",
						},
					}),
				},
			},
		},
	}

	if len(catalog) > 0 {
		tools = append(tools, api.Tool{
			Type: "function",
			Function: api.ToolFunction{
				Name:        "read_skill",
				Description: "Load the full instructions for a named Agent Skill when semantic routing did not already activate a relevant skill, or when the user explicitly requests one. You may load multiple relevant skills, and all tools remain available. Bundled scripts live under the returned skill directory.",
				Parameters: api.ToolFunctionParameters{
					Type:     "object",
					Required: []string{"name"},
					Properties: props(map[string]api.ToolProperty{
						"name": {
							Type:        api.PropertyType{"string"},
							Description: "Skill name as advertised in the Available skills list.",
						},
					}),
				},
			},
		})
	}
	return tools
}

// liveRouterTools returns the constrained route tool for the conversational model.
func liveRouterTools(availability ...*WorkerTierAvailability) api.Tools {
	var tiers *WorkerTierAvailability
	if len(availability) > 0 {
		tiers = availability[0]
	}
	description := "Classify this user turn. Use spawn only when fulfilling the request requires external actions: search the web, look something up, read or write files, run commands, or build. Use chat for conversation, advice, brainstorming, drafting an answer, and preferences or follow-up questions that can be answered from context. A request to suggest or describe a persona does not by itself require files or commands. Spawn starts a worker that has those tools. Use narrate for long reading. Otherwise chat."
	if tiers != nil {
		description = "Classify this user turn using this effort rubric: simple for one bounded action, medium for a few dependent steps, complex for broad or multi-stage work. Choose the effort tier that fits the request; the host will reject unavailable tiers and never substitute another tier. Use spawn only for work requiring external actions such as searches, files, or commands. Use chat for conversation, advice, brainstorming, drafting an answer, and preferences or follow-up questions answerable from context. A request to suggest or describe a persona does not by itself require files or commands. Use narrate for long reading."
	}
	if tiers == nil || tiers.Simple || tiers.Medium || tiers.Complex {
		description += " To show or attach a new picture, choose spawn. Discussing pictures or answering questions about an attached image uses chat."
	}
	return routeTool(tiers, description)
}

func routeTool(tiers *WorkerTierAvailability, description string) api.Tools {
	required := []string{"kind"}
	properties := map[string]api.ToolProperty{
		"kind":   {Type: api.PropertyType{"string"}, Description: "One of: chat, spawn, narrate.", Enum: []any{"chat", "spawn", "narrate"}},
		"source": {Type: api.PropertyType{"string"}, Description: "Optional URL or file path when kind is narrate."},
		"goal":   {Type: api.PropertyType{"string"}, Description: "When kind is spawn: the worker's task, written as an instruction to it. It also sees the user's words."},
	}
	if tiers != nil {
		required = append(required, "tier")
		properties["tier"] = api.ToolProperty{Type: api.PropertyType{"string"}, Description: fmt.Sprintf("Required effort tier. Availability now: simple=%t, medium=%t, complex=%t.", tiers.Simple, tiers.Medium, tiers.Complex), Enum: []any{"simple", "medium", "complex"}}
		properties["reason_code"] = api.ToolProperty{Type: api.PropertyType{"string"}, Description: "Optional reason for the selected tier.", Enum: []any{"bounded_action", "dependent_steps", "broad_scope", "explicit_request"}}
	}
	return api.Tools{
		{
			Type: "function",
			Function: api.ToolFunction{
				Name:        "route",
				Description: description,
				Parameters: api.ToolFunctionParameters{
					Type:       "object",
					Required:   required,
					Properties: orderedProps(properties),
				},
			},
		},
	}
}

// ParseRouteKind normalizes a route tool kind. Invalid values fall through to chat.
func ParseRouteKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "spawn", "narrate":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "chat"
	}
}

// executeTool runs a tool call and returns the result as a string.
// catalog is used by read_skill; other tools ignore it.
// Prefer toolSession.execute so skill activation and policy are tracked.
func executeTool(ctx context.Context, workDir string, call api.ToolCall, catalog []skills.Skill) string {
	return executeToolWithTimeout(ctx, workDir, call, catalog, 0)
}

func executeToolWithTimeout(ctx context.Context, workDir string, call api.ToolCall, catalog []skills.Skill, commandTimeout time.Duration) string {
	result, _ := executeToolWithOutcome(ctx, workDir, call, catalog, commandTimeout)
	return result
}

func executeToolWithOutcome(ctx context.Context, workDir string, call api.ToolCall, catalog []skills.Skill, commandTimeout time.Duration) (string, *events.ToolOutcome) {
	args := call.Function.Arguments.ToMap()

	var result string
	var end toolEnd
	switch call.Function.Name {
	case "list_files":
		result, end = toolListFiles(workDir, args)
	case "read_file":
		result, end = toolReadFile(workDir, args)
	case "write_file":
		result, end = toolWriteFile(workDir, args)
	case "run_command":
		return toolRunCommandWithTimeoutOutcome(ctx, workDir, args, commandTimeout)
	case "web_search":
		result, end = toolWebSearch(ctx, args)
	case "fetch_url":
		result, end = toolFetchURL(ctx, args)
	case "read_skill":
		result, end = toolReadSkill(catalog, args)
	case "route":
		result := toolRoute(args)
		return result, &events.ToolOutcome{
			Status:        events.ToolOutcomeSucceeded,
			InputSummary:  toolArgSummary(call),
			OutputPreview: toolResultPreview(result),
		}
	default:
		return fmt.Sprintf("unknown tool: %s", call.Function.Name), nil
	}
	return result, end.outcome(call, result)
}

// toolReadSkill returns the capped skill body and skill directory for scripts.
func toolReadSkill(catalog []skills.Skill, args map[string]any) (string, toolEnd) {
	name, _ := args["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return failWith("name is required")
	}
	for _, s := range catalog {
		if s.Name != name {
			continue
		}
		body := s.Body
		if len(body) > skillBodyMaxBytes {
			body = body[:skillBodyMaxBytes] + "\n... (truncated)"
			end := toolSucceeded()
			end.truncated = true
			return fmt.Sprintf("Skill %q (directory: %s)\n\n%s", s.Name, s.Dir, body), end
		}
		return fmt.Sprintf("Skill %q (directory: %s)\n\n%s", s.Name, s.Dir, body), toolSucceeded()
	}
	return failWith(fmt.Sprintf("unknown skill %q", name))
}

func toolRoute(args map[string]any) string {
	kind, _ := args["kind"].(string)
	kind = ParseRouteKind(kind)
	resp, err := json.Marshal(map[string]string{"route": kind})
	if err != nil {
		return `{"route":"chat"}`
	}
	return string(resp)
}

func resolvePath(workDir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(workDir, path)
}

func toolListFiles(workDir string, args map[string]any) (string, toolEnd) {
	path, _ := args["path"].(string)
	if path == "" {
		path = "."
	}
	resolved := resolvePath(workDir, path)

	entries, err := os.ReadDir(resolved)
	if err != nil {
		return failWith(err.Error())
	}

	var names []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	return strings.Join(names, "\n"), toolSucceeded()
}

func toolReadFile(workDir string, args map[string]any) (string, toolEnd) {
	return toolReadFileFor(workDir, args, false)
}

// toolReadFileFor reads a text file. An image file is described, not
// returned; viewable says whether view_image can show it instead.
func toolReadFileFor(workDir string, args map[string]any, viewable bool) (string, toolEnd) {
	path, _ := args["path"].(string)
	if path == "" {
		return failWith("path is required")
	}
	resolved := resolvePath(workDir, path)

	data, err := os.ReadFile(resolved)
	if err != nil {
		return failWith(err.Error())
	}
	if note := imageFileNote(path, data, viewable); note != "" {
		return note, toolSucceeded()
	}

	// Limit output to prevent context overflow.
	const maxBytes = 32 * 1024
	if len(data) > maxBytes {
		end := toolSucceeded()
		end.truncated = true
		return string(data[:maxBytes]) + "\n... (truncated)", end
	}
	return string(data), toolSucceeded()
}

// Keep a text placeholder from overwriting a picture on an image-delivery
// turn. Ordinary file-writing tasks can still create invalid test fixtures.
func checkImageWrite(call api.ToolCall) error {
	path := toolCallArg(call, "path")
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		if _, err := chatmedia.Inspect(path, []byte(toolCallArg(call, "content"))); err != nil {
			return fmt.Errorf("write_file received text for an image file: %w. Use run_command to obtain or generate the image and put its image reference in your reply", err)
		}
	}
	return nil
}

func toolWriteFile(workDir string, args map[string]any) (string, toolEnd) {
	path, _ := args["path"].(string)
	content, _ := args["content"].(string)
	if path == "" {
		return failWith("path is required")
	}
	resolved := resolvePath(workDir, path)

	dir := filepath.Dir(resolved)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		reason := fmt.Sprintf("creating directory: %v", err)
		return "error " + reason, toolFailed(reason)
	}

	if err := os.WriteFile(resolved, []byte(content), 0o644); err != nil {
		return failWith(err.Error())
	}
	return fmt.Sprintf("wrote %d bytes to %s", len(content), path), toolSucceeded()
}

// clampCommandTimeout caps one run_command at 120s. Zero/negative fall back to
// the default 30s. Sub-second values are allowed (tests / callers with short
// bounds); user config is clamped to whole seconds in config.ClampToolCommandTimeout.
func clampCommandTimeout(timeout time.Duration) time.Duration {
	const maxTimeout = 120 * time.Second
	if timeout <= 0 {
		return defaultToolCommandTimeout
	}
	if timeout > maxTimeout {
		return maxTimeout
	}
	return timeout
}

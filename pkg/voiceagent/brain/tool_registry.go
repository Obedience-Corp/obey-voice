package brain

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/skills"
)

// builtinTool is what the host knows about one of its own tools, apart from
// the schema it offers the model.
type builtinTool struct {
	kind ToolKind
	// summary is the short text shown beside a call; nil shows none.
	summary func(args map[string]any) string
	// strict keeps the tool for a worker on a strict budget.
	strict bool
	// conversation marks a tool the host handles inside the app that spends
	// nothing and reaches nothing outside it; a persona keeps it under the
	// strict policy.
	conversation bool
	// run carries the call out. It is nil for a tool the session or the
	// stream loop handles itself.
	run func(ctx context.Context, in toolInput) (string, *events.ToolOutcome)
}

// toolInput is one call and what the session gives a tool to run it with.
type toolInput struct {
	call           api.ToolCall
	args           map[string]any
	workDir        string
	catalog        []skills.Skill
	commandTimeout time.Duration
}

// builtinTools is every tool name the host handles itself, offered on this
// turn or not. It is filled at init because the handlers read it back.
var builtinTools map[string]builtinTool

func init() {
	text := func(key string) func(map[string]any) string {
		return func(args map[string]any) string {
			value, _ := args[key].(string)
			return value
		}
	}
	// ended runs a tool that reports how it ended beside its text.
	ended := func(run func(context.Context, toolInput) (string, toolEnd)) func(context.Context, toolInput) (string, *events.ToolOutcome) {
		return func(ctx context.Context, in toolInput) (string, *events.ToolOutcome) {
			result, end := run(ctx, in)
			return result, end.outcome(in.call, result)
		}
	}
	builtinTools = map[string]builtinTool{
		"list_files": {kind: KindListDir, summary: text("path"), strict: true, run: ended(func(_ context.Context, in toolInput) (string, toolEnd) {
			return toolListFiles(in.workDir, in.args)
		})},
		"read_file": {kind: KindRead, summary: text("path"), strict: true, run: ended(func(_ context.Context, in toolInput) (string, toolEnd) {
			return toolReadFile(in.workDir, in.args)
		})},
		"write_file": {kind: KindWrite, summary: text("path"), strict: true, run: ended(func(_ context.Context, in toolInput) (string, toolEnd) {
			return toolWriteFile(in.workDir, in.args)
		})},
		"run_command": {kind: KindExecute, summary: func(args map[string]any) string {
			command, _ := args["command"].(string)
			return redactToolText(command, 80)
		}, run: func(ctx context.Context, in toolInput) (string, *events.ToolOutcome) {
			return toolRunCommandWithTimeoutOutcome(ctx, in.workDir, in.args, in.commandTimeout)
		}},
		"web_search": {kind: KindWebSearch, summary: text("query"), run: ended(func(ctx context.Context, in toolInput) (string, toolEnd) {
			return toolWebSearch(ctx, in.args)
		})},
		"fetch_url": {kind: KindWebFetch, summary: text("url"), run: ended(func(ctx context.Context, in toolInput) (string, toolEnd) {
			return toolFetchURL(ctx, in.args)
		})},
		"read_skill": {kind: KindSkill, summary: text("name"), strict: true, run: ended(func(_ context.Context, in toolInput) (string, toolEnd) {
			return toolReadSkill(in.catalog, in.args)
		})},
		"activate_skill": {kind: KindSkill},
		"route": {kind: KindRoute, summary: text("kind"), run: func(_ context.Context, in toolInput) (string, *events.ToolOutcome) {
			result := toolRoute(in.args)
			return result, &events.ToolOutcome{
				Status:        events.ToolOutcomeSucceeded,
				InputSummary:  toolArgSummary(in.call),
				OutputPreview: toolResultPreview(result),
			}
		}},
		viewImageToolName:     {kind: KindRead, summary: text("path"), conversation: true},
		generateImageToolName: {kind: KindWrite, summary: text("prompt")},
		todoToolName: {kind: KindOther, summary: func(args map[string]any) string {
			action, _ := args["action"].(string)
			text, _ := args["text"].(string)
			item, _ := todoItemArg(args["item"])
			return strings.TrimSpace(action + " " + text + item)
		}, conversation: true},
		jobControlToolName:    {kind: KindOther, conversation: true},
		timerToolName:         {kind: KindOther, conversation: true},
		recordMeetingToolName: {kind: KindOther, summary: text("title"), conversation: true},
		playAudioToolName:     {kind: KindRead, summary: text("path"), conversation: true},
		backgroundWorkTool:    {kind: KindOther, conversation: true},
		"agent_delegate":      {kind: KindTask},
		"agent_cancel":        {kind: KindTask},
		"agent_delegations":   {kind: KindTask},
	}
}

// builtinToolsFor is the built-in tools a session offers, in the order they
// are sent. The order is part of the prompt Ollama caches.
func builtinToolsFor(s *toolSession) api.Tools {
	if s.customOnly {
		return nil
	}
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
	if s.recordMeeting && s.routerPolicy != RouterToolsRouteOnly {
		tools = append(tools, recordMeetingTool())
	}
	if s.audio != nil && s.routerPolicy != RouterToolsRouteOnly {
		tools = append(tools, playAudioTool())
	}
	if s.delegation != nil && !(s.routerPolicy == RouterToolsRouteOnly && s.workerTiers != nil) {
		for _, tool := range delegationTools() {
			if !s.inline || tool.Function.Name != "agent_delegate" {
				tools = append(tools, tool)
			}
		}
	}
	return tools
}

// strictLiveTool reports whether a persona's live turn may use a tool under
// the strict policy: one of its conversation tools, or one a strict worker
// may run. Shell, network, delegation, picture making and custom tools are
// not among them.
func strictLiveTool(name string) bool {
	tool, ok := builtinTools[name]
	return ok && (tool.conversation || tool.strict)
}

// runTool carries out a call no session rule answered first. A name the
// host does not know is an error the model can read.
func runTool(ctx context.Context, in toolInput) (string, *events.ToolOutcome) {
	name := in.call.Function.Name
	if tool, ok := builtinTools[name]; ok && tool.run != nil {
		return tool.run(ctx, in)
	}
	reason := fmt.Sprintf("unknown tool: %s", name)
	return "error: " + reason, failedToolOutcome(toolArgSummary(in.call), reason)
}

// toolSurfaceNames is the tools the system prompt names on a turn that uses
// them directly. A worker's turns never offer view_image.
func toolSurfaceNames(worker bool) []string {
	var names []string
	for _, tool := range voiceAssistantTools(nil) {
		names = append(names, tool.Function.Name)
		if tool.Function.Name == "read_file" && !worker {
			names = append(names, viewImageToolName)
		}
	}
	return names
}

// nameList writes names as "a, b and c".
func nameList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

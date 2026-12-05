package brain

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// mcpTestServerEnv makes the test binary act as an MCP server on stdio, so
// the real command path is tested without any other program.
const mcpTestServerEnv = "OBEY_VOICE_TEST_MCP_SERVER"

func TestMain(m *testing.M) {
	if os.Getenv(mcpTestServerEnv) == "1" {
		_ = testMCPServer().Run(context.Background(), &mcp.StdioTransport{})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// testMCPServer has an echo tool with a nested schema, a tool that reports
// an error, a tool that reads its environment, and one with a name the model
// cannot use as is.
func testMCPServer() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "echo",
		Description: "Echo the text.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"What to say"},"options":{"type":"object","properties":{"loud":{"type":"boolean"}}}},"required":["text"]}`),
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(req.Params.Arguments, &args)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "echo: " + args.Text}, &mcp.ImageContent{MIMEType: "image/png", Data: []byte{1}}}}, nil
	})
	server.AddTool(&mcp.Tool{Name: "fail", Description: "Always fails.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "no such note"}}}, nil
		})
	server.AddTool(&mcp.Tool{Name: "env", Description: "Says MCP_TEST_TOKEN.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: os.Getenv("MCP_TEST_TOKEN")}}}, nil
		})
	server.AddTool(&mcp.Tool{Name: "notes.search", Description: "Search notes.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "found"}}}, nil
		})
	return server
}

// inMemoryConnect connects to a fresh testMCPServer each time, counting the
// connections.
func inMemoryConnect(t *testing.T, connects *int) func(context.Context) (*mcp.ClientSession, error) {
	return func(ctx context.Context) (*mcp.ClientSession, error) {
		*connects++
		serverSide, clientSide := mcp.NewInMemoryTransports()
		serverSession, err := testMCPServer().Connect(ctx, serverSide, nil)
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() { _ = serverSession.Close() })
		return mcpClient().Connect(ctx, clientSide, nil)
	}
}

func startedTestServer(t *testing.T, allow ...string) *mcpServer {
	t.Helper()
	var connects int
	s := &mcpServer{name: "notes", allow: allow, connect: inMemoryConnect(t, &connects)}
	s.start()
	if s.startErr != nil {
		t.Fatalf("start: %v", s.startErr)
	}
	t.Cleanup(s.close)
	return s
}

func toolNamed(t *testing.T, tools []*customTool, name string) *customTool {
	t.Helper()
	for _, tool := range tools {
		if tool.name == name {
			return tool
		}
	}
	t.Fatalf("no tool %s", name)
	return nil
}

func TestMCPServerToolsAreNamedAndSorted(t *testing.T) {
	s := startedTestServer(t)
	var names []string
	for _, tool := range s.tools {
		names = append(names, tool.name)
	}
	want := "notes__echo notes__env notes__fail notes__notes_search"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("tools = %s, want %s", got, want)
	}
	if len(s.listProblems) != 0 {
		t.Fatalf("problems = %v", s.listProblems)
	}
}

func TestMCPToolSchemaKeepsNestingInNameOrder(t *testing.T) {
	s := startedTestServer(t)
	data, err := json.Marshal(toolNamed(t, s.tools, "notes__echo").def)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"function","function":{"name":"notes__echo","description":"Echo the text.","parameters":{"type":"object","required":["text"],"properties":{"options":{"type":"object","properties":{"loud":{"type":"boolean"}}},"text":{"type":"string","description":"What to say"}}}}}`
	if string(data) != want {
		t.Fatalf("definition =\n%s\nwant\n%s", data, want)
	}
}

func TestMCPToolCallReturnsTextAndNamesOtherContent(t *testing.T) {
	s := startedTestServer(t)
	text, outcome := toolNamed(t, s.tools, "notes__echo").call(context.Background(), "", map[string]any{"text": "hi", "options": map[string]any{"loud": true}}, time.Minute)
	if text != "echo: hi\n[image, image/png]" {
		t.Fatalf("text = %q", text)
	}
	if outcome.Status != events.ToolOutcomeSucceeded || outcome.InputSummary != "hi" {
		t.Fatalf("outcome = %+v", outcome)
	}
}

func TestMCPToolCallChecksRequiredArguments(t *testing.T) {
	s := startedTestServer(t)
	text, outcome := toolNamed(t, s.tools, "notes__echo").call(context.Background(), "", map[string]any{}, time.Minute)
	if text != `error: argument "text" is required` || outcome.Status != events.ToolOutcomeFailed {
		t.Fatalf("text = %q, outcome = %+v", text, outcome)
	}
}

func TestMCPToolErrorReachesTheModel(t *testing.T) {
	s := startedTestServer(t)
	text, outcome := toolNamed(t, s.tools, "notes__fail").call(context.Background(), "", nil, time.Minute)
	if text != "error: the server reported an error\nno such note" || outcome.Status != events.ToolOutcomeFailed {
		t.Fatalf("text = %q, outcome = %+v", text, outcome)
	}
}

func TestMCPToolCallsTheOriginalName(t *testing.T) {
	s := startedTestServer(t)
	text, _ := toolNamed(t, s.tools, "notes__notes_search").call(context.Background(), "", nil, time.Minute)
	if text != "found" {
		t.Fatalf("text = %q", text)
	}
}

func TestMCPServerToolsListLimitsTheTools(t *testing.T) {
	s := startedTestServer(t, "echo", "missing")
	if len(s.tools) != 1 || s.tools[0].name != "notes__echo" {
		t.Fatalf("tools = %v", s.tools)
	}
	if len(s.listProblems) != 1 || s.listProblems[0].Reason != "it has no tool named missing" {
		t.Fatalf("problems = %v", s.listProblems)
	}
}

func TestMCPServerRestartsAfterItsWait(t *testing.T) {
	var connects int
	working := inMemoryConnect(t, &connects)
	failing := true
	s := &mcpServer{name: "notes", connect: func(ctx context.Context) (*mcp.ClientSession, error) {
		if failing {
			connects++
			return nil, errors.New("exec: \"notes-server\": executable file not found in $PATH")
		}
		return working(ctx)
	}}
	t.Cleanup(s.close)

	ran := s.call(context.Background(), "echo", map[string]any{"text": "a"})
	if ran.err == nil || !strings.Contains(ran.err.Error(), "stopped and did not restart") {
		t.Fatalf("first call err = %v", ran.err)
	}
	failing = false
	ran = s.call(context.Background(), "echo", map[string]any{"text": "a"})
	if ran.err == nil || !strings.Contains(ran.err.Error(), "trying again in") || connects != 1 {
		t.Fatalf("call inside the wait: err = %v, connects = %d", ran.err, connects)
	}
	if s.delay != mcpRetryFirst {
		t.Fatalf("delay = %s, want %s", s.delay, mcpRetryFirst)
	}

	s.retryAt = time.Time{}
	ran = s.call(context.Background(), "echo", map[string]any{"text": "a"})
	if ran.err != nil || ran.output != "echo: a\n[image, image/png]" || connects != 2 {
		t.Fatalf("call after the wait: %+v, connects = %d", ran, connects)
	}
	if s.delay != 0 {
		t.Fatalf("delay after a restart = %s, want 0", s.delay)
	}
}

func TestMCPRetryDelayDoublesUpToTheMax(t *testing.T) {
	s := &mcpServer{name: "notes", connect: func(context.Context) (*mcp.ClientSession, error) {
		return nil, errors.New("no")
	}}
	var delays []time.Duration
	for range 9 {
		s.retryAt = time.Time{}
		s.call(context.Background(), "echo", nil)
		delays = append(delays, s.delay)
	}
	if delays[0] != mcpRetryFirst || delays[1] != 2*mcpRetryFirst || delays[8] != mcpRetryMax {
		t.Fatalf("delays = %v", delays)
	}
}

func writeMCPFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadMCPFileReportsWhatItCannotUse(t *testing.T) {
	t.Setenv("MCP_TEST_SET", "yes")
	path := writeMCPFile(t, `{"mcpServers": {
		"remote": {"url": "https://example.com/mcp"},
		"empty": {},
		"bad name": {"command": "x"},
		"secret": {"command": "x", "env": {"TOKEN": "${MCP_TEST_UNSET_A}", "OTHER": "${MCP_TEST_UNSET_B}${MCP_TEST_SET}"}},
		"off": {"command": "x", "disabled": true},
		"good": {"command": "x", "args": ["${MCP_TEST_SET}"]}
	}}`)
	servers, problems := readMCPFile(path)
	if len(servers) != 1 || servers[0].name != "good" {
		t.Fatalf("servers = %v", servers)
	}
	var got []string
	for _, problem := range problems {
		got = append(got, problem.Source+": "+problem.Reason)
	}
	want := []string{
		"mcp server bad name: a server name may use only letters, digits, - and _",
		"mcp server empty: it has no command",
		"mcp server remote: only local servers, started with a command, are supported so far",
		"mcp server secret: environment variable not set: MCP_TEST_UNSET_A, MCP_TEST_UNSET_B",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("problems =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestReadMCPFileWithNoFileIsNoServers(t *testing.T) {
	servers, problems := readMCPFile(filepath.Join(t.TempDir(), "mcp.json"))
	if servers != nil || problems != nil {
		t.Fatalf("servers = %v, problems = %v", servers, problems)
	}
}

func TestReadMCPFileThatIsNotJSON(t *testing.T) {
	path := writeMCPFile(t, `{"mcpServers": `)
	_, problems := readMCPFile(path)
	if len(problems) != 1 || !strings.HasPrefix(problems[0].Reason, "not valid JSON") {
		t.Fatalf("problems = %v", problems)
	}
}

// TestMCPServersOverStdio starts the test binary as a real server process
// from mcp.json, beside one that cannot start.
func TestMCPServersOverStdio(t *testing.T) {
	t.Setenv("MCP_TEST_SECRET", "s3cret")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"local": map[string]any{
			"command": self,
			"env":     map[string]string{mcpTestServerEnv: "1", "MCP_TEST_TOKEN": "${MCP_TEST_SECRET}"},
			"tools":   []string{"env", "echo"},
		},
		"broken": map[string]any{"command": filepath.Join(t.TempDir(), "no-such-server")},
	}})
	path := writeMCPFile(t, string(body))
	t.Cleanup(CloseMCPServers)

	custom := LoadCustomTools(nil, "")
	custom.addMCP(path)
	var names []string
	for _, tool := range custom.Tools() {
		names = append(names, tool.Name+" ("+tool.Source+")")
	}
	if got := strings.Join(names, ", "); got != "local__echo (mcp server local), local__env (mcp server local)" {
		t.Fatalf("tools = %s", got)
	}
	problems := custom.Problems()
	if len(problems) != 1 || problems[0].Source != "mcp server broken" || !strings.HasPrefix(problems[0].Reason, "did not start:") {
		t.Fatalf("problems = %v", problems)
	}

	text, err := custom.Run(context.Background(), "", "local__env", nil, time.Minute)
	if err != nil || text != "s3cret" {
		t.Fatalf("env tool: %q, %v", text, err)
	}

	// A second load in the same process reuses the running server.
	again := LoadCustomTools(nil, "")
	again.addMCP(path)
	if mcpPoolFor(path).servers[0].session == nil || len(again.Tools()) != 2 {
		t.Fatalf("second load did not reuse the server")
	}
}

func TestCustomToolsWarnPastManyTools(t *testing.T) {
	c := &CustomTools{}
	for range ManyCustomTools {
		c.tools = append(c.tools, &customTool{})
	}
	if c.TooMany() != "" {
		t.Fatalf("warned at %d tools", ManyCustomTools)
	}
	c.tools = append(c.tools, &customTool{})
	if !strings.Contains(c.TooMany(), "21 custom tools are offered") {
		t.Fatalf("warning = %q", c.TooMany())
	}
}

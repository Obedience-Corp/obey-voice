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
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// MCP servers are read from one file, mcp.json beside config.yaml, in the
// mcpServers shape other MCP clients use. Each server is a local program
// spoken to over stdio. Its tools join the custom tools, named
// <server>__<tool>, and run through the same time limit and result cap.
//
// A server is started once per process, the first time the tool list is
// read, and stays connected: building another brain, such as on a change of
// model, reuses it. Its tools are listed once, at start, because the tool
// list is part of the prompt Ollama caches.

const (
	// mcpStartTimeout bounds starting a server and listing its tools. A
	// server run through npx or uvx may first download itself.
	mcpStartTimeout = 30 * time.Second
	// mcpRetryFirst and mcpRetryMax bound the wait before restarting a
	// server that stopped. The wait doubles after each failed restart.
	mcpRetryFirst = 2 * time.Second
	mcpRetryMax   = 2 * time.Minute
	// mcpStderrKeep is how much of a server's error output is kept, to say
	// why it would not start.
	mcpStderrKeep = 2048
)

// ToolSourceMCP prefixes the source of a tool from an MCP server.
const ToolSourceMCP = "mcp server "

// mcpFileConfig is mcp.json.
type mcpFileConfig struct {
	Servers map[string]mcpServerConfig `json:"mcpServers"`
}

// mcpServerConfig is one server in mcp.json.
type mcpServerConfig struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	Cwd     string            `json:"cwd"`
	// Tools, when set, is the only tools of the server offered.
	Tools    []string `json:"tools"`
	Disabled bool     `json:"disabled"`
	// URL and Type are read only to say that remote servers are not
	// supported yet.
	URL  string `json:"url"`
	Type string `json:"type"`
}

var (
	mcpNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	mcpNameUnsafe  = regexp.MustCompile(`[^A-Za-z0-9_-]`)
	mcpEnvRef      = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
)

// mcpPool is the servers of one mcp.json, started once.
type mcpPool struct {
	path     string
	once     sync.Once
	servers  []*mcpServer
	problems []ToolProblem
}

var mcpPools = struct {
	sync.Mutex
	byPath map[string]*mcpPool
}{byPath: map[string]*mcpPool{}}

// mcpPoolFor is the process's pool for the file at path.
func mcpPoolFor(path string) *mcpPool {
	mcpPools.Lock()
	defer mcpPools.Unlock()
	pool, ok := mcpPools.byPath[path]
	if !ok {
		pool = &mcpPool{path: path}
		mcpPools.byPath[path] = pool
	}
	return pool
}

// CloseMCPServers stops every MCP server this process started.
func CloseMCPServers() {
	mcpPools.Lock()
	pools := slices.Collect(maps.Values(mcpPools.byPath))
	mcpPools.byPath = map[string]*mcpPool{}
	mcpPools.Unlock()
	for _, pool := range pools {
		for _, server := range pool.servers {
			server.close()
		}
	}
}

// start reads the file and starts its servers, once. A missing file is no
// servers and no problem.
func (p *mcpPool) start() {
	p.once.Do(func() {
		servers, problems := readMCPFile(p.path)
		p.problems = problems
		var wg sync.WaitGroup
		for _, server := range servers {
			wg.Go(func() { server.start() })
		}
		wg.Wait()
		for _, server := range servers {
			if server.startErr != nil {
				p.problems = append(p.problems, ToolProblem{Source: server.source(), Reason: server.startErr.Error()})
				continue
			}
			p.problems = append(p.problems, server.listProblems...)
			p.servers = append(p.servers, server)
		}
	})
}

// tools is the tools of every server that started, by server name and then
// tool name.
func (p *mcpPool) tools() []*customTool {
	var out []*customTool
	for _, server := range p.servers {
		out = append(out, server.tools...)
	}
	return out
}

// readMCPFile parses mcp.json into servers sorted by name. A server that
// cannot be used is left out and reported; the file never stops the start.
func readMCPFile(path string) ([]*mcpServer, []ToolProblem) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, []ToolProblem{{Source: path, Reason: err.Error()}}
	}
	var file mcpFileConfig
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, []ToolProblem{{Source: path, Reason: "not valid JSON: " + err.Error()}}
	}
	var servers []*mcpServer
	var problems []ToolProblem
	for _, name := range slices.Sorted(maps.Keys(file.Servers)) {
		cfg := file.Servers[name]
		source := ToolSourceMCP + name
		if cfg.Disabled {
			continue
		}
		server, err := newMCPServer(name, cfg)
		if err != nil {
			problems = append(problems, ToolProblem{Source: source, Reason: err.Error()})
			continue
		}
		servers = append(servers, server)
	}
	return servers, problems
}

// mcpServer is one connected server.
type mcpServer struct {
	name  string
	allow []string
	// connect starts the server and opens a session. Tests give their own.
	connect func(ctx context.Context) (*mcp.ClientSession, error)

	startErr     error
	listProblems []ToolProblem
	tools        []*customTool

	mu       sync.Mutex
	session  *mcp.ClientSession
	retryAt  time.Time
	delay    time.Duration
	closed   bool
	lastFail error
}

func newMCPServer(name string, cfg mcpServerConfig) (*mcpServer, error) {
	if !mcpNamePattern.MatchString(name) {
		return nil, errors.New("a server name may use only letters, digits, - and _")
	}
	if strings.TrimSpace(cfg.Command) == "" {
		if cfg.URL != "" || cfg.Type != "" {
			return nil, errors.New("only local servers, started with a command, are supported so far")
		}
		return nil, errors.New("it has no command")
	}
	var missing []string
	expand := func(text string) string {
		return mcpEnvRef.ReplaceAllStringFunc(text, func(ref string) string {
			name := mcpEnvRef.FindStringSubmatch(ref)[1]
			value, ok := os.LookupEnv(name)
			if !ok {
				missing = append(missing, name)
			}
			return value
		})
	}
	command := expand(cfg.Command)
	args := make([]string, len(cfg.Args))
	for i, arg := range cfg.Args {
		args[i] = expand(arg)
	}
	env := os.Environ()
	for _, key := range slices.Sorted(maps.Keys(cfg.Env)) {
		env = append(env, key+"="+expand(cfg.Env[key]))
	}
	cwd := expand(cfg.Cwd)
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("environment variable not set: %s", strings.Join(slices.Compact(missing), ", "))
	}
	s := &mcpServer{name: name, allow: cfg.Tools}
	s.connect = func(ctx context.Context) (*mcp.ClientSession, error) {
		cmd := exec.Command(command, args...)
		cmd.Env = env
		cmd.Dir = cwd
		stderr := &tailBuffer{keep: mcpStderrKeep}
		cmd.Stderr = stderr
		session, err := mcpClient().Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			if said := strings.TrimSpace(stderr.String()); said != "" {
				err = fmt.Errorf("%w: %s", err, lastLine(said))
			}
			return nil, err
		}
		return session, nil
	}
	return s, nil
}

func mcpClient() *mcp.Client {
	product := config.CurrentProduct()
	name := product.Command
	if name == "" {
		name = "obey-voice"
	}
	return mcp.NewClient(&mcp.Implementation{Name: name}, nil)
}

func (s *mcpServer) source() string { return ToolSourceMCP + s.name }

// start connects and lists the server's tools.
func (s *mcpServer) start() {
	ctx, cancel := context.WithTimeout(context.Background(), mcpStartTimeout)
	defer cancel()
	session, err := s.connect(ctx)
	if err != nil {
		s.startErr = fmt.Errorf("did not start: %s", mcpReason(ctx, err))
		return
	}
	var listed []*mcp.Tool
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			_ = session.Close()
			s.startErr = fmt.Errorf("did not list its tools: %s", mcpReason(ctx, err))
			return
		}
		listed = append(listed, tool)
	}
	s.adopt(session)
	s.tools, s.listProblems = s.toolsFrom(listed)
}

// toolsFrom turns the listed tools into custom tools, sorted by name, keeping
// only the allowed ones when the server has a tools list.
func (s *mcpServer) toolsFrom(listed []*mcp.Tool) ([]*customTool, []ToolProblem) {
	var tools []*customTool
	var problems []ToolProblem
	seen := map[string]bool{}
	for _, tool := range listed {
		seen[tool.Name] = true
		if len(s.allow) > 0 && !slices.Contains(s.allow, tool.Name) {
			continue
		}
		made, err := s.customTool(tool)
		if err != nil {
			problems = append(problems, ToolProblem{Source: s.source(), Reason: fmt.Sprintf("tool %s: %s", tool.Name, err)})
			continue
		}
		tools = append(tools, made)
	}
	for _, want := range s.allow {
		if !seen[want] {
			problems = append(problems, ToolProblem{Source: s.source(), Reason: fmt.Sprintf("it has no tool named %s", want)})
		}
	}
	slices.SortStableFunc(tools, func(a, b *customTool) int { return strings.Compare(a.name, b.name) })
	return tools, problems
}

func (s *mcpServer) customTool(tool *mcp.Tool) (*customTool, error) {
	name := s.name + "__" + mcpNameUnsafe.ReplaceAllString(tool.Name, "_")
	if len(name) > 64 {
		return nil, fmt.Errorf("%s is longer than 64 characters", name)
	}
	params, args, err := mcpParameters(tool.InputSchema)
	if err != nil {
		return nil, err
	}
	description := strings.TrimSpace(tool.Description)
	if description == "" {
		description = strings.TrimSpace(tool.Title)
	}
	if description == "" {
		description = "The " + tool.Name + " tool of the " + s.name + " MCP server."
	}
	original := tool.Name
	return &customTool{
		name:        name,
		description: description,
		args:        args,
		source:      s.source(),
		def: api.Tool{Type: "function", Function: api.ToolFunction{
			Name: name, Description: description, Parameters: params,
		}},
		// The server checks its own arguments; nested ones are beyond Args.
		check: func(values map[string]any) error {
			for _, arg := range args {
				if value, ok := values[arg.Name]; arg.Required && (!ok || value == nil) {
					return fmt.Errorf("argument %q is required", arg.Name)
				}
			}
			return nil
		},
		run: func(ctx context.Context, _ string, values map[string]any) customRun {
			return s.call(ctx, original, values)
		},
	}, nil
}

// mcpParameters is a tool's input schema as Ollama's parameters, and its top
// level arguments for listings and call summaries. Properties come out sorted
// by name, so the prompt is the same on every start.
func mcpParameters(schema any) (api.ToolFunctionParameters, config.Args, error) {
	params := api.ToolFunctionParameters{Type: "object", Properties: api.NewToolPropertiesMap()}
	if schema == nil {
		return params, nil, nil
	}
	data, err := json.Marshal(schema)
	if err != nil {
		return params, nil, fmt.Errorf("its input schema: %w", err)
	}
	var parsed api.ToolFunctionParameters
	if err := json.Unmarshal(data, &parsed); err != nil {
		return params, nil, fmt.Errorf("its input schema: %w", err)
	}
	if parsed.Type != "" && parsed.Type != "object" {
		return params, nil, fmt.Errorf("its input schema is a %s, not an object", parsed.Type)
	}
	parsed.Type = "object"
	props := map[string]api.ToolProperty{}
	if parsed.Properties != nil {
		props = parsed.Properties.ToMap()
	}
	parsed.Properties = orderedProps(props)
	var args config.Args
	for name, prop := range parsed.Properties.All() {
		arg := config.Arg{Name: name, Description: prop.Description, Required: slices.Contains(parsed.Required, name)}
		if len(prop.Type) == 1 {
			arg.Type = prop.Type[0]
		}
		args = append(args, arg)
	}
	return parsed, args, nil
}

// call runs one tool, restarting the server first if it stopped and its
// wait is over.
func (s *mcpServer) call(ctx context.Context, tool string, args map[string]any) customRun {
	session, err := s.live(ctx)
	if err != nil {
		return customRun{err: err}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return customRun{err: errors.New(mcpReason(ctx, err))}
	}
	text := mcpResultText(result)
	ran := customRun{output: text, total: int64(len(text))}
	if result.IsError {
		ran.err = errors.New("the server reported an error")
	}
	return ran
}

// live is the open session, after a restart when the server stopped.
func (s *mcpServer) live(ctx context.Context) (*mcp.ClientSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("the %s MCP server is shut down", s.name)
	}
	if s.session != nil {
		return s.session, nil
	}
	if wait := time.Until(s.retryAt); wait > 0 {
		return nil, fmt.Errorf("the %s MCP server stopped (%s); trying again in %s", s.name, s.lastFail, wait.Round(time.Second))
	}
	session, err := s.connect(ctx)
	if err != nil {
		s.delay = min(max(s.delay*2, mcpRetryFirst), mcpRetryMax)
		s.retryAt = time.Now().Add(s.delay)
		s.lastFail = errors.New(mcpReason(ctx, err))
		return nil, fmt.Errorf("the %s MCP server stopped and did not restart: %s", s.name, s.lastFail)
	}
	s.delay = 0
	s.adoptLocked(session)
	return session, nil
}

func (s *mcpServer) adopt(session *mcp.ClientSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.adoptLocked(session)
}

// adoptLocked keeps session and forgets it when the server goes away.
func (s *mcpServer) adoptLocked(session *mcp.ClientSession) {
	s.session = session
	go func() {
		err := session.Wait()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.session == session {
			s.session = nil
			s.lastFail = errors.New("it exited")
			if err != nil {
				s.lastFail = fmt.Errorf("it exited: %s", lastLine(err.Error()))
			}
		}
	}()
}

func (s *mcpServer) close() {
	s.mu.Lock()
	session := s.session
	s.session = nil
	s.closed = true
	s.mu.Unlock()
	if session != nil {
		_ = session.Close()
	}
}

// mcpResultText is what the model reads from a result. Content that is not
// text is named rather than inlined.
func mcpResultText(result *mcp.CallToolResult) string {
	var parts []string
	for _, content := range result.Content {
		switch c := content.(type) {
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		case *mcp.ImageContent:
			parts = append(parts, fmt.Sprintf("[image, %s]", c.MIMEType))
		case *mcp.AudioContent:
			parts = append(parts, fmt.Sprintf("[audio, %s]", c.MIMEType))
		case *mcp.ResourceLink:
			parts = append(parts, fmt.Sprintf("[resource %s]", c.URI))
		case *mcp.EmbeddedResource:
			if c.Resource != nil && c.Resource.Text != "" {
				parts = append(parts, c.Resource.Text)
			} else if c.Resource != nil {
				parts = append(parts, fmt.Sprintf("[resource %s]", c.Resource.URI))
			}
		}
	}
	if len(parts) == 0 && result.StructuredContent != nil {
		if data, err := json.Marshal(result.StructuredContent); err == nil {
			parts = append(parts, string(data))
		}
	}
	return strings.Join(parts, "\n")
}

// mcpReason says why a server call failed, naming a time limit plainly.
func mcpReason(ctx context.Context, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "it did not answer in time"
	}
	return lastLine(err.Error())
}

func lastLine(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[i+1:])
	}
	return redactToolText(text, 240)
}

// tailBuffer keeps the last bytes written to it.
type tailBuffer struct {
	mu   sync.Mutex
	keep int
	buf  bytes.Buffer
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(p)
	if over := t.buf.Len() - t.keep; over > 0 {
		t.buf.Next(over)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}

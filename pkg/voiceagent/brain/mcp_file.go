package brain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// MCPServer is one server entry of mcp.json, as the mcp command writes it.
type MCPServer struct {
	Name     string            `json:"-"`
	Command  string            `json:"command"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Cwd      string            `json:"cwd,omitempty"`
	Tools    []string          `json:"tools,omitempty"`
	Disabled bool              `json:"disabled,omitempty"`
	// URL is set for a remote entry, which is listed but not used.
	URL string `json:"url,omitempty"`
}

// ErrMCPServerExists is AddMCPServer refusing to replace an entry.
var ErrMCPServerExists = errors.New("an MCP server with that name is already in mcp.json")

// ErrNoMCPServer is RemoveMCPServer finding no such entry.
var ErrNoMCPServer = errors.New("no MCP server with that name is in mcp.json")

// ListMCPServers reads the servers in the file at path, sorted by name. A
// missing file is no servers.
func ListMCPServers(path string) ([]MCPServer, error) {
	_, servers, err := readMCPEntries(path)
	if err != nil {
		return nil, err
	}
	var out []MCPServer
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		var entry MCPServer
		if err := json.Unmarshal(servers[name], &entry); err != nil {
			return nil, fmt.Errorf("%s: server %s: %w", path, name, err)
		}
		entry.Name = name
		out = append(out, entry)
	}
	return out, nil
}

// CheckMCPServer starts the server once, lists the tools the model would be
// offered, and stops it.
func CheckMCPServer(server MCPServer) ([]ToolInfo, []ToolProblem, error) {
	s, err := newMCPServer(server.Name, server.config())
	if err != nil {
		return nil, nil, err
	}
	s.start()
	defer s.close()
	if s.startErr != nil {
		return nil, nil, s.startErr
	}
	var tools []ToolInfo
	for _, tool := range s.tools {
		tools = append(tools, ToolInfo{Name: tool.name, Description: tool.description, Source: tool.source, Args: tool.args})
	}
	return tools, s.listProblems, nil
}

// AddMCPServer writes server into the file at path, creating it. It replaces
// an entry of the same name only when replace is set. Other entries, and
// keys this version does not know, are kept as they were. The file is
// readable only by its owner, since it may hold secrets.
func AddMCPServer(path string, server MCPServer, replace bool) error {
	if !mcpNamePattern.MatchString(server.Name) {
		return errors.New("a server name may use only letters, digits, - and _")
	}
	top, servers, err := readMCPEntries(path)
	if err != nil {
		return err
	}
	if _, ok := servers[server.Name]; ok && !replace {
		return ErrMCPServerExists
	}
	data, err := json.Marshal(server)
	if err != nil {
		return err
	}
	servers[server.Name] = data
	return writeMCPEntries(path, top, servers)
}

// RemoveMCPServer takes the named server out of the file at path.
func RemoveMCPServer(path, name string) error {
	top, servers, err := readMCPEntries(path)
	if err != nil {
		return err
	}
	if _, ok := servers[name]; !ok {
		return ErrNoMCPServer
	}
	delete(servers, name)
	return writeMCPEntries(path, top, servers)
}

func (s MCPServer) config() mcpServerConfig {
	return mcpServerConfig{Command: s.Command, Args: s.Args, Env: s.Env, Cwd: s.Cwd, Tools: s.Tools, Disabled: s.Disabled, URL: s.URL}
}

// readMCPEntries reads the file's top level and its servers, each kept as
// written.
func readMCPEntries(path string) (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	top := map[string]json.RawMessage{}
	servers := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return top, servers, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return top, servers, nil
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if raw, ok := top["mcpServers"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return nil, nil, fmt.Errorf("%s: mcpServers is not an object: %w", path, err)
		}
	}
	return top, servers, nil
}

// writeMCPEntries replaces the file in one step, owner-only.
func writeMCPEntries(path string, top, servers map[string]json.RawMessage) error {
	list, err := json.Marshal(servers)
	if err != nil {
		return err
	}
	top["mcpServers"] = list
	data, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mcp-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

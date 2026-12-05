package brain

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckMCPServerListsToolsAndStopsIt(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tools, problems, err := CheckMCPServer(MCPServer{Name: "local", Command: self, Env: map[string]string{mcpTestServerEnv: "1"}, Tools: []string{"echo", "nope"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools[0].Name != "local__echo" || tools[0].Description != "Echo the text." {
		t.Fatalf("tools = %+v", tools)
	}
	if len(problems) != 1 || problems[0].Reason != "it has no tool named nope" {
		t.Fatalf("problems = %+v", problems)
	}
}

func TestCheckMCPServerThatDoesNotStart(t *testing.T) {
	_, _, err := CheckMCPServer(MCPServer{Name: "gone", Command: filepath.Join(t.TempDir(), "no-such-server")})
	if err == nil {
		t.Fatal("no error")
	}
}

func TestAddMCPServerKeepsOtherEntriesAndUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, []byte(`{"comment": "mine", "mcpServers": {"other": {"command": "x", "timeout": 5}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddMCPServer(path, MCPServer{Name: "fs", Command: "npx", Args: []string{"-y", "server"}, Env: map[string]string{"TOKEN": "t"}}, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var file struct {
		Comment string                     `json:"comment"`
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	compact := func(raw json.RawMessage) string {
		var out bytes.Buffer
		_ = json.Compact(&out, raw)
		return out.String()
	}
	if file.Comment != "mine" || compact(file.Servers["other"]) != `{"command":"x","timeout":5}` {
		t.Fatalf("file = %s", data)
	}
	if compact(file.Servers["fs"]) != `{"command":"npx","args":["-y","server"],"env":{"TOKEN":"t"}}` {
		t.Fatalf("fs = %s", file.Servers["fs"])
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	if err := AddMCPServer(path, MCPServer{Name: "fs", Command: "y"}, false); !errors.Is(err, ErrMCPServerExists) {
		t.Fatalf("second add err = %v", err)
	}
	if err := AddMCPServer(path, MCPServer{Name: "fs", Command: "y"}, true); err != nil {
		t.Fatal(err)
	}
	servers, err := ListMCPServers(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 2 || servers[0].Name != "fs" || servers[0].Command != "y" || servers[1].Name != "other" {
		t.Fatalf("servers = %+v", servers)
	}
}

func TestRemoveMCPServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := AddMCPServer(path, MCPServer{Name: "fs", Command: "x"}, false); err != nil {
		t.Fatal(err)
	}
	if err := RemoveMCPServer(path, "fs"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveMCPServer(path, "fs"); !errors.Is(err, ErrNoMCPServer) {
		t.Fatalf("err = %v", err)
	}
	servers, err := ListMCPServers(path)
	if err != nil || len(servers) != 0 {
		t.Fatalf("servers = %v, err = %v", servers, err)
	}
}

func TestAddMCPServerRefusesABadName(t *testing.T) {
	if err := AddMCPServer(filepath.Join(t.TempDir(), "mcp.json"), MCPServer{Name: "my server", Command: "x"}, false); err == nil {
		t.Fatal("no error")
	}
}

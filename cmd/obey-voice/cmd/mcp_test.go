package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func runMCPCmd(t *testing.T, path string, args ...string) (string, error) {
	t.Helper()
	cmd := newMCPCmd(skillsTestConfig(&config.Config{BrainProvider: "ollama"}), func() string { return path })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestMCPAddWritesTheServerAndListHidesSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	t.Setenv("MCP_CMD_TEST_TOKEN", "s3cret-from-env")
	out, err := runMCPCmd(t, path, "add", "github", "--no-check", "--env", "MCP_CMD_TEST_TOKEN", "--env", "MODE=read", "--tool", "get_issue", "--", "github-mcp-server", "stdio", "--read-only")
	if err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Added github to "+path) || !strings.Contains(out, "serve restart") {
		t.Fatalf("add output:\n%s", out)
	}
	servers, err := brain.ListMCPServers(path)
	if err != nil || len(servers) != 1 {
		t.Fatalf("servers = %v, err = %v", servers, err)
	}
	got := servers[0]
	if got.Command != "github-mcp-server" || strings.Join(got.Args, " ") != "stdio --read-only" || got.Env["MCP_CMD_TEST_TOKEN"] != "s3cret-from-env" || got.Env["MODE"] != "read" || strings.Join(got.Tools, ",") != "get_issue" {
		t.Fatalf("server = %+v", got)
	}

	for _, args := range [][]string{{"list"}, {"list", "--json"}} {
		out, err = runMCPCmd(t, path, args...)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "s3cret") || strings.Contains(out, "=read") {
			t.Fatalf("%v printed a value:\n%s", args, out)
		}
		if !strings.Contains(out, "MCP_CMD_TEST_TOKEN") || !strings.Contains(out, "github-mcp-server stdio --read-only") && !strings.Contains(out, `"github-mcp-server"`) {
			t.Fatalf("%v output:\n%s", args, out)
		}
	}
}

func TestMCPAddRefusesADuplicateUnlessReplacing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	if _, err := runMCPCmd(t, path, "add", "fs", "--no-check", "--", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := runMCPCmd(t, path, "add", "fs", "--no-check", "--", "b"); err == nil || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("err = %v", err)
	}
	if _, err := runMCPCmd(t, path, "add", "fs", "--no-check", "--replace", "--", "b"); err != nil {
		t.Fatal(err)
	}
	servers, _ := brain.ListMCPServers(path)
	if len(servers) != 1 || servers[0].Command != "b" {
		t.Fatalf("servers = %+v", servers)
	}
}

func TestMCPAddDoesNotAddAServerThatDoesNotStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	_, err := runMCPCmd(t, path, "add", "gone", "--", filepath.Join(t.TempDir(), "no-such-server"))
	if err == nil || !strings.Contains(err.Error(), "gone was not added") || !strings.Contains(err.Error(), "--no-check") {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("mcp.json was written: %v", statErr)
	}
}

func TestMCPAddNeedsTheDash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	for _, args := range [][]string{{"add", "fs", "npx"}, {"add", "fs", "--"}, {"add", "--", "npx"}} {
		if _, err := runMCPCmd(t, path, args...); err == nil || !strings.Contains(err.Error(), "mcp add <name> --") {
			t.Fatalf("%v: err = %v", args, err)
		}
	}
}

func TestMCPAddEnvNameMustBeSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	_, err := runMCPCmd(t, path, "add", "fs", "--no-check", "--env", "MCP_CMD_TEST_SURELY_UNSET", "--", "x")
	if err == nil || !strings.Contains(err.Error(), "is not set here") {
		t.Fatalf("err = %v", err)
	}
}

func TestMCPRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	if _, err := runMCPCmd(t, path, "add", "fs", "--no-check", "--", "a"); err != nil {
		t.Fatal(err)
	}
	if out, err := runMCPCmd(t, path, "remove", "fs"); err != nil || !strings.Contains(out, "Removed fs") {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	if _, err := runMCPCmd(t, path, "rm", "fs"); err == nil || !strings.Contains(err.Error(), "no MCP server named fs") {
		t.Fatalf("err = %v", err)
	}
	out, err := runMCPCmd(t, path)
	if err != nil || !strings.Contains(out, "No MCP servers") {
		t.Fatalf("list: %v\n%s", err, out)
	}
}

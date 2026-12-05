package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// mcpFileFunc names the mcp.json to edit; a test gives its own.
type mcpFileFunc func() string

// newInstallMCPCmd is the mcp command over this install's mcp.json.
func newInstallMCPCmd() *cobra.Command {
	return newMCPCmd(config.Load, config.MCPFile)
}

// newMCPCmd builds the `mcp` command: add, list and remove the MCP servers
// whose tools the local model is offered.
func newMCPCmd(loadConfig configLoader, mcpFile mcpFileFunc) *cobra.Command {
	var jsonOut bool
	list := func(cmd *cobra.Command, _ []string) error {
		return listMCPServers(cmd, mcpFile(), jsonOut)
	}
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Add, list and remove MCP servers whose tools the model can call",
		Long: `MCP servers are programs that give the model tools: a calendar, a code
host, a notes app, and many more. Add one with the command its own
instructions give, and the assistant starts it and offers its tools,
named <server>__<tool>.

  mcp add fs -- npx -y @modelcontextprotocol/server-filesystem ~/notes
  mcp add github --env GITHUB_PERSONAL_ACCESS_TOKEN -- github-mcp-server stdio

The servers are kept in mcp.json beside config.yaml, which other MCP
clients' entries can also be copied into. They are offered by the local
Ollama provider; providers that run their own tools keep their own MCP
setup.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          list,
	}
	listCmd := &cobra.Command{
		Use:           "list",
		Short:         "List the MCP servers in mcp.json",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          list,
	}
	for _, c := range []*cobra.Command{cmd, listCmd} {
		c.Flags().BoolVar(&jsonOut, "json", false, "Print the list as JSON")
	}
	cmd.AddCommand(listCmd, newMCPAddCmd(loadConfig, mcpFile), newMCPRemoveCmd(mcpFile))
	return cmd
}

func newMCPAddCmd(loadConfig configLoader, mcpFile mcpFileFunc) *cobra.Command {
	var envs, tools []string
	var cwd string
	var replace, noCheck bool
	cmd := &cobra.Command{
		Use:   "add <name> [flags] -- <command> [args...]",
		Short: "Add an MCP server, check that it starts, and list its tools",
		Long: `Adds a local MCP server to mcp.json. Everything after -- is the program
and its arguments, as the server's instructions give them.

The server is started once to check it and list its tools. One that does
not start is not added; --no-check adds it without starting it.

--env NAME=VALUE sets a variable for the server. --env NAME alone copies
NAME's current value, which keeps a secret out of your shell history. The
file is readable only by you, and the assistant never prints its values.

  mcp add fs -- npx -y @modelcontextprotocol/server-filesystem ~/notes
  mcp add github --env GITHUB_PERSONAL_ACCESS_TOKEN --tool get_issue -- github-mcp-server stdio`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args: func(cmd *cobra.Command, args []string) error {
			if cmd.ArgsLenAtDash() != 1 || len(args) < 2 {
				return fmt.Errorf("give a name, then -- and the server's command: %s mcp add <name> -- <command> [args...]", config.CurrentProduct().Command)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			command := config.CurrentProduct().Command
			server := brain.MCPServer{Name: args[0], Command: args[1], Args: args[2:], Cwd: cwd, Tools: tools}
			env, err := mcpEnv(envs)
			if err != nil {
				return err
			}
			server.Env = env
			path := mcpFile()
			if !replace {
				existing, err := brain.ListMCPServers(path)
				if err != nil {
					return err
				}
				if slices.ContainsFunc(existing, func(s brain.MCPServer) bool { return s.Name == server.Name }) {
					return fmt.Errorf("%s is already in %s; add --replace to replace it", server.Name, path)
				}
			}

			out := cmd.OutOrStdout()
			var found []brain.ToolInfo
			var problems []brain.ToolProblem
			if !noCheck {
				fmt.Fprintf(out, "Starting %s to check it...\n", server.Name)
				found, problems, err = brain.CheckMCPServer(server)
				if err != nil {
					return fmt.Errorf("%s was not added: %v\nFix the command or its environment, or add it anyway with --no-check", server.Name, err)
				}
			}
			if err := brain.AddMCPServer(path, server, replace); err != nil {
				return err
			}
			fmt.Fprintf(out, "Added %s to %s.\n", server.Name, path)
			if !noCheck {
				printMCPTools(cmd, found, problems)
			}
			fmt.Fprintf(out, "\nThe assistant offers its tools from its next start: %s serve restart\n", command)
			if cfg, err := loadConfig(); err == nil {
				if provider := strings.ToLower(strings.TrimSpace(cfg.BrainProvider)); provider != "" && provider != "ollama" {
					fmt.Fprintf(out, "The %s provider runs its own tools; MCP servers in mcp.json are offered by the ollama provider only.\n", provider)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&envs, "env", nil, "Set a variable for the server: NAME=VALUE, or NAME to copy its current value (repeatable)")
	cmd.Flags().StringArrayVar(&tools, "tool", nil, "Offer only this tool of the server (repeatable; default all)")
	cmd.Flags().StringVar(&cwd, "cwd", "", "Folder the server starts in")
	cmd.Flags().BoolVar(&replace, "replace", false, "Replace a server of the same name")
	cmd.Flags().BoolVar(&noCheck, "no-check", false, "Add the server without starting it")
	return cmd
}

func newMCPRemoveCmd(mcpFile mcpFileFunc) *cobra.Command {
	return &cobra.Command{
		Use:           "remove <name>",
		Aliases:       []string{"rm"},
		Short:         "Remove an MCP server from mcp.json",
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := mcpFile()
			if err := brain.RemoveMCPServer(path, args[0]); err != nil {
				if errors.Is(err, brain.ErrNoMCPServer) {
					return fmt.Errorf("no MCP server named %s is in %s", args[0], path)
				}
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s from %s. The assistant stops offering its tools from its next start: %s serve restart\n", args[0], path, config.CurrentProduct().Command)
			return nil
		},
	}
}

// mcpEnv turns --env values into the server's variables.
func mcpEnv(values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	env := map[string]string{}
	for _, value := range values {
		name, set, hasValue := strings.Cut(value, "=")
		if name == "" {
			return nil, fmt.Errorf("--env %q has no variable name", value)
		}
		if !hasValue {
			current, ok := os.LookupEnv(name)
			if !ok {
				return nil, fmt.Errorf("--env %s: %s is not set here; give NAME=VALUE, or set it first", name, name)
			}
			set = current
		}
		env[name] = set
	}
	return env, nil
}

type mcpServerRow struct {
	Name    string   `json:"name"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	// EnvNames lists the variables set, never their values.
	EnvNames []string `json:"env_names,omitempty"`
	Cwd      string   `json:"cwd,omitempty"`
	Tools    []string `json:"tools,omitempty"`
	Disabled bool     `json:"disabled,omitempty"`
	URL      string   `json:"url,omitempty"`
}

type mcpListEnvelope struct {
	Schema  string         `json:"schema"`
	File    string         `json:"file"`
	Servers []mcpServerRow `json:"servers"`
}

func listMCPServers(cmd *cobra.Command, path string, jsonOut bool) error {
	servers, err := brain.ListMCPServers(path)
	if err != nil {
		return err
	}
	env := mcpListEnvelope{Schema: "obey-voice.mcp.v1", File: path, Servers: []mcpServerRow{}}
	for _, s := range servers {
		row := mcpServerRow{Name: s.Name, Command: s.Command, Args: s.Args, Cwd: s.Cwd, Tools: s.Tools, Disabled: s.Disabled, URL: s.URL}
		for name := range s.Env {
			row.EnvNames = append(row.EnvNames, name)
		}
		slices.Sort(row.EnvNames)
		env.Servers = append(env.Servers, row)
	}
	out := cmd.OutOrStdout()
	if jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(env)
	}
	if len(env.Servers) == 0 {
		fmt.Fprintf(out, "No MCP servers in %s. Add one with: %s mcp add <name> -- <command> [args...]\n", path, config.CurrentProduct().Command)
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tCOMMAND\tTOOLS\tENV")
	for _, row := range env.Servers {
		run := strings.Join(append([]string{row.Command}, row.Args...), " ")
		if row.URL != "" && row.Command == "" {
			run = row.URL + " (remote; not supported yet)"
		}
		if row.Disabled {
			run += " (disabled)"
		}
		tools := "all"
		if len(row.Tools) > 0 {
			tools = strings.Join(row.Tools, ", ")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", row.Name, run, tools, strings.Join(row.EnvNames, ", "))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nFile: %s\nTheir tools, and any server that does not start: %s tools\n", path, config.CurrentProduct().Command)
	return nil
}

func printMCPTools(cmd *cobra.Command, tools []brain.ToolInfo, problems []brain.ToolProblem) {
	out := cmd.OutOrStdout()
	if len(tools) == 0 {
		fmt.Fprintln(out, "It offers no tools.")
	} else {
		fmt.Fprintf(out, "Its tools (%d):\n", len(tools))
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		for _, tool := range tools {
			fmt.Fprintf(w, "  %s\t%s\n", tool.Name, firstSentence(tool.Description))
		}
		_ = w.Flush()
	}
	for _, problem := range problems {
		fmt.Fprintf(out, "Not offered: %s\n", problem.Reason)
	}
}

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// toolsSchema names the tools list --json envelope version.
const toolsSchema = "obey-voice.tools.v1"

// customToolsLoader reads the product's tools and the tools folder; a test
// gives its own.
type customToolsLoader func() *brain.CustomTools

// newInstallToolsCmd is the tools command over this install's own tools.
func newInstallToolsCmd() *cobra.Command {
	return newToolsCmd(config.Load, brain.CustomToolsFor)
}

// newToolsCmd builds the `tools` command: what the model can call, where
// each tool came from, and a way to try a custom one without speaking.
func newToolsCmd(loadConfig configLoader, loadTools customToolsLoader) *cobra.Command {
	var jsonOut bool
	list := func(cmd *cobra.Command, _ []string) error {
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		return listTools(cmd, cfg, loadTools(), jsonOut)
	}
	cmd := &cobra.Command{
		Use:   "tools",
		Short: "List the tools the model can call, and try a custom one",
		Long: `Lists every tool: the built-in ones, the ones the product ships, and the
ones in the tools folder, one YAML file each. A file that could not be
loaded is listed with the reason.

A custom tool is your own program. It runs when the model calls it, without
asking first, and with everything your user account may do. Only the tools
folder is read, never the working directory. Changes take effect the next
time the assistant starts.

Tools also come from MCP servers; add one with "mcp add". They are kept
in mcp.json beside config.yaml, in
the "mcpServers" shape other MCP clients use. Each server is a local
program, started with "command", "args", "env" and optionally "cwd"; its
tools are named <server>__<tool>. A server's "tools" list, when given, is
the only tools of it offered, and "disabled": true leaves it out. A value
written ${NAME} is read from the environment. Put secrets in "env" and
keep the file readable only by you: the assistant never prints it.
Listing the tools starts the servers.

Custom tools are offered by the local Ollama provider. The other providers
run their own tools.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          list,
	}
	listCmd := &cobra.Command{
		Use:           "list",
		Short:         "List every tool and where it came from",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          list,
	}
	for _, c := range []*cobra.Command{cmd, listCmd} {
		c.Flags().BoolVar(&jsonOut, "json", false, "Print the list as JSON")
	}
	cmd.AddCommand(listCmd, newToolsRunCmd(loadConfig, loadTools))
	return cmd
}

type toolsArgRow struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required"`
	Enum        []string `json:"enum,omitempty"`
}

type toolsRow struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Source is "built-in", "product", or the file of a folder tool.
	Source string        `json:"source"`
	Args   []toolsArgRow `json:"args,omitempty"`
}

type toolsProblemRow struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

type toolsListEnvelope struct {
	Schema        string `json:"schema"`
	ToolsDir      string `json:"tools_dir"`
	BrainProvider string `json:"brain_provider"`
	// CustomOffered is false when the current provider or settings mean no
	// custom tool reaches the model.
	CustomOffered bool              `json:"custom_offered"`
	Tools         []toolsRow        `json:"tools"`
	NotLoaded     []toolsProblemRow `json:"not_loaded"`
}

func listTools(cmd *cobra.Command, cfg *config.Config, custom *brain.CustomTools, jsonOut bool) error {
	provider := strings.ToLower(strings.TrimSpace(cfg.BrainProvider))
	if provider == "" {
		provider = "ollama"
	}
	env := toolsListEnvelope{
		Schema:        toolsSchema,
		ToolsDir:      custom.Dir(),
		BrainProvider: provider,
		CustomOffered: provider == "ollama" && cfg.VoiceToolsEnabled,
		Tools:         []toolsRow{},
		NotLoaded:     []toolsProblemRow{},
	}
	for _, tool := range append(brain.BuiltinToolInfo(), custom.Tools()...) {
		row := toolsRow{Name: tool.Name, Description: tool.Description, Source: tool.Source}
		for _, arg := range tool.Args {
			row.Args = append(row.Args, toolsArgRow{Name: arg.Name, Type: arg.Kind(), Description: arg.Description, Required: arg.Required, Enum: arg.Enum})
		}
		env.Tools = append(env.Tools, row)
	}
	for _, problem := range custom.Problems() {
		env.NotLoaded = append(env.NotLoaded, toolsProblemRow{Source: problem.Source, Reason: problem.Reason})
	}
	out := cmd.OutOrStdout()
	if jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(env)
	}

	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSOURCE\tDESCRIPTION")
	for _, row := range env.Tools {
		fmt.Fprintf(w, "%s\t%s\t%s\n", row.Name, row.Source, firstSentence(row.Description))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nTools folder: %s\n", env.ToolsDir)
	if len(env.NotLoaded) > 0 {
		fmt.Fprintln(out, "\nNot loaded:")
		for _, problem := range env.NotLoaded {
			fmt.Fprintf(out, "  %s: %s\n", problem.Source, problem.Reason)
		}
	}
	switch {
	case provider != "ollama":
		fmt.Fprintf(out, "\nThe %s provider runs its own tools; product and folder tools are offered by the ollama provider only.\n", provider)
	case !cfg.VoiceToolsEnabled:
		fmt.Fprintln(out, "\nvoice_tools_enabled is off, so the model is offered no tools.")
	}
	return nil
}

// firstSentence keeps a listing to one line per tool.
func firstSentence(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if i := strings.Index(text, ". "); i >= 0 {
		return text[:i+1]
	}
	return text
}

func newToolsRunCmd(loadConfig configLoader, loadTools customToolsLoader) *cobra.Command {
	var workDir string
	cmd := &cobra.Command{
		Use:   "run <name> [key=value ...]",
		Short: "Run one product or folder tool and print what the model would read",
		Long: `Runs a product or folder tool the way a turn would: the same argument
checks, time limit and output limit. Arguments are key=value, each converted
to the type the tool declares.

  tools run lights state=on`,
		Args:          cobra.MinimumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			custom := loadTools()
			name := args[0]
			for _, tool := range custom.Tools() {
				if tool.Name != name {
					continue
				}
				values, err := tool.Args.Parse(args[1:])
				if err != nil {
					return err
				}
				dir, err := config.ResolveWorkDir(cfg, workDir)
				if err != nil {
					return err
				}
				ctx := cmd.Context()
				if ctx == nil {
					ctx = context.Background()
				}
				timeout := time.Duration(config.ClampToolCommandTimeout(cfg.ToolCommandTimeout)) * time.Second
				text, err := custom.Run(ctx, dir, name, values, timeout)
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), text)
				return nil
			}
			for _, tool := range brain.BuiltinToolInfo() {
				if tool.Name == name {
					return fmt.Errorf("%s is a built-in tool; only product and folder tools run from here", name)
				}
			}
			for _, problem := range custom.Problems() {
				if strings.Contains(problem.Reason, name) || strings.Contains(problem.Source, name) {
					return fmt.Errorf("no tool named %q was loaded (%s: %s)", name, problem.Source, problem.Reason)
				}
			}
			return fmt.Errorf("no tool named %q; the tools folder is %s", name, custom.Dir())
		},
	}
	cmd.Flags().StringVar(&workDir, "work-dir", "", "Directory to run the tool in (default: the work_dir setting)")
	return cmd
}

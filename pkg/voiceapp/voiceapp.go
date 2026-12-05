// Package voiceapp is the whole Obey Voice application as one call: the
// terminal app, its launcher and settings, and every command.
//
// It is the entry point for a program that ships that application itself. The
// obey-voice command is one such program; a product built on Obey Voice is
// another:
//
//	func main() { os.Exit(voiceapp.Main()) }
//
// pkg/voiceagent is the other way in: the engine with no interface, for a
// program that brings its own.
//
// The application's own packages are internal, so a program outside this
// repository cannot assemble it by hand. Main is that assembly, including the
// start-up registrations only this repository can make.
//
// A product gives its own name with Run, and then has its own settings,
// sessions, personas and models, apart from Obey Voice's:
//
//	func main() {
//	    os.Exit(voiceapp.Run(voiceapp.Product{Name: "Nora", Slug: "nora", Tagline: "answers to its name"}))
//	}
//
// This package makes no stability promise yet, like pkg/voiceagent. Much of
// the application's text still says Obey Voice whatever the product; the
// launcher, the help header, the command name and every directory follow the
// product.
package voiceapp

import (
	"fmt"
	"os"
	"strings"

	// Seed lipgloss's dark-background cache before Bubble Tea queries the
	// terminal. Listed first on purpose: it has to be initialized ahead of the
	// packages below that draw.
	_ "github.com/Obedience-Corp/obey-voice/internal/bginit"
	// Importing it also registers persona ensure/apply on config.Load.
	"github.com/Obedience-Corp/obey-voice/internal/persona"

	"github.com/Obedience-Corp/obey-voice/cmd/obey-voice/cmd"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Product is what a program built on Obey Voice calls itself; see
// config.Product for the fields.
type Product = config.Product

// Palette is a product's colours in the terminal; see config.Palette.
type Palette = config.Palette

// Tool is a tool a product gives its assistant; see config.Tool.
type Tool = config.Tool

// Args are a tool's arguments, and Arg is one of them; see config.Arg.
type (
	Args = config.Args
	Arg  = config.Arg
)

// Run is Main as product p. It has to be the first thing the program does:
// the product decides where settings are read from.
func Run(p Product) int {
	// Checked before anything is set, so a product with a broken catalog
	// stops here with a message and not at its first config load.
	if p.Personas != nil {
		if err := persona.CheckCatalog(p.Personas, p.DefaultPersona); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", p.Name, err)
			return 1
		}
	}
	if err := cmd.CheckCommands(p.Commands); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", p.Name, err)
		return 1
	}
	if err := cmd.CheckChatCommands(p.ChatCommands); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", p.Name, err)
		return 1
	}
	if err := config.SetProduct(p); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return Main()
}

// Main runs the application as Obey Voice with the process's arguments and
// returns its exit status: 0 on success, and otherwise the status the failing
// command chose. Errors have already been printed when it returns.
func Main() int {
	// The SAMANTHA_* names belong to Obey Voice's own history.
	if config.IsObeyVoice() {
		adoptLegacyEnv()
	}
	// fang renders styled errors itself, so only the exit status is decided
	// here. Commands that distinguish "called wrong" from "operation failed"
	// (the config surface) carry their own status; everything else exits 1.
	if err := cmd.Execute(); err != nil {
		return cmd.ExitCode(err)
	}
	return 0
}

// adoptLegacyEnv mirrors SAMANTHA_* variables onto their OBEY_VOICE_* names
// for one release cycle so shells, LaunchAgents, and scripts written before
// the rename keep working. An explicit OBEY_VOICE_* value always wins.
func adoptLegacyEnv() {
	const legacy, current = "SAMANTHA_", "OBEY_VOICE_"
	for _, kv := range os.Environ() {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(name, legacy) {
			continue
		}
		if _, set := os.LookupEnv(current + name[len(legacy):]); !set {
			_ = os.Setenv(current+name[len(legacy):], value)
		}
	}
}

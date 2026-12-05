// Command product is the Obey Voice application running as another product:
// its own name and command, its own directories for settings, sessions,
// personas and models, its own single persona, and its own default settings.
//
// Like examples/app it is a separate module, so it is held to what a program
// in another repository may import. pkg/voiceapp's tests build it and check
// that nothing it shows or writes on a first run is Obey Voice's.
package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceapp"
)

//go:embed personas/*.yaml prompts/*.yaml
var files embed.FS

func main() {
	personas, _ := fs.Sub(files, "personas")
	prompts, _ := fs.Sub(files, "prompts")
	os.Exit(voiceapp.Run(voiceapp.Product{
		Name:    "Example Voice",
		Slug:    "example-voice",
		Command: "example",
		Tagline: "an example product",

		// The product's whole cast. None of Obey Voice's personas are offered.
		Personas:       personas,
		DefaultPersona: "example",
		Prompts:        prompts,

		// One assistant and nothing else: it opens straight into the
		// conversation, and the conversation offers a handful of commands.
		Commands:     []string{"continue", "config", "doctor", "models", "paths", "persona", "tools"},
		ChatOnly:     true,
		ChatCommands: []string{"/clear", "/mute", "/unmute", "/copy"},

		// A tool of the product's own, offered to the model beside the
		// built-in ones. It runs when the model calls it, without asking.
		// A user adds more as YAML files in the install's tools folder.
		Tools: []voiceapp.Tool{{
			Name:        "roll_dice",
			Description: "Roll dice and say what each one shows.",
			Args: voiceapp.Args{
				{Name: "dice", Type: "integer", Description: "How many dice to roll, 1 to 10. One when left out."},
			},
			Run: rollDice,
		}},

		// What this product is set to before the user changes anything.
		Defaults: map[string]any{
			"name_summon_enabled": true,
			"voice_frontend":      "nlms",
			// Obey Voice's built-in skill explains how to configure Obey
			// Voice, and is offered to the model by name. A product that is
			// not Obey Voice to its user leaves skills off.
			"skills_enabled": false,
		},
	}))
}

// rollDice is the roll_dice tool. args holds what the model sent, already
// checked against the tool's Args: a whole number arrives as a float64.
func rollDice(_ context.Context, args map[string]any) (string, error) {
	dice := 1
	if n, ok := args["dice"].(float64); ok {
		dice = int(n)
	}
	if dice < 1 || dice > 10 {
		return "", fmt.Errorf("roll between 1 and 10 dice, not %d", dice)
	}
	rolls := make([]string, dice)
	for i := range rolls {
		rolls[i] = fmt.Sprint(rand.IntN(6) + 1)
	}
	return strings.Join(rolls, ", "), nil
}

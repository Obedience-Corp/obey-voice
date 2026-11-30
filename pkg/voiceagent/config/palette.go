package config

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
)

// Palette is a product's colours in the terminal, by what each is used for.
// Every value is a hex colour ("#fb7185"). A role left empty keeps Obey
// Voice's colour for it, so a product may name as few as one.
//
// The terminal's own background is never repainted: Background and Raised
// colour the text set on a filled chip and the fill behind a muted one.
type Palette struct {
	// Accent is the product's own colour: titles, rules, the wordmark, chips.
	Accent string
	// User marks what the person said or typed.
	User string
	// Agent marks what the assistant said.
	Agent string
	// Text is ordinary reading text.
	Text string
	// Dim is for hints, notes and anything secondary.
	Dim string
	// Status is for good news: ready, saved, done.
	Status string
	// Error is for failures.
	Error string
	// Select is the highlighted row, tab or choice.
	Select string
	// Hearing shows the microphone is live, and is the warning colour.
	Hearing string
	// Speaking shows the assistant's voice is playing.
	Speaking string
	// Thinking shows the model is working.
	Thinking string
	// Background is the dark of the product's page, for text on a filled chip.
	Background string
	// Raised is a panel one step above the background.
	Raised string
}

// IsZero reports whether the palette names no colour, which is Obey Voice's
// own look.
func (p Palette) IsZero() bool { return p == Palette{} }

var hexColour = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (p Palette) normalized() (Palette, error) {
	v := reflect.ValueOf(&p).Elem()
	for i := range v.NumField() {
		value := strings.TrimSpace(v.Field(i).String())
		if value != "" && !hexColour.MatchString(value) {
			return p, fmt.Errorf("config: product palette %s %q must be a hex colour like #fb7185", v.Type().Field(i).Name, value)
		}
		v.Field(i).SetString(strings.ToLower(value))
	}
	return p, nil
}

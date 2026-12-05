package config

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Tool is a tool a product gives its assistant: the name and description the
// model reads, the arguments it may pass, and the Go function that runs when
// it calls the tool.
//
// A tool runs without the user being asked, with whatever the program itself
// may do. The fence around a worker's file and shell tools does not apply.
type Tool struct {
	// Name is what the model calls: lower-case letters, digits and
	// underscores. It may not be the name of a built-in tool.
	Name string
	// Description tells the model what the tool does and when to use it.
	Description string
	// Args are the arguments the model may pass, in the order they are shown.
	Args Args
	// Timeout is how long one call may take. Zero is the tool_command_timeout
	// setting; no call may take more than two minutes.
	Timeout time.Duration
	// Run carries out one call. args holds the values the model gave, checked
	// against Args: a string, float64 or bool each. What it returns is what
	// the model reads; an error is shown to it as "error: …". ctx ends when
	// the call runs out of time or the turn is stopped.
	Run func(ctx context.Context, args map[string]any) (string, error)
}

// Args are a tool's arguments.
type Args []Arg

// Arg is one argument of a tool.
type Arg struct {
	// Name is the argument's name: lower-case letters, digits and underscores.
	Name string
	// Type is "string", "number", "integer" or "boolean". Empty is "string".
	Type string
	// Description tells the model what to put here.
	Description string
	// Required makes a call without the argument an error.
	Required bool
	// Enum, for a string argument, is the only values it may take.
	Enum []string
}

// ValidToolName reports whether name can name a tool or an argument:
// lower-case letters, digits and underscores.
func ValidToolName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

// Check reports what is wrong with the tool as written, before any call.
func (t Tool) Check() error {
	if !ValidToolName(t.Name) {
		return fmt.Errorf("tool name %q must be lower-case letters, digits and underscores", t.Name)
	}
	if strings.TrimSpace(t.Description) == "" {
		return fmt.Errorf("tool %s needs a description", t.Name)
	}
	if t.Timeout < 0 {
		return fmt.Errorf("tool %s: timeout cannot be negative", t.Name)
	}
	if err := t.Args.check(); err != nil {
		return fmt.Errorf("tool %s: %w", t.Name, err)
	}
	return nil
}

func (a Args) check() error {
	seen := map[string]bool{}
	for _, arg := range a {
		if !ValidToolName(arg.Name) {
			return fmt.Errorf("argument name %q must be lower-case letters, digits and underscores", arg.Name)
		}
		if seen[arg.Name] {
			return fmt.Errorf("argument %s is declared twice", arg.Name)
		}
		seen[arg.Name] = true
		switch arg.kind() {
		case "string":
		case "number", "integer", "boolean":
			if len(arg.Enum) > 0 {
				return fmt.Errorf("argument %s: enum is for string arguments", arg.Name)
			}
		default:
			return fmt.Errorf("argument %s: type %q is not string, number, integer or boolean", arg.Name, arg.Type)
		}
	}
	return nil
}

func (a Arg) kind() string {
	if a.Type == "" {
		return "string"
	}
	return a.Type
}

// Kind is the argument's type with the default filled in.
func (a Arg) Kind() string { return a.kind() }

// Validate checks the values of one call against the declared arguments. It
// converts nothing: a number sent as text is refused.
func (a Args) Validate(values map[string]any) error {
	for name := range values {
		if !slices.ContainsFunc(a, func(arg Arg) bool { return arg.Name == name }) {
			return fmt.Errorf("unknown argument %q", name)
		}
	}
	for _, arg := range a {
		value, given := values[arg.Name]
		if !given || value == nil {
			if arg.Required {
				return fmt.Errorf("argument %q is required", arg.Name)
			}
			continue
		}
		if err := arg.validate(value); err != nil {
			return err
		}
	}
	return nil
}

func (a Arg) validate(value any) error {
	switch a.kind() {
	case "string":
		text, ok := value.(string)
		if !ok {
			return fmt.Errorf("argument %q must be a string", a.Name)
		}
		if len(a.Enum) > 0 && !slices.Contains(a.Enum, text) {
			return fmt.Errorf("argument %q must be one of: %s", a.Name, strings.Join(a.Enum, ", "))
		}
	case "number":
		if _, ok := value.(float64); !ok {
			return fmt.Errorf("argument %q must be a number", a.Name)
		}
	case "integer":
		number, ok := value.(float64)
		if !ok || number != math.Trunc(number) {
			return fmt.Errorf("argument %q must be a whole number", a.Name)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("argument %q must be true or false", a.Name)
		}
	}
	return nil
}

// Parse reads key=value pairs typed at a terminal into the values of a call,
// each converted to its argument's declared type.
func (a Args) Parse(pairs []string) (map[string]any, error) {
	values := map[string]any{}
	for _, pair := range pairs {
		name, text, ok := strings.Cut(pair, "=")
		if !ok {
			return nil, fmt.Errorf("%q is not key=value", pair)
		}
		i := slices.IndexFunc(a, func(arg Arg) bool { return arg.Name == name })
		if i < 0 {
			return nil, fmt.Errorf("unknown argument %q", name)
		}
		switch a[i].kind() {
		case "number", "integer":
			number, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return nil, fmt.Errorf("argument %q must be a number", name)
			}
			values[name] = number
		case "boolean":
			flag, err := strconv.ParseBool(text)
			if err != nil {
				return nil, fmt.Errorf("argument %q must be true or false", name)
			}
			values[name] = flag
		default:
			values[name] = text
		}
	}
	if err := a.Validate(values); err != nil {
		return nil, err
	}
	return values, nil
}

// checkTools is the part of a product's tools that can be judged before the
// program starts: each is well formed, has something to run, and no two share
// a name.
func checkTools(tools []Tool) error {
	seen := map[string]bool{}
	for _, tool := range tools {
		if err := tool.Check(); err != nil {
			return err
		}
		if tool.Run == nil {
			return fmt.Errorf("tool %s has no Run function", tool.Name)
		}
		if seen[tool.Name] {
			return errors.New("tool " + tool.Name + " is declared twice")
		}
		seen[tool.Name] = true
	}
	return nil
}

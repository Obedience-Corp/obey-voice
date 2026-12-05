package config

import (
	"context"
	"strings"
	"testing"
)

func TestProductToolsAreCheckedWhenTheProductIsSet(t *testing.T) {
	run := func(context.Context, map[string]any) (string, error) { return "", nil }
	good := Tool{Name: "weather", Description: "Weather.", Args: Args{{Name: "place", Required: true}}, Run: run}
	if _, err := (Product{Name: "Nora", Slug: "nora", Tools: []Tool{good}}).normalized(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		tool Tool
		want string
	}{
		"upper case":      {Tool{Name: "Weather", Description: "W.", Run: run}, `tool name "Weather" must be lower-case`},
		"hyphen":          {Tool{Name: "front-door", Description: "W.", Run: run}, "must be lower-case"},
		"empty":           {Tool{Description: "W.", Run: run}, "must be lower-case"},
		"no description":  {Tool{Name: "weather", Run: run}, "needs a description"},
		"no run":          {Tool{Name: "weather", Description: "W."}, "has no Run function"},
		"bad arg name":    {Tool{Name: "weather", Description: "W.", Args: Args{{Name: "Place"}}, Run: run}, `argument name "Place"`},
		"bad arg type":    {Tool{Name: "weather", Description: "W.", Args: Args{{Name: "place", Type: "text"}}, Run: run}, `type "text" is not`},
		"arg twice":       {Tool{Name: "weather", Description: "W.", Args: Args{{Name: "place"}, {Name: "place"}}, Run: run}, "declared twice"},
		"enum on number":  {Tool{Name: "weather", Description: "W.", Args: Args{{Name: "days", Type: "number", Enum: []string{"1"}}}, Run: run}, "enum is for string arguments"},
		"negative budget": {Tool{Name: "weather", Description: "W.", Timeout: -1, Run: run}, "timeout cannot be negative"},
	} {
		_, err := (Product{Name: "Nora", Slug: "nora", Tools: []Tool{c.tool}}).normalized()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error containing %q", name, err, c.want)
		}
	}
	if _, err := (Product{Name: "Nora", Slug: "nora", Tools: []Tool{good, good}}).normalized(); err == nil || !strings.Contains(err.Error(), "declared twice") {
		t.Errorf("two tools with one name: %v", err)
	}
}

func TestArgsParseConvertsByDeclaredType(t *testing.T) {
	args := Args{{Name: "place", Required: true}, {Name: "days", Type: "integer"}, {Name: "scale", Type: "number"}, {Name: "metric", Type: "boolean"}}
	got, err := args.Parse([]string{"place=New York=NY", "days=3", "scale=0.5", "metric=true"})
	if err != nil {
		t.Fatal(err)
	}
	if got["place"] != "New York=NY" || got["days"] != float64(3) || got["scale"] != 0.5 || got["metric"] != true {
		t.Fatalf("parsed %#v", got)
	}
	// A string argument keeps text that looks like a number.
	if got, err := (Args{{Name: "code"}}).Parse([]string{"code=0042"}); err != nil || got["code"] != "0042" {
		t.Fatalf("%#v %v", got, err)
	}
}

func TestToolsDirIsBesideTheSkillsFolder(t *testing.T) {
	dir := t.TempDir()
	SetConfigDirForTest(t, dir)
	if got, want := ToolsDir(), dir+"/tools"; got != want {
		t.Fatalf("ToolsDir = %q, want %q", got, want)
	}
}

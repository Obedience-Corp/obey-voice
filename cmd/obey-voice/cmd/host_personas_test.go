//go:build !integration

package cmd

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func wantHostRefusal(t *testing.T, err error, status int, code string) {
	t.Helper()
	refusal, ok := errors.AsType[*host.Refusal](err)
	if !ok || refusal.Status != status || refusal.Code != code || refusal.Message == "" || strings.Contains(refusal.Message, "--") {
		t.Fatalf("got %v (%+v), want %d %q", err, refusal, status, code)
	}
}

func TestADevicesNewPersonaFollowsTheSettings(t *testing.T) {
	dir := personaEnv(t)
	id, err := createHostPersona(host.PersonaChange{Name: new("  Pip \n the Second ")})
	if err != nil {
		t.Fatal(err)
	}
	got, err := showHostPersona(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Pip the Second" || got.Brain != (host.BrainChoice{}) || got.Voice != (host.VoiceChoice{}) || got.Active || got.Builtin {
		t.Errorf("%+v", got)
	}
	starter, _ := persona.StarterSystemPrompt()
	if got.Instructions == nil || got.Instructions.Text != starter || got.Instructions.Locked {
		t.Errorf("%+v", got.Instructions)
	}
	if got.Uses.Voice != (host.VoiceChoice{Provider: "kokoro", Voice: "af_heart"}) {
		t.Errorf("%+v", got.Uses)
	}
	// The settings change, and it changes with them.
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("active_persona: samantha\ntts_provider: kokoro\ntts_voice: bm_george\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err = showHostPersona(id); err != nil || got.Uses.Voice.Voice != "bm_george" {
		t.Errorf("%+v, %v", got.Uses, err)
	}
}

func TestADeviceChangesOnlyWhatItSends(t *testing.T) {
	personaEnv(t)
	seedUncleFu(t)
	p, err := persona.Load("uncle-fu")
	if err != nil {
		t.Fatal(err)
	}
	p.Brain.Worker = persona.Worker{Provider: "ollama", Model: "worker-model"}
	p.Brain.ContextWindow = new(8192)
	p.Aliases = []string{"Fu"}
	writePersona(t, p)

	folder := t.TempDir()
	err = changeHostPersona("uncle-fu", host.PersonaChange{
		Brain: &host.BrainChoice{Provider: "obey", ObeyProvider: "fx", Model: "a/b"}, Work: new("own"), Folder: &folder, Hidden: new(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := showHostPersona("uncle-fu")
	if err != nil {
		t.Fatal(err)
	}
	if got.Uses.Brain != (host.BrainChoice{Provider: "obey", ObeyProvider: "fx", Model: "a/b"}) || got.Work != "own" || !got.Hidden || got.Uses.Folder == "" || got.Folder != got.Uses.Folder {
		t.Errorf("%+v", got)
	}
	if got.Name != "Uncle Fu" || got.Voice.Voice != "af_heart" || got.Instructions.Text != "You are Uncle Fu." {
		t.Errorf("%+v", got)
	}
	p, _ = persona.Load("uncle-fu")
	if p.Brain.Worker.Model != "worker-model" || p.Brain.ContextWindow == nil || *p.Brain.ContextWindow != 8192 || len(p.Aliases) != 1 {
		t.Errorf("%+v", p)
	}
	// Back to what the computer uses, with other instructions.
	err = changeHostPersona("uncle-fu", host.PersonaChange{Brain: &host.BrainChoice{Model: "left over"}, Voice: &host.VoiceChoice{}, Folder: new(""), Work: new(""), Instructions: new("You are {agent_name}.")})
	if err != nil {
		t.Fatal(err)
	}
	got, err = showHostPersona("uncle-fu")
	if err != nil || got.Brain != (host.BrainChoice{}) || got.Voice != (host.VoiceChoice{}) || got.Folder != "" || got.Work != "" || got.Instructions.Text != "You are {agent_name}." {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestARefusedChangeWritesNothing(t *testing.T) {
	personaEnv(t)
	seedUncleFu(t)
	before, err := os.ReadFile(persona.ProfilePath("uncle-fu"))
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]host.PersonaChange{
		"name":              {Name: new(" \n")},
		"instructions":      {Instructions: new("  ")},
		"long instructions": {Instructions: new(strings.Repeat("a", maxPromptBytes+1))},
		"brain":             {Brain: &host.BrainChoice{Provider: "abacus"}},
		"engine":            {Voice: &host.VoiceChoice{Provider: "parrot", Voice: "polly"}},
		"voice":             {Voice: &host.VoiceChoice{Provider: "kokoro", Voice: "polly"}},
		"work":              {Work: new("never")},
		"folder":            {Folder: new("/no/such/folder")},
		"relative folder":   {Folder: new("folder")},
	} {
		change.Hidden = new(true)
		if change.Name == nil {
			change.Name = new("Changed")
		}
		err := changeHostPersona("uncle-fu", change)
		if refusal, ok := errors.AsType[*host.Refusal](err); !ok || refusal.Status != http.StatusBadRequest {
			t.Errorf("%s: %v", name, err)
		}
		if after, _ := os.ReadFile(persona.ProfilePath("uncle-fu")); string(after) != string(before) {
			t.Fatalf("%s was refused and changed the persona:\n%s", name, after)
		}
		if name == "instructions" {
			continue // A new persona without any gets the starter.
		}
		known, _ := persona.List()
		if _, err := createHostPersona(change); err == nil {
			t.Errorf("%s: made", name)
		}
		if now, _ := persona.List(); len(now) != len(known) {
			t.Errorf("%s left a persona behind", name)
		}
	}
}

func TestSomePersonasAreKept(t *testing.T) {
	personaEnv(t)
	seedUncleFu(t)
	wantHostRefusal(t, deleteHostPersona("samantha"), http.StatusConflict, host.CodeKept)
	wantHostRefusal(t, changeHostPersona("samantha", host.PersonaChange{Hidden: new(true)}), http.StatusConflict, host.CodeKept)
	wantHostRefusal(t, deleteHostPersona("nobody"), http.StatusNotFound, host.CodeNoPersona)
	wantHostRefusal(t, deleteHostPersona("../uncle-fu"), http.StatusNotFound, host.CodeNoPersona)
	wantHostRefusal(t, changeHostPersona("nobody", host.PersonaChange{}), http.StatusNotFound, host.CodeNoPersona)
	if err := deleteHostPersona("uncle-fu"); err != nil {
		t.Fatal(err)
	}
	all, err := listHostPersonas()
	if err != nil || slices.ContainsFunc(all.Personas, func(p host.Persona) bool { return p.ID == "uncle-fu" }) {
		t.Errorf("%+v, %v", all, err)
	}
	if n := slices.IndexFunc(all.Personas, func(p host.Persona) bool { return p.Active }); n < 0 || all.Personas[n].ID != "samantha" {
		t.Errorf("%+v", all.Personas)
	}
}

func TestInstructionsWithSectionsAreLocked(t *testing.T) {
	personaEnv(t)
	seedUncleFu(t)
	path := writeUserPrompt(t, "uncle-fu", structuredPromptDoc)
	got, err := showHostPersona("uncle-fu")
	if err != nil || got.Instructions == nil || !got.Instructions.Locked || got.Instructions.Text == "" {
		t.Fatalf("%+v, %v", got, err)
	}
	wantHostRefusal(t, changeHostPersona("uncle-fu", host.PersonaChange{Instructions: new("Flat.")}), http.StatusBadRequest, "")
	if err := changeHostPersona("uncle-fu", host.PersonaChange{Name: new("Fu")}); err != nil {
		t.Fatal(err)
	}
	if kept, _ := os.ReadFile(path); string(kept) != structuredPromptDoc {
		t.Errorf("%s", kept)
	}
}

func TestVoicesOfAnEngineThatIsNotInstalled(t *testing.T) {
	personaEnv(t)
	orig := voiceStack
	t.Cleanup(func() { voiceStack = orig })
	voiceStack.missingAssets = func(_ context.Context, cfg *config.Config) []string {
		if cfg.TTSProvider == "kokoro" {
			return nil
		}
		return []string{"a model"}
	}
	all, err := hostVoices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all.Providers {
		if p.Missing == (p.Name == "kokoro") || (len(p.Voices) > 0) != (p.Name == "kokoro") || p.Title == "" {
			t.Errorf("%+v", p)
		}
	}
}
